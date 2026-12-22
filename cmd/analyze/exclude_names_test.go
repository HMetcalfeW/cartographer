package cmd_test

import (
	"bytes"
	"encoding/json"
	"html"
	"image/png"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/cmd"
	analyze "github.com/HMetcalfeW/cartographer/cmd/analyze"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// excludeNamesYAML pairs each object to be excluded with one of another kind
// that shares its name (Service and Deployment "web") or matches its glob
// (the RoleBinding).
const excludeNamesYAML = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
        - name: web
          image: nginx
          envFrom:
            - configMapRef:
                name: app-config
---
apiVersion: v1
kind: Service
metadata:
  name: web
spec:
  selector:
    app: web
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: system:node
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: system:node
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: system:reader
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: system:reader
`

const excludeNamesConfig = `
exclude:
  names:
    - Service/web
    - ClusterRoleBinding/system:*
`

var (
	keptNodes = []string{
		"ConfigMap/app-config",
		"Deployment/web",
		"Role/system:reader",
		"RoleBinding/system:reader",
	}
	keptEdges = []string{
		"Deployment/web->ConfigMap/app-config",
		"RoleBinding/system:reader->Role/system:reader",
	}

	// JSON has IDs, which keep the namespace that a diagram of one leaves out.
	keptIDs = []string{
		"default/ConfigMap/app-config",
		"default/Deployment/web",
		"default/Role/system:reader",
		"default/RoleBinding/system:reader",
	}
	keptIDEdges = []string{
		"default/Deployment/web->default/ConfigMap/app-config",
		"default/RoleBinding/system:reader->default/Role/system:reader",
	}
)

func runExcludeNames(t *testing.T, config string, args ...string) []byte {
	t.Helper()
	return runConfigured(t, excludeNamesYAML, config, args...)
}

// runConfigured runs analyze with the given config, cut off from the user's
// own config and kubeconfig and from state that earlier tests left behind.
func runConfigured(t *testing.T, yaml, config string, args ...string) []byte {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KUBECONFIG", writeTestInput(t, ""))

	root := cmd.RootCmd
	reset := func() {
		viper.Reset()
		require.NoError(t, root.PersistentFlags().Set("config", ""))
		// By name, and skipping absent ones, so that removing a flag does not
		// break this.
		for _, name := range []string{"input", "chart", "cluster", "all-namespaces", "namespace", "output-format", "output-file"} {
			if f := analyze.AnalyzeCmd.Flags().Lookup(name); f != nil {
				require.NoError(t, f.Value.Set(f.DefValue))
			}
		}
	}
	reset()
	t.Cleanup(reset)

	root.SetArgs(append([]string{
		"analyze",
		"--config", writeTestInput(t, config),
		"--input", writeTestInput(t, yaml),
	}, args...))
	out, errOut := new(bytes.Buffer), new(bytes.Buffer)
	root.SetOut(out)
	root.SetErr(errOut)
	require.NoError(t, root.Execute())
	return out.Bytes()
}

func jsonGraph(t *testing.T, output []byte) (nodes, edges []string) {
	t.Helper()
	var graph dependency.JSONGraph
	require.NoError(t, json.Unmarshal(output, &graph))
	for _, n := range graph.Nodes {
		nodes = append(nodes, n.ID)
	}
	for _, e := range graph.Edges {
		edges = append(edges, e.From+"->"+e.To)
	}
	return nodes, edges
}

func dotGraph(t *testing.T, output []byte) (nodes, edges []string) {
	t.Helper()
	for _, m := range regexp.MustCompile(`(?m)^  "([^"]+)" \[fillcolor=`).FindAllStringSubmatch(string(output), -1) {
		nodes = append(nodes, m[1])
	}
	for _, m := range regexp.MustCompile(`(?m)^  "([^"]+)" -> "([^"]+)"`).FindAllStringSubmatch(string(output), -1) {
		edges = append(edges, m[1]+"->"+m[2])
	}
	return nodes, edges
}

func mermaidGraph(t *testing.T, output []byte) (nodes, edges []string) {
	t.Helper()
	labels := map[string]string{}
	for _, m := range regexp.MustCompile(`(\w+)\["([^"]+)"\]`).FindAllStringSubmatch(string(output), -1) {
		labels[m[1]] = m[2]
		nodes = append(nodes, m[2])
	}
	for _, m := range regexp.MustCompile(`(\w+) --> \|[^|]*\| (\w+)`).FindAllStringSubmatch(string(output), -1) {
		edges = append(edges, labels[m[1]]+"->"+labels[m[2]])
	}
	return nodes, edges
}

// svgGraph reads the <title> GraphViz gives every node and edge.
func svgGraph(t *testing.T, output []byte) (nodes, edges []string) {
	t.Helper()
	for _, m := range regexp.MustCompile(`<title>([^<]*)</title>`).FindAllStringSubmatch(string(output), -1) {
		switch title := html.UnescapeString(m[1]); {
		case strings.Contains(title, "->"):
			edges = append(edges, title)
		case title != "G" && title != "legend":
			nodes = append(nodes, title)
		}
	}
	return nodes, edges
}

func TestAnalyzeCommand_ExcludeNames(t *testing.T) {
	tests := []struct {
		format string
		parse  func(*testing.T, []byte) ([]string, []string)
		image  bool
	}{
		{format: "dot", parse: dotGraph},
		{format: "mermaid", parse: mermaidGraph},
		{format: "json", parse: jsonGraph},
		{format: "svg", parse: svgGraph, image: true},
		{format: "png", image: true},
	}

	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			if tt.image && !graphvizAvailable() {
				t.Skip("graphviz not installed")
			}
			outputPath := tempOutputPath(t, "exclude-*."+tt.format)

			runExcludeNames(t, excludeNamesConfig, "--output-format", tt.format, "--output-file", outputPath)

			output, err := os.ReadFile(outputPath)
			require.NoError(t, err)
			if tt.parse == nil {
				_, err := png.Decode(bytes.NewReader(output))
				assert.NoError(t, err)
				return
			}
			nodes, edges := tt.parse(t, output)
			wantNodes, wantEdges := keptNodes, keptEdges
			if tt.format == "json" {
				wantNodes, wantEdges = keptIDs, keptIDEdges
			}
			assert.ElementsMatch(t, wantNodes, nodes)
			assert.ElementsMatch(t, wantEdges, edges)
		})
	}
}

// Without the entries the excluded objects are drawn, so their absence above
// is the filter's doing.
func TestAnalyzeCommand_ExcludeNames_Unfiltered(t *testing.T) {
	nodes, _ := jsonGraph(t, runExcludeNames(t, "exclude:\n  names: []\n", "--output-format", "json"))

	assert.Subset(t, nodes, keptIDs)
	assert.Subset(t, nodes, []string{"default/Service/web", "ClusterRoleBinding/system:node"})
}
