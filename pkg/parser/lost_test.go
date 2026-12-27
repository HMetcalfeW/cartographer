package parser_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func namesOf(objs []*unstructured.Unstructured) []string {
	var names []string
	for _, o := range objs {
		names = append(names, o.GetKind()+"/"+o.GetName())
	}
	return names
}

// readEveryWay reads content as input, as a file and as the only file of a
// folder.
func readEveryWay(t *testing.T, content string) map[string]func() ([]*unstructured.Unstructured, error) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "in.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return map[string]func() ([]*unstructured.Unstructured, error){
		"input": func() ([]*unstructured.Unstructured, error) {
			objs, _, err := parser.ParseYAML([]byte(content))
			return objs, err
		},
		"file": func() ([]*unstructured.Unstructured, error) {
			objs, _, _, err := parser.ParseFile(path)
			return objs, err
		},
		"folder": func() ([]*unstructured.Unstructured, error) {
			objs, _, _, err := parser.ParseDir(dir)
			return objs, err
		},
	}
}

func assertReads(t *testing.T, content string, want ...string) {
	t.Helper()
	for way, read := range readEveryWay(t, content) {
		t.Run(way, func(t *testing.T) {
			objs, err := read()
			require.NoError(t, err)
			assert.Equal(t, want, namesOf(objs))
		})
	}
}

func assertRefuses(t *testing.T, content, wantErr string) {
	t.Helper()
	for way, read := range readEveryWay(t, content) {
		t.Run(way, func(t *testing.T) {
			objs, err := read()
			require.ErrorContains(t, err, wantErr)
			assert.Nil(t, objs)
		})
	}
}

func TestParseYAML_ResourceList(t *testing.T) {
	const (
		head    = "apiVersion: config.kubernetes.io/v1\nkind: ResourceList\n"
		items   = "items:\n" + itemA
		config  = "functionConfig: {apiVersion: v1, kind: ConfigMap, metadata: {name: fn}, data: {a: b}}\n"
		results = "results:\n- {message: ok, severity: info}\n"
		outside = "has entries outside `items`, which would be dropped"
	)

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "functionConfig", input: head + items + config},
			{name: "results", input: head + items + results},
			{name: "both", input: head + config + items + results},
			{name: "functionConfig and no items", input: cmA + "---\n" + head + config},
			{name: "results and no items", input: cmA + "---\n" + head + results},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "ConfigMap/a")
			})
		}
	})

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "a misspelled items", input: head + items + "item:\n" + itemB, wantErr: "ResourceList " + outside},
			{name: "functionConfig of a List", input: "apiVersion: v1\nkind: List\n" + items + config, wantErr: "List " + outside},
			{name: "an object among the results of a typed list", input: "apiVersion: v1\nkind: ConfigMapList\n" + items + "results: [{metadata: {name: c}}]\n", wantErr: "ConfigMapList " + outside},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})
}

func TestParseYAML_NamedListOfObjects(t *testing.T) {
	const (
		head = "apiVersion: apps/v1\nkind: DeploymentList\nmetadata: {name: all}\nitems:\n"
		web  = "- {apiVersion: apps/v1, kind: Deployment, metadata: {name: web}}\n"
		own  = "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: all}\n"
	)

	t.Run("flattened", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
			want  []string
		}{
			{name: "a whole object", input: head + web, want: []string{"Deployment/web"}},
			{name: "metadata only", input: head + "- metadata: {name: web}\n", want: []string{"Deployment/web"}},
			{
				name:  "a generateName",
				input: "apiVersion: apps/v1\nkind: DeploymentList\nmetadata: {generateName: all-}\nitems:\n" + web,
				want:  []string{"Deployment/web"},
			},
			{
				name:  "a name that is not a string",
				input: "apiVersion: v1\nkind: ConfigMapList\nmetadata: {name: 1}\nitems:\n- metadata: {name: a}\n",
				want:  []string{"ConfigMap/a"},
			},
			{
				name:  "a custom kind",
				input: own + "items:\n" + itemA + itemB,
				want:  []string{"ConfigMap/a", "ConfigMap/b"},
			},
			{
				name: "metadata with lists of its own",
				input: "apiVersion: apps/v1\nkind: DeploymentList\nmetadata: {name: all, finalizers: [x], ownerReferences: [{name: o}]}\n" +
					"items:\n" + web,
				want: []string{"Deployment/web"},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, tt.want...)
			})
		}
	})

	t.Run("one object", func(t *testing.T) {
		tests := []struct {
			name  string
			extra string
		}{
			{name: "scalar items", extra: "items: [a, b]\n"},
			{name: "mappings without metadata", extra: "items: [{cidr: a}, {name: b}]\n"},
			{name: "a kind without an apiVersion", extra: "items: [{kind: Secret, name: a}]\n"},
			{name: "an apiVersion without a kind", extra: "items: [{apiVersion: v1}]\n"},
			{name: "lists and nulls", extra: "items: [[a], null]\n"},
			{name: "empty items", extra: "items: []\n"},
			{name: "items that are a mapping", extra: "items: {a: b}\n"},
			{name: "other fields", extra: "spec: {ranges: [a]}\n"},
			{name: "references", extra: "items: [{apiVersion: v1, kind: Secret, name: a}]\n"},
			{name: "metadata that is no mapping", extra: "items: [{metadata: a}, {metadata: null}]\n"},
			{name: "an object among references", extra: "items:\n" + itemA + "- {apiVersion: v1, kind: Secret, name: a}\n"},
			{name: "an object among scalars", extra: "items:\n" + itemA + "- x\n"},
			{name: "an object before a null", extra: "items:\n" + itemA + "-\n"},
			{name: "objects beside a mapping", extra: "items:\n" + itemA + "spec: {a: b}\n"},
			{name: "objects beside a list", extra: "items:\n" + itemA + "rules: [a]\n"},
			{name: "objects beside a scalar", extra: "items:\n" + itemA + "strict: false\n"},
			{name: "two items keys beside other fields", extra: "items:\n" + itemA + "items: [x]\nspec: {a: b}\n"},
			{name: "two items keys, first with a reference", extra: "items: [{apiVersion: v1, kind: Secret, name: a}]\nitems: [x]\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, own+tt.extra, "AllowList/all")
			})
		}
	})

	t.Run("flattened beside empty fields", func(t *testing.T) {
		assertReads(t, own+"items:\n"+itemA+"spec: {}\nrules: []\nstatus: null\nnote: \"\"\n", "ConfigMap/a")
	})

	t.Run("references in a Kubernetes group", func(t *testing.T) {
		assertReads(t, "apiVersion: v1\nkind: SecretList\nmetadata: {name: all}\nitems: [{apiVersion: v1, kind: Secret, name: a}]\n", "SecretList/all")
	})

	t.Run("refused beside other fields in a Kubernetes group", func(t *testing.T) {
		for _, apiVersion := range []string{"v1", "apps/v1", "networking.k8s.io/v1"} {
			t.Run(apiVersion, func(t *testing.T) {
				input := "apiVersion: " + apiVersion + "\nkind: AllowList\nmetadata: {name: all}\nitems:\n" + itemA + "spec: {a: b}\n"

				assertRefuses(t, input, "AllowList has entries outside `items`")
			})
		}
	})

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "an item without a name", input: head + web + "- {apiVersion: v1, kind: Secret}\n", wantErr: "DeploymentList item 2: Secret is missing metadata.name"},
			{name: "a scalar among objects", input: head + web + "- x\n", wantErr: "DeploymentList item 2: expected a mapping, got a single value"},
			{name: "a null among objects", input: head + web + "-\n", wantErr: "DeploymentList item 2: expected a mapping"},
			{name: "a misspelled items too", input: head + web + "item:\n" + web, wantErr: "DeploymentList has entries outside `items`"},
			{name: "a missing dash", input: head + "- metadata: {name: a}\n  metadata: {name: b}\n", wantErr: lostMessage},
			{name: "items, then empty items", input: head + web + "items: []\n", wantErr: lostMessage},
			{name: "items, then scalar items", input: head + web + "items: [x]\n", wantErr: lostMessage},
			{name: "scalar items, then items", input: head + "- x\nitems:\n" + web, wantErr: lostMessage},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})
}

