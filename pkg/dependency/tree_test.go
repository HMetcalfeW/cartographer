package dependency_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// shopYAML is the manifest behind the sample in the plan: a shared Deployment,
// a missing optional Secret and two resources without links.
const shopYAML = `
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata: {name: web}
spec:
  scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: web}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec:
  template:
    metadata:
      labels: {app: web}
    spec:
      serviceAccountName: web
      volumes:
        - name: config
          configMap: {name: web-config}
        - name: tls
          secret: {secretName: web-tls, optional: true}
      containers:
        - name: web
          envFrom:
            - configMapRef: {name: web-config}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: web-config}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: web}
---
apiVersion: v1
kind: Service
metadata: {name: web}
spec:
  selector: {app: web}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  rules:
    - http:
        paths:
          - backend:
              service: {name: web}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: unused}
---
apiVersion: v1
kind: Secret
metadata: {name: unused}
`

// ref returns the Ref that graphOf gives to "Kind/name".
func ref(id string) dependency.Ref {
	kind, name, _ := strings.Cut(id, "/")
	r := dependency.Ref{Namespace: "default", Name: name, Kind: kind}
	return r
}

// to is an edge to child with the reason "r".
func to(child ...string) []dep {
	deps := make([]dep, len(child))
	for i, c := range child {
		deps[i] = dep{c, "r"}
	}
	return deps
}

// lines joins the expected lines of an output, each ended by a newline.
func lines(l ...string) string { return strings.Join(l, "\n") + "\n" }

func TestGenerateTree_Sample(t *testing.T) {
	g := buildYAML(t, shopYAML, dependency.Options{})

	assert.Equal(t, lines(
		"shop (namespace default) · 8 resources · 6 links",
		"",
		"HorizontalPodAutoscaler/web",
		"└─ Deployment/web                    scaleTargetRef",
		"   ├─ ConfigMap/web-config           envFrom, volume",
		"   ├─ Secret/web-tls (not in input)  volume?",
		"   └─ ServiceAccount/web             serviceAccount",
		"Ingress/web",
		"└─ Service/web                       ingressBackend",
		"   └─ Deployment/web (*)             selector",
		"",
		"(*) shown above",
		"2 resources have no links and are not shown",
	), dependency.GenerateTree(g, dependency.TreeOptions{Title: "shop"}))
}

func TestGenerateTree_TwoNamespaces(t *testing.T) {
	g := buildYAML(t, twoNamespacesYAML, dependency.Options{})

	assert.Equal(t, lines(
		"app (2 namespaces) · 3 resources · 3 links",
		"",
		"ClusterRoleBinding/read",
		"└─ ClusterRole/view (not in input)        roleRef",
		"one/Deployment/web",
		"└─ one/ServiceAccount/web (not in input)  serviceAccount",
		"two/Deployment/web",
		"└─ two/ServiceAccount/web (not in input)  serviceAccount",
	), dependency.GenerateTree(g, dependency.TreeOptions{Title: "app"}))
}

func TestGenerateTree_Header(t *testing.T) {
	clusterScoped := graphOf(map[string][]dep{"ClusterRoleBinding/b": to("ClusterRole/r")})
	namespaced := graphOf(map[string][]dep{"A/a": to("B/b")})
	// The only node outside "default" has no links.
	unlinkedElsewhere := graphOf(map[string][]dep{"A/a": to("B/b")})
	other := dependency.Ref{Namespace: "zoo", Name: "z", Kind: "C"}
	unlinkedElsewhere.Nodes = append(unlinkedElsewhere.Nodes, dependency.Node{Ref: other, Declared: true})

	tests := []struct {
		name  string
		graph *dependency.Graph
		title string
		want  string
	}{
		{"title and namespace", namespaced, "shop", "shop (namespace default) · 2 resources · 1 link"},
		{"no title", namespaced, "", "(namespace default) · 2 resources · 1 link"},
		{"no namespaced node", clusterScoped, "shop", "shop · 2 resources · 1 link"},
		{"no title or namespaced node", clusterScoped, "", "2 resources · 1 link"},
		{"namespace of an unlinked node", unlinkedElsewhere, "", "(2 namespaces) · 3 resources · 1 link"},
		{"one of each", graphOf(map[string][]dep{"A/a": to("A/a")}), "", "(namespace default) · 1 resource · 1 link"},
		{"none and one", graphOf(map[string][]dep{"A/a": nil}), "", "(namespace default) · 1 resource · 0 links"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header, _, _ := strings.Cut(dependency.GenerateTree(tt.graph, dependency.TreeOptions{Title: tt.title}), "\n")
			assert.Equal(t, tt.want, header)
		})
	}

	t.Run("names agree with the namespace count", func(t *testing.T) {
		assert.Contains(t, dependency.GenerateTree(unlinkedElsewhere, dependency.TreeOptions{}),
			"\ndefault/A/a\n└─ default/B/b")
	})
}

