package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	all := make([]string, 0, len(entries))
	for _, entry := range entries {
		all = append(all, entry.Name())
	}
	return all
}

func stat(t *testing.T, path string) fs.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	return info
}

func TestWriteOutput_InPlace(t *testing.T) {
	// old returns a file that holds an older report, in a directory of its own.
	old := func(t *testing.T, mode fs.FileMode) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "graph.dot")
		require.NoError(t, os.WriteFile(path, []byte("an older graph"), 0o600))
		require.NoError(t, os.Chmod(path, mode))
		return path
	}

	t.Run("a file is written over, not replaced", func(t *testing.T) {
		path := old(t, 0o600)
		second := filepath.Join(filepath.Dir(path), "second.dot")
		require.NoError(t, os.Link(path, second))
		before := stat(t, path)

		require.NoError(t, writeOutput(nil, path, []byte("graph")))

		assert.True(t, os.SameFile(before, stat(t, path)))
		assertContent(t, path, "graph")
		assertContent(t, second, "graph")
		assert.Equal(t, []string{"graph.dot", "second.dot"}, names(t, filepath.Dir(path)))
	})

	sizes := []struct {
		name    string
		missing bool
		old     string
		report  string
	}{
		{name: "a longer report", old: "an older graph", report: "a graph that is longer than the older one"},
		{name: "a shorter report", old: "an older graph", report: "graph"},
		{name: "a report of the same length", old: "an older graph", report: "a newest graph"},
		{name: "over an empty file", report: "graph"},
		{name: "no file yet", missing: true, report: "graph"},
	}
	for _, tt := range sizes {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "graph.dot")
			if !tt.missing {
				require.NoError(t, os.WriteFile(path, []byte(tt.old), 0o600))
			}

			require.NoError(t, writeOutput(nil, path, []byte(tt.report)))

			assertContent(t, path, tt.report)
			assert.Equal(t, []string{"graph.dot"}, names(t, filepath.Dir(path)))
		})
	}

	for _, want := range []fs.FileMode{0o755, 0o666, 0o640} {
		t.Run(fmt.Sprintf("mode %o is kept", want), func(t *testing.T) {
			path := old(t, want)
			before := mode(t, path)

			require.NoError(t, writeOutput(nil, path, []byte("graph")))

			assertContent(t, path, "graph")
			assert.Equal(t, before, mode(t, path))
		})
	}

	t.Run("a folder that takes no new files", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no read-only folders")
		}
		skipAsRoot(t)
		path := old(t, 0o600)
		dir := filepath.Dir(path)
		require.NoError(t, os.Chmod(dir, 0o500))
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		require.NoError(t, writeOutput(nil, path, []byte("graph")))
		assertContent(t, path, "graph")

		missing := filepath.Join(dir, "new.dot")
		err := writeOutput(nil, missing, []byte("graph"))
		require.EqualError(t, err, fmt.Sprintf("failed to write %q: permission denied", missing))
		assert.Equal(t, []string{"graph.dot"}, names(t, dir))
	})

	t.Run("a file that cannot be written keeps its content", func(t *testing.T) {
		skipAsRoot(t)
		path := old(t, 0o400)

		err := writeOutput(nil, path, []byte("graph"))

		require.EqualError(t, err, fmt.Sprintf("failed to write %q: permission denied", path))
		assertContent(t, path, "an older graph")
	})

	t.Run("a file that cannot be read is written", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no write-only files")
		}
		skipAsRoot(t)
		path := old(t, 0o200)
		before := stat(t, path)

		require.NoError(t, writeOutput(nil, path, []byte("graph")))

		assert.Equal(t, fs.FileMode(0o200), mode(t, path))
		require.NoError(t, os.Chmod(path, 0o600))
		assertContent(t, path, "graph")
		assert.True(t, os.SameFile(before, stat(t, path)))
	})

	t.Run("a folder is no file", func(t *testing.T) {
		dir := t.TempDir()

		err := writeOutput(nil, dir, []byte("graph"))

		require.ErrorContains(t, err, fmt.Sprintf("failed to write %q: ", dir))
		assert.Empty(t, names(t, dir))
	})

	t.Run("a chain of relative links is followed as the system does", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Windows cleans the path of a link")
		}
		root := t.TempDir()
		t.Chdir(root)
		require.NoError(t, os.MkdirAll("real/sub", 0o700))
		require.NoError(t, os.Symlink("real/sub", "link"))
		require.NoError(t, os.WriteFile("real/graph.dot", []byte("old"), 0o600))
		// Cleaned, this would be the file beside "link".
		require.NoError(t, os.WriteFile("graph.dot", []byte("other"), 0o600))
		require.NoError(t, os.Symlink("link/../graph.dot", "second"))
		require.NoError(t, os.Symlink("second", "first"))

		require.NoError(t, writeOutput(nil, "first", []byte("graph")))

		assertContent(t, "real/graph.dot", "graph")
		assertContent(t, "graph.dot", "other")
		for _, link := range []string{"first", "second", "link"} {
			info, err := os.Lstat(link)
			require.NoError(t, err)
			assert.NotZero(t, info.Mode()&fs.ModeSymlink, link)
		}
	})

	t.Run("a link to a file that is not there makes it", func(t *testing.T) {
		dir := t.TempDir()
		link := filepath.Join(dir, "link")
		require.NoError(t, os.Symlink("target", link))

		require.NoError(t, writeOutput(nil, link, []byte("graph")))

		assertContent(t, filepath.Join(dir, "target"), "graph")
		assert.NotZero(t, mode(t, link)&fs.ModeSymlink)
	})
}

