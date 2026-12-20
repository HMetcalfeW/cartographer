package dependency_test

import (
	"encoding/json"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenerateJSON ensures the JSON output includes edge reasons and node IDs.
func TestGenerateJSON(t *testing.T) {
	deps := map[string][]dependency.Edge{
		"Deployment/my-deploy": {
			{ChildID: "Secret/my-secret", Reason: "secretRef"},
			{ChildID: "ServiceAccount/my-sa", Reason: "serviceAccountName"},
		},
	}
	jsonStr := dependency.GenerateJSON(deps)
	t.Log(jsonStr)
	assert.Contains(t, jsonStr, `"secretRef"`)
	assert.Contains(t, jsonStr, `"serviceAccountName"`)
	assert.Contains(t, jsonStr, `"Deployment/my-deploy"`)
}

const (
	smallGraphJSON = `{
  "nodes": [
    {
      "id": "Deployment/web",
      "group": "workloads"
    },
    {
      "id": "Secret/db-pass",
      "group": "config"
    },
    {
      "id": "Service/web",
      "group": "networking"
    }
  ],
  "edges": [
    {
      "from": "Deployment/web",
      "to": "Secret/db-pass",
      "reason": "secretRef"
    },
    {
      "from": "Service/web",
      "to": "Deployment/web",
      "reason": "selector"
    }
  ]
}`

	emptyGraphJSON = `{
  "nodes": [],
  "edges": []
}`
)

// TestGenerateJSON_EmptyDeps verifies empty input yields empty arrays, never null.
func TestGenerateJSON_EmptyDeps(t *testing.T) {
	tests := []struct {
		name string
		deps map[string][]dependency.Edge
	}{
		{"empty map", map[string][]dependency.Edge{}},
		{"nil map", nil},
		{"only orphans", map[string][]dependency.Edge{"ConfigMap/standalone": {}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			jsonStr := dependency.GenerateJSON(tt.deps)
			assert.Equal(t, emptyGraphJSON, jsonStr)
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
	deps := map[string][]dependency.Edge{
		"ConfigMap/standalone": {},
		"Deployment/web": {
			{ChildID: "Secret/db-pass", Reason: "secretRef"},
		},
	}
	jsonStr := dependency.GenerateJSON(deps)

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(jsonStr), &graph))
	require.Len(t, graph.Nodes, 2)
	ids := []string{graph.Nodes[0].ID, graph.Nodes[1].ID}
	assert.Equal(t, []string{"Deployment/web", "Secret/db-pass"}, ids)
	assert.NotContains(t, jsonStr, "ConfigMap/standalone")
}

// TestGenerateJSON_ExactOutput pins the full JSON output for a small graph.
func TestGenerateJSON_ExactOutput(t *testing.T) {
	assert.Equal(t, smallGraphJSON, dependency.GenerateJSON(smallGraphDeps()))
}

// TestGenerateJSON_StructureValid verifies the JSON is valid and parseable.
func TestGenerateJSON_StructureValid(t *testing.T) {
	deps := map[string][]dependency.Edge{
		"Service/web": {
			{ChildID: "Deployment/web", Reason: "selector"},
		},
	}
	jsonStr := dependency.GenerateJSON(deps)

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
	first := dependency.GenerateJSON(deps)
	for i := range 20 {
		require.Equal(t, first, dependency.GenerateJSON(deps), "run %d differs", i)
	}
}

// TestGenerateJSON_GroupField verifies each node has the correct group assignment.
func TestGenerateJSON_GroupField(t *testing.T) {
	deps := map[string][]dependency.Edge{
		"Deployment/web": {
			{ChildID: "Secret/db-creds", Reason: "secretRef"},
		},
		"Service/frontend": {
			{ChildID: "Deployment/web", Reason: "selector"},
		},
		"RoleBinding/bind": {
			{ChildID: "Role/reader", Reason: "roleRef"},
		},
	}
	jsonStr := dependency.GenerateJSON(deps)

	var graph dependency.JSONGraph
	err := json.Unmarshal([]byte(jsonStr), &graph)
	require.NoError(t, err)

	groupByID := make(map[string]string)
	for _, node := range graph.Nodes {
		groupByID[node.ID] = node.Group
	}

	assert.Equal(t, "workloads", groupByID["Deployment/web"])
	assert.Equal(t, "networking", groupByID["Service/frontend"])
	assert.Equal(t, "config", groupByID["Secret/db-creds"])
	assert.Equal(t, "rbac", groupByID["RoleBinding/bind"])
	assert.Equal(t, "rbac", groupByID["Role/reader"])
}
