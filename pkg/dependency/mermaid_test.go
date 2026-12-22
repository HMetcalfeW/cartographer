package dependency_test

import (
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenerateMermaid ensures the Mermaid output has node labels and bare edges.
func TestGenerateMermaid(t *testing.T) {
	deps := map[string][]dep{
		"Deployment/my-deploy": {
			{ChildID: "Secret/my-secret", Reason: "volume"},
			{ChildID: "ServiceAccount/my-sa", Reason: "serviceAccount"},
		},
	}
	mermaid := dependency.GenerateMermaid(graphOf(deps))
	t.Log(mermaid)
	assert.NotContains(t, mermaid, "|")
	assert.Contains(t, mermaid, `"Deployment<br/>my-deploy"`)
	assert.Contains(t, mermaid, `"Secret<br/>my-secret"`)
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
	assert.Contains(t, mermaid, `"Service<br/>web"`)
	assert.Contains(t, mermaid, `"Deployment<br/>web"`)
}

const (
	smallGraphMermaid = `flowchart LR
    n1["Deployment<br/>web"]
    n2["Secret<br/>db-pass"]
    n3["Service<br/>web"]
    n1 --> n2
    n3 -.-> n1

    classDef workloads fill:#DAEEF3,stroke:#333
    classDef networking fill:#E2EFDA,stroke:#333
    classDef config fill:#FFF2CC,stroke:#333
    class n1 workloads
    class n3 networking
    class n2 config
`

	collidingMermaid = `flowchart LR
    n1["Deployment<br/>web"]
    n2["Secret<br/>my-app"]
    n3["Secret<br/>my.app"]
    n1 --> n2
    n1 --> n3

    classDef workloads fill:#DAEEF3,stroke:#333
    classDef config fill:#FFF2CC,stroke:#333
    class n1 workloads
    class n2,n3 config
`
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
	assert.Equal(t, 1, strings.Count(mermaid, `["Secret<br/>my-app"]`))
	assert.Equal(t, 1, strings.Count(mermaid, `["Secret<br/>my.app"]`))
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
	assert.Contains(t, mermaid, `n1["Deployment<br/>web"]`)
	assert.Contains(t, mermaid, `n5["Service<br/>frontend"]`)
	assert.Contains(t, mermaid, `n4["Secret<br/>db-creds"]`)
	assert.Contains(t, mermaid, `n3["RoleBinding<br/>bind"]`)
	assert.Contains(t, mermaid, `n2["Role<br/>reader"]`)

	// Edges
	assert.Contains(t, mermaid, "n1 --> n4")
	assert.Contains(t, mermaid, "n5 -.-> n1")
	assert.Contains(t, mermaid, "n3 --> n2")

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
	assert.Contains(t, mermaid, `n1["Deployment<br/>web"]`)
	assert.Contains(t, mermaid, `n2["Secret<br/>db-pass"]`)
	assert.NotContains(t, mermaid, "standalone")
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

	assert.Contains(t, mermaid, `n2["ClusterRoleBinding<br/>team #quot;a#quot;"]`)
	assert.Contains(t, mermaid, `n1["ClusterRole<br/>view"]`)
	assert.Contains(t, mermaid, "n2 --> n1")
	assert.NotContains(t, mermaid, `team "a"`)
}

func TestGenerateMermaid_EscapesLabels(t *testing.T) {
	tests := []struct {
		name, value, want string
	}{
		{"quote", `a"b`, "a#quot;b"},
		{"hash", "a#quot;b", "a#35;quot;b"},
		{"angle brackets", "<b>x</b>", "#lt;b#gt;x#lt;/b#gt;"},
		{"entity", "a&#10;b", "a#38;#35;10;b"},
		{"newline", "a\nb", "a#92;nb"},
		{"written newline", `a\nb`, "a#92;nb"},
		{"markdown", "`**a**`", "#96;**a**#96;"},
		{"math", "$$x$$", "#92;x24#92;x24x#92;x24#92;x24"},
		{"a single dollar", "a$b", "a$b"},
		{"directive", "%%{init}%%", "#37;#37;{init}#37;#37;"},
		{"icon", "fa:fa-ban", "fa#92;x3afa-ban"},
		{"a plain colon", "system:node", "system:node"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mermaid := dependency.GenerateMermaid(graphOf(map[string][]dep{
				"ClusterRoleBinding/" + tt.value: {{ChildID: "ClusterRole/view", Reason: "roleRef"}},
			}))
			assert.Contains(t, mermaid, `n2["ClusterRoleBinding<br/>`+tt.want+`"]`)
		})
	}
}

func TestGenerateMermaid_Grouped(t *testing.T) {
	g := buildYAML(t, groupedYAML, dependency.Options{})

	assert.Equal(t, `flowchart LR
    subgraph g1["namespace one"]
        direction LR
        subgraph g2["shop"]
            direction LR
            n1["ConfigMap<br/>cfg"]
            n2["Deployment<br/>web"]
            n4["Service<br/>web"]
        end
        n3["Release<br/>shop"]
    end
    subgraph g3["namespace two"]
        direction LR
        subgraph g4["blog"]
            direction LR
            n5["Deployment<br/>web"]
        end
        n6["ServiceAccount<br/>web"]
    end
    n2 --> n1
    n3 ==> n2
    n4 -.-> n2
    n5 --> n6

    classDef workloads fill:#DAEEF3,stroke:#333
    classDef networking fill:#E2EFDA,stroke:#333
    classDef config fill:#FFF2CC,stroke:#333
    classDef missing fill:none,stroke:#333,stroke-dasharray:5 5
    class n2,n5 workloads
    class n4 networking
    class n1 config
    class n3,n6 missing
`, dependency.GenerateMermaid(g))

	first := dependency.GenerateMermaid(g)
	for range 20 {
		require.Equal(t, first, dependency.GenerateMermaid(buildYAML(t, groupedYAML, dependency.Options{})))
	}
}

func TestGenerateMermaid_GenerateName(t *testing.T) {
	mermaid := dependency.GenerateMermaid(buildYAML(t, generatedYAML, dependency.Options{}))

	assert.Contains(t, mermaid, `["Job<br/>mig-*"]`)
	assert.Contains(t, mermaid, `["Job<br/>mig-*(2)"]`)
}

func TestGenerateMermaid_AutoscalingClass(t *testing.T) {
	mermaid := dependency.GenerateMermaid(graphOf(map[string][]dep{
		"HorizontalPodAutoscaler/web": {{ChildID: "Deployment/web", Reason: "scaleTargetRef"}},
	}))

	assert.Contains(t, mermaid, "classDef autoscaling fill:#FCE4D6,stroke:#333")
}