// A list with one item whose dash is missing has a mapping for its `items`.
func TestParseYAML_NamedListWithoutADash(t *testing.T) {
	const (
		object  = "items:\n  apiVersion: v1\n  kind: Secret\n  metadata: {name: a}\n"
		refusal = "items: expected a list, got a mapping"
	)
	list := func(apiVersion, rest string) string {
		return "apiVersion: " + apiVersion + "\nkind: AllowList\nmetadata: {name: all}\n" + rest
	}

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "a Kubernetes group", input: list("apps/v1", object), wantErr: "AllowList " + refusal},
			{name: "another group", input: list("example.com/v1", object), wantErr: "AllowList " + refusal},
			{name: "metadata only", input: list("v1", "items:\n  metadata: {name: a}\n"), wantErr: "AllowList " + refusal},
			{
				name:    "a generateName",
				input:   "apiVersion: v1\nkind: SecretList\nmetadata: {generateName: all-}\n" + object,
				wantErr: "SecretList " + refusal,
			},
			{name: "then empty items", input: list("v1", object+"items: []\n"), wantErr: lostMessage},
			{name: "beside a spec in a Kubernetes group", input: list("v1", object+"spec: {a: b}\n"), wantErr: "AllowList has entries outside `items`"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})

	t.Run("one object", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "another mapping", input: list("example.com/v1", "items: {a: b}\n")},
			{name: "another mapping in a Kubernetes group", input: list("v1", "items: {type: object, name: a}\n")},
			{name: "a reference", input: list("example.com/v1", "items: {apiVersion: v1, kind: Secret, name: a}\n")},
			{name: "metadata that is no mapping", input: list("example.com/v1", "items: {metadata: a}\n")},
			{name: "a custom resource with a spec", input: list("example.com/v1", object+"spec: {a: b}\n")},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "AllowList/all")
			})
		}
	})
}

func TestParseYAML_ItemsUnderListMetadata(t *testing.T) {
	const (
		pod     = "{apiVersion: v1, kind: Pod, metadata: {name: a}}"
		outside = "has entries outside `items`, which would be dropped"
	)
	list := func(kind, metadata string) string {
		return "apiVersion: v1\nkind: " + kind + "\nmetadata:\n" + metadata
	}
	indented := "  name: x\n  items:\n  - " + pod + "\n"

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "named typed list", input: list("PodList", indented), wantErr: "PodList " + outside},
			{name: "named custom list", input: list("AllowList", indented), wantErr: "AllowList " + outside},
			{name: "named List", input: list("List", indented), wantErr: "List " + outside},
			{name: "named list with items too", input: list("PodList", indented) + "items: []\n", wantErr: "PodList " + outside},
			{name: "a mapping", input: list("PodList", "  name: x\n  items: "+pod+"\n"), wantErr: "PodList " + outside},
			{name: "a mapping of an unnamed list", input: list("PodList", "  items: "+pod+"\n"), wantErr: "PodList " + outside},
			{
				name:    "in a List",
				input:   "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: PodList, metadata: {name: x, items: [" + pod + "]}}\n",
				wantErr: "List item 1: PodList " + outside,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
			want  string
		}{
			{name: "empty list", input: list("AllowList", "  name: x\n  items: []\n"), want: "AllowList/x"},
			{name: "no value", input: list("AllowList", "  name: x\n  items:\n"), want: "AllowList/x"},
			{name: "not a list kind", input: list("ConfigMap", "  name: x\n  items: [a]\n"), want: "ConfigMap/x"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, tt.want)
			})
		}
	})
}

func TestParseYAML_ObjectInMetadata(t *testing.T) {
	const (
		head    = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
		refusal = "has `kind`, `apiVersion` or `metadata` inside its metadata"
	)

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "an indented object", input: head + indentedTwice, wantErr: "document 1: ConfigMap " + refusal},
			{name: "kind alone", input: head + "  kind: Secret\n", wantErr: "ConfigMap " + refusal},
			{name: "apiVersion alone", input: head + "  apiVersion: v1\n", wantErr: "ConfigMap " + refusal},
			{name: "metadata alone", input: head + "  metadata: {name: b}\n", wantErr: "ConfigMap " + refusal},
			{name: "a null", input: head + "  kind:\n", wantErr: "ConfigMap " + refusal},
			{name: "JSON", input: `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a","kind":"x"}}`, wantErr: "ConfigMap " + refusal},
			{name: "a later document", input: cmA + "---\n" + head + "  kind: Secret\n", wantErr: "document 2: ConfigMap " + refusal},
			{
				name:    "a List item",
				input:   "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: Pod, metadata: {name: a, kind: x}}\n",
				wantErr: "List item 1: Pod " + refusal,
			},
			{
				name:    "the metadata of a List",
				input:   "apiVersion: v1\nkind: List\nitems:\n" + itemA + "metadata:\n  apiVersion: v1\n  kind: ConfigMap\n",
				wantErr: "List " + refusal,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		assertReads(t, head+"  labels: {kind: x, apiVersion: y, metadata: z}\n  annotations: {kind: x}\ndata: {kind: x, metadata: y}\n", "ConfigMap/a")
	})

	// A document that is not an object is skipped as before, whatever its
	// metadata holds.
	t.Run("other documents of a folder", func(t *testing.T) {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{
			"a.yaml": cmA,
			"b.yaml": "metadata: {kind: x, apiVersion: y, metadata: z}\n",
			"c.yaml": "apiVersion: v1\nmetadata: {kind: x}\n",
			"d.yaml": "apiVersion: v1\nkind: Config\nmetadata: {kind: x}\n",
		})

		objs, skipped, _, err := parser.ParseDir(dir)

		require.NoError(t, err)
		assert.Equal(t, []string{"ConfigMap/a"}, namesOf(objs))
		assert.Len(t, skipped, 3)
	})
}

