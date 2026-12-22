package cmd_test

import (
	"bytes"
	"encoding/json"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// sameNamesYAML is one release installed in two namespaces.
	sameNamesYAML = `
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: one}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: one}
spec:
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: web, envFrom: [{secretRef: {name: creds}}]}]}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: one}
spec: {selector: {app: web}}
---
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: two}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: two}
spec:
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: web, envFrom: [{secretRef: {name: creds}}]}]}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: two}
spec: {selector: {app: web}}
`

	// partlyNamespacedYAML is a chart that writes the namespace on only some
	// objects.
	partlyNamespacedYAML = `
apiVersion: v1
kind: Service
metadata: {name: web}
spec: {selector: {app: web}}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  tls: [{secretName: tls}]
  rules: [{http: {paths: [{backend: {service: {name: web}}}]}}]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: prod}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: v1
kind: Secret
metadata: {name: tls, namespace: prod}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: view, namespace: prod}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`

	twoGeneratedYAML = generateNameYAML + "---" + generateNameYAML

	oneNamespaceYAML = `
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: view, namespace: prod}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: bot, namespace: prod}]
`
)

var (
	sameNamesWantEdges = []dependency.JSONEdge{
		{From: "one/Deployment/web", To: "one/Secret/creds", Reason: "envFrom"},
		{From: "one/Service/web", To: "one/Deployment/web", Reason: "selector"},
		{From: "two/Deployment/web", To: "two/Secret/creds", Reason: "envFrom"},
		{From: "two/Service/web", To: "two/Deployment/web", Reason: "selector"},
	}

	partlyNamespacedWantEdges = []dependency.JSONEdge{
		{From: "default/Ingress/web", To: "default/Service/web", Reason: "ingressBackend"},
		{From: "default/Ingress/web", To: "prod/Secret/tls", Reason: "tlsSecret"},
		{From: "default/Service/web", To: "prod/Deployment/web", Reason: "selector"},
		{From: "prod/RoleBinding/view", To: "ClusterRole/view", Reason: "roleRef"},
	}

	twoGeneratedWantEdges = []dependency.JSONEdge{
		{From: "Job/mig-*", To: "Secret/migcreds", Reason: "envFrom"},
		{From: "Job/mig-*(2)", To: "Secret/migcreds", Reason: "envFrom"},
	}
)

// inDefault prefixes the namespace that JSON IDs carry and that DOT and Mermaid
// leave out of a single-namespace graph.
func inDefault(edges []dependency.JSONEdge) []dependency.JSONEdge {
	full := make([]dependency.JSONEdge, len(edges))
	for i, e := range edges {
		full[i] = dependency.JSONEdge{From: "default/" + e.From, To: "default/" + e.To, Reason: e.Reason}
	}
	return full
}

func decodeJSONGraph(t *testing.T, yaml string) dependency.JSONGraph {
	t.Helper()
	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(runAnalyzeToStdout(t, yaml, "json")), &graph))
	return graph
}

func assertEveryFormat(t *testing.T, yaml string, jsonWant, drawnWant []dependency.JSONEdge) {
	t.Helper()
	t.Run("JSON", func(t *testing.T) { assertJSONEdges(t, yaml, jsonWant) })
	t.Run("DOT", func(t *testing.T) { assertDOTEdges(t, yaml, drawnWant) })
	t.Run("Mermaid", func(t *testing.T) { assertMermaidEdges(t, yaml, drawnWant) })
	t.Run("PNG", func(t *testing.T) { assertPNG(t, yaml) })
	t.Run("SVG", func(t *testing.T) { assertSVGEdges(t, yaml, drawnWant) })
}

func TestAnalyzeCommand_SameNamesInTwoNamespaces(t *testing.T) {
	assertEveryFormat(t, sameNamesYAML, sameNamesWantEdges, sameNamesWantEdges)

	t.Run("JSON nodes", func(t *testing.T) {
		graph := decodeJSONGraph(t, sameNamesYAML)
		require.Len(t, graph.Nodes, 6)
		assert.Equal(t, dependency.JSONNode{
			ID: "one/Deployment/web", Group: "workloads", APIGroup: "apps", Namespace: "one", Declared: true,
		}, graph.Nodes[0])
	})

	t.Run("PNG draws both", func(t *testing.T) {
		if !graphvizAvailable() {
			t.Skip("graphviz not installed")
		}
		one, _, _ := strings.Cut(sameNamesYAML, "---\napiVersion: v1\nkind: Secret\nmetadata: {name: creds, namespace: two}")
		height := func(yaml string) int {
			img, err := png.Decode(bytes.NewReader(runAnalyzeToFile(t, yaml, "png", "height-*.png")))
			require.NoError(t, err)
			return img.Bounds().Dy()
		}
		assert.Greater(t, height(sameNamesYAML), height(one))
	})
}

func TestAnalyzeCommand_PartlyNamespaced(t *testing.T) {
	assertEveryFormat(t, partlyNamespacedYAML, partlyNamespacedWantEdges, partlyNamespacedWantEdges)

	t.Run("referenced nodes are not declared", func(t *testing.T) {
		declared := map[string]bool{}
		for _, n := range decodeJSONGraph(t, partlyNamespacedYAML).Nodes {
			declared[n.ID] = n.Declared
		}
		assert.Equal(t, map[string]bool{
			"ClusterRole/view":      false,
			"default/Ingress/web":   true,
			"default/Service/web":   true,
			"prod/Deployment/web":   true,
			"prod/RoleBinding/view": true,
			"prod/Secret/tls":       true,
		}, declared)
	})
}

