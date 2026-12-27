package dependency_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/internal/printable"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	// The certificate kinds here are not cert-manager's, whose references are
	// built in.
	//
	// kustomizeConfig is a configuration as Kustomize users write it, with keys
	// that have nothing to do with references.
	kustomizeConfig = `
namePrefix: prod-
commonLabels:
  - path: spec/selector
    create: true
nameReference:
  - kind: Issuer
    group: pki.example.com
    version: v1
    fieldSpecs:
      - kind: Certificate
        group: pki.example.com
        version: v1
        path: spec/issuerRef/name
        create: false
  - kind: ClusterIssuer
    group: pki.example.com
    fieldSpecs:
      - kind: Certificate
        group: pki.example.com
        path: spec/issuerRef/name
      - kind: Ingress
        path: metadata/annotations/cert-manager.io\/cluster-issuer
  - kind: Secret
    version: v1
    fieldSpecs:
      - kind: Rollout
        group: argoproj.io
        path: spec/template/spec/containers[]/envFrom[]/secretRef/name
`

	certificates = `
apiVersion: pki.example.com/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec:
  secretName: web-tls
  issuerRef: {name: internal}
---
apiVersion: pki.example.com/v1
kind: Certificate
metadata: {name: api, namespace: pay}
spec:
  issuerRef: {name: public, kind: ClusterIssuer}
---
apiVersion: pki.example.com/v1
kind: Issuer
metadata: {name: internal, namespace: shop}
---
apiVersion: pki.example.com/v1
kind: ClusterIssuer
metadata: {name: public}
`

	rollout = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: checkout, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: app
          image: checkout:1
          envFrom: [{secretRef: {name: checkout-env}}]
---
apiVersion: v1
kind: Secret
metadata: {name: checkout-env, namespace: shop}
`

	clusterIssuerCRD = `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: clusterissuers.pki.example.com}
spec:
  group: pki.example.com
  scope: Cluster
  names: {kind: ClusterIssuer, plural: clusterissuers}
