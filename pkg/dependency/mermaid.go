package dependency

import (
	"fmt"
	"log/slog"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

const (
	missingClass = "missing"
)

var (
	// mermaidEscaper uses Mermaid's entity syntax, because a label has no
	// backslash escape for the quote that delimits it. A backtick starts
	// Markdown and "%%{" a directive. Mermaid looks for "$$" math and ":fa-"
	// icons after it has decoded the entities, so those two are written as
	// visible escapes. Some versions break the line at a written "\n", which is
	// harmless.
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
func mermaidText(s string) string { return mermaidEscaper.Replace(printable.Text(s)) }

// GenerateMermaid produces a Mermaid flowchart (left-to-right) with resources
// color-coded by category via classDef directives, in subgraphs by namespace
// and instance where those tell nodes apart. The link of an edge says what kind
// it is. Only the nodes that Connected returns are emitted.
// Nodes get sequential IDs (n1, n2, ...) in graph order. Names cannot be
// sanitized into Mermaid identifiers without collisions, because Kubernetes
// names may contain both "-" and "."; the readable name goes in the quoted
// label.
func GenerateMermaid(g *Graph) string {
	if g == nil {
		g = &Graph{}
	}
	var sb strings.Builder
	sb.WriteString("flowchart LR\n")

	nodes := g.Connected()
	ids := make(map[Ref]string, len(nodes))
	for i, n := range nodes {
		ids[n.Ref] = fmt.Sprintf("n%d", i+1)
	}
	w := &mermaidWriter{sb: &sb, ids: ids, kinds: kindLabels(nodes)}
	w.writeGroup(groupNodes(g, nodes), "    ")

	for _, e := range g.Edges {
		fmt.Fprintf(&sb, "    %s %s %s\n", ids[e.From], edgeStyles[classOf(e)].arrow, ids[e.To])
	}

	sb.WriteString("\n")
	writeMermaidClasses(&sb, nodes, ids)

	slog.Debug("Generated Mermaid graph", "nodes", len(nodes), "edges", len(g.Edges))

	return sb.String()
}

// mermaidWriter is what writing the nodes of one flowchart takes.
type mermaidWriter struct {
	sb    *strings.Builder
	ids   map[Ref]string
	kinds map[schema.GroupKind]string
	// subgraphs numbers them g1, g2, ..., so that no text from a manifest
	// becomes an identifier.
	subgraphs int
}

// writeGroup writes what group holds. A subgraph states its direction, because
// Mermaid draws one that no edge crosses top to bottom otherwise.
func (w *mermaidWriter) writeGroup(group *nodeGroup, indent string) {
	for _, inner := range group.children() {
		w.subgraphs++
		fmt.Fprintf(w.sb, "%ssubgraph g%d[\"%s\"]\n", indent, w.subgraphs, mermaidText(inner.title))
		fmt.Fprintf(w.sb, "%s    direction LR\n", indent)
		w.writeGroup(inner, indent+"    ")
		fmt.Fprintf(w.sb, "%send\n", indent)
	}
	for _, n := range group.nodes {
		fmt.Fprintf(w.sb, "%s%s[\"%s<br/>%s\"]\n",
			indent, w.ids[n.Ref], mermaidText(w.kinds[n.GroupKind]), mermaidText(n.Name))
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
