package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// controllersYAML pairs what a controller created, which has an owner, with
	// what a person wrote.
	controllersYAML = `
apiVersion: v1
kind: Secret
metadata: {name: creds}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: apps/v1
kind: ReplicaSet
metadata:
  name: web-owned-rs
  ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web, uid: "1"}]
spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
---
apiVersion: v1
kind: Pod
metadata:
  name: owned-pod
  ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: web-owned-rs, uid: "2"}]
spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}, {secretRef: {name: only-owned}}]}]}
---
apiVersion: apps/v1
kind: ReplicaSet
metadata: {name: bare-rs}
spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
---
apiVersion: v1
kind: Pod
metadata: {name: bare-pod}
spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}
`

	// kubeConfigMapsYAML refers to two ConfigMaps of the kube- family, one of
	// them absent from the input.
	kubeConfigMapsYAML = `
apiVersion: v1
kind: ConfigMap
metadata: {name: kube-root-ca.crt}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: app-config}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec:
  template:
    spec:
      containers:
        - name: web
          envFrom:
            - configMapRef: {name: app-config}
            - configMapRef: {name: kube-root-ca.crt}
            - configMapRef: {name: kube-absent}
`

	// twoGroupsYAML holds the kind Certificate of two groups, each with an edge.
	twoGroupsYAML = `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web-tls}
---
apiVersion: example.com/v1
kind: Certificate
metadata: {name: internal}
---
apiVersion: v1
kind: Secret
metadata:
  name: web-cert
  ownerReferences: [{apiVersion: cert-manager.io/v1, kind: Certificate, name: web-tls, uid: "1"}]
---
apiVersion: v1
kind: Secret
metadata:
  name: internal-cert
  ownerReferences: [{apiVersion: example.com/v1, kind: Certificate, name: internal, uid: "2"}]
`

	// ownedOthersYAML adds to controllersYAML objects of other kinds that have
	// an owner.
	ownedOthersYAML = `---
apiVersion: batch/v1
kind: Job
metadata:
  name: owned-job
  ownerReferences: [{apiVersion: batch/v1, kind: CronJob, name: nightly, uid: "3"}]
spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
---
apiVersion: v1
kind: Secret
metadata:
  name: web-tls
  ownerReferences: [{apiVersion: cert-manager.io/v1, kind: Certificate, name: web, uid: "4"}]
`

	valuesYAML = "replicaCount: 2\nimage:\n  tag: latest\n"
)

// unread is stdin that no run may read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("stdin was read")
	return 0, io.EOF
}

// terminal is stdin as a terminal shows: a character device that is not the
// null device.
type terminal struct{ io.Reader }

func (terminal) Stat() (fs.FileInfo, error) { return charDevice{}, nil }

type charDevice struct{}

func (charDevice) Name() string       { return "tty" }
func (charDevice) Size() int64        { return 0 }
func (charDevice) Mode() fs.FileMode  { return fs.ModeDevice | fs.ModeCharDevice }
func (charDevice) ModTime() time.Time { return time.Time{} }
func (charDevice) IsDir() bool        { return false }
func (charDevice) Sys() any           { return nil }

// runWith is run with any reader as stdin.
func runWith(t *testing.T, stdin io.Reader, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "kubeconfig"))
	var out, errOut bytes.Buffer
	code = Main(args, stdin, &out, &errOut)
	return code, out.String(), errOut.String()
}

// writeDir returns a directory holding files, which are given by name.
func writeDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}
	return dir
}

// graphOf runs analyze on source in format and returns what it drew.
func graphOf(t *testing.T, format, stdin string, source ...string) []byte {
	t.Helper()
	args := append([]string{"analyze", "-o", format}, source...)
	var file string
	if format == "png" || format == "svg" {
		if !graphvizAvailable() {
			t.Skip("graphviz not installed")
		}
		file = filepath.Join(t.TempDir(), "graph."+format)
		args = append(args, "--out", file)
	}

	code, stdout, stderr := run(t, stdin, args...)

	require.Equal(t, 0, code, stderr)
	assert.Empty(t, stderr)
	output := []byte(stdout)
	if file != "" {
		var err error
		output, err = os.ReadFile(file)
		require.NoError(t, err)
	}
	assertOpening(t, format, output)
	return output
}

