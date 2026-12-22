package dependency

import (
	"fmt"
	"sort"
	"strings"

	log "github.com/sirupsen/logrus"
)

var dotEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// dotQuote writes s as a quoted DOT string. RBAC names may contain quotes.
func dotQuote(s string) string {
	return `"` + dotEscaper.Replace(s) + `"`
}

// connectedNodeIDs returns the sorted IDs of resources that take part in at
// least one edge, as a parent with edges or as a child.
func connectedNodeIDs(deps map[string][]Edge) []string {
	connected := make(map[string]struct{})
	for parent, edges := range deps {
		if len(edges) > 0 {
			connected[parent] = struct{}{}
		}
		for _, e := range edges {
			connected[e.ChildID] = struct{}{}
		}
	}
	ids := make([]string, 0, len(connected))
	for id := range connected {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// GenerateDOT produces a DOT graph with resources color-coded by category
// (Workloads, Networking, Config & Storage, etc.). Nodes are colored with
// fill colors instead of grouped into subgraph clusters, allowing GraphViz
// to freely optimize node placement for minimal edge crossings.
// Only nodes that participate in at least one edge are emitted.
func GenerateDOT(deps map[string][]Edge) string {
	var sb strings.Builder
	sb.WriteString("digraph G {\n")
	sb.WriteString("  rankdir=\"LR\";\n")
	sb.WriteString("  node [shape=box, style=filled];\n\n")

	nodeIDs := connectedNodeIDs(deps)

	// Emit node declarations with category fill colors.
	for _, node := range nodeIDs {
		cat := Categories[CategoryForNode(node)]
		fmt.Fprintf(&sb, "  %s [fillcolor=\"%s\"];\n", dotQuote(node), cat.Color)
	}
	sb.WriteString("\n")

	// Edges.
	parents := make([]string, 0, len(deps))
	for p := range deps {
		parents = append(parents, p)
	}
	sort.Strings(parents)

	edgeCount := 0
	for _, parent := range parents {
		for _, edge := range deps[parent] {
			fmt.Fprintf(&sb, "  %s -> %s [label=\"%s\"];\n", dotQuote(parent), dotQuote(edge.ChildID), edge.Reason)
			edgeCount++
		}
	}

	log.WithFields(log.Fields{
		"func":  "GenerateDOT",
		"nodes": len(nodeIDs),
		"edges": edgeCount,
	}).Debug("Generated DOT graph")

	// Determine which categories are present.
	activeCats := make(map[string]bool)
	for _, id := range nodeIDs {
		activeCats[CategoryForNode(id)] = true
	}

	// Legend as a single HTML-table node pushed to the rightmost rank.
	sb.WriteString("\n")
	sb.WriteString("  \"legend\" [shape=plaintext, style=\"\", label=<\n")
	sb.WriteString("    <TABLE BORDER=\"0\" CELLBORDER=\"1\" CELLSPACING=\"0\" CELLPADDING=\"6\">\n")
	sb.WriteString("    <TR><TD COLSPAN=\"2\"><B>Legend</B></TD></TR>\n")
	for _, catKey := range CategoryOrder {
		if !activeCats[catKey] {
			continue
		}
		cat := Categories[catKey]
		htmlLabel := strings.ReplaceAll(cat.Label, "&", "&amp;")
		fmt.Fprintf(&sb, "    <TR><TD BGCOLOR=\"%s\">    </TD><TD>%s</TD></TR>\n", cat.Color, htmlLabel)
	}
	sb.WriteString("    </TABLE>\n")
	sb.WriteString("  >];\n")
	sb.WriteString("  { rank=sink; \"legend\"; }\n")

	sb.WriteString("}\n")
	return sb.String()
}
