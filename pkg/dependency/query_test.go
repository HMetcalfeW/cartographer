package dependency_test

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// linkGraph builds a graph from "a>b" edges and lone "a" nodes, all of one kind.
func linkGraph(links ...string) *dependency.Graph {
	deps := make(map[string][]dep)
	for _, link := range links {
		from, to, found := strings.Cut(link, ">")
		if found {
			deps["N/"+from] = append(deps["N/"+from], dep{"N/" + to, "uses"})
		} else if _, ok := deps["N/"+from]; !ok {
			deps["N/"+from] = nil
		}
	}
	return graphOf(deps)
}

// nodeRef returns the Ref of the node of g whose name is name.
func nodeRef(t *testing.T, g *dependency.Graph, name string) dependency.Ref {
	t.Helper()
	i := slices.IndexFunc(g.Nodes, func(n dependency.Node) bool { return n.Name == name })
	require.GreaterOrEqual(t, i, 0, "no node %s", name)
	return g.Nodes[i].Ref
}

// missingRef is a Ref that no graph here holds.
func missingRef() dependency.Ref { return patternRef("", "N", "default", "missing") }

func nodeNames(nodes []dependency.Node) string {
	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	return strings.Join(names, " ")
}

func edgeNames(edges []dependency.Edge) string {
	names := make([]string, len(edges))
	for i, e := range edges {
		names[i] = e.From.Name + ">" + e.To.Name
	}
	return strings.Join(names, " ")
}

func dropNames(names ...string) func(dependency.Node) bool {
	return func(n dependency.Node) bool { return slices.Contains(names, n.Name) }
}

// frozen returns a function that fails the test if g has changed since.
func frozen(t *testing.T, g *dependency.Graph) func() {
	t.Helper()
	nodes, edges, connected := slices.Clone(g.Nodes), edgeList(g), g.Connected()
	return func() {
		t.Helper()
		assert.Equal(t, nodes, g.Nodes, "input nodes changed")
		assert.Equal(t, edges, edgeList(g), "input edges changed")
		assert.Equal(t, connected, g.Connected(), "input roots changed")
	}
}

// assertSorted checks the order that Build gives a graph.
func assertSorted(t *testing.T, g *dependency.Graph) {
	t.Helper()
	assert.True(t, slices.IsSortedFunc(g.Nodes, func(a, b dependency.Node) int {
		return strings.Compare(a.ID(), b.ID())
	}), "nodes are not sorted")
	assert.True(t, slices.IsSortedFunc(g.Edges, func(a, b dependency.Edge) int {
		return strings.Compare(a.From.ID()+" "+a.To.ID(), b.From.ID()+" "+b.To.ID())
	}), "edges are not sorted")
}

// shop is two Deployments that share a ConfigMap, a Service in front of one and
// a ConfigMap that nothing uses. Secret "tls" is not in the input.
func shop() string {
	mounts := func(name, podSpec string) string {
		return object("apps/v1", "Deployment", name, "",
			"spec: {template: {metadata: {labels: {app: "+name+"}}, spec: {volumes: ["+podSpec+"]}}}")
	}
	return mounts("api", "{name: c, configMap: {name: shared}}, {name: t, secret: {secretName: tls}}") +
		mounts("worker", "{name: c, configMap: {name: shared}}") +
		object("v1", "ConfigMap", "shared", "") +
		object("v1", "ConfigMap", "lonely", "") +
		object("v1", "Service", "front", "", "spec: {selector: {app: api}}")
}

