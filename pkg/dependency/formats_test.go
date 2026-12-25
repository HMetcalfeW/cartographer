package dependency_test

import (
	"encoding/xml"
	"html"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

// twoNamespacesYAML has a Deployment called "web" in each of two namespaces and
// one cluster-scoped role.
const twoNamespacesYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: one}
spec:
  template:
    spec:
      serviceAccountName: web
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: two}
spec:
  template:
    spec:
      serviceAccountName: web
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: read}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`

func TestGenerate_TwoNamespaces_ExactOutput(t *testing.T) {
	g := buildYAML(t, twoNamespacesYAML, dependency.Options{})

	t.Run("DOT", func(t *testing.T) {
		assert.Equal(t, `digraph G {
  rankdir="LR";
  graph [fontname="Helvetica"];
  node [shape=box, style="rounded,filled", fontname="Helvetica"];
  edge [fontname="Helvetica"];

  subgraph "cluster_1" {
    label="namespace one";
    "one/Deployment/web" [label="Deployment\nweb", tooltip="one/Deployment/web", fillcolor="#DAEEF3"];
    "one/ServiceAccount/web" [label="ServiceAccount\nweb", tooltip="one/ServiceAccount/web", style="rounded,dashed"];
  }
  subgraph "cluster_2" {
    label="namespace two";
    "two/Deployment/web" [label="Deployment\nweb", tooltip="two/Deployment/web", fillcolor="#DAEEF3"];
    "two/ServiceAccount/web" [label="ServiceAccount\nweb", tooltip="two/ServiceAccount/web", style="rounded,dashed"];
  }
  "ClusterRole/view" [label="ClusterRole\nview", tooltip="ClusterRole/view", style="rounded,dashed"];
  "ClusterRoleBinding/read" [label="ClusterRoleBinding\nread", tooltip="ClusterRoleBinding/read", fillcolor="#E2D9F3"];

  "ClusterRoleBinding/read" -> "ClusterRole/view" [tooltip="roleRef"];
  "one/Deployment/web" -> "one/ServiceAccount/web" [tooltip="serviceAccount"];
  "two/Deployment/web" -> "two/ServiceAccount/web" [tooltip="serviceAccount"];

  "legend" [shape=plaintext, style="", label=<
    <TABLE BORDER="0" CELLBORDER="1" CELLSPACING="0" CELLPADDING="6">
    <TR><TD COLSPAN="2"><B>Legend</B></TD></TR>
    <TR><TD BGCOLOR="#DAEEF3">    </TD><TD>Workloads</TD></TR>
    <TR><TD BGCOLOR="#E2D9F3">    </TD><TD>RBAC</TD></TR>
    <TR><TD>solid</TD><TD>reference</TD></TR>
    <TR><TD STYLE="dashed">    </TD><TD>not in input</TD></TR>
    </TABLE>
  >];
  { rank=sink; "legend"; }
}
`, dependency.GenerateDOT(g))
	})

	t.Run("Mermaid", func(t *testing.T) {
		assert.Equal(t, `flowchart LR
    subgraph g1["namespace one"]
        direction LR
        n3["Deployment<br/>web"]
        n4["ServiceAccount<br/>web"]
    end
    subgraph g2["namespace two"]
        direction LR
        n5["Deployment<br/>web"]
        n6["ServiceAccount<br/>web"]
    end
    n1["ClusterRole<br/>view"]
    n2["ClusterRoleBinding<br/>read"]
    n2 --> n1
    n3 --> n4
    n5 --> n6

    classDef workloads fill:#DAEEF3,stroke:#333
    classDef rbac fill:#E2D9F3,stroke:#333
    classDef missing fill:none,stroke:#333,stroke-dasharray:5 5
    class n3,n5 workloads
    class n2 rbac
    class n1,n4,n6 missing
