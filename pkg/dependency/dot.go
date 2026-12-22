package dependency

import (
	"fmt"
	"strings"

	log "github.com/sirupsen/logrus"
)

var dotEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// dotQuote writes s as a quoted DOT string. RBAC names may contain quotes.
func dotQuote(s string) string {
	return `"` + dotEscaper.Replace(s) + `"`
}

// GenerateDOT produces a DOT graph with resources color-coded by category
// (Workloads, Networking, Config & Storage, etc.). Nodes are colored with
// fill colors instead of grouped into subgraph clusters, allowing GraphViz
// to freely optimize node placement for minimal edge crossings.
// Only nodes that participate in at least one edge are emitted. Node names
// carry the namespace only when the graph spans more than one.
func GenerateDOT(g *Graph) string {
	var sb strings.Builder
	sb.WriteString("digraph G {\n")
	sb.WriteString("  rankdir=\"LR\";\n")
	sb.WriteString("  node [shape=box, style=filled];\n\n")

	nodes := g.Connected()
	names := displayNames(nodes)
	active := make(map[string]bool)
	for _, n := range nodes {
		c := categoryOf(n.Kind)
		active[c.key] = true
		fmt.Fprintf(&sb, "  %s [fillcolor=\"%s\"];\n", dotQuote(names[n.Ref]), c.color)
	}
	sb.WriteString("\n")

	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			fmt.Fprintf(&sb, "  %s -> %s [label=\"%s\"];\n", dotQuote(names[e.From]), dotQuote(names[e.To]), r.Name)
		}
	}

	writeDOTLegend(&sb, active)
	sb.WriteString("}\n")

	log.WithFields(log.Fields{
		"func":  "GenerateDOT",
		"nodes": len(nodes),
		"edges": len(g.Edges),
	}).Debug("Generated DOT graph")

	return sb.String()
}

// writeDOTLegend writes the categories in use as a single HTML-table node
// pushed to the rightmost rank.
func writeDOTLegend(sb *strings.Builder, active map[string]bool) {
	sb.WriteString("\n")
	sb.WriteString("  \"legend\" [shape=plaintext, style=\"\", label=<\n")
	sb.WriteString("    <TABLE BORDER=\"0\" CELLBORDER=\"1\" CELLSPACING=\"0\" CELLPADDING=\"6\">\n")
	sb.WriteString("    <TR><TD COLSPAN=\"2\"><B>Legend</B></TD></TR>\n")
	for _, c := range categories {
		if !active[c.key] {
			continue
		}
		htmlLabel := strings.ReplaceAll(c.label, "&", "&amp;")
		fmt.Fprintf(sb, "    <TR><TD BGCOLOR=\"%s\">    </TD><TD>%s</TD></TR>\n", c.color, htmlLabel)
	}
	sb.WriteString("    </TABLE>\n")
	sb.WriteString("  >];\n")
	sb.WriteString("  { rank=sink; \"legend\"; }\n")
}
