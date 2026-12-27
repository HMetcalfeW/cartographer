package cmd

import (
	"strings"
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

// Each case has one name that more than one path leads to, and one link to make.
var refsPathCases = []struct {
	name   string
	config string
	spec   string
	want   string
	absent []string
}{
	{
		name: "NameInAName",
		config: `
nameReference:
  - kind: Secret
    fieldSpecs: [{kind: Widget, path: spec/ref}]
  - kind: ConfigMap
    fieldSpecs: [{kind: Widget, path: spec/ref/name}]
`,
		spec:   "{ref: {name: {name: a}}}",
		want:   "ConfigMap/a",
		absent: []string{"Secret/a"},
	},
	{
		name: "OrderAcrossPaths",
		config: `
nameReference:
  - kind: Bar
    group: b.io
    fieldSpecs: [{kind: Widget, path: spec/ref/name}]
  - kind: Foo
    group: a.io
    fieldSpecs: [{kind: Widget, path: spec/ref/name/name}]
  - kind: Baz
    group: a.io
    fieldSpecs: [{kind: Widget, path: spec/ref/name}]
`,
		spec:   "{ref: {name: {name: a, group: a.io}}}",
		want:   "Foo.a.io/a",
		absent: []string{"Baz", "Bar"},
	},
}

func widgetInput(spec string) string {
	return "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: shop}\nspec: " + spec + "\n"
}

func TestAnalyzeCommand_Refs_Paths(t *testing.T) {
	for _, tc := range refsPathCases {
		t.Run(tc.name, func(t *testing.T) {
			refs := []string{"--refs", writeRefs(t, tc.config)}
			want := resources{present: []string{tc.want}, absent: tc.absent}
			// Mermaid leaves the API group out of a label.
			kind, name, _ := strings.Cut(tc.want, "/")
			kind, _, _ = strings.Cut(kind, ".")
			drawn := resources{present: []string{kind + "/" + name}, absent: tc.absent}
			input := widgetInput(tc.spec)

			for _, format := range allFormats {
				t.Run(format, func(t *testing.T) {
					output := analyze(t, input, format, false, refs...)
					switch format {
					case "png":
					case "mermaid":
						assertNamed(t, output, drawn)
					default:
						assertNamed(t, output, want)
					}
				})
			}

			t.Run("tree", func(t *testing.T) {
				code, stdout, stderr := run(t, input, append([]string{"analyze", "-", "-o", "tree"}, refs...)...)

				require.Equal(t, 0, code, stderr)
				assertNamed(t, []byte(stdout), want)
			})
		})
	}
}

func TestDiffCommand_Refs_Paths(t *testing.T) {
	for _, tc := range refsPathCases {
		refs := writeRefs(t, tc.config)
		before := writeTestInput(t, widgetInput("{}"))
		after := writeTestInput(t, widgetInput(tc.spec))

		for _, format := range []string{"text", "json", "markdown"} {
			t.Run(tc.name+" "+format, func(t *testing.T) {
				_, stdout, stderr := run(t, "", "diff", before, after, "--refs", refs, "-o", format)

				assert.Contains(t, stdout, "shop/"+tc.want, stderr)
				for _, absent := range tc.absent {
					assert.NotContains(t, stdout, absent)
				}
			})
		}
	}
}

func TestCheckCommand_Refs_Paths(t *testing.T) {
	for _, tc := range refsPathCases {
		refs := writeRefs(t, tc.config)

		for _, format := range []string{"text", "json", "github"} {
			t.Run(tc.name+" "+format, func(t *testing.T) {
				code, stdout, stderr := run(t, widgetInput(tc.spec), "check", "-", "--refs", refs, "-o", format)

				require.Equal(t, 1, code, stderr)
				assert.Contains(t, stdout, "shop/"+tc.want)
				for _, absent := range tc.absent {
					assert.NotContains(t, stdout, absent)
				}
			})
		}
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
