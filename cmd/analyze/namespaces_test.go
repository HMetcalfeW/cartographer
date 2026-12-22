package cmd_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	twoNamespacesYAML = `
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: denyone, namespace: one}
spec: {podSelector: {}}
---
apiVersion: v1
kind: Service
metadata: {name: svcone, namespace: one}
spec: {selector: {app: web}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: pdbone, namespace: one}
spec: {selector: {matchLabels: {app: web}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: webone, namespace: one}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: denytwo, namespace: two}
spec: {podSelector: {}}
---
apiVersion: v1
kind: Service
metadata: {name: svctwo, namespace: two}
spec: {selector: {app: web}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: pdbtwo, namespace: two}
spec: {selector: {matchLabels: {app: web}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: webtwo, namespace: two}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
`

	// lookalikesYAML mixes custom resources that reuse built-in kinds, an
	// ExternalName Service, null pod labels and a quoted RBAC name.
	lookalikesYAML = `
apiVersion: projectcalico.org/v3
kind: NetworkPolicy
metadata: {name: calico}
spec: {selector: "app == 'db'"}
---
apiVersion: serving.knative.dev/v1
kind: Service
metadata: {name: knative}
spec: {template: {spec: {containers: []}}}
---
apiVersion: apigateway.aws.upbound.io/v1beta1
kind: Deployment
metadata: {name: gateway}
spec: {forProvider: {region: us}}
---
apiVersion: v1
kind: Service
metadata: {name: external}
spec: {type: ExternalName, externalName: db.example.com, selector: {app: web}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: deny}
spec: {podSelector: {}}
---
apiVersion: batch/v1
kind: Job
metadata: {name: migrate}
spec:
  template:
    metadata:
      labels:
    spec: {containers: []}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: 'team "a"'}
roleRef: {kind: ClusterRole, name: view, apiGroup: rbac.authorization.k8s.io}
`
)

var (
	twoNamespacesWantEdges = []dependency.JSONEdge{
		{From: "one/NetworkPolicy/denyone", To: "one/Deployment/webone", Reason: "podSelector"},
		{From: "two/NetworkPolicy/denytwo", To: "two/Deployment/webtwo", Reason: "podSelector"},
		{From: "one/PodDisruptionBudget/pdbone", To: "one/Deployment/webone", Reason: "pdbSelector"},
		{From: "two/PodDisruptionBudget/pdbtwo", To: "two/Deployment/webtwo", Reason: "pdbSelector"},
		{From: "one/Service/svcone", To: "one/Deployment/webone", Reason: "selector"},
		{From: "two/Service/svctwo", To: "two/Deployment/webtwo", Reason: "selector"},
	}

	lookalikesWantEdges = []dependency.JSONEdge{
		{From: `ClusterRoleBinding/team "a"`, To: "ClusterRole/view", Reason: "roleRef"},
		{From: "NetworkPolicy/deny", To: "Deployment/web", Reason: "podSelector"},
		{From: "NetworkPolicy/deny", To: "Job/migrate", Reason: "podSelector"},
	}

	// lookalikesWantJSONEdges are the same edges by ID. The drawn names leave
	// out the one namespace in use.
	lookalikesWantJSONEdges = []dependency.JSONEdge{
		{From: `ClusterRoleBinding/team "a"`, To: "ClusterRole/view", Reason: "roleRef"},
		{From: "default/NetworkPolicy/deny", To: "default/Deployment/web", Reason: "podSelector"},
		{From: "default/NetworkPolicy/deny", To: "default/Job/migrate", Reason: "podSelector"},
	}
)

func assertJSONEdges(t *testing.T, yaml string, want []dependency.JSONEdge) {
	t.Helper()
	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(runAnalyzeToStdout(t, yaml, "json")), &graph))
	assert.ElementsMatch(t, want, graph.Edges)
}