`, dependency.GenerateMermaid(g))
	})

	t.Run("JSON", func(t *testing.T) {
		assert.JSONEq(t, `{
  "schemaVersion": 1,
  "nodes": [
    {"id": "ClusterRole/view", "kind": "ClusterRole", "name": "view", "category": "rbac", "apiGroup": "rbac.authorization.k8s.io", "namespace": "", "declared": false},
    {"id": "ClusterRoleBinding/read", "kind": "ClusterRoleBinding", "name": "read", "category": "rbac", "apiGroup": "rbac.authorization.k8s.io", "namespace": "", "declared": true},
    {"id": "one/Deployment/web", "kind": "Deployment", "name": "web", "category": "workloads", "apiGroup": "apps", "namespace": "one", "declared": true},
    {"id": "one/ServiceAccount/web", "kind": "ServiceAccount", "name": "web", "category": "rbac", "apiGroup": "", "namespace": "one", "declared": false},
    {"id": "two/Deployment/web", "kind": "Deployment", "name": "web", "category": "workloads", "apiGroup": "apps", "namespace": "two", "declared": true},
    {"id": "two/ServiceAccount/web", "kind": "ServiceAccount", "name": "web", "category": "rbac", "apiGroup": "", "namespace": "two", "declared": false}
  ],
  "edges": [
    {"from": "ClusterRoleBinding/read", "to": "ClusterRole/view", "reason": "roleRef", "optional": false},
    {"from": "one/Deployment/web", "to": "one/ServiceAccount/web", "reason": "serviceAccount", "optional": false},
    {"from": "two/Deployment/web", "to": "two/ServiceAccount/web", "reason": "serviceAccount", "optional": false}
  ]
}`, dependency.GenerateJSON(g))
	})
}

// groupedYAML has two namespaces and two instances, an edge of each class, an
// edge with two reasons and two resources that are not in the input.
const groupedYAML = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: one
  labels: {app.kubernetes.io/instance: shop}
  ownerReferences: [{apiVersion: example.com/v1, kind: Release, name: shop}]
spec:
  template:
    metadata: {labels: {app: web}}
    spec:
      containers: [{name: c, envFrom: [{configMapRef: {name: cfg}}]}]
      volumes: [{name: v, configMap: {name: cfg}}]
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: one, labels: {app.kubernetes.io/instance: shop}}
spec: {selector: {app: web}}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: one, labels: {app.kubernetes.io/instance: shop}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: two, labels: {app.kubernetes.io/instance: blog}}
spec: {template: {spec: {serviceAccountName: web}}}
`

// generatedYAML has two Jobs that share a generateName.
const generatedYAML = `
apiVersion: batch/v1
kind: Job
metadata: {generateName: mig-}
spec: {template: {spec: {serviceAccountName: mig}}}
---
apiVersion: batch/v1
kind: Job
metadata: {generateName: mig-}
spec: {template: {spec: {serviceAccountName: mig}}}
`

// graphOf sorts what it builds, so only Build can show an order problem. The
// manifests have no shared generateName, which is numbered in input order.
func TestGenerate_InputOrder(t *testing.T) {
	objs := parseAll(t, groupedYAML+"---"+shopYAML)
	generate := func() map[string]string {
		g := build(objs...)
		return map[string]string{
			"DOT":     dependency.GenerateDOT(g),
			"Mermaid": dependency.GenerateMermaid(g),
			"JSON":    dependency.GenerateJSON(g),
			"tree":    dependency.GenerateTree(g, dependency.TreeOptions{}),
		}
	}
	want := generate()

	random := rand.New(rand.NewPCG(1, 2))
	for i := range 20 {
		random.Shuffle(len(objs), func(a, b int) { objs[a], objs[b] = objs[b], objs[a] })
		require.Equal(t, want, generate(), "shuffle %d", i)
	}
}

// instancePod is a Pod that runs as a ServiceAccount of its own name, which is not in
// the input. An instance of "-" leaves the label out.
func instancePod(namespace, name, instance string) *unstructured.Unstructured {
	metadata := map[string]any{"name": name, "namespace": namespace}
	if instance != "-" {
		metadata["labels"] = map[string]any{"app.kubernetes.io/instance": instance}
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   metadata,
		"spec":       map[string]any{"serviceAccountName": name},
	}}
}

// clusterBinding is a ClusterRoleBinding, which has no namespace.
func clusterBinding(name, instance string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "rbac.authorization.k8s.io/v1",
		"kind":       "ClusterRoleBinding",
		"metadata": map[string]any{
			"name":   name,
			"labels": map[string]any{"app.kubernetes.io/instance": instance},
		},
		"roleRef": map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": "view"},
	}}
}

