package cmd_test

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/HMetcalfeW/cartographer/cmd"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// selectorTemplateYAML follows the StatefulSet tutorial: only the pod template
// carries labels, a headless Service selects them, and a default-deny
// NetworkPolicy selects every pod source, including the unlabelled Job.
const selectorTemplateYAML = `
apiVersion: v1
kind: Service
metadata:
  name: nginx
spec:
  clusterIP: None
  selector:
    app: nginx
  ports:
    - port: 80
---
apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: web
spec:
  serviceName: nginx
  selector:
    matchLabels:
      app: nginx
  template:
    metadata:
      labels:
        app: nginx
    spec:
      containers:
        - name: nginx
          image: nginx
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: default-deny
spec:
  podSelector: {}
  policyTypes:
    - Ingress
---
apiVersion: batch/v1
kind: Job
metadata:
  name: migrate
spec:
  template:
    spec:
      restartPolicy: Never
      containers:
        - name: migrate
          image: busybox
`

var (
	selectorWantEdges = []dependency.JSONEdge{
		{From: "Service/nginx", To: "StatefulSet/web", Reason: "selector"},
		{From: "NetworkPolicy/default-deny", To: "StatefulSet/web", Reason: "podSelector"},
		{From: "NetworkPolicy/default-deny", To: "Job/migrate", Reason: "podSelector"},
		{From: "StatefulSet/web", To: "Service/nginx", Reason: "serviceName"},
	}

	selectorMermaidNodeRe = regexp.MustCompile(`(?m)^\s*(\w+)\["([^"]+)"\]\s*$`)
	selectorMermaidEdgeRe = regexp.MustCompile(`(?m)^\s*(\w+)\s*-->\s*\|([^|]+)\|\s*(\w+)\s*$`)
)

// runSelectorAnalyze analyzes selectorTemplateYAML and returns stdout, or the
// output file's content when outputFile is set. Both flags are always passed
// because RootCmd keeps flag values between Execute calls.
func runSelectorAnalyze(t *testing.T, format, outputFile string) []byte {
	t.Helper()
	inputPath := writeTestInput(t, selectorTemplateYAML)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", format, "--output-file", outputFile})
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(buf)
	require.NoError(t, root.Execute())

	if outputFile == "" {
		return buf.Bytes()
	}
	data, err := os.ReadFile(outputFile)
	require.NoError(t, err)
	return data
}

func TestAnalyzeCommand_PodTemplateSelectors_JSON(t *testing.T) {
	out := runSelectorAnalyze(t, "json", "")

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(out, &graph))
	assert.ElementsMatch(t, inDefault(selectorWantEdges), graph.Edges)
}

func TestAnalyzeCommand_PodTemplateSelectors_DOT(t *testing.T) {
	out := string(runSelectorAnalyze(t, "dot", ""))

	assert.Contains(t, out, `"Service/nginx" -> "StatefulSet/web"`)
	assert.Contains(t, out, `"NetworkPolicy/default-deny" -> "StatefulSet/web"`)
	assert.Contains(t, out, `"NetworkPolicy/default-deny" -> "Job/migrate"`)
	assert.NotContains(t, out, `"Service/nginx" -> "Job/migrate"`)
}

func TestAnalyzeCommand_PodTemplateSelectors_Mermaid(t *testing.T) {
	out := string(runSelectorAnalyze(t, "mermaid", ""))

	labelOf := map[string]string{}
	for _, m := range selectorMermaidNodeRe.FindAllStringSubmatch(out, -1) {
		labelOf[m[1]] = m[2]
	}
	var got []string
	for _, m := range selectorMermaidEdgeRe.FindAllStringSubmatch(out, -1) {
		require.Contains(t, labelOf, m[1])
		require.Contains(t, labelOf, m[3])
		got = append(got, labelOf[m[1]]+" -["+m[2]+"]-> "+labelOf[m[3]])
	}
	var want []string
	for _, e := range selectorWantEdges {
		want = append(want, e.From+" -["+e.Reason+"]-> "+e.To)
	}
	assert.ElementsMatch(t, want, got)
}

func TestAnalyzeCommand_PodTemplateSelectors_PNG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping PNG integration test")
	}
	data := runSelectorAnalyze(t, "png", tempOutputPath(t, "selectors-*.png"))

	require.Greater(t, len(data), 4)
	assert.Equal(t, []byte{0x89, 0x50, 0x4E, 0x47}, data[:4])
}

func TestAnalyzeCommand_PodTemplateSelectors_SVG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping SVG integration test")
	}
	svg := string(runSelectorAnalyze(t, "svg", tempOutputPath(t, "selectors-*.svg")))

	assert.Contains(t, svg, "</svg>")
	// Graphviz escapes "-" as &#45; and ">" as &gt; in edge titles.
	assert.Contains(t, svg, "<title>Service/nginx&#45;&gt;StatefulSet/web</title>")
	assert.Contains(t, svg, "<title>NetworkPolicy/default&#45;deny&#45;&gt;StatefulSet/web</title>")
	assert.Contains(t, svg, "<title>NetworkPolicy/default&#45;deny&#45;&gt;Job/migrate</title>")
	assert.NotContains(t, svg, "<title>Service/nginx&#45;&gt;Job/migrate</title>")
}