func TestNeighborhood(t *testing.T) {
	chain := []string{"a>b", "b>c", "c>d", "d>e"}
	tests := []struct {
		name          string
		links         []string
		roots         []string
		depth         int
		nodes, edges  string
		connectedWant string
	}{
		{"depth 0", chain, []string{"c"}, 0, "c", "", "c"},
		{"depth 1", chain, []string{"c"}, 1, "b c d", "b>c c>d", "b c d"},
		{"depth 2", chain, []string{"c"}, 2, "a b c d e", "a>b b>c c>d d>e", "a b c d e"},
		{"depth past the ends", chain, []string{"c"}, 100, "a b c d e", "a>b b>c c>d d>e", "a b c d e"},
		{"siblings are not reached", []string{"a>cm", "b>cm"}, []string{"a"}, 5, "a cm", "a>cm", "a cm"},
		{"children of a parent are not reached", []string{"p>a", "p>b"}, []string{"a"}, 5, "a p", "p>a", "a p"},
		{"every edge between the kept", []string{"r>x", "r>y", "x>y"}, []string{"r"}, 1, "r x y", "r>x r>y x>y", "r x y"},
		{"an edge from behind to ahead", []string{"p>r", "r>c", "p>c"}, []string{"r"}, 1, "c p r", "p>c p>r r>c", "c p r"},
		{"depth is the shortest way", []string{"r>a", "a>b", "r>b", "b>c"}, []string{"r"}, 2, "a b c r", "a>b b>c r>a r>b", "a b c r"},
		{"two roots", chain, []string{"a", "e"}, 1, "a b d e", "a>b d>e", "a b d e"},
		{"a cycle", []string{"a>b", "b>c", "c>a"}, []string{"a"}, 1, "a b c", "a>b b>c c>a", "a b c"},
		{"a cycle at depth 0", []string{"a>b", "b>a"}, []string{"a"}, 0, "a", "", "a"},
		{"a self edge", []string{"a>a", "a>b"}, []string{"a"}, 0, "a", "a>a", "a"},
		// The forward walk reaches x first, and the backward walk must still
		// go through it.
		{"the walks do not block each other", []string{"r>x", "x>r", "y>x"}, []string{"r"}, 2, "r x y", "r>x x>r y>x", "r x y"},
		{"a root without edges", []string{"a>b", "z"}, []string{"z"}, 3, "z", "", "z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := linkGraph(tt.links...)
			roots := make([]dependency.Ref, len(tt.roots))
			for i, name := range tt.roots {
				roots[i] = nodeRef(t, g, name)
			}
			unchanged := frozen(t, g)

			sub := g.Neighborhood(roots, tt.depth)

			assert.Equal(t, tt.nodes, nodeNames(sub.Nodes))
			assert.Equal(t, tt.edges, edgeNames(sub.Edges))
			assert.Equal(t, tt.connectedWant, nodeNames(sub.Connected()))
			assertSorted(t, sub)
			unchanged()
		})
	}
}

func TestNeighborhood_RootsNotInTheGraph(t *testing.T) {
	g := linkGraph("a>b")
	unchanged := frozen(t, g)

	for name, roots := range map[string][]dependency.Ref{
		"no roots":     nil,
		"missing root": {missingRef()},
	} {
		t.Run(name, func(t *testing.T) {
			sub := g.Neighborhood(roots, 3)
			assert.Empty(t, sub.Nodes)
			assert.Empty(t, sub.Edges)
			assert.Empty(t, sub.Connected())
		})
	}
	t.Run("beside a root that is", func(t *testing.T) {
		sub := g.Neighborhood([]dependency.Ref{missingRef(), nodeRef(t, g, "a")}, 1)
		assert.Equal(t, "a b", nodeNames(sub.Nodes))
		assert.Equal(t, "a b", nodeNames(sub.Connected()))
	})
	unchanged()
}

func TestNeighborhood_Connected(t *testing.T) {
	g := linkGraph("a>b", "z")
	z := []dependency.Ref{nodeRef(t, g, "z")}

	lone := g.Neighborhood(z, 1)
	assert.Equal(t, "z", nodeNames(lone.Connected()))
	assert.Equal(t, "a b", nodeNames(g.Connected()), "the graph it came from")
	assert.Equal(t, "a b", nodeNames(g.Without(dropNames()).Connected()), "another graph from it")

	t.Run("a new neighbourhood has its own roots", func(t *testing.T) {
		g := linkGraph("a>b")
		first := g.Neighborhood([]dependency.Ref{nodeRef(t, g, "a")}, 1)
		second := first.Neighborhood([]dependency.Ref{nodeRef(t, g, "b")}, 0)
		assert.Equal(t, "b", nodeNames(second.Connected()))
		assert.Equal(t, "a b", nodeNames(first.Connected()))
	})
}

func TestGraph_References_DerivedGraphs(t *testing.T) {
	g := buildYAML(t, shop(), dependency.Options{})
	api, tls := nodeRef(t, g, "api"), nodeRef(t, g, "tls")
	want := g.References(api, tls, "volume")
	require.NotEmpty(t, want)

	for name, sub := range map[string]*dependency.Graph{
		"without": g.Without(dropNames("lonely")),
		"around":  g.Neighborhood([]dependency.Ref{api}, 1),
		"both":    g.Without(dropNames("lonely")).Neighborhood([]dependency.Ref{api}, 1),
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, want, sub.References(api, tls, "volume"))
			assert.Empty(t, sub.References(api, tls, "envFrom"))
		})
	}
}