// The entries of a custom resource may be shaped like objects. Without a name in
// any of them they are not objects of their own.
func TestParseYAML_CustomListEntriesWithoutNames(t *testing.T) {
	const (
		kindRef = "{apiVersion: apps/v1, kind: Deployment}"
		web     = "{apiVersion: apps/v1, kind: Deployment, metadata: {name: web}}"
	)
	list := func(kind, items string) string {
		return "apiVersion: example.com/v1\nkind: " + kind + "\nmetadata: {name: q}\nitems: " + items + "\n"
	}

	t.Run("one object", func(t *testing.T) {
		tests := []struct {
			name  string
			items string
		}{
			{name: "kinds", items: "[" + kindRef + "]"},
			{name: "labels alone", items: "[{metadata: {labels: {a: b}}}]"},
			{name: "several", items: "[" + kindRef + ", {metadata: {}}]"},
			{name: "an empty name", items: "[{metadata: {name: \"\"}}]"},
			{name: "a mapping", items: "{metadata: {labels: {a: b}}}"},
			{name: "a mapping of a kind", items: "{apiVersion: apps/v1, kind: Deployment}"},
		}

		for _, tt := range tests {
			for _, kind := range []string{"AllowList", "List"} {
				t.Run(tt.name+" in "+kind, func(t *testing.T) {
					assertReads(t, list(kind, tt.items)+"---\n"+cmB, kind+"/q", "ConfigMap/b")
				})
			}
		}
	})

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			items   string
			wantErr string
		}{
			{name: "a nameless entry after a named one", items: "[" + web + ", " + kindRef + "]", wantErr: "AllowList item 2: Deployment is missing metadata.name"},
			{name: "a nameless entry before a named one", items: "[" + kindRef + ", " + web + "]", wantErr: "AllowList item 1: Deployment is missing metadata.name"},
			{name: "beside a generateName", items: "[{metadata: {generateName: a-}}, " + kindRef + "]", wantErr: "AllowList item 2: Deployment is missing metadata.name"},
			{name: "a name that is not a string", items: "[{metadata: {name: 1}}]", wantErr: "AllowList item 1: Allow has a metadata.name that is not a string"},
			{name: "a named mapping", items: "{metadata: {name: a}}", wantErr: "AllowList items: expected a list, got a mapping"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, list("AllowList", tt.items), tt.wantErr)
			})
		}
	})

	t.Run("flattened with a generateName", func(t *testing.T) {
		assertReads(t, list("AllowList", "[{apiVersion: v1, kind: Pod, metadata: {generateName: a-}}]"), "Pod/a-*")
	})

	t.Run("a typed list of Kubernetes is as before", func(t *testing.T) {
		assertRefuses(t, "apiVersion: apps/v1\nkind: DeploymentList\nmetadata: {name: q}\nitems: ["+kindRef+"]\n",
			"DeploymentList item 1: Deployment is missing metadata.name")
	})
}

// Some custom resources have the kind List, which only Kubernetes keeps for a
// list of objects.
func TestParseYAML_CustomKindList(t *testing.T) {
	const (
		group = "apiVersion: list.cloudflare.crossplane.io/v1alpha1\nkind: List\n"
		own   = group + "metadata: {name: q}\n"
	)

	t.Run("one object", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "a spec", input: own + "spec: {forProvider: {kind: ip}}\n"},
			{name: "a generateName", input: group + "metadata: {generateName: q}\nspec: {}\n"},
			{name: "nothing else", input: own},
			{name: "items that are no objects", input: own + "items: [a]\n"},
			{name: "objects beside a spec", input: own + "items:\n" + itemA + "spec: {a: b}\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				want := "List/q"
				if tt.name == "a generateName" {
					want = "List/q*"
				}

				assertReads(t, tt.input+"---\n"+cmB, want, "ConfigMap/b")
			})
		}
	})

	t.Run("flattened", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "named", input: own + "items:\n" + itemA + itemB},
			{name: "unnamed", input: group + "items:\n" + itemA + itemB},
			{name: "v1", input: "apiVersion: v1\nkind: List\nmetadata: {name: q}\nitems:\n" + itemA + itemB},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "ConfigMap/a", "ConfigMap/b")
			})
		}
	})

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "a named v1 List without items", input: "apiVersion: v1\nkind: List\nmetadata: {name: q}\nspec: {}\n", wantErr: "List has no `items`"},
			{name: "a named List of another group of Kubernetes", input: "apiVersion: meta.k8s.io/v1\nkind: List\nmetadata: {name: q}\nspec: {}\n", wantErr: "List has no `items`"},
			{name: "the one item without its dash", input: own + "items:\n  metadata: {name: a}\n", wantErr: "List items: expected a list, got a mapping"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})
}

func TestParseYAML_NamedListWithoutItems(t *testing.T) {
	const (
		pod     = "{apiVersion: v1, kind: Pod, metadata: {name: a}}"
		noItems = "PodList has no `items`, so what it holds would be dropped"
		outside = "PodList has entries outside `items`, which would be dropped"
	)
	list := func(apiVersion, rest string) string {
		return "apiVersion: " + apiVersion + "\nkind: PodList\nmetadata: {name: q}\n" + rest
	}

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "item", input: list("v1", "item: ["+pod+"]\n"), wantErr: noItems},
			{name: "Items", input: list("v1", "Items: ["+pod+"]\n"), wantErr: noItems},
			{name: "one object without a dash", input: list("v1", "Items: "+pod+"\n"), wantErr: noItems},
			{name: "metadata only", input: list("v1", "item: [{metadata: {name: a}}]\n"), wantErr: noItems},
			{name: "an object among scalars", input: list("v1", "item: [x, "+pod+"]\n"), wantErr: noItems},
			{name: "a named one among nameless ones", input: list("v1", "item: [{metadata: {}}, "+pod+"]\n"), wantErr: noItems},
			{name: "a generateName in the entry", input: list("v1", "item: [{metadata: {generateName: a-}}]\n"), wantErr: noItems},
			{name: "a name that is not a string", input: list("v1", "item: [{metadata: {name: 1}}]\n"), wantErr: noItems},
			{name: "another group of Kubernetes", input: list("networking.k8s.io/v1", "item: ["+pod+"]\n"), wantErr: noItems},
			{name: "empty items beside them", input: list("v1", "items: []\nitem: ["+pod+"]\n"), wantErr: outside},
			{name: "items with no value beside them", input: list("v1", "items:\nitem: ["+pod+"]\n"), wantErr: outside},
			{
				name:    "a generateName",
				input:   "apiVersion: v1\nkind: PodList\nmetadata: {generateName: q-}\nitem: [" + pod + "]\n",
				wantErr: noItems,
			},
			{
				name:    "in a List",
				input:   "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: PodList, metadata: {name: q}, item: [" + pod + "]}\n",
				wantErr: "List item 1: " + noItems,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})

	t.Run("one object", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "nothing else", input: list("v1", "")},
			{name: "an empty other field", input: list("v1", "item: []\n")},
			{name: "scalars", input: list("v1", "item: [a]\nnote: b\n")},
			{name: "a reference", input: list("v1", "refs: [{apiVersion: v1, kind: Secret, name: a}]\n")},
			{name: "a mapping that is no object", input: list("v1", "item: {a: b}\n")},
			{name: "a spec and a status with metadata", input: list("v1", "spec: {metadata: {name: a}}\nstatus: {metadata: {name: a}}\n")},
			{name: "kinds without names", input: list("policy.example.k8s.io/v1", "rules: [{apiVersion: apps/v1, kind: Deployment}]\n")},
			{name: "metadata without a name", input: list("v1", "item: [{metadata: {labels: {a: b}}}, {metadata: {name: \"\"}}]\n")},
			{name: "a mapping without a name", input: list("v1", "item: {apiVersion: apps/v1, kind: Deployment}\n")},
			{name: "empty items beside kinds", input: list("v1", "items: []\nrules: [{apiVersion: apps/v1, kind: Deployment}]\n")},
			{name: "a custom resource", input: list("example.com/v1", "item: ["+pod+"]\n")},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "PodList/q")
			})
		}
	})

	t.Run("not a list kind", func(t *testing.T) {
		assertReads(t, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: q}\nitem: ["+pod+"]\n", "ConfigMap/q")
	})
}

