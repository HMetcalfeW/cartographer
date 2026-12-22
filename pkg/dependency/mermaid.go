package dependency

import (
	"fmt"
	"strings"

	log "github.com/sirupsen/logrus"
)

const (
	missingClass = "missing"
)

var (
	// mermaidEscaper uses Mermaid's entity syntax, because a label has no
	// backslash escape for the quote that delimits it. A written "\n" breaks a
	// line, a backtick starts Markdown, "$$" math, "%%{" a directive and
	// ":fa-" an icon.
	mermaidEscaper = strings.NewReplacer(
		`"`, "#quot;",
		"#", "#35;",
		"<", "#lt;",
		">", "#gt;",
		"&", "#38;",
		`\`, "#92;",
		"`", "#96;",
		"$", "#36;",
		"%", "#37;",
		":fa-", "#58;fa-",
	)
)

// mermaidText escapes s for a quoted label.
func mermaidText(s string) string { return mermaidEscaper.Replace(printableText(s)) }

// GenerateMermaid produces a Mermaid flowchart (left-to-right) with resources
// color-coded by category via classDef directives, in subgraphs by namespace
// and instance where those tell nodes apart. The link of an edge says what kind
// it is. Only the nodes that Connected returns are emitted.
// Nodes get sequential IDs (n1, n2, ...) in graph order. Names cannot be
// sanitized into Mermaid identifiers without collisions, because Kubernetes
// names may contain both "-" and "."; the readable name goes in the quoted
// label.
func GenerateMermaid(g *Graph) string {
	var sb strings.Builder
	sb.WriteString("flowchart LR\n")

	nodes := g.Connected()
	ids := make(map[Ref]string, len(nodes))
	for i, n := range nodes {
		ids[n.Ref] = fmt.Sprintf("n%d", i+1)
	}
	subgraphs := 0
	writeMermaidGroup(&sb, groupNodes(g, nodes), "    ", ids, &subgraphs)

	for _, e := range g.Edges {
		fmt.Fprintf(&sb, "    %s %s %s\n", ids[e.From], edgeStyles[classOf(e)].arrow, ids[e.To])
	}

	sb.WriteString("\n")
	writeMermaidClasses(&sb, nodes, ids)

	log.WithFields(log.Fields{
		"func":  "GenerateMermaid",
		"nodes": len(nodes),
		"edges": len(g.Edges),
	}).Debug("Generated Mermaid graph")

	return sb.String()
}

// writeMermaidGroup writes what group holds. Subgraphs are numbered g1, g2, ...
// so that no text from a manifest becomes an identifier.
func writeMermaidGroup(sb *strings.Builder, group *nodeGroup, indent string, ids map[Ref]string, subgraphs *int) {
	for _, inner := range group.children() {
		*subgraphs++
		fmt.Fprintf(sb, "%ssubgraph g%d[\"%s\"]\n", indent, *subgraphs, mermaidText(inner.title))
		writeMermaidGroup(sb, inner, indent+"    ", ids, subgraphs)
		fmt.Fprintf(sb, "%send\n", indent)
	}
	for _, n := range group.nodes {
		fmt.Fprintf(sb, "%s%s[\"%s<br/>%s\"]\n",
			indent, ids[n.Ref], mermaidText(kindName(n.GroupKind)), mermaidText(n.Name))
	}
}

// writeMermaidClasses colors the declared nodes by category and marks the
// others, which get no color, with a dashed border.
func writeMermaidClasses(sb *strings.Builder, nodes []Node, ids map[Ref]string) {
	members := make(map[string][]string)
	for _, n := range nodes {
		key := missingClass
		if n.Declared {
			key = categoryOf(n.Kind).key
		}
		members[key] = append(members[key], ids[n.Ref])
	}

	keys := make([]string, 0, len(categories)+1)
	styles := map[string]string{missingClass: "fill:none,stroke:#333,stroke-dasharray:5 5"}
	for _, c := range categories {
		keys = append(keys, c.key)
		styles[c.key] = "fill:" + c.color + ",stroke:#333"
	}
	keys = append(keys, missingClass)

	for _, key := range keys {
		if len(members[key]) > 0 {
			fmt.Fprintf(sb, "    classDef %s %s\n", key, styles[key])
		}
	}
	for _, key := range keys {
		if len(members[key]) > 0 {
			fmt.Fprintf(sb, "    class %s %s\n", strings.Join(members[key], ","), key)
		}
	}
}