`
)

func loadRules(t *testing.T, config string) []dependency.Rule {
	t.Helper()
	rules, err := dependency.LoadRules(strings.NewReader(config))
	require.NoError(t, err)
	return rules
}

// refsEdges builds manifest with the rules of each config, in order, and returns
// its edges as edgeList writes them.
func refsEdges(t *testing.T, manifest string, configs ...string) []string {
	t.Helper()
	var rules []dependency.Rule
	for _, config := range configs {
		rules = append(rules, loadRules(t, config)...)
	}
	return edgeList(buildYAML(t, manifest, dependency.Options{Rules: rules}))
}

// entry is a configuration with one nameReference entry for target and one field
// spec. target and source are written as the body of a flow mapping.
func entry(target, source string) string {
	return fmt.Sprintf("nameReference:\n- {%s, fieldSpecs: [{%s}]}\n", target, source)
}

// widget is a custom object with the given spec, in namespace shop.
func widget(spec string) string {
	return "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: shop}\nspec: " + spec + "\n"
}

func TestLoadRules(t *testing.T) {
	tests := []struct {
		name   string
		config string
		want   int
	}{
		{name: "a Kustomize file with other keys", config: kustomizeConfig, want: 4},
		{name: "an empty list", config: "nameReference: []\n"},
		{
			name:   "a version and create are ignored",
			config: entry("kind: Secret, version: v9", "kind: Widget, path: spec/a, version: v9, create: true"),
			want:   1,
		},
		{name: "a leading document marker", config: "---\n" + entry("kind: Secret", "kind: Widget, path: a"), want: 1},
		{
			name:   "a comment between two markers",
			config: "---\n# refs\n---\n" + entry("kind: Secret", "kind: Widget, path: a"),
			want:   1,
		},
		{
			name:   "several empty documents first",
			config: "---\n---\nnull\n---\n~\n---\n" + entry("kind: Secret", "kind: Widget, path: a"),
			want:   1,
		},
		{
			name: "quotes and aliases after an empty document",
			config: "---\n# refs\n---\nnameReference:\n" +
				"- {kind: \"true\", fieldSpecs: &specs [{kind: \"123\", path: \"a\"}]}\n" +
				"- {kind: Secret, fieldSpecs: *specs}\n",
			want: 2,
		},
		{name: "JSON", config: `{"nameReference":[{"kind":"Secret","fieldSpecs":[{"kind":"W","path":"a"}]}]}`, want: 1},
		{
			name:   "empty documents after the list",
			config: entry("kind: Secret", "kind: Widget, path: a") + "---\n# end\n---\nnull\n---\n~\n",
			want:   1,
		},
		{
			name:   "empty documents on both sides",
			config: "---\n---\nnull\n---\n" + entry("kind: Secret", "kind: Widget, path: a") + "---\n---\n~\n",
			want:   1,
		},
		{name: "an end marker", config: entry("kind: Secret", "kind: Widget, path: a") + "...\n", want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Len(t, loadRules(t, tt.config), tt.want)
		})
	}
}

func TestLoadRules_Errors(t *testing.T) {
	const (
		at   = `nameReference[0] (kind "Secret"): fieldSpecs[0]: `
		more = "it holds more than one YAML document"
	)
	path := func(p string) string { return entry("kind: Secret", "kind: Widget, path: '"+p+"'") }
	list := entry("kind: Secret", "kind: Widget, path: a")
	tests := []struct {
		name   string
		config string
		want   string
	}{
		{name: "not YAML", config: "nameReference: [\n", want: "invalid YAML: "},
		{name: "a list at the top", config: "- a\n", want: "the document has a value of the wrong type (array)"},
		{name: "a mapping for the list", config: "nameReference: {}\n", want: "nameReference has a value of the wrong type (object)"},
		{name: "an empty file", config: "", want: "no nameReference list"},
		{name: "no nameReference", config: "namePrefix: a-\n", want: "no nameReference list"},
		{name: "a null nameReference", config: "nameReference:\n", want: "no nameReference list"},
		{name: "only empty documents", config: "---\n---\n# end\n", want: "no nameReference list"},
		{
			name:   "the list in a second document that is not empty",
			config: "---\n---\nnamePrefix: a-\n---\nnameReference: []\n",
			want:   "no nameReference list",
		},
		{name: "not YAML after an empty document", config: "---\n---\nnameReference: [\n", want: "invalid YAML: "},
		{
			name:   "an entry without kind",
			config: "nameReference:\n- {kind: Secret, fieldSpecs: [{kind: W, path: a}]}\n- {group: g}\n",
			want:   "nameReference[1]: no kind",
		},
		{
			name:   "an entry without fieldSpecs",
			config: "nameReference:\n- {kind: Secret}\n",
			want:   `nameReference[0] (kind "Secret"): no fieldSpecs`,
		},
		{
			name:   "an entry with empty fieldSpecs",
			config: "nameReference:\n- {kind: Secret, fieldSpecs: []}\n",
			want:   `nameReference[0] (kind "Secret"): no fieldSpecs`,
		},
		{name: "a field spec without path", config: entry("kind: Secret", "kind: Widget"), want: at + "no path"},
		{name: "a field spec without kind", config: entry("kind: Secret", "path: a"), want: at + "no kind"},
		{name: "a leading slash", config: path("/a"), want: at + `path "/a" has an empty segment`},
		{name: "a trailing slash", config: path("a/"), want: at + `path "a/" has an empty segment`},
		{name: "a double slash", config: path("a//b"), want: at + `path "a//b" has an empty segment`},
		{name: "a segment of only []", config: path("a/[]"), want: at + `path "a/[]" has an empty segment`},
		{
			name:   "a second field spec",
			config: "nameReference:\n- {kind: Secret, fieldSpecs: [{kind: W, path: a}, {kind: W}]}\n",
			want:   `fieldSpecs[1]: no path`,
		},
		{name: "a second document", config: list + "---\n" + list, want: more},
		{name: "a second document after empty ones", config: "---\n---\n" + list + "---\n---\n" + list, want: more},
		{name: "a second document that is a scalar", config: list + "---\nx\n", want: more},
		{name: "a third document", config: list + "---\n---\n---\nnameReference: []\n", want: more},
		{name: "a later document that is not YAML", config: list + "---\n[\n", want: "yaml: line "},
		{name: "not YAML after empty documents on both sides", config: "---\n---\n" + list + "---\n---\n[\n", want: "yaml: line "},
		{name: "a key written twice", config: "nameReference: []\n" + list, want: `mapping key "nameReference" already defined`},
		{name: "a key written twice later", config: list + "---\na: 1\na: 2\n", want: `mapping key "a" already defined`},
		{name: "a bad list ahead of a second document", config: "nameReference: [{group: g}]\n---\n" + list, want: "nameReference[0]: no kind"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules, err := dependency.LoadRules(strings.NewReader(tt.config))

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Nil(t, rules)
		})
	}

	t.Run("a reader that fails", func(t *testing.T) {
		cause := errors.New("the disk is gone")

		_, err := dependency.LoadRules(iotest.ErrReader(cause))

		assert.ErrorIs(t, err, cause)
	})

	t.Run("text of the file is quoted", func(t *testing.T) {
		for _, config := range []string{
			`nameReference: [{kind: "a\nb\e", fieldSpecs: []}]`,
			`nameReference: [{kind: S, fieldSpecs: [{kind: W, path: "a\e\n//"}]}]`,
			"nameReference: *a\u009b\n",
			"nameReference: []\n---\n!!int \"a\\e\\nb\"\n",
		} {
			_, err := dependency.LoadRules(strings.NewReader(config))

			require.Error(t, err)
			assert.NotContains(t, err.Error(), "\n")
			assert.NotContains(t, err.Error(), "\x1b")
			assert.NotContains(t, err.Error(), "\u009b")
		}
	})
}

func TestRefs_CertificatesAndRollout(t *testing.T) {
	manifest := certificates + "---" + rollout

	t.Run("the rules add the edges", func(t *testing.T) {
		assert.Equal(t, []string{
			"pay/Certificate.pki.example.com/api -issuerRef-> default/ClusterIssuer.pki.example.com/public",
			"shop/Certificate.pki.example.com/web -issuerRef-> shop/Issuer.pki.example.com/internal",
			// The pod template is read without a rule, so the file adds nothing here.
			"shop/Rollout.argoproj.io/checkout -envFrom-> shop/Secret/checkout-env",
		}, refsEdges(t, manifest, kustomizeConfig))
	})

	t.Run("without them only the pod template is read", func(t *testing.T) {
		assert.Equal(t, []string{"shop/Rollout.argoproj.io/checkout -envFrom-> shop/Secret/checkout-env"},
			edgeList(buildYAML(t, manifest, dependency.Options{})))
	})

	t.Run("every format", func(t *testing.T) {
		g := buildYAML(t, manifest+"---"+clusterIssuerCRD, dependency.Options{Rules: loadRules(t, kustomizeConfig)})

		// Mermaid writes a kind without its group.
		assertInEveryFormat(t, g, "web", "api", "internal", "public", "checkout", "checkout-env")
	})
}

func TestRefs_ClusterIssuerAnnotation(t *testing.T) {
	manifest := `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: web
  annotations: {cert-manager.io/cluster-issuer: public}
