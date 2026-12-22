package cmd

import (
	"bytes"
	"encoding/json"
	"html"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	allFormats = []string{"dot", "mermaid", "json", "svg", "png"}
)

// run calls Main with no config file or kubeconfig of the developer's in reach.
func run(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "kubeconfig"))
	return call(stdin, args...)
}

// call is run for a test that has set up its own HOME and KUBECONFIG.
func call(stdin string, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Main(args, strings.NewReader(stdin), &out, &errOut)
	return code, out.String(), errOut.String()
}

// analyze analyzes yaml in format and returns the graph: from the output file
// when toFile is set or the format is an image, else from stdout. It fails the
// test unless the graph opens as the format does.
func analyze(t *testing.T, yaml, format string, toFile bool, args ...string) []byte {
	t.Helper()
	image := format == "png" || format == "svg"
	if image && !graphvizAvailable() {
		t.Skip("graphviz not installed")
	}

	runArgs := []string{"analyze", "--input", writeTestInput(t, yaml), "--output-format", format}
	var outputFile string
	if toFile || image {
		outputFile = filepath.Join(t.TempDir(), "graph."+format)
		runArgs = append(runArgs, "--output-file", outputFile)
	}

	code, stdout, stderr := run(t, "", append(runArgs, args...)...)
	require.Equal(t, 0, code, stderr)

	output := []byte(stdout)
	if outputFile != "" {
		assert.Empty(t, stdout)
		var err error
		output, err = os.ReadFile(outputFile)
		require.NoError(t, err)
	}
	assertOpening(t, format, output)
	return output
}

func assertOpening(t *testing.T, format string, output []byte) {
	t.Helper()
	text := string(output)
	switch format {
	case "dot":
		assert.True(t, strings.HasPrefix(text, "digraph"), "not DOT: %.60q", text)
	case "mermaid":
		assert.True(t, strings.HasPrefix(text, "flowchart"), "not Mermaid: %.60q", text)
	case "json":
		assert.True(t, json.Valid(output), "not JSON: %.60q", text)
	case "svg":
		assert.Contains(t, text, "<svg")
		assert.Contains(t, text, "</svg>")
	case "png":
		_, err := png.Decode(bytes.NewReader(output))
		assert.NoError(t, err)
	default:
		t.Fatalf("no check for format %q", format)
	}
}

// resources is what an output must and must not name.
type resources struct {
	present []string
	absent  []string
}

func assertNamed(t *testing.T, output []byte, want resources) {
	t.Helper()
	// Undo the escaping that each format applies to a name, and join the two
	// lines of a Mermaid label, writing an abbreviated kind out.
	text := strings.NewReplacer(
		`\"`, `"`, "#quot;", `"`,
		`["HPA<br/>`, `["HorizontalPodAutoscaler/`,
		`["PDB<br/>`, `["PodDisruptionBudget/`,
		`["PVC<br/>`, `["PersistentVolumeClaim/`,
		"<br/>", "/",
	).Replace(html.UnescapeString(string(output)))
	for _, name := range want.present {
		assert.True(t, named(text, name), "%s is not named in:\n%s", name, text)
	}
	// Any occurrence counts, so that absence cannot pass on how a name is written.
	for _, name := range want.absent {
		assert.NotContains(t, text, name)
	}
}

// named reports whether text holds name whole, so that "Service/web" is not
// found in "Service/web-svc", nor "Role/view" in "ClusterRole/view". A namespace
// may come before it.
func named(text, name string) bool {
	return regexp.MustCompile(`(^|[^\w.-])` + regexp.QuoteMeta(name) + `($|[^\w.:*(-])`).MatchString(text)
}

// assertEveryFormat analyzes yaml in every format. JSON must name what ids says,
// by full ID, and DOT, Mermaid and SVG what drawn says. A PNG has no text to
// read, so it only has to decode.
func assertEveryFormat(t *testing.T, yaml string, ids, drawn resources, args ...string) {
	t.Helper()
	for _, format := range allFormats {
		t.Run(format, func(t *testing.T) {
			output := analyze(t, yaml, format, false, args...)
			switch format {
			case "png":
			case "json":
				assertNamed(t, output, ids)
			default:
				assertNamed(t, output, drawn)
			}
		})
	}
}

func TestNamed(t *testing.T) {
	tests := []struct {
		text string
		name string
		want bool
	}{
		{text: `"Service/web"`, name: "Service/web", want: true},
		{text: `>Service/web<`, name: "Service/web", want: true},
		{text: `"prod/Service/web"`, name: "Service/web", want: true},
		{text: `"Service/web-svc"`, name: "Service/web"},
		{text: `"Service/web.v2"`, name: "Service/web"},
		{text: `"ClusterRole/view"`, name: "Role/view"},
		{text: `"Role/system:node"`, name: "Role/system"},
		{text: `"Job/mig-*(2)"`, name: "Job/mig-*"},
		{text: `"Job/mig-*(2)"`, name: "Job/mig-*(2)", want: true},
		{text: `"Secret/my-app"`, name: "Secret/my.app"},
	}
	for _, tt := range tests {
		t.Run(tt.name+" in "+tt.text, func(t *testing.T) {
			assert.Equal(t, tt.want, named(tt.text, tt.name))
		})
	}
}