// A file, a directory, "-" and a pipe without an argument draw one graph.
func TestAnalyzeCommand_Sources(t *testing.T) {
	first, rest, ok := strings.Cut(multiResourceYAML, "---\n")
	require.True(t, ok)
	dir := writeDir(t, map[string]string{"a.yaml": first, "b.yml": rest})
	file := writeTestInput(t, multiResourceYAML)

	for _, format := range allFormats {
		t.Run(format, func(t *testing.T) {
			want := graphOf(t, format, "", file)
			if format != "png" {
				assertNamed(t, want, resources{present: []string{"Deployment/web", "Secret/db-creds", "Service/web-svc"}})
			}

			assert.Equal(t, want, graphOf(t, format, "", dir), "directory")
			assert.Equal(t, want, graphOf(t, format, multiResourceYAML, "-"), "dash")
			assert.Equal(t, want, graphOf(t, format, multiResourceYAML), "no argument")
		})
	}
}

// -n gives the namespace to the objects that write none, from any file source.
func TestAnalyzeCommand_NamespaceShorthand(t *testing.T) {
	const manifest = `
apiVersion: v1
kind: Secret
metadata: {name: creds}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}}}
---
apiVersion: v1
kind: Service
metadata: {name: web}
spec: {selector: {app: web}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: front}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
`
	assertEveryFormat(t, manifest,
		resources{
			present: []string{"shop/Secret/creds", "shop/Deployment/web", "shop/Service/web", "shop/Deployment/front"},
			absent:  []string{"default/"},
		},
		resources{
			present: []string{"Secret/creds", "Deployment/web", "Service/web", "Deployment/front"},
			absent:  []string{"default/"},
		},
		"-n", "shop")

	dir := writeDir(t, map[string]string{"all.yaml": manifest})
	for name, source := range map[string][]string{"directory": {dir}, "stdin": {"-"}} {
		t.Run(name, func(t *testing.T) {
			output := graphOf(t, "json", manifest, append(source, "-n", "shop")...)

			assertNamed(t, output, resources{present: []string{"shop/Service/web"}, absent: []string{"default/"}})
		})
	}
}

func TestAnalyzeCommand_ExcludeFlag_Kind(t *testing.T) {
	want := resources{present: []string{"Deployment/web", "Service/web-svc"}, absent: []string{"db-creds"}}

	for name, value := range map[string]string{"as written": "Secret", "any case": "secret", "in a list": "Role,Secret"} {
		t.Run(name, func(t *testing.T) {
			assertEveryFormat(t, multiResourceYAML, want, want, "--exclude", value)
		})
	}
}

// A kind written with its group leaves out that group alone, and without it
// every group, from the flag as from the config.
func TestAnalyzeCommand_ExcludeKindWithGroup(t *testing.T) {
	oneGroup := resources{
		present: []string{"Certificate.example.com/internal", "Secret/internal-cert"},
		absent:  []string{"cert-manager.io", "web-tls"},
	}
	// Mermaid writes a group only when the drawing has the kind from two.
	oneGroupDrawn := resources{present: []string{"internal", "Secret/internal-cert"}, absent: oneGroup.absent}
	everyGroup := resources{absent: []string{"Certificate", "web-tls"}}

	tests := []struct {
		name  string
		entry string
		ids   resources
		drawn resources
	}{
		{name: "with its group", entry: "Certificate.cert-manager.io", ids: oneGroup, drawn: oneGroupDrawn},
		{name: "any case", entry: "certificate.Cert-Manager.io", ids: oneGroup, drawn: oneGroupDrawn},
		{name: "kind alone", entry: "Certificate", ids: everyGroup, drawn: everyGroup},
	}

	for _, tt := range tests {
		sources := map[string][]string{
			"flag":   {"--exclude", tt.entry},
			"config": {"--config", writeTestInput(t, "exclude:\n  kinds: ["+tt.entry+"]\n")},
		}
		for source, args := range sources {
			t.Run(source+" "+tt.name, func(t *testing.T) {
				assertEveryFormat(t, twoGroupsYAML, tt.ids, tt.drawn, args...)
			})
		}
	}
}