---
apiVersion: pki.example.com/v1
kind: ClusterIssuer
metadata: {name: public}
`
	assert.Equal(t,
		[]string{"default/Ingress/web -cert-manager.io/cluster-issuer-> default/ClusterIssuer.pki.example.com/public"},
		refsEdges(t, manifest, kustomizeConfig))
	assert.Empty(t, refsEdges(t, strings.Replace(manifest, "cert-manager.io/cluster-issuer", "other", 1), kustomizeConfig))
}

func TestRefs_Sources(t *testing.T) {
	manifest := widget("{secretName: s}") + "---\napiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: shop}\n"
	edge := []string{"shop/Widget.example.com/w -secretName-> shop/Secret/s"}
	tests := []struct {
		name   string
		source string
		want   []string
	}{
		{name: "any group when none is given", source: "kind: Widget", want: edge},
		{name: "the given group", source: "kind: Widget, group: example.com", want: edge},
		{name: "another group", source: "kind: Widget, group: other.io"},
		{name: "another kind", source: "kind: Gadget, group: example.com"},
		{name: "a kind in another case", source: "kind: widget"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, refsEdges(t, manifest, entry("kind: Secret", tt.source+", path: spec/secretName")))
		})
	}
}

func TestRefs_PathsAndValues(t *testing.T) {
	to := func(reason string, names ...string) []string {
		var edges []string
		for _, name := range names {
			edges = append(edges, "shop/Widget.example.com/w -"+reason+"-> shop/Secret/"+name)
		}
		return edges
	}
	tests := []struct {
		name string
		path string
		spec string
		want []string
	}{
		{name: "a string", path: "spec/ref", spec: "{ref: a}", want: to("ref", "a")},
		{name: "a mapping with a name", path: "spec/ref", spec: "{ref: {name: a}}", want: to("ref", "a")},
		{name: "a name at the end of the path", path: "spec/ref/name", spec: "{ref: {name: a}}", want: to("ref", "a")},
		{name: "lists on the way", path: "spec/a/b/c", spec: "{a: [{b: [{c: x}, {c: w}]}, {b: {c: z}}]}", want: to("c", "x", "w", "z")},
		{name: "a list marked", path: "spec/refs[]/name", spec: "{refs: [{name: a}, {name: b}]}", want: to("refs", "a", "b")},
		{name: "a list of strings at the end", path: "spec/refs", spec: "{refs: [a, b]}", want: to("refs", "a", "b")},
		{name: "a list of mappings at the end", path: "spec/refs[]", spec: "{refs: [{name: a}, [{name: b}]]}", want: to("refs", "a", "b")},
		{name: "an escaped slash", path: `spec/a.io\/b`, spec: "{a.io/b: x}", want: to("a.io/b", "x")},
		{name: "a backslash that escapes nothing", path: `spec/a\b`, spec: `{'a\b': x}`, want: to(`a\b`, "x")},
		{name: "name is the only segment", path: "name", spec: "{}"},
		{name: "an empty string", path: "spec/ref", spec: `{ref: ""}`},
		{name: "a number", path: "spec/ref", spec: "{ref: 7}"},
		{name: "a mapping without a name", path: "spec/ref", spec: "{ref: {key: a}}"},
		{name: "a mapping with a number for a name", path: "spec/ref", spec: "{ref: {name: 7}}"},
		{name: "a path that is not there", path: "spec/a/b", spec: "{a: x}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := entry("kind: Secret", "kind: Widget, path: '"+tt.path+"'")

			assert.ElementsMatch(t, tt.want, refsEdges(t, widget(tt.spec), config))
		})
	}
}

func TestRefs_Reason(t *testing.T) {
	for path, want := range map[string]string{
		"spec/issuerRef/name": "issuerRef",
		"spec/secretName":     "secretName",
		"spec/name":           "spec",
		"spec/refs[]/name":    "refs",
	} {
		t.Run(path, func(t *testing.T) {
			manifest := widget("{issuerRef: {name: a}, secretName: a, name: a, refs: [{name: a}]}")

			edges := refsEdges(t, manifest, entry("kind: Secret", "kind: Widget, path: '"+path+"'"))

			assert.Equal(t, []string{"shop/Widget.example.com/w -" + want + "-> shop/Secret/a"}, edges)
		})
	}
}

// What is written next to the name says where the target is and what it is.
func TestRefs_Siblings(t *testing.T) {
	const (
		grouped   = "kind: Issuer, group: cert-manager.io"
		groupless = "kind: Issuer"
	)
	from := "shop/Widget.example.com/w -ref-> "
	tests := []struct {
		name   string
		target string
		ref    string
		want   string
	}{
		{name: "nothing written", target: grouped, ref: "{name: a}", want: "shop/Issuer.cert-manager.io/a"},
		{name: "a namespace", target: grouped, ref: "{name: a, namespace: ops}", want: "ops/Issuer.cert-manager.io/a"},
		{name: "a namespace that is not a string", target: grouped, ref: "{name: a, namespace: 3}", want: "shop/Issuer.cert-manager.io/a"},
		{name: "the same kind", target: grouped, ref: "{name: a, kind: Issuer}", want: "shop/Issuer.cert-manager.io/a"},
		{name: "an empty kind", target: grouped, ref: `{name: a, kind: ""}`, want: "shop/Issuer.cert-manager.io/a"},
		{name: "another kind", target: grouped, ref: "{name: a, kind: ClusterIssuer}"},
		{name: "a kind that is not a string", target: grouped, ref: "{name: a, kind: {name: Issuer}}"},
		{name: "the same group", target: grouped, ref: "{name: a, group: cert-manager.io}", want: "shop/Issuer.cert-manager.io/a"},
		{name: "the same apiVersion", target: grouped, ref: "{name: a, apiVersion: cert-manager.io/v1}", want: "shop/Issuer.cert-manager.io/a"},
		{name: "another group", target: grouped, ref: "{name: a, kind: Issuer, group: awspca.cert-manager.io}"},
		{name: "another apiGroup", target: grouped, ref: "{name: a, apiGroup: other.io}"},
		{name: "another apiVersion", target: grouped, ref: "{name: a, apiVersion: other.io/v1}"},
		{name: "an empty group is not written", target: grouped, ref: `{name: a, group: ""}`, want: "shop/Issuer.cert-manager.io/a"},
		{name: "an empty group with the same kind", target: grouped, ref: `{name: a, kind: Issuer, group: ""}`, want: "shop/Issuer.cert-manager.io/a"},
		{name: "an empty group with another kind", target: grouped, ref: `{name: a, kind: ClusterIssuer, group: ""}`},
		{name: "an empty apiGroup is the core group", target: grouped, ref: `{name: a, apiGroup: ""}`},
		{name: "apiVersion v1 is the core group", target: grouped, ref: "{name: a, apiVersion: v1}"},
		{name: "an empty group before another apiVersion", target: grouped, ref: `{name: a, group: "", apiVersion: other.io/v1}`},
		{name: "an empty group before another apiGroup", target: grouped, ref: `{name: a, group: "", apiGroup: other.io}`},
		{
			name: "an empty group before the same apiVersion", target: grouped,
			ref: `{name: a, group: "", apiVersion: cert-manager.io/v1}`, want: "shop/Issuer.cert-manager.io/a",
		},
		{name: "an empty group where the entry gives none", target: groupless, ref: `{name: a, group: ""}`, want: "shop/Issuer/a"},
		{name: "a group that is not a string", target: grouped, ref: "{name: a, group: 1}"},
		{name: "a written group where the entry gives none", target: groupless, ref: "{name: a, group: other.io}", want: "shop/Issuer.other.io/a"},
		{name: "a written apiVersion where the entry gives none", target: groupless, ref: "{name: a, apiVersion: other.io/v1}", want: "shop/Issuer.other.io/a"},
		{name: "no group at all", target: groupless, ref: "{name: a}", want: "shop/Issuer/a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var want []string
			if tt.want != "" {
				want = []string{from + tt.want}
			}

			edges := refsEdges(t, widget("{ref: "+tt.ref+"}"), entry(tt.target, "kind: Widget, path: spec/ref"))

			assert.Equal(t, want, edges)
		})
	}
}

// Without a group the target is whichever declared object has the kind and name,
// and with one it is that group's only.
func TestRefs_TargetGroup(t *testing.T) {
	manifest := widget("{ref: a}") +
		"---\napiVersion: other.io/v1\nkind: Issuer\nmetadata: {name: a, namespace: shop}\n"

	assert.Equal(t, []string{"shop/Widget.example.com/w -ref-> shop/Issuer.other.io/a"},
		refsEdges(t, manifest, entry("kind: Issuer", "kind: Widget, path: spec/ref")))
	assert.Equal(t, []string{"shop/Widget.example.com/w -ref-> shop/Issuer.cert-manager.io/a"},
		refsEdges(t, manifest, entry("kind: Issuer, group: cert-manager.io", "kind: Widget, path: spec/ref")))
}

// Of the rules that share a source and a path, a reference uses the first that
// agrees with what is written next to the name.
func TestRefs_FirstRuleWins(t *testing.T) {
	const (
		source = "kind: Certificate, group: pki.example.com, path: spec/issuerRef/name"
		from   = "shop/Certificate.pki.example.com/web -issuerRef-> "
	)
	issuer := entry("kind: Issuer, group: pki.example.com", source)
	cluster := entry("kind: ClusterIssuer, group: pki.example.com", source)
	oneFile := func(first, second string) string { return first + strings.TrimPrefix(second, "nameReference:\n") }
	certificate := func(ref string) string {
		return "apiVersion: pki.example.com/v1\nkind: Certificate\nmetadata: {name: web, namespace: shop}\n" +
			"spec: {issuerRef: " + ref + "}\n"
	}
	toIssuer := []string{from + "shop/Issuer.pki.example.com/a"}
	toCluster := []string{from + "shop/ClusterIssuer.pki.example.com/a"}
	tests := []struct {
		name    string
		ref     string
		configs []string
		want    []string
	}{
		{name: "Issuer first", ref: "{name: a}", configs: []string{oneFile(issuer, cluster)}, want: toIssuer},
		{name: "ClusterIssuer first", ref: "{name: a}", configs: []string{oneFile(cluster, issuer)}, want: toCluster},
		{name: "two files, Issuer first", ref: "{name: a}", configs: []string{issuer, cluster}, want: toIssuer},
		{name: "two files, ClusterIssuer first", ref: "{name: a}", configs: []string{cluster, issuer}, want: toCluster},
		{name: "a written kind picks the second", ref: "{name: a, kind: ClusterIssuer}", configs: []string{issuer, cluster}, want: toCluster},
		{name: "a written kind picks the first", ref: "{name: a, kind: Issuer}", configs: []string{issuer, cluster}, want: toIssuer},
		{name: "an empty kind is none", ref: `{name: a, kind: ""}`, configs: []string{issuer, cluster}, want: toIssuer},
		{name: "a kind of neither", ref: "{name: a, kind: Vault}", configs: []string{issuer, cluster}},
		{
			name:    "the first refuses the group and the second takes it",
			ref:     "{name: a, group: other.io}",
			configs: []string{issuer, entry("kind: ClusterIssuer, group: other.io", source)},
			want:    []string{from + "shop/ClusterIssuer.other.io/a"},
		},
		{
			name:    "both refuse the group",
			ref:     "{name: a, group: third.io}",
			configs: []string{issuer, entry("kind: ClusterIssuer, group: other.io", source)},
		},
		{
			name:    "two groups with one kind, and only the kind written",
			ref:     "{name: a, kind: Issuer}",
			configs: []string{issuer, entry("kind: Issuer, group: other.io", source)},
			want:    toIssuer,
		},
		{
			name:    "two groups with one kind, and the second written",
			ref:     "{name: a, kind: Issuer, group: other.io}",
			configs: []string{issuer, entry("kind: Issuer, group: other.io", source)},
			want:    []string{from + "shop/Issuer.other.io/a"},
		},
		{
			name: "a source without a group is the same source",
			ref:  "{name: a}",
			configs: []string{
				entry("kind: Issuer, group: pki.example.com", "kind: Certificate, path: spec/issuerRef/name"), cluster,
			},
			want: toIssuer,
		},
		{
			name: "a source of another group does not count",
			ref:  "{name: a}",
			configs: []string{
				entry("kind: Issuer", "kind: Certificate, group: other.io, path: spec/issuerRef/name"), cluster,
			},
			want: toCluster,
		},
		{
			name: "a rule with another path does not count",
			ref:  "{name: a}",
			configs: []string{
				entry("kind: Secret", "kind: Certificate, path: spec/secretName"), cluster,
			},
			want: toCluster,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, refsEdges(t, certificate(tt.ref), tt.configs...))
		})
	}

	t.Run("each element of a list on its own", func(t *testing.T) {
		list := func(target string) string { return entry(target, "kind: Widget, path: 'spec/refs[]/name'") }

		edges := refsEdges(t, widget("{refs: [{name: a}, {name: b, kind: ConfigMap}]}"),
			list("kind: Secret"), list("kind: ConfigMap"))

		assert.Equal(t, []string{
			"shop/Widget.example.com/w -refs-> shop/ConfigMap/b",
			"shop/Widget.example.com/w -refs-> shop/Secret/a",
		}, edges)
	})
}

// What is next to a field other than "name" describes something else, except
// for the namespace and whether the reference is optional.
func TestRefs_OtherFields(t *testing.T) {
	const object = "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: shop}\n"
	const from = "shop/Widget.example.com/w "
	tests := []struct {
		name string
		path string
		body string
		want string
	}{
		{
			name: "a kind and groups that are not the target's", path: "spec/secretName",
			body: "spec: {secretName: a, kind: Opaque, group: x.io, apiGroup: y.io, apiVersion: z.io/v1}",
			want: "-secretName-> shop/Secret/a",
		},
		{
			name: "a list of strings", path: "spec/secrets", body: "spec: {secrets: [a], kind: Opaque}",
			want: "-secrets-> shop/Secret/a",
		},
		{
			name: "a namespace", path: "spec/secretName", body: "spec: {secretName: a, namespace: ops}",
			want: "-secretName-> ops/Secret/a",
		},
		{
			name: "optional", path: "spec/secretName", body: "spec: {secretName: a, optional: true}",
			want: "-secretName?-> shop/Secret/a",
		},
		{
			name: "optional beside a name", path: "spec/ref/name", body: "spec: {ref: {name: a, optional: true}}",
			want: "-ref?-> shop/Secret/a",
		},
		{
			name: "optional in a mapping at the path", path: "spec/ref", body: "spec: {ref: {name: a, optional: true}}",
			want: "-ref?-> shop/Secret/a",
		},
		{
			name: "optional that is false", path: "spec/secretName", body: "spec: {secretName: a, optional: false}",
			want: "-secretName-> shop/Secret/a",
		},
		{name: "a kind beside a name", path: "spec/ref/name", body: "spec: {ref: {name: a, kind: Opaque}}"},
		{
			name: "the top of the object", path: "secretName", body: "secretName: a\nnamespace: ops\noptional: true",
			want: "-secretName-> shop/Secret/a",
		},
		{
			name: "a list at the top of the object", path: "secrets", body: "secrets: [a]\noptional: true",
			want: "-secrets-> shop/Secret/a",
		},
		{
			name: "a mapping at the top counts whole", path: "ref",
			body: "ref: {name: a, namespace: ops, optional: true}",
			want: "-ref?-> ops/Secret/a",
		},
		{name: "a mapping at the top with another kind", path: "ref", body: "ref: {name: a, kind: Opaque}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var want []string
			if tt.want != "" {
				want = []string{from + tt.want}
			}

			edges := refsEdges(t, object+tt.body+"\n", entry("kind: Secret", "kind: Widget, path: "+tt.path))

			assert.Equal(t, want, edges)
		})
	}
}

// A rule of a file adds nothing to a link that a built-in rule makes, also when
// its reason has another name.
func TestRefs_WithBuiltInRules(t *testing.T) {
	manifest := `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec:
  template:
    spec:
      serviceAccountName: app
      containers: [{name: a, envFrom: [{secretRef: {name: s, optional: true}}]}]
