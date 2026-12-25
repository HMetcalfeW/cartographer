package cmd

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

func assertContent(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, want, string(data))
}

func mode(t *testing.T, path string) fs.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	require.NoError(t, err)
	return info.Mode()
}

// skipAsRoot skips a test of permissions, which do not bind root.
func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
}

func TestWriteOutput(t *testing.T) {
	t.Run("stdout", func(t *testing.T) {
		var stdout bytes.Buffer

		require.NoError(t, writeOutput(&stdout, "", []byte("graph")))

		assert.Equal(t, "graph", stdout.String())
	})

	t.Run("a dash is stdout", func(t *testing.T) {
		t.Chdir(t.TempDir())
		var stdout bytes.Buffer

		require.NoError(t, writeOutput(&stdout, "-", []byte("graph")))

		assert.Equal(t, "graph", stdout.String())
		assert.NoFileExists(t, "-")
	})

	t.Run("a file named dash is written by its path", func(t *testing.T) {
		t.Chdir(t.TempDir())
		var stdout bytes.Buffer

		require.NoError(t, writeOutput(&stdout, "./-", []byte("graph")))

		assertContent(t, "-", "graph")
		assert.Empty(t, stdout.String())
	})

	t.Run("a new file has the usual mode", func(t *testing.T) {
		usual := filepath.Join(t.TempDir(), "usual")
		require.NoError(t, os.WriteFile(usual, nil, 0o644))
		path := filepath.Join(t.TempDir(), "graph.dot")
		var stdout bytes.Buffer

		require.NoError(t, writeOutput(&stdout, path, []byte("graph")))

		assertContent(t, path, "graph")
		assert.Equal(t, mode(t, usual), mode(t, path))
		assert.Empty(t, stdout.String())
	})

	t.Run("a longer file is truncated and keeps its mode", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "graph.dot")
		require.NoError(t, os.WriteFile(path, []byte("an older, longer graph"), 0o600))

		require.NoError(t, writeOutput(nil, path, []byte("graph")))

		assertContent(t, path, "graph")
		assert.Equal(t, fs.FileMode(0o600), mode(t, path))
	})

	t.Run("a symlink is written through", func(t *testing.T) {
		dir := t.TempDir()
		target, link := filepath.Join(dir, "target"), filepath.Join(dir, "link")
		require.NoError(t, os.WriteFile(target, []byte("old"), 0o600))
		require.NoError(t, os.Symlink(target, link))

		require.NoError(t, writeOutput(nil, link, []byte("graph")))

		assertContent(t, target, "graph")
		assert.NotZero(t, mode(t, link)&fs.ModeSymlink)
	})

	t.Run("a device is written to", func(t *testing.T) {
		require.NoError(t, writeOutput(nil, os.DevNull, []byte("graph")))

		assert.NotZero(t, mode(t, os.DevNull)&fs.ModeCharDevice)
	})

	t.Run("a file in a directory that takes no new files", func(t *testing.T) {
		skipAsRoot(t)
		dir := t.TempDir()
		path := filepath.Join(dir, "graph.dot")
		require.NoError(t, os.WriteFile(path, []byte("old"), 0o644))
		require.NoError(t, os.Chmod(dir, 0o555))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

		require.NoError(t, writeOutput(nil, path, []byte("graph")))

		assertContent(t, path, "graph")
	})

	t.Run("a read-only file is refused", func(t *testing.T) {
		skipAsRoot(t)
		path := filepath.Join(t.TempDir(), "graph.dot")
		require.NoError(t, os.WriteFile(path, []byte("keep me"), 0o444))

		err := writeOutput(nil, path, []byte("graph"))

		require.EqualError(t, err, fmt.Sprintf("failed to write %q: permission denied", path))
		assertContent(t, path, "keep me")
		assert.Equal(t, fs.FileMode(0o444), mode(t, path))
	})

	for name, path := range map[string]string{
		"a missing directory":         filepath.Join(t.TempDir(), "absent", "graph.dot"),
		"a directory in its place":    t.TempDir(),
		"a file in the directory way": filepath.Join(writeTestInput(t, multiResourceYAML), "graph.dot"),
	} {
		t.Run(name, func(t *testing.T) {
			err := writeOutput(nil, path, []byte("graph"))

			require.Error(t, err)
			assert.Contains(t, err.Error(), fmt.Sprintf("failed to write %q: ", path))
			assert.Equal(t, 1, strings.Count(err.Error(), path), err.Error())
		})
	}
}

