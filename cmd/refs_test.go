package cmd

import (
	"fmt"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// The certificate kinds here are not cert-manager's, whose references are
	// built in.
	//
	// refsConfig is Kustomize content: other top-level keys, and entries with
	// version and create.
	refsConfig = `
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
`
	rolloutConfig = `
nameReference:
  - kind: Secret
    version: v1
    fieldSpecs:
      - kind: Rollout
        group: argoproj.io
        create: false
        path: spec/template/spec/containers[]/envFrom[]/secretRef/name
`
	refsIssuer = `
apiVersion: pki.example.com/v1
kind: Issuer
metadata: {name: internal, namespace: shop}
`
	refsCertificates = `
apiVersion: pki.example.com/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec: {issuerRef: {name: internal}}
---
apiVersion: pki.example.com/v1
kind: Certificate
metadata: {name: api, namespace: pay}
spec: {issuerRef: {name: public, kind: ClusterIssuer}}
`
	refsClusterIssuer = `
apiVersion: pki.example.com/v1
kind: ClusterIssuer
metadata: {name: public}
`
	refsCRD = `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: clusterissuers.pki.example.com}
spec:
  group: pki.example.com
  scope: Cluster
  names: {kind: ClusterIssuer, plural: clusterissuers}
`
	refsRollout = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: checkout, namespace: shop}
spec:
  template:
    spec:
      containers:
        - {name: app, image: "checkout:1", envFrom: [{secretRef: {name: checkout-env}}]}