// failingFile is a reportFile in memory, on which the calls named in fail return
// an error. A write that fails has written half of what it was given.
type failingFile struct {
	content []byte
	fail    map[string]error
	calls   map[string]int
}

// call counts a call of op and returns the error for it, named as "op 1" is.
func (f *failingFile) call(op string) error {
	if f.calls == nil {
		f.calls = make(map[string]int)
	}
	f.calls[op]++
	return f.fail[fmt.Sprintf("%s %d", op, f.calls[op])]
}

func (f *failingFile) WriteAt(p []byte, off int64) (int, error) {
	err := f.call("write")
	if err != nil {
		p = p[:len(p)/2]
	}
	if grow := int(off) + len(p) - len(f.content); grow > 0 {
		f.content = append(f.content, make([]byte, grow)...)
	}
	return copy(f.content[off:], p), err
}

func (f *failingFile) Truncate(size int64) error {
	if err := f.call("truncate"); err != nil {
		return err
	}
	f.content = f.content[:size]
	return nil
}

func (f *failingFile) Sync() error { return f.call("sync") }

func TestOverwrite(t *testing.T) {
	const (
		old     = "an older graph"
		longer  = "a graph that is longer than the older one"
		shorter = "graph"
		same    = "a newest graph"
	)
	cause := errors.New("no space left")
	second := errors.New("input/output error")

	succeeds := map[string]string{"longer": longer, "shorter": shorter, "equal": same, "empty": ""}
	for name, report := range succeeds {
		t.Run("a "+name+" report", func(t *testing.T) {
			file := &failingFile{content: []byte(old)}

			require.NoError(t, overwrite(file, []byte(old), []byte(report)))

			assert.Equal(t, report, string(file.content))
			assert.Positive(t, file.calls["sync"])
		})
	}

	tests := []struct {
		name   string
		report string
		fail   string
	}{
		{name: "the tail write", report: longer, fail: "write 1"},
		{name: "the tail sync", report: longer, fail: "sync 1"},
		{name: "the head write after the tail", report: longer, fail: "write 2"},
		{name: "the head write of a shorter report", report: shorter, fail: "write 1"},
		{name: "the head write of an equal report", report: same, fail: "write 1"},
		{name: "the truncate", report: shorter, fail: "truncate 1"},
		{name: "the final sync of a longer report", report: longer, fail: "sync 2"},
		{name: "the final sync of a shorter report", report: shorter, fail: "sync 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name+" fails", func(t *testing.T) {
			file := &failingFile{content: []byte(old), fail: map[string]error{tt.fail: cause}}

			err := overwrite(file, []byte(old), []byte(tt.report))

			require.ErrorIs(t, err, cause)
			assert.NotContains(t, err.Error(), "incomplete")
			assert.Equal(t, old, string(file.content))
		})
	}

	t.Run("the old bytes are not touched before the tail is on disk", func(t *testing.T) {
		file := &failingFile{content: []byte(old), fail: map[string]error{"sync 1": cause}}

		require.ErrorIs(t, overwrite(file, []byte(old), []byte(longer)), cause)

		assert.Equal(t, 1, file.calls["write"])
	})

	restores := []struct {
		name   string
		report string
		fail   []string
	}{
		{name: "after the tail", report: longer, fail: []string{"write 1", "truncate 1"}},
		{name: "the old bytes", report: shorter, fail: []string{"write 1", "write 2"}},
		{name: "the old length", report: shorter, fail: []string{"sync 1", "truncate 2"}},
		{name: "the restored file on disk", report: same, fail: []string{"write 1", "sync 1"}},
	}
	for _, tt := range restores {
		t.Run("restoring "+tt.name+" fails too", func(t *testing.T) {
			// As *os.File reports them, with a path that writeOutput leaves out.
			asFile := func(err error) error { return &fs.PathError{Op: "write", Path: "graph.dot", Err: err} }
			file := &failingFile{content: []byte(old), fail: map[string]error{
				tt.fail[0]: asFile(cause), tt.fail[1]: asFile(second),
			}}

			err := overwrite(file, []byte(old), []byte(tt.report))

			require.ErrorIs(t, err, cause)
			require.ErrorIs(t, err, second)
			assert.EqualError(t, withoutPath(err), "no space left; the file is now incomplete, "+
				"as restoring it failed: input/output error")
		})
	}
}