// Each of the four places that have a notice prints it unless --quiet is given.
func TestNotices_Quiet(t *testing.T) {
	const badIgnore = `
apiVersion: v1
kind: Pod
metadata: {name: api, annotations: {cartographer/ignore-missing: "oops"}}
spec: {containers: [{name: api, image: "api:1"}]}
`
	skipping := writeDir(t, map[string]string{"app.yaml": multiResourceYAML, "values.yaml": "replicas: 1\n"})

	tests := []struct {
		name   string
		args   []string
		code   int
		notice string
	}{
		{name: "input", args: []string{"analyze", skipping}, notice: "values.yaml"},
		{name: "analyze without links", args: []string{"analyze", writeTestInput(t, lonelyYAML)}, notice: "no links found"},
		{name: "check", args: []string{"check", writeTestInput(t, badIgnore)}, notice: "has no reason"},
		{
			name: "diff", args: []string{"diff", writeTestInput(t, lonelyYAML), writeTestInput(t, badIgnore)},
			code: exitFound, notice: "has no reason",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, loud, stderr := run(t, "", tt.args...)

			require.Equal(t, tt.code, code, stderr)
			assert.True(t, strings.HasPrefix(stderr, "warning: "), stderr)
			assert.Contains(t, stderr, tt.notice)

			code, quiet, stderr := run(t, "", append(tt.args, "--quiet")...)

			assert.Equal(t, tt.code, code)
			assert.Empty(t, stderr)
			assert.Equal(t, loud, quiet)
		})
	}
}

func TestCheckNotRead(t *testing.T) {
	file := writeTestInput(t, multiResourceYAML)
	from := func(path string) *input {
		return &input{sources: parser.Sources{&unstructured.Unstructured{}: {File: path}}}
	}

	tests := []struct {
		name    string
		out     string
		inputs  []*input
		refused bool
	}{
		{name: "the file of the second input", out: file, inputs: []*input{from(""), from(file)}, refused: true},
		{name: "no --out", inputs: []*input{from(file)}},
		{name: "objects of stdin", out: file, inputs: []*input{from("")}},
		{name: "objects of a cluster", out: file, inputs: []*input{{}}},
		{name: "a device that was read", out: os.DevNull, inputs: []*input{from(os.DevNull)}},
		{name: "an --out that is absent", out: filepath.Join(t.TempDir(), "absent"), inputs: []*input{from(file)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := outputOptions{out: tt.out}

			err := options.checkNotRead(tt.inputs...)

			if !tt.refused {
				assert.NoError(t, err)
				return
			}
			var usage usageError
			require.ErrorAs(t, err, &usage)
			assert.EqualError(t, err, fmt.Sprintf("--out %q is a file that objects were read from", tt.out))
		})
	}
}

// refusedOut is the message for an --out that would replace a manifest.
func refusedOut(path string) string {
	return fmt.Sprintf("Error: --out %q is a file that objects were read from\n", path)
}

// assertRefused asserts that args exit 2 because of out, and that no file in
// keep has changed.
func assertRefused(t *testing.T, out string, keep map[string]string, args ...string) {
	t.Helper()
	code, stdout, stderr := run(t, "", append(args, "--out", out)...)

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, refusedOut(out))
	for path, content := range keep {
		assertContent(t, path, content)
	}
}