func assertDOTEdges(t *testing.T, yaml string, want []dependency.JSONEdge) {
	t.Helper()
	out := runAnalyzeToStdout(t, yaml, "dot")
	quote := strings.NewReplacer(`"`, `\"`)
	for _, e := range want {
		assert.Contains(t, out, `"`+quote.Replace(e.From)+`" -> "`+quote.Replace(e.To)+`" [label="`+e.Reason+`"]`)
	}
	assert.Equal(t, len(want), strings.Count(out, "->"))
}

func assertMermaidEdges(t *testing.T, yaml string, want []dependency.JSONEdge) {
	t.Helper()
	out := runAnalyzeToStdout(t, yaml, "mermaid")
	labelOf := map[string]string{}
	for _, m := range selectorMermaidNodeRe.FindAllStringSubmatch(out, -1) {
		labelOf[m[1]] = strings.ReplaceAll(m[2], "#quot;", `"`)
	}
	var got []dependency.JSONEdge
	for _, m := range selectorMermaidEdgeRe.FindAllStringSubmatch(out, -1) {
		require.Contains(t, labelOf, m[1])
		require.Contains(t, labelOf, m[3])
		got = append(got, dependency.JSONEdge{From: labelOf[m[1]], To: labelOf[m[3]], Reason: m[2]})
	}
	assert.ElementsMatch(t, want, got)
}

func assertPNG(t *testing.T, yaml string) {
	t.Helper()
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping PNG integration test")
	}
	data := runAnalyzeToFile(t, yaml, "png", "namespaces-*.png")
	require.Greater(t, len(data), 4)
	assert.Equal(t, []byte{0x89, 0x50, 0x4E, 0x47}, data[:4])
}

func assertSVGEdges(t *testing.T, yaml string, want []dependency.JSONEdge) {
	t.Helper()
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping SVG integration test")
	}
	svg := string(runAnalyzeToFile(t, yaml, "svg", "namespaces-*.svg"))
	escape := strings.NewReplacer(`"`, "&quot;", "-", "&#45;")
	for _, e := range want {
		assert.Contains(t, svg, "<title>"+escape.Replace(e.From)+"&#45;&gt;"+escape.Replace(e.To)+"</title>")
	}
	assert.Equal(t, len(want), strings.Count(svg, `class="edge"`))
}

func TestAnalyzeCommand_TwoNamespaces_JSON(t *testing.T) {
	assertJSONEdges(t, twoNamespacesYAML, twoNamespacesWantEdges)
}

func TestAnalyzeCommand_TwoNamespaces_DOT(t *testing.T) {
	assertDOTEdges(t, twoNamespacesYAML, twoNamespacesWantEdges)
}

func TestAnalyzeCommand_TwoNamespaces_Mermaid(t *testing.T) {
	assertMermaidEdges(t, twoNamespacesYAML, twoNamespacesWantEdges)
}

func TestAnalyzeCommand_TwoNamespaces_PNG(t *testing.T) {
	assertPNG(t, twoNamespacesYAML)
}

func TestAnalyzeCommand_TwoNamespaces_SVG(t *testing.T) {
	assertSVGEdges(t, twoNamespacesYAML, twoNamespacesWantEdges)
}

func TestAnalyzeCommand_Lookalikes_JSON(t *testing.T) {
	assertJSONEdges(t, lookalikesYAML, lookalikesWantJSONEdges)
}

func TestAnalyzeCommand_Lookalikes_DOT(t *testing.T) {
	assertDOTEdges(t, lookalikesYAML, lookalikesWantEdges)
}

func TestAnalyzeCommand_Lookalikes_Mermaid(t *testing.T) {
	assertMermaidEdges(t, lookalikesYAML, lookalikesWantEdges)
}

func TestAnalyzeCommand_Lookalikes_PNG(t *testing.T) {
	assertPNG(t, lookalikesYAML)
}

func TestAnalyzeCommand_Lookalikes_SVG(t *testing.T) {
	assertSVGEdges(t, lookalikesYAML, lookalikesWantEdges)
}
