package version_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/cmd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersionCommand(t *testing.T) {
	stdout, stderr := new(bytes.Buffer), new(bytes.Buffer)

	code := cmd.Main([]string{"version"}, strings.NewReader(""), stdout, stderr)
	require.Equal(t, 0, code, stderr.String())

	output := stdout.String()
	assert.Contains(t, output, "cartographer")
	assert.Contains(t, output, "commit:")
	assert.Contains(t, output, "built:")
	assert.Empty(t, stderr.String())
}