`
	config := func(path string) string {
		return entry("kind: ServiceAccount", "kind: Deployment, path: "+path)
	}

	assert.Equal(t, []string{
		"default/Deployment/web -envFrom?-> default/Secret/s",
		"default/Deployment/web -serviceAccount-> default/ServiceAccount/app",
	}, refsEdges(t, manifest, config("spec/template/spec/serviceAccountName")))
}

// Where X ends in "name", as "spec/name" does, the rules for X and "X/name" can
// read one string. It links once, by the first rule that agrees.
func TestRefs_NameOfAName(t *testing.T) {
	const (
		short = "kind: Widget, path: spec/name"
		long  = "kind: Widget, path: spec/name/name"
		from  = "shop/Widget.example.com/w "
	)
	secret, configMap := entry("kind: Secret", short), entry("kind: ConfigMap", long)
	toSecret := []string{from + "-spec-> shop/Secret/a"}
	toConfigMap := []string{from + "-name-> shop/ConfigMap/a"}
	tests := []struct {
		name    string
		spec    string
		configs []string
		want    []string
	}{
		{name: "X first", spec: "{name: {name: a}}", configs: []string{secret, configMap}, want: toSecret},
		{name: "X/name first", spec: "{name: {name: a}}", configs: []string{configMap, secret}, want: toConfigMap},
		{name: "a list of mappings", spec: "{name: [{name: a}]}", configs: []string{secret, configMap}, want: toSecret},
		{
			name: "the first disagrees", spec: "{name: {name: a, kind: ConfigMap}}",
			configs: []string{secret, configMap}, want: toConfigMap,
		},
		{name: "a string at X", spec: "{name: a}", configs: []string{secret, configMap}, want: toSecret},
		{
			name: "the same name in two mappings", spec: "{a: {name: a}, b: {name: a}}",
			configs: []string{
				entry("kind: Secret", "kind: Widget, path: spec/a/name"),
				entry("kind: ConfigMap", "kind: Widget, path: spec/b/name"),
			},
			want: []string{from + "-b-> shop/ConfigMap/a", from + "-a-> shop/Secret/a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, refsEdges(t, widget(tt.spec), tt.configs...))
		})
	}
}

// A rule for "X" takes nothing from one for "X/name" that reaches a name the
// first cannot, in a mapping or a list.
func TestRefs_NameInAName(t *testing.T) {
	const from = "shop/Widget.example.com/w -ref-> "
	secret := entry("kind: Secret", "kind: Widget, path: spec/ref")
	configMap := entry("kind: ConfigMap", "kind: Widget, path: spec/ref/name")
	tests := []struct {
		name    string
		spec    string
		configs []string
		want    []string
	}{
		{
			name: "X first", spec: "{ref: {name: {name: a}}}",
			configs: []string{secret, configMap}, want: []string{from + "shop/ConfigMap/a"},
		},
		{
			name: "X/name first", spec: "{ref: {name: {name: a}}}",
			configs: []string{configMap, secret}, want: []string{from + "shop/ConfigMap/a"},
		},
		{
			name: "a list of strings under name", spec: "{ref: {name: [a, b]}}",
			configs: []string{secret, configMap}, want: []string{from + "shop/ConfigMap/a", from + "shop/ConfigMap/b"},
		},
		{
			name: "a list of mappings under name", spec: "{ref: {name: [{name: a}]}}",
			configs: []string{secret, configMap}, want: []string{from + "shop/ConfigMap/a"},
		},
		{name: "X alone does not reach it", spec: "{ref: {name: {name: a}}}", configs: []string{secret}},
		{
			name: "no rule agrees", spec: "{ref: {name: {name: a, kind: Vault}}}",
			configs: []string{secret, configMap},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, refsEdges(t, widget(tt.spec), tt.configs...))
		})
	}
}

// The order of the rules decides between those that read one name, also where
// their paths differ by a "name" or two.
func TestRefs_FileOrderAcrossPaths(t *testing.T) {
	const (
		short = "kind: Widget, path: spec/ref/name"
		long  = "kind: Widget, path: spec/ref/name/name"
		from  = "shop/Widget.example.com/w "
	)
	bar := entry("kind: Bar", short)
	early := entry("kind: Foo, group: a.io", long)
	late := entry("kind: Foo, group: b.io", short)
	oneFile := func(configs ...string) string {
		for i := 1; i < len(configs); i++ {
			configs[i] = strings.TrimPrefix(configs[i], "nameReference:\n")
		}
		return strings.Join(configs, "")
	}
	const spec = "{ref: {name: {name: a, kind: Foo}}}"
	tests := []struct {
		name    string
		spec    string
		configs []string
		want    []string
	}{
		{
			name: "the longer path is earlier", spec: spec,
			configs: []string{oneFile(bar, early, late)}, want: []string{from + "-name-> shop/Foo.a.io/a"},
		},
		{
			name: "in files of their own", spec: spec,
			configs: []string{bar, early, late}, want: []string{from + "-name-> shop/Foo.a.io/a"},
		},
		{
			name: "the shorter path is earlier", spec: spec,
			configs: []string{oneFile(bar, late, early)}, want: []string{from + "-ref-> shop/Foo.b.io/a"},
		},
		{
			name: "no rule agrees", spec: "{ref: {name: {name: a, kind: Vault}}}",
			configs: []string{bar, early, late},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, refsEdges(t, widget(tt.spec), tt.configs...))
		})
	}
}

// A name that is not in a "name" field is told apart by its place, so that each
// element of a list goes to the first rule, and a name written twice still does.
func TestRefs_FirstRuleWinsOutsideName(t *testing.T) {
	const from = "shop/Widget.example.com/w "
	tests := []struct {
		name string
		path string
		spec string
		want []string
	}{
		{
			name: "a field", path: "spec/secretName", spec: "{secretName: a}",
			want: []string{from + "-secretName-> shop/Secret/a"},
		},
		{
			name: "a list of strings", path: "spec/secrets", spec: "{secrets: [a, b, a]}",
			want: []string{from + "-secrets-> shop/Secret/a", from + "-secrets-> shop/Secret/b"},
		},
		{
			name: "lists in a list", path: "spec/sets/secrets", spec: "{sets: [{secrets: [a]}, {secrets: [b]}]}",
			want: []string{from + "-secrets-> shop/Secret/a", from + "-secrets-> shop/Secret/b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			edges := refsEdges(t, widget(tt.spec),
				entry("kind: Secret", "kind: Widget, path: "+tt.path),
				entry("kind: ConfigMap", "kind: Widget, path: "+tt.path))

			assert.Equal(t, tt.want, edges)
		})
	}
}

// The lines of a TypeError are the layout of its message, so they stay, and the
// line numbers are those of the file.
func TestRefs_DuplicateKeyLines(t *testing.T) {
	const twice = "nameReference: []\nnameReference: []\n"
	tests := []struct {
		name   string
		config string
		want   string
	}{
		{name: "on its own", config: twice, want: "line 2: mapping key \"nameReference\" already defined at line 1"},
		{
			name: "after empty documents", config: "---\n---\n" + twice,
			want: "line 4: mapping key \"nameReference\" already defined at line 3",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := dependency.LoadRules(strings.NewReader(tt.config))

			assert.EqualError(t, err, "yaml: unmarshal errors:\n  "+tt.want)
		})
	}
}

// The reason is a part of a path in a file, so no output may let it break its
// syntax or reach a terminal as it is.
func TestRefs_ReasonInEveryFormat(t *testing.T) {
	const reason = "a\"|<b>`\\\n```%%{\x1b\u009b\u202e"
	encoded, err := json.Marshal(map[string]any{"nameReference": []any{map[string]any{
		"kind":       "Secret",
		"fieldSpecs": []any{map[string]any{"kind": "Widget", "path": "spec/" + reason}},
	}}})
	require.NoError(t, err)
	spec, err := json.Marshal(map[string]any{reason: "s"})
	require.NoError(t, err)
	// JSON leaves these two as they are, and YAML refuses the first raw.
	escape := strings.NewReplacer("\u009b", `\u009b`, "\u202e", `\u202e`)

	g := buildYAML(t, widget(escape.Replace(string(spec))), dependency.Options{Rules: loadRules(t, escape.Replace(string(encoded)))})
	require.Len(t, g.Edges, 1)
	require.Equal(t, reason, g.Edges[0].Reasons[0].Name)

	escaped := printable.Text(reason)
	assertPrintable := func(t *testing.T, output string) {
		t.Helper()
		for _, raw := range []string{"\x1b", "\u009b", "\u202e"} {
			assert.NotContains(t, output, raw)
		}
	}

	t.Run("tree", func(t *testing.T) {
		tree := dependency.GenerateTree(g, dependency.TreeOptions{})

		assertPrintable(t, tree)
		assert.Contains(t, tree, escaped+"\n")
		assert.Equal(t, 4, strings.Count(tree, "\n"), tree)
	})

	t.Run("DOT", func(t *testing.T) {
		dot := dependency.GenerateDOT(g)

		assertPrintable(t, dot)
		assert.Contains(t, dot, "[tooltip=\"a\\\"|<b>`\\\\\\\\n```%%{\\\\x1b\\\\u009b\\\\u202e\"];\n")
	})

	t.Run("Mermaid", func(t *testing.T) {
		mermaid := dependency.GenerateMermaid(g)

		assertPrintable(t, mermaid)
		assert.NotContains(t, mermaid, "```")
	})

	t.Run("JSON", func(t *testing.T) {
		output := dependency.GenerateJSON(g)

		assertPrintable(t, output)
		var doc dependency.JSONGraph
		require.NoError(t, json.Unmarshal([]byte(output), &doc))
		require.Len(t, doc.Edges, 1)
		assert.Equal(t, reason, doc.Edges[0].Reason)
	})

	t.Run("images", func(t *testing.T) {
		if !graphvizInstalled() {
			t.Skip("graphviz not installed")
		}
		for _, format := range []string{"svg", "png"} {
			image, err := dependency.RenderImage(t.Context(), g, format)

			require.NoError(t, err, format)
			assert.NotEmpty(t, image, format)
			if format == "svg" {
				assertPrintable(t, string(image))
				assert.NotContains(t, string(image), "<b>")
			}
		}
	})

	diff := dependency.Compare(nil, g)

	t.Run("diff text", func(t *testing.T) {
		text := diff.Text()

		assertPrintable(t, text)
		assert.Contains(t, text, "("+escaped+")\n")
		assert.Equal(t, 3, strings.Count(text, "\n"), text)
	})

	t.Run("diff JSON", func(t *testing.T) {
		output := diff.JSON()

		assertPrintable(t, output)
		var doc struct {
			Links struct{ Added []struct{ Reason string } }
		}
		require.NoError(t, json.Unmarshal([]byte(output), &doc))
		require.Len(t, doc.Links.Added, 1)
		assert.Equal(t, reason, doc.Links.Added[0].Reason)
	})

	t.Run("diff Markdown", func(t *testing.T) {
		markdown := diff.Markdown()

		assertPrintable(t, markdown)
		assert.Contains(t, markdown, "| `a\"\\x7c<b>\\x60\\\\n\\x60\\x60\\x60%%{")
		// The fence of the diagram and no other.
		assert.Equal(t, 2, strings.Count(markdown, "```"), markdown)
		for line := range strings.Lines(markdown) {
			if strings.HasPrefix(line, "| + link") {
				assert.Equal(t, 5, strings.Count(line, "|"), line)
			}
		}
	})
}

