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

// otherGroup returns a group of the user that is not the group of path.
func otherGroup(t *testing.T, path string) int {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("no groups")
	}
	probe := filepath.Join(filepath.Dir(path), "probe")
	groups, err := os.Getgroups()
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	for _, group := range groups {
		require.NoError(t, os.WriteFile(probe, nil, 0o600))
		if os.Chown(probe, -1, group) != nil {
			continue
		}
		changed, err := os.Stat(probe)
		require.NoError(t, err)
		require.NoError(t, os.Remove(probe))
		if !sameOwner(info, changed) {
			return group
		}
	}
	t.Skip("the user has one group")
	return 0
}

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

func TestWriteOutput_Replace(t *testing.T) {
	// old returns a file that holds an older report, in a directory of its own.
	old := func(t *testing.T, mode fs.FileMode) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "graph.dot")
		require.NoError(t, os.WriteFile(path, []byte("an older graph"), 0o600))
		require.NoError(t, os.Chmod(path, mode))
		return path
	}

	t.Run("a file is replaced, not written over", func(t *testing.T) {
		path := old(t, 0o600)
		reader := openFile(t, path)

		require.NoError(t, writeOutput(nil, path, []byte("graph")))

		assertContent(t, path, "graph")
		assert.Equal(t, []string{"graph.dot"}, names(t, filepath.Dir(path)))
		if runtime.GOOS != "windows" {
			held, err := io.ReadAll(reader)
			require.NoError(t, err)
			assert.Equal(t, "an older graph", string(held))
		}
	})

	for _, want := range []fs.FileMode{0o755, 0o666, 0o640} {
		t.Run(fmt.Sprintf("mode %o is kept", want), func(t *testing.T) {
			path := old(t, want)
			before := mode(t, path)

			require.NoError(t, writeOutput(nil, path, []byte("graph")))

			assertContent(t, path, "graph")
			assert.Equal(t, before, mode(t, path))
		})
	}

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

	t.Run("a file of another group is written in place", func(t *testing.T) {
		path := old(t, 0o600)
		group := otherGroup(t, path)
		require.NoError(t, os.Chown(path, -1, group))
		before := stat(t, path)

		require.NoError(t, writeOutput(nil, path, []byte("graph")))

		assertContent(t, path, "graph")
		after := stat(t, path)
		assert.True(t, os.SameFile(before, after))
		assert.True(t, sameOwner(before, after))
		assert.Equal(t, []string{"graph.dot"}, names(t, filepath.Dir(path)))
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
