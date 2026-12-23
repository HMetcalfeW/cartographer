package parser_test

import (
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
			name: "named typed list is one object",
			input: `apiVersion: apps/v1
kind: DeploymentList
metadata: {name: d}
items: [{metadata: {name: a}}]
`,
			want: []kindName{{"DeploymentList", "d"}},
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