// drawnGroups returns, for each node ID, the titles of the boxes around it in
// DOT and in Mermaid, outermost first and joined by " > ". It fails the test
// unless each node is drawn once in each.
func drawnGroups(t *testing.T, g *dependency.Graph) (dot, mermaid map[string]string) {
	t.Helper()
	dotNode := regexp.MustCompile(`^"([^"]+)" \[label=`)
	dotTitle := regexp.MustCompile(`^label="(.*)";$`)
	dot = make(map[string]string)
	var titles []string
	for line := range strings.SplitSeq(dependency.GenerateDOT(g), "\n") {
		line = strings.TrimSpace(line)
		if title := dotTitle.FindStringSubmatch(line); title != nil {
			titles = append(titles, title[1])
		} else if line == "}" && len(titles) > 0 {
			titles = titles[:len(titles)-1]
		} else if node := dotNode.FindStringSubmatch(line); node != nil {
			require.NotContains(t, dot, node[1], "drawn twice in DOT")
			dot[node[1]] = strings.Join(titles, " > ")
		}
	}

	nodes := g.Connected()
	mermaidNode := regexp.MustCompile(`^n(\d+)\["`)
	mermaidTitle := regexp.MustCompile(`^subgraph g\d+\["(.*)"\]$`)
	mermaid = make(map[string]string)
	titles = nil
	for line := range strings.SplitSeq(dependency.GenerateMermaid(g), "\n") {
		line = strings.TrimSpace(line)
		if title := mermaidTitle.FindStringSubmatch(line); title != nil {
			titles = append(titles, title[1])
		} else if line == "end" {
			titles = titles[:len(titles)-1]
		} else if node := mermaidNode.FindStringSubmatch(line); node != nil {
			i, err := strconv.Atoi(node[1])
			require.NoError(t, err)
			id := nodes[i-1].ID()
			require.NotContains(t, mermaid, id, "drawn twice in Mermaid")
			mermaid[id] = strings.Join(titles, " > ")
		}
	}
	return dot, mermaid
}

