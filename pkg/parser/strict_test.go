package parser_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	cmA = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
	cmB = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n"

	jsonA = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}` + "\n"
	jsonB = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"b"}}` + "\n"

	flowA = "{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n"
	flowB = "{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}\n"

	lostMessage = "content would be dropped: missing `---` between objects, or a repeated `kind`, `metadata` or `items` key"

	indentedTwice = "  apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n  apiVersion: v1\n  kind: ConfigMap\n"

	// crB is cmB with the line breaks of classic Mac OS, which only YAML knows.
	crB = "apiVersion: v1\rkind: ConfigMap\rmetadata:\r  name: b\r"

	lostHead = "apiVersion: v1\nkind: List\nitems:\n"
	itemA    = "- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n"
	itemB    = "- {apiVersion: v1, kind: ConfigMap, metadata: {name: b}}\n"

	jsonItemA = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}`
	jsonItemB = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"b"}}`
)

func TestParseYAML_LostObject(t *testing.T) {
	tests := []struct {
		name  string
		input string
		doc   string
	}{
		{name: "no separator", input: cmA + cmB, doc: "document 1:"},
		{
			name:  "quoted keys",
			input: cmA + "\"apiVersion\": v1\n\"kind\" : ConfigMap\n'metadata': {name: b}\n",
			doc:   "document 1:",
		},
		{
			name:  "indented document",
			input: indentedTwice,
			doc:   "document 1:",
		},
		{
			name:  "unindented object after an indented one",
			input: "  apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n" + cmB,
			doc:   "document 1:",
		},
		{name: "YAML after a document end marker", input: cmA + "...\n" + cmB, doc: "document 1:"},
		{name: "JSON after a document end marker", input: cmA + "...\n" + jsonB, doc: "document 1:"},
		{name: "object on the marker line", input: cmA + "... " + jsonB, doc: "document 1:"},
		{
			name:  "object between a marker and a directive",
			input: cmA + "...\n" + cmB + "...\n%YAML 1.2\n---\n" + cmA,
			doc:   "document 1:",
		},
		{
			name:  "objects before a trailing marker",
			input: "---\n" + jsonA + jsonB + "...\n# done\n",
			doc:   "document 1:",
		},
		{name: "two JSON lines after a separator", input: cmA + "---\n" + jsonA + jsonB, doc: "document 2:"},
		{name: "JSON, separator, unseparated YAML", input: jsonA + "---\n" + cmA + cmB, doc: "document 2:"},
		{name: "two JSON lines after a leading separator", input: "---\n" + jsonA + jsonB, doc: "document 1:"},
		{name: "duplicate kind in a later JSON piece", input: cmA + "---\n" + `{"apiVersion":"v1","kind":"A","kind":"B","metadata":{"name":"x"}}`, doc: "document 2:"},
		{name: "BOM, then two JSON lines", input: "\ufeff" + jsonA + jsonB, doc: "document 1:"},
		{name: "two unquoted flow mappings", input: flowA + flowB, doc: "document 1:"},
		{name: "JSON value, then two flow mappings", input: jsonA + flowB + flowA, doc: "document 2:"},
		{name: "JSON value, then two block objects", input: jsonA + cmA + cmB, doc: "document 2:"},
		{name: "JSON value, then two indented objects", input: jsonA + indentedTwice, doc: "document 2:"},
		{
			name:  "JSON value, then two objects on its line",
			input: strings.TrimSuffix(jsonA, "\n") + "  " + cmA + cmB,
			doc:   "document 2:",
		},
		{
			name:  "white space beyond the decoder's buffer, then two JSON lines",
			input: strings.Repeat("\n", 5000) + jsonA + jsonB,
			doc:   "document 1:",
		},
		{name: "second object without kind", input: cmA + "apiVersion: v1\nmetadata:\n  name: b\n", doc: "document 1:"},
		{name: "one object repeating its kind key", input: cmA + "kind: ConfigMap\n", doc: "document 1:"},
		{name: "one object repeating its metadata key", input: cmA + "metadata: {name: b}\n", doc: "document 1:"},
		{name: "second object without metadata", input: cmA + "kind: Secret\n", doc: "document 1:"},
		{name: "CRLF without separator", input: strings.ReplaceAll(cmA+cmB, "\n", "\r\n"), doc: "document 1:"},
		{name: "BOM without separator", input: "\ufeff" + cmA + cmB, doc: "document 1:"},
		{name: "empty documents are counted", input: cmA + "---\n# empty\n---\n" + cmA + cmB, doc: "document 3:"},
		{name: "metadata first given with no value", input: "metadata:\n" + cmA, doc: "document 1:"},
		{name: "commented marker, then stray text", input: cmA + cmB + "... # e\n@x\n", doc: "document 1:"},
		{name: "marker, then an open quote", input: cmA + cmB + "...\n\"x\n", doc: "document 1:"},
		{name: "stray text on the marker line", input: cmA + cmB + "... @x\n", doc: "document 1:"},
		{name: "directive, then a key", input: cmA + cmB + "%YAML 1.2\nfoo: bar\n", doc: "document 1:"},
		{name: "kind repeated, then a directive and a key", input: cmA + "kind: Secret\n%YAML 1.2\nfoo: bar\n", doc: "document 1:"},
		{
			name:  "key that starts with dots, before the repeated kind",
			input: cmA + "...x: 1\nkind: Secret\n%YAML 1.2\nfoo: bar\n",
			doc:   "document 1:",
		},
		{
			name:  "percent line in a quoted scalar, then stray text",
			input: cmA + cmB + "data: {x: \"one\n%two\"}\n... # e\n@x\n",
			doc:   "document 1:",
		},
		{
			name:  "CRLF, commented marker, then stray text",
			input: strings.ReplaceAll(cmA+cmB+"... # e\n@x\n", "\n", "\r\n"),
			doc:   "document 1:",
		},
		{
			name:  "a later document, then stray text",
			input: cmA + "---\n" + cmA + cmB + "... # e\n@x\n",
			doc:   "document 2:",
		},
		{name: "%YAML directive without a separator", input: cmA + "%YAML 1.1\n" + cmB, doc: "document 1:"},
		{name: "%TAG directive without a separator", input: cmA + "%TAG ! tag:x,2000:\n" + cmB, doc: "document 1:"},
		{
			name:  "%TAG directive after a BOM, then an indented object",
			input: cmA + "\ufeff%TAG ! tag:x,2000:\n  apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: b}\n",
			doc:   "document 1:",
		},
		{name: "directive in a later document", input: cmA + "---\n" + cmA + "%YAML 1.1\n" + cmB, doc: "document 2:"},
		{name: "marker, then a separator after a BOM", input: cmA + "...\n\ufeff---\n" + cmB, doc: "document 1:"},
		{name: "flow mapping, then a separator after a BOM", input: "---\n" + flowA + "\ufeff---\n" + cmB, doc: "document 1:"},
		{name: "JSON after a separator, then one after a BOM", input: "---\n" + jsonA + "\ufeff---\n" + cmB, doc: "document 1:"},
		{name: "marker, then a line with only a tab", input: cmA + "...\n\t\n" + cmB, doc: "document 1:"},
		{
			name:  "marker, stray text, then an object",
			input: cmA + "... # e\n@x\n" + cmB,
			doc:   "document 1:",
		},
		{
			name:  "marker, directive, then an object without a separator",
			input: cmA + "...\n%YAML 1.1\n" + cmB,
			doc:   "document 1:",
		},
		{name: "object on a directive line after a marker", input: cmA + "...\n%YAML 1.1" + flowB, doc: "document 1:"},
		{name: "object on a TAG directive line after a marker", input: cmA + "...\n%TAG ! " + jsonB, doc: "document 1:"},
		{
			name:  "object that starts on a directive line",
			input: cmA + "... \r%YAML 1.1apiVersion: v1\rkind: ConfigMap\rmetadata:\r  name: b\r",
			doc:   "document 1:",
		},
		{name: "%YAML 1.2 directive without a separator", input: cmA + "%YAML 1.2\n" + cmB, doc: "document 1:"},
		{name: "%YAML directive, then JSON", input: cmA + "%YAML 1.2\n" + jsonB, doc: "document 1:"},
		{name: "directive and separator, then no separator", input: "%YAML 1.1\n---\n" + cmA + "%YAML 1.1\n" + cmB, doc: "document 2:"},
		{name: "no separator, then a directive and a tab", input: cmA + cmB + "%YAML 1.1\n\t\n", doc: "document 1:"},
		{name: "no separator, then a directive and a BOM", input: cmA + cmB + "%YAML 1.2\n\ufeff", doc: "document 1:"},
		{name: "CR line breaks after a comment", input: "# c\r" + strings.ReplaceAll(cmA, "\n", "\r") + "---\r" + crB, doc: "document 1:"},
		{name: "CR line breaks", input: strings.ReplaceAll(cmA, "\n", "\r") + "---\r" + crB, doc: "document 1:"},
		{name: "CR in the comment of a separator", input: cmA + "--- # c\r" + crB, doc: "document 1:"},
		{name: "CR after a bare separator", input: cmA + "---\r# c\r" + crB, doc: "document 1:"},
		{name: "NEL in the comment of a separator", input: cmA + "--- # c\u0085" + crB, doc: "document 1:"},
		{name: "line separator in the comment of a separator", input: cmA + "--- # c\u2028" + crB, doc: "document 1:"},
		{name: "paragraph separator in the comment of a separator", input: cmA + "--- # c\u2029" + crB, doc: "document 1:"},
		{name: "a later separator hides an object", input: cmA + "---\n" + cmA + "--- # c\r" + crB, doc: "document 2:"},
		{name: "separator hides an object after JSON", input: jsonA + "---\n" + cmA + "--- # c\r" + crB, doc: "document 2:"},
		{
			name:  "list item without its dash",
			input: lostHead + "- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n  apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: b}\n",
			doc:   "document 1:",
		},
		{
			name:  "typed list item without its dash",
			input: "apiVersion: v1\nkind: ConfigMapList\nitems:\n- metadata: {name: a}\n  metadata: {name: b}\n",
			doc:   "document 1:",
		},
		{
			name:  "item without its dash in a list in a list",
			input: lostHead + "- apiVersion: v1\n  kind: List\n  items:\n  - apiVersion: v1\n    kind: ConfigMap\n    metadata: {name: a}\n    kind: Secret\n",
			doc:   "document 1:",
		},
		{name: "two items keys", input: lostHead + itemA + "items:\n" + itemB, doc: "document 1:"},
		{name: "items, then empty items", input: lostHead + itemA + "items: []\n", doc: "document 1:"},
		{name: "items that are no list, then a list", input: lostHead + "  a: {kind: Pod}\nitems:\n" + itemB, doc: "document 1:"},
		{name: "two items keys in a later list", input: cmA + "---\n" + lostHead + itemA + "items:\n" + itemB, doc: "document 2:"},
		{
			name:  "two items keys in a list whose kind is merged in",
			input: "apiVersion: v1\n<<: {kind: List}\nitems:\n" + itemA + "items:\n" + itemB,
			doc:   "document 1:",
		},
		{
			name:  "JSON with two items keys",
			input: `{"apiVersion":"v1","kind":"List","items":[` + jsonItemA + `],"items":[` + jsonItemB + `]}`,
			doc:   "document 1:",
		},
		{
			name:  "JSON that repeats kind and metadata",
			input: strings.TrimSuffix(jsonItemA, "}") + "," + strings.TrimPrefix(jsonItemB, "{"),
			doc:   "document 1:",
		},
		{name: "JSON that repeats metadata in escapes", input: `{"apiVersion":"v1","kind":"A","metadata":{"name":"a"},"meta\u0064ata":{"name":"b"}}`, doc: "document 1:"},
		{
			name:  "second JSON value repeats a key",
			input: jsonA + `{"apiVersion":"v1","kind":"A","kind":"B","metadata":{"name":"b"}}`,
			doc:   "document 2:",
		},
		{
			name:  "JSON list item that repeats a key",
			input: `{"apiVersion":"v1","kind":"List","items":[{"apiVersion":"v1","kind":"A","metadata":{"name":"a"},"metadata":{"name":"b"}}]}`,
			doc:   "document 1:",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))
			require.Error(t, err)
			assert.Nil(t, objs)
			require.ErrorContains(t, err, tt.doc)
			assert.ErrorContains(t, err, lostMessage)
		})
	}
}

