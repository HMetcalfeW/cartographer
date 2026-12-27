package parser_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type kindName struct {
	kind string
	name string
}

func TestParseYAML(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []kindName
	}{
		{
			name:  "empty input",
			input: "",
			want:  nil,
		},
		{
			name: "multi-document",
			input: `
apiVersion: v1
kind: Pod
metadata:
  name: test-pod
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: test-deployment
`,
			want: []kindName{{"Pod", "test-pod"}, {"Deployment", "test-deployment"}},
		},
		{
			name: "empty documents skipped",
			input: `---
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: only-one
---
---
`,
			want: []kindName{{"ConfigMap", "only-one"}},
		},
		{
			name: "comment-only and Helm source documents skipped",
			input: `# Source: chart/templates/empty.yaml
---
# Source: chart/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: cm
---
# just a comment
---
{}
`,
			want: []kindName{{"ConfigMap", "cm"}},
		},
		{
			name: "YAML List flattened",
			input: `apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: Pod
    metadata:
      name: a
  - apiVersion: v1
    kind: Service
    metadata:
      name: b
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: c
`,
			want: []kindName{{"Pod", "a"}, {"Service", "b"}, {"ConfigMap", "c"}},
		},
		{
			name: "JSON List flattened",
			input: `{
  "apiVersion": "v1",
  "kind": "List",
  "items": [
    {"apiVersion": "v1", "kind": "Pod", "metadata": {"name": "a"}},
    {"apiVersion": "apps/v1", "kind": "Deployment", "metadata": {"name": "b"}}
  ]
}`,
			want: []kindName{{"Pod", "a"}, {"Deployment", "b"}},
		},
		{
			name: "typed list kind flattened",
			input: `apiVersion: v1
kind: PodList
items:
  - apiVersion: v1
    kind: Pod
    metadata:
      name: a
`,
			want: []kindName{{"Pod", "a"}},
		},
		{
			name: "empty List yields nothing",
			input: `apiVersion: v1
kind: List
items: []
`,
			want: nil,
		},
		{
			name: "List with null items yields nothing",
			input: `apiVersion: v1
kind: List
items:
`,
			want: nil,
		},
		{
			name: "List with missing items yields nothing",
			input: `apiVersion: v1
kind: List
metadata:
  resourceVersion: ""
`,
			want: nil,
		},
		{
			name: "custom List kind without items yields nothing",
			input: `apiVersion: example.com/v1
kind: FooList
`,
			want: nil,
		},
		{
			name: "named custom kind ending in List without items is kept",
			input: `apiVersion: example.com/v1
kind: WhiteList
metadata:
  name: allowed
`,
			want: []kindName{{"WhiteList", "allowed"}},
		},
		{
			name: "nested List flattened",
			input: `apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: List
    items:
      - apiVersion: v1
        kind: Pod
        metadata:
          name: inner
  - apiVersion: v1
    kind: ConfigMap
    metadata:
      name: outer
`,
			want: []kindName{{"Pod", "inner"}, {"ConfigMap", "outer"}},
		},
		{
			name: "non-List kind with top-level items is not flattened",
			input: `apiVersion: v1
kind: ConfigMap
metadata:
  name: cm
items:
  - apiVersion: v1
    kind: Pod
    metadata:
      name: a
`,
			want: []kindName{{"ConfigMap", "cm"}},
		},
		{
			name: "generateName object kept",
			input: `apiVersion: batch/v1
kind: Job
metadata:
  generateName: run-
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: cm
`,
			want: []kindName{{"Job", "run-*"}, {"ConfigMap", "cm"}},
		},
		{
			name: "generateName item in List kept",
			input: `apiVersion: v1
kind: List
items:
  - apiVersion: batch/v1
    kind: Job
    metadata:
      generateName: run-
  - apiVersion: v1
    kind: Pod
    metadata:
      name: a
`,
			want: []kindName{{"Job", "run-*"}, {"Pod", "a"}},
		},
		{
			name: "name wins over generateName",
			input: `apiVersion: batch/v1
kind: Job
metadata:
  name: run-1
  generateName: run-
`,
			want: []kindName{{"Job", "run-1"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))
			require.NoError(t, err)

			var got []kindName
			for _, o := range objs {
				got = append(got, kindName{o.GetKind(), o.GetName()})
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseYAML_Errors(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr []string
	}{
		{
			name: "broken second document",
			input: `apiVersion: v1
kind: Pod
metadata:
  name: ok
---
apiVersion: v1
kind: Pod
metadata:
  name: [unclosed
`,
			wantErr: []string{"document 2"},
		},
		{
			name:    "garbage input",
			input:   "{{{ not: valid: yaml: [",
			wantErr: []string{"document 1"},
		},
		{
			name:    "scalar document",
			input:   "just a string\n",
			wantErr: []string{"document 1: expected a mapping, got a single value"},
		},
		{
			name:    "sequence document",
			input:   "- a\n- b\n",
			wantErr: []string{"document 1: expected a mapping, got a list"},
		},
		{
			name: "missing kind",
			input: `apiVersion: v1
metadata:
  name: x
`,
			wantErr: []string{"document 1", "missing kind"},
		},
		{
			name: "missing apiVersion",
			input: `kind: Pod
metadata:
  name: x
`,
			wantErr: []string{"document 1", "Pod", "missing apiVersion"},
		},
		{
			name: "missing name",
			input: `apiVersion: v1
kind: ConfigMap
metadata:
  labels:
    a: b
`,
			wantErr: []string{"document 1", "ConfigMap", "missing metadata.name"},
		},
		{
			name: "missing name reports document index",
			input: `apiVersion: v1
kind: ConfigMap
metadata:
  name: ok
---
apiVersion: v1
kind: Secret
`,
			wantErr: []string{"document 2", "Secret", "missing metadata.name"},
		},
		{
			name: "invalid List item",
			input: `apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: Pod
    metadata:
      name: a
  - apiVersion: v1
    kind: Service
`,
			wantErr: []string{"document 1", "item 2", "Service", "missing metadata.name"},
		},
		{
			name: "scalar List item",
			input: `apiVersion: v1
kind: List
items:
  - nope
`,
			wantErr: []string{"document 1: List item 1: expected a mapping, got a single value"},
		},
		{
			name: "sequence List item",
			input: `apiVersion: v1
kind: List
items:
  - [a, b]
`,
			wantErr: []string{"document 1: List item 1: expected a mapping, got a list"},
		},
		{
			name:    "invalid JSON",
			input:   `{"apiVersion": "v1", "kind": "Pod", "metadata": {"name": `,
			wantErr: []string{"document 1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))
			require.Error(t, err)
			assert.Nil(t, objs)
			for _, want := range tt.wantErr {
				assert.ErrorContains(t, err, want)
			}
		})
	}
}

func TestParseYAML_ListWithoutItems(t *testing.T) {
	const (
		cm       = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm}\n---\n"
		noItems  = "List has no `items`, so what it holds would be dropped"
		listHead = "apiVersion: v1\nkind: List\nitems:\n"
	)

	t.Run("empty", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "List with nothing else", input: "apiVersion: v1\nkind: List\n"},
			{name: "typed list with nothing else", input: "apiVersion: v1\nkind: PodList\n"},
			{name: "custom kind with empty metadata and nothing else", input: "apiVersion: example.com/v1\nkind: IPAllowList\nmetadata: {}\n"},
			{name: "API response with empty items", input: `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"7"},"items":[]}`},
			{name: "API response with null items", input: `{"apiVersion":"v1","kind":"PodList","metadata":{"resourceVersion":"7"},"items":null}`},
			{name: "YAML items that are null", input: "apiVersion: v1\nkind: List\nmetadata: {resourceVersion: \"7\"}\nitems: null\n"},
			{name: "empty items next to another field", input: "apiVersion: v1\nkind: PodList\nitems: []\nstatus: {}\n"},
			{name: "empty List in a List", input: listHead + "- {apiVersion: v1, kind: List}\n- {apiVersion: v1, kind: PodList, items: []}\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				objs, _, err := parser.ParseYAML([]byte(cm + tt.input))
				require.NoError(t, err)
				require.Len(t, objs, 1)
				assert.Equal(t, "cm", objs[0].GetName())
			})
		}
	})

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{
				name:    "custom kind with a spec",
				input:   "apiVersion: example.com/v1\nkind: IPAllowList\nmetadata: {}\nspec: {sourceRange: [10.0.0.0/8]}\n",
				wantErr: "document 2: IPAllowList is missing metadata.name and has no `items`",
			},
			{
				name:    "typed list with a misspelled items",
				input:   "apiVersion: v1\nkind: PodList\nitem:\n- metadata: {name: a}\n",
				wantErr: "document 2: PodList is missing metadata.name and has no `items`",
			},
			{
				name:    "List with a misspelled items",
				input:   "apiVersion: v1\nkind: List\nitem:\n- {apiVersion: v1, kind: Pod, metadata: {name: a}}\n",
				wantErr: "document 2: " + noItems,
			},
			{
				name:    "named List with a misspelled items",
				input:   "apiVersion: v1\nkind: List\nmetadata: {name: x}\nItems: []\n",
				wantErr: "document 2: " + noItems,
			},
			{
				name:    "List in a List",
				input:   listHead + "- apiVersion: v1\n  kind: List\n  item:\n  - {apiVersion: v1, kind: Pod, metadata: {name: a}}\n",
				wantErr: "document 2: List item 1: " + noItems,
			},
			{
				name:    "typed list in a List",
				input:   listHead + "- apiVersion: v1\n  kind: PodList\n  item:\n  - metadata: {name: a}\n",
				wantErr: "document 2: List item 1: PodList is missing metadata.name and has no `items`",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				objs, _, err := parser.ParseYAML([]byte(cm + tt.input))
				require.EqualError(t, err, tt.wantErr)
				assert.Nil(t, objs)
			})
		}
	})

	t.Run("in a file", func(t *testing.T) {
		write := func(t *testing.T, content string) string {
			t.Helper()
			path := filepath.Join(t.TempDir(), "list.yaml")
			require.NoError(t, os.WriteFile(path, []byte(cm+content), 0o600))
			return path
		}

		path := write(t, "apiVersion: v1\nkind: PodList\nitem: []\n")
		objs, skipped, _, err := parser.ParseFile(path)
		require.NoError(t, err)
		require.Len(t, objs, 1)
		assert.Equal(t, []parser.Skipped{{Path: path, Reason: "document 2: PodList is missing metadata.name and has no `items`"}}, skipped)

		path = write(t, "apiVersion: v1\nkind: List\nitem: []\n")
		_, _, _, err = parser.ParseFile(path)
		require.ErrorContains(t, err, noItems)
	})
}