// A name that is left out does not come back as one that the input lacks.
func TestAnalyzeCommand_ExcludeFlag_Name(t *testing.T) {
	want := resources{
		present: []string{"Deployment/web", "ConfigMap/app-config"},
		absent:  []string{"kube-root-ca.crt", "kube-absent"},
	}

	assertEveryFormat(t, kubeConfigMapsYAML, want, want, "--exclude", "ConfigMap/kube-*")
}

// Excluding after the links are made keeps a reference from moving to the
// object of the same name in another namespace.
func TestAnalyzeCommand_ExcludeFlag_NameInOneNamespace(t *testing.T) {
	const manifest = `
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: default}
---
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: other}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: settings}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {template: {spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}, {configMapRef: {name: settings}}]}]}}}
`
	want := resources{
		present: []string{"Deployment/web", "ConfigMap/settings"},
		absent:  []string{"Secret/creds"},
	}

	assertEveryFormat(t, manifest, want, want, "--exclude", "default/Secret/creds")
}

// The flag replaces both config keys, and an empty one leaves nothing out.
func TestAnalyzeCommand_ExcludeFlag_ReplacesConfig(t *testing.T) {
	config := writeTestInput(t, "exclude:\n  kinds: [Deployment]\n  names: [bare-rs]\n")
	all := []string{
		"default/Deployment/web", "default/ReplicaSet/bare-rs", "default/ReplicaSet/web-owned-rs",
		"default/Pod/bare-pod", "default/Pod/owned-pod", "default/Secret/creds",
	}

	tests := []struct {
		name    string
		args    []string
		present []string
		absent  []string
	}{
		{
			name:    "config alone",
			present: []string{"default/ReplicaSet/web-owned-rs", "default/Pod/owned-pod", "default/Secret/creds"},
			absent:  []string{"Deployment/web", "bare-rs"},
		},
		{
			name:    "another kind",
			args:    []string{"--exclude", "Secret"},
			present: []string{"default/Deployment/web", "default/ReplicaSet/web-owned-rs", "default/Pod/owned-pod"},
			absent:  []string{"Secret/"},
		},
		{name: "empty", args: []string{"--exclude", ""}, present: all},
		{
			name:    "repeated",
			args:    []string{"--exclude", "Deployment", "--exclude", "*/bare-*"},
			present: []string{"default/Pod/owned-pod", "default/Secret/creds"},
			absent:  []string{"Deployment/web", "bare-pod", "bare-rs"},
		},
		{
			name:    "with a namespace",
			args:    []string{"--exclude", "prod/Pod/*,default/ReplicaSet/bare-rs"},
			present: []string{"default/Pod/bare-pod", "default/Pod/owned-pod", "default/Deployment/web"},
			absent:  []string{"bare-rs"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"--config", config}, tt.args...)

			output := analyze(t, controllersYAML, "json", false, args...)

			assertNamed(t, output, resources{present: tt.present, absent: tt.absent})
		})
	}
}

