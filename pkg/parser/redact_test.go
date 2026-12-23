package parser_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const (
	marker = "hunter2"
	// Not a plain word, so that it is hidden even where it becomes a kind.
	fuzzMarker = "hunter-2!x"

	// The second line folds into the kind above it.
	foldedKind = "kind: Secret\n  " + marker + "\n"
	// A list by its suffix, with a value folded into its kind.
	foldedList = "apiVersion: v1\nkind: SecretList\n  " + marker + "List\n"

	secretHead = "apiVersion: v1\nkind: Secret\nmetadata:\n  name: s\nstringData:\n"
	listHead   = "apiVersion: v1\nkind: List\nitems: "

	yamlError = "document 1: error converting YAML to JSON: "
	hidden    = "a problem that is not shown, as its text may quote the input"

	badMapKey    = "invalid map key: a mapping or a list cannot be a key; quote a value that starts with `{`, or render the template first"
	badScalarKey = "unsupported map key: a null or an integer above the int64 range cannot be a key"
)

// messages returns the text of err and of everything that it wraps.
func messages(err error) []string {
	var found []string
	for ; err != nil; err = errors.Unwrap(err) {
		found = append(found, fmt.Sprintf("%+v", err))
	}
	return found
}

func TestParseYAML_ErrorsQuoteNoValue(t *testing.T) {
	password := func(value string) string { return secretHead + "  password: " + value + "\n" }
	// Two JSON values make the decoder keep to JSON.
	thirdJSON := func(value string) string { return jsonA + jsonB + value }
	const jsonError = "document 3: "

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name: "a tab that indents a key", input: secretHead + "\tpassword: " + marker + "\n",
			want: yamlError + "yaml: line 6: found character that cannot start any token",
		},
		{
			name: "a tab after a value", input: password(marker) + "\tuser: a\n",
			want: yamlError + "yaml: line 7: found a tab character that violates indentation",
		},
		{
			name: "indented too far", input: password(marker) + "   user: a\n",
			want: yamlError + "yaml: line 7: mapping values are not allowed in this context",
		},
		{
			name: "indented too little", input: password(marker) + " user: a\n",
			want: yamlError + "yaml: line 6: did not find expected key",
		},
		{
			name: "unclosed double quote", input: password(`"` + marker),
			want: yamlError + "yaml: line 7: found unexpected end of stream",
		},
		{
			name: "unclosed single quote", input: password("'" + marker),
			want: yamlError + "yaml: line 7: found unexpected end of stream",
		},
		{
			name: "unclosed bracket", input: password("[" + marker),
			want: yamlError + "yaml: line 6: did not find expected ',' or ']'",
		},
		{
			name: "a line without a colon", input: password("a") + marker + "\n",
			want: yamlError + "yaml: line 8: could not find expected ':'",
		},
		{
			name: "unknown escape", input: password(`"\q` + marker + `"`),
			want: yamlError + "yaml: line 6: found unknown escape character",
		},
		{
			name: "reserved character", input: password("@" + marker),
			want: yamlError + "yaml: line 6: found character that cannot start any token",
		},
		{
			name: "undefined tag handle", input: password("!" + marker + "!x y"),
			want: yamlError + "yaml: line 5: found undefined tag handle",
		},
		{
			name: "control character", input: password(marker + "\x01"),
			want: yamlError + "yaml: control characters are not allowed",
		},
		{
			name: "value that starts with *", input: password("*" + marker),
			want: yamlError + "yaml: unknown anchor; quote a value that starts with `*`",
		},
		{
			name: "anchor inside itself", input: password("&" + marker + " [*" + marker + "]"),
			want: yamlError + "yaml: an anchor's value contains itself",
		},
		{
			name: "value tagged as an integer", input: password("!!int " + marker),
			want: yamlError + "yaml: cannot decode a value as its tag asks; quote a value that starts with `!`",
		},
		{
			name: "value tagged as a date", input: password("!!timestamp " + marker),
			want: yamlError + "yaml: cannot decode a value as its tag asks; quote a value that starts with `!`",
		},
		{
			name: "invalid base64", input: password("!!binary " + marker + "!"),
			want: yamlError + "yaml: !!binary value contains invalid base64 data",
		},
		{
			name: "a mapping as a key", input: secretHead + "  ? {" + marker + ": 1}\n  : x\n",
			want: yamlError + "yaml: " + badMapKey,
		},
		{
			name: "a list as a key", input: secretHead + "  ? [" + marker + "]\n  : x\n",
			want: yamlError + "yaml: " + badMapKey,
		},
		{
			name: "an unquoted template", input: password("{{ .Values." + marker + " }}"),
			want: yamlError + "yaml: " + badMapKey,
		},
		{
			name: "a null key", input: secretHead + "  ~: " + marker + "\n",
			want: yamlError + badScalarKey,
		},
		{
			name: "a key above the int64 range", input: secretHead + "  9999999999999999999: " + marker + "\n",
			want: yamlError + badScalarKey,
		},
		{
			name: "a number that JSON cannot hold", input: password(marker) + "  x: .nan\n",
			want: yamlError + "json: .nan and .inf cannot be written as JSON",
		},
		{
			name: "content on the separator line", input: password("a") + "--- !!str " + marker + "\n",
			want: "document 1: invalid Yaml document separator: only a comment may follow `---`",
		},
		{
			name: "JSON with an unquoted value", input: thirdJSON(`{"a": "x" ` + marker + "}"),
			want: jsonError + "invalid character after object key:value pair",
		},
		{
			name: "JSON value with a word for a value", input: thirdJSON(`{"a": ` + marker + "}"),
			want: jsonError + "invalid character looking for beginning of value",
		},
		{
			name: "JSON with an unquoted key", input: thirdJSON("{" + marker + ": 1}"),
			want: jsonError + "invalid character looking for beginning of object key string",
		},
		{
			name: "JSON with a missing colon", input: thirdJSON(`{"a" "` + marker + `"}`),
			want: jsonError + "invalid character after object key",
		},
		{
			name: "JSON array with a missing comma", input: thirdJSON(`{"a": [1 "` + marker + `"]}`),
			want: jsonError + "invalid character after array element",
		},
		{
			name: "JSON with a tab in a string", input: thirdJSON("{\"a\": \"" + marker + "\t\"}"),
			want: jsonError + "invalid character in string",
		},
		{
			name: "JSON with a bad number", input: thirdJSON(`{"a": 1.` + marker + "}"),
			want: jsonError + "invalid character in numeric literal",
		},
		{
			name: "JSON with a misspelled literal", input: thirdJSON(`{"a": tru` + marker + "}"),
			want: jsonError + "invalid character",
		},
		{
			name: "JSON with a bad escape", input: thirdJSON(`{"a": "\uzz` + marker + `"}`),
			want: jsonError + "invalid escape sequence in string",
		},
		{
			name: "JSON number out of range", input: thirdJSON(`{"a": 271828e999999}`),
			want: jsonError + "json: a number is out of range",
		},
		{
			name: "JSON cut short", input: thirdJSON(`{"a": "` + marker),
			want: jsonError + "unexpected EOF",
		},
		{
			name: "JSON error with an offset", input: "{" + marker + ": [\n",
			want: "document 1: json: offset 2: invalid character looking for beginning of object key string",
		},
		{
			name: "List items that are a value", input: listHead + marker + "\n",
			want: "document 1: List items: expected a list, got a single value",
		},
		{
			name: "List items that are a mapping", input: listHead + "{password: " + marker + "}\n",
			want: "document 1: List items: expected a list, got a mapping",
		},
		{
			name:  "folded kind on a List item",
			input: listHead + "\n- apiVersion: v1\n  kind: Secret\n    " + marker + "\n",
			want:  "document 1: List item 1: the object is missing metadata.name",
		},
		{
			name:  "folded kind on a List item without apiVersion",
			input: listHead + "\n- kind: Secret\n    " + marker + "\n",
			want:  "document 1: List item 1: the object is missing apiVersion",
		},
		{
			name: "folded kind on a List", input: foldedList + "items: [{}]\n",
			want: "document 1: list item 1: the object is missing metadata.name",
		},
		{
			name: "folded kind on a List whose items are a value", input: foldedList + "items: a\n",
			want: "document 1: list items: expected a list, got a single value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := parser.ParseYAML([]byte(tt.input))
			require.EqualError(t, err, tt.want)

			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"a.yaml": tt.input})
			_, skipped, _, dirErr := parser.ParseDir(dir)
			require.ErrorContains(t, dirErr, filepath.Join(dir, "a.yaml")+": "+tt.want)
			assert.Empty(t, skipped)

			for _, message := range append(messages(err), messages(dirErr)...) {
				assert.NotContains(t, message, marker)
				assert.NotContains(t, message, "271828")
				assert.NotContains(t, message, hidden)
			}
		})
	}
}

