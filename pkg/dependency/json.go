package dependency

import (
	"encoding/json"
	"log/slog"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

const (
	jsonSchemaVersion = 1
)

// JSONGraph is the top-level structure emitted by GenerateJSON.
type JSONGraph struct {
	SchemaVersion int        `json:"schemaVersion"`
	Nodes         []JSONNode `json:"nodes"`
	Edges         []JSONEdge `json:"edges"`
}

// JSONNode represents a single Kubernetes resource in the graph.
type JSONNode struct {
	ID   string `json:"id"` // Ref.ID
	Kind string `json:"kind"`
	// APIGroup is empty for the core group, and Namespace for a cluster-scoped kind.
	APIGroup  string `json:"apiGroup"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Category  string `json:"category"`
	Declared  bool   `json:"declared"`
}

// JSONEdge is one reason for a directed dependency between two resources.
type JSONEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Reason   string `json:"reason"`
	Optional bool   `json:"optional"`
}

// GenerateJSON produces an indented JSON document, ending in a newline, from
// the graph. The output is an object with separate "nodes" and "edges" arrays,
// suitable for consumption by jq, custom visualizers, or CI pipelines.
// Both arrays are always present (empty, never null), and only the nodes that
// Connected returns are listed, matching the DOT and Mermaid output.
func GenerateJSON(g *Graph) string {
	if g == nil {
		g = &Graph{}
	}
	connected := g.Connected()
	nodes := make([]JSONNode, len(connected))
	for i, n := range connected {
		nodes[i] = JSONNode{
			ID:        n.ID(),
			Kind:      n.Kind,
			APIGroup:  n.Group,
			Namespace: n.Namespace,
			Name:      n.Name,
			Category:  categoryOf(n.Kind).key,
			Declared:  n.Declared,
		}
	}

	edges := make([]JSONEdge, 0, len(g.Edges))
	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			edges = append(edges, JSONEdge{From: e.From.ID(), To: e.To.ID(), Reason: r.Name, Optional: r.Optional})
		}
	}

	data, _ := json.MarshalIndent(JSONGraph{SchemaVersion: jsonSchemaVersion, Nodes: nodes, Edges: edges}, "", "  ")

	slog.Debug("Generated JSON graph", "nodes", len(nodes), "edges", len(edges))

	return printable.JSON(string(data)) + "\n"
}
