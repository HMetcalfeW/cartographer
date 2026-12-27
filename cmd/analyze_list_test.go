package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A list that was given a name still holds its objects, and one that holds them
// under its metadata is refused.
func TestAnalyzeCommand_NamedList(t *testing.T) {
	const manifest = `
apiVersion: apps/v1
kind: DeploymentList
metadata: {name: all}
items:
- metadata: {name: web}
  spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
---
apiVersion: v1
kind: Secret
metadata: {name: creds}
`
	want := resources{present: []string{"Deployment/web", "Secret/creds"}, absent: []string{"DeploymentList"}}

	assertEveryFormat(t, manifest, want, want)
}

func TestAnalyzeCommand_ResourceList(t *testing.T) {
	const manifest = `
apiVersion: config.kubernetes.io/v1
kind: ResourceList
functionConfig: {apiVersion: v1, kind: ConfigMap, metadata: {name: fn}}
results: [{message: ok}]
items:
- apiVersion: apps/v1
  kind: Deployment
  metadata: {name: web}
  spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
- {apiVersion: v1, kind: Secret, metadata: {name: creds}}
`
	want := resources{present: []string{"Deployment/web", "Secret/creds"}, absent: []string{"ConfigMap/fn"}}

	assertEveryFormat(t, manifest, want, want)
}

// A custom resource of the kind List is not a list of Kubernetes.
func TestAnalyzeCommand_CustomKindList(t *testing.T) {
	const manifest = `
apiVersion: list.cloudflare.crossplane.io/v1alpha1
kind: List
metadata: {name: blocked, ownerReferences: [{apiVersion: v1, kind: Secret, name: creds}]}
spec: {forProvider: {kind: ip}}
---
apiVersion: v1
kind: Secret
metadata: {name: creds}
`
	ids := resources{present: []string{"List.list.cloudflare.crossplane.io/blocked", "Secret/creds"}}
	drawn := resources{present: []string{"blocked", "Secret/creds"}}

	assertEveryFormat(t, manifest, ids, drawn)

	sources := map[string]string{
		"file":   writeTestInput(t, manifest),
		"folder": writeDir(t, map[string]string{"a.yaml": manifest}),
		"stdin":  "-",
	}
	for source, path := range sources {
		t.Run(source, func(t *testing.T) {
			code, stdout, stderr := run(t, manifest, "analyze", path, "-o", "json")

			assert.Equal(t, exitOK, code, stderr)
			assertNamed(t, []byte(stdout), ids)
		})
	}
}

// The entries of a custom resource may be shaped like objects without being any.
func TestAnalyzeCommand_CustomListEntriesWithoutNames(t *testing.T) {
	const manifest = `
apiVersion: example.com/v1
kind: AllowList
metadata: {name: allowed, ownerReferences: [{apiVersion: v1, kind: Secret, name: creds}]}
items: [{apiVersion: apps/v1, kind: Deployment}]
---
apiVersion: policy.example.k8s.io/v1
kind: DenyList
metadata: {name: denied, ownerReferences: [{apiVersion: v1, kind: Secret, name: creds}]}
rules: [{apiVersion: apps/v1, kind: Deployment}]
---
apiVersion: v1
kind: Secret
metadata: {name: creds}
`
	ids := resources{present: []string{"AllowList.example.com/allowed", "DenyList/denied", "Secret/creds"}}
	drawn := resources{present: []string{"allowed", "denied", "Secret/creds"}}

	assertEveryFormat(t, manifest, ids, drawn)

	sources := map[string]string{
		"file":   writeTestInput(t, manifest),
		"folder": writeDir(t, map[string]string{"a.yaml": manifest}),
		"stdin":  "-",
	}
	for source, path := range sources {
		t.Run(source, func(t *testing.T) {
			code, stdout, stderr := run(t, manifest, "analyze", path, "-o", "json")

			assert.Equal(t, exitOK, code, stderr)
			assertNamed(t, []byte(stdout), ids)
		})
	}
}

// A line that holds only a tab may follow JSON.
func TestAnalyzeCommand_JSONThenBlankLines(t *testing.T) {
	const manifest = `{"apiVersion":"v1","kind":"List","items":[
  {"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web"},
   "spec":{"template":{"spec":{"containers":[{"name":"c","envFrom":[{"secretRef":{"name":"creds"}}]}]}}}},
  {"apiVersion":"v1","kind":"Secret","metadata":{"name":"creds"}}
]}` + "\n\t\n"
	want := resources{present: []string{"Deployment/web", "Secret/creds"}}

	sources := map[string]string{
		"file":   writeTestInput(t, manifest),
		"folder": writeDir(t, map[string]string{"a.json": manifest}),
		"stdin":  "-",
	}
	for source, path := range sources {
		t.Run(source, func(t *testing.T) {
			code, stdout, stderr := run(t, manifest, "analyze", path, "-o", "json")

			assert.Equal(t, exitOK, code, stderr)
			assertNamed(t, []byte(stdout), want)
		})
	}
}