---
apiVersion: v1
kind: Secret
metadata: {name: checkout-env, namespace: shop}
`
	refsInput = refsCertificates + "---" + refsIssuer + "---" + refsClusterIssuer + "---" + refsCRD + "---" + refsRollout
)

func writeRefs(t *testing.T, config string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "refs.yaml")
	writeFile(t, file, config)
	return file
}

func TestRefsFlag_EveryCommandHasIt(t *testing.T) {
	for _, command := range []string{"analyze", "check", "why", "diff"} {
		t.Run(command, func(t *testing.T) {
			code, stdout, stderr := run(t, "", command, "--help")

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, "--refs file")
		})
	}
}

func TestAnalyzeCommand_Refs_EveryFormat(t *testing.T) {
	refs := []string{"--refs", writeRefs(t, refsConfig), "--refs", writeRefs(t, rolloutConfig)}
	names := []string{"Certificate.pki.example.com/web", "ClusterIssuer.pki.example.com/public", "Secret/checkout-env"}
	// Each format writes the kind of a custom resource differently.
	drawn := []string{"web", "api", "internal", "public", "checkout", "checkout-env"}

	assertEveryFormat(t, refsInput,
		resources{present: names, absent: []string{"default/ClusterIssuer"}},
		resources{present: drawn, absent: []string{"default/ClusterIssuer"}},
		refs...)

	t.Run("the links", func(t *testing.T) {
		code, stdout, stderr := run(t, refsInput, append([]string{"analyze"}, refs...)...)

		require.Equal(t, 0, code, stderr)
		assert.Regexp(t, `pki\.example\.com/web\n.*Issuer\.pki\.example\.com/internal +issuerRef`, stdout)
		assert.Regexp(t, `pki\.example\.com/api\n.*ClusterIssuer\.pki\.example\.com/public +issuerRef`, stdout)
		// The pod template is read without a rule, so the file adds nothing here.
		assert.Regexp(t, `argoproj\.io/checkout\n.*Secret/checkout-env +envFrom\n`, stdout)
		assert.NotContains(t, stdout, "secretRef")
	})

	t.Run("without --refs only the pod template is read", func(t *testing.T) {
		code, stdout, stderr := run(t, refsInput, "analyze", "-o", "json")

		require.Equal(t, 0, code, stderr)
		assert.Equal(t, 1, strings.Count(stdout, `"reason": `), stdout)
		assert.Contains(t, stdout, `"reason": "envFrom"`)
	})
}

// Of two rules for one path, the first of all the files applies to a reference
// that writes no kind.
func TestAnalyzeCommand_Refs_FileOrder(t *testing.T) {
	config := func(kind string) string {
		return writeRefs(t, "nameReference:\n- {kind: "+kind+", group: pki.example.com, "+
			"fieldSpecs: [{kind: Certificate, path: spec/issuerRef/name}]}\n")
	}
	manifest := "apiVersion: pki.example.com/v1\nkind: Certificate\nmetadata: {name: web}\n" +
		"spec: {issuerRef: {name: ca}}\n"
	issuer, cluster := config("Issuer"), config("ClusterIssuer")

	for first, order := range map[string][]string{"Issuer": {issuer, cluster}, "ClusterIssuer": {cluster, issuer}} {
		t.Run(first+" first", func(t *testing.T) {
			code, stdout, stderr := run(t, manifest, "analyze", "--refs", order[0], "--refs", order[1], "-o", "json")

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, `"to": "default/`+first+`.pki.example.com/ca"`)
			assert.Equal(t, 1, strings.Count(stdout, `"reason": "issuerRef"`), stdout)
		})
	}
}

func TestRefsFlag_Errors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none.yaml")
	folder := t.TempDir()
	const at = `nameReference[0] (kind "Secret"): fieldSpecs[0]: `
	const more = "it holds more than one YAML document"
	file := func(config string) string { return writeRefs(t, config) }
	spec := func(s string) string {
		return file("nameReference:\n- {kind: Secret, fieldSpecs: [{" + s + "}]}\n")
	}
	tests := []struct {
		name string
		file string
		want string
	}{
		{name: "a missing file", file: missing, want: "no such file or directory"},
		{name: "a directory", file: folder, want: "is a directory"},
		{name: "invalid YAML", file: file("nameReference: [\n"), want: "invalid YAML: "},
		{name: "no nameReference", file: file("namePrefix: a\n"), want: "no nameReference list"},
		{name: "an entry without kind", file: file("nameReference: [{group: g}]\n"), want: "nameReference[0]: no kind"},
		{name: "an entry without fieldSpecs", file: file("nameReference: [{kind: Secret}]\n"),
			want: `nameReference[0] (kind "Secret"): no fieldSpecs`},
		{name: "a field spec without path", file: spec("kind: Widget"), want: at + "no path"},
		{name: "a field spec without kind", file: spec("path: a"), want: at + "no kind"},
		{name: "an empty segment", file: spec("kind: Widget, path: a//b"), want: at + `path "a//b" has an empty segment`},
		{name: "a second document", file: file(refsConfig + "---\n" + rolloutConfig), want: more},
		{name: "a second document that is not YAML", file: file(refsConfig + "---\n[\n"), want: "yaml: line "},
		{name: "a second document after empty ones", file: file("---\n---\n" + refsConfig + "---\n---\n" + rolloutConfig), want: more},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A good file first: the error names the one that is wrong.
			code, stdout, stderr := run(t, refsInput, "analyze", "--refs", writeRefs(t, refsConfig), "--refs", tt.file)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, fmt.Sprintf("Error: --refs %q: %s", tt.file, tt.want))
			assert.Equal(t, 1, strings.Count(stderr, "\n"), stderr)
			// The whole path: a base name such as "002" can also be in the random part of it.
			assert.Equal(t, 1, strings.Count(stderr, tt.file), stderr)
		})
	}

	usage := map[string]string{"-": "--refs takes a file, not stdin", "": "--refs is empty"}
	input := writeTestInput(t, refsInput)
	commands := [][]string{{"analyze", input}, {"check", input}, {"why", "web", "--file", input}, {"diff", input, input}}
	for _, command := range commands {
		for value, want := range usage {
			t.Run(command[0]+" --refs "+value, func(t *testing.T) {
				code, stdout, stderr := run(t, refsInput, append(command, "--refs", value)...)

				assert.Equal(t, exitError, code)
				assert.Empty(t, stdout)
				assert.Contains(t, stderr, "Error: "+want)
				assert.Contains(t, stderr, "Run 'cartographer "+command[0]+" --help' for usage.")
			})
		}
		t.Run(command[0]+" with a bad file", func(t *testing.T) {
			code, stdout, stderr := run(t, "", append(command, "--refs", missing)...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, fmt.Sprintf("Error: --refs %q", missing))
		})
	}
}

func TestRefsFlag_EmptyDocumentsDoNotCount(t *testing.T) {
	for name, config := range map[string]string{
		"a leading marker":              "---\n" + refsConfig,
		"a comment ahead of the marker": "# refs\n---\n" + refsConfig,
		"a trailing marker":             refsConfig + "---\n",
		"a comment between two markers": "---\n# refs\n---\n" + refsConfig,
		"empty documents first":         "---\n---\nnull\n---\n" + refsConfig + "---\n",
		"trailing empty documents":      refsConfig + "---\n# end\n---\nnull\n",
		"an end marker":                 refsConfig + "...\n",
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, refsInput, "analyze", "--refs", writeRefs(t, config), "-o", "json")

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, `"reason": "issuerRef"`)
		})
	}
}

// The files are read after the config and before the input.
func TestRefsFlag_ReadOrder(t *testing.T) {
	noFile := filepath.Join(t.TempDir(), "none")

	t.Run("the config comes first", func(t *testing.T) {
		code, _, stderr := run(t, "", "analyze", noFile+".yaml", "--config", noFile+".cfg", "--refs", noFile)

		assert.Equal(t, exitError, code)
		assert.Contains(t, stderr, "config file")
		assert.NotContains(t, stderr, "--refs")
	})

	t.Run("then --refs, ahead of the input", func(t *testing.T) {
		code, _, stderr := run(t, "", "analyze", noFile+".yaml", "--refs", noFile)

		assert.Equal(t, exitError, code)
		assert.Contains(t, stderr, "Error: --refs")
		assert.NotContains(t, stderr, "input file")
	})
}

func TestRefsFlag_ErrorsEscapeWhatTheyQuote(t *testing.T) {
	file := writeRefs(t, `nameReference: [{kind: "a\nb\e", fieldSpecs: []}]`)

	for _, name := range []string{file, "no\nsuch\x1b"} {
		code, _, stderr := run(t, refsInput, "analyze", "--refs", name)

		assert.Equal(t, exitError, code)
		assert.Equal(t, 1, strings.Count(stderr, "\n"), stderr)
		assert.NotContains(t, stderr, "\x1b")
	}
}

func TestCheckCommand_Refs(t *testing.T) {
	refs := writeRefs(t, refsConfig)
	complete := refsCertificates + "---" + refsIssuer + "---" + refsClusterIssuer + "---" + refsCRD
	// The other Issuer says that the namespace is one that the input describes.
	broken := refsCertificates + "---" + refsClusterIssuer + "---" + refsCRD + "---" +
		strings.Replace(refsIssuer, "name: internal", "name: other", 1)
	const finding = "shop/Certificate.pki.example.com/web -> shop/Issuer.pki.example.com/internal (issuerRef)"

	t.Run("nothing missing", func(t *testing.T) {
		code, stdout, stderr := run(t, complete, "check", "--refs", refs)

		assert.Equal(t, 0, code, stderr)
		assert.Empty(t, stdout)
	})

	t.Run("a missing Issuer", func(t *testing.T) {
		code, stdout, stderr := run(t, broken, "check", "--refs", refs)

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, "ERROR "+finding+": not in input\n  at stdin:2\n1 broken reference\n", stdout)
	})

	t.Run("as JSON", func(t *testing.T) {
		code, stdout, stderr := run(t, broken, "check", "--refs", refs, "-o", "json")

		assert.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, `"reason": "issuerRef"`)
		assert.Contains(t, stdout, `"to": "shop/Issuer.pki.example.com/internal"`)
	})

	t.Run("without --refs", func(t *testing.T) {
		code, stdout, stderr := run(t, broken, "check")

		assert.Equal(t, 0, code, stderr)
		assert.Empty(t, stdout)
	})
}

func TestWhyCommand_Refs(t *testing.T) {
	refs := writeRefs(t, refsConfig)

	t.Run("what depends on a ClusterIssuer", func(t *testing.T) {
		code, stdout, stderr := run(t, refsInput, "why", "ClusterIssuer/public", "--refs", refs)

		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "└─ pay/Certificate.pki.example.com/api  issuerRef")
	})

	t.Run("a path", func(t *testing.T) {
		code, stdout, stderr := run(t, refsInput, "why", "Issuer/internal", "Certificate/web", "--refs", refs)

		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "└─ shop/Issuer.pki.example.com/internal  issuerRef")
	})

	t.Run("without --refs", func(t *testing.T) {
		code, _, stderr := run(t, refsInput, "why", "Issuer/internal", "Certificate/web")

		assert.Equal(t, exitFound, code)
		assert.Contains(t, stderr, "no path from")
	})
}

func TestDiffCommand_Refs(t *testing.T) {
	refs := writeRefs(t, refsConfig)
	before := writeTestInput(t, refsCertificates+"---"+refsIssuer)
	after := writeTestInput(t, strings.Replace(refsCertificates, "name: internal", "name: next", 1)+"---"+refsIssuer)

	t.Run("a changed reference", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "--refs", refs)

		assert.Contains(t, out,
			"+ link shop/Certificate.pki.example.com/web -> shop/Issuer.pki.example.com/next (issuerRef)\n")
		assert.Contains(t, out,
			"- link shop/Certificate.pki.example.com/web -> shop/Issuer.pki.example.com/internal (issuerRef)\n")
	})

	for format, want := range map[string]string{"json": `"reason": "issuerRef"`, "markdown": "| `issuerRef` |"} {
		t.Run(format, func(t *testing.T) {
			assert.Contains(t, assertDiff(t, exitFound, "", before, after, "--refs", refs, "-o", format), want)
		})
	}

	t.Run("without --refs", func(t *testing.T) {
		assert.Equal(t, "~ resource shop/Certificate.pki.example.com/web\n1 resource changed\n",
			assertDiff(t, exitFound, "", before, after))
	})
}

// A CRD on one side gives its scope to both, so that only the CRD differs.
func TestDiffCommand_Refs_ScopeOfEitherSide(t *testing.T) {
	refs := writeRefs(t, refsConfig)
	objects := refsCertificates + "---" + refsClusterIssuer
	without, with := writeTestInput(t, objects), writeTestInput(t, objects+"---"+refsCRD)
	const crd = "resource CustomResourceDefinition/clusterissuers.pki.example.com\n"

	for name, sides := range map[string]struct{ old, new, sign string }{
		"only NEW has the CRD": {old: without, new: with, sign: "+ "},
		"only OLD has the CRD": {old: with, new: without, sign: "- "},
	} {
		t.Run(name, func(t *testing.T) {
			out := assertDiff(t, exitFound, "", sides.old, sides.new, "--refs", refs)

			assert.True(t, strings.HasPrefix(out, sides.sign+crd+"1 resource"), out)
			assert.NotContains(t, out, "ClusterIssuer.pki.example.com/public")
		})
	}

	t.Run("the same on both sides", func(t *testing.T) {
		assert.Empty(t, assertDiff(t, 0, "", without, without, "--refs", refs))
	})
}

// emptyExceptIngresses holds an Ingress that names a ClusterIssuer, and no
// object of any other kind. It serves no custom kind.
func emptyExceptIngresses(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/api" || r.URL.Path == "/apis" {
		_, _ = io.WriteString(w, `{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","items":[]}`)
		return
	}
	items := ""
	if path.Base(r.URL.Path) == "ingresses" {
		items = `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","metadata":{"name":"web",` +
			`"namespace":"default","annotations":{"cert-manager.io/cluster-issuer":"public"}}}`
	}
	_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":[`+items+`]}`)
}

