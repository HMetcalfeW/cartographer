package cmd_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/cmd"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	loneConfigMapYAML = `
apiVersion: v1
kind: ConfigMap
metadata:
  name: standalone
data:
  key: value
`

	similarSecretNamesYAML = `
apiVersion: v1
kind: Secret
metadata:
  name: my-app
---
apiVersion: v1
kind: Secret
metadata:
  name: my.app
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
        - name: web
          image: nginx
          envFrom:
            - secretRef:
                name: my-app
      volumes:
        - name: dotted
          secret:
            secretName: my.app
`
)

// runAnalyzeToStdout runs the analyze command in the given format and returns
// stdout. The output file is reset explicitly because RootCmd flag values
// persist between Execute calls.
func runAnalyzeToStdout(t *testing.T, yaml, format string) string {
	t.Helper()
	inputPath := writeTestInput(t, yaml)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", format, "--output-file", ""})
	buf := new(bytes.Buffer)
	root.SetOut(buf)
	root.SetErr(new(bytes.Buffer))

	require.NoError(t, root.Execute())
	return buf.String()
}

func runAnalyzeToFile(t *testing.T, yaml, format, pattern string) []byte {
	t.Helper()
	inputPath := writeTestInput(t, yaml)
	outputPath := tempOutputPath(t, pattern)

	root := cmd.RootCmd
	root.SetArgs([]string{"analyze", "--input", inputPath, "--output-format", format, "--output-file", outputPath})
	root.SetOut(new(bytes.Buffer))
	root.SetErr(new(bytes.Buffer))
	require.NoError(t, root.Execute())

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	return data
}

func TestAnalyzeCommand_OrphansOmitted_JSON(t *testing.T) {
	out := runAnalyzeToStdout(t, loneConfigMapYAML, "json")

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(out), &graph))
	assert.NotNil(t, graph.Nodes)
	assert.NotNil(t, graph.Edges)
	assert.Empty(t, graph.Nodes)
	assert.Empty(t, graph.Edges)
	assert.Contains(t, out, `"edges": []`)
	assert.Contains(t, out, `"nodes": []`)
	assert.NotContains(t, out, "null")
	assert.NotContains(t, out, "ConfigMap/standalone")
}

func TestAnalyzeCommand_OrphansOmitted_DOT(t *testing.T) {
	out := runAnalyzeToStdout(t, loneConfigMapYAML, "dot")
	assert.NotContains(t, out, "ConfigMap/standalone")
	assert.NotContains(t, out, "->")
}

func TestAnalyzeCommand_OrphansOmitted_Mermaid(t *testing.T) {
	out := runAnalyzeToStdout(t, loneConfigMapYAML, "mermaid")
	assert.NotContains(t, out, "ConfigMap/standalone")
	assert.NotContains(t, out, "-->")
}

func TestAnalyzeCommand_SimilarNames_Mermaid(t *testing.T) {
	out := runAnalyzeToStdout(t, similarSecretNamesYAML, "mermaid")

	assert.Equal(t, 1, strings.Count(out, `["Secret/my-app"]`))
	assert.Equal(t, 1, strings.Count(out, `["Secret/my.app"]`))
	assert.Equal(t, 2, strings.Count(out, "-->"))

	ids := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		id, label, ok := strings.Cut(strings.TrimSpace(line), "[")
		if !ok {
			continue
		}
		ids[id] = strings.TrimSuffix(label, "]")
	}
	require.Len(t, ids, 3, "Deployment and both Secrets get their own node ID")
	assert.Equal(t, `"Secret/my-app"`, ids["n2"])
	assert.Equal(t, `"Secret/my.app"`, ids["n3"])
}

func TestAnalyzeCommand_SimilarNames_JSON(t *testing.T) {
	out := runAnalyzeToStdout(t, similarSecretNamesYAML, "json")

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(out), &graph))
	var ids []string
	for _, n := range graph.Nodes {
		ids = append(ids, n.ID)
	}
	assert.Equal(t, []string{"default/Deployment/web", "default/Secret/my-app", "default/Secret/my.app"}, ids)
	assert.Len(t, graph.Edges, 2)
}

func TestAnalyzeCommand_SimilarNames_DOT(t *testing.T) {
	out := runAnalyzeToStdout(t, similarSecretNamesYAML, "dot")
	assert.Contains(t, out, `"Secret/my-app" [fillcolor=`)
	assert.Contains(t, out, `"Secret/my.app" [fillcolor=`)
	assert.Equal(t, 2, strings.Count(out, "->"))
}

func TestAnalyzeCommand_SimilarNames_PNG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping PNG integration test")
	}
	data := runAnalyzeToFile(t, similarSecretNamesYAML, "png", "similar-*.png")
	require.Greater(t, len(data), 4)
	assert.Equal(t, []byte{0x89, 0x50, 0x4E, 0x47}, data[:4])
}

func TestAnalyzeCommand_SimilarNames_SVG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping SVG integration test")
	}
	data := string(runAnalyzeToFile(t, similarSecretNamesYAML, "svg", "similar-*.svg"))
	assert.Contains(t, data, "<svg")
	assert.Contains(t, data, "<title>Secret/my&#45;app</title>", "SVG escapes hyphens")
	assert.Contains(t, data, "<title>Secret/my.app</title>")
}