// A value is a list separated by commas or line breaks, as one read from a file
// is, and the values of a repeated flag add up.
func TestAnalyzeCommand_ExcludeFlag_Lists(t *testing.T) {
	both := resources{
		present: []string{"Pod/owned-pod", "Secret/creds"},
		absent:  []string{"Deployment/web", "bare-pod", "bare-rs"},
	}
	nothing := resources{present: []string{
		"Deployment/web", "ReplicaSet/bare-rs", "Pod/bare-pod", "Pod/owned-pod", "Secret/only-owned",
	}}

	tests := []struct {
		name string
		args []string
		want resources
	}{
		{name: "one per line", args: []string{"--exclude", "Deployment\n*/bare-*"}, want: both},
		{name: "trailing newline", args: []string{"--exclude", "Deployment\n*/bare-*\n"}, want: both},
		{name: "carriage returns", args: []string{"--exclude", "Deployment\r\n*/bare-*\r\n"}, want: both},
		{name: "repeated", args: []string{"--exclude", "Deployment", "--exclude", "*/bare-*"}, want: both},
		{name: "mixed and empty parts", args: []string{"--exclude", ",Deployment,,\n\n,*/bare-*,"}, want: both},
		{name: "empty", args: []string{"--exclude", ""}, want: nothing},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertEveryFormat(t, controllersYAML, tt.want, tt.want, tt.args...)
		})
	}
}

func TestAnalyzeCommand_ExcludeFlag_Help(t *testing.T) {
	code, stdout, _ := run(t, "", "analyze", "--help")

	require.Equal(t, 0, code)
	assert.Contains(t, stdout, "--exclude entries ")
	assert.Contains(t, stdout, "and the default, which hides Pods and ReplicaSets that belong to another object")
	assert.NotContains(t, stdout, "stringArray")
}

// Without a choice, only the Pods and ReplicaSets that have an owner are left
// out.
func TestAnalyzeCommand_DefaultExclude(t *testing.T) {
	want := resources{
		present: []string{"Pod/bare-pod", "ReplicaSet/bare-rs", "Secret/creds", "Job/owned-job", "Secret/web-tls"},
		// only-owned is absent from the input and referred to by an owned Pod
		// alone. Deployment/web has no edge but those of its ReplicaSet.
		absent: []string{"owned-pod", "web-owned-rs", "only-owned", "Deployment/web"},
	}
	assertEveryFormat(t, controllersYAML+ownedOthersYAML, want, want)

	t.Run("names in the config keep the default", func(t *testing.T) {
		config := writeTestInput(t, "exclude:\n  names: [bare-pod]\n")

		output := analyze(t, controllersYAML, "json", false, "--config", config)

		assertNamed(t, output, resources{
			present: []string{"default/ReplicaSet/bare-rs"},
			absent:  []string{"bare-pod", "owned-pod", "web-owned-rs"},
		})
	})

	t.Run("an empty list in the config turns it off", func(t *testing.T) {
		config := writeTestInput(t, "exclude:\n  kinds: []\n")

		output := analyze(t, controllersYAML, "json", false, "--config", config)

		assertNamed(t, output, resources{
			present: []string{"default/Pod/owned-pod", "default/ReplicaSet/web-owned-rs", "default/Secret/only-owned"},
		})
	})
}

// The owner of a hidden Pod may be a ReplicaSet that only the Pod's reference
// names, so there is no object to ask for owners.
func TestAnalyzeCommand_DefaultExclude_OwnerNotInInput(t *testing.T) {
	const manifest = `
apiVersion: v1
kind: Secret
metadata: {name: creds}
---
apiVersion: v1
kind: Pod
metadata:
  name: owned-pod
  ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: gone-rs, uid: "1"}]
spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}
---
apiVersion: v1
kind: Pod
metadata: {name: bare-pod}
spec: {containers: [{name: c, envFrom: [{secretRef: {name: creds}}]}]}
`
	want := resources{
		present: []string{"Pod/bare-pod", "Secret/creds"},
		absent:  []string{"owned-pod", "gone-rs"},
	}

	assertEveryFormat(t, manifest, want, want)
}

func TestAnalyzeCommand_ExcludeFlag_Pod(t *testing.T) {
	want := resources{
		present: []string{"ReplicaSet/bare-rs", "ReplicaSet/web-owned-rs", "Secret/creds"},
		absent:  []string{"bare-pod", "owned-pod"},
	}

	assertEveryFormat(t, controllersYAML, want, want, "--exclude", "Pod")
}