func TestMain_OutIsAFileThatWasRead(t *testing.T) {
	commands := []struct {
		name    string
		formats []string
		args    func(path, other string) []string
	}{
		{name: "analyze", formats: graphFormats, args: func(path, _ string) []string { return []string{"analyze", path, "-o", "tree"} }},
		{name: "check", formats: reportFormats, args: func(path, _ string) []string { return []string{"check", path} }},
		{name: "diff OLD", formats: diffFormats, args: func(path, other string) []string { return []string{"diff", path, other} }},
		{name: "diff NEW", formats: diffFormats, args: func(path, other string) []string { return []string{"diff", other, path} }},
	}
	// Each names the manifest dir/app.yaml twice: as the PATH and as --out.
	spellings := []struct {
		name  string
		names func(t *testing.T, dir, app string) (path, out string)
	}{
		{name: "the same path", names: func(_ *testing.T, _, app string) (string, string) { return app, app }},
		{name: "another spelling", names: func(_ *testing.T, dir, app string) (string, string) {
			return app, dir + "/../" + filepath.Base(dir) + "/./app.yaml"
		}},
		{name: "a relative path", names: func(t *testing.T, dir, app string) (string, string) {
			t.Helper()
			t.Chdir(dir)
			return app, "app.yaml"
		}},
		{name: "a symlink as --out", names: func(t *testing.T, dir, app string) (string, string) {
			t.Helper()
			link := filepath.Join(dir, "link")
			require.NoError(t, os.Symlink(app, link))
			return app, link
		}},
		{name: "a symlink as PATH", names: func(t *testing.T, dir, app string) (string, string) {
			t.Helper()
			link := filepath.Join(t.TempDir(), "link.yaml")
			require.NoError(t, os.Symlink(app, link))
			return link, app
		}},
		{name: "a hard link", names: func(t *testing.T, dir, app string) (string, string) {
			t.Helper()
			link := filepath.Join(dir, "link")
			require.NoError(t, os.Link(app, link))
			return app, link
		}},
		{name: "a file found in a folder", names: func(_ *testing.T, dir, app string) (string, string) { return dir, app }},
	}

	for _, command := range commands {
		for _, spelling := range spellings {
			t.Run(command.name+" "+spelling.name, func(t *testing.T) {
				dir := writeDir(t, map[string]string{"app.yaml": multiResourceYAML})
				app := filepath.Join(dir, "app.yaml")
				path, out := spelling.names(t, dir, app)
				other := writeTestInput(t, lonelyYAML)

				assertRefused(t, out, map[string]string{app: multiResourceYAML, other: lonelyYAML},
					command.args(path, other)...)
			})
		}

		for _, format := range command.formats {
			t.Run(command.name+" -o "+format, func(t *testing.T) {
				app, other := writeTestInput(t, multiResourceYAML), writeTestInput(t, lonelyYAML)

				assertRefused(t, app, map[string]string{app: multiResourceYAML, other: lonelyYAML},
					append(command.args(app, other), "-o", format)...)
			})
		}
	}

	for _, name := range []string{"analyze", "check"} {
		t.Run(name+" one of several paths", func(t *testing.T) {
			first, second := writeTestInput(t, multiResourceYAML), writeTestInput(t, lonelyYAML)

			assertRefused(t, second, map[string]string{first: multiResourceYAML, second: lonelyYAML},
				name, first, second, "-o", "json")
		})
	}
}

