package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// nameOfNameConfig has the paths X and "X/name" with an X that itself ends
	// in "name", so both read the string in nameOfNameInput.
	nameOfNameConfig = `
nameReference:
  - kind: Secret
    fieldSpecs: [{kind: Widget, path: spec/name}]
  - kind: ConfigMap
    fieldSpecs: [{kind: Widget, path: spec/name/name}]
`
	nameOfNameInput = `
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: shop}
spec: {name: {name: a}}
`
)

func TestAnalyzeCommand_Refs_NameOfAName(t *testing.T) {
	refs := []string{"--refs", writeRefs(t, nameOfNameConfig)}
	want := resources{present: []string{"Secret/a"}, absent: []string{"ConfigMap/a"}}

	assertEveryFormat(t, nameOfNameInput, want, want, refs...)

	t.Run("tree", func(t *testing.T) {
		code, stdout, stderr := run(t, nameOfNameInput, append([]string{"analyze", "-", "-o", "tree"}, refs...)...)

		require.Equal(t, 0, code, stderr)
		assertNamed(t, []byte(stdout), want)
	})
}

func TestCheckCommand_Refs_NameOfAName(t *testing.T) {
	refs := writeRefs(t, nameOfNameConfig)

	for _, format := range []string{"text", "json", "github"} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, nameOfNameInput, "check", "-", "--refs", refs, "-o", format)

			require.Equal(t, 1, code, stderr)
			assert.Contains(t, stdout, "shop/Secret/a")
			assert.NotContains(t, stdout, "ConfigMap/a")
		})
	}
}

func TestDiffCommand_Refs_NameOfAName(t *testing.T) {
	refs := writeRefs(t, nameOfNameConfig)
	before := writeTestInput(t, "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: shop}\n")
	after := writeTestInput(t, nameOfNameInput)

	for _, format := range []string{"text", "json", "markdown"} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, "", "diff", before, after, "--refs", refs, "-o", format)

			require.Equal(t, 1, code, stderr)
			assert.Contains(t, stdout, "shop/Secret/a")
			assert.NotContains(t, stdout, "ConfigMap/a")
		})
	}
}

func TestCheckCommand_Refs_DuplicateKeyLines(t *testing.T) {
	refs := writeRefs(t, "nameReference: []\nnameReference: []\n")

	code, stdout, stderr := run(t, nameOfNameInput, "check", "-", "--refs", refs)

	require.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr,
		"yaml: unmarshal errors:\n  line 2: mapping key \"nameReference\" already defined at line 1\n")
}