// Spaces and tabs around an entry, and empty entries, are not part of it.
func TestAnalyzeCommand_ExcludeFlag_Spaced(t *testing.T) {
	want := resources{
		present: []string{"Deployment/web", "ReplicaSet/web-owned-rs"},
		absent:  []string{"creds", "only-owned", "bare-pod", "owned-pod"},
	}

	for name, value := range map[string]string{
		"space after a comma": "Pod, Secret",
		"indented line":       "Pod\n\tSecret",
		"empty entries":       " Pod ,\t, Secret\t",
		"spaced patterns":     "Pod/* , Secret/*",
	} {
		t.Run(name, func(t *testing.T) {
			assertEveryFormat(t, controllersYAML, want, want, "--exclude", value)
		})
	}
}

func TestAnalyzeCommand_Cluster_DefaultExcludeAndFlags(t *testing.T) {
	items := map[string]string{
		"pods": `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"bare","namespace":"default"},` +
			`"spec":{"volumes":[{"name":"v","secret":{"secretName":"creds"}}]}},` +
			`{"apiVersion":"v1","kind":"Pod","metadata":{"name":"owned","namespace":"default",` +
			`"ownerReferences":[{"apiVersion":"v1","kind":"Node","name":"n1","uid":"1"}]},` +
			`"spec":{"volumes":[{"name":"v","secret":{"secretName":"creds"}}]}}`,
	}
	tests := []struct {
		name string
		args []string
		want resources
	}{
		{
			name: "default",
			want: resources{present: []string{"default/Pod/bare", "default/Secret/creds"}, absent: []string{"owned", "Node/"}},
		},
		{name: "flag", args: []string{"--exclude", "*/bare"}, want: resources{
			present: []string{"default/Pod/owned", "Node/n1"}, absent: []string{"Pod/bare"},
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			isolate(t)
			serveObjects(t, items)

			code, stdout, stderr := call("",
				append([]string{"analyze", "--cluster", "-o", "json"}, tc.args...)...)

			require.Equal(t, 0, code, stderr)
			assertNamed(t, []byte(stdout), tc.want)
		})
	}
}

// A file that is no manifest is named once, and the rest is drawn.
func TestAnalyzeCommand_DirectoryWithSkippedFile(t *testing.T) {
	dir := writeDir(t, map[string]string{"app.yaml": multiResourceYAML, "values.yaml": valuesYAML})
	warning := "warning: " + filepath.Join(dir, "values.yaml") + ": document 1: missing kind\n"

	for _, format := range allFormats {
		t.Run(format, func(t *testing.T) {
			args := []string{"analyze", dir, "-o", format}
			if format == "png" || format == "svg" {
				if !graphvizAvailable() {
					t.Skip("graphviz not installed")
				}
				args = append(args, "--out", filepath.Join(t.TempDir(), "graph."+format))
			}

			code, _, stderr := run(t, "", args...)

			assert.Equal(t, 0, code)
			assert.Equal(t, warning, stderr)
		})
	}

	t.Run("quiet hides the warning", func(t *testing.T) {
		code, stdout, stderr := run(t, "", "analyze", dir, "-q")

		assert.Equal(t, 0, code)
		assert.Empty(t, stderr)
		assert.Contains(t, stdout, "Deployment/web")
	})

	t.Run("control characters are escaped", func(t *testing.T) {
		odd := writeDir(t, map[string]string{"app.yaml": multiResourceYAML, "a\x1b[2J.yaml": valuesYAML})

		code, _, stderr := run(t, "", "analyze", odd)

		assert.Equal(t, 0, code)
		assert.Contains(t, stderr, `a\x1b[2J.yaml`)
		assert.NotContains(t, stderr, "\x1b")
	})
}

