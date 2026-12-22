package dependency_test

import (
	"encoding/json"
	"html"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

var (
	// mermaidNames joins the two lines of each Mermaid label and writes the
	// abbreviated kinds out, so that a node reads as Kind/name.
	mermaidNames = strings.NewReplacer(
		`["HPA<br/>`, `["HorizontalPodAutoscaler/`,
		`["PDB<br/>`, `["PodDisruptionBudget/`,
		`["PVC<br/>`, `["PersistentVolumeClaim/`,
		"<br/>", "/",
	)
)

// assertInEveryFormat fails unless every name appears in the DOT, Mermaid, JSON
// and tree output of g, and, when dot is installed, g renders to PNG and to an
// SVG that contains every name.
func assertInEveryFormat(t *testing.T, g *dependency.Graph, names ...string) {
	t.Helper()
	for format, output := range textOutputs(t, g) {
		for _, name := range names {
			assert.Contains(t, output, name, "%s output", format)
		}
	}
	if !graphvizInstalled() {
		return
	}
	png, err := dependency.RenderImage(t.Context(), g, "png")
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(png), "\x89PNG"), "PNG output")
}

// assertInNoFormat fails if any name appears in the DOT, Mermaid, JSON or tree
// output of g, or, when dot is installed, in its SVG.
func assertInNoFormat(t *testing.T, g *dependency.Graph, names ...string) {
	t.Helper()
	for format, output := range textOutputs(t, g) {
		for _, name := range names {
			assert.NotContains(t, output, name, "%s output", format)
		}
	}
}

// textOutputs returns the formats of g that names can be read from. JSON is
// reduced to its node IDs, which include both ends of every edge.
func textOutputs(t *testing.T, g *dependency.Graph) map[string]string {
	t.Helper()
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(dependency.GenerateJSON(g)), &doc))
	nodes, ok := doc["nodes"].([]any)
	require.True(t, ok, "JSON has no nodes array")
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		node, ok := n.(map[string]any)
		require.True(t, ok, "JSON node is not an object")
		ids[i], ok = node["id"].(string)
		require.True(t, ok, "JSON node has no id")
	}

	outputs := map[string]string{
		"DOT":     dependency.GenerateDOT(g),
		"Mermaid": mermaidNames.Replace(dependency.GenerateMermaid(g)),
		"JSON":    strings.Join(ids, "\n"),
		"tree":    dependency.GenerateTree(g, dependency.TreeOptions{}),
	}
	if graphvizInstalled() {
		svg, err := dependency.RenderImage(t.Context(), g, "svg")
		require.NoError(t, err)
		// SVG writes "-" and other characters as entities.
		outputs["SVG"] = html.UnescapeString(string(svg))
	}
	return outputs
}

func graphvizInstalled() bool {
	_, err := exec.LookPath("dot")
	return err == nil
}