func TestGenerate_Groups(t *testing.T) {
	unlinked := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata": map[string]any{
			"name": "lonely", "namespace": "elsewhere",
			"labels": map[string]any{"app.kubernetes.io/instance": "other"},
		},
	}}

	tests := []struct {
		name  string
		objs  []*unstructured.Unstructured
		boxes int
		want  map[string]string
	}{
		{
			name: "one namespace and no instance",
			objs: []*unstructured.Unstructured{instancePod("one", "a", "-")},
			want: map[string]string{"one/Pod/a": "", "one/ServiceAccount/a": ""},
		},
		{
			name:  "two namespaces, cluster-scoped outside",
			objs:  []*unstructured.Unstructured{instancePod("one", "a", "-"), instancePod("two", "b", "-"), clusterBinding("c", "")},
			boxes: 2,
			want: map[string]string{
				"one/Pod/a": "namespace one", "one/ServiceAccount/a": "namespace one",
				"two/Pod/b": "namespace two", "two/ServiceAccount/b": "namespace two",
				"ClusterRoleBinding/c": "", "ClusterRole/view": "",
			},
		},
		{
			name: "one instance value",
			objs: []*unstructured.Unstructured{instancePod("one", "a", "x"), instancePod("one", "b", "x"), instancePod("one", "c", "-")},
			want: map[string]string{
				"one/Pod/a": "", "one/Pod/b": "", "one/Pod/c": "",
				"one/ServiceAccount/a": "", "one/ServiceAccount/b": "", "one/ServiceAccount/c": "",
			},
		},
		{
			name:  "two instance values, with unlabelled and missing nodes outside",
			objs:  []*unstructured.Unstructured{instancePod("one", "a", "x"), instancePod("one", "b", "y"), instancePod("one", "c", "-")},
			boxes: 2,
			want: map[string]string{
				"one/Pod/a": "x", "one/Pod/b": "y", "one/Pod/c": "",
				"one/ServiceAccount/a": "", "one/ServiceAccount/b": "", "one/ServiceAccount/c": "",
			},
		},
		{
			name:  "one value in two namespaces is two boxes",
			objs:  []*unstructured.Unstructured{instancePod("one", "a", "x"), instancePod("two", "b", "x"), instancePod("two", "c", "y")},
			boxes: 5,
			want: map[string]string{
				"one/Pod/a": "namespace one > x", "one/ServiceAccount/a": "namespace one",
				"two/Pod/b": "namespace two > x", "two/ServiceAccount/b": "namespace two",
				"two/Pod/c": "namespace two > y", "two/ServiceAccount/c": "namespace two",
			},
		},
		{
			name:  "values are counted over the whole graph",
			objs:  []*unstructured.Unstructured{instancePod("one", "a", "x"), instancePod("two", "b", "y")},
			boxes: 4,
			want: map[string]string{
				"one/Pod/a": "namespace one > x", "one/ServiceAccount/a": "namespace one",
				"two/Pod/b": "namespace two > y", "two/ServiceAccount/b": "namespace two",
			},
		},
		{
			name: "what is not drawn counts for nothing",
			objs: []*unstructured.Unstructured{instancePod("one", "a", "x"), unlinked},
			want: map[string]string{"one/Pod/a": "", "one/ServiceAccount/a": ""},
		},
		{
			name: "an empty value is none",
			objs: []*unstructured.Unstructured{instancePod("one", "a", "x"), instancePod("one", "b", "")},
			want: map[string]string{
				"one/Pod/a": "", "one/Pod/b": "", "one/ServiceAccount/a": "", "one/ServiceAccount/b": "",
			},
		},
		{
			name: "a cluster-scoped instance stays outside a namespace of its name",
			objs: []*unstructured.Unstructured{
				instancePod("one", "a", "x"), instancePod("two", "b", "-"), clusterBinding("c", "one"),
			},
			boxes: 4,
			want: map[string]string{
				"one/Pod/a": "namespace one > x", "one/ServiceAccount/a": "namespace one",
				"two/Pod/b": "namespace two", "two/ServiceAccount/b": "namespace two",
				"ClusterRoleBinding/c": "one", "ClusterRole/view": "",
			},
		},
		{
			name:  "names that look like identifiers",
			objs:  []*unstructured.Unstructured{instancePod("n1", "a", "g1"), instancePod("cluster_1", "b", "n1")},
			boxes: 4,
			want: map[string]string{
				"n1/Pod/a": "namespace n1 > g1", "n1/ServiceAccount/a": "namespace n1",
				"cluster_1/Pod/b": "namespace cluster_1 > n1", "cluster_1/ServiceAccount/b": "namespace cluster_1",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := build(tt.objs...)

			dot, mermaid := drawnGroups(t, g)
			assert.Equal(t, tt.want, dot, "DOT")
			assert.Equal(t, tt.want, mermaid, "Mermaid")
			assert.Equal(t, tt.boxes, strings.Count(dependency.GenerateDOT(g), "subgraph "), "DOT")
			assert.Equal(t, tt.boxes, strings.Count(dependency.GenerateMermaid(g), "subgraph "), "Mermaid")
			firstDOT, firstMermaid := dependency.GenerateDOT(g), dependency.GenerateMermaid(g)
			for range 20 {
				require.Equal(t, firstDOT, dependency.GenerateDOT(g))
				require.Equal(t, firstMermaid, dependency.GenerateMermaid(g))
			}
		})
	}
}

// hostile tries to add a line, close a string or a label, and add markup.
const hostile = "a\n\"]; x -> y; %%{init}%% <b>\\\" `$$ fa:fa-car \x1b[31m \u202e &#10; &#1; \r\n end"