func TestParseYAML_NoLostObject(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{
			name:  "kind in a block scalar",
			input: cmA + "data:\n  x: |\n    kind: y\n    metadata: z\n    kind: z\n    ...\n",
			want:  []string{"a"},
		},
		{
			name:  "kind in a quoted scalar at column 0",
			input: cmA + "data: {x: \"one\nkind: y\nmetadata: z\"}\n",
			want:  []string{"a"},
		},
		{
			name:  "kind in a flow mapping at column 0",
			input: cmA + "roleRef: {\nkind: Role,\nmetadata: x}\n",
			want:  []string{"a"},
		},
		{name: "trailing marker with comments", input: cmA + "...\n# done\n\n  # more\n", want: []string{"a"}},
		{name: "comment on the marker line", input: cmA + "... # done\n...\n", want: []string{"a"}},
		{name: "marker, directive, separator", input: cmA + "...\n%YAML 1.2\n---\n" + cmB, want: []string{"a", "b"}},
		{name: "empty document with marker and directive", input: "---\n...\n%YAML 1.2\n---\n" + cmA, want: []string{"a"}},
		{name: "JSON stream", input: jsonA + jsonB, want: []string{"a", "b"}},
		{name: "JSON stream after a newline", input: "\n  " + jsonA + jsonB, want: []string{"a", "b"}},
		{name: "JSON then YAML", input: jsonA + "---\n" + cmB, want: []string{"a", "b"}},
		{name: "JSON value, then a flow mapping", input: jsonA + flowB, want: []string{"a", "b"}},
		{name: "JSON value, then block YAML", input: jsonA + cmB, want: []string{"a", "b"}},
		{
			name:  "JSON value, then block YAML on the same line",
			input: strings.TrimSuffix(jsonA, "\n") + "  " + cmB,
			want:  []string{"a", "b"},
		},
		{name: "directive before a separator", input: cmA + "%YAML 1.1\n---\n" + cmB, want: []string{"a", "b"}},
		{name: "comment after a directive", input: cmA + "%YAML 1.1\n# c\n---\n" + cmB, want: []string{"a", "b"}},
		{name: "marker, comment, directive", input: cmA + "...\n# c\n%YAML 1.2\n---\n" + cmB, want: []string{"a", "b"}},
		{name: "commented marker, directive", input: cmA + "... # c\n%YAML 1.2\n---\n" + cmB, want: []string{"a", "b"}},
		{name: "directive between two markers", input: cmA + "...\n%YAML 1.2\n...\n", want: []string{"a"}},
		{name: "alias key whose anchor is named kind", input: "x: &kind foo\n*kind : 1\n" + cmA, want: []string{"a"}},
		{name: "kind and metadata as values", input: cmA + "x: kind\ny: metadata\nz: kind\n", want: []string{"a"}},
		{name: "CRLF", input: strings.ReplaceAll(cmA+"---\n"+cmB, "\n", "\r\n"), want: []string{"a", "b"}},
		{name: "BOM", input: "\ufeff" + cmA + "---\n" + cmB, want: []string{"a", "b"}},
		{
			name:  "line longer than 64 KiB",
			input: cmA + "data:\n  x: " + strings.Repeat("y", 70*1024) + "\n---\n" + cmB,
			want:  []string{"a", "b"},
		},
		{
			name:  "nested duplicate keys",
			input: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n  labels: {app: x, app: x}\n",
			want:  []string{"a"},
		},
		{
			name:  "duplicate top-level key other than kind and metadata",
			input: cmA + "data: {}\ndata: {}\n",
			want:  []string{"a"},
		},
		{name: "comment after the separator", input: cmA + "--- # Source: x\n" + cmB, want: []string{"a", "b"}},
		{name: "merge key with another kind, written first", input: "<<: {kind: Secret}\n" + cmA, want: []string{"a"}},
		{name: "document end marker", input: cmA + "...\n", want: []string{"a"}},
		{name: "document end marker with a comment", input: cmA + "... # e\n", want: []string{"a"}},
		{
			name:  "marker and directive lines in a block scalar",
			input: cmA + "data:\n  x: |\n    ...\n    %YAML 1.2\n    kind: y\n    ... # e\n    @x\n",
			want:  []string{"a"},
		},
		{
			name:  "percent line in a quoted scalar",
			input: cmA + "data: {x: \"one\n%two\"}\n",
			want:  []string{"a"},
		},
		// Too few `:` follow the one object to write another.
		{name: "one object, commented marker, then stray text", input: cmA + "... # e\n@x\n", want: []string{"a"}},
		{name: "marker, stray text, marker", input: cmA + "...\n@x\n...\n", want: []string{"a"}},
		{name: "marker, directive, then a key", input: cmA + "...\n%YAML 1.1\nfoo: bar\n", want: []string{"a"}},
		{name: "directive, then stray text", input: cmA + "%YAML 1.1\n@x\n", want: []string{"a"}},
		{name: "directive at the end", input: cmA + "%YAML 1.2\n", want: []string{"a"}},
		{name: "TAG directive at the end", input: cmA + "%TAG ! tag:x,2000:\n# c: d\n", want: []string{"a"}},
		{name: "marker, then a comment after a tab", input: cmA + "...\n\t# Source: a: b: c: d: e\n", want: []string{"a"}},
		{name: "marker, then a BOM and a separator", input: cmA + "...\n\ufeff---\n", want: []string{"a"}},
		{name: "flow mappings around a BOM separator", input: flowA + "---\n\ufeff---\n" + flowB, want: []string{"a", "b"}},
		{
			name:  "percent line that ends a quoted scalar, then a directive",
			input: cmA + "data: {x: \"one\n%two\"}\n...\n%YAML 1.2\n",
			want:  []string{"a"},
		},
		{name: "CR line breaks, one object", input: "# c\r" + crB, want: []string{"b"}},
		{name: "CR in the comment of a leading separator", input: "--- # c\r" + crB, want: []string{"b"}},
		{name: "comments after a CR on a separator", input: cmA + "--- # c\r# d: e: f: g: h\n" + cmB, want: []string{"a", "b"}},
		{name: "version directive before the first document", input: "%YAML 1.1\n---\n" + cmA, want: []string{"a"}},
		{name: "version directive with comments", input: "# c\n%YAML 1.1 # c\n# c\n--- # c\n" + cmA, want: []string{"a"}},
		{name: "BOM, then a version directive", input: "\ufeff%YAML 1.1\n---\n" + cmA, want: []string{"a"}},
		{name: "version directive with CRLF", input: strings.ReplaceAll("%YAML 1.1\n---\n"+cmA, "\n", "\r\n"), want: []string{"a"}},
		{name: "version directive between two separators", input: cmA + "---\n%YAML 1.1\n---\n" + cmB, want: []string{"a", "b"}},
		{name: "version directive after JSON", input: jsonA + "---\n%YAML 1.1\n---\n" + cmB, want: []string{"a", "b"}},
		{name: "key that starts with a BOM", input: cmA + "\ufeffdata: {}\n", want: []string{"a"}},
		{name: "list", input: lostHead + itemA + itemB, want: []string{"a", "b"}},
		{name: "empty items, then items", input: lostHead + "items: []\nitems:\n" + itemA, want: []string{"a"}},
		{name: "items with no value, then items", input: lostHead + "items:\n" + itemA, want: []string{"a"}},
		{name: "two items keys outside a list", input: cmA + "items: [x]\nitems: [y]\n", want: []string{"a"}},
		{
			name:  "two items keys in a custom resource named like a list",
			input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: a}\nitems: [x]\nitems: [y]\n",
			want:  []string{"a"},
		},
		{
			name:  "duplicate key in a list item other than kind and metadata",
			input: lostHead + "- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}, data: {}, data: {}}\n",
			want:  []string{"a"},
		},
		{
			name:  "JSON with two items keys outside a list",
			input: `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"},"items":[1],"items":[2]}`,
			want:  []string{"a"},
		},
		{
			name:  "JSON with a duplicate key other than kind and metadata",
			input: `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"},"data":{},"data":{"x":1e400}}`,
			want:  []string{"a"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))
			require.NoError(t, err)

			var got []string
			for _, o := range objs {
				got = append(got, o.GetName())
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// JSON takes a tab for white space, and YAML refuses one on a line of its own.
// What the decoder leaves unread there holds nothing to lose.
func TestParseYAML_JSONThenBlankLines(t *testing.T) {
	bodies := map[string]string{
		"compact": strings.TrimSuffix(jsonA, "\n"),
		"pretty":  "{\n  \"apiVersion\": \"v1\",\n  \"kind\": \"ConfigMap\",\n  \"metadata\": {\n    \"name\": \"a\"\n  }\n}",
		"List":    "{\n  \"apiVersion\": \"v1\",\n  \"kind\": \"List\",\n  \"items\": [\n    " + jsonItemA + "\n  ]\n}",
	}
	tails := []string{"\n\t\n", "\n\t", "\n\n\t\n", "\n  \t\n", "\r\n\t\r\n"}

	t.Run("read", func(t *testing.T) {
		for name, body := range bodies {
			for _, tail := range tails {
				t.Run(fmt.Sprintf("%s then %q", name, tail), func(t *testing.T) {
					assertReads(t, body+tail, "ConfigMap/a")
				})
			}
		}
		t.Run("two values", func(t *testing.T) {
			assertReads(t, jsonA+jsonB+"\t\n", "ConfigMap/a", "ConfigMap/b")
		})
	})

	t.Run("lost", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "a repeated kind, then a tab line", input: `{"apiVersion":"v1","kind":"A","kind":"B","metadata":{"name":"a"}}` + "\n\t\n"},
			{
				name:  "a List item that repeats a key, then a tab line",
				input: `{"apiVersion":"v1","kind":"List","items":[{"apiVersion":"v1","kind":"A","metadata":{"name":"a"},"metadata":{"name":"b"}}]}` + "\n\t\n",
			},
			{name: "a marker, a tab line, then an object", input: cmA + "...\n\t\n" + cmB},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, lostMessage)
			})
		}
	})
}