// A root without an edge has to reach every generator, not only Connected.
func TestNeighborhood_EveryFormat(t *testing.T) {
	g := buildYAML(t, shop(), dependency.Options{})

	t.Run("a root that nothing links", func(t *testing.T) {
		sub := g.Neighborhood([]dependency.Ref{nodeRef(t, g, "lonely")}, 1)
		require.Empty(t, sub.Edges)
		assertInEveryFormat(t, sub, "ConfigMap/lonely")
		assertInNoFormat(t, sub, "api", "worker", "shared", "front", "tls")
		assertInNoFormat(t, g, "ConfigMap/lonely")
	})

	t.Run("a linked root at depth 0", func(t *testing.T) {
		sub := g.Neighborhood([]dependency.Ref{nodeRef(t, g, "api")}, 0)
		require.Empty(t, sub.Edges)
		assertInEveryFormat(t, sub, "Deployment/api")
		assertInNoFormat(t, sub, "worker", "shared", "front", "tls", "lonely")
	})

	t.Run("a shared ConfigMap", func(t *testing.T) {
		sub := g.Neighborhood([]dependency.Ref{nodeRef(t, g, "api")}, 1)
		assertInEveryFormat(t, sub, "Deployment/api", "ConfigMap/shared", "Secret/tls", "Service/front")
		assertInNoFormat(t, sub, "Deployment/worker", "lonely")
	})
}

func TestNeighborhood_Object(t *testing.T) {
	g := buildYAML(t, shop(), dependency.Options{})
	api, tls := nodeRef(t, g, "api"), nodeRef(t, g, "tls")
	require.NotNil(t, g.Object(api))

	sub := g.Neighborhood([]dependency.Ref{api}, 1)

	assert.Same(t, g.Object(api), sub.Object(api))
	assert.Nil(t, sub.Object(tls), "undeclared")
	assert.Equal(t, edgeList(g.Without(dropNames("worker", "lonely"))), edgeList(sub), "reasons are kept")
}

func TestWithout(t *testing.T) {
	tests := []struct {
		name         string
		links        []string
		drop         []string
		nodes, edges string
	}{
		{"nothing", []string{"a>b", "z"}, nil, "a b z", "a>b"},
		{"a referring node", []string{"a>b", "b>c"}, []string{"a"}, "b c", "b>c"},
		{"a referenced node", []string{"a>b", "b>c"}, []string{"c"}, "a b", "a>b"},
		{"a middle node", []string{"a>b", "b>c"}, []string{"b"}, "a c", ""},
		{"a node in a cycle", []string{"a>b", "b>c", "c>a"}, []string{"b"}, "a c", "c>a"},
		{"a whole cycle", []string{"a>b", "b>a"}, []string{"a", "b"}, "", ""},
		{"a node with a self edge", []string{"a>a", "a>b"}, []string{"a"}, "b", ""},
		{"a name not in the graph", []string{"a>b"}, []string{"missing"}, "a b", "a>b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := linkGraph(tt.links...)
			unchanged := frozen(t, g)

			sub := g.Without(dropNames(tt.drop...))

			assert.Equal(t, tt.nodes, nodeNames(sub.Nodes))
			assert.Equal(t, tt.edges, edgeNames(sub.Edges))
			assertSorted(t, sub)
			unchanged()
		})
	}
}

func TestWithout_Undeclared(t *testing.T) {
	// Both Deployments mount Secret "s", which is not in the input.
	g := buildYAML(t, mounting("")+
		object("apps/v1", "Deployment", "job", "", "spec: {template: {spec: {volumes: [{secret: {secretName: s}}]}}}"),
		dependency.Options{})
	require.Equal(t, []string{"default/Secret/s"}, nodeIDs(g, false))
	unchanged := frozen(t, g)

	t.Run("kept while something refers to it", func(t *testing.T) {
		sub := g.Without(dropNames("web"))
		assert.Equal(t, []string{"default/Deployment/job -volume-> default/Secret/s"}, edgeList(sub))
		assert.Equal(t, []string{"default/Secret/s"}, nodeIDs(sub, false))
	})
	t.Run("removed with its last edge", func(t *testing.T) {
		sub := g.Without(dropNames("web", "job"))
		assert.Empty(t, sub.Nodes)
		assert.Empty(t, sub.Edges)
	})
	t.Run("removed one call at a time", func(t *testing.T) {
		sub := g.Without(dropNames("web")).Without(dropNames("job"))
		assert.Empty(t, sub.Nodes)
	})
	t.Run("a declared node stays without edges", func(t *testing.T) {
		sub := g.Without(dropNames("s"))
		assert.Equal(t, "job web", nodeNames(sub.Nodes))
		assert.Empty(t, sub.Connected())
	})
	t.Run("an undeclared owner", func(t *testing.T) {
		owned := "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n" +
			"  ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: rs}]\n"
		g := buildYAML(t, owned, dependency.Options{})
		require.Equal(t, "p rs", nodeNames(g.Nodes))
		assert.Empty(t, g.Without(dropNames("p")).Nodes)
	})
	t.Run("one that never had an edge stays", func(t *testing.T) {
		alone := g.Neighborhood([]dependency.Ref{nodeRef(t, g, "s")}, 0)
		sub := alone.Without(dropNames("web"))
		assert.Equal(t, "s", nodeNames(sub.Connected()))
	})
	unchanged()
}