// Every string a manifest controls is hostile here, and the output has the same
// shape as with plain names.
func TestGenerate_HostileNames(t *testing.T) {
	graph := func(s string) *dependency.Graph {
		custom := instancePod("one"+s, "web"+s, "x"+s)
		custom.SetKind("Kind" + s)
		custom.SetAPIVersion("example.com/v1")
		custom.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "Owner" + s, Name: "o" + s}})
		return build(custom, instancePod("two"+s, "api"+s, "y"+s))
	}
	plain, bad := graph(""), graph(hostile)

	for format, generate := range map[string]func(*dependency.Graph) string{
		"DOT": dependency.GenerateDOT, "Mermaid": dependency.GenerateMermaid,
	} {
		t.Run(format, func(t *testing.T) {
			output := generate(bad)

			assert.Equal(t, strings.Count(generate(plain), "\n"), strings.Count(output, "\n"), output)
			assert.NotContains(t, output, "\x1b")
			assert.NotContains(t, output, "\u202e")
			assert.NotContains(t, output, "\r")
			assert.Contains(t, output, `x1b[31m`)
			assert.Contains(t, output, `u202e`)
		})
	}

	t.Run("Mermaid adds no quote or markup", func(t *testing.T) {
		for line := range strings.SplitSeq(dependency.GenerateMermaid(bad), "\n") {
			if quotes := strings.Count(line, `"`); quotes > 0 {
				assert.Equal(t, 2, quotes, line)
			}
			assert.NotContains(t, line, "<b>")
			assert.NotContains(t, line, "%%{")
			assert.NotContains(t, line, "`")
		}
	})
	t.Run("DOT closes every string", func(t *testing.T) {
		quoted := regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
		for line := range strings.SplitSeq(dependency.GenerateDOT(bad), "\n") {
			if !strings.Contains(line, "<T") {
				rest := quoted.ReplaceAllString(line, "S")
				assert.NotContains(t, rest, `"`, line)
				assert.NotContains(t, rest, "x -> y", line)
			}
		}
	})
	t.Run("GraphViz draws the same nodes, edges and boxes", func(t *testing.T) {
		requireGraphviz(t)
		count := func(g *dependency.Graph, class string) int {
			svg, err := dependency.RenderImage(t.Context(), g, "svg")
			require.NoError(t, err)
			require.NoError(t, xml.Unmarshal(svg, new(struct{})), "SVG is not XML")
			return strings.Count(string(svg), `class="`+class+`"`)
		}
		for _, class := range []string{"node", "edge", "cluster"} {
			assert.Equal(t, count(plain, class), count(bad, class), class)
		}
	})
}

// Control characters show as escapes, and the characters that would close a
// label or start markup stay readable.
func TestGenerate_EscapedCharacters(t *testing.T) {
	g := graphOf(map[string][]dep{
		"ClusterRoleBinding/a\"#<b&#1;": {{ChildID: "ClusterRole/\x1b[0m\u202e", Reason: "roleRef"}},
	})

	dot := dependency.GenerateDOT(g)
	assert.Contains(t, dot, `"ClusterRoleBinding/a\"#<b&amp;#1;" [label="ClusterRoleBinding\na\"#<b&amp;#1;", `+
		`tooltip="ClusterRoleBinding/a\"#<b&amp;#1;", `)
	assert.Contains(t, dot, `label="ClusterRole\n\\x1b[0m\\u202e", tooltip="ClusterRole/\\x1b[0m\\u202e"`)
	mermaid := dependency.GenerateMermaid(g)
	assert.Contains(t, mermaid, `"ClusterRoleBinding<br/>a#quot;#35;#lt;b#38;#35;1;"`)
	assert.Contains(t, mermaid, `"ClusterRole<br/>#92;x1b[0m#92;u202e"`)

	t.Run("SVG shows the name as written", func(t *testing.T) {
		requireGraphviz(t)
		svg, err := dependency.RenderImage(t.Context(), g, "svg")
		require.NoError(t, err)
		require.NoError(t, xml.Unmarshal(svg, new(struct{})), "SVG is not XML")
		text := html.UnescapeString(string(svg))
		assert.Contains(t, text, "<title>ClusterRoleBinding/a\"#<b&#1;</title>")
		assert.Contains(t, text, ">a\"#<b&#1;</text>")
	})
}

