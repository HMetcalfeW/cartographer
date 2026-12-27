package dependency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

// RenderImage generates DOT from the graph and pipes it through
// the GraphViz dot command to produce image output in the given format
// ("png" or "svg").
//
// Returns the raw image bytes or an error if GraphViz is not installed
// or the rendering fails.
func RenderImage(ctx context.Context, g *Graph, format string) ([]byte, error) {
	dotPath, err := exec.LookPath("dot")
	if err != nil {
		return nil, fmt.Errorf(
			"graphviz 'dot' command not found on PATH: %w\n\n"+
				"Install GraphViz:\n"+
				"  macOS:   brew install graphviz\n"+
				"  Ubuntu:  sudo apt-get install graphviz\n"+
				"  Fedora:  sudo dnf install graphviz",
			err,
		)
	}

	logger := slog.With("format", format, "dotPath", dotPath)
	logger.Debug("Invoking GraphViz")

	dotContent := GenerateDOT(g)

	cmd := exec.CommandContext(ctx, dotPath, "-T"+format)
	cmd.Stdin = strings.NewReader(dotContent)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()
	if err == nil && stdout.Len() == 0 {
		// An error, so that a caller does not write nothing over a picture.
		err = errors.New("dot wrote no output")
	}
	if err != nil {
		return nil, fmt.Errorf("graphviz rendering failed: %w\nstderr: %s", err,
			indented(strings.TrimSpace(stderr.String())))
	}
	if warning := strings.TrimSpace(stderr.String()); warning != "" {
		logger.Warn("GraphViz wrote a warning", "stderr", printable.Text(warning))
	}

	logger.Debug("GraphViz render complete", "bytes", stdout.Len())
	return stdout.Bytes(), nil
}

// indented is text with a tab before each line after the first that starts with
// none, so that no line of another program passes for one of cartographer.
func indented(text string) string {
	lines := strings.Split(text, "\n")
	for i := 1; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "\t") {
			lines[i] = "\t" + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}
