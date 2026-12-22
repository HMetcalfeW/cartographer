package cmd_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const generateNameYAML = `
apiVersion: batch/v1
kind: Job
metadata:
  generateName: mig-
spec:
  template:
    spec:
      containers:
        - name: migrate
          image: busybox
          envFrom:
            - secretRef:
                name: migcreds
`

func TestAnalyzeCommand_GenerateName_JSON(t *testing.T) {
	out := runAnalyzeToStdout(t, generateNameYAML, "json")

	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal([]byte(out), &graph))
	var ids []string
	for _, n := range graph.Nodes {
		ids = append(ids, n.ID)
	}
	assert.Equal(t, []string{"default/Job/mig-*", "default/Secret/migcreds"}, ids)
	require.Len(t, graph.Edges, 1)
	assert.Equal(t, "default/Job/mig-*", graph.Edges[0].From)
	assert.Equal(t, "default/Secret/migcreds", graph.Edges[0].To)
}

func TestAnalyzeCommand_GenerateName_DOT(t *testing.T) {
	out := runAnalyzeToStdout(t, generateNameYAML, "dot")

	assert.Contains(t, out, `"Job/mig-*" [fillcolor=`)
	assert.Contains(t, out, `"Job/mig-*" -> "Secret/migcreds"`)
	assert.Equal(t, strings.Count(out, "*"), strings.Count(out, `"Job/mig-*"`), "* only inside a quoted ID")
}

func TestAnalyzeCommand_GenerateName_Mermaid(t *testing.T) {
	out := runAnalyzeToStdout(t, generateNameYAML, "mermaid")

	assert.Contains(t, out, `n1["Job/mig-*"]`)
	assert.Contains(t, out, `n2["Secret/migcreds"]`)
	assert.Contains(t, out, "n1 --> |envFrom| n2")
	assert.Equal(t, 1, strings.Count(out, "*"), "* only inside the quoted label")
}

func TestAnalyzeCommand_GenerateName_PNG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping PNG integration test")
	}
	data := runAnalyzeToFile(t, generateNameYAML, "png", "generatename-*.png")
	require.Greater(t, len(data), 4)
	assert.Equal(t, []byte{0x89, 0x50, 0x4E, 0x47}, data[:4])
	empty := runAnalyzeToFile(t, loneConfigMapYAML, "png", "generatename-empty-*.png")
	assert.NotEqual(t, empty, data, "the generated object and its edge are drawn")
}

func TestAnalyzeCommand_GenerateName_SVG(t *testing.T) {
	if !graphvizAvailable() {
		t.Skip("graphviz not installed, skipping SVG integration test")
	}
	data := string(runAnalyzeToFile(t, generateNameYAML, "svg", "generatename-*.svg"))
	assert.Contains(t, data, "<svg")
	assert.Contains(t, data, "<title>Job/mig&#45;*</title>", "SVG escapes hyphens")
	assert.Contains(t, data, "<title>Job/mig&#45;*&#45;&gt;Secret/migcreds</title>")
}