func TestRefsFlag_ClusterNotice(t *testing.T) {
	config, rollouts := writeRefs(t, refsConfig), writeRefs(t, rolloutConfig)
	const notice = "warning: --cluster did not read Certificate.pki.example.com, Rollout.argoproj.io, " +
		"so the --refs rules for these kinds do nothing\n"

	for command, args := range map[string][]string{
		"analyze": {"analyze"},
		"check":   {"check"},
		"why":     {"why", "Ingress/web"},
	} {
		t.Run(command, func(t *testing.T) {
			isolate(t)
			useCluster(t, emptyExceptIngresses)
			args = append(args, "--cluster", "--refs", config, "--refs", rollouts)

			_, _, stderr := call("", args...)

			assert.Equal(t, 1, strings.Count(stderr, notice), stderr)

			code, _, quiet := call("", append(args, "-q")...)

			assert.NotEqual(t, exitError, code, quiet)
			assert.NotContains(t, quiet, "--refs")
		})
	}

	t.Run("a rule for a kind that was read applies", func(t *testing.T) {
		isolate(t)
		useCluster(t, emptyExceptIngresses)

		code, stdout, stderr := call("", "analyze", "--cluster", "--refs", config, "-o", "json")

		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, `"reason": "cert-manager.io/cluster-issuer"`)
	})

	t.Run("no notice when every source was read", func(t *testing.T) {
		isolate(t)
		useCluster(t, emptyExceptIngresses)
		ingressOnly := writeRefs(t, "nameReference:\n- {kind: ClusterIssuer, fieldSpecs: "+
			"[{kind: Ingress, path: spec/x}]}\n")

		code, _, stderr := call("", "analyze", "--cluster", "--refs", ingressOnly)

		require.Equal(t, 0, code, stderr)
		assert.NotContains(t, stderr, "--refs")
	})

	t.Run("no notice for files", func(t *testing.T) {
		code, _, stderr := run(t, refsInput, "analyze", "--refs", config)

		require.Equal(t, 0, code, stderr)
		assert.NotContains(t, stderr, "--cluster")
	})
}
