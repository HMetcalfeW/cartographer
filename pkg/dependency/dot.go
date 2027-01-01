package dependency

import (
	"fmt"
	"log/slog"
	"strings"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

var (
	// dotTextEscaper is for labels and tooltips, where GraphViz reads
	// backslash sequences and HTML entities.
	dotTextEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "&", "&amp;")
	// dotIDEscaper leaves backslashes alone, which dotID has doubled already.
	dotIDEscaper = strings.NewReplacer(`"`, `\"`, "&", "&amp;")
)

// dotText escapes s for a quoted label or tooltip.
func dotText(s string) string { return dotTextEscaper.Replace(printable.Text(s)) }

// dotID writes the identifier of r. A backslash is doubled before control
// characters are escaped, so that a newline and a written "\n" stay two IDs.
// GraphViz replaces a name that starts with "%" by one of its own.
func dotID(r Ref) string {
	id := printable.Text(strings.ReplaceAll(r.ID(), `\`, `\\`))
	if strings.HasPrefix(id, "%") {
		id = `\` + id
	}
	return `"` + dotIDEscaper.Replace(id) + `"`
}

// GenerateDOT produces a DOT graph with resources color-coded by category
// (Workloads, Networking, Config & Storage, etc.), in clusters by namespace and
// instance where those tell nodes apart. The line style of an edge says what
// kind of link it is, and its tooltip lists the reasons.
// Only the nodes that Connected returns are emitted.
func GenerateDOT(g *Graph) string {
	if g == nil {
		g = &Graph{}
	}
	var sb strings.Builder
	sb.WriteString("digraph G {\n")
	sb.WriteString("  rankdir=\"LR\";\n")
	sb.WriteString("  graph [fontname=\"Helvetica\"];\n")
	sb.WriteString("  node [shape=box, style=\"rounded,filled\", fontname=\"Helvetica\"];\n")
	sb.WriteString("  edge [fontname=\"Helvetica\"];\n\n")

	nodes := g.Connected()
	w := &dotWriter{sb: &sb, kinds: kindLabels(nodes)}
	w.writeGroup(groupNodes(g, nodes), "  ")
	sb.WriteString("\n")

	for _, e := range g.Edges {
		writeDOTEdge(&sb, e)
	}

	writeDOTLegend(&sb, nodes, g.Edges)
	sb.WriteString("}\n")

	slog.Debug("Generated DOT graph", "nodes", len(nodes), "edges", len(g.Edges))

	return sb.String()
}

// dotWriter is what writing the nodes of one graph takes.
type dotWriter struct {
	sb    *strings.Builder
	kinds map[schema.GroupKind]string
	// clusters numbers them, so that no text from a manifest becomes an
	// identifier: every node identifier has a "/".
	clusters int
}

func (w *dotWriter) writeGroup(group *nodeGroup, indent string) {
	for _, inner := range group.children() {
		w.clusters++
		fmt.Fprintf(w.sb, "%ssubgraph \"cluster_%d\" {\n", indent, w.clusters)
		fmt.Fprintf(w.sb, "%s  label=\"%s\";\n", indent, dotText(inner.title))
		w.writeGroup(inner, indent+"  ")
		fmt.Fprintf(w.sb, "%s}\n", indent)
	}
	for _, n := range group.nodes {
		w.writeNode(n, indent)
	}
}

func (w *dotWriter) writeNode(n Node, indent string) {
	look := `style="rounded,dashed"`
	if n.Declared {
		look = `fillcolor="` + categoryOf(n.Kind).color + `"`
	}
	fmt.Fprintf(w.sb, "%s%s [label=\"%s\\n%s\", tooltip=\"%s\", %s];\n",
		indent, dotID(n.Ref), dotText(w.kinds[n.GroupKind]), dotText(n.Name), dotText(n.ID()), look)
}

func writeDOTEdge(sb *strings.Builder, e Edge) {
	style := ""
	if class := classOf(e); class != ReferenceLink {
		style = ", style=" + edgeStyles[class].line
	}
	fmt.Fprintf(sb, "  %s -> %s [tooltip=\"%s\"%s];\n",
		dotID(e.From), dotID(e.To), dotText(reasonList(e.Reasons)), style)
}

// writeDOTLegend writes what the colors and lines in use mean, as a single
// HTML-table node pushed to the rightmost rank.
func writeDOTLegend(sb *strings.Builder, nodes []Node, edges []Edge) {
	colored := make(map[string]bool)
	missing := false
	for _, n := range nodes {
		if n.Declared {
			colored[categoryOf(n.Kind).key] = true
		} else {
			missing = true
		}
	}
	drawn := make(map[LinkClass]bool)
	for _, e := range edges {
		drawn[classOf(e)] = true
	}

	sb.WriteString("\n")
	sb.WriteString("  \"legend\" [shape=plaintext, style=\"\", label=<\n")
	sb.WriteString("    <TABLE BORDER=\"0\" CELLBORDER=\"1\" CELLSPACING=\"0\" CELLPADDING=\"6\">\n")
	sb.WriteString("    <TR><TD COLSPAN=\"2\"><B>Legend</B></TD></TR>\n")
	for _, c := range categories {
		if colored[c.key] {
			htmlLabel := strings.ReplaceAll(c.label, "&", "&amp;")
			fmt.Fprintf(sb, "    <TR><TD BGCOLOR=\"%s\">    </TD><TD>%s</TD></TR>\n", c.color, htmlLabel)
		}
	}
	for class, style := range edgeStyles {
		if drawn[LinkClass(class)] {
			fmt.Fprintf(sb, "    <TR><TD>%s</TD><TD>%s</TD></TR>\n", style.line, style.name)
		}
	}
	if missing {
		sb.WriteString("    <TR><TD STYLE=\"dashed\">    </TD><TD>not in input</TD></TR>\n")
	}
	sb.WriteString("    </TABLE>\n")
	sb.WriteString("  >];\n")
	sb.WriteString("  { rank=sink; \"legend\"; }\n")
}
