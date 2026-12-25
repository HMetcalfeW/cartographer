package cmd

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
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

func TestRejectEmptyOut(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		message string
	}{
		{name: "not given"},
		{name: "a file", args: []string{"--out", "f"}},
		{name: "stdout", args: []string{"--out", "-"}},
		{name: "empty", args: []string{"--out", ""}, message: "--out is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			cmd.Flags().String("out", "", "")
			require.NoError(t, cmd.ParseFlags(tt.args))

			err := rejectEmptyOut(cmd)

			if tt.message == "" {
				assert.NoError(t, err)
				return
			}
			var usage usageError
			require.ErrorAs(t, err, &usage)
			assert.EqualError(t, err, tt.message)
		})
	}
}