func TestParseYAML_ListEntriesOutsideItems(t *testing.T) {
	const (
		head    = "apiVersion: v1\nkind: List\n"
		pod     = "{apiVersion: v1, kind: Pod, metadata: {name: a}}"
		outside = "has entries outside `items`, which would be dropped"
	)

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "empty items and a misspelled one", input: head + "items: []\nitem: [" + pod + "]\n", wantErr: "List " + outside},
			{name: "items and a misspelled one", input: head + "items: [" + pod + "]\nitem: [" + pod + "]\n", wantErr: "List " + outside},
			{name: "a mapping beside items", input: head + "items: []\nitem: " + pod + "\n", wantErr: "List " + outside},
			{name: "typed list", input: "apiVersion: v1\nkind: PodList\nitems: []\nItems: [" + pod + "]\n", wantErr: "PodList " + outside},
			{name: "items indented under metadata", input: head + "metadata:\n  resourceVersion: \"\"\n  items:\n  - " + pod + "\n", wantErr: "List " + outside},
			{name: "items indented under metadata of a typed list", input: "apiVersion: v1\nkind: PodList\nmetadata:\n  items:\n  - " + pod + "\n", wantErr: "PodList " + outside},
			{name: "items under metadata and at the top", input: head + "metadata:\n  items:\n  - " + pod + "\nitems: []\n", wantErr: "List " + outside},
			{name: "metadata that is a list", input: head + "metadata:\n- " + pod + "\nitems: []\n", wantErr: "List " + outside},
			{name: "list in a list", input: head + "items:\n- {apiVersion: v1, kind: List, items: [], item: [" + pod + "]}\n", wantErr: "List item 1: List " + outside},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				objs, _, err := parser.ParseYAML([]byte(tt.input))
				require.EqualError(t, err, "document 1: "+tt.wantErr)
				assert.Nil(t, objs)
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			extra string
		}{
			{name: "empty mapping and list", extra: "status: {}\nitem: []\n"},
			{name: "scalars", extra: "total: 1\nnote: x\nmore: null\n"},
			{name: "labels and annotations", extra: "metadata: {resourceVersion: \"7\", labels: {a: b}, annotations: {c: d}}\n"},
			{name: "empty list in metadata", extra: "metadata: {items: []}\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				objs, _, err := parser.ParseYAML([]byte(head + tt.extra + "items: [" + pod + "]\n"))
				require.NoError(t, err)
				require.Len(t, objs, 1)
				assert.Equal(t, "a", objs[0].GetName())
			})
		}
	})
}

