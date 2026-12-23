package dependency_test

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenerateJSON ensures the JSON output includes edge reasons and node IDs.
func TestGenerateJSON(t *testing.T) {
	deps := map[string][]dep{
		"Deployment/my-deploy": {
			{ChildID: "Secret/my-secret", Reason: "volume"},
			{ChildID: "ServiceAccount/my-sa", Reason: "serviceAccount"},
		},
	}
	jsonStr := dependency.GenerateJSON(graphOf(deps))
	t.Log(jsonStr)
	assert.Contains(t, jsonStr, `"volume"`)
	assert.Contains(t, jsonStr, `"serviceAccount"`)
	assert.Contains(t, jsonStr, `"default/Deployment/my-deploy"`)
}

const (
	smallGraphJSON = `{
  "schemaVersion": 1,
  "nodes": [
    {
      "id": "default/Deployment/web",
      "kind": "Deployment",
      "apiGroup": "",
      "namespace": "default",
      "name": "web",
      "category": "workloads",
      "declared": true
    },
    {
      "id": "default/Secret/db-pass",
      "kind": "Secret",
      "apiGroup": "",
      "namespace": "default",
      "name": "db-pass",
      "category": "config",
      "declared": true
    },
    {
      "id": "default/Service/web",
      "kind": "Service",
      "apiGroup": "",
      "namespace": "default",
      "name": "web",
      "category": "networking",
      "declared": true
    }
  ],
  "edges": [
    {
      "from": "default/Deployment/web",
      "to": "default/Secret/db-pass",
      "reason": "volume",
      "optional": false
    },
    {
      "from": "default/Service/web",
      "to": "default/Deployment/web",
      "reason": "selector",
      "optional": false
    }
  ]
}
`

	emptyGraphJSON = `{
  "schemaVersion": 1,
  "nodes": [],
  "edges": []
}
`

	// documentYAML has a namespaced and a cluster-scoped built-in, a custom kind
	// named like a built-in one, two references to what is not declared and an
	// optional and a required reason.
	documentYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          envFrom:
            - secretRef: {name: api-creds}
            - configMapRef: {name: api-flags, optional: true}
---
apiVersion: v1
kind: Secret
metadata: {name: api-creds, namespace: shop}
---
apiVersion: serving.knative.dev/v1
kind: Service
metadata:
  name: api
  namespace: shop
  ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: api, uid: "1"}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: read}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`

	// printableRunes are written as they are, and unprintableName is one that a
	// terminal must not get raw.
	printableRunes  = "\u00e9 \u65e5\u672c \U0001f600"
	unprintableName = "a\x7fb\u0085c\u202ed\u2028e\ue000f\U000e0001g\u009bh\u00a0" + printableRunes
)

// TestGenerateJSON_Document pins every field for the kinds of node and edge
// that differ.
func TestGenerateJSON_Document(t *testing.T) {
	out := dependency.GenerateJSON(buildYAML(t, documentYAML, dependency.Options{}))

	assert.JSONEq(t, `{
  "schemaVersion": 1,
  "nodes": [
    {"id": "ClusterRole/view", "kind": "ClusterRole", "apiGroup": "rbac.authorization.k8s.io",
     "namespace": "", "name": "view", "category": "rbac", "declared": false},
    {"id": "ClusterRoleBinding/read", "kind": "ClusterRoleBinding", "apiGroup": "rbac.authorization.k8s.io",
     "namespace": "", "name": "read", "category": "rbac", "declared": true},
    {"id": "shop/ConfigMap/api-flags", "kind": "ConfigMap", "apiGroup": "",
     "namespace": "shop", "name": "api-flags", "category": "config", "declared": false},
    {"id": "shop/Deployment/api", "kind": "Deployment", "apiGroup": "apps",
     "namespace": "shop", "name": "api", "category": "workloads", "declared": true},
    {"id": "shop/Secret/api-creds", "kind": "Secret", "apiGroup": "",
     "namespace": "shop", "name": "api-creds", "category": "config", "declared": true},
    {"id": "shop/Service.serving.knative.dev/api", "kind": "Service", "apiGroup": "serving.knative.dev",
     "namespace": "shop", "name": "api", "category": "networking", "declared": true}
  ],
  "edges": [
    {"from": "ClusterRoleBinding/read", "to": "ClusterRole/view", "reason": "roleRef", "optional": false},
    {"from": "shop/Deployment/api", "to": "shop/ConfigMap/api-flags", "reason": "envFrom", "optional": true},
    {"from": "shop/Deployment/api", "to": "shop/Secret/api-creds", "reason": "envFrom", "optional": false},
    {"from": "shop/Deployment/api", "to": "shop/Service.serving.knative.dev/api", "reason": "ownerRef", "optional": false}
  ]
}`, out)
	assert.True(t, strings.HasPrefix(out, "{\n  \"schemaVersion\": 1,"), "the version comes first:\n%s", out)
	assert.NotContains(t, out, `"group"`)
}

func TestPrintableJSON(t *testing.T) {
	tests := []struct {
		name, text, written string
	}{
		{name: "DEL", text: "\x7f", written: `\u007f`},
		{name: "C1 control", text: "\u0085", written: `\u0085`},
		{name: "C1 control sequence introducer", text: "\u009b", written: `\u009b`},
		{name: "no-break space", text: "\u00a0", written: `\u00a0`},
		{name: "bidi override", text: "\u202e", written: `\u202e`},
		{name: "line separator", text: "\u2028", written: `\u2028`},
		{name: "private use", text: "\ue000", written: `\ue000`},
		{name: "above U+FFFF", text: "\U000e0001", written: `\udb40\udc01`},
		{name: "C0 control", text: "\x1b", written: `\u001b`},
		{name: "printable non-ASCII", text: printableRunes, written: printableRunes},
		{name: "replacement character", text: "\ufffd", written: "\ufffd"},
		{name: "old runner command", text: "##[error]x", written: `##\u005berror]x`},
		{name: "more hashes", text: "###[[##[", written: `###\u005b[##\u005b`},
		{name: "one hash", text: "#[x] ## [y]", written: "#[x] ## [y]"},
		// A line of JSON cannot start with "::", so the colons stay.
		{name: "runner command", text: "::error::x", written: "::error::x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal([]string{tt.text})
			require.NoError(t, err)

			out := dependency.PrintableJSON(string(data))

			assert.Equal(t, `["`+tt.written+`"]`, out)
			var got []string
			require.NoError(t, json.Unmarshal([]byte(out), &got))
			assert.Equal(t, []string{tt.text}, got)
		})
	}

	t.Run("line breaks between tokens stay", func(t *testing.T) {
		const doc = "{\n  \"a\": 1\n}\n"

		assert.Equal(t, doc, dependency.PrintableJSON(doc))
	})
}

