package dependency_test

import (
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenerateMermaid ensures the Mermaid output includes edge labels and node labels.
func TestGenerateMermaid(t *testing.T) {
	deps := map[string][]dep{
		"Deployment/my-deploy": {
			{ChildID: "Secret/my-secret", Reason: "volume"},
			{ChildID: "ServiceAccount/my-sa", Reason: "serviceAccount"},
		},
	}
	mermaid := dependency.GenerateMermaid(graphOf(deps))
	t.Log(mermaid)
	assert.Contains(t, mermaid, "|volume|")
	assert.Contains(t, mermaid, "|serviceAccount|")
	assert.Contains(t, mermaid, `"Deployment/my-deploy"`)
	assert.Contains(t, mermaid, `"Secret/my-secret"`)
}

// TestGenerateMermaid_EmptyDeps verifies Mermaid output for an empty dependency map.
func TestGenerateMermaid_EmptyDeps(t *testing.T) {
	mermaid := dependency.GenerateMermaid(graphOf(map[string][]dep{}))
	assert.Contains(t, mermaid, "flowchart LR")
	assert.NotContains(t, mermaid, "-->")
}

// TestGenerateMermaid_StructureValid verifies the overall Mermaid structure.
func TestGenerateMermaid_StructureValid(t *testing.T) {
	deps := map[string][]dep{
		"Service/web": {
			{ChildID: "Deployment/web", Reason: "selector"},
		},
	}
	mermaid := dependency.GenerateMermaid(graphOf(deps))
	assert.NotEmpty(t, mermaid)
	assert.Contains(t, mermaid, "flowchart LR")
	assert.NotContains(t, mermaid, "Service_web")
	assert.NotContains(t, mermaid, "Deployment_web")
	// Original labels should appear in quotes
	assert.Contains(t, mermaid, `"Service/web"`)
	assert.Contains(t, mermaid, `"Deployment/web"`)
}

const (
	smallGraphMermaid = "flowchart LR\n" +
		"    n1[\"Deployment/web\"]\n" +
		"    n2[\"Secret/db-pass\"]\n" +
		"    n3[\"Service/web\"]\n" +
		"    n1 --> |volume| n2\n" +
		"    n3 --> |selector| n1\n" +
		"\n" +
		"    classDef workloads fill:#DAEEF3,stroke:#333\n" +
		"    classDef networking fill:#E2EFDA,stroke:#333\n" +
		"    classDef config fill:#FFF2CC,stroke:#333\n" +
		"    class n1 workloads\n" +
		"    class n3 networking\n" +
		"    class n2 config\n"

	collidingMermaid = "flowchart LR\n" +
		"    n1[\"Deployment/web\"]\n" +
		"    n2[\"Secret/my-app\"]\n" +
		"    n3[\"Secret/my.app\"]\n" +
		"    n1 --> |volume| n2\n" +
		"    n1 --> |volume| n3\n" +
		"\n" +
		"    classDef workloads fill:#DAEEF3,stroke:#333\n" +
		"    classDef config fill:#FFF2CC,stroke:#333\n" +
		"    class n1 workloads\n" +
		"    class n2,n3 config\n"
)

// TestGenerateMermaid_ExactOutput pins the full Mermaid output for a small graph.
func TestGenerateMermaid_ExactOutput(t *testing.T) {
	assert.Equal(t, smallGraphMermaid, dependency.GenerateMermaid(graphOf(smallGraphDeps())))
}

// TestGenerateMermaid_NoIDCollisions verifies names that differ only in "-"
// versus "." stay distinct nodes with their own edges.
func TestGenerateMermaid_NoIDCollisions(t *testing.T) {
	deps := map[string][]dep{
		"Deployment/web": {
			{ChildID: "Secret/my-app", Reason: "volume"},
			{ChildID: "Secret/my.app", Reason: "volume"},
		},
	}
	mermaid := dependency.GenerateMermaid(graphOf(deps))
	assert.Equal(t, collidingMermaid, mermaid)
	assert.Equal(t, 1, strings.Count(mermaid, `["Secret/my-app"]`))
	assert.Equal(t, 1, strings.Count(mermaid, `["Secret/my.app"]`))
	assert.Equal(t, 2, strings.Count(mermaid, "-->"))
}

// TestGenerateMermaid_ColorCoded verifies classDef directives and class assignments.
func TestGenerateMermaid_ColorCoded(t *testing.T) {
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
	mermaid := dependency.GenerateMermaid(graphOf(deps))

	// No subgraph clusters (color-coded instead)
	assert.NotContains(t, mermaid, "subgraph")

	// Node declarations
	assert.Contains(t, mermaid, `n1["Deployment/web"]`)
	assert.Contains(t, mermaid, `n5["Service/frontend"]`)
	assert.Contains(t, mermaid, `n4["Secret/db-creds"]`)
	assert.Contains(t, mermaid, `n3["RoleBinding/bind"]`)
	assert.Contains(t, mermaid, `n2["Role/reader"]`)

	// Edges
	assert.Contains(t, mermaid, "n1 --> |volume| n4")
	assert.Contains(t, mermaid, "n5 --> |selector| n1")
	assert.Contains(t, mermaid, "n3 --> |roleRef| n2")

	// classDef directives with category colors
	assert.Contains(t, mermaid, "classDef workloads fill:#DAEEF3,stroke:#333")
	assert.Contains(t, mermaid, "classDef networking fill:#E2EFDA,stroke:#333")
	assert.Contains(t, mermaid, "classDef config fill:#FFF2CC,stroke:#333")
	assert.Contains(t, mermaid, "classDef rbac fill:#E2D9F3,stroke:#333")

	// class assignments
	assert.Contains(t, mermaid, "class n1 workloads")
	assert.Contains(t, mermaid, "class n5 networking")
	assert.Contains(t, mermaid, "class n4 config")

	// Categories with no nodes should not have classDef
	assert.NotContains(t, mermaid, "classDef autoscaling")
}

// TestGenerateMermaid_OrphansOmitted verifies that resources with no edges
// are not emitted in the Mermaid output.
func TestGenerateMermaid_OrphansOmitted(t *testing.T) {
	deps := map[string][]dep{
		"ConfigMap/standalone": {},
		"Deployment/web": {
			{ChildID: "Secret/db-pass", Reason: "volume"},
		},
	}
	mermaid := dependency.GenerateMermaid(graphOf(deps))
	assert.Contains(t, mermaid, `n1["Deployment/web"]`)
	assert.Contains(t, mermaid, `n2["Secret/db-pass"]`)
	assert.NotContains(t, mermaid, "ConfigMap/standalone")
}

// TestGenerateMermaid_DeterministicOrder verifies output is byte-identical across runs.
func TestGenerateMermaid_DeterministicOrder(t *testing.T) {
	deps := smallGraphDeps()
	first := dependency.GenerateMermaid(graphOf(deps))
	for i := range 20 {
		require.Equal(t, first, dependency.GenerateMermaid(graphOf(deps)), "run %d differs", i)
	}
}

func TestGenerateMermaid_EscapesQuotesInLabels(t *testing.T) {
	mermaid := dependency.GenerateMermaid(graphOf(map[string][]dep{
		`ClusterRoleBinding/team "a"`: {{ChildID: "ClusterRole/view", Reason: "roleRef"}},
	}))

	assert.Contains(t, mermaid, `n2["ClusterRoleBinding/team #quot;a#quot;"]`)
	assert.Contains(t, mermaid, `n1["ClusterRole/view"]`)
	assert.Contains(t, mermaid, "n2 --> |roleRef| n1")
	assert.NotContains(t, mermaid, `team "a"`)
}

func TestGenerateMermaid_AutoscalingClass(t *testing.T) {
	mermaid := dependency.GenerateMermaid(graphOf(map[string][]dep{
		"HorizontalPodAutoscaler/web": {{ChildID: "Deployment/web", Reason: "scaleTargetRef"}},
	}))

	assert.Contains(t, mermaid, "classDef autoscaling fill:#FCE4D6,stroke:#333")
}