func TestParseYAML_TypedList(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  [][3]string
	}{
		{
			name: "items take kind and apiVersion from the list",
			input: `apiVersion: apps/v1
kind: DeploymentList
items:
  - metadata: {name: a}
  - kind: null
    apiVersion: null
    metadata: {name: b}
`,
			want: [][3]string{{"apps/v1", "Deployment", "a"}, {"apps/v1", "Deployment", "b"}},
		},
		{
			name:  "JSON list",
			input: `{"apiVersion":"v1","kind":"SecretList","items":[{"metadata":{"name":"s"}}]}`,
			want:  [][3]string{{"v1", "Secret", "s"}},
		},
		{
			name: "item values win over the list",
			input: `apiVersion: apps/v1
kind: DeploymentList
items:
  - kind: StatefulSet
    metadata: {name: a}
  - apiVersion: apps/v1beta2
    metadata: {name: b}
`,
			want: [][3]string{{"apps/v1", "StatefulSet", "a"}, {"apps/v1beta2", "Deployment", "b"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))
			require.NoError(t, err)

			var got [][3]string
			for _, o := range objs {
				got = append(got, [3]string{o.GetAPIVersion(), o.GetKind(), o.GetName()})
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseYAML_NamedList(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []kindName
	}{
		{
			name: "named custom kind keeps its items unread",
			input: `apiVersion: example.com/v1
kind: WhiteList
metadata: {name: allowed}
items: [nope, {name: x}]
`,
			want: []kindName{{"WhiteList", "allowed"}},
		},
		{
			name: "custom kind with only a generateName is kept",
			input: `apiVersion: example.com/v1
kind: WhiteList
metadata: {generateName: w-}
spec: {a: 1}
`,
			want: []kindName{{"WhiteList", "w-*"}},
		},
		{
			name: "named typed list is flattened",
			input: `apiVersion: apps/v1
kind: DeploymentList
metadata: {name: d}
items: [{metadata: {name: a}}]
`,
			want: []kindName{{"Deployment", "a"}},
		},
		{
			name: "typed list with list metadata is flattened",
			input: `apiVersion: apps/v1
kind: DeploymentList
metadata: {resourceVersion: "1"}
items: [{metadata: {name: a}}]
`,
			want: []kindName{{"Deployment", "a"}},
		},
		{
			name: "named plain List is still a list",
			input: `apiVersion: v1
kind: List
metadata: {name: x}
items: [{apiVersion: v1, kind: Pod, metadata: {name: a}}]
`,
			want: []kindName{{"Pod", "a"}},
		},
		{
			name: "named plain List without items is empty",
			input: `apiVersion: v1
kind: List
metadata: {name: x}
`,
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.input))
			require.NoError(t, err)

			var got []kindName
			for _, o := range objs {
				got = append(got, kindName{o.GetKind(), o.GetName()})
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseYAML_PlainListItemsMustNameTheirKind(t *testing.T) {
	tests := []struct {
		name    string
		item    string
		wantErr string
	}{
		{name: "no kind", item: "{apiVersion: v1, metadata: {name: a}}", wantErr: "List item 1: missing kind"},
		{name: "no apiVersion", item: "{kind: Pod, metadata: {name: a}}", wantErr: "List item 1: Pod is missing apiVersion"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := parser.ParseYAML([]byte("apiVersion: v1\nkind: List\nitems:\n  - " + tt.item + "\n"))
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}