// Two resources of one name must not look the same, so a custom kind is written
// with its group when the drawing has its kind name from another one.
func TestGenerate_KindsOfOneName(t *testing.T) {
	const (
		core      = "{apiVersion: v1, kind: Service, metadata: {name: web}}"
		knative   = "{apiVersion: serving.knative.dev/v1, kind: Service, metadata: {name: web}}"
		second    = "{apiVersion: serving.knative.dev/v1, kind: Service, metadata: {name: api}}"
		other     = "{apiVersion: example.com/v1, kind: Service, metadata: {name: web}}"
		oldStyle  = "{apiVersion: extensions/v1beta1, kind: Ingress, metadata: {name: old}}"
		ingress   = "{apiVersion: networking.k8s.io/v1, kind: Ingress, metadata: {name: new}}"
		claim     = "{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: data}}"
		customPVC = "{apiVersion: example.com/v1, kind: PVC, metadata: {name: data}}"
		longClaim = "{apiVersion: example.com/v1, kind: PersistentVolumeClaim, metadata: {name: data}}"
	)
	tests := []struct {
		name    string
		objects []string
		// want is the first label line of each drawn node, sorted.
		want []string
	}{
		{"a core and a custom kind", []string{core, knative}, []string{"Service", "Service.serving.knative.dev"}},
		{"a custom kind alone", []string{knative}, []string{"Service"}},
		{"two of one custom kind", []string{knative, second}, []string{"Service", "Service"}},
		{"two custom groups", []string{knative, other}, []string{"Service.example.com", "Service.serving.knative.dev"}},
		{"two groups that IDs write alike", []string{oldStyle, ingress}, []string{"Ingress", "Ingress"}},
		{"a custom kind named like an abbreviation", []string{claim, customPVC}, []string{"PVC", "PVC.example.com"}},
		{"a custom kind named like an abbreviated one", []string{claim, longClaim},
			[]string{"PVC", "PersistentVolumeClaim.example.com"}},
	}

	dotKind := regexp.MustCompile(`\[label="([^"\\]*)\\n`)
	mermaidKind := regexp.MustCompile(`\["([^"<]*)<br/>`)
	firstLines := func(pattern *regexp.Regexp, output string) []string {
		var lines []string
		for _, match := range pattern.FindAllStringSubmatch(output, -1) {
			lines = append(lines, match[1])
		}
		slices.Sort(lines)
		return lines
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The roots of a neighbourhood are drawn without a link.
			objs, _, err := parser.ParseYAML([]byte(strings.Join(tt.objects, "\n---\n")))
			require.NoError(t, err)
			g := build(objs...)
			roots := make([]dependency.Ref, len(objs))
			for i, obj := range objs {
				roots[i] = dependency.RefOf(obj, "")
			}
			g = g.Neighborhood(roots, 0)

			assert.Equal(t, tt.want, firstLines(dotKind, dependency.GenerateDOT(g)), "DOT")
			assert.Equal(t, tt.want, firstLines(mermaidKind, dependency.GenerateMermaid(g)), "Mermaid")
		})
	}
}

// Cluster-scoped nodes have no namespace, so they do not make a graph span two.
func TestGenerate_OneNamespaceLabels(t *testing.T) {
	g := buildYAML(t, `
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: view, namespace: prod}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`, dependency.Options{})

	dot := dependency.GenerateDOT(g)
	assert.Contains(t, dot, `"prod/RoleBinding/view" -> "ClusterRole/view"`)
	assert.Contains(t, dot, `label="RoleBinding\nview"`)
	assert.NotContains(t, dot, "subgraph")
	mermaid := dependency.GenerateMermaid(g)
	assert.Contains(t, mermaid, `["RoleBinding<br/>view"]`)
	assert.NotContains(t, mermaid, "prod")
	assert.NotContains(t, mermaid, "subgraph")
	assert.Contains(t, dependency.GenerateJSON(g), `"from": "prod/RoleBinding/view"`)
}

func TestAssertInEveryFormat(t *testing.T) {
	g := buildYAML(t, mounting("")+object("v1", "Secret", "tls-cert", ""), dependency.Options{})

	assertInEveryFormat(t, g, "Deployment/web", "Secret/s")
}

// A node without edges is not drawn.
func TestAssertInNoFormat(t *testing.T) {
	g := buildYAML(t, mounting("")+object("v1", "Secret", "tls-cert", ""), dependency.Options{})

	assertInNoFormat(t, g, "Secret/tls-cert", "ConfigMap/absent")
}
