package cmd

import (
	"bytes"
	"cmp"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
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
	pipe, writer, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = pipe.Close(), writer.Close() })

	tests := []struct {
		name    string
		out     string
		stdin   io.Reader
		inputs  []*input
		refused bool
	}{
		{name: "the file of the second input", out: file, inputs: []*input{from(""), from(file)}, refused: true},
		{name: "no --out", inputs: []*input{from(file)}},
		{name: "objects of a buffer on stdin", out: file, stdin: strings.NewReader(""), inputs: []*input{from("")}},
		{name: "the file on stdin", out: file, stdin: openFile(t, file), inputs: []*input{from("")}, refused: true},
		{name: "another file on stdin", out: file, stdin: openFile(t, writeTestInput(t, lonelyYAML)), inputs: []*input{from("")}},
		{name: "a pipe on stdin", out: file, stdin: pipe, inputs: []*input{from("")}},
		{name: "a file on stdin that was not read", out: file, stdin: openFile(t, file), inputs: []*input{from(writeTestInput(t, lonelyYAML))}},
		{name: "objects of a cluster", out: file, inputs: []*input{{}}},
		{name: "a device that was read", out: os.DevNull, inputs: []*input{from(os.DevNull)}},
		{name: "an --out that is absent", out: filepath.Join(t.TempDir(), "absent"), inputs: []*input{from(file)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := outputOptions{out: tt.out}

			err := options.checkNotRead(tt.stdin, tt.inputs...)

			if !tt.refused {
				assert.NoError(t, err)
				return
			}
			var usage usageError
			require.ErrorAs(t, err, &usage)
			assert.EqualError(t, err, fmt.Sprintf("--out %q is a file that this run reads", tt.out))
		})
	}
}

// openFile opens path, to stand in for stdin that is redirected from it.
func openFile(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	return file
}

// A file on stdin that can no longer be opened for reading is still read, so it
// must not be written over.
func TestMain_OutIsAWriteOnlyFileOnStdin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no write-only files")
	}
	skipAsRoot(t)
	good := writeTestInput(t, lonelyYAML)
	// writeOnly returns a file that is open for reading, and lets nobody open it
	// for reading again.
	writeOnly := func(t *testing.T, path string) *os.File {
		t.Helper()
		file := openFile(t, path)
		require.NoError(t, os.Chmod(path, 0o200))
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		return file
	}

	for _, args := range [][]string{{"analyze", "-", "-o", "tree"}, {"check", "-"}, {"diff", "-", good}} {
		t.Run(args[0], func(t *testing.T) {
			victim := writeTestInput(t, multiResourceYAML)

			code, stdout, stderr := runWith(t, writeOnly(t, victim), append(slices.Clone(args), "--out", victim)...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, refusedOut(victim))
			require.NoError(t, os.Chmod(victim, 0o600))
			assertContent(t, victim, multiResourceYAML)
		})
	}

	t.Run("a write-only file that is not read", func(t *testing.T) {
		out := writeTestInput(t, "left from an earlier run")
		require.NoError(t, os.Chmod(out, 0o200))
		t.Cleanup(func() { _ = os.Chmod(out, 0o600) })

		code, _, stderr := run(t, "", "check", good, "--out", out)

		require.Equal(t, exitOK, code, stderr)
		require.NoError(t, os.Chmod(out, 0o600))
		data, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "earlier run")
	})
}

