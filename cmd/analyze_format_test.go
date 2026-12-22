package cmd

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	// drawnFormats are all of them: allFormats, which the harness can check,
	// and the tree.
	drawnFormats = append([]string{graphTree}, allFormats...)
)

func isImage(format string) bool { return format == graphPNG || format == graphSVG }

func needGraphviz(t *testing.T, format string) {
	t.Helper()
	if isImage(format) && !graphvizAvailable() {
		t.Skip("graphviz not installed")
	}
}

// writtenBy runs a successful analyze that writes to path and prints nothing,
// and returns what the file holds.
func writtenBy(t *testing.T, path string, args ...string) []byte {
	t.Helper()
	code, stdout, stderr := run(t, "", append([]string{"analyze", "--out", path}, args...)...)
	require.Equal(t, 0, code, stderr)
	assert.Empty(t, stdout)
	assert.Empty(t, stderr)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

// The tree is the default, headed by the name of what was read.
func TestAnalyzeCommand_DefaultTree(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.yaml")
	writeFile(t, file, multiResourceYAML)
	dir := writeDir(t, map[string]string{"app.yaml": multiResourceYAML})

	tests := []struct {
		name  string
		stdin string
		args  []string
		title string
	}{
		{name: "file", args: []string{file}, title: "app.yaml"},
		{name: "directory", args: []string{dir}, title: filepath.Base(dir)},
		{name: "stdin", stdin: multiResourceYAML, title: "stdin"},
		{name: "-o tree", args: []string{file, "-o", "tree"}, title: "app.yaml"},
		{name: "--output tree", args: []string{file, "--output", "tree"}, title: "app.yaml"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tt.stdin, append([]string{"analyze"}, tt.args...)...)

			require.Equal(t, 0, code, stderr)
			assert.Empty(t, stderr)
			assert.True(t, strings.HasPrefix(stdout, tt.title+" "), stdout)
			assertNamed(t, []byte(stdout), resources{present: []string{"Deployment/web", "Service/web-svc", "Secret/db-creds"}})
		})
	}
}