// Every usage error comes before the input, which here would fail in its own way.
func TestAnalyzeCommand_UsageErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.yaml")
	const (
		glob    = `: a glob is written as Kind/name or */name`
		pattern = `--exclude: invalid pattern `
		unknown = `unknown output format "gif": use tree, dot, mermaid, json, png or svg`
	)

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "stdin twice", args: []string{"-", missing, "-"}, want: "only one input can be stdin"},
		{name: "empty second PATH", args: []string{missing, ""}, want: "PATH is empty"},
		{name: "empty PATH", args: []string{""}, want: "PATH is empty"},
		{name: "cluster with a PATH", args: []string{"--cluster", missing}, want: "--cluster and PATH are mutually exclusive"},
		{name: "cluster with a dash", args: []string{"--cluster", "-"}, want: "--cluster and PATH are mutually exclusive"},
		{name: "-A without --cluster", args: []string{"-A", missing}, want: "--all-namespaces can only be used with --cluster"},
		{name: "--context without --cluster", args: []string{"--context", "c", missing}, want: "--context can only be used with --cluster"},
		{name: "-n with -A", args: []string{"--cluster", "-A", "-n", "prod"}, want: "--namespace and --all-namespaces cannot be used together"},
		{name: "too many parts", args: []string{"--exclude", "a/b/c/d", missing}, want: pattern + `"a/b/c/d": more than three parts`},
		{name: "empty part", args: []string{"--exclude", "Secret/", missing}, want: pattern + `"Secret/": empty part`},
		{name: "bad glob", args: []string{"--exclude", "Secret/[", missing}, want: pattern + `"Secret/[": syntax error in pattern`},
		{name: "glob as a kind", args: []string{"--exclude", "kube-*", missing}, want: `--exclude: invalid kind "kube-*"` + glob},
		{name: "space inside an entry", args: []string{"--exclude", "Pod Secret", missing}, want: `--exclude: invalid kind "Pod Secret"` + glob},
		{name: "unknown format", args: []string{"-o", "gif", missing}, want: unknown},
		{name: "image on stdout", args: []string{"-o", "png", missing}, want: "-o png needs --out FILE, or --out - for stdout"},
		{name: "with stdin", args: []string{"-o", "gif"}, want: unknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := runWith(t, unread{t}, append([]string{"analyze"}, tt.args...)...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: "+tt.want+"\n"+usageHint, stderr)
		})
	}
}

func TestAnalyzeCommand_UsageErrors_ContactNoCluster(t *testing.T) {
	for name, args := range map[string][]string{
		"a PATH":        {"--cluster", "./x"},
		"-n with -A":    {"--cluster", "-A", "-n", "prod"},
		"bad --exclude": {"--cluster", "--exclude", "a//b"},
		"bad format":    {"--cluster", "-o", "gif"},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			useCluster(t, func(http.ResponseWriter, *http.Request) { t.Error("the cluster was asked") })

			code, _ := runAnalyzeCluster(args[1:]...)

			assert.Equal(t, 2, code)
		})
	}
}

// An invalid entry is an error even when --exclude replaces it.
func TestAnalyzeCommand_InvalidConfigExcludeName(t *testing.T) {
	config := writeTestInput(t, "exclude:\n  names: [web, a//b]\n")

	for name, extra := range map[string][]string{"alone": nil, "with --exclude": {"--exclude", "Secret"}} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := runWith(t, unread{t}, append([]string{"analyze", "--config", config}, extra...)...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Equal(t,
				"Error: config file \""+config+"\": exclude.names: invalid pattern \"a//b\": empty part\n", stderr)
		})
	}
}