func TestGenerateTree_Shapes(t *testing.T) {
	tests := []struct {
		name string
		deps map[string][]dep
		want string
	}{
		{
			name: "cycle prints once and marks the repeat",
			deps: map[string][]dep{"K/a": to("K/b"), "K/b": to("K/a")},
			want: lines(
				"K/a",
				"└─ K/b         r",
				"   └─ K/a (*)  r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "self reference",
			deps: map[string][]dep{"K/a": to("K/a")},
			want: lines(
				"K/a",
				"└─ K/a (*)  r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "two separate cycles",
			deps: map[string][]dep{"K/c": to("K/d"), "K/d": to("K/c"), "K/a": to("K/b"), "K/b": to("K/a")},
			want: lines(
				"K/a",
				"└─ K/b         r",
				"   └─ K/a (*)  r",
				"K/c",
				"└─ K/d         r",
				"   └─ K/c (*)  r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "a cycle reached from an ordinary root has no root of its own",
			deps: map[string][]dep{"K/root": to("K/a"), "K/a": to("K/b"), "K/b": to("K/a")},
			want: lines(
				"K/root",
				"└─ K/a            r",
				"   └─ K/b         r",
				"      └─ K/a (*)  r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "roots of cycles and of single nodes are in ID order together",
			deps: map[string][]dep{"K/a": to("K/y"), "K/c": to("K/d"), "K/d": to("K/c"), "K/e": to("K/x")},
			want: lines(
				"K/a",
				"└─ K/y         r",
				"K/c",
				"└─ K/d         r",
				"   └─ K/c (*)  r",
				"K/e",
				"└─ K/x         r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "a node below a cycle is no root, whatever its ID",
			deps: map[string][]dep{"K/b": to("K/c"), "K/c": to("K/a", "K/b")},
			want: lines(
				"K/b",
				"└─ K/c         r",
				"   ├─ K/a      r",
				"   └─ K/b (*)  r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "a StatefulSet and its headless Service give one root",
			deps: map[string][]dep{
				"Service/db":     {{"StatefulSet/db", "selector"}},
				"StatefulSet/db": {{"ConfigMap/a", "volume"}, {"Service/db", "serviceName"}},
			},
			want: lines(
				"Service/db",
				"└─ StatefulSet/db     selector",
				"   ├─ ConfigMap/a     volume",
				"   └─ Service/db (*)  serviceName",
				"",
				"(*) shown above",
			),
		},
		{
			name: "two cycles joined by an edge give one root",
			deps: map[string][]dep{
				"K/a": to("K/b"), "K/b": to("K/a"),
				"K/c": to("K/d"), "K/d": to("K/a", "K/c"),
			},
			want: lines(
				"K/c",
				"└─ K/d               r",
				"   ├─ K/a            r",
				"   │  └─ K/b         r",
				"   │     └─ K/a (*)  r",
				"   └─ K/c (*)        r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "two parents share a child and its subtree",
			deps: map[string][]dep{"K/a": to("K/shared"), "K/b": to("K/shared"), "K/shared": to("K/leaf")},
			want: lines(
				"K/a",
				"└─ K/shared      r",
				"   └─ K/leaf     r",
				"K/b",
				"└─ K/shared (*)  r",
				"",
				"(*) shown above",
			),
		},
		{
			name: "trunks of open ancestors are drawn through deep nesting",
			deps: map[string][]dep{
				"K/a":  to("K/b", "K/z"),
				"K/b":  to("K/c", "K/y"),
				"K/c":  to("K/d", "K/x"),
				"K/d":  to("K/e"),
				"K/x":  to("K/x1"),
				"K/z":  to("K/z1"),
				"K/z1": to("K/z2"),
			},
			want: lines(
				"K/a",
				"├─ K/b            r",
				"│  ├─ K/c         r",
				"│  │  ├─ K/d      r",
				"│  │  │  └─ K/e   r",
				"│  │  └─ K/x      r",
				"│  │     └─ K/x1  r",
				"│  └─ K/y         r",
				"└─ K/z            r",
				"   └─ K/z1        r",
				"      └─ K/z2     r",
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want,
				dependency.GenerateTree(graphOf(tt.deps), dependency.TreeOptions{Bare: true}))
		})
	}
}

func TestGenerateTree_Reasons(t *testing.T) {
	g := graphOf(map[string][]dep{"K/a": to("K/b")})
	g.Edges[0].Reasons = []dependency.Reason{{Name: "env", Optional: true}, {Name: "envFrom"}, {Name: "volume", Optional: true}}

	assert.Equal(t, lines(
		"K/a",
		"└─ K/b  env?, envFrom, volume?",
	), dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
}

func TestGenerateTree_Undeclared(t *testing.T) {
	g := graphOf(map[string][]dep{"K/a": to("K/gone"), "K/b": to("K/gone")})
	for i := range g.Nodes {
		g.Nodes[i].Declared = g.Nodes[i].Ref != ref("K/gone")
	}

	t.Run("marked on the repeat too", func(t *testing.T) {
		assert.Equal(t, lines(
			"K/a",
			"└─ K/gone (not in input)      r",
			"K/b",
			"└─ K/gone (not in input) (*)  r",
			"",
			"(*) shown above",
		), dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
	})

	t.Run("can be a root of an inverted tree", func(t *testing.T) {
		assert.Equal(t, lines(
			"K/gone (not in input)",
			"├─ K/a                 r",
			"└─ K/b                 r",
		), dependency.GenerateTree(g, dependency.TreeOptions{
			Roots: []dependency.Ref{ref("K/gone")}, Invert: true, Bare: true,
		}))
	})
}

func TestGenerateTree_ColumnAlignsByRunes(t *testing.T) {
	g := graphOf(map[string][]dep{"K/root": to("K/a", "K/ünïcödé", "K/日本語-設定")})

	assert.Equal(t, lines(
		"K/root",
		"├─ K/a        r",
		"├─ K/ünïcödé  r",
		"└─ K/日本語-設定   r",
	), dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
}

// whyGraph is the graph behind the "why" sample in the plan.
func whyGraph() *dependency.Graph {
	return graphOf(map[string][]dep{
		"CronJob/backup":              {{"Secret/db-creds", "envFrom"}},
		"Deployment/api":              {{"Secret/db-creds", "env"}},
		"HorizontalPodAutoscaler/api": {{"Deployment/api", "scaleTargetRef"}},
		"Service/api":                 {{"Deployment/api", "selector"}},
		"Ingress/shop":                {{"Service/api", "ingressBackend"}},
		"ConfigMap/unused":            nil,
	})
}

func TestGenerateTree_Invert(t *testing.T) {
	want := lines(
		"Secret/db-creds",
		"├─ CronJob/backup                  envFrom",
		"└─ Deployment/api                  env",
		"   ├─ HorizontalPodAutoscaler/api  scaleTargetRef",
		"   └─ Service/api                  selector",
		"      └─ Ingress/shop              ingressBackend",
	)

	t.Run("one root", func(t *testing.T) {
		assert.Equal(t, want, dependency.GenerateTree(whyGraph(), dependency.TreeOptions{
			Roots: []dependency.Ref{ref("Secret/db-creds")}, Invert: true, Bare: true,
		}))
	})

	t.Run("without roots starts where nothing is depended on further", func(t *testing.T) {
		assert.Equal(t, want,
			dependency.GenerateTree(whyGraph(), dependency.TreeOptions{Invert: true, Bare: true}))
	})

	t.Run("finds the roots of cycles on the reversed edges", func(t *testing.T) {
		g := graphOf(map[string][]dep{"K/a": to("K/b"), "K/b": to("K/c"), "K/c": to("K/b")})

		assert.Equal(t, lines(
			"K/b",
			"├─ K/a         r",
			"└─ K/c         r",
			"   └─ K/b (*)  r",
			"",
			"(*) shown above",
		), dependency.GenerateTree(g, dependency.TreeOptions{Invert: true, Bare: true}))
	})

	t.Run("does not walk forwards", func(t *testing.T) {
		assert.Equal(t, lines("Ingress/shop"), dependency.GenerateTree(whyGraph(), dependency.TreeOptions{
			Roots: []dependency.Ref{ref("Ingress/shop")}, Invert: true, Bare: true,
		}))
	})
}

func TestGenerateTree_Roots(t *testing.T) {
	g := graphOf(map[string][]dep{"K/a": to("K/b"), "K/c": to("K/d"), "K/alone": nil})

	tests := []struct {
		name  string
		roots []dependency.Ref
		want  string
	}{
		{
			name:  "printed in the order given, the rest left out",
			roots: []dependency.Ref{ref("K/c"), ref("K/a")},
			want: lines(
				"(namespace default) · 5 resources · 2 links",
				"",
				"K/c",
				"└─ K/d  r",
				"K/a",
				"└─ K/b  r",
				"",
				"1 resource has no links and is not shown",
			),
		},
		{
			name:  "a root without edges is shown and not counted as hidden",
			roots: []dependency.Ref{ref("K/alone")},
			want: lines(
				"(namespace default) · 5 resources · 2 links",
				"",
				"K/alone",
			),
		},
		{
			name:  "a root that is not in the graph is left out",
			roots: []dependency.Ref{ref("K/missing"), ref("K/b")},
			want: lines(
				"(namespace default) · 5 resources · 2 links",
				"",
				"K/b",
				"",
				"1 resource has no links and is not shown",
			),
		},
		{
			name:  "no root in the graph",
			roots: []dependency.Ref{ref("K/missing")},
			want: lines(
				"(namespace default) · 5 resources · 2 links",
				"",
				"1 resource has no links and is not shown",
			),
		},
		{
			name:  "a root given twice",
			roots: []dependency.Ref{ref("K/a"), ref("K/a")},
			want: lines(
				"(namespace default) · 5 resources · 2 links",
				"",
				"K/a",
				"└─ K/b   r",
				"K/a (*)",
				"",
				"(*) shown above",
				"1 resource has no links and is not shown",
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, dependency.GenerateTree(g, dependency.TreeOptions{Roots: tt.roots}))
		})
	}
}

func TestGenerateTree_Negative(t *testing.T) {
	linked := graphOf(map[string][]dep{"K/a": to("K/b")})

	t.Run("no repeat footer and no unlinked footer", func(t *testing.T) {
		assert.Equal(t, lines(
			"(namespace default) · 2 resources · 1 link",
			"",
			"K/a",
			"└─ K/b  r",
		), dependency.GenerateTree(linked, dependency.TreeOptions{}))
	})

	t.Run("empty title leaves no leading space", func(t *testing.T) {
		assert.True(t, strings.HasPrefix(dependency.GenerateTree(linked, dependency.TreeOptions{}), "(namespace"))
	})

	t.Run("bare has no header and no unlinked count", func(t *testing.T) {
		g := buildYAML(t, shopYAML, dependency.Options{})
		out := dependency.GenerateTree(g, dependency.TreeOptions{Title: "shop", Bare: true})

		assert.True(t, strings.HasPrefix(out, "HorizontalPodAutoscaler/web\n"), "starts with the first root: %q", out)
		assert.True(t, strings.HasSuffix(out, "selector\n\n(*) shown above\n"), "ends with the repeat footer: %q", out)
		assert.NotContains(t, out, "resources")
	})

	t.Run("excluded kind does not appear", func(t *testing.T) {
		g := buildYAML(t, shopYAML, dependency.Options{}).
			Without(func(n dependency.Node) bool { return n.Kind == "Secret" })
		out := dependency.GenerateTree(g, dependency.TreeOptions{})

		assert.NotContains(t, out, "Secret/")
		assert.Contains(t, out, "(namespace default) · 7 resources · 5 links\n")
		assert.Contains(t, out, "\n1 resource has no links and is not shown\n")
	})

	t.Run("same output on every run", func(t *testing.T) {
		want := dependency.GenerateTree(buildYAML(t, shopYAML, dependency.Options{}), dependency.TreeOptions{})
		for range 20 {
			g := buildYAML(t, shopYAML, dependency.Options{})
			require.Equal(t, want, dependency.GenerateTree(g, dependency.TreeOptions{}))
		}
	})
}

func TestGenerateTree_WithoutEdges(t *testing.T) {
	unlinked := graphOf(map[string][]dep{"K/a": nil, "K/b": nil})

	tests := []struct {
		name  string
		graph *dependency.Graph
		opts  dependency.TreeOptions
		want  string
	}{
		{
			name:  "header and unlinked count",
			graph: unlinked,
			opts:  dependency.TreeOptions{Title: "shop"},
			want: lines(
				"shop (namespace default) · 2 resources · 0 links",
				"",
				"2 resources have no links and are not shown",
			),
		},
		{name: "bare prints nothing", graph: unlinked, opts: dependency.TreeOptions{Bare: true}, want: ""},
		{name: "empty graph", graph: &dependency.Graph{}, want: "0 resources · 0 links\n"},
		{name: "nil graph", graph: nil, want: "0 resources · 0 links\n"},
		{name: "nil graph with title", graph: nil, opts: dependency.TreeOptions{Title: "shop"}, want: "shop · 0 resources · 0 links\n"},
		{name: "nil graph bare", graph: nil, opts: dependency.TreeOptions{Bare: true}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, dependency.GenerateTree(tt.graph, tt.opts))
		})
	}
}

// chainGraph is K/0000000 -> K/0000001 -> ... with nodes nodes.
func chainGraph(nodes int) *dependency.Graph {
	g := &dependency.Graph{}
	for i := range nodes {
		g.Nodes = append(g.Nodes, dependency.Node{Ref: ref(fmt.Sprintf("K/%07d", i)), Declared: true})
	}
	for i := range nodes - 1 {
		g.Edges = append(g.Edges, dependency.Edge{
			From: g.Nodes[i].Ref, To: g.Nodes[i+1].Ref, Reasons: []dependency.Reason{{Name: "r"}},
		})
	}
	return g
}

func TestGenerateTree_LargeChain(t *testing.T) {
	// The output grows with the square of the depth, and 20,000 nodes would
	// write 1.2 GB.
	const nodes = 5000
	g := chainGraph(nodes)

	start := time.Now()
	out := dependency.GenerateTree(g, dependency.TreeOptions{Bare: true})
	t.Logf("chain of %d nodes: %s, %d bytes", nodes, time.Since(start), len(out))

	assert.Equal(t, nodes, strings.Count(out, "\n"))
	assert.True(t, strings.HasSuffix(out, "└─ K/0004999  r\n"))
	assert.NotContains(t, out, "(*)")
}

// Each of the two nodes in a layer points at both nodes of the next, so the
// number of paths doubles per layer.
func TestGenerateTree_HeavySharing(t *testing.T) {
	const layers = 1000
	deps := make(map[string][]dep)
	for i := range layers - 1 {
		next := to(fmt.Sprintf("K/%05d-a", i+1), fmt.Sprintf("K/%05d-b", i+1))
		deps[fmt.Sprintf("K/%05d-a", i)] = next
		deps[fmt.Sprintf("K/%05d-b", i)] = next
	}
	g := graphOf(deps)

	start := time.Now()
	out := dependency.GenerateTree(g, dependency.TreeOptions{Bare: true})
	t.Logf("%d nodes, %d edges: %s, %d bytes", len(g.Nodes), len(g.Edges), time.Since(start), len(out))

	// One line per edge and one per root, then the blank line and the footer.
	assert.Equal(t, len(g.Edges)+2+2, strings.Count(out, "\n"))
}

// reachable returns every node that from leads to, including itself.
func reachable(from string, next map[string][]string) map[string]bool {
	seen := map[string]bool{from: true}
	queue := []string{from}
	for i := 0; i < len(queue); i++ {
		for _, n := range next[queue[i]] {
			if !seen[n] {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	return seen
}

// treeNames reads a Bare tree back: every name printed, and the roots.
func treeNames(out string) (printed map[string]bool, roots []string) {
	printed = map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		name := strings.TrimLeft(line, "│├└─ ")
		if name == "" || strings.HasPrefix(name, "(*)") {
			continue
		}
		bare, _, _ := strings.Cut(name, " ")
		printed[bare] = true
		if name == line {
			roots = append(roots, bare)
		}
	}
	return printed, roots
}

func TestGenerateTree_RandomGraphRoots(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for i := range 500 {
		nodes := 1 + random.IntN(10)
		name := func() string { return fmt.Sprintf("K/%d", random.IntN(nodes)) }
		deps := map[string][]dep{}
		seen := map[[2]string]bool{}
		for range random.IntN(2 * nodes) {
			edge := [2]string{name(), name()}
			if !seen[edge] {
				seen[edge] = true
				deps[edge[0]] = append(deps[edge[0]], dep{edge[1], "r"})
			}
		}

		for _, invert := range []bool{false, true} {
			next := map[string][]string{}
			connected := map[string]bool{}
			for edge := range seen {
				from, to := edge[0], edge[1]
				if invert {
					from, to = to, from
				}
				next[from] = append(next[from], to)
				connected[from], connected[to] = true, true
			}
			out := dependency.GenerateTree(graphOf(deps), dependency.TreeOptions{Invert: invert, Bare: true})
			printed, roots := treeNames(out)
			msg := fmt.Sprintf("graph %d, invert %t: %v\n%s", i, invert, deps, out)

			require.Equal(t, connected, printed, msg)
			require.True(t, slices.IsSorted(roots), "roots out of order: %s", msg)
			for _, root := range roots {
				for _, other := range roots {
					require.True(t, root == other || !reachable(root, next)[other],
						"%s reaches %s: %s", root, other, msg)
				}
				// Nothing outside the root's group leads into it, and the root
				// has the smallest ID there.
				for node := range connected {
					if reachable(node, next)[root] {
						require.True(t, reachable(root, next)[node], "%s enters %s: %s", node, root, msg)
						require.LessOrEqual(t, root, node, msg)
					}
				}
			}
		}
	}
}

func TestGenerateTree_LargeCycle(t *testing.T) {
	const size = 5000
	g := chainGraph(size)
	g.Edges = append(g.Edges, dependency.Edge{
		From: g.Nodes[size-1].Ref, To: g.Nodes[0].Ref, Reasons: []dependency.Reason{{Name: "r"}},
	})

	start := time.Now()
	out := dependency.GenerateTree(g, dependency.TreeOptions{Bare: true})
	t.Logf("cycle of %d nodes: %s, %d bytes", size, time.Since(start), len(out))

	assert.True(t, strings.HasPrefix(out, "K/0000000\n└─ K/0000001  "))
	assert.Equal(t, 1, strings.Count(out, "(*)\n")+strings.Count(out, "(*)  r\n"))
}

func TestGenerateTree_ControlCharacters(t *testing.T) {
	node := func(namespace, name string) dependency.Ref {
		r := dependency.Ref{Namespace: namespace, Name: name, Kind: "K"}
		return r
	}
	graph := func(refs ...dependency.Ref) *dependency.Graph {
		g := &dependency.Graph{}
		for _, r := range refs {
			g.Nodes = append(g.Nodes, dependency.Node{Ref: r, Declared: true})
		}
		for _, r := range refs[1:] {
			g.Edges = append(g.Edges, dependency.Edge{From: refs[0], To: r, Reasons: []dependency.Reason{{Name: "r"}}})
		}
		return g
	}

	t.Run("names are escaped and aligned as escaped", func(t *testing.T) {
		g := graph(node("ns", "a"), node("ns", "\x1b[31mred\x1b[0m"), node("ns", "two\nlines"), node("ns", "abc\u202etxt"))

		assert.Equal(t, lines(
			`K/a`,
			`├─ K/\x1b[31mred\x1b[0m  r`,
			`├─ K/two\nlines          r`,
			`└─ K/abc\u202etxt        r`,
		), dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
	})

	t.Run("title and namespace are escaped", func(t *testing.T) {
		g := graph(node("n\x1bs", "a"))

		assert.Equal(t, lines(`a\nb\xff (namespace n\x1bs) · 1 resource · 0 links`, "",
			"1 resource has no links and is not shown"),
			dependency.GenerateTree(g, dependency.TreeOptions{Title: "a\nb\xff"}))
	})

	t.Run("namespace in a name is escaped", func(t *testing.T) {
		g := graph(node("a\tb", "x"), node("c", "y"))

		assert.Equal(t, lines(`a\tb/K/x`, `└─ c/K/y  r`),
			dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
	})

	t.Run("reason names are escaped", func(t *testing.T) {
		g := graph(node("ns", "a"), node("ns", "b"))
		g.Edges[0].Reasons = []dependency.Reason{{Name: "x\x1b[2J\ny", Optional: true}}

		assert.Equal(t, lines(`K/a`, `└─ K/b  x\x1b[2J\ny?`),
			dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
	})

	t.Run("from a manifest", func(t *testing.T) {
		g := buildYAML(t, `
apiVersion: v1
kind: Pod
metadata: {name: "web\e[2J"}
spec: {serviceAccountName: "sa\u202E"}
`, dependency.Options{})
		out := dependency.GenerateTree(g, dependency.TreeOptions{Bare: true})

		assert.Equal(t, lines(`Pod/web\x1b[2J`, `└─ ServiceAccount/sa\u202e (not in input)  serviceAccount`), out)
	})

	t.Run("ordinary names are unchanged", func(t *testing.T) {
		g := graph(node("ns", "a"), node("ns", `back\slash "quoted" it's ünïcödé-日本`))

		assert.Equal(t, lines(`K/a`, `└─ K/back\slash "quoted" it's ünïcödé-日本  r`),
			dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
	})
}

func TestGenerateTree_Created(t *testing.T) {
	g := buildYAML(t, `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web}
spec: {secretName: web-tls}
---
apiVersion: v1
kind: Pod
metadata: {name: web}
spec:
  volumes:
    - {name: tls, secret: {secretName: web-tls}}
    - {name: other, secret: {secretName: absent}}
`, dependency.Options{})

	assert.Equal(t, lines(
		"Certificate.cert-manager.io/web",
		"└─ Secret/web-tls (created)      creates",
		"Pod/web",
		"├─ Secret/absent (not in input)  volume",
		"└─ Secret/web-tls (created) (*)  volume",
		"",
		"(*) shown above",
	), dependency.GenerateTree(g, dependency.TreeOptions{Bare: true}))
}