// The values of the data of a ConfigMap or Secret are strings, so a mapping
// there is most likely the next object, indented.
func TestParseYAML_MappingAmongStrings(t *testing.T) {
	const (
		configMap = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n"
		secret    = "apiVersion: v1\nkind: Secret\nmetadata: {name: a}\n"
		indented  = "  k: v\n  apiVersion: v1\n  kind: Secret\n  metadata:\n    name: b\n"
	)
	refusal := func(kind, field string) string {
		return kind + " has a mapping under `" + field + "`, where only strings may stand"
	}

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "data of a ConfigMap", input: configMap + "data:\n" + indented, wantErr: refusal("ConfigMap", "data")},
			{name: "binaryData of a ConfigMap", input: configMap + "binaryData:\n" + indented, wantErr: refusal("ConfigMap", "binaryData")},
			{name: "data of a Secret", input: secret + "data:\n" + indented, wantErr: refusal("Secret", "data")},
			{name: "stringData of a Secret", input: secret + "stringData:\n" + indented, wantErr: refusal("Secret", "stringData")},
			{name: "below a key", input: configMap + "data:\n  k:\n    apiVersion: v1\n    kind: Secret\n", wantErr: refusal("ConfigMap", "data")},
			{name: "an empty mapping", input: configMap + "data: {k: {}}\n", wantErr: refusal("ConfigMap", "data")},
			{
				name:    "JSON",
				input:   `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"a"},"stringData":{"metadata":{"name":"b"}}}`,
				wantErr: refusal("Secret", "stringData"),
			},
			{
				name:    "a List item",
				input:   "apiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}, data: {metadata: {name: b}}}\n",
				wantErr: "List item 1: " + refusal("ConfigMap", "data"),
			},
			{name: "a later document", input: cmB + "---\n" + secret + "data:\n" + indented, wantErr: "document 2: " + refusal("Secret", "data")},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
			want  string
		}{
			{
				name:  "YAML in a block scalar",
				input: configMap + "data:\n  k: |\n    apiVersion: v1\n    kind: Secret\n    metadata:\n      name: b\n",
				want:  "ConfigMap/a",
			},
			{name: "keys named as those of an object", input: configMap + "data: {apiVersion: v1, kind: Secret, metadata: x}\n", want: "ConfigMap/a"},
			{name: "values that are no mapping", input: configMap + "data: {a: null, b: 1, c: [x], d: \"{}\"}\n", want: "ConfigMap/a"},
			{name: "data that is empty", input: secret + "data: {}\nstringData:\n", want: "Secret/a"},
			{name: "another field", input: configMap + "spec: {data: {k: {}}}\nother: {k: {}}\n", want: "ConfigMap/a"},
			{name: "another kind", input: "apiVersion: v1\nkind: Pod\nmetadata: {name: a}\ndata: {k: {}}\n", want: "Pod/a"},
			{name: "a custom resource", input: "apiVersion: example.com/v1\nkind: Secret\nmetadata: {name: a}\ndata: {k: {}}\n", want: "Secret/a"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, tt.want)
			})
		}
	})
}

func TestParseYAML_UnnamedListWithoutItems(t *testing.T) {
	const want = "document 1: PodList is missing metadata.name and has no `items`"

	_, _, err := parser.ParseYAML([]byte("apiVersion: v1\nkind: PodList\nitem:\n- metadata: {name: a}\n"))
	require.EqualError(t, err, want)

	_, _, err = parser.ParseYAML([]byte("apiVersion: v1\nkind: Pod\nspec: {}\n"))
	assert.EqualError(t, err, "document 1: Pod is missing metadata.name")
}

// What stands beside the `items` of a list is not read, so no object may be
// there.
func TestParseYAML_ValuesBesideItems(t *testing.T) {
	const (
		pod     = "{apiVersion: v1, kind: Pod, metadata: {name: p}}"
		items   = "items:\n- " + pod + "\n"
		head    = "apiVersion: v1\nkind: List\n"
		outside = "has entries outside `items`, which would be dropped"
	)

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "an anchor for the items", input: "x-l: &l {app: a}\n" + head + "items:\n- {apiVersion: v1, kind: Pod, metadata: {name: p, labels: *l}}\n"},
			{name: "a list of scalars", input: head + items + "x-args: [a, b]\n"},
			{name: "a list of mappings", input: head + items + "x-env: [{name: a, value: b}]\n"},
			{name: "nested mappings", input: head + items + "x: {y: {z: [a, {b: c}]}}\n"},
			{name: "references", input: head + items + "refs: [{apiVersion: v1, kind: Secret, name: a}]\n"},
			{name: "a typed list without a name", input: "apiVersion: v1\nkind: PodList\n" + items + "x-l: {app: a}\n"},
			{name: "results of a typed list", input: "apiVersion: v1\nkind: PodList\n" + items + "results: [{message: ok}]\n"},
			{name: "a named v1 List", input: head + "metadata: {name: q}\n" + items + "x-l: {app: a}\n"},
			{name: "a list in the metadata", input: head + "metadata: {finalizers: [a]}\n" + items},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "Pod/p")
			})
		}
	})

	t.Run("refused", func(t *testing.T) {
		const other = "{apiVersion: v1, kind: Pod, metadata: {name: q}}"
		tests := []struct {
			name  string
			input string
		}{
			{name: "an object", input: head + items + "x: " + other + "\n"},
			{name: "a misspelled items", input: head + items + "item: [" + other + "]\n"},
			{name: "metadata alone", input: head + items + "item: [{metadata: {name: q}}]\n"},
			{name: "a nameless object", input: head + items + "item: [{apiVersion: v1, kind: Pod}]\n"},
			{name: "an object in a mapping", input: head + items + "x: {y: " + other + "}\n"},
			{name: "an object in a list in a list", input: head + items + "x: [[a], [" + other + "]]\n"},
			{name: "beside empty items", input: head + "items: []\nitem: [" + other + "]\n"},
			{name: "in the metadata", input: head + "metadata: {Items: [" + other + "]}\n" + items},
			// A named list other than a List may be an object of its own.
			{name: "a mapping beside a named typed list", input: "apiVersion: v1\nkind: PodList\nmetadata: {name: q}\n" + items + "x-l: {app: a}\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, outside)
			})
		}
	})
}