func TestAnalyzeCommand_SharedGenerateName(t *testing.T) {
	assertEveryFormat(t, twoGeneratedYAML, inDefault(twoGeneratedWantEdges), twoGeneratedWantEdges)
}

// One namespace says nothing in a diagram, even next to a cluster-scoped node.
func TestAnalyzeCommand_OneNamespaceLabels(t *testing.T) {
	drawn := []dependency.JSONEdge{
		{From: "RoleBinding/view", To: "ClusterRole/view", Reason: "roleRef"},
		{From: "RoleBinding/view", To: "ServiceAccount/bot", Reason: "subject"},
	}
	full := []dependency.JSONEdge{
		{From: "prod/RoleBinding/view", To: "ClusterRole/view", Reason: "roleRef"},
		{From: "prod/RoleBinding/view", To: "prod/ServiceAccount/bot", Reason: "subject"},
	}
	assertEveryFormat(t, oneNamespaceYAML, full, drawn)
}

// assertConfiguredEveryFormat checks the drawn edges of yaml under config, where
// drawn IDs may differ from JSON IDs.
func assertConfiguredEveryFormat(t *testing.T, yaml, config string, jsonWant, drawnWant []string, args ...string) {
	t.Helper()
	tests := []struct {
		format string
		parse  func(*testing.T, []byte) ([]string, []string)
		want   []string
		image  bool
	}{
		{format: "json", parse: jsonGraph, want: jsonWant},
		{format: "dot", parse: dotGraph, want: drawnWant},
		{format: "mermaid", parse: mermaidGraph, want: drawnWant},
		{format: "svg", parse: svgGraph, want: drawnWant, image: true},
		{format: "png", image: true},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			if tt.image && !graphvizAvailable() {
				t.Skip("graphviz not installed")
			}
			outputPath := tempOutputPath(t, "configured-*."+tt.format)
			runArgs := append([]string{"--output-format", tt.format, "--output-file", outputPath}, args...)
			runConfigured(t, yaml, config, runArgs...)

			output, err := os.ReadFile(outputPath)
			require.NoError(t, err)
			if tt.parse == nil {
				_, err := png.Decode(bytes.NewReader(output))
				assert.NoError(t, err)
				return
			}
			_, edges := tt.parse(t, output)
			assert.ElementsMatch(t, tt.want, edges)
		})
	}
}

func TestAnalyzeCommand_ExcludedKindIsNotReferenced(t *testing.T) {
	assertConfiguredEveryFormat(t, multiResourceYAML, "exclude:\n  kinds: [secret]\n",
		[]string{"default/Service/web-svc->default/Deployment/web"},
		[]string{"Service/web-svc->Deployment/web"})
}

func TestAnalyzeCommand_ExcludeNames_ShownNamespace(t *testing.T) {
	// multiResourceYAML writes no namespace; its IDs show "default".
	t.Run("matches", func(t *testing.T) {
		assertConfiguredEveryFormat(t, multiResourceYAML, "exclude:\n  names: [default/Service/web-svc]\n",
			[]string{"default/Deployment/web->default/Secret/db-creds"},
			[]string{"Deployment/web->Secret/db-creds"})
	})
	t.Run("another namespace does not match", func(t *testing.T) {
		assertConfiguredEveryFormat(t, multiResourceYAML, "exclude:\n  names: [prod/Service/web-svc]\n",
			[]string{
				"default/Deployment/web->default/Secret/db-creds",
				"default/Service/web-svc->default/Deployment/web",
			},
			[]string{"Deployment/web->Secret/db-creds", "Service/web-svc->Deployment/web"})
	})
	t.Run("cluster-scoped objects have no namespace", func(t *testing.T) {
		out := runConfigured(t, excludeNamesYAML, "exclude:\n  names: [default/ClusterRoleBinding/*]\n",
			"--output-format", "json", "--output-file", "")
		nodes, _ := jsonGraph(t, out)
		assert.Contains(t, nodes, "ClusterRoleBinding/system:node")
	})
}

// With file input, --namespace is the namespace of the objects that name none.
func TestAnalyzeCommand_Namespace_FileInput(t *testing.T) {
	const manifest = `
apiVersion: v1
kind: Service
metadata: {name: web}
spec: {selector: {app: web}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: prod}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
`
	t.Run("sets the omitted namespace", func(t *testing.T) {
		assertConfiguredEveryFormat(t, manifest, "",
			[]string{"prod/Service/web->prod/Deployment/web"},
			[]string{"Service/web->Deployment/web"},
			"--namespace", "prod")
	})
	t.Run("without it the namespace is default", func(t *testing.T) {
		full := []string{"default/Service/web->prod/Deployment/web"}
		assertConfiguredEveryFormat(t, manifest, "", full, full)
	})
}

func TestAnalyzeCommand_GraphLog(t *testing.T) {
	const emptyWarning = "No dependencies found; the graph is empty"
	tests := []struct {
		name  string
		yaml  string
		nodes int
		empty bool
	}{
		{"counts drawn nodes only", multiResourceYAML + "---" + loneConfigMapYAML, 3, false},
		{"says the graph is empty", loneConfigMapYAML, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			t.Cleanup(func() { log.StandardLogger().ReplaceHooks(log.LevelHooks{}) })

			runAnalyzeToStdout(t, tt.yaml, "json")

			var messages []string
			var nodes any
			for _, entry := range hook.AllEntries() {
				messages = append(messages, entry.Message)
				if entry.Message == "Built dependency graph" {
					nodes = entry.Data["nodes"]
				}
			}
			assert.Equal(t, tt.nodes, nodes)
			if tt.empty {
				assert.Contains(t, messages, emptyWarning)
				return
			}
			assert.NotContains(t, messages, emptyWarning)
		})
	}
}