func TestAnalyzeCommand_ObjectThatWouldBeLost(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "indented under metadata",
			input: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n  apiVersion: v1\n  kind: Secret\n",
			want:  "ConfigMap has `kind`, `apiVersion` or `metadata` inside its metadata",
		},
		{
			name:  "items under the metadata of a named list",
			input: "apiVersion: v1\nkind: PodList\nmetadata:\n  name: all\n  items:\n  - metadata: {name: a}\n",
			want:  "PodList has entries outside `items`",
		},
		{
			name:  "the one item of a named list without its dash",
			input: "apiVersion: v1\nkind: PodList\nmetadata: {name: all}\nitems:\n  metadata: {name: a}\n",
			want:  "PodList items: expected a list, got a mapping",
		},
		{
			name:  "a named v1 List without items",
			input: "apiVersion: v1\nkind: List\nmetadata: {name: all}\nspec: {}\n",
			want:  "List has no `items`",
		},
		{
			name:  "a named list with a misspelled items",
			input: "apiVersion: v1\nkind: PodList\nmetadata: {name: all}\nitem:\n- metadata: {name: a}\n",
			want:  "PodList has no `items`",
		},
		{
			name:  "a nameless entry beside a named one in a custom list",
			input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: all}\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: a}}\n- {apiVersion: v1, kind: Secret}\n",
			want:  "AllowList item 2: Secret is missing metadata.name",
		},
		{
			name:  "indented under the data of a ConfigMap",
			input: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\ndata:\n  apiVersion: v1\n  kind: Secret\n  metadata:\n    name: b\n",
			want:  "ConfigMap has a mapping under `data`",
		},
	}

	for _, tt := range tests {
		sources := map[string][]string{
			"file":   {writeTestInput(t, tt.input)},
			"folder": {writeDir(t, map[string]string{"a.yaml": tt.input})},
			"stdin":  {"-"},
		}
		for source, args := range sources {
			t.Run(tt.name+" "+source, func(t *testing.T) {
				code, stdout, stderr := run(t, tt.input, append([]string{"analyze"}, args...)...)

				assert.Equal(t, exitError, code)
				assert.Empty(t, stdout)
				assert.Contains(t, stderr, tt.want)
			})
		}
	}
}

// assertEverySource analyzes manifest in every format, and from a file, a folder
// and stdin.
func assertEverySource(t *testing.T, manifest string, want resources) {
	t.Helper()
	assertEveryFormat(t, manifest, want, want)

	sources := map[string]string{
		"file":   writeTestInput(t, manifest),
		"folder": writeDir(t, map[string]string{"a.yaml": manifest}),
		"stdin":  "-",
	}
	for source, path := range sources {
		for _, format := range []string{graphTree, graphJSON} {
			t.Run(source+" "+format, func(t *testing.T) {
				code, stdout, stderr := run(t, manifest, "analyze", path, "-o", format)

				assert.Equal(t, exitOK, code, stderr)
				assertNamed(t, []byte(stdout), want)
			})
		}
	}
}

// Anchors may be defined beside the `items` of a list.
func TestAnalyzeCommand_AnchorsBesideItems(t *testing.T) {
	const manifest = `
x-l: &l {app: a}
x-env: &env [{secretRef: {name: creds}}]
apiVersion: v1
kind: List
items:
- apiVersion: apps/v1
  kind: Deployment
  metadata: {name: web, labels: *l}
  spec: {template: {spec: {containers: [{name: c, envFrom: *env}]}}}
- {apiVersion: v1, kind: Secret, metadata: {name: creds}}
`

	assertEverySource(t, manifest, resources{present: []string{"Deployment/web", "Secret/creds"}})
}

// A `<<` replaces nothing when it is written before the keys it supplies, when
// it gives the same value, or when it only fills gaps.
func TestAnalyzeCommand_MergeKeysThatReplaceNothing(t *testing.T) {
	const manifest = `
apiVersion: v1
kind: List
<<: {items: [{apiVersion: v1, kind: Secret, metadata: {name: unread}}]}
items:
- apiVersion: apps/v1
  kind: Deployment
  <<: {metadata: {name: unread}}
  metadata: {name: web}
  spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
- &creds {apiVersion: v1, kind: Secret, metadata: {name: creds, <<: {name: creds}}}
- <<: [{apiVersion: v1, kind: Pod}, *creds]
  metadata: {name: defaulted}
  spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}
  <<: {apiVersion: v1}
`
	want := resources{present: []string{"Deployment/web", "Secret/creds", "Pod/defaulted"}, absent: []string{"unread"}}

	assertEverySource(t, manifest, want)
}