// cert-manager's empty "group" is passed over in a copy of the reference.
func TestRefs_EmptyGroupLeavesTheInput(t *testing.T) {
	manifest := widget(`{ref: {name: a, group: ""}}`)
	objs := parseAll(t, manifest)
	rules := loadRules(t, entry("kind: Issuer, group: pki.example.com", "kind: Widget, path: spec/ref/name"))

	g := dependency.Build(objs, dependency.Options{Rules: rules})

	require.Equal(t, []string{"shop/Widget.example.com/w -ref-> shop/Issuer.pki.example.com/a"}, edgeList(g))
	assert.Equal(t, parseAll(t, manifest), objs)
}

func TestRuleKinds(t *testing.T) {
	gk := func(group, kind string) schema.GroupKind { return schema.GroupKind{Group: group, Kind: kind} }
	tests := []struct {
		name    string
		configs []string
		want    []schema.GroupKind
	}{
		{name: "no rules"},
		{name: "an empty list", configs: []string{"nameReference: []\n"}},
		{
			name:    "sources and targets, each once, by group and kind",
			configs: []string{kustomizeConfig},
			want: []schema.GroupKind{
				gk("", "Ingress"), gk("", "Secret"), gk("argoproj.io", "Rollout"),
				gk("pki.example.com", "Certificate"), gk("pki.example.com", "ClusterIssuer"),
				gk("pki.example.com", "Issuer"),
			},
		},
		{
			name: "a kind with and without its group",
			configs: []string{
				entry("kind: Issuer", "kind: Certificate, path: spec/a"),
				entry("kind: Issuer, group: pki.example.com", "kind: Certificate, group: pki.example.com, path: spec/b"),
			},
			want: []schema.GroupKind{
				gk("", "Certificate"), gk("", "Issuer"),
				gk("pki.example.com", "Certificate"), gk("pki.example.com", "Issuer"),
			},
		},
		{
			name:    "a source that is also a target",
			configs: []string{entry("kind: Widget", "kind: Widget, path: spec/next")},
			want:    []schema.GroupKind{gk("", "Widget")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var rules []dependency.Rule
			for _, config := range tt.configs {
				rules = append(rules, loadRules(t, config)...)
			}

			assert.Equal(t, tt.want, dependency.RuleKinds(rules))
		})
	}
}