// What is put back after a failed write has to be what the written file held.
func TestReadSame(t *testing.T) {
	path := tempFile(t, "report-*.json", "an earlier report")

	t.Run("the file that is written", func(t *testing.T) {
		file := openFile(t, path)
		_, err := io.ReadAll(file)
		require.NoError(t, err)

		old, err := readSame(file, stat(t, path))

		require.NoError(t, err)
		assert.Equal(t, "an earlier report", string(old), "not read from the start")
	})

	t.Run("another file", func(t *testing.T) {
		_, err := readSame(openFile(t, path), stat(t, tempFile(t, "other-*.json", "")))

		assert.EqualError(t, err, "the file was replaced while it was opened")
	})
}

// A report that cannot be written whole must leave the earlier one.
func TestMain_FailedWriteKeepsTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no ulimit")
	}
	binary := filepath.Join(t.TempDir(), "cartographer")
	built, err := exec.Command("go", "build", "-o", binary, "github.com/HMetcalfeW/cartographer").CombinedOutput()
	require.NoError(t, err, string(built))
	isolateEnv(t)
	// limited runs the binary so that no file can grow past a few kilobytes.
	limited := func(args ...string) (int, string) {
		cmd := exec.Command("sh", append([]string{"-c", `ulimit -f 4; exec "$0" "$@"`, binary}, args...)...)
		out, err := cmd.CombinedOutput()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return exit.ExitCode(), string(out)
		}
		require.NoError(t, err)
		return exitOK, string(out)
	}
	var many strings.Builder
	for i := range 200 {
		fmt.Fprintf(&many, "---\napiVersion: networking.k8s.io/v1\nkind: Ingress\n"+
			"metadata: {name: web-%d, namespace: shop}\n"+
			"spec: {defaultBackend: {service: {name: svc-%d, port: {number: 80}}}}\n", i, i)
	}
	large := writeTestInput(t, many.String())

	for name, args := range map[string][]string{
		"analyze":                {"analyze", large, "-o", "json"},
		"check":                  {"check", large, "-o", "json"},
		"check in text":          {"check", large},
		"diff":                   {"diff", large, writeTestInput(t, lonelyYAML), "-o", "json"},
		"check through a link":   {"check", large, "-o", "json"},
		"a baseline in place":    {"check", large, "-o", "json"},
		"a report within limits": {"analyze", writeTestInput(t, lonelyYAML), "-o", "json"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "report.json")
			content := "an earlier report"
			args = slices.Clone(args)
			kept := []string{"report.json"}
			if name == "a baseline in place" {
				content = `{"schemaVersion":1,"findings":[]}`
				args = append(args, "--baseline", out)
			}
			require.NoError(t, os.WriteFile(out, []byte(content), 0o600))
			given := out
			if name == "check through a link" {
				given = filepath.Join(dir, "link.json")
				require.NoError(t, os.Symlink("report.json", given))
				kept = []string{"link.json", "report.json"}
			}

			code, output := limited(append(args, "--out", given)...)

			if name == "a report within limits" {
				require.Equal(t, exitOK, code, output)
				data, err := os.ReadFile(out)
				require.NoError(t, err)
				assert.Contains(t, string(data), `"nodes"`)
				return
			}
			assert.Equal(t, exitError, code, output)
			assert.Contains(t, output, fmt.Sprintf("failed to write %q", given))
			assertContent(t, out, content)
			assert.Equal(t, kept, names(t, dir))
		})
	}
}

func TestPastStart(t *testing.T) {
	file := openFile(t, tempFile(t, "report-*.json", "an earlier report"))

	assert.False(t, pastStart(file), "just opened")

	_, err := file.Seek(3, io.SeekStart)
	require.NoError(t, err)

	assert.True(t, pastStart(file))
}

func TestStreamAt(t *testing.T) {
	// use makes file stdout or stderr for the test.
	use := func(t *testing.T, stream **os.File, path string, flag int) *os.File {
		t.Helper()
		file, err := os.OpenFile(path, flag, 0)
		require.NoError(t, err)
		was := *stream
		t.Cleanup(func() {
			*stream = was
			_ = file.Close()
		})
		*stream = file
		return file
	}

	for name, stream := range map[string]**os.File{"stdout": &os.Stdout, "stderr": &os.Stderr} {
		t.Run("the file on "+name, func(t *testing.T) {
			log := tempFile(t, "log-*", "earlier output\n")
			held := use(t, stream, log, os.O_WRONLY|os.O_APPEND)

			assert.Same(t, held, streamAt(log))
			assert.Nil(t, streamAt(tempFile(t, "other-*", "")), "another file")
			assert.Nil(t, streamAt(filepath.Join(t.TempDir(), "absent")), "no file")

			require.NoError(t, writeOutput(nil, log, []byte("graph\n")))
			assertContent(t, log, "earlier output\ngraph\n")
		})
	}

	// Only a file holds earlier output, and Windows takes every device and pipe
	// for the same file.
	t.Run("the device on stdout", func(t *testing.T) {
		use(t, &os.Stdout, os.DevNull, os.O_WRONLY)

		assert.Nil(t, streamAt(os.DevNull))
	})
}