// Each `%` line of the quoted value could be where the document ends. Reading it
// again from each of them takes minutes; reading it once, about a second.
func TestParseYAML_ManyLinesLikeADocumentEnd(t *testing.T) {
	value := "data:\n  x: \"\n" + strings.Repeat("%line\n", 50_000) + "\"\n"

	tests := []struct {
		name  string
		input string
		lost  bool
	}{
		{name: "directive, then a key", input: cmA + value + "%YAML 1.2\nfoo: bar\n"},
		{name: "commented marker, then stray text", input: cmA + value + "... # e\n@x\n"},
		{name: "repeated kind, then stray text", input: cmA + "kind: Secret\n" + value + "... # e\n@x\n", lost: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() {
				_, _, err := parser.ParseYAML([]byte(tt.input))
				done <- err
			}()

			select {
			case err := <-done:
				if tt.lost {
					require.ErrorContains(t, err, lostMessage)
				} else {
					require.NoError(t, err)
				}
			case <-time.After(time.Minute):
				t.Fatal("the work grows with the square of the lines")
			}
		})
	}
}

func TestParseYAML_LostObjectCheckKeepsDecoderErrors(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "content on the separator line", input: cmA + "--- foo\n" + cmB, wantErr: "invalid Yaml document separator: only a comment may follow `---`"},
		{name: "first object does not parse", input: cmA + "---\nkind: [x\n", wantErr: "document 2: error converting YAML to JSON"},
		{name: "two JSON values, then YAML", input: jsonA + jsonB + cmA, wantErr: "document 3: invalid character"},
		{
			name:    "two JSON values, then pieces with a lost object",
			input:   jsonA + jsonB + "---\n" + cmA + cmB,
			wantErr: "document 3: invalid character",
		},
		{
			name:    "unrendered Helm template",
			input:   "{{ if .Values.enabled }}\n" + cmA + "{{ end }}\n",
			wantErr: "document 1: json: offset 2: invalid character looking for beginning of object key string",
		},
		{name: "scalar then more text", input: "\"404: Not Found\"\nfoo\n", wantErr: "document 1: expected a mapping"},
		{
			name:    "decode error before a lost object",
			input:   "kind: [x\n---\n" + cmA + cmB,
			wantErr: "document 1: error converting YAML to JSON",
		},
		{name: "scalar document", input: "just a string\n", wantErr: "document 1: expected a mapping"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := parser.ParseYAML([]byte(tt.input))
			require.ErrorContains(t, err, tt.wantErr)
			assert.NotContains(t, err.Error(), lostMessage)
		})
	}
}