func TestRefs_SourcesOutside(t *testing.T) {
	rules := loadRules(t, kustomizeConfig)
	kinds := []schema.GroupKind{
		{Group: "networking.k8s.io", Kind: "Ingress"},
		{Group: "other.io", Kind: "Rollout"},
	}

	assert.Equal(t, []string{"Certificate.pki.example.com", "Rollout.argoproj.io"},
		dependency.SourcesOutside(rules, kinds))
	assert.Empty(t, dependency.SourcesOutside(rules, append(kinds,
		schema.GroupKind{Group: "pki.example.com", Kind: "Certificate"},
		schema.GroupKind{Group: "argoproj.io", Kind: "Rollout"})))
	assert.Empty(t, dependency.SourcesOutside(nil, kinds))
}

func TestScope_FromCRD(t *testing.T) {
	const two = `
apiVersion: pki.example.com/v1
kind: Certificate
metadata: {name: a, namespace: shop}
spec: {issuerRef: {name: public, kind: ClusterIssuer}}
---
apiVersion: pki.example.com/v1
kind: Certificate
metadata: {name: b, namespace: pay}
spec: {issuerRef: {name: public, kind: ClusterIssuer}}
---
apiVersion: pki.example.com/v1
kind: ClusterIssuer
metadata: {name: public}
`
	const id = "ClusterIssuer.pki.example.com/public"
	cluster := []string{
		"pay/Certificate.pki.example.com/b -issuerRef-> " + id,
		"shop/Certificate.pki.example.com/a -issuerRef-> " + id,
	}
	namespaced := []string{
		"pay/Certificate.pki.example.com/b -issuerRef-> default/" + id,
		"shop/Certificate.pki.example.com/a -issuerRef-> default/" + id,
	}
	tests := []struct {
		name string
		crd  string
		want []string
	}{
		{name: "scope Cluster", crd: clusterIssuerCRD, want: cluster},
		{name: "no CRD", want: namespaced},
		{name: "scope Namespaced", crd: strings.Replace(clusterIssuerCRD, "scope: Cluster", "scope: Namespaced", 1), want: namespaced},
		{name: "another group", crd: strings.Replace(clusterIssuerCRD, "group: pki.example.com", "group: other.io", 1), want: namespaced},
		{name: "another kind", crd: strings.Replace(clusterIssuerCRD, "kind: ClusterIssuer,", "kind: Vault,", 1), want: namespaced},
		{name: "a CRD of another API", crd: strings.Replace(clusterIssuerCRD, "apiextensions.k8s.io/v1", "example.com/v1", 1), want: namespaced},
		{name: "a v1beta1 CRD", crd: strings.Replace(clusterIssuerCRD, "k8s.io/v1", "k8s.io/v1beta1", 1), want: cluster},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manifest := two
			if tt.crd != "" {
				// After the objects that it describes.
				manifest += "---" + tt.crd
			}

			assert.Equal(t, tt.want, refsEdges(t, manifest, kustomizeConfig))
		})
	}

	t.Run("one node without a namespace", func(t *testing.T) {
		g := buildYAML(t, two+"---"+clusterIssuerCRD, dependency.Options{Rules: loadRules(t, kustomizeConfig)})

		assert.Equal(t, []string{"ClusterIssuer.pki.example.com/public",
			"CustomResourceDefinition/clusterissuers.pki.example.com",
			"pay/Certificate.pki.example.com/b", "shop/Certificate.pki.example.com/a"}, nodeIDs(g, true))
		assert.Empty(t, nodeIDs(g, false))
		assertInEveryFormat(t, g, "public")
		assertInNoFormat(t, g, "default/"+id, "namespace default")
	})

	t.Run("a CRD of another input", func(t *testing.T) {
		g := buildYAML(t, two, dependency.Options{
			Rules:     loadRules(t, kustomizeConfig),
			ScopeFrom: parseAll(t, clusterIssuerCRD),
		})

		assert.Equal(t, cluster, edgeList(g))
		assert.NotContains(t, strings.Join(nodeIDs(g, true), " "), "CustomResourceDefinition")
	})

	t.Run("a namespace written on the object is dropped", func(t *testing.T) {
		g := buildYAML(t, strings.Replace(two, "{name: public}", "{name: public, namespace: ops}", 1)+"---"+clusterIssuerCRD,
			dependency.Options{})

		assert.Contains(t, nodeIDs(g, true), id)
	})

	t.Run("an undeclared one has no namespace", func(t *testing.T) {
		manifest, _, found := strings.Cut(two, "---\napiVersion: pki.example.com/v1\nkind: ClusterIssuer")
		require.True(t, found)

		g := buildYAML(t, manifest+"---"+clusterIssuerCRD, dependency.Options{Rules: loadRules(t, kustomizeConfig)})

		assert.Equal(t, []string{id}, nodeIDs(g, false))
	})
}

