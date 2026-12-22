package dependency

import (
	"fmt"
	"strings"

	log "github.com/sirupsen/logrus"
)

var (
	// mermaidEscaper uses Mermaid's entity syntax, because a label has no
	// backslash escape for the quote that delimits it. A backtick starts
	// Markdown and "%%{" a directive. Mermaid looks for "$$" math and ":fa-"
	// icons after it has decoded the entities, so those two are written as
	// visible escapes. A written "\n" still breaks the line, which is harmless.
	mermaidEscaper = strings.NewReplacer(
		`"`, "#quot;",
		"#", "#35;",
		"<", "#lt;",
		">", "#gt;",
		"&", "#38;",
		`\`, "#92;",
		"`", "#96;",
		"%", "#37;",
		"$$", "#92;x24#92;x24",
		":fa-", "#92;x3afa-",
	)
)

// mermaidText escapes s for a quoted label.
func mermaidText(s string) string { return mermaidEscaper.Replace(PrintableText(s)) }

// GenerateMermaid produces a Mermaid flowchart (left-to-right) with resources
// color-coded by category via classDef directives. Only the nodes that Connected
// returns are emitted.
// Nodes get sequential IDs (n1, n2, ...) in graph order. Names cannot be
// sanitized into Mermaid identifiers without collisions, because Kubernetes
// names may contain both "-" and "."; the readable name goes in the quoted
// label, with its namespace only when the graph spans more than one.
func GenerateMermaid(g *Graph) string {
	var sb strings.Builder
	sb.WriteString("flowchart LR\n")

	nodes := g.Connected()
	names := displayNames(nodes)
	ids := make(map[Ref]string, len(nodes))
	members := make(map[string][]string)
	for i, n := range nodes {
		ids[n.Ref] = fmt.Sprintf("n%d", i+1)
		key := categoryOf(n.Kind).key
		members[key] = append(members[key], ids[n.Ref])
		fmt.Fprintf(&sb, "    %s[\"%s\"]\n", ids[n.Ref], mermaidEscaper.Replace(names[n.Ref]))
	}

	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			fmt.Fprintf(&sb, "    %s --> |%s| %s\n", ids[e.From], r.Name, ids[e.To])
		}
	}

	sb.WriteString("\n")
	writeMermaidClasses(&sb, members)

	log.WithFields(log.Fields{
		"func":  "GenerateMermaid",
		"nodes": len(nodes),
		"edges": len(g.Edges),
	}).Debug("Generated Mermaid graph")

	return sb.String()
}

// writeMermaidClasses colors the node IDs listed under each category key.
func writeMermaidClasses(sb *strings.Builder, members map[string][]string) {
	for _, c := range categories {
		if len(members[c.key]) > 0 {
			fmt.Fprintf(sb, "    classDef %s fill:%s,stroke:#333\n", c.key, c.color)
		}
	}
	for _, c := range categories {
		if len(members[c.key]) > 0 {
			fmt.Fprintf(sb, "    class %s %s\n", strings.Join(members[c.key], ","), c.key)
		}
	}
}