func TestParseYAML_VersionDirective(t *testing.T) {
	const hint = "found incompatible YAML document: only YAML 1.1 is read; remove the `%YAML` directive"

	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "1.2 before the first document", input: "%YAML 1.2\n---\n" + cmA, wantErr: "document 1: error converting YAML to JSON: yaml: " + hint},
		{name: "1.2 before a later document", input: cmA + "---\n%YAML 1.2\n---\n" + cmB, wantErr: hint},
		{name: "1.1 with no separator after it", input: "%YAML 1.1\n" + cmA, wantErr: "document 1: error converting YAML to JSON"},
		{name: "1.1 at the end, with no document", input: cmA + "---\n%YAML 1.1\n", wantErr: "did not find expected <document start>"},
		{name: "1.1 with more than a comment", input: "%YAML 1.1 x\n---\n" + cmA, wantErr: "document 1: error converting YAML to JSON"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))
			require.ErrorContains(t, err, tt.wantErr)
			assert.Nil(t, objs)
		})
	}

	t.Run("lines stay where they are", func(t *testing.T) {
		objs, sources, err := parser.ParseYAML([]byte("%YAML 1.1\n---\n" + cmA))
		require.NoError(t, err)
		require.Len(t, objs, 1)
		assert.Equal(t, 3, sources[objs[0]].Line)
	})
}