// A kind that can name nothing would exclude nothing and turn the default off.
func TestAnalyzeCommand_InvalidConfigExcludeKind(t *testing.T) {
	tests := []struct {
		name, kinds, invalid string
	}{
		{name: "glob", kinds: `["Secret*"]`, invalid: "Secret*"},
		{name: "name", kinds: `[ConfigMap/foo]`, invalid: "ConfigMap/foo"},
		{name: "two in one", kinds: `["Pod, Secret"]`, invalid: "Pod, Secret"},
		{name: "null", kinds: `[null]`},
		{name: "after a valid one", kinds: `[Pod, ""]`},
	}

	for _, tt := range tests {
		config := writeTestInput(t, "exclude:\n  kinds: "+tt.kinds+"\n")
		for source, extra := range map[string][]string{"alone": nil, "with --exclude": {"--exclude", "Secret"}} {
			t.Run(tt.name+" "+source, func(t *testing.T) {
				code, stdout, stderr := runWith(t, unread{t}, append([]string{"analyze", "--config", config}, extra...)...)

				assert.Equal(t, 2, code)
				assert.Empty(t, stdout)
				assert.Equal(t, fmt.Sprintf("Error: config file %q: exclude.kinds: invalid kind %q: "+
					"names and globs go in exclude.names\n", config, tt.invalid), stderr)
			})
		}
	}

	t.Run("a kind with its group is valid", func(t *testing.T) {
		config := writeTestInput(t, "exclude:\n  kinds: [Certificate.cert-manager.io]\n")

		code, _, stderr := run(t, twoGroupsYAML, "analyze", "--config", config)

		assert.Equal(t, 0, code, stderr)
	})
}

func TestAnalyzeCommand_NoObjects(t *testing.T) {
	const comments = "# nothing\n---\n"
	missing := filepath.Join(t.TempDir(), "absent.yaml")
	empty := writeTestInput(t, comments)
	values := writeDir(t, map[string]string{"values.yaml": valuesYAML})
	bare := t.TempDir()
	chart := writeDir(t, map[string]string{"Chart.yaml": "name: demo\n"})

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{name: "empty stdin", want: "Error: stdin was empty\n"},
		{name: "blank stdin", stdin: " \n\t\n", args: []string{"-"}, want: "Error: stdin was empty\n"},
		{name: "stdin without objects", stdin: comments, want: "Error: no Kubernetes objects in stdin\n"},
		{name: "empty List", stdin: "apiVersion: v1\nkind: List\nitems: []\n", want: "Error: no Kubernetes objects in stdin\n"},
		{name: "file without objects", args: []string{empty}, want: "Error: no Kubernetes objects in " + empty + "\n"},
		{name: "missing path", args: []string{missing}, want: "Error: failed to read input file: stat " + missing},
		{
			name: "directory without objects", args: []string{values},
			want: "warning: " + filepath.Join(values, "values.yaml") + ": document 1: missing kind\n" +
				"Error: no Kubernetes objects found under " + values + "\n",
		},
		{
			name: "directory without objects, quiet", args: []string{values, "-q"},
			want: "Error: no Kubernetes objects found under " + values + "\n",
		},
		{name: "empty directory", args: []string{bare}, want: "Error: no Kubernetes objects found under " + bare + "\n"},
		{name: "Helm chart", args: []string{chart}, want: "Error: " + chart + " is a Helm chart; render it first: helm template "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, tt.stdin, append([]string{"analyze"}, tt.args...)...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.True(t, strings.HasPrefix(stderr, tt.want), stderr)
			assert.NotContains(t, stderr, "for usage")
		})
	}
}

// A parse error names what was read, once.
func TestAnalyzeCommand_ParseErrorNamesSource(t *testing.T) {
	file := writeTestInput(t, brokenSecondDocYAML)

	for name, tt := range map[string]struct{ path, source string }{
		"file":  {path: file, source: file},
		"stdin": {path: "-", source: "stdin"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, brokenSecondDocYAML, "analyze", tt.path)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			want := "Error: failed to parse YAML content: " + tt.source + ": document 2: "
			assert.True(t, strings.HasPrefix(stderr, want), stderr)
			assert.Equal(t, 1, strings.Count(stderr, tt.source), stderr)
		})
	}
}

