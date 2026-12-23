package dependency_test

import (
	"context"
	"os/exec"
	"testing"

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

// TestRenderImage_EmptyDeps verifies rendering works with no edges.
func TestRenderImage_EmptyDeps(t *testing.T) {
	requireGraphviz(t)
	data, err := dependency.RenderImage(t.Context(), &dependency.Graph{}, "png")
	require.NoError(t, err)
	assert.NotEmpty(t, data, "even empty graph should produce valid PNG")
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
