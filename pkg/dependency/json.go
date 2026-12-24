package dependency

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"unicode/utf16"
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

	return PrintableJSON(string(data)) + "\n"
}

// PrintableJSON writes as \u escapes the runes of an encoded JSON document that
// strconv.IsPrint rejects: of those from DEL up, encoding/json escapes only
// U+2028 and U+2029, and a terminal may obey the raw ones. It also writes the
// "[" of "##[" so, which the GitHub runner reads as a command anywhere in a
// line. The document decodes to the same text. It must be ASCII outside its
// strings, as what encoding/json writes is.
func PrintableJSON(doc string) string {
	var b strings.Builder
	for _, r := range doc {
		// Below DEL, the only unprintable runes left are the line breaks between
		// tokens.
		if r < 0x7f || strconv.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		for _, unit := range utf16.AppendRune(nil, r) {
			fmt.Fprintf(&b, `\u%04x`, unit)
		}
	}
	return strings.ReplaceAll(b.String(), "##[", `##\u005b`)
}
