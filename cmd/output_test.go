package cmd

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// assertOnly fails if a temporary file or directory was left next to the output.
func assertOnly(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	found := make([]string, len(entries))
	for i, e := range entries {
		found[i] = e.Name()
	}
	assert.ElementsMatch(t, names, found)
}

func TestWriteOutput(t *testing.T) {
	t.Run("stdout", func(t *testing.T) {
		var stdout bytes.Buffer

		require.NoError(t, writeOutput(&stdout, "", []byte("graph")))

		assert.Equal(t, "graph", stdout.String())
	})

	t.Run("a new file has the usual mode", func(t *testing.T) {
		dir := t.TempDir()
		usual := filepath.Join(t.TempDir(), "usual")
		require.NoError(t, os.WriteFile(usual, nil, 0o644))
		path := filepath.Join(dir, "graph.dot")
		var stdout bytes.Buffer

		require.NoError(t, writeOutput(&stdout, path, []byte("graph")))

		assertContent(t, path, "graph")
		assert.Equal(t, mode(t, usual), mode(t, path))
		assert.Empty(t, stdout.String())
		assertOnly(t, dir, "graph.dot")
	})

	t.Run("a replaced file keeps its mode", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "graph.dot")
		require.NoError(t, os.WriteFile(path, []byte("an older, longer graph"), 0o600))

		require.NoError(t, writeOutput(nil, path, []byte("graph")))

		assertContent(t, path, "graph")
		assert.Equal(t, fs.FileMode(0o600), mode(t, path))
		assertOnly(t, dir, "graph.dot")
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

	for name, path := range map[string]string{
		"a missing directory":         filepath.Join(t.TempDir(), "absent", "graph.dot"),
		"a directory in its place":    t.TempDir(),
		"a file in the directory way": filepath.Join(writeTestInput(t, multiResourceYAML), "graph.dot"),
	} {
		t.Run(name, func(t *testing.T) {
			err := writeOutput(nil, path, []byte("graph"))

			require.Error(t, err)
			assert.Contains(t, err.Error(), fmt.Sprintf("failed to write %q: ", path))
			assert.NotContains(t, err.Error(), ".cartographer-")
		})
	}
}
