package dependency

import (
	"encoding/json"
	"sort"

	log "github.com/sirupsen/logrus"
)

// JSONGraph is the top-level structure emitted by GenerateJSON.
type JSONGraph struct {
	Nodes []JSONNode `json:"nodes"`
	Edges []JSONEdge `json:"edges"`
}

// JSONNode represents a single Kubernetes resource in the graph.
type JSONNode struct {
	ID    string `json:"id"`
	Group string `json:"group"`
}

// JSONEdge represents a directed dependency between two resources.
type JSONEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// GenerateJSON produces an indented JSON string from the dependency map.
// The output is a graph object with separate "nodes" and "edges" arrays,
// suitable for consumption by jq, custom visualizers, or CI pipelines.
// Both arrays are always present (empty, never null), and only resources that
// take part in at least one edge are listed, matching the DOT and Mermaid output.
func GenerateJSON(deps map[string][]Edge) string {
	nodeIDs := connectedNodeIDs(deps)
	nodes := make([]JSONNode, len(nodeIDs))
	for i, id := range nodeIDs {
		nodes[i] = JSONNode{ID: id, Group: CategoryForNode(id)}
	}

	parents := make([]string, 0, len(deps))
	for p := range deps {
		parents = append(parents, p)
	}
	sort.Strings(parents)

	edges := make([]JSONEdge, 0)
	for _, parent := range parents {
		for _, edge := range deps[parent] {
			edges = append(edges, JSONEdge{
				From:   parent,
				To:     edge.ChildID,
				Reason: edge.Reason,
			})
		}
	}

	graph := JSONGraph{Nodes: nodes, Edges: edges}
	data, _ := json.MarshalIndent(graph, "", "  ")

	log.WithFields(log.Fields{
		"func":  "GenerateJSON",
		"nodes": len(nodes),
		"edges": len(edges),
	}).Debug("Generated JSON graph")

	return string(data)
}
