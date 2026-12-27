package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const pictureInput = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n"

// stubDot puts a "dot" that runs script ahead of any other on PATH.
func stubDot(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	stub := "#!/bin/sh\ncat >/dev/null\n" + script + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dot"), []byte(stub), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// drawOver runs analyze with --out naming a file that holds an older picture,
// and returns what the file holds afterwards.
func drawOver(t *testing.T, format string, args ...string) (code int, stderr, picture string) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "graph."+format)
	writeFile(t, out, "old picture")

	code, stdout, stderr := run(t, pictureInput, append([]string{"analyze", "-", "--out", out}, args...)...)

	assert.Empty(t, stdout)
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	return code, stderr, string(data)
}

func TestAnalyzeCommand_Picture_EmptyOutput(t *testing.T) {
	tests := []struct {
		name    string
		script  string
		code    int
		picture string
	}{
		{name: "an empty result keeps the old picture", script: "exit 0", code: 2, picture: "old picture"},
		{name: "a result replaces it", script: "printf new", picture: "new"},
	}
	for _, tt := range tests {
		for _, format := range []string{graphPNG, graphSVG} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				stubDot(t, tt.script)

				code, stderr, picture := drawOver(t, format)

				require.Equal(t, tt.code, code, stderr)
				assert.Equal(t, tt.picture, picture)
				if tt.code != 0 {
					assert.Contains(t, stderr, "dot wrote no output")
				}
			})
		}
	}
}

func TestAnalyzeCommand_Picture_Warning(t *testing.T) {
	const warning = "level=WARN msg=\"GraphViz wrote a warning\""
	tests := []struct {
		name  string
		args  []string
		shown bool
	}{
		{name: "shown by default", shown: true},
		{name: "hidden with -q", args: []string{"-q"}},
	}
	for _, tt := range tests {
		for _, format := range []string{graphPNG, graphSVG} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				stubDot(t, "echo 'Warning: no font' >&2; printf new")

				code, stderr, picture := drawOver(t, format, tt.args...)

				require.Equal(t, 0, code, stderr)
				assert.Equal(t, "new", picture)
				if tt.shown {
					assert.Contains(t, stderr, warning)
					assert.Contains(t, stderr, "no font")
				} else {
					assert.Empty(t, stderr)
				}
			})
		}
	}
}

func TestAnalyzeCommand_Picture_FailureCannotForgeLines(t *testing.T) {
	for _, format := range []string{graphPNG, graphSVG} {
		for _, args := range [][]string{nil, {"-q"}} {
			t.Run(format+" "+filepath.Join(args...), func(t *testing.T) {
				stubDot(t, `printf 'syntax error\nError: forged\n::error::x\r\033[2K\n' >&2; exit 1`)

				code, stderr, picture := drawOver(t, format, args...)

				require.Equal(t, 2, code)
				assert.Equal(t, "old picture", picture)
				assert.Contains(t, stderr, "Error: failed to render "+format+": graphviz rendering failed: exit status 1\n"+
					"stderr: syntax error\n\tError: forged\n\t\\x3a:error::x\\r\\x1b[2K\n")
				assert.NotContains(t, stderr, "\nError: forged")
				assert.NotContains(t, stderr, "\x1b")
			})
		}
	}
}