// The result of each of Neighborhood and Without is an input to the other.
func TestWithout_Neighborhood(t *testing.T) {
	g := linkGraph("a>b", "b>c", "c>d", "z")
	b := []dependency.Ref{nodeRef(t, g, "b")}

	t.Run("roots are carried over", func(t *testing.T) {
		around := g.Neighborhood(b, 1)
		unchanged := frozen(t, around)

		sub := around.Without(dropNames("a", "c"))

		assert.Equal(t, "b", nodeNames(sub.Nodes))
		assert.Equal(t, "b", nodeNames(sub.Connected()))
		unchanged()
	})
	t.Run("a dropped root is gone", func(t *testing.T) {
		sub := g.Neighborhood(b, 1).Without(dropNames("b"))
		assert.Equal(t, "a c", nodeNames(sub.Nodes))
		assert.Empty(t, sub.Connected())
	})
	t.Run("an undeclared root goes with its last edge", func(t *testing.T) {
		g := buildYAML(t, mounting(""), dependency.Options{})
		around := g.Neighborhood([]dependency.Ref{nodeRef(t, g, "s")}, 1)
		assert.Empty(t, around.Without(dropNames("web")).Nodes)
	})
	t.Run("a neighbourhood does not walk through a dropped node", func(t *testing.T) {
		without := g.Without(dropNames("c"))
		unchanged := frozen(t, without)

		sub := without.Neighborhood(b, 5)

		assert.Equal(t, "a b", nodeNames(sub.Nodes))
		assert.Equal(t, "a>b", edgeNames(sub.Edges))
		unchanged()
	})
	t.Run("a dropped root has no neighbourhood", func(t *testing.T) {
		assert.Empty(t, g.Without(dropNames("b")).Neighborhood(b, 5).Nodes)
	})
}

func TestWithout_Object(t *testing.T) {
	g := buildYAML(t, shop(), dependency.Options{})
	api := nodeRef(t, g, "api")
	require.NotNil(t, g.Object(api))

	sub := g.Without(dropNames("worker"))

	assert.Same(t, g.Object(api), sub.Object(api))
	assert.Same(t, g.Object(api), sub.Neighborhood([]dependency.Ref{api}, 1).Object(api))
	assertInEveryFormat(t, sub, "Deployment/api", "ConfigMap/shared")
	assertInNoFormat(t, sub, "Deployment/worker")
}

func TestPath(t *testing.T) {
	tests := []struct {
		name     string
		links    []string
		from, to string
		want     string // "nil" for no path
	}{
		{"one edge", []string{"a>b"}, "a", "b", "a>b"},
		{"a chain", []string{"a>b", "b>c", "c>d"}, "a", "d", "a>b b>c c>d"},
		{"the shorter of two", []string{"a>b", "b>c", "c>z", "a>y", "y>z"}, "a", "z", "a>y y>z"},
		{"a direct edge after a longer way", []string{"a>b", "b>z", "a>z"}, "a", "z", "a>z"},
		{"equal lengths, first edge wins", []string{"a>c", "c>z", "a>b", "b>z"}, "a", "z", "a>b b>z"},
		{"equal lengths that part later", []string{"a>b", "b>d", "b>c", "c>z", "d>z"}, "a", "z", "a>b b>c c>z"},
		{"against edge direction", []string{"a>b", "b>c"}, "c", "a", "nil"},
		{"through a shared node", []string{"a>cm", "b>cm"}, "a", "b", "nil"},
		{"not connected", []string{"a>b", "z"}, "a", "z", "nil"},
		{"round a cycle", []string{"a>b", "b>c", "c>a"}, "c", "b", "c>a a>b"},
		{"a cycle without the target", []string{"a>b", "b>a", "z"}, "a", "z", "nil"},
		{"a self edge on the way", []string{"a>a", "a>b", "b>b", "b>c"}, "a", "c", "a>b b>c"},
		{"from a node to itself", []string{"a>b", "b>a"}, "a", "a", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := linkGraph(tt.links...)
			unchanged := frozen(t, g)

			got := g.Path(nodeRef(t, g, tt.from), nodeRef(t, g, tt.to))

			if tt.want == "nil" {
				assert.Nil(t, got)
			} else {
				require.NotNil(t, got)
				assert.Equal(t, tt.want, edgeNames(got))
			}
			unchanged()
		})
	}
}

