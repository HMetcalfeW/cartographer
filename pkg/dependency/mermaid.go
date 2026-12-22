package dependency

import (
	"fmt"
	"sort"
	"strings"

	log "github.com/sirupsen/logrus"
)

// mermaidEscaper uses Mermaid's entity syntax, because a label has no
// backslash escape for the quote that delimits it.
var mermaidEscaper = strings.NewReplacer(`"`, "#quot;")

// GenerateMermaid produces a Mermaid flowchart (left-to-right) with resources
// color-coded by category via classDef directives. Only nodes that participate
// in at least one edge are emitted.
// Nodes get sequential IDs (n1, n2, ...) in sorted resource-ID order. Names
// cannot be sanitized into Mermaid identifiers without collisions, because
// Kubernetes names may contain both "-" and "."; the readable Kind/Name goes
// in the quoted label.
func GenerateMermaid(deps map[string][]Edge) string {
	var sb strings.Builder
	sb.WriteString("graph LR\n")

	nodeIDs := connectedNodeIDs(deps)
	mermaidIDs := make(map[string]string, len(nodeIDs))
	groups := make(map[string][]string)
	for i, id := range nodeIDs {
		mid := fmt.Sprintf("n%d", i+1)
		mermaidIDs[id] = mid
		cat := CategoryForNode(id)
		groups[cat] = append(groups[cat], mid)
		fmt.Fprintf(&sb, "    %s[\"%s\"]\n", mid, mermaidEscaper.Replace(id))
	}

	parents := make([]string, 0, len(deps))
	for p := range deps {
		parents = append(parents, p)
	}
	sort.Strings(parents)

	edgeCount := 0
	for _, parent := range parents {
		for _, edge := range deps[parent] {
			fmt.Fprintf(&sb, "    %s --> |%s| %s\n", mermaidIDs[parent], edge.Reason, mermaidIDs[edge.ChildID])
			edgeCount++
		}
	}

	log.WithFields(log.Fields{
		"func":  "GenerateMermaid",
		"nodes": len(nodeIDs),
		"edges": edgeCount,
	}).Debug("Generated Mermaid graph")

	sb.WriteString("\n")
	for _, catKey := range CategoryOrder {
		if len(groups[catKey]) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "    classDef %s fill:%s,stroke:#333\n", catKey, Categories[catKey].Color)
	}

	for _, catKey := range CategoryOrder {
		if len(groups[catKey]) == 0 {
			continue
		}
		fmt.Fprintf(&sb, "    class %s %s\n", strings.Join(groups[catKey], ","), catKey)
	}

	return sb.String()
}