// yaml lets a `<<` written after a key replace its value, and what was there is
// not read.
func TestParseYAML_MergeKeyThatReplaces(t *testing.T) {
	const (
		cm       = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n"
		list     = lostHead + itemA
		items    = "{items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}]}"
		metadata = "{kind: Secret, metadata: {name: b}}"
	)

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
			doc   string
		}{
			{name: "items", input: list + "<<: " + items + "\n"},
			{name: "empty items in their place", input: list + "<<: {items: []}\n"},
			{name: "metadata and kind", input: cm + "<<: " + metadata + "\n"},
			{name: "metadata alone", input: cm + "<<: {metadata: {name: b}}\n"},
			{name: "an alias", input: "x: &x " + metadata + "\n" + cm + "<<: *x\n"},
			{name: "a list of mappings", input: "x: &x {data: {}}\ny: &y " + metadata + "\n" + cm + "<<: [*x, *y]\n"},
			{name: "a merge within a merge", input: "x: &x " + metadata + "\n" + cm + "<<: {<<: *x}\n"},
			{name: "a tagged merge key", input: cm + "!!merge <<: " + metadata + "\n"},
			{name: "after a merge that fills the gap", input: "<<: " + metadata + "\n" + cm + "<<: " + metadata + "\n"},
			{name: "flow style", input: "{apiVersion: v1, kind: ConfigMap, metadata: {name: a}, <<: " + metadata + "}\n"},
			{name: "a later document", input: cmB + "---\n" + cm + "<<: " + metadata + "\n", doc: "document 2: "},
			{
				name:  "a List item",
				input: lostHead + "- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n  <<: " + metadata + "\n",
			},
			{
				name:  "an item of a list in a List",
				input: lostHead + "- apiVersion: v1\n  kind: List\n  items:\n  " + itemA + "  <<: " + items + "\n",
			},
			{
				name:  "an item of items that a merge supplies",
				input: "apiVersion: v1\nkind: List\n<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: a}, <<: " + metadata + "}]}\n",
			},
			{
				name:  "an item that is an alias",
				input: "apiVersion: config.kubernetes.io/v1\nkind: ResourceList\nfunctionConfig: &x {apiVersion: v1, kind: ConfigMap, metadata: {name: a}, <<: " + metadata + "}\nitems: [*x]\n",
			},
			{
				name:  "an alias of an earlier item in an item",
				input: lostHead + "- &x {apiVersion: v1, kind: ConfigMap, metadata: {name: b}}\n- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}, <<: *x}\n",
			},
			{name: "stray text after the end", input: cm + "<<: " + metadata + "\n...\n@\n"},
			{name: "stray text after a directive", input: cm + "<<: " + metadata + "\n%YAML 1.1\n@\n"},
			{
				name:  "stray text, and a directive in a quoted value",
				input: cm + "data: {k: \"\n%YAML 1.1\n\"}\n<<: " + metadata + "\n...\n@\n",
			},
			{
				name:  "items with a repeated key",
				input: lostHead + "- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}, data: {k: a, k: b}}\n<<: " + items + "\n",
			},
			{
				name:  "a named custom list whose item is named by a merge",
				input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: q}\nitems:\n- {apiVersion: v1, kind: ConfigMap, metadata: {<<: {name: a}}}\n<<: {items: [y]}\n",
			},
			{name: "a named custom list", input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: q}\nitems:\n" + itemA + "<<: {items: [x]}\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				doc := tt.doc
				if doc == "" {
					doc = "document 1: "
				}

				assertRefuses(t, tt.input, doc+lostMessage)
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
			want  string
		}{
			{name: "items, the merge first", input: "apiVersion: v1\nkind: List\n<<: " + items + "\nitems:\n" + itemA, want: "ConfigMap/a"},
			{name: "metadata, the merge first", input: "<<: " + metadata + "\n" + cm, want: "ConfigMap/a"},
			{name: "an alias, the merge first", input: "x: &x " + metadata + "\n<<: *x\n" + cm, want: "ConfigMap/a"},
			{
				name:  "a List item, the merge first",
				input: lostHead + "- <<: " + metadata + "\n  apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n",
				want:  "ConfigMap/a",
			},
			{
				name:  "anchored defaults that fill gaps",
				input: "x: &x {apiVersion: v1, kind: ConfigMap}\nmetadata: {name: a}\n<<: *x\n",
				want:  "ConfigMap/a",
			},
			{
				name:  "defaults of an item",
				input: "x: &x {kind: ConfigMap}\napiVersion: v1\nkind: List\nitems:\n- {apiVersion: v1, metadata: {name: a}, <<: *x}\n",
				want:  "ConfigMap/a",
			},
			{name: "defaults of metadata", input: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: a, <<: {namespace: b}}\n", want: "ConfigMap/a"},
			{name: "items from a merge alone", input: "apiVersion: v1\nkind: List\n<<: " + items + "\n", want: "ConfigMap/b"},
			{name: "items after empty items", input: "apiVersion: v1\nkind: List\nitems: []\n<<: " + items + "\n", want: "ConfigMap/b"},
			{name: "another field", input: cm + "data: {k: v}\n<<: {data: {k: w}}\n", want: "ConfigMap/a"},
			{name: "stray text after the end", input: "<<: " + metadata + "\n" + cm + "...\n@\n", want: "ConfigMap/a"},
			{name: "a quoted key", input: cm + "\"<<\": " + metadata + "\n", want: "ConfigMap/a"},
			{name: "a tagged string key", input: cm + "!!str <<: " + metadata + "\n", want: "ConfigMap/a"},
			{name: "JSON", input: `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"},"<<":{"metadata":{"name":"b"}}}`, want: "ConfigMap/a"},
			{
				name:  "items that are no objects",
				input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: a}\nitems: [x]\n<<: {items: [y]}\n",
				want:  "AllowList/a",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, tt.want)
			})
		}
	})
}

// repeated and replaced are the messages that name the key whose value is lost.
func repeated(key string) string {
	return lostMessage + "the key `" + key + "` is repeated, as when two objects are run together"
}

func replaced(key string) string {
	return lostMessage + "a `<<` replaces the value of `" + key + "`"
}

// The message says what would be lost, and quotes no value.
func TestParseYAML_LostObjectMessage(t *testing.T) {
	const (
		head      = "apiVersion: v1\nkind: ConfigMap\n"
		separator = lostMessage + "is a `---` missing between objects, or on a line that does not end in a newline?"
	)

	tests := []struct {
		name    string
		input   string
		wantErr string
	}{
		{name: "objects run together", input: cmA + cmB, wantErr: repeated("kind")},
		{name: "a repeated metadata", input: head + "metadata: {name: a}\nmetadata: {name: hunter-2}\n", wantErr: repeated("metadata")},
		{name: "a repeated items", input: lostHead + itemA + "items:\n" + itemB, wantErr: repeated("items")},
		{name: "a repeated key of a List item", input: lostHead + "- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}, metadata: {name: hunter-2}}\n", wantErr: repeated("metadata")},
		{name: "a repeated JSON key", input: `{"apiVersion":"v1","kind":"ConfigMap","kind":"Hunter-2","metadata":{"name":"a"}}`, wantErr: repeated("kind")},
		{name: "an object after an end marker", input: cmA + "...\n" + cmB, wantErr: separator},
		{name: "an object after a directive", input: cmA + "%YAML 1.1\n" + cmB, wantErr: separator},
		{name: "an object on the separator line", input: cmA + "--- # two\r" + crB, wantErr: separator},
		{name: "a changed namespace", input: head + "metadata: {name: a, namespace: hunter-1, <<: {namespace: hunter-2}}\n", wantErr: replaced("metadata.namespace")},
		{name: "a changed name", input: head + "metadata: {name: hunter-1, <<: {name: hunter-2}}\n", wantErr: replaced("metadata.name")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for way, read := range readEveryWay(t, tt.input) {
				t.Run(way, func(t *testing.T) {
					_, err := read()
					require.ErrorContains(t, err, tt.wantErr)
					assert.NotContains(t, strings.ToLower(err.Error()), "hunter-")
				})
			}
		})
	}
}