// assertPrintable fails if out holds a rune that a terminal may obey.
func assertPrintable(t *testing.T, out string) {
	t.Helper()
	for _, r := range out {
		if r != '\n' && !strconv.IsPrint(r) {
			assert.Failf(t, "unprintable rune", "%U in %q", r, out)
		}
	}
}

// Every string of the document and of a diff's is escaped, and decodes to the
// text it came from.
func TestGenerateJSON_UnprintableRunes(t *testing.T) {
	tests := []struct {
		name, text, decoded string
	}{
		{name: "unprintable", text: unprintableName, decoded: unprintableName},
		{name: "invalid UTF-8", text: "a\xffb", decoded: "a\ufffdb"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			from := dependency.Ref{Namespace: "shop", Name: tt.text}
			from.Kind = "ConfigMap"
			to := from
			to.Kind = "Secret"
			g := &dependency.Graph{
				Nodes: []dependency.Node{{Ref: from, Declared: true}, {Ref: to}},
				Edges: []dependency.Edge{{From: from, To: to, Reasons: []dependency.Reason{{Name: tt.text}}}},
			}

			out := dependency.GenerateJSON(g)

			assertPrintable(t, out)
			var doc dependency.JSONGraph
			require.NoError(t, json.Unmarshal([]byte(out), &doc))
			require.Len(t, doc.Nodes, 2)
			require.Len(t, doc.Edges, 1)
			assert.Equal(t, tt.decoded, doc.Nodes[0].Name)
			assert.Equal(t, "shop/ConfigMap/"+tt.decoded, doc.Nodes[0].ID)
			assert.Equal(t, tt.decoded, doc.Edges[0].Reason)

			diff := dependency.Diff{
				AddedNodes: []dependency.Ref{from},
				AddedLinks: []dependency.Link{{From: from, To: to, Reason: tt.text}},
			}.JSON()

			assertPrintable(t, diff)
			var changes struct {
				Resources struct{ Added []string }
				Links     struct{ Added []struct{ To, Reason string } }
			}
			require.NoError(t, json.Unmarshal([]byte(diff), &changes))
			assert.Equal(t, []string{"shop/ConfigMap/" + tt.decoded}, changes.Resources.Added)
			require.Len(t, changes.Links.Added, 1)
			assert.Equal(t, "shop/Secret/"+tt.decoded, changes.Links.Added[0].To)
			assert.Equal(t, tt.decoded, changes.Links.Added[0].Reason)
		})
	}
}