func TestParseDir_SkipReasonsQuoteNoValue(t *testing.T) {
	tests := []struct {
		name    string
		content string
		reason  string
	}{
		{name: "a single value", content: marker + "\n", reason: "document 1: expected a mapping, got a single value"},
		{name: "a list", content: "- " + marker + "\n", reason: "document 1: expected a mapping, got a list"},
		{name: "values without a kind", content: "password: " + marker + "\n", reason: "document 1: missing kind"},
		{
			name: "folded kind without a name", content: "apiVersion: v1\n" + foldedKind,
			reason: "document 1: the object is missing metadata.name",
		},
		{
			name: "folded kind without apiVersion", content: foldedKind,
			reason: "document 1: the object is missing apiVersion",
		},
		{
			name: "a value for metadata", content: "apiVersion: v1\nkind: Secret\nmetadata: " + marker + "\n",
			reason: "document 1: Secret is missing metadata.name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"a.yaml": tt.content})

			_, skipped, _, err := parser.ParseDir(dir)
			_, _, parseErr := parser.ParseYAML([]byte(tt.content))

			require.EqualError(t, parseErr, tt.reason)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), marker)
			assert.Equal(t, under(dir, parser.Skipped{Path: "a.yaml", Reason: tt.reason}), skipped)
		})
	}
}

