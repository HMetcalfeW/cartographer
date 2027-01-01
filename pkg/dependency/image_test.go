package dependency_test

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireGraphviz(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("dot"); err != nil {
		t.Skip("graphviz not installed, skipping image render test")
	}
}

// TestRenderImage_PNG verifies PNG output contains valid PNG header bytes.
func TestRenderImage_PNG(t *testing.T) {
	requireGraphviz(t)
	deps := map[string][]dep{
		"Deployment/web": {
			{ChildID: "Secret/db-pass", Reason: "volume"},
		},
	}
	data, err := dependency.RenderImage(t.Context(), graphOf(deps), "png")
	require.NoError(t, err)
	require.NotEmpty(t, data, "PNG output should not be empty")
	// PNG files start with the magic bytes: 0x89 0x50 0x4E 0x47
	assert.Equal(t, byte(0x89), data[0], "should start with PNG magic byte")
	assert.Equal(t, byte(0x50), data[1])
	assert.Equal(t, byte(0x4E), data[2])
	assert.Equal(t, byte(0x47), data[3])
}

// TestRenderImage_SVG verifies SVG output contains expected XML/SVG content.
func TestRenderImage_SVG(t *testing.T) {
	requireGraphviz(t)
	deps := map[string][]dep{
		"Service/web": {
			{ChildID: "Deployment/web", Reason: "selector"},
		},
	}
	data, err := dependency.RenderImage(t.Context(), graphOf(deps), "svg")
	require.NoError(t, err)
	svgStr := string(data)
	assert.Contains(t, svgStr, "<svg")
	assert.Contains(t, svgStr, "</svg>")
}

// TestRenderImage_EmptyDeps verifies rendering works with an empty or nil graph.
func TestRenderImage_EmptyDeps(t *testing.T) {
	requireGraphviz(t)
	tests := []struct {
		name  string
		graph *dependency.Graph
	}{
		{"empty graph", &dependency.Graph{}},
		{"nil graph", nil},
	}
	for _, tt := range tests {
		for _, format := range []string{"png", "svg"} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				data, err := dependency.RenderImage(t.Context(), tt.graph, format)
				require.NoError(t, err)
				assert.NotEmpty(t, data, "empty or nil graph should produce valid %s", format)
			})
		}
	}
}

// stubDot puts a "dot" that runs script ahead of any other on PATH.
func stubDot(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	stub := "#!/bin/sh\ncat >/dev/null\n" + script + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "dot"), []byte(stub), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestRenderImage_EmptyOutput(t *testing.T) {
	for name, script := range map[string]string{
		"silent":         "exit 0",
		"with a warning": "echo 'out of memory' >&2",
	} {
		for _, format := range []string{"png", "svg"} {
			t.Run(name+" "+format, func(t *testing.T) {
				stubDot(t, script)

				data, err := dependency.RenderImage(t.Context(), &dependency.Graph{}, format)

				require.ErrorContains(t, err, "dot wrote no output")
				assert.Nil(t, data)
				if name == "with a warning" {
					assert.Contains(t, err.Error(), "out of memory")
				}
			})
		}
	}
}

func TestRenderImage_Warnings(t *testing.T) {
	tests := []struct {
		name   string
		script string
		want   []string
	}{
		{
			name:   "a warning with a control character",
			script: `printf 'Warning: \033[31mno font\nsecond\n' >&2; printf picture`,
			want:   []string{`Warning: \x1b[31mno font\nsecond`},
		},
		{name: "no warning", script: "printf picture"},
		{name: "a blank line only", script: "echo >&2; printf picture"},
	}
	for _, tt := range tests {
		for _, format := range []string{"png", "svg"} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				stubDot(t, tt.script)
				logs := logtest.Capture(t, slog.LevelWarn)

				data, err := dependency.RenderImage(t.Context(), &dependency.Graph{}, format)

				require.NoError(t, err)
				assert.Equal(t, "picture", string(data))
				var got []string
				for _, record := range logs.Records() {
					got = append(got, record.Attrs["stderr"].(string))
				}
				assert.Equal(t, tt.want, got)
			})
		}
	}
}

func TestRenderImage_Failure(t *testing.T) {
	stubDot(t, "printf partial; echo 'syntax error' >&2; exit 1")

	data, err := dependency.RenderImage(t.Context(), &dependency.Graph{}, "svg")

	require.ErrorContains(t, err, "syntax error")
	assert.Nil(t, data)
}

// What dot wrote may quote the input, so no line of it may start at the margin,
// as the lines of cartographer do.
func TestRenderImage_FailureIndentsStderr(t *testing.T) {
	tests := []struct {
		name   string
		script string
		want   string
	}{
		{
			name:   "a line that looks like an error",
			script: `printf 'syntax error\nError: forged\n' >&2; exit 1`,
			want:   "exit status 1\nstderr: syntax error\n\tError: forged",
		},
		{
			name:   "no output, spaces and a blank line",
			script: `printf '\none\n  two\n\n::error::three\n\n' >&2`,
			want:   "dot wrote no output\nstderr: one\n\t  two\n\t\n\t::error::three",
		},
		{
			name:   "a line that starts with a tab",
			script: `printf 'one\n\ttwo\n' >&2; exit 1`,
			want:   "exit status 1\nstderr: one\n\ttwo",
		},
		{name: "nothing on stderr", script: "exit 1", want: "exit status 1\nstderr: "},
	}
	for _, tt := range tests {
		for _, format := range []string{"png", "svg"} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				stubDot(t, tt.script)

				data, err := dependency.RenderImage(t.Context(), &dependency.Graph{}, format)

				require.EqualError(t, err, "graphviz rendering failed: "+tt.want)
				assert.Nil(t, data)
			})
		}
	}
}

func TestRenderImage_CancelledContext(t *testing.T) {
	requireGraphviz(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	for _, format := range []string{"png", "svg"} {
		data, err := dependency.RenderImage(ctx, &dependency.Graph{}, format)
		require.ErrorIs(t, err, context.Canceled, format)
		assert.Empty(t, data, format)
	}
}