// What names an object is as lost as the object when a later `<<` gives another
// value, and so are the items that one `<<` gives and a second replaces.
func TestParseYAML_MergeKeyThatChangesIdentity(t *testing.T) {
	const (
		head  = "apiVersion: v1\nkind: ConfigMap\n"
		cm    = head + "metadata: {name: a}\n"
		list  = "apiVersion: v1\nkind: List\n"
		ofB   = "<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: b}}]}\n"
		ofC   = "<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: c}}]}\n"
		sameA = "<<: {items: [{kind: ConfigMap, apiVersion: v1, metadata: {name: a}}]}\n"
	)

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name  string
			key   string
			input string
		}{
			{name: "apiVersion", key: "apiVersion", input: cm + "<<: {apiVersion: v2}\n"},
			{name: "kind", key: "kind", input: cm + "<<: {kind: Secret}\n"},
			{name: "kind from the first of a list of mappings", key: "kind", input: cm + "<<: [{kind: Secret}, {kind: ConfigMap}]\n"},
			{name: "metadata that loses its labels", key: "metadata", input: head + "metadata: {name: a, labels: {x: y}}\n<<: {metadata: {name: a}}\n"},
			{name: "name", key: "metadata.name", input: head + "metadata: {name: a, <<: {name: b}}\n"},
			{name: "generateName", key: "metadata.generateName", input: head + "metadata: {generateName: a-, <<: {generateName: b-}}\n"},
			{name: "namespace", key: "metadata.namespace", input: head + "metadata: {name: a, namespace: x, <<: {namespace: z}}\n"},
			{name: "name from an alias", key: "metadata.name", input: "x: &x {name: b}\n" + head + "metadata: {name: a, <<: *x}\n"},
			{name: "name from a list of mappings", key: "metadata.name", input: head + "metadata: {name: a, <<: [{labels: {}}, {name: b}]}\n"},
			{name: "name in metadata that is an alias", key: "metadata.name", input: "x: &x {name: a, <<: {name: b}}\n" + head + "metadata: *x\n"},
			{name: "name in metadata that a merge gives", key: "metadata.name", input: head + "<<: {metadata: {name: a, <<: {name: b}}}\n"},
			{name: "name of a List item", key: "metadata.name", input: lostHead + "- {apiVersion: v1, kind: ConfigMap, metadata: {name: a, <<: {name: b}}}\n"},
			{name: "kind of a List item", key: "kind", input: lostHead + "- {apiVersion: v1, kind: ConfigMap, metadata: {name: a}, <<: {kind: Secret}}\n"},
			{name: "apiVersion of a List", key: "apiVersion", input: lostHead + itemA + "<<: {apiVersion: v2}\n"},
			{name: "items of two merge keys", key: "items", input: list + ofB + ofC},
			{name: "items that a second merge key empties", key: "items", input: list + ofB + "<<: {items: []}\n"},
			{name: "items of two merge keys in a List item", key: "items", input: lostHead + "- apiVersion: v1\n  kind: List\n  " + ofB + "  " + ofC},
			{
				name:  "items of two merge keys in a named custom list",
				key:   "items",
				input: "apiVersion: example.com/v1\nkind: AllowList\nmetadata: {name: q}\n" + ofB + "<<: {items: [x]}\n",
			},
			{name: "items changed after a merge that repeats them", key: "items", input: list + "items:\n" + itemA + sameA + ofB},
			{name: "apiVersion of two merge keys", key: "apiVersion", input: "<<: {apiVersion: v1}\n<<: {apiVersion: v2}\nkind: ConfigMap\nmetadata: {name: a}\n"},
			{name: "kind of two merge keys", key: "kind", input: "<<: {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n<<: {apiVersion: v1, kind: Secret, metadata: {name: b}}\n"},
			{name: "metadata of two merge keys", key: "metadata", input: head + "<<: {metadata: {name: a}}\n<<: {metadata: {name: b}}\n"},
			{name: "name of two merge keys", key: "metadata.name", input: head + "metadata: {<<: {name: a}, <<: {name: b}}\n"},
			{name: "generateName of two merge keys", key: "metadata.generateName", input: head + "metadata: {<<: {generateName: a-}, <<: {generateName: b-}}\n"},
			{name: "namespace of two merge keys", key: "metadata.namespace", input: head + "metadata: {name: a, <<: {namespace: x}, <<: {namespace: z}}\n"},
			{name: "a list of mappings, then another merge key", key: "kind", input: "<<: [{apiVersion: v1}, {kind: Secret}]\n<<: {kind: ConfigMap}\nmetadata: {name: a}\n"},
			{name: "kind of two merge keys in a List item", key: "kind", input: lostHead + "- <<: {kind: ConfigMap}\n  <<: {kind: Secret}\n  apiVersion: v1\n  metadata: {name: a}\n"},
			{name: "empty items, then two merge keys", key: "items", input: list + "items: []\n" + ofB + ofC},
			{name: "two merge keys, then empty items", key: "items", input: list + ofB + ofC + "items: []\n"},
			{name: "two merge keys, then the empty metadata of a List", key: "metadata", input: list + "<<: {metadata: {name: a}}\n<<: {metadata: {name: b}}\nmetadata: {}\nitems:\n" + itemA},
			{name: "two merge keys, then an empty namespace", key: "metadata.namespace", input: head + "metadata: {name: a, <<: {namespace: x}, <<: {namespace: z}, namespace: \"\"}\n"},
			{name: "two merge keys, then a null namespace", key: "metadata.namespace", input: head + "metadata: {name: a, <<: {namespace: x}, <<: {namespace: z}, namespace: null}\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, "document 1: "+replaced(tt.key))
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "the same identity", input: cm + "<<: {apiVersion: v1, kind: ConfigMap, metadata: {name: a}}\n"},
			{
				name:  "the same metadata written another way",
				input: head + "metadata: {name: a, labels: {x: y, z: w}}\n<<: {metadata: {labels: {z: 'w', x: \"y\"}, name: a}}\n",
			},
			{name: "the same name", input: head + "metadata: {name: a, <<: {name: a}}\n"},
			{name: "a name changed and changed back", input: head + "metadata: {name: a, <<: {name: b}, <<: {name: a}}\n"},
			{name: "the same items", input: list + "items:\n" + itemA + sameA},
			{name: "a name, the merge first", input: head + "metadata: {<<: {name: b, namespace: z}, name: a}\n"},
			{name: "two merge keys with the same items", input: list + sameA + sameA},
			{name: "two merge keys, and items after them", input: list + ofB + ofC + "items:\n" + itemA},
			{name: "empty items that a second merge key fills", input: list + "<<: {items: []}\n" + sameA},
			{name: "items of the first of a list of mappings", input: list + "<<: [{items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}]}, {items: [x]}]\n"},
			{
				name:  "defaults from a list of mappings",
				input: "x: &x {apiVersion: v1, kind: ConfigMap}\ny: &y {kind: Secret, metadata: {name: a}}\n<<: [*x, *y]\n",
			},
			{
				name:  "defaults of metadata from a list of mappings",
				input: "x: &x {namespace: z}\ny: &y {namespace: w, labels: {}}\n" + head + "metadata: {name: a, <<: [*x, *y]}\n",
			},
			{name: "two merge keys with the same kind", input: "<<: {apiVersion: v1, kind: ConfigMap}\n<<: {kind: ConfigMap, metadata: {name: a}}\n"},
			{name: "two merge keys that fill different fields", input: "<<: {apiVersion: v1, kind: ConfigMap}\n<<: {metadata: {name: a}}\n"},
			{name: "two merge keys, an empty value first", input: "<<: {kind: null}\n<<: {apiVersion: v1, kind: ConfigMap}\nmetadata: {name: a}\n"},
			{name: "two merge keys with different labels", input: head + "metadata: {name: a, <<: {labels: {x: y}}, <<: {labels: {x: z}}}\n"},
			{name: "two merge keys, and the kind after them", input: "<<: {kind: Secret}\n<<: {kind: Pod}\n" + cm},
			{name: "two merge keys, and the name after them", input: head + "metadata: {<<: {name: b}, <<: {name: c}, name: a}\n"},
			{name: "empty items, then the same items twice", input: list + "items: []\n" + sameA + sameA},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "ConfigMap/a")
			})
		}
	})
}