func TestParseDir_HintStaysOnARedactedError(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.yaml": secretHead + "  a: {{ .Values.a }}\n  password: *" + marker + "\n"})

	_, _, _, err := parser.ParseDir(dir)

	assert.EqualError(t, err, filepath.Join(dir, "a.yaml")+": "+yamlError+
		"yaml: unknown anchor; quote a value that starts with `*`"+helmHint)
}

// The library's error quotes the input, so it must not be reachable.
func TestParseYAML_DecoderErrorIsNotWrapped(t *testing.T) {
	_, _, err := parser.ParseYAML([]byte("kind: [\n"))

	var syntax yaml.YAMLSyntaxError
	require.Error(t, err)
	assert.NotErrorAs(t, err, &syntax)
}

func FuzzParseYAML_ErrorsQuoteNoValue(f *testing.F) {
	for _, before := range []string{"", "*", "&", "!", "!!int ", "!!binary ", "\"", "'", "[", "{", "? ", "- ", "\t", "|", "%", "\n"} {
		f.Add(before, "")
		f.Add("", before)
	}
	f.Add("a\n---\nkind: ", "")
	f.Add("a\n---\napiVersion: v1\nkind: Secret\n  ", "")
	f.Fuzz(func(t *testing.T, before, after string) {
		_, _, err := parser.ParseYAML([]byte(secretHead + "  password: " + before + fuzzMarker + after + "\n"))

		for _, message := range messages(err) {
			assert.NotContains(t, message, fuzzMarker)
		}
	})
}