func TestPath_NotInTheGraph(t *testing.T) {
	g := linkGraph("a>b")
	a := nodeRef(t, g, "a")

	assert.Nil(t, g.Path(a, missingRef()))
	assert.Nil(t, g.Path(missingRef(), a))
	assert.Nil(t, (&dependency.Graph{}).Path(a, missingRef()))
	assert.Equal(t, []dependency.Edge{}, g.Path(missingRef(), missingRef()))
}

func TestPath_Reasons(t *testing.T) {
	g := buildYAML(t, shop(), dependency.Options{})

	got := g.Path(nodeRef(t, g, "front"), nodeRef(t, g, "tls"))

	require.Len(t, got, 2)
	assert.Equal(t, []dependency.Reason{{Name: "selector", Class: dependency.SelectorLink}}, got[0].Reasons)
	assert.Equal(t, []dependency.Reason{{Name: "volume"}}, got[1].Reasons)
}

// largeGraph has nodes in one cycle, each with an edge to the next fanOut.
func largeGraph(nodes, fanOut int) *dependency.Graph {
	ref := func(i int) dependency.Ref { return patternRef("", "N", "default", fmt.Sprintf("n%05d", i%nodes)) }
	g := &dependency.Graph{}
	for i := range nodes {
		g.Nodes = append(g.Nodes, dependency.Node{Ref: ref(i), Declared: i%2 == 0})
		for step := 1; step <= fanOut; step++ {
			g.Edges = append(g.Edges, dependency.Edge{From: ref(i), To: ref(i + step)})
		}
	}
	return g
}

// Each operation is timed once on a large graph and ten times over on a graph a
// tenth of the size. Linear work takes about as long either way, and quadratic
// work ten times longer on the large graph. A busy machine can stall either
// side, so a ratio over the limit is measured again for as long as patience
// lasts, and only the fastest of each side counts.
func TestPath_LargeGraph(t *testing.T) {
	const nodes, fanOut, scale, limit, patience = 5000, 5, 10, 4, time.Minute
	small, large := largeGraph(nodes/scale, fanOut), largeGraph(nodes, fanOut)
	require.Len(t, large.Edges, nodes*fanOut)
	pattern, err := dependency.ParsePattern("default/n/*[02468]")
	require.NoError(t, err)

	for _, tt := range []struct {
		name string
		run  func(t *testing.T, g *dependency.Graph)
	}{
		{"Pattern", func(t *testing.T, g *dependency.Graph) {
			t.Helper()
			matched := 0
			for _, n := range g.Nodes {
				if pattern.Matches(n.Ref) {
					matched++
				}
			}
			assert.Equal(t, len(g.Nodes)/2, matched)
		}},
		{"Without", func(t *testing.T, g *dependency.Graph) {
			t.Helper()
			sub := g.Without(func(n dependency.Node) bool { return pattern.Matches(n.Ref) })
			assert.Len(t, sub.Nodes, len(g.Nodes)/2)
		}},
		{"Neighborhood", func(t *testing.T, g *dependency.Graph) {
			t.Helper()
			sub := g.Neighborhood([]dependency.Ref{g.Nodes[0].Ref}, len(g.Nodes))
			assert.Len(t, sub.Edges, len(g.Edges))
		}},
		{"Path", func(t *testing.T, g *dependency.Graph) {
			t.Helper()
			last := len(g.Nodes) - 1
			assert.Len(t, g.Path(g.Nodes[0].Ref, g.Nodes[last].Ref), (last+fanOut-1)/fanOut)
		}},
		{"Connected", func(t *testing.T, g *dependency.Graph) {
			t.Helper()
			assert.Len(t, g.Connected(), len(g.Nodes))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			timed := func(g *dependency.Graph, times int) time.Duration {
				runtime.GC()
				start := time.Now()
				for range times {
					tt.run(t, g)
				}
				return time.Since(start)
			}
			begin := time.Now()
			base, took := timed(small, scale), timed(large, 1)
			for took > limit*base && time.Since(begin) < patience {
				base, took = min(base, timed(small, scale)), min(took, timed(large, 1))
			}
			t.Logf("%s took %s, ten small runs %s, ratio %.2f", tt.name, took, base, float64(took)/float64(base))
			assert.LessOrEqual(t, took, limit*base)
		})
	}
}
