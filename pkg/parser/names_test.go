package parser_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	configMapHead = "apiVersion: v1\nkind: ConfigMap\nmetadata: "
	notString     = " that is not a string; quote it"
)

func TestParseYAML_NameThatIsNotAString(t *testing.T) {
	configMapError := func(field string) string {
		return "document 1: ConfigMap has a metadata." + field + notString
	}

	tests := []struct {
		name     string
		metadata string
		field    string
	}{
		{name: "namespace y, a boolean", metadata: "{name: a, namespace: y}", field: "namespace"},
		{name: "namespace off", metadata: "{name: a, namespace: off}", field: "namespace"},
		{name: "namespace number", metadata: "{name: a, namespace: 271828}", field: "namespace"},
		{name: "namespace list", metadata: "{name: a, namespace: [hunter2]}", field: "namespace"},
		{name: "namespace mapping", metadata: "{name: a, namespace: {hunter2: 1}}", field: "namespace"},
		{name: "name number", metadata: "{name: 271828}", field: "name"},
		{name: "name zero", metadata: "{name: 0}", field: "name"},
		{name: "name float", metadata: "{name: 2.71828}", field: "name"},
		{name: "name boolean", metadata: "{name: false}", field: "name"},
		{name: "name list", metadata: "{name: [hunter2]}", field: "name"},
		{name: "name mapping", metadata: "{name: {hunter2: 1}}", field: "name"},
		{name: "name number beside a generateName", metadata: "{name: 271828, generateName: a-}", field: "name"},
		{name: "generateName number", metadata: "{generateName: 271828}", field: "generateName"},
		{name: "generateName boolean beside a name", metadata: "{name: a, generateName: true}", field: "generateName"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(configMapHead + tt.metadata + "\n"))

			require.EqualError(t, err, configMapError(tt.field))
			assert.Nil(t, objs)
			for _, message := range messages(err) {
				assert.NotContains(t, message, "hunter2")
				assert.NotContains(t, message, "271828")
			}
		})
	}
}

func TestParseYAML_NameThatIsNotAString_Where(t *testing.T) {
	const (
		bad  = "{name: a, namespace: y}"
		good = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: ok}\n"
		item = "- {apiVersion: v1, kind: ConfigMap, metadata: " + bad + "}\n"
		want = "ConfigMap has a metadata.namespace" + notString
	)

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "a second document", input: good + "---\n" + configMapHead + bad + "\n", want: "document 2: " + want},
		{
			name:  "JSON",
			input: `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a","namespace":true}}`,
			want:  "document 1: " + want,
		},
		{name: "a List item", input: listHead + "\n" + item, want: "document 1: List item 1: " + want},
		{
			name:  "a typed List item",
			input: "apiVersion: v1\nkind: ConfigMapList\nitems:\n- metadata: " + bad + "\n",
			want:  "document 1: ConfigMapList item 1: " + want,
		},
		{
			name:  "a custom kind that ends in List",
			input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: 271828}\n",
			want:  "document 1: AllowList has a metadata.name" + notString,
		},
		{
			name:  "a custom kind that ends in List, with a generateName",
			input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {generateName: true}\n",
			want:  "document 1: AllowList has a metadata.generateName" + notString,
		},
		{
			name:  "a kind that is not to be quoted",
			input: "apiVersion: v1\n" + foldedKind + "metadata: {name: 271828}\n",
			want:  "document 1: the object has a metadata.name" + notString,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := parser.ParseYAML([]byte(tt.input))

			require.EqualError(t, err, tt.want)
			assert.NotContains(t, err.Error(), marker)
			assert.NotContains(t, err.Error(), "271828")
		})
	}
}

// What the API server takes, or what was accepted before, is still accepted.
func TestParseYAML_NameAccepted(t *testing.T) {
	object := func(metadata string) string { return configMapHead + metadata + "\n" }

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "quoted boolean word", input: object(`{name: "y", namespace: "true"}`), want: "true/y"},
		{name: "quoted number", input: object(`{name: "123", namespace: "456"}`), want: "456/123"},
		{name: "a date is a string", input: object("{name: 2024-01-01}"), want: "/2024-01-01"},
		{name: "no namespace", input: object("{name: a}"), want: "/a"},
		{name: "null namespace", input: object("{name: a, namespace: null}"), want: "/a"},
		{name: "empty namespace value", input: object("\n  name: a\n  namespace:"), want: "/a"},
		{name: "empty namespace string", input: object(`{name: a, namespace: ""}`), want: "/a"},
		{name: "null name beside a generateName", input: object("{name: ~, generateName: g-}"), want: "/g-*"},
		{name: "null generateName beside a name", input: object("{name: a, generateName: ~}"), want: "/a"},
		{
			name:  "the metadata of a List is not an object's",
			input: listHead + "\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\nmetadata: {name: 1, namespace: y}\n",
			want:  "/a",
		},
		{
			name: "the namespace of a typed List is not read",
			input: "apiVersion: v1\nkind: ConfigMapList\nmetadata: {namespace: y}\n" +
				"items:\n- metadata: {name: a}\n",
			want: "/a",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))

			require.NoError(t, err)
			require.Len(t, objs, 1)
			assert.Equal(t, tt.want, fmt.Sprintf("%s/%s", objs[0].GetNamespace(), objs[0].GetName()))
		})
	}
}

// metadata that is no mapping holds no name, and keeps the message for that.
func TestParseYAML_MetadataThatIsNotAMapping(t *testing.T) {
	for _, metadata := range []string{"1", "[a]", "true", "~"} {
		t.Run(metadata, func(t *testing.T) {
			_, _, err := parser.ParseYAML([]byte(configMapHead + metadata + "\n"))

			assert.EqualError(t, err, "document 1: ConfigMap is missing metadata.name")
		})
	}
}

// A folder treats it as it does a missing name: a document is skipped with the
// reason, and a List item fails.
func TestParseDir_NameThatIsNotAString(t *testing.T) {
	t.Run("a document is skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"a.yaml": configMap("ok") + "---\n" + configMapHead + "{name: a, namespace: y}\n",
		})

		objs, skipped, _, err := parser.ParseDir(dir)

		require.NoError(t, err)
		assert.Equal(t, []string{"ok"}, objectNames(objs))
		assert.Equal(t, under(dir, parser.Skipped{
			Path: "a.yaml", Reason: "document 2: ConfigMap has a metadata.namespace" + notString,
		}), skipped)
	})

	t.Run("a List item fails", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"a.yaml": listHead + "\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: 271828}}\n",
		})

		objs, skipped, _, err := parser.ParseDir(dir)

		require.EqualError(t, err, filepath.Join(dir, "a.yaml")+
			": document 1: List item 1: ConfigMap has a metadata.name"+notString)
		assert.Nil(t, objs)
		assert.Empty(t, skipped)
	})
}
