package dependency

import (
	"encoding/json"

	log "github.com/sirupsen/logrus"
)

// JSONGraph is the top-level structure emitted by GenerateJSON.
type JSONGraph struct {
	Nodes []JSONNode `json:"nodes"`
	Edges []JSONEdge `json:"edges"`
}

// JSONNode represents a single Kubernetes resource in the graph.
type JSONNode struct {
	ID    string `json:"id"` // Ref.ID
	Group string `json:"group"`
	// APIGroup is empty for the core group, and Namespace for a cluster-scoped kind.
	APIGroup  string `json:"apiGroup"`
	Namespace string `json:"namespace"`
	Declared  bool   `json:"declared"`
}

// JSONEdge represents a directed dependency between two resources.
type JSONEdge struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// GenerateJSON produces an indented JSON string from the graph.
// The output is a graph object with separate "nodes" and "edges" arrays,
// suitable for consumption by jq, custom visualizers, or CI pipelines.
// Both arrays are always present (empty, never null), and only resources that
// take part in at least one edge are listed, matching the DOT and Mermaid output.
func GenerateJSON(g *Graph) string {
	connected := g.Connected()
	nodes := make([]JSONNode, len(connected))
	for i, n := range connected {
		nodes[i] = JSONNode{
			ID:        n.ID(),
			Group:     categoryOf(n.Kind).key,
			APIGroup:  n.Group,
			Namespace: n.Namespace,
			Declared:  n.Declared,
		}
	}

	edges := make([]JSONEdge, 0, len(g.Edges))
	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			edges = append(edges, JSONEdge{From: e.From.ID(), To: e.To.ID(), Reason: r.Name})
		}
	}

	data, _ := json.MarshalIndent(JSONGraph{Nodes: nodes, Edges: edges}, "", "  ")

	log.WithFields(log.Fields{
		"func":  "GenerateJSON",
		"nodes": len(nodes),
		"edges": len(edges),
	}).Debug("Generated JSON graph")

	return string(data)
}
