package parser_test

import (
	"strings"
	"testing"
	"time"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cmA = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
	cmB = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n"

	jsonA = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}` + "\n"
	jsonB = `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"b"}}` + "\n"

	flowA = "{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n"
	flowB = "{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}\n"

	lostMessage = "content would be dropped: missing `---` between objects, or repeated `kind` or `metadata` key"

	indentedTwice = "  apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n  apiVersion: v1\n  kind: ConfigMap\n"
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
		{name: "merge key that brings in another kind", input: cmA + "<<: {kind: Secret}\n", want: []string{"a"}},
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
		// One object: nothing of it is dropped with the text that follows.
		{name: "one object, commented marker, then stray text", input: cmA + "... # e\n@x\n", want: []string{"a"}},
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
