package dependency_test

import (
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenerateDOT ensures the DOT output includes reason labels.
func TestGenerateDOT(t *testing.T) {
	deps := map[string][]dependency.Edge{
		"Deployment/my-deploy": {
			{ChildID: "Secret/my-secret", Reason: "secretRef"},
			{ChildID: "ServiceAccount/my-sa", Reason: "serviceAccountName"},
		},
	}
	dot := dependency.GenerateDOT(deps)
	t.Log(dot)
	assert.Contains(t, dot, "[label=\"secretRef\"]")
	assert.Contains(t, dot, "[label=\"serviceAccountName\"]")
}

// TestGenerateDOT_EmptyDeps verifies DOT output for an empty dependency map.
func TestGenerateDOT_EmptyDeps(t *testing.T) {
	dot := dependency.GenerateDOT(map[string][]dependency.Edge{})
	assert.Contains(t, dot, "digraph G {")
	assert.Contains(t, dot, "}")
	// No edges should be present
	assert.NotContains(t, dot, "->")
}

// TestGenerateDOT_OrphansOmitted verifies that resources with no edges
// are not emitted in the DOT output.
func TestGenerateDOT_OrphansOmitted(t *testing.T) {
	deps := map[string][]dependency.Edge{
		"ConfigMap/standalone": {},
		"Deployment/web": {
			{ChildID: "Secret/db-pass", Reason: "secretRef"},
		},
	}
	dot := dependency.GenerateDOT(deps)
	assert.Contains(t, dot, `"Deployment/web" -> "Secret/db-pass"`)
	assert.NotContains(t, dot, "ConfigMap/standalone")
}

// TestGenerateDOT_ColorCoded verifies nodes are color-coded by category.
func TestGenerateDOT_ColorCoded(t *testing.T) {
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
	dot := dependency.GenerateDOT(deps)

	// Nodes should have fillcolor attributes
	assert.Contains(t, dot, `"Deployment/web" [fillcolor=`)
	assert.Contains(t, dot, `"Service/frontend" [fillcolor=`)
	assert.Contains(t, dot, `"Secret/db-creds" [fillcolor=`)
	assert.Contains(t, dot, `"RoleBinding/bind" [fillcolor=`)
	assert.Contains(t, dot, `"Role/reader" [fillcolor=`)

	// No subgraph clusters (color-coded instead)
	assert.NotContains(t, dot, "subgraph cluster_workloads")

	// Edges still present
	assert.Contains(t, dot, `"Deployment/web" -> "Secret/db-creds" [label="secretRef"]`)
	assert.Contains(t, dot, `"Service/frontend" -> "Deployment/web" [label="selector"]`)
	assert.Contains(t, dot, `"RoleBinding/bind" -> "Role/reader" [label="roleRef"]`)
}

const (
	smallGraphDOT = "digraph G {\n" +
		"  rankdir=\"LR\";\n" +
		"  node [shape=box, style=filled];\n" +
		"\n" +
		"  \"Deployment/web\" [fillcolor=\"#DAEEF3\"];\n" +
		"  \"Secret/db-pass\" [fillcolor=\"#FFF2CC\"];\n" +
		"  \"Service/web\" [fillcolor=\"#E2EFDA\"];\n" +
		"\n" +
		"  \"Deployment/web\" -> \"Secret/db-pass\" [label=\"secretRef\"];\n" +
		"  \"Service/web\" -> \"Deployment/web\" [label=\"selector\"];\n" +
		"\n" +
		"  \"legend\" [shape=plaintext, style=\"\", label=<\n" +
		"    <TABLE BORDER=\"0\" CELLBORDER=\"1\" CELLSPACING=\"0\" CELLPADDING=\"6\">\n" +
		"    <TR><TD COLSPAN=\"2\"><B>Legend</B></TD></TR>\n" +
		"    <TR><TD BGCOLOR=\"#DAEEF3\">    </TD><TD>Workloads</TD></TR>\n" +
		"    <TR><TD BGCOLOR=\"#E2EFDA\">    </TD><TD>Networking</TD></TR>\n" +
		"    <TR><TD BGCOLOR=\"#FFF2CC\">    </TD><TD>Config &amp; Storage</TD></TR>\n" +
		"    </TABLE>\n" +
		"  >];\n" +
		"  { rank=sink; \"legend\"; }\n" +
		"}\n"
)

// smallGraphDeps contains one orphan, which must not appear in any format.
func smallGraphDeps() map[string][]dependency.Edge {
	return map[string][]dependency.Edge{
		"ConfigMap/orphan": {},
		"Service/web":      {{ChildID: "Deployment/web", Reason: "selector"}},
		"Deployment/web":   {{ChildID: "Secret/db-pass", Reason: "secretRef"}},
	}
}

// TestGenerateDOT_ExactOutput pins the full DOT output, including the legend
// node's explicit empty style so its cells are not filled grey.
func TestGenerateDOT_ExactOutput(t *testing.T) {
	assert.Equal(t, smallGraphDOT, dependency.GenerateDOT(smallGraphDeps()))
}

// TestGenerateDOT_LegendOnlyActiveCategories verifies the legend lists only
// categories present in the graph.
func TestGenerateDOT_LegendOnlyActiveCategories(t *testing.T) {
	dot := dependency.GenerateDOT(map[string][]dependency.Edge{
		"Service/web": {{ChildID: "Deployment/web", Reason: "selector"}},
	})
	assert.Contains(t, dot, "<TD>Workloads</TD>")
	assert.Contains(t, dot, "<TD>Networking</TD>")
	assert.NotContains(t, dot, "<TD>RBAC</TD>")
	assert.NotContains(t, dot, "Config &amp; Storage")
}

// TestGenerateDOT_DeterministicOrder verifies output is byte-identical across runs.
func TestGenerateDOT_DeterministicOrder(t *testing.T) {
	deps := smallGraphDeps()
	first := dependency.GenerateDOT(deps)
	for i := range 20 {
		require.Equal(t, first, dependency.GenerateDOT(deps), "run %d differs", i)
	}
}

func TestGenerateDOT_EscapesQuotesAndBackslashes(t *testing.T) {
	dot := dependency.GenerateDOT(map[string][]dependency.Edge{
		`ClusterRoleBinding/team "a"`: {{ChildID: `ClusterRole/back\slash`, Reason: "roleRef"}},
	})

	assert.Contains(t, dot, `"ClusterRoleBinding/team \"a\"" [fillcolor=`)
	assert.Contains(t, dot, `"ClusterRole/back\\slash" [fillcolor=`)
	assert.Contains(t, dot, `"ClusterRoleBinding/team \"a\"" -> "ClusterRole/back\\slash" [label="roleRef"];`)
	assert.NotContains(t, dot, `team "a"`)
}