// A CRD that names no group must not take the namespace from a core kind.
func TestScope_CRDWithoutGroupOrKind(t *testing.T) {
	secret := "apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: shop}\n---\n"
	for name, spec := range map[string]string{
		"no group": "{scope: Cluster, names: {kind: Secret}}",
		"no kind":  "{scope: Cluster, group: example.com}",
	} {
		t.Run(name, func(t *testing.T) {
			g := buildYAML(t, secret+"apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n"+
				"metadata: {name: c}\nspec: "+spec+"\n", dependency.Options{})

			assert.Contains(t, nodeIDs(g, true), "shop/Secret/s")
		})
	}
}

// A reference that gives no group still reaches the object that the CRD made
// cluster-scoped.
func TestScope_LooseReferences(t *testing.T) {
	const declared = "\n---\napiVersion: pki.example.com/v1\nkind: ClusterIssuer\nmetadata: {name: public}\n---" +
		clusterIssuerCRD
	const id = "ClusterIssuer.pki.example.com/public"

	t.Run("a rule without a group", func(t *testing.T) {
		config := entry("kind: ClusterIssuer", "kind: Widget, path: spec/ref")

		assert.Equal(t, []string{"shop/Widget.example.com/w -ref-> " + id},
			refsEdges(t, widget("{ref: public}")+declared, config))
	})

	t.Run("an owner without apiVersion", func(t *testing.T) {
		owned := "apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: shop, " +
			"ownerReferences: [{kind: ClusterIssuer, name: public}]}"

		assert.Equal(t, []string{id + " -ownerRef-> shop/Secret/s"},
			edgeList(buildYAML(t, owned+declared, dependency.Options{})))
	})

	t.Run("a cluster-wide reference", func(t *testing.T) {
		class := "apiVersion: networking.k8s.io/v1\nkind: IngressClass\nmetadata: {name: c}\n" +
			"spec: {parameters: {kind: ClusterIssuer, name: public}}"

		assert.Equal(t, []string{"IngressClass/c -parameters-> " + id},
			edgeList(buildYAML(t, class+declared, dependency.Options{})))
	})

	t.Run("an object in the namespace comes first", func(t *testing.T) {
		near := "\n---\napiVersion: other.io/v1\nkind: ClusterIssuer\nmetadata: {name: public, namespace: shop}"
		config := entry("kind: ClusterIssuer", "kind: Widget, path: spec/ref")

		assert.Equal(t, []string{"shop/Widget.example.com/w -ref-> shop/ClusterIssuer.other.io/public"},
			refsEdges(t, widget("{ref: public}")+near+declared, config))
	})
}

func TestScope_RefOfKnowsBuiltInKindsOnly(t *testing.T) {
	issuer := parseOne(t, "apiVersion: cert-manager.io/v1\nkind: ClusterIssuer\nmetadata: {name: public}\n")

	assert.Equal(t, "default/ClusterIssuer.cert-manager.io/public", dependency.RefOf(issuer, "").ID())
}