// Opening a named pipe waits for the other end, so what only asks which file a
// name leads to must not open one.
func TestMain_OutAndNamedPipes(t *testing.T) {
	t.Run("--out is a pipe", func(t *testing.T) {
		app := writeTestInput(t, multiResourceYAML)
		pipe := filepath.Join(t.TempDir(), "graph.json")
		mkfifo(t, pipe)
		read := make(chan string)
		go func() {
			data, _ := os.ReadFile(pipe)
			read <- string(data)
		}()

		var (
			code   int
			stderr string
			got    string
		)
		finishes(t, func() {
			code, _, stderr = run(t, "", "analyze", app, "-o", "json", "--out", pipe)
			got = <-read
		})

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, got, `"nodes"`)
		assert.NotZero(t, mode(t, pipe)&fs.ModeNamedPipe)
	})

	t.Run("the PATH is a pipe", func(t *testing.T) {
		pipe := filepath.Join(t.TempDir(), "app.yaml")
		mkfifo(t, pipe)
		go func() { _ = os.WriteFile(pipe, []byte(multiResourceYAML), 0o600) }()
		out := filepath.Join(t.TempDir(), "graph.json")
		writeFile(t, out, "left from an earlier run")

		var (
			code   int
			stderr string
		)
		finishes(t, func() { code, _, stderr = run(t, "", "analyze", pipe, "-o", "json", "--out", out) })

		require.Equal(t, exitOK, code, stderr)
		data, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"nodes"`)
	})
}

// refusedOut is the message for an --out that would replace what the run reads.
func refusedOut(path string) string {
	return fmt.Sprintf("Error: --out %q is a file that this run reads\n", path)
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
			useCluster(t, urlUser, func(w http.ResponseWriter, r *http.Request) {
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

// The manifest that is redirected to stdin has no PATH to compare --out with.
func TestMain_OutIsTheFileOnStdin(t *testing.T) {
	good := writeTestInput(t, lonelyYAML)
	commands := []struct {
		name string
		args []string
	}{
		{name: "analyze -", args: []string{"analyze", "-", "-o", "tree"}},
		{name: "analyze without a PATH", args: []string{"analyze", "-o", "tree"}},
		{name: "check -", args: []string{"check", "-"}},
		{name: "check without a PATH", args: []string{"check"}},
		{name: "check one of several paths", args: []string{"check", good, "-"}},
		{name: "diff OLD", args: []string{"diff", "-", good}},
		{name: "diff NEW", args: []string{"diff", good, "-"}},
	}

	for _, command := range commands {
		t.Run(command.name, func(t *testing.T) {
			victim := writeTestInput(t, multiResourceYAML)

			code, stdout, stderr := runWith(t, openFile(t, victim), append(slices.Clone(command.args), "--out", victim)...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, refusedOut(victim))
			assertContent(t, victim, multiResourceYAML)
		})

		t.Run(command.name+" with another file as --out", func(t *testing.T) {
			victim := writeTestInput(t, multiResourceYAML)
			out := filepath.Join(t.TempDir(), "out.json")
			writeFile(t, out, "left from an earlier run")

			code, _, stderr := runWith(t, openFile(t, victim), append(slices.Clone(command.args), "-o", "json", "--out", out)...)

			require.NotEqual(t, exitError, code, stderr)
			data, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.NotContains(t, string(data), "earlier run")
			assertContent(t, victim, multiResourceYAML)
		})

		t.Run(command.name+" from a pipe", func(t *testing.T) {
			stdin, writer, err := os.Pipe()
			require.NoError(t, err)
			t.Cleanup(func() { _ = stdin.Close() })
			_, err = writer.WriteString(multiResourceYAML)
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			out := filepath.Join(t.TempDir(), "report")
			writeFile(t, out, "left from an earlier run")

			code, _, stderr := runWith(t, stdin, append(slices.Clone(command.args), "--out", out)...)

			assert.NotEqual(t, exitError, code, stderr)
		})
	}

	t.Run("a file on stdin that is not read may be --out", func(t *testing.T) {
		out := writeTestInput(t, multiResourceYAML)

		code, _, stderr := runWith(t, openFile(t, out), "analyze", good, "--out", out, "-o", "json")

		assert.Equal(t, exitOK, code, stderr)
	})
}

// Only regular files count, so the standard streams can be PATH and --out.
func TestMain_OutToStandardStreams(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no /dev/stdin")
	}
	binary := filepath.Join(t.TempDir(), "cartographer")
	built, err := exec.Command("go", "build", "-o", binary, "github.com/HMetcalfeW/cartographer").CombinedOutput()
	require.NoError(t, err, string(built))
	isolateEnv(t)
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
		held, err := out.Stat()
		require.NoError(t, err)
		assert.True(t, os.SameFile(held, stat(t, out.Name())), "stdout was replaced")
	})

	t.Run("a link to /dev/stdout", func(t *testing.T) {
		out, err := os.Create(filepath.Join(t.TempDir(), "graph.dot"))
		require.NoError(t, err)
		t.Cleanup(func() { _ = out.Close() })
		link := filepath.Join(t.TempDir(), "link.dot")
		require.NoError(t, os.Symlink("/dev/stdout", link))
		cmd := exec.Command(binary, "analyze", writeTestInput(t, multiResourceYAML), "--out", link)
		cmd.Stdout = out

		require.NoError(t, cmd.Run())

		held, err := out.Stat()
		require.NoError(t, err)
		assert.True(t, os.SameFile(held, stat(t, out.Name())), "stdout was replaced")
		data, err := os.ReadFile(out.Name())
		require.NoError(t, err)
		assert.Contains(t, string(data), "digraph")
	})

	// /dev/stdin is the stdin of the process, so only a child can be given one.
	good := writeTestInput(t, lonelyYAML)
	// A stream that can only be written to still leads to a file.
	for _, stream := range []string{"/dev/stdin", "/dev/stdout"} {
		writeOnly := func(t *testing.T, victim string) (*exec.Cmd, *bytes.Buffer) {
			t.Helper()
			file, err := os.OpenFile(victim, os.O_WRONLY|os.O_APPEND, 0)
			require.NoError(t, err)
			t.Cleanup(func() { _ = file.Close() })
			cmd := exec.Command(binary, "check", writeTestInput(t, brokenShop), "--out", stream)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if stream == "/dev/stdin" {
				cmd.Stdin = file
			} else {
				cmd.Stdout = file
			}
			return cmd, &stderr
		}

		t.Run("write-only "+stream+" that is not read", func(t *testing.T) {
			other := writeTestInput(t, "kept\n")
			cmd, stderr := writeOnly(t, other)

			err := cmd.Run()

			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, stderr.String())
			assert.Equal(t, exitFound, exit.ExitCode(), stderr.String())
			data, err := os.ReadFile(other)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(string(data), "kept\n"), "cut off: %.40q", data)
			assert.Contains(t, string(data), "broken reference")
		})
	}
	for _, stream := range []string{"/dev/stdin", "/dev/stdout"} {
		t.Run("write-only "+stream+" that is the PATH", func(t *testing.T) {
			victim := writeTestInput(t, brokenShop)
			file, err := os.OpenFile(victim, os.O_WRONLY|os.O_APPEND, 0)
			require.NoError(t, err)
			t.Cleanup(func() { _ = file.Close() })
			cmd := exec.Command(binary, "check", victim, "--out", stream)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if stream == "/dev/stdin" {
				cmd.Stdin = file
			} else {
				cmd.Stdout = file
			}

			err = cmd.Run()

			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, stderr.String())
			assert.Equal(t, exitError, exit.ExitCode())
			assert.Contains(t, stderr.String(), refusedOut(stream))
			assertContent(t, victim, brokenShop)
		})
	}
	for _, args := range [][]string{
		{"analyze", "/dev/stdin", "-o", "tree"},
		{"check", "/dev/stdin"},
		{"check", "/dev/fd/0"},
		{"check", good, "/dev/stdin"},
		{"check", "-"},
		{"diff", "/dev/stdin", good},
		{"diff", good, "/dev/stdin"},
	} {
		name := strings.ReplaceAll(strings.Join(args, " "), good, "good")

		t.Run(name+" with the file on stdin as --out", func(t *testing.T) {
			victim := writeTestInput(t, multiResourceYAML)
			cmd := exec.Command(binary, append(slices.Clone(args), "--out", victim)...)
			cmd.Stdin = openFile(t, victim)

			out, err := cmd.CombinedOutput()

			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, string(out))
			assert.Equal(t, exitError, exit.ExitCode())
			assert.Contains(t, string(out), refusedOut(victim))
			assertContent(t, victim, multiResourceYAML)
		})

		t.Run(name+" with another file as --out", func(t *testing.T) {
			victim := writeTestInput(t, multiResourceYAML)
			other := filepath.Join(t.TempDir(), "out.json")
			writeFile(t, other, "left from an earlier run")
			cmd := exec.Command(binary, append(slices.Clone(args), "-o", "json", "--out", other)...)
			cmd.Stdin = openFile(t, victim)

			out, err := cmd.CombinedOutput()

			// diff exits 1 when the sides differ.
			if exit, ok := errors.AsType[*exec.ExitError](err); ok {
				require.Equal(t, exitFound, exit.ExitCode(), string(out))
			} else {
				require.NoError(t, err, string(out))
			}
			data, err := os.ReadFile(other)
			require.NoError(t, err)
			assert.NotContains(t, string(data), "earlier run")
			assertContent(t, victim, multiResourceYAML)
		})
	}

	for _, path := range []string{"-", "/dev/stdin"} {
		t.Run("check "+path+" with /dev/stdin as --out", func(t *testing.T) {
			victim := writeTestInput(t, multiResourceYAML)
			cmd := exec.Command(binary, "check", path, "--out", "/dev/stdin")
			cmd.Stdin = openFile(t, victim)

			out, err := cmd.CombinedOutput()

			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit, string(out))
			assert.Contains(t, string(out), refusedOut("/dev/stdin"))
			assertContent(t, victim, multiResourceYAML)
		})
	}

	// What a stream holds from before stays, and what goes to it afterwards
	// follows the report.
	reportInput := writeTestInput(t, brokenShop)
	report, err := exec.Command(binary, "check", reportInput).Output()
	var found *exec.ExitError
	require.ErrorAs(t, err, &found)
	require.Equal(t, exitFound, found.ExitCode())
	// run checks reportInput with a log, which before is written to, attached to
	// the process, and then writes "TRAILER\n" to the log. out names --out; it
	// is the log itself when empty. It returns what the log holds.
	run := func(t *testing.T, mode int, before, out string, attach func(*exec.Cmd, *os.File)) string {
		t.Helper()
		log := filepath.Join(t.TempDir(), "log")
		file, err := os.OpenFile(log, os.O_CREATE|mode, 0o600)
		require.NoError(t, err)
		t.Cleanup(func() { _ = file.Close() })
		_, err = file.WriteString(before)
		require.NoError(t, err)
		cmd := exec.Command(binary, "check", reportInput, "--out", cmp.Or(out, log))
		attach(cmd, file)

		require.ErrorAs(t, cmd.Run(), &found)
		require.Equal(t, exitFound, found.ExitCode())
		_, err = file.WriteString("TRAILER\n")
		require.NoError(t, err)

		data, err := os.ReadFile(log)
		require.NoError(t, err)
		return string(data)
	}
	onStdout := func(cmd *exec.Cmd, file *os.File) { cmd.Stdout = file }
	onStderr := func(cmd *exec.Cmd, file *os.File) { cmd.Stderr = file }
	modes := map[string]int{"read-write": os.O_RDWR, "append": os.O_WRONLY | os.O_APPEND}

	for _, stream := range []struct {
		out    string
		attach func(*exec.Cmd, *os.File)
	}{{"/dev/stdout", onStdout}, {"/dev/stderr", onStderr}} {
		for mode, flag := range modes {
			for _, before := range []string{"", "HEADER\n"} {
				for _, out := range []string{stream.out, ""} {
					name := fmt.Sprintf("%s %s after %q as %s", mode, stream.out, before, cmp.Or(out, "its file"))
					t.Run(name, func(t *testing.T) {
						got := run(t, flag, before, out, stream.attach)

						assert.Equal(t, before+string(report)+"TRAILER\n", got)
					})
				}
			}
		}
	}

	t.Run("another file than the one on stdout", func(t *testing.T) {
		other := filepath.Join(t.TempDir(), "report.txt")
		writeFile(t, other, "left from an earlier run")

		got := run(t, os.O_RDWR, "HEADER\n", other, onStdout)

		assert.Equal(t, "HEADER\nTRAILER\n", got)
		assertContent(t, other, string(report))
	})

	onStdin := func(cmd *exec.Cmd, file *os.File) { cmd.Stdin = file }
	onThree := func(cmd *exec.Cmd, file *os.File) { cmd.ExtraFiles = []*os.File{file} }
	linked := filepath.Join(t.TempDir(), "report.txt")
	require.NoError(t, os.Symlink("/dev/fd/3", linked))
	descriptors := []struct {
		out    string
		attach func(*exec.Cmd, *os.File)
	}{
		{"/dev/stdin", onStdin},
		{"/dev/fd/0", onStdin},
		{"/dev/fd/3", onThree},
		{linked, onThree},
	}
	// Elsewhere the name is an error.
	if _, err := os.Stat("/proc/self/fd"); err == nil {
		descriptors = append(descriptors, struct {
			out    string
			attach func(*exec.Cmd, *os.File)
		}{"/proc/self/fd/3", onThree})
	}
	// A descriptor in append mode that was not written through is at position 0.
	modes["read-write append"] = os.O_RDWR | os.O_APPEND

	for _, stream := range descriptors {
		for mode, flag := range modes {
			for _, before := range []string{"", "HEADER\n"} {
				t.Run(fmt.Sprintf("%s %s after %q", mode, filepath.Base(stream.out), before), func(t *testing.T) {
					got := run(t, flag, before, stream.out, stream.attach)

					assert.Equal(t, before+string(report)+"TRAILER\n", got)
				})
			}
		}

		for _, mode := range []string{"append", "read-write append"} {
			t.Run(fmt.Sprintf("%s %s of a log that was not written through", mode, filepath.Base(stream.out)), func(t *testing.T) {
				old := strings.Repeat("an earlier line\n", 100)
				log := writeTestInput(t, old)
				file, err := os.OpenFile(log, modes[mode], 0)
				require.NoError(t, err)
				t.Cleanup(func() { _ = file.Close() })
				cmd := exec.Command(binary, "check", reportInput, "--out", stream.out)
				stream.attach(cmd, file)

				require.ErrorContains(t, cmd.Run(), "exit status 1")

				assertContent(t, log, old+string(report))
			})
		}
	}
}

// "link/.." is the parent of what link points at, so the file that is read
// there is not the one that the path names once the two are dropped.
func TestMain_OutAndDotDotAfterALink(t *testing.T) {
	setup := func(t *testing.T) {
		t.Helper()
		root := t.TempDir()
		for _, dir := range []string{"real/sub", "real/manifests", "manifests"} {
			require.NoError(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
		}
		writeFile(t, filepath.Join(root, "real/manifests/app.yaml"), multiResourceYAML)
		writeFile(t, filepath.Join(root, "manifests/app.yaml"), lonelyYAML)
		require.NoError(t, os.Symlink("real/sub", filepath.Join(root, "link")))
		t.Chdir(root)
	}

	for _, args := range [][]string{
		{"analyze", "link/../manifests", "-o", "tree"},
		{"check", "link/../manifests"},
		{"diff", "link/../manifests", "manifests"},
	} {
		t.Run(args[0]+" the file that was read", func(t *testing.T) {
			setup(t)

			assertRefused(t, "real/manifests/app.yaml",
				map[string]string{"real/manifests/app.yaml": multiResourceYAML}, args...)
		})
	}

	for _, args := range [][]string{{"analyze", "link/../manifests"}, {"check", "link/../manifests"}} {
		t.Run(args[0]+" the file that was not", func(t *testing.T) {
			setup(t)

			code, _, stderr := run(t, "", append(slices.Clone(args), "-o", "json", "--out", "manifests/app.yaml")...)

			require.NotEqual(t, exitError, code, stderr)
			assertContent(t, "real/manifests/app.yaml", multiResourceYAML)
		})
	}
}

// The config and the files of --refs hold settings, which a report written over
// them would lose.
func TestMain_OutIsASettingsFile(t *testing.T) {
	const (
		refs     = "nameReference:\n- kind: Secret\n  fieldSpecs: [{kind: Widget, path: spec/secretName}]\n"
		settings = "exclude: {kinds: [Event]}\n"
	)
	commands := []struct {
		name string
		args func(app, other string) []string
	}{
		{name: "analyze", args: func(app, _ string) []string { return []string{"analyze", app, "-o", "tree"} }},
		{name: "check", args: func(app, _ string) []string { return []string{"check", app} }},
		{name: "diff", args: func(app, other string) []string { return []string{"diff", app, other} }},
	}
	// Each writes a file that the run reads, and returns it with the flags that
	// make the run read it.
	files := []struct {
		name    string
		content string
		place   func(t *testing.T, s sandbox, content string) (file string, flags []string)
	}{
		{name: "--refs", content: refs, place: func(t *testing.T, s sandbox, content string) (string, []string) {
			t.Helper()
			file := filepath.Join(s.work, "refs.yaml")
			writeFile(t, file, content)
			return file, []string{"--refs", file}
		}},
		{name: "the first of two --refs", content: refs, place: func(t *testing.T, s sandbox, content string) (string, []string) {
			t.Helper()
			file := filepath.Join(s.work, "refs.yaml")
			writeFile(t, file, content)
			return file, []string{"--refs", file, "--refs", writeRefs(t, content)}
		}},
		{name: "--config", content: settings, place: func(t *testing.T, s sandbox, content string) (string, []string) {
			t.Helper()
			file := filepath.Join(s.work, "settings.yaml")
			writeFile(t, file, content)
			return file, []string{"--config", file}
		}},
		{name: "the config in the working directory", content: settings, place: func(t *testing.T, s sandbox, content string) (string, []string) {
			t.Helper()
			file := filepath.Join(s.work, configName)
			writeFile(t, file, content)
			return file, nil
		}},
		{name: "a linked config in the working directory", content: settings, place: func(t *testing.T, s sandbox, content string) (string, []string) {
			t.Helper()
			file := filepath.Join(s.work, "settings.yaml")
			writeFile(t, file, content)
			require.NoError(t, os.Symlink(file, filepath.Join(s.work, configName)))
			return file, nil
		}},
		{name: "the config in $HOME", content: settings, place: func(t *testing.T, s sandbox, content string) (string, []string) {
			t.Helper()
			file := filepath.Join(s.home, configName)
			writeFile(t, file, content)
			return file, nil
		}},
		// Read for its cluster settings, which the local file may not set.
		{name: "the config in $HOME beside a local one", content: settings, place: func(t *testing.T, s sandbox, content string) (string, []string) {
			t.Helper()
			writeFile(t, filepath.Join(s.work, configName), content)
			file := filepath.Join(s.home, configName)
			writeFile(t, file, content)
			return file, nil
		}},
	}
	spellings := []struct {
		name string
		out  func(t *testing.T, file string) string
	}{
		{name: "itself", out: func(_ *testing.T, file string) string { return file }},
		{name: "through a symlink", out: func(t *testing.T, file string) string {
			t.Helper()
			link := filepath.Join(t.TempDir(), "link")
			require.NoError(t, os.Symlink(file, link))
			return link
		}},
		{name: "through a hard link", out: func(t *testing.T, file string) string {
			t.Helper()
			link := filepath.Join(filepath.Dir(file), "hard-link")
			require.NoError(t, os.Link(file, link))
			return link
		}},
	}

	for _, command := range commands {
		for _, f := range files {
			for _, spelling := range spellings {
				t.Run(command.name+" "+f.name+" "+spelling.name, func(t *testing.T) {
					app, other := writeTestInput(t, multiResourceYAML), writeTestInput(t, lonelyYAML)
					s := isolate(t)
					file, flags := f.place(t, s, f.content)
					out := spelling.out(t, file)

					code, stdout, stderr := call("", append(append(command.args(app, other), flags...), "--out", out)...)

					assert.Equal(t, exitError, code)
					assert.Empty(t, stdout)
					assert.Contains(t, stderr, refusedOut(out))
					assertContent(t, file, f.content)
				})
			}
		}

		// --config replaces both of the other files, so neither is read.
		for name, dir := range map[string]func(s sandbox) string{
			"local": func(s sandbox) string { return s.work },
			"home":  func(s sandbox) string { return s.home },
		} {
			t.Run(command.name+" the "+name+" config that --config replaces", func(t *testing.T) {
				app, other := writeTestInput(t, multiResourceYAML), writeTestInput(t, lonelyYAML)
				s := isolate(t)
				file := filepath.Join(dir(s), configName)
				writeFile(t, file, settings)
				given := filepath.Join(s.work, "given.yaml")
				writeFile(t, given, settings)

				code, _, stderr := call("", append(command.args(app, other), "--config", given, "--out", file)...)

				require.NotEqual(t, exitError, code, stderr)
				data, err := os.ReadFile(file)
				require.NoError(t, err)
				assert.NotEqual(t, settings, string(data))
			})
		}
	}
}

// A PATH that is named is an input, also when no object is read from it.
func TestMain_OutIsANamedPathWithoutObjects(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		content string
	}{
		{name: "a values file", file: "values.yaml", content: "replicaCount: 2\n"},
		{name: "a kustomization file", file: "kustomization.yaml", content: "resources: [app.yaml]\n"},
		{name: "an empty list", file: "list.yaml", content: "apiVersion: v1\nkind: List\nitems: []\n"},
		{name: "a file of comments", file: "notes.yaml", content: "# kept\n"},
	}
	for _, command := range []string{"analyze", "check"} {
		for _, tt := range tests {
			t.Run(command+" "+tt.name, func(t *testing.T) {
				app := writeTestInput(t, multiResourceYAML)
				other := filepath.Join(writeDir(t, map[string]string{tt.file: tt.content}), tt.file)

				assertRefused(t, other, map[string]string{other: tt.content}, command, app, other, "-o", "json")
			})
		}
	}
}

// A file in a folder that held no object is read all the same, and only an
// earlier report of the command itself may be written over.
func TestMain_OutIsAFileInAFolderWithoutObjects(t *testing.T) {
	const (
		analyzeReport = `{"schemaVersion":1,"nodes":[],"edges":[]}`
		checkReport   = `{"schemaVersion":1,"findings":[],"skipped":[]}`
		diffReport    = `{"schemaVersion":1,"resources":{},"links":{},"broken":[],"fixed":[]}`
	)
	commands := []struct {
		name   string
		own    string
		others []string
		args   func(dir, other string) []string
	}{
		{name: "analyze", own: analyzeReport, others: []string{checkReport, diffReport},
			args: func(dir, _ string) []string { return []string{"analyze", dir, "-o", "json"} }},
		{name: "check", own: checkReport, others: []string{analyzeReport, diffReport},
			args: func(dir, _ string) []string { return []string{"check", dir, "-o", "json"} }},
		{name: "diff OLD", own: diffReport, others: []string{analyzeReport, checkReport},
			args: func(dir, other string) []string { return []string{"diff", dir, other, "-o", "json"} }},
		{name: "diff NEW", own: diffReport, others: []string{analyzeReport, checkReport},
			args: func(dir, other string) []string { return []string{"diff", other, dir, "-o", "json"} }},
	}
	files := []struct {
		name    string
		file    string
		content string
	}{
		{name: "a values file", file: "values.yaml", content: "replicaCount: 2\n"},
		{name: "a file in a folder below", file: "sub/values.yml", content: "replicaCount: 2\n"},
		{name: "an empty list", file: "list.yaml", content: "apiVersion: v1\nkind: List\nitems: []\n"},
		{name: "a file of comments", file: "notes.yaml", content: "# kept\n"},
		{name: "other JSON", file: "package.json", content: `{"name":"app"}`},
		{name: "an image manifest", file: "manifest.json", content: `{"schemaVersion":2,"config":{},"layers":[]}`},
		{name: "a report with a key too many", file: "more.json",
			content: `{"schemaVersion":1,"findings":[],"skipped":[],"nodes":[],"edges":[],"resources":{},"links":{},"broken":[],"fixed":[],"x":1}`},
		{name: "a report followed by more", file: "two.json", content: checkReport + checkReport},
	}
	folder := func(t *testing.T, file, content string) (dir, path string) {
		t.Helper()
		dir = writeDir(t, map[string]string{"app.yaml": multiResourceYAML})
		path = filepath.Join(dir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return dir, path
	}

	for _, command := range commands {
		for _, f := range files {
			t.Run(command.name+" "+f.name, func(t *testing.T) {
				dir, path := folder(t, f.file, f.content)

				assertRefused(t, path, map[string]string{path: f.content},
					command.args(dir, writeTestInput(t, lonelyYAML))...)
			})
		}

		for i, report := range command.others {
			t.Run(fmt.Sprintf("%s the report of another command %d", command.name, i), func(t *testing.T) {
				dir, path := folder(t, "report.json", report)

				assertRefused(t, path, map[string]string{path: report},
					command.args(dir, writeTestInput(t, lonelyYAML))...)
			})
		}

		t.Run(command.name+" a link to a values file", func(t *testing.T) {
			const content = "replicaCount: 2\n"
			dir, _ := folder(t, "app2.yaml", multiResourceYAML)
			outside := writeTestInput(t, content)
			require.NoError(t, os.Symlink(outside, filepath.Join(dir, "values.yaml")))

			assertRefused(t, outside, map[string]string{outside: content},
				command.args(dir, writeTestInput(t, lonelyYAML))...)
		})

		written := []struct{ name, file, content string }{
			{name: "its earlier report", file: "report.json", content: command.own},
			{name: "an empty file", file: "empty.yaml", content: ""},
			{name: "a file that is no manifest", file: "notes.md", content: "not read"},
			{name: "a hidden file", file: ".values.yaml", content: "not: read"},
		}
		for _, tt := range written {
			t.Run(command.name+" writes "+tt.name, func(t *testing.T) {
				dir, path := folder(t, tt.file, tt.content)

				code, _, stderr := run(t, "", append(command.args(dir, writeTestInput(t, lonelyYAML)), "--out", path)...)

				require.NotEqual(t, exitError, code, stderr)
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				assert.Contains(t, string(data), `"schemaVersion"`)
				assert.NotEqual(t, tt.content, string(data))
			})
		}
	}
}

// A report has no place over a kustomization file, read or not.
func TestMain_OutIsAKustomizationFile(t *testing.T) {
	const content = "resources: [app.yaml]\n"
	refused := func(t *testing.T, out, kept string, args ...string) {
		t.Helper()
		code, stdout, stderr := run(t, "", append(args, "--out", out)...)

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, fmt.Sprintf("Error: --out %q is a kustomization file\n", out))
		assertContent(t, kept, content)
	}
	app := writeTestInput(t, multiResourceYAML)

	for _, name := range []string{"kustomization.yaml", "kustomization.yml", "Kustomization"} {
		t.Run(name+" outside the input", func(t *testing.T) {
			file := filepath.Join(writeDir(t, map[string]string{name: content}), name)

			refused(t, file, file, "analyze", app, "-o", "json")
		})

		t.Run(name+" through a link", func(t *testing.T) {
			dir := writeDir(t, map[string]string{name: content})
			link := filepath.Join(dir, "report.json")
			require.NoError(t, os.Symlink(name, link))

			refused(t, link, filepath.Join(dir, name), "check", app)
		})
	}

	for _, args := range [][]string{{"analyze"}, {"check"}, {"diff", app}} {
		t.Run(args[0]+" one of the input folder", func(t *testing.T) {
			dir := writeDir(t, map[string]string{"app.yaml": multiResourceYAML, "kustomization.yaml": content})
			file := filepath.Join(dir, "kustomization.yaml")

			refused(t, file, file, append(slices.Clone(args), dir, "-o", "json")...)
		})
	}

	t.Run("a new file of that name", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "kustomization.yaml")

		code, _, stderr := run(t, "", "analyze", app, "-o", "json", "--out", out)

		require.Equal(t, exitOK, code, stderr)
		assert.FileExists(t, out)
	})
}

// --cluster reads the kubeconfig, which holds the user's credentials.
func TestMain_OutIsTheKubeconfig(t *testing.T) {
	// Each makes the run read a kubeconfig, made from the one that useCluster
	// wrote, and returns it with the flags that do so.
	files := []struct {
		name  string
		place func(t *testing.T, s sandbox, written string) (file string, flags []string)
	}{
		{name: "$KUBECONFIG", place: func(_ *testing.T, _ sandbox, written string) (string, []string) {
			return written, nil
		}},
		{name: "a later file of $KUBECONFIG", place: func(t *testing.T, s sandbox, written string) (string, []string) {
			t.Helper()
			t.Setenv("KUBECONFIG", strings.Join([]string{filepath.Join(s.work, "absent"), "", written},
				string(filepath.ListSeparator)))
			return written, nil
		}},
		{name: "cluster.kubeconfig", place: func(t *testing.T, s sandbox, written string) (string, []string) {
			t.Helper()
			given := filepath.Join(s.work, "given.yaml")
			writeFile(t, given, fmt.Sprintf("cluster: {kubeconfig: %q}\n", written))
			t.Setenv("KUBECONFIG", filepath.Join(s.work, "absent"))
			return written, []string{"--config", given}
		}},
		{name: "cluster.kubeconfig under ~/", place: func(t *testing.T, s sandbox, written string) (string, []string) {
			t.Helper()
			file := filepath.Join(s.home, "kube")
			require.NoError(t, os.Rename(written, file))
			writeFile(t, filepath.Join(s.home, configName), "cluster: {kubeconfig: ~/kube}\n")
			return file, nil
		}},
	}
	configMaps := func(w http.ResponseWriter, r *http.Request) {
		items := ""
		if filepath.Base(r.URL.Path) == "configmaps" {
			items = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"flags","namespace":"default"}}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"List","items":[%s]}`, items)
	}

	for _, command := range []string{"analyze", "check"} {
		for _, f := range files {
			t.Run(command+" "+f.name, func(t *testing.T) {
				s := isolate(t)
				useCluster(t, "", configMaps)
				file, flags := f.place(t, s, os.Getenv("KUBECONFIG"))
				content, err := os.ReadFile(file)
				require.NoError(t, err)

				code, stdout, stderr := call("", append([]string{command, "--cluster", "-o", "json", "--out", file}, flags...)...)

				assert.Equal(t, exitError, code)
				assert.Empty(t, stdout)
				assert.Contains(t, stderr, refusedOut(file))
				assertContent(t, file, string(content))
			})
		}

		t.Run(command+" $KUBECONFIG that cluster.kubeconfig replaces", func(t *testing.T) {
			s := isolate(t)
			useCluster(t, "", configMaps)
			writeFile(t, filepath.Join(s.home, configName),
				fmt.Sprintf("cluster: {kubeconfig: %q}\n", os.Getenv("KUBECONFIG")))
			unused := filepath.Join(s.work, "unused.json")
			writeFile(t, unused, "left from an earlier run")
			t.Setenv("KUBECONFIG", unused)

			code, _, stderr := call("", command, "--cluster", "--out", unused)

			require.Equal(t, exitOK, code, stderr)
			data, err := os.ReadFile(unused)
			require.NoError(t, err)
			assert.NotContains(t, string(data), "earlier run")
		})

		t.Run(command+" the kubeconfig without --cluster", func(t *testing.T) {
			app := writeTestInput(t, multiResourceYAML)
			isolate(t)
			file := os.Getenv("KUBECONFIG")

			code, _, stderr := call("", command, app, "--out", file, "-o", "json")

			require.NotEqual(t, exitError, code, stderr)
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(string(data), "{"), "not replaced: %.40q", data)
		})
	}
}

