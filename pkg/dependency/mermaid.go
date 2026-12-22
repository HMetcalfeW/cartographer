package dependency

import (
	"fmt"
	"strings"

	log "github.com/sirupsen/logrus"
)

// mermaidEscaper uses Mermaid's entity syntax, because a label has no
// backslash escape for the quote that delimits it.
var mermaidEscaper = strings.NewReplacer(`"`, "#quot;")

// GenerateMermaid produces a Mermaid flowchart (left-to-right) with resources
// color-coded by category via classDef directives. Only nodes that participate
// in at least one edge are emitted.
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