// TestGenerateJSON_EmptyDeps verifies empty input yields empty arrays, never null.
func TestGenerateJSON_EmptyDeps(t *testing.T) {
	tests := []struct {
		name string
		deps map[string][]dep
	}{
		{"empty map", map[string][]dep{}},
		{"nil map", nil},
		{"only orphans", map[string][]dep{"ConfigMap/standalone": {}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jsonStr := dependency.GenerateJSON(graphOf(tt.deps))
			assert.Equal(t, emptyGraphJSON, jsonStr)
			assert.Contains(t, jsonStr, `"schemaVersion": 1`)
			assert.Contains(t, jsonStr, `"edges": []`)
			assert.NotContains(t, jsonStr, "null")

			var graph dependency.JSONGraph
			require.NoError(t, json.Unmarshal([]byte(jsonStr), &graph))
			assert.NotNil(t, graph.Nodes)
			assert.NotNil(t, graph.Edges)
			assert.Empty(t, graph.Nodes)
			assert.Empty(t, graph.Edges)
		})
	}
}

// TestGenerateJSON_OrphansOmitted verifies resources with no edges are not
// emitted, matching the DOT and Mermaid output.
func TestGenerateJSON_OrphansOmitted(t *testing.T) {
	deps := map[string][]dep{
		"ConfigMap/standalone": {},
		"Deployment/web": {
			{ChildID: "Secret/db-pass", Reason: "volume"},
		},
	}
	jsonStr := dependency.GenerateJSON(graphOf(deps))

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(jsonStr), &graph))
	require.Len(t, graph.Nodes, 2)
	ids := []string{graph.Nodes[0].ID, graph.Nodes[1].ID}
	assert.Equal(t, []string{"default/Deployment/web", "default/Secret/db-pass"}, ids)
	assert.NotContains(t, jsonStr, "ConfigMap/standalone")
}

// TestGenerateJSON_ExactOutput pins the full JSON output for a small graph.
func TestGenerateJSON_ExactOutput(t *testing.T) {
	assert.Equal(t, smallGraphJSON, dependency.GenerateJSON(graphOf(smallGraphDeps())))
}

// TestGenerateJSON_StructureValid verifies the JSON is valid and parseable.
func TestGenerateJSON_StructureValid(t *testing.T) {
	deps := map[string][]dep{
		"Service/web": {
			{ChildID: "Deployment/web", Reason: "selector"},
		},
	}
	jsonStr := dependency.GenerateJSON(graphOf(deps))

	var graph dependency.JSONGraph
	err := json.Unmarshal([]byte(jsonStr), &graph)
	require.NoError(t, err, "JSON output must be valid")

	assert.Len(t, graph.Nodes, 2, "should have 2 nodes")
	require.Len(t, graph.Edges, 1, "should have 1 edge")
	assert.Equal(t, "selector", graph.Edges[0].Reason)
}

// TestGenerateJSON_DeterministicOrder verifies output is byte-identical across runs.
func TestGenerateJSON_DeterministicOrder(t *testing.T) {
	deps := smallGraphDeps()
	first := dependency.GenerateJSON(graphOf(deps))
	for i := range 20 {
		require.Equal(t, first, dependency.GenerateJSON(graphOf(deps)), "run %d differs", i)
	}
}

// TestGenerateJSON_CategoryField verifies each node has the correct category.
func TestGenerateJSON_CategoryField(t *testing.T) {
	deps := map[string][]dep{
		"Deployment/web": {
			{ChildID: "Secret/db-creds", Reason: "volume"},
		},
		"Service/frontend": {
			{ChildID: "Deployment/web", Reason: "selector"},
		},
		"RoleBinding/bind": {
			{ChildID: "Role/reader", Reason: "roleRef"},
		},
	}
	jsonStr := dependency.GenerateJSON(graphOf(deps))

	var graph dependency.JSONGraph
	err := json.Unmarshal([]byte(jsonStr), &graph)
	require.NoError(t, err)

	categoryByID := make(map[string]string)
	for _, node := range graph.Nodes {
		categoryByID[node.ID] = node.Category
	}

	assert.Equal(t, "workloads", categoryByID["default/Deployment/web"])
	assert.Equal(t, "networking", categoryByID["default/Service/frontend"])
	assert.Equal(t, "config", categoryByID["default/Secret/db-creds"])
	assert.Equal(t, "rbac", categoryByID["default/RoleBinding/bind"])
	assert.Equal(t, "rbac", categoryByID["default/Role/reader"])
}

func TestGenerateJSON_AccessAndScalingCategories(t *testing.T) {
	jsonStr := dependency.GenerateJSON(graphOf(map[string][]dep{
		"HorizontalPodAutoscaler/web": {{ChildID: "Deployment/web", Reason: "scaleTargetRef"}},
		"RoleBinding/bind":            {{ChildID: "Role/reader", Reason: "roleRef"}},
	}))

	assert.Contains(t, jsonStr, `"category": "autoscaling"`)
	assert.Contains(t, jsonStr, `"category": "rbac"`)
}