// kubeconfigWithFiles writes a kubeconfig into dir whose context x, the current
// one, and context w name files for their credentials, those of w with "w-" in
// front. prefix comes before each name in the kubeconfig. The server is a
// loopback one with TLS, so that client-go reads all of them.
func kubeconfigWithFiles(t *testing.T, dir, prefix string) string {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		items := ""
		if filepath.Base(r.URL.Path) == "configmaps" {
			items = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"flags","namespace":"default"}}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"apiVersion":"v1","kind":"List","items":[%s]}`, items)
	}))
	t.Cleanup(server.Close)
	pair := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	certificate := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}))
	files := map[string]string{
		"ca.crt":     certificate,
		"client.crt": certificate,
		"client.key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})),
		"token":      "made-up",
	}
	require.NoError(t, os.MkdirAll(dir, 0o700))
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
		writeFile(t, filepath.Join(dir, "w-"+name), content)
	}

	entry := func(name, of string) (cluster, user, context string) {
		return fmt.Sprintf("{name: %s, cluster: {server: %q, certificate-authority: %q}}",
				name, server.URL, prefix+of+"ca.crt"),
			fmt.Sprintf("{name: %s, user: {client-certificate: %q, client-key: %q, tokenFile: %q}}",
				name, prefix+of+"client.crt", prefix+of+"client.key", prefix+of+"token"),
			fmt.Sprintf("{name: %s, context: {cluster: %s, user: %s}}", name, name, name)
	}
	xCluster, xUser, x := entry("x", "")
	wCluster, wUser, w := entry("w", "w-")
	path := filepath.Join(dir, "config")
	writeFile(t, path, fmt.Sprintf("apiVersion: v1\nkind: Config\ncurrent-context: x\n"+
		"clusters: [%s, %s]\nusers: [%s, %s]\ncontexts: [%s, %s]\n",
		xCluster, wCluster, xUser, wUser, x, w))
	return path
}

// --cluster reads the files that the context in use names, which hold the
// user's credentials as the kubeconfig does.
func TestMain_OutIsAFileOfTheKubeconfig(t *testing.T) {
	credentials := []string{"ca.crt", "client.crt", "client.key", "token"}
	// setup returns the folder of a kubeconfig, away from the working directory,
	// with $KUBECONFIG naming it.
	setup := func(t *testing.T, absolute bool) (sandbox, string) {
		t.Helper()
		s := isolate(t)
		dir := filepath.Join(t.TempDir(), "kube")
		prefix := ""
		if absolute {
			prefix = dir + string(filepath.Separator)
		}
		t.Setenv("KUBECONFIG", kubeconfigWithFiles(t, dir, prefix))
		return s, dir
	}
	refused := func(t *testing.T, out, file string, args ...string) {
		t.Helper()
		content, err := os.ReadFile(file)
		require.NoError(t, err)

		code, stdout, stderr := call("", append(args, "--cluster", "-o", "json", "--out", out)...)

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, refusedOut(out))
		assertContent(t, file, string(content))
	}
	written := func(t *testing.T, out string, args ...string) {
		t.Helper()
		code, _, stderr := call("", append(args, "-o", "json", "--out", out)...)

		require.Equal(t, exitOK, code, stderr)
		data, err := os.ReadFile(out)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"schemaVersion"`)
	}

	for _, command := range []string{"analyze", "check"} {
		for _, name := range credentials {
			for spelling, absolute := range map[string]bool{"relative": false, "absolute": true} {
				t.Run(command+" "+spelling+" "+name, func(t *testing.T) {
					_, dir := setup(t, absolute)
					file := filepath.Join(dir, name)

					refused(t, file, file, command)
				})
			}

			t.Run(command+" "+name+" of the context of --context", func(t *testing.T) {
				_, dir := setup(t, false)
				file := filepath.Join(dir, "w-"+name)

				refused(t, file, file, command, "--context", "w")
			})

			t.Run(command+" "+name+" of a context that is not in use", func(t *testing.T) {
				_, dir := setup(t, false)

				written(t, filepath.Join(dir, "w-"+name), command, "--cluster")

				// A new set of files, as the report has replaced one.
				_, dir = setup(t, false)
				written(t, filepath.Join(dir, name), command, "--cluster", "--context", "w")
			})

			t.Run(command+" "+name+" without --cluster", func(t *testing.T) {
				app := writeTestInput(t, multiResourceYAML)
				_, dir := setup(t, false)
				out := filepath.Join(dir, name)

				code, _, stderr := call("", command, app, "-o", "json", "--out", out)

				require.NotEqual(t, exitError, code, stderr)
				data, err := os.ReadFile(out)
				require.NoError(t, err)
				assert.Contains(t, string(data), `"schemaVersion"`)
			})
		}

		t.Run(command+" a link to the key", func(t *testing.T) {
			s, dir := setup(t, false)
			link := filepath.Join(s.work, "report.json")
			require.NoError(t, os.Symlink(filepath.Join(dir, "client.key"), link))

			refused(t, link, filepath.Join(dir, "client.key"), command)
		})

		// client-go reads a relative name beside the kubeconfig, not here.
		t.Run(command+" a file of that name in the working directory", func(t *testing.T) {
			setup(t, false)
			writeFile(t, "token", "left from an earlier run")

			written(t, "token", command, "--cluster")
		})

		t.Run(command+" the context of the config", func(t *testing.T) {
			s, dir := setup(t, false)
			writeFile(t, filepath.Join(s.home, configName), "cluster: {context: w}\n")
			file := filepath.Join(dir, "w-token")

			refused(t, file, file, command)
			written(t, filepath.Join(dir, "token"), command, "--cluster")
		})

		t.Run(command+" cluster.kubeconfig", func(t *testing.T) {
			s, dir := setup(t, false)
			writeFile(t, filepath.Join(s.home, configName),
				fmt.Sprintf("cluster: {kubeconfig: %q}\n", filepath.Join(dir, "config")))
			t.Setenv("KUBECONFIG", filepath.Join(s.work, "absent"))
			file := filepath.Join(dir, "client.key")

			refused(t, file, file, command)
		})

		// Each file of $KUBECONFIG has relative names of its own.
		t.Run(command+" a user from a later file of $KUBECONFIG", func(t *testing.T) {
			s, dir := setup(t, false)
			first := filepath.Join(s.work, "first")
			writeFile(t, first, "apiVersion: v1\nkind: Config\ncurrent-context: z\n"+
				"contexts: [{name: z, context: {cluster: x, user: x}}]\n")
			t.Setenv("KUBECONFIG", first+string(filepath.ListSeparator)+filepath.Join(dir, "config"))
			file := filepath.Join(dir, "token")

			refused(t, file, file, command)
		})
	}
}