func TestAnalyzeCommand_Cluster_TreeTitleIsTheContext(t *testing.T) {
	isolate(t)
	serveObjects(t, map[string]string{
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"template":{"spec":{"serviceAccountName":"web"}}}}`,
	})

	code, stdout, stderr := call("", "analyze", "--cluster")

	require.Equal(t, 0, code, stderr)
	assert.True(t, strings.HasPrefix(stdout, "x "), stdout)
	assertNamed(t, []byte(stdout), resources{present: []string{"Deployment/web", "ServiceAccount/web"}})
}

// Each extension picks its format, in any case, and -o picks it for any file.
func TestAnalyzeCommand_FormatFromExtension(t *testing.T) {
	input := writeTestInput(t, multiResourceYAML)

	tests := []struct {
		file   string
		format string
	}{
		{file: "graph.txt", format: graphTree},
		{file: "graph.dot", format: graphDOT},
		{file: "graph.gv", format: graphDOT},
		{file: "graph.mmd", format: graphMermaid},
		{file: "graph.mermaid", format: graphMermaid},
		{file: "graph.json", format: graphJSON},
		{file: "graph.png", format: graphPNG},
		{file: "graph.svg", format: graphSVG},
		{file: "graph.TXT", format: graphTree},
		{file: "graph.Mmd", format: graphMermaid},
		{file: "graph.JSON", format: graphJSON},
		{file: "graph.SVG", format: graphSVG},
	}

	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			needGraphviz(t, tt.format)
			dir := t.TempDir()
			want := writtenBy(t, filepath.Join(dir, "no-extension"), input, "-o", tt.format)
			if tt.format != graphTree {
				assertOpening(t, tt.format, want)
			}

			assert.Equal(t, want, writtenBy(t, filepath.Join(dir, tt.file), input), "extension alone")
			assert.Equal(t, want, writtenBy(t, filepath.Join(dir, "named-"+tt.file), input, "-o", tt.format), "with -o")
		})
	}
}

// Stdout gets the bytes that a file would hold, and text ends in one newline.
func TestAnalyzeCommand_StdoutMatchesFile(t *testing.T) {
	input := writeTestInput(t, multiResourceYAML)

	for _, format := range graphFormats {
		t.Run(format, func(t *testing.T) {
			needGraphviz(t, format)
			file := string(writtenBy(t, filepath.Join(t.TempDir(), "graph"), input, "-o", format))

			outs := [][]string{{"--out", "-"}, nil}
			if format == graphPNG || format == graphSVG {
				outs = outs[:1]
			} else {
				assert.Equal(t, strings.TrimRight(file, "\n")+"\n", file)
			}
			for _, out := range outs {
				code, stdout, stderr := run(t, "", append([]string{"analyze", input, "-o", format}, out...)...)

				require.Equal(t, 0, code, stderr)
				assert.Empty(t, stderr)
				assert.True(t, file == stdout, "%q differs from the file", out)
			}
		})
	}
}

func TestAnalyzeCommand_OutDashIsTheTreeOnStdout(t *testing.T) {
	t.Chdir(t.TempDir())

	_, want, _ := run(t, multiResourceYAML, "analyze")
	code, stdout, stderr := run(t, multiResourceYAML, "analyze", "--out", "-")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, want, "Deployment/web")
	assert.Equal(t, want, stdout)
	assert.NoFileExists(t, "-")
}

func TestAnalyzeCommand_OutputUsageErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.yaml")
	const (
		unknown = "unknown output format "
		known   = ": use tree, dot, mermaid, json, png or svg"
		image   = " needs --out FILE, or --out - for stdout"
	)

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "unknown format", args: []string{"-o", "gif"}, want: unknown + `"gif"` + known},
		{name: "empty format", args: []string{"-o", ""}, want: unknown + `""` + known},
		{name: "format in another case", args: []string{"-o", "DOT"}, want: unknown + `"DOT"` + known},
		{name: "unknown format beside a known extension", args: []string{"-o", "gif", "--out", "g.dot"}, want: unknown + `"gif"` + known},
		{name: "unknown extension", args: []string{"--out", "g.gif"}, want: `--out "g.gif": unknown extension; choose the format with -o`},
		{name: "no extension", args: []string{"--out", "graph"}, want: `--out "graph": unknown extension; choose the format with -o`},
		{name: "disagreement", args: []string{"-o", "json", "--out", "g.svg"}, want: `--output json does not fit --out "g.svg", which names svg`},
		{name: "disagreement in another case", args: []string{"-o", "tree", "--out", "g.DOT"}, want: `--output tree does not fit --out "g.DOT", which names dot`},
		{name: "png on stdout", args: []string{"-o", "png"}, want: "-o png" + image},
		{name: "svg on stdout", args: []string{"-o", "svg"}, want: "-o svg" + image},
		{name: "empty file name", args: []string{"--out", ""}, want: "--out is empty"},
		{name: "svg to an empty file name", args: []string{"-o", "svg", "--out", ""}, want: "--out is empty"},
		{name: "negative depth", args: []string{"--focus", "web", "--depth", "-1"}, want: "--depth cannot be negative"},
		{name: "negative depth alone", args: []string{"--depth=-1"}, want: "--depth cannot be negative"},
		{name: "depth without focus", args: []string{"--depth", "2"}, want: "--depth can only be used with --focus"},
		{name: "default depth without focus", args: []string{"--depth", "1"}, want: "--depth can only be used with --focus"},
		{name: "empty focus", args: []string{"--focus", ""}, want: `--focus: invalid pattern "": empty part`},
		{name: "focus with too many parts", args: []string{"--focus", "a/b/c/d"}, want: `--focus: invalid pattern "a/b/c/d": more than three parts`},
		{name: "focus with a bad glob", args: []string{"--focus", "Secret/["}, want: `--focus: invalid pattern "Secret/[": syntax error in pattern`},
	}

	for _, tt := range tests {
		for source, path := range map[string][]string{"file": {missing}, "stdin": nil} {
			t.Run(tt.name+" "+source, func(t *testing.T) {
				args := append(append([]string{"analyze"}, path...), tt.args...)

				code, stdout, stderr := runWith(t, unread{t}, args...)

				assert.Equal(t, 2, code)
				assert.Empty(t, stdout)
				assert.Equal(t, "Error: "+tt.want+"\n"+usageHint, stderr)
			})
		}
		t.Run(tt.name+" cluster", func(t *testing.T) {
			isolate(t)
			useCluster(t, func(http.ResponseWriter, *http.Request) { t.Error("the cluster was asked") })

			code, stderr := runAnalyzeCluster(tt.args...)

			assert.Equal(t, 2, code)
			assert.Equal(t, "Error: "+tt.want+"\n"+usageHint, stderr)
		})
	}
}

// A graph without links replaces an older file with the empty document, so that
// no stale diagram is left.
func TestAnalyzeCommand_NoLinks(t *testing.T) {
	input := writeTestInput(t, lonelyYAML)
	const warning = "warning: no links found among 1 resource\n"

	for _, format := range drawnFormats {
		t.Run(format, func(t *testing.T) {
			needGraphviz(t, format)
			output := filepath.Join(t.TempDir(), "graph")
			writeFile(t, output, "an older graph")

			code, stdout, stderr := run(t, "", "analyze", input, "-o", format, "--out", output)

			require.Equal(t, 0, code, stderr)
			assert.Empty(t, stdout)
			assert.Equal(t, warning, stderr)
			written, err := os.ReadFile(output)
			require.NoError(t, err)
			assert.NotContains(t, string(written), "an older graph")
			assert.NotContains(t, string(written), "lonely")
			switch format {
			case graphTree:
				assert.True(t, strings.HasPrefix(string(written), filepath.Base(input)+" "), "%s", written)
			case graphJSON:
				var graph map[string][]any
				require.NoError(t, json.Unmarshal(written, &graph))
				assert.Equal(t, map[string][]any{"nodes": {}, "edges": {}}, graph)
			default:
				assertOpening(t, format, written)
			}
		})
	}

	t.Run("stdout", func(t *testing.T) {
		code, stdout, stderr := run(t, "", "analyze", input, "-o", "json")

		require.Equal(t, 0, code, stderr)
		assert.Equal(t, warning, stderr)
		assert.True(t, json.Valid([]byte(stdout)), stdout)
	})

	t.Run("quiet", func(t *testing.T) {
		code, stdout, stderr := run(t, "", "analyze", input, "-q")

		assert.Equal(t, 0, code)
		assert.Empty(t, stderr)
		assert.NotEmpty(t, stdout)
	})

	t.Run("several resources", func(t *testing.T) {
		two := lonelyYAML + "---\napiVersion: v1\nkind: Secret\nmetadata: {name: other}\n"

		code, _, stderr := run(t, two, "analyze")

		assert.Equal(t, 0, code)
		assert.Equal(t, "warning: no links found among 2 resources\n", stderr)
	})

	t.Run("everything excluded", func(t *testing.T) {
		code, _, stderr := run(t, "", "analyze", input, "--exclude", "ConfigMap")

		assert.Equal(t, 0, code)
		assert.Equal(t, "warning: no links found among 0 resources\n", stderr)
	})
}

// A render that fails leaves an older file as it was.
func TestAnalyzeCommand_FailedRender(t *testing.T) {
	input := writeTestInput(t, multiResourceYAML)
	failing := writeDir(t, map[string]string{"dot": "#!/bin/sh\necho partial\necho boom >&2\nexit 1\n"})
	require.NoError(t, os.Chmod(filepath.Join(failing, "dot"), 0o755))

	tests := []struct {
		name string
		path string
		once []string
	}{
		{name: "no dot", path: t.TempDir(), once: []string{"brew install graphviz", "Install GraphViz:"}},
		{name: "dot fails", path: failing, once: []string{"graphviz rendering failed", "boom"}},
	}

	for _, tt := range tests {
		for _, format := range []string{graphPNG, graphSVG} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				t.Setenv("PATH", tt.path)
				output := filepath.Join(t.TempDir(), "graph."+format)
				writeFile(t, output, "keep me")

				code, stdout, stderr := run(t, "", "analyze", input, "--out", output)

				assert.Equal(t, 2, code)
				assert.Empty(t, stdout)
				assert.True(t, strings.HasPrefix(stderr, "Error: failed to render "+format+": "), stderr)
				assert.NotContains(t, stderr, "for usage")
				for _, text := range tt.once {
					assert.Equal(t, 1, strings.Count(stderr, text), stderr)
				}
				assertContent(t, output, "keep me")
			})
		}
	}
}

func TestAnalyzeCommand_OutputHelp(t *testing.T) {
	code, stdout, _ := run(t, "", "analyze", "--help")

	require.Equal(t, 0, code)
	for _, want := range []string{
		"cartographer analyze manifests.yaml\n", "--out graph.svg", "--focus Deployment/api",
		"-o, --output format", "--out file", "--focus pattern", "--depth int",
	} {
		assert.Contains(t, stdout, want)
	}
	assert.NotContains(t, stdout, "--output-format")
	assert.NotContains(t, stdout, "--output-file")
}
