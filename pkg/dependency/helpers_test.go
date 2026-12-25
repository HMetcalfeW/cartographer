package dependency_test

import (
	"cmp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

// dep is one edge as seen from its From node.
type dep struct{ ChildID, Reason string }

func build(objs ...*unstructured.Unstructured) *dependency.Graph {
	return dependency.Build(objs, dependency.Options{})
}

func buildYAML(t *testing.T, manifest string, opts dependency.Options) *dependency.Graph {
	t.Helper()
	objs, _, err := parser.ParseYAML([]byte(manifest))
	require.NoError(t, err)
	return dependency.Build(objs, opts)
}

// dependencies keys the edges of Build(objs) by parent, for manifests that write
// no namespace: IDs leave out "default", and any other namespace stays.
func dependencies(objs []*unstructured.Unstructured) map[string][]dep {
	short := func(r dependency.Ref) string { return strings.TrimPrefix(r.ID(), "default/") }
	deps := make(map[string][]dep)
	for _, e := range build(objs...).Edges {
		for _, r := range e.Reasons {
			deps[short(e.From)] = append(deps[short(e.From)], dep{short(e.To), r.Name})
		}
	}
	return deps
}

// edgeList writes every edge as "from -reason-> to", with "?" after an optional
// reason.
func edgeList(g *dependency.Graph) []string {
	var edges []string
	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			name := r.Name
			if r.Optional {
				name += "?"
			}
			edges = append(edges, e.From.ID()+" -"+name+"-> "+e.To.ID())
		}
	}
	return edges
}

func nodeIDs(g *dependency.Graph, declared bool) []string {
	var ids []string
	for _, n := range g.Nodes {
		if n.Declared == declared {
			ids = append(ids, n.ID())
		}
	}
	return ids
}

// classes holds the class that Build gives each reason of a selector or owner
// link.
var (
	classes = map[string]dependency.LinkClass{
		"selector":    dependency.SelectorLink,
		"podSelector": dependency.SelectorLink,
		"pdbSelector": dependency.SelectorLink,
		"ownerRef":    dependency.OwnerLink,
	}
)

// graphOf builds the graph that a map of "Kind/name" parents to children
// describes, in namespace "default" except for Cluster* kinds. A parent without
// children is a node without edges.
func graphOf(deps map[string][]dep) *dependency.Graph {
	ref := func(id string) dependency.Ref {
		kind, name, _ := strings.Cut(id, "/")
		r := dependency.Ref{Namespace: "default", Name: name, Kind: kind}
		if strings.HasPrefix(kind, "Cluster") {
			r.Namespace = ""
		}
		return r
	}
	byID := func(a, b dependency.Ref) int { return strings.Compare(a.ID(), b.ID()) }

	g := &dependency.Graph{}
	seen := map[dependency.Ref]bool{}
	add := func(r dependency.Ref) {
		if !seen[r] {
			seen[r] = true
			g.Nodes = append(g.Nodes, dependency.Node{Ref: r, Declared: true})
		}
	}
	for parent, children := range deps {
		add(ref(parent))
		for _, c := range children {
			add(ref(c.ChildID))
			g.Edges = append(g.Edges, dependency.Edge{
				From:    ref(parent),
				To:      ref(c.ChildID),
				Reasons: []dependency.Reason{{Name: c.Reason, Class: classes[c.Reason]}},
			})
		}
	}
	slices.SortFunc(g.Nodes, func(a, b dependency.Node) int { return byID(a.Ref, b.Ref) })
	slices.SortStableFunc(g.Edges, func(a, b dependency.Edge) int {
		return cmp.Or(byID(a.From, b.From), byID(a.To, b.To))
	})
	return g
}

func parseOne(t *testing.T, manifest string) *unstructured.Unstructured {
	t.Helper()
	objs, _, err := parser.ParseYAML([]byte(manifest))
	require.NoError(t, err)
	require.Len(t, objs, 1)
	return objs[0]
}

func parseAll(t *testing.T, manifest string) []*unstructured.Unstructured {
	t.Helper()
	objs, _, err := parser.ParseYAML([]byte(manifest))
	require.NoError(t, err)
	return objs
}