func TestAnalyzeCommand_ObjectThatWouldBeDropped(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "a misspelled items beside items",
			input: "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: a}}\nitem:\n- {apiVersion: v1, kind: Secret, metadata: {name: b}}\n",
			want:  "List has entries outside `items`",
		},
		{
			name:  "items replaced by a merge key",
			input: "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}]}\n",
			want:  "content would be dropped: a `<<` replaces the value of `items`",
		},
		{
			name:  "metadata of an item replaced by a merge key",
			input: "apiVersion: v1\nkind: List\nitems:\n- &x {apiVersion: v1, kind: Secret, metadata: {name: b}}\n- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n  <<: *x\n",
			want:  "content would be dropped: a `<<` replaces the value of `kind`",
		},
		{
			name:  "kind changed by a merge key",
			input: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n<<: {kind: Secret}\n",
			want:  "content would be dropped: a `<<` replaces the value of `kind`",
		},
		{
			name:  "namespace of an item changed by a merge key",
			input: "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: a, namespace: x, <<: {namespace: z}}}\n",
			want:  "content would be dropped: a `<<` replaces the value of `metadata.namespace`",
		},
		{
			name:  "items of one merge key replaced by another",
			input: "apiVersion: v1\nkind: List\n<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}]}\n<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}]}\n",
			want:  "content would be dropped: a `<<` replaces the value of `items`",
		},
		{
			name:  "kind of one merge key replaced by another",
			input: "<<: {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n<<: {kind: Secret}\n",
			want:  "content would be dropped: a `<<` replaces the value of `kind`",
		},
		{
			name:  "name of one merge key replaced by another",
			input: "apiVersion: v1\nkind: ConfigMap\nmetadata: {<<: {name: a}, <<: {name: b}}\n",
			want:  "content would be dropped: a `<<` replaces the value of `metadata.name`",
		},
		{
			name:  "empty items beside two merge keys",
			input: "apiVersion: v1\nkind: List\nitems: []\n<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}]}\n<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}]}\n",
			want:  "content would be dropped: a `<<` replaces the value of `items`",
		},
		{
			name:  "objects run together",
			input: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: b}\n",
			want:  "content would be dropped: the key `kind` is repeated",
		},
		{
			name:  "indented under labels",
			input: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n  labels:\n    apiVersion: v1\n    kind: Secret\n    metadata: {name: b}\n",
			want:  "ConfigMap has a mapping under `metadata.labels`",
		},
		{
			name:  "indented under the annotations of an item",
			input: "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n  metadata:\n    name: a\n    annotations:\n      metadata: {name: b}\n",
			want:  "List item 1: ConfigMap has a mapping under `metadata.annotations`",
		},
	}

	for _, tt := range tests {
		sources := map[string]string{
			"file":   writeTestInput(t, tt.input),
			"folder": writeDir(t, map[string]string{"a.yaml": tt.input}),
			"stdin":  "-",
		}
		for source, path := range sources {
			for _, format := range drawnFormats {
				t.Run(tt.name+" "+source+" "+format, func(t *testing.T) {
					code, stdout, stderr := run(t, tt.input, "analyze", path, "-o", format, "--out", "-")

					assert.Equal(t, exitError, code)
					assert.Empty(t, stdout)
					assert.Contains(t, stderr, tt.want)
				})
			}
		}
	}
}

// What follows `...`, or a second value for what names an object, is refused in
// every format.
func TestAnalyzeCommand_ContentAfterTheEndOrRenamed(t *testing.T) {
	const cm = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n"
	separator := "content would be dropped: is a `---` missing between objects"
	repeated := func(key string) string {
		return "content would be dropped: the key `" + key + "` is repeated"
	}

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "kind and metadata after a marker", input: cm + "...\nkind: Secret\nmetadata: {name: b}\n", want: separator},
		{name: "apiVersion and kind after a directive", input: cm + "...\n%YAML 1.1\napiVersion: v1\nkind: Secret\n", want: separator},
		{name: "a repeated name", input: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a, name: b}\n", want: repeated("metadata.name")},
		{name: "a repeated namespace of an item", input: "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Secret, metadata: {name: a, namespace: x, namespace: z}}\n", want: repeated("metadata.namespace")},
		{name: "a repeated generateName", input: "apiVersion: v1\nkind: ConfigMap\nmetadata: {generateName: a-, generateName: b-}\n", want: repeated("metadata.generateName")},
	}

	for _, tt := range tests {
		sources := map[string]string{
			"file":   writeTestInput(t, tt.input),
			"folder": writeDir(t, map[string]string{"a.yaml": tt.input}),
			"stdin":  "-",
		}
		for source, path := range sources {
			for _, format := range drawnFormats {
				t.Run(tt.name+" "+source+" "+format, func(t *testing.T) {
					code, stdout, stderr := run(t, tt.input, "analyze", path, "-o", format, "--out", "-")

					assert.Equal(t, exitError, code)
					assert.Empty(t, stdout)
					assert.Contains(t, stderr, tt.want)
				})
			}
		}
	}
}

// A `<<` that fills an empty value, a key repeated with the same value and stray
// text that YAML cannot read after `...` drop nothing.
func TestAnalyzeCommand_EmptyValuesFilled(t *testing.T) {
	const manifest = `
apiVersion: apps/v1
kind: Deployment
metadata: {}
<<: {metadata: {name: web}}
spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
---
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: "", <<: {namespace: default}}
---
apiVersion: v1
kind: Pod
metadata: {name: once, name: once}
spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}
...
@x
`

	assertEverySource(t, manifest, resources{present: []string{"Deployment/web", "Secret/creds", "Pod/once"}})
}