// A line break or another control character in a file name must not split the
// message that names the file.
func TestMain_PathsInErrorsStayOnOneLine(t *testing.T) {
	const (
		name  = "a\nb\x1bc"
		shown = `a\nb\x1bc`
	)
	dir := t.TempDir()
	broken := filepath.Join(dir, name+".yaml")
	writeFile(t, broken, "kind: [\n")
	comments := filepath.Join(dir, name+"-comments.yaml")
	writeFile(t, comments, "# nothing\n")
	locked := filepath.Join(dir, name+"-locked.yaml")
	writeFile(t, locked, "# nothing\n")
	require.NoError(t, os.Chmod(locked, 0))
	bare := filepath.Join(dir, name+"-bare")
	require.NoError(t, os.Mkdir(bare, 0o700))
	app := writeTestInput(t, multiResourceYAML)
	missing := filepath.Join(dir, name+"-gone")

	tests := []struct {
		name string
		args []string
		want string
		// unreadable needs a user whom the file mode stops.
		unreadable bool
	}{
		{name: "a path that is not there", args: []string{"analyze", missing}, want: "failed to read input file: stat "},
		{name: "a file that cannot be read", args: []string{"analyze", locked}, want: "failed to read input file: open ", unreadable: true},
		{name: "a file that does not parse", args: []string{"analyze", broken}, want: "failed to parse YAML content: "},
		{name: "a file without objects", args: []string{"analyze", comments}, want: "no Kubernetes objects in "},
		{name: "one of several that does not parse", args: []string{"analyze", app, broken}, want: ": document 1: "},
		{name: "a folder without objects", args: []string{"analyze", bare}, want: "no Kubernetes objects found under "},
		{name: "a baseline that is not there", args: []string{"check", app, "--baseline", missing}, want: "failed to open baseline: open "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.unreadable && os.Geteuid() == 0 {
				t.Skip("root reads everything")
			}

			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			lines := assertPrintable(t, stderr)
			require.Len(t, lines, 1, "%q", stderr)
			assert.Contains(t, lines[0], tt.want)
			assert.Contains(t, lines[0], shown)
		})
	}
}

func TestAnalyzeCommand_TerminalStdin(t *testing.T) {
	t.Run("no argument is a usage error", func(t *testing.T) {
		code, stdout, stderr := runWith(t, terminal{unread{t}}, "analyze")

		assert.Equal(t, 2, code)
		assert.Empty(t, stdout)
		assert.Equal(t,
			"Error: no input: give a PATH, pipe manifests on stdin, or use --cluster\n"+usageHint, stderr)
	})

	t.Run("a dash reads it", func(t *testing.T) {
		code, stdout, stderr := runWith(t, terminal{strings.NewReader(multiResourceYAML)}, "analyze", "-")

		assert.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "Deployment/web")
	})

	t.Run("a PATH leaves it alone", func(t *testing.T) {
		code, _, stderr := runWith(t, terminal{unread{t}}, "analyze", writeTestInput(t, multiResourceYAML))

		assert.Equal(t, 0, code, stderr)
	})
}

func TestAnalyzeCommand_StdinReadFailure(t *testing.T) {
	code, _, stderr := runWith(t, iotest.ErrReader(errors.New("broken pipe")), "analyze")

	assert.Equal(t, 2, code)
	assert.Equal(t, "Error: failed to read stdin: broken pipe\n", stderr)
}

// A run that fails leaves the file of an earlier one as it was.
func TestAnalyzeCommand_OutputFileKeptOnFailure(t *testing.T) {
	tests := []struct {
		name string
		args []string
		path string
	}{
		{name: "nothing to read", args: []string{"-"}},
		{name: "no dot to render with", args: []string{writeTestInput(t, multiResourceYAML), "-o", "svg"}, path: "none"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.path != "" {
				t.Setenv("PATH", tt.path)
			}
			output := filepath.Join(t.TempDir(), "graph")
			writeFile(t, output, "keep me")

			code, _, _ := run(t, "", append([]string{"analyze", "--out", output}, tt.args...)...)

			require.Equal(t, 2, code)
			written, err := os.ReadFile(output)
			require.NoError(t, err)
			assert.Equal(t, "keep me", string(written))
		})
	}
}