func TestParseFiles_LostObject(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "two.yaml")
	require.NoError(t, os.WriteFile(path, []byte(cmA+"%YAML 1.1\n"+cmB), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "one.yaml"), []byte(cmA), 0o600))

	parse := map[string]func() ([]*unstructured.Unstructured, []parser.Skipped, parser.Sources, error){
		"folder": func() ([]*unstructured.Unstructured, []parser.Skipped, parser.Sources, error) {
			return parser.ParseDir(dir)
		},
		"file": func() ([]*unstructured.Unstructured, []parser.Skipped, parser.Sources, error) {
			return parser.ParseFile(path)
		},
	}

	for name, read := range parse {
		t.Run(name, func(t *testing.T) {
			objs, _, _, err := read()
			require.ErrorContains(t, err, lostMessage)
			require.ErrorContains(t, err, "two.yaml")
			assert.Nil(t, objs)
		})
	}
}

// Whatever stands before, between and after two objects, ParseYAML returns both
// of them or an error.
func TestParseYAML_SeparatorCombinations(t *testing.T) {
	forms := map[string]string{
		"block":          "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: %s}\n",
		"block metadata": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s\n",
		"indented":       "  apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: %s}\n",
		"JSON":           `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"%s"}}` + "\n",
		"flow":           "{apiVersion: v1, kind: ConfigMap, metadata: {name: %s}}\n",
		"CR":             "apiVersion: v1\rkind: ConfigMap\rmetadata: {name: %s}\r",
	}
	lines := []string{
		"---\n", "--- # c\n", "---\r\n", "---\t\n", " ---\n", "--- # c\r", "---\r# c\n", "--- # c\u2028",
		"...\n", "... # c\n", " ...\n", "...\r",
		"%YAML 1.1\n", "%YAML 1.2\n", "%YAML 2.0\n", "%TAG ! tag:x,2000:\n", "%FOO bar\n", "%\n",
		"# c\n", "  # c\n", "# c\r", "# c\u0085", "# c\u2028", "# c\u2029",
		"\n", "\t\n", "\t# c\n", "\f\n", "\u00a0\n", "\r", "\u2028", "\u0085", "\x00",
		"\ufeff", "\ufeff---\n",
		"%YAML 1.1", "%TAG ! ", "... ", "... \r",
		"@x\n", "\"x\"\n", "x: y\n", "- a\n", "}\n", ",\n", "&a\n", "!t\n", "? \n",
	}
	starts := []string{"", "---\n", "\ufeff", "# c\n", "# c\r", "%YAML 1.1\n---\n", "%YAML 1.2\n---\n", "...\n"}

	both := func(t *testing.T, input string) {
		t.Helper()
		objs, _, err := parser.ParseYAML([]byte(input))
		if err != nil {
			return
		}
		var names []string
		for _, o := range objs {
			names = append(names, o.GetName())
		}
		require.Equal(t, []string{"a", "b"}, names, "input %q", input)
	}

	for firstName, first := range forms {
		for secondName, second := range forms {
			t.Run(firstName+" then "+secondName, func(t *testing.T) {
				t.Parallel()
				a, b := fmt.Sprintf(first, "a"), fmt.Sprintf(second, "b")
				for _, line := range lines {
					for _, start := range starts {
						both(t, start+a+line+b)
					}
					for _, next := range lines {
						both(t, a+line+next+b)
						both(t, a+b+line+next)
					}
				}
			})
		}
	}
}