// Labels and annotations are strings, so a mapping among them is most likely the
// next object, indented.
func TestParseYAML_MappingAmongLabels(t *testing.T) {
	const (
		head     = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
		indented = "    app: x\n    apiVersion: v1\n    kind: Secret\n    metadata:\n      name: b\n"
	)
	refusal := func(kind, field string) string {
		return kind + " has a mapping under `metadata." + field + "`, where only strings may stand"
	}

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name    string
			input   string
			wantErr string
		}{
			{name: "labels", input: head + "  labels:\n" + indented, wantErr: "document 1: " + refusal("ConfigMap", "labels")},
			{name: "annotations", input: head + "  annotations:\n" + indented, wantErr: "document 1: " + refusal("ConfigMap", "annotations")},
			{name: "an empty mapping", input: head + "  labels: {k: {}}\n", wantErr: refusal("ConfigMap", "labels")},
			{name: "a later document", input: cmB + "---\n" + head + "  labels:\n" + indented, wantErr: "document 2: " + refusal("ConfigMap", "labels")},
			{
				name:    "JSON",
				input:   `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a","annotations":{"metadata":{"name":"b"}}}}`,
				wantErr: refusal("ConfigMap", "annotations"),
			},
			{
				name:    "a custom resource",
				input:   "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: a, labels: {k: {}}}\n",
				wantErr: refusal("Widget", "labels"),
			},
			{
				name:    "a List item",
				input:   lostHead + "- {apiVersion: v1, kind: Pod, metadata: {name: a, annotations: {k: {}}}}\n",
				wantErr: "List item 1: " + refusal("Pod", "annotations"),
			},
			{
				name:    "a List",
				input:   "apiVersion: v1\nkind: List\nmetadata: {labels: {k: {}}}\nitems:\n" + itemA,
				wantErr: refusal("List", "labels"),
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, tt.wantErr)
			})
		}
	})

	t.Run("quotes no value", func(t *testing.T) {
		for way, read := range readEveryWay(t, head+"  labels: {app: {password: hunter-2!x}}\n") {
			t.Run(way, func(t *testing.T) {
				_, err := read()
				require.ErrorContains(t, err, refusal("ConfigMap", "labels"))
				assert.NotContains(t, err.Error(), "hunter-2!x")
				assert.NotContains(t, err.Error(), "password")
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
			want  string
		}{
			{name: "strings", input: head + "  labels: {app: x}\n  annotations:\n    note: |\n      apiVersion: v1\n      kind: Secret\n", want: "ConfigMap/a"},
			{name: "values that are no mapping", input: head + "  labels: {a: null, b: 1, c: [x]}\n  annotations:\n", want: "ConfigMap/a"},
			{name: "merged labels", input: "x: &x {app: a}\n" + head + "  labels: {<<: *x, tier: b}\n", want: "ConfigMap/a"},
			{name: "another field of metadata", input: head + "  managedFields: [{fieldsV1: {f: {}}}]\n", want: "ConfigMap/a"},
			{name: "a spec", input: "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: a}\nspec: {labels: {k: {}}, template: {metadata: {labels: {k: {}}}}}\n", want: "Widget/a"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, tt.want)
			})
		}
	})
}

// A document ends at `...` and at a directive, and nothing that YAML reads
// after that end is kept.
func TestParseYAML_TextAfterTheEndOfADocument(t *testing.T) {
	const (
		separator = lostMessage + "is a `---` missing between objects, or on a line that does not end in a newline?"
		secret    = "kind: Secret\nmetadata: {name: b}\n"
	)

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "kind and metadata", input: cmA + "...\n" + secret},
			{name: "apiVersion and kind", input: cmA + "...\napiVersion: v1\nkind: Secret\n"},
			{name: "a directive, then kind and metadata", input: cmA + "...\n%YAML 1.1\n" + secret},
			{name: "a directive, then apiVersion and kind", input: cmA + "...\n%YAML 1.1\napiVersion: v1\nkind: Secret\n"},
			{name: "a directive without a marker", input: cmA + "%YAML 1.2\nkind: Secret\n"},
			{name: "another key", input: cmA + "...\nfoo: bar\n"},
			{name: "a directive, then another key", input: cmA + "...\n%YAML 1.1\nfoo: bar\n"},
			{name: "another key after a directive alone", input: cmA + "%YAML 1.1\nfoo: bar\n"},
			{name: "a word", input: cmA + "...\nx\n"},
			{name: "a word on a separator behind a BOM", input: cmA + "...\n\ufeff--- x\n"},
			{name: "a list", input: cmA + "...\n- a\n"},
			{name: "a list, then stray text", input: cmA + "...\n- a\n@y\n"},
			{name: "stray text, then a key", input: cmA + "...\n@x\nkind: Secret\n"},
			{name: "an object, then stray text", input: cmA + "... # e\n" + secret + "@x\n"},
			{name: "an open quote after a key", input: cmA + "...\nkind: \"Secret\n"},
			{name: "a key before a comment", input: cmA + "...\n@x\nkind: Secret # a\n"},
			{name: "a key after a quoted hash", input: cmA + "...\n@x\n\"a #\": b\n"},
			{name: "kind and metadata on the separator line", input: cmA + "--- # c\rkind: Secret\rmetadata: {name: b}\r"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, "document 1: "+separator)
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
			want  []string
		}{
			{name: "stray text", input: cmA + "... # e\n@x\n"},
			{name: "stray text between markers", input: cmA + "...\n@x\n...\n"},
			{name: "an open quote", input: cmA + "...\n\"x\n"},
			{name: "stray text after a directive", input: cmA + "%YAML 1.1\n@x\n"},
			{name: "a comment with a colon, then stray text", input: cmA + "...\n# a: b\n@x\n"},
			{name: "stray text, then a comment with a colon", input: cmA + "...\n@x # a: b\n"},
			{name: "a directive at the end", input: cmA + "...\n%YAML 1.1\n"},
			{name: "a separator behind a BOM", input: cmA + "...\n\ufeff--- # c\n"},
			{name: "a comment on the separator line", input: cmA + "--- # c\r# kind: Secret\n" + cmB, want: []string{"ConfigMap/a", "ConfigMap/b"}},
			{
				name:  "a stream with a version directive for each document",
				input: "%YAML 1.1\n---\n" + cmA + "...\n%YAML 1.1\n---\n" + cmB + "...\n",
				want:  []string{"ConfigMap/a", "ConfigMap/b"},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if tt.want == nil {
					tt.want = []string{"ConfigMap/a"}
				}
				assertReads(t, tt.input, tt.want...)
			})
		}
	})
}

