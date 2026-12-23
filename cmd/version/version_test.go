package version_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/cmd"
	"github.com/HMetcalfeW/cartographer/cmd/version"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// run runs the version command and returns its stdout.
func run(t *testing.T) string {
	t.Helper()
	stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)

	code := cmd.Main([]string{"version"}, strings.NewReader(""), stdout, stderr)

	require.Equal(t, 0, code, stderr.String())
	assert.Empty(t, stderr.String())
	return stdout.String()
}

func TestVersionCommand(t *testing.T) {
	// The build info of a test binary is Go's to decide, so only the shape.
	assert.Regexp(t, `^cartographer \S+ \(commit: \S+, built: \S+\)\n$`, run(t))
}

func TestVersionCommand_SetByLdflags(t *testing.T) {
	v, c, d := version.Version, version.Commit, version.Date
	t.Cleanup(func() { version.Version, version.Commit, version.Date = v, c, d })
	version.Version, version.Commit, version.Date = "1.2.3", "abc1234", "2026-12-22T10:00:00Z"

	assert.Equal(t, "cartographer 1.2.3 (commit: abc1234, built: 2026-12-22T10:00:00Z)\n", run(t))
}