func TestMain_OutThatWasNotRead(t *testing.T) {
	app := writeTestInput(t, multiResourceYAML)

	for _, args := range [][]string{{"analyze"}, {"check"}, {"diff", writeTestInput(t, lonelyYAML)}} {
		args = append(args, app, "-o", "json")

		t.Run(args[0]+" a new file and then the same file", func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.json")
			for _, state := range []string{"new", "existing"} {
				code, stdout, stderr := run(t, "", append(slices.Clone(args), "--out", out)...)

				require.NotEqual(t, exitError, code, "%s: %s", state, stderr)
				assert.Empty(t, stdout)
				assert.FileExists(t, out)
			}
		})

		t.Run(args[0]+" a file that is no input", func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "other.yaml")
			writeFile(t, out, lonelyYAML)

			code, _, stderr := run(t, "", append(slices.Clone(args), "--out", out)...)

			require.NotEqual(t, exitError, code, stderr)
			data, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.NotEqual(t, lonelyYAML, string(data))
		})
	}

	// The second run finds the report of the first in the folder, and skips it.
	for name, args := range map[string]func(dir string) []string{
		"analyze": func(dir string) []string { return []string{"analyze", dir} },
		"check":   func(dir string) []string { return []string{"check", dir} },
		"diff":    func(dir string) []string { return []string{"diff", app, dir} },
	} {
		t.Run(name+" a skipped file in the folder", func(t *testing.T) {
			dir := writeDir(t, map[string]string{"app.yaml": multiResourceYAML})
			out := filepath.Join(dir, "report.json")

			first, _, stderr := run(t, "", append(args(dir), "--out", out)...)
			require.NotEqual(t, exitError, first, stderr)
			report, err := os.ReadFile(out)
			require.NoError(t, err)

			second, _, stderr := run(t, "", append(args(dir), "--out", out)...)

			assert.Equal(t, first, second, stderr)
			assert.Contains(t, stderr, "report.json")
			assertContent(t, out, string(report))
		})
	}

	t.Run("- is stdout, whatever files are named", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeFile(t, "-", multiResourceYAML)

		code, stdout, stderr := run(t, "", "analyze", "./-", "--out", "-")

		require.Equal(t, exitOK, code, stderr)
		assert.NotEmpty(t, stdout)
		assertContent(t, "-", multiResourceYAML)
	})

	for _, name := range []string{"analyze", "check"} {
		t.Run(name+" --cluster", func(t *testing.T) {
			isolate(t)
			useCluster(t, func(w http.ResponseWriter, r *http.Request) {
				items := ""
				if filepath.Base(r.URL.Path) == "configmaps" {
					items = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"flags","namespace":"default"}}`
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"List","items":[%s]}`, items)
			})
			writeFile(t, "out.json", "left from an earlier run")

			code, _, stderr := call("", name, "--cluster", "--out", "out.json")

			require.Equal(t, exitOK, code, stderr)
			data, err := os.ReadFile("out.json")
			require.NoError(t, err)
			assert.NotContains(t, string(data), "earlier run")
		})
	}
}

// Only regular files count, so the standard streams can be PATH and --out.
func TestMain_OutToStandardStreams(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /dev/stdin")
	}
	binary := filepath.Join(t.TempDir(), "cartographer")
	built, err := exec.Command("go", "build", "-o", binary, "github.com/HMetcalfeW/cartographer").CombinedOutput()
	require.NoError(t, err, string(built))
	args := []string{"analyze", "/dev/stdin", "-o", "dot", "--out", "/dev/stdout"}

	t.Run("pipes", func(t *testing.T) {
		cmd := exec.Command(binary, args...)
		cmd.Stdin = strings.NewReader(multiResourceYAML)

		out, err := cmd.Output()

		require.NoError(t, err)
		assert.Contains(t, string(out), "digraph")
	})

	t.Run("files", func(t *testing.T) {
		in, err := os.Open(writeTestInput(t, multiResourceYAML))
		require.NoError(t, err)
		t.Cleanup(func() { _ = in.Close() })
		out, err := os.Create(filepath.Join(t.TempDir(), "graph.dot"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = out.Close() })
		cmd := exec.Command(binary, args...)
		cmd.Stdin, cmd.Stdout = in, out

		require.NoError(t, cmd.Run())

		data, err := os.ReadFile(out.Name())
		require.NoError(t, err)
		assert.Contains(t, string(data), "digraph")
	})
}