// An empty value says nothing, so a `<<` that gives another one drops nothing.
func TestParseYAML_MergeKeyThatFillsAnEmptyValue(t *testing.T) {
	const (
		head  = "apiVersion: v1\nkind: ConfigMap\n"
		cm    = head + "metadata: {name: a}\n"
		named = "<<: {metadata: {name: a}}\n"
		items = "<<: {items: [{apiVersion: v1, kind: ConfigMap, metadata: {name: a}}]}\n"
		list  = "apiVersion: v1\nkind: List\n"
	)

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "an empty namespace", input: head + "metadata: {name: a, namespace: \"\", <<: {namespace: ns}}\n"},
			{name: "a null name", input: head + "metadata:\n  name:\n  <<: {name: a}\n"},
			{name: "an empty generateName", input: head + "metadata: {name: a, generateName: \"\", <<: {generateName: g-}}\n"},
			{name: "null metadata", input: head + "metadata:\n" + named},
			{name: "empty metadata", input: head + "metadata: {}\n" + named},
			{name: "metadata with an empty name", input: head + "metadata: {name: \"\"}\n" + named},
			{name: "a null kind", input: "apiVersion: v1\nkind:\nmetadata: {name: a}\n<<: {kind: ConfigMap}\n"},
			{name: "an empty apiVersion", input: "apiVersion: \"\"\nkind: ConfigMap\nmetadata: {name: a}\n<<: {apiVersion: v1}\n"},
			{name: "empty string items", input: list + "items: \"\"\n" + items},
			{name: "empty mapping items", input: list + "items: {}\n" + items},
			{name: "a null name of a List item", input: lostHead + "- {apiVersion: v1, kind: ConfigMap, metadata: {name: , <<: {name: a}}}\n"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "ConfigMap/a")
			})
		}
	})

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name  string
			key   string
			input string
		}{
			{name: "two names for an empty one", key: "metadata.name", input: head + "metadata: {name: \"\", <<: {name: a}, <<: {name: b}}\n"},
			{name: "two metadata for an empty one", key: "metadata", input: head + "metadata: {}\n" + named + "<<: {metadata: {name: b}}\n"},
			{name: "the metadata of a List emptied", key: "metadata", input: list + "metadata: {continue: t}\n<<: {metadata: {}}\nitems: []\n"},
			{name: "a namespace emptied", key: "metadata.namespace", input: head + "metadata: {name: a, namespace: x, <<: {namespace: \"\"}}\n"},
			{name: "labels beside an empty name", key: "metadata", input: head + "metadata: {name: \"\", labels: {x: y}}\n" + named},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertRefuses(t, tt.input, "document 1: "+replaced(tt.key))
			})
		}
	})
}

// The decoder keeps the last of a repeated key, so a second value for what names
// an object takes the place of the first.
func TestParseYAML_RepeatedIdentity(t *testing.T) {
	const head = "apiVersion: v1\nkind: ConfigMap\n"

	t.Run("refused", func(t *testing.T) {
		tests := []struct {
			name  string
			key   string
			input string
			doc   string
		}{
			{name: "name", key: "metadata.name", input: head + "metadata:\n  name: a\n  name: b\n"},
			{name: "namespace", key: "metadata.namespace", input: head + "metadata: {name: a, namespace: x, namespace: z}\n"},
			{name: "generateName", key: "metadata.generateName", input: head + "metadata: {generateName: a-, generateName: b-}\n"},
			{name: "a namespace emptied", key: "metadata.namespace", input: head + "metadata: {name: a, namespace: x, namespace: \"\"}\n"},
			{name: "the first value again after another", key: "metadata.name", input: head + "metadata: {name: a, name: b, name: a}\n"},
			{name: "a later document", key: "metadata.name", input: cmB + "---\n" + head + "metadata: {name: a, name: b}\n", doc: "document 2: "},
			{name: "a List item", key: "metadata.name", input: lostHead + "- {apiVersion: v1, kind: ConfigMap, metadata: {name: a, name: b}}\n"},
			{name: "JSON", key: "metadata.namespace", input: `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a","namespace":"x","namespace":"z"}}`},
			{name: "a JSON List item", key: "metadata.name", input: `{"apiVersion":"v1","kind":"List","items":[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a","name":"b"}}]}`},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if tt.doc == "" {
					tt.doc = "document 1: "
				}
				assertRefuses(t, tt.input, tt.doc+repeated(tt.key))
			})
		}
	})

	t.Run("accepted", func(t *testing.T) {
		tests := []struct {
			name  string
			input string
		}{
			{name: "the same name", input: head + "metadata:\n  name: a\n  name: a\n"},
			{name: "the same name quoted", input: head + "metadata: {name: a, name: \"a\"}\n"},
			{name: "the same namespace", input: head + "metadata: {name: a, namespace: x, namespace: x}\n"},
			{name: "the same generateName", input: head + "metadata: {name: a, generateName: g-, generateName: g-}\n"},
			{name: "an empty namespace filled", input: head + "metadata: {name: a, namespace: \"\", namespace: x}\n"},
			{name: "a null name filled", input: head + "metadata: {name: , name: a}\n"},
			{name: "another key of metadata", input: head + "metadata: {name: a, uid: x, uid: z}\n"},
			{name: "a name elsewhere", input: head + "metadata: {name: a}\nspec: {name: x, name: z}\n"},
			{name: "the same JSON name", input: `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a","name":"a"}}`},
			{name: "empty string items, then items", input: "apiVersion: v1\nkind: List\nitems: \"\"\nitems:\n" + itemA},
			{name: "empty mapping items, then items", input: "apiVersion: v1\nkind: List\nitems: {}\nitems:\n" + itemA},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assertReads(t, tt.input, "ConfigMap/a")
			})
		}
	})
}
