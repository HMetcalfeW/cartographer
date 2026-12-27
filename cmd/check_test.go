package cmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// brokenShop has two references to objects it lacks, and an optional one.
	brokenShop = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          image: api:1
          envFrom:
            - secretRef: {name: api-creds}
            - configMapRef: {name: flags, optional: true}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec:
  rules:
    - http:
        paths:
          - path: /
            pathType: Prefix
            backend: {service: {name: web-svc, port: {number: 80}}}
`
	// The two things brokenShop lacks.
	shopObjects = `
---
apiVersion: v1
kind: Secret
metadata: {name: api-creds, namespace: shop}
---
apiVersion: v1
kind: Service
metadata: {name: web-svc, namespace: shop}
spec: {ports: [{port: 80}]}
`
	missingCreds   = "shop/Deployment/api -> shop/Secret/api-creds (envFrom)"
	missingService = "shop/Ingress/web -> shop/Service/web-svc (ingressBackend)"
	optionalFlags  = "shop/Deployment/api -> shop/ConfigMap/flags (envFrom) optional"

	barePod = `
apiVersion: v1
kind: Pod
metadata: {name: once}
spec:
  containers:
    - name: c
      image: i:1
      env:
        - name: TOKEN
          valueFrom: {secretKeyRef: {name: gone, key: k}}
`
	ownedPod = `
apiVersion: v1
kind: Pod
metadata:
  name: web-1
  ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: web, uid: u}]
spec:
  containers:
    - name: c
      image: i:1
      envFrom: [{secretRef: {name: gone}}]
`
)

// foundAt is the line where the From of a finding is declared, in the manifests
// of these tests. A cluster has no lines, and its findings are not here.
var foundAt = map[string]int{
	missingCreds:   2,
	missingService: 15,
	"default/Pod/once -> default/Secret/gone (env)":                           2,
	"shop/Pod/once -> shop/Secret/gone (env)":                                 2,
	"default/Pod/web-1 -> default/Secret/gone (envFrom)":                      2,
	"shop/PersistentVolumeClaim/logs -> PersistentVolume/absent (volumeName)": 20,
}

// wantReport is what check is to say. found holds "FROM -> TO (REASON)" lines,
// skipped the same followed by why, and summary the last line of the text. file
// is where the text says that each finding is, and empty for stdin, and line is
// that of a finding which foundAt lacks, when it has one.
type wantReport struct {
	found, skipped []string
	summary, file  string
	line           int
}

func (w wantReport) code() int {
	if len(w.found) > 0 {
		return exitFound
	}
	return exitOK
}

func (w wantReport) text() string {
	var b strings.Builder
	for _, line := range w.found {
		b.WriteString("ERROR " + line + ": not in input\n")
		if n := cmp.Or(foundAt[line], w.line); n > 0 {
			fmt.Fprintf(&b, "  at %s:%d\n", cmp.Or(w.file, "stdin"), n)
		}
	}
	if w.summary != "" {
		b.WriteString(w.summary + "\n")
	}
	return b.String()
}

// assertJSONReport asserts what a JSON report holds.
func assertJSONReport(t *testing.T, data []byte, want wantReport) {
	t.Helper()
	type entry struct{ From, To, Reason, Why string }
	var doc struct {
		SchemaVersion int     `json:"schemaVersion"`
		Findings      []entry `json:"findings"`
		Skipped       []entry `json:"skipped"`
	}
	require.NoError(t, json.Unmarshal(data, &doc), "%s", data)
	assert.Equal(t, 1, doc.SchemaVersion)

	line := func(e entry) string { return e.From + " -> " + e.To + " (" + e.Reason + ")" }
	var found, skipped []string
	for _, e := range doc.Findings {
		found = append(found, line(e))
	}
	for _, e := range doc.Skipped {
		skipped = append(skipped, line(e)+" "+e.Why)
	}
	assert.ElementsMatch(t, want.found, found, "findings")
	assert.ElementsMatch(t, want.skipped, skipped, "skipped")
}

// assertCheck runs "check args" in text and in JSON, each as a subtest, and
// asserts the report, the exit code and that stderr is empty.
func assertCheck(t *testing.T, stdin string, want wantReport, args ...string) {
	t.Helper()
	for _, format := range []string{formatText, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, stdin, append([]string{"check", "-o", format}, args...)...)

			assert.Equal(t, want.code(), code, stderr)
			assert.Empty(t, stderr)
			if format == formatText {
				assert.Equal(t, want.text(), stdout)
				return
			}
			assertJSONReport(t, []byte(stdout), want)
		})
	}
}

// assertCheckError asserts that "check args" exits 2 and reports nothing.
func assertCheckError(t *testing.T, stdin, message string, args ...string) {
	t.Helper()
	code, stdout, stderr := run(t, stdin, append([]string{"check"}, args...)...)

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, message)
}

func shopBroken() wantReport {
	return wantReport{
		found:   []string{missingCreds, missingService},
		skipped: []string{optionalFlags},
		summary: "2 broken references; 1 skipped (1 optional)",
	}
}

func shopWhole() wantReport {
	return wantReport{
		skipped: []string{optionalFlags},
		summary: "0 broken references; 1 skipped (1 optional)",
	}
}

func TestCheckCommand_Sources(t *testing.T) {
	file := writeTestInput(t, brokenShop)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "shop.yaml"), brokenShop)

	tests := []struct {
		name  string
		stdin string
		args  []string
		at    string
	}{
		{name: "file", args: []string{file}, at: file},
		{name: "directory", args: []string{dir}, at: filepath.Join(dir, "shop.yaml")},
		{name: "stdin as -", stdin: brokenShop, args: []string{"-"}},
		{name: "stdin without PATH", stdin: brokenShop},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := shopBroken()
			want.file = tt.at
			assertCheck(t, tt.stdin, want, tt.args...)
		})
	}

	t.Run("nothing missing", func(t *testing.T) {
		assertCheck(t, brokenShop+shopObjects, shopWhole())
	})

	t.Run("nothing to say", func(t *testing.T) {
		assertCheck(t, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: alone}\n", wantReport{})
	})
}

func TestCheckCommand_ReportDocuments(t *testing.T) {
	_, text, _ := run(t, brokenShop, "check")
	assert.Equal(t, "ERROR "+missingCreds+": not in input\n  at stdin:2\n"+
		"ERROR "+missingService+": not in input\n  at stdin:15\n"+
		"2 broken references; 1 skipped (1 optional)\n", text)

	_, asText, _ := run(t, brokenShop, "check", "--output", "text")
	assert.Equal(t, text, asText, "text is the default")

	_, document, _ := run(t, brokenShop, "check", "-o", "json")
	assert.JSONEq(t, `{
		"schemaVersion": 1,
		"findings": [
			{"from": "shop/Deployment/api", "to": "shop/Secret/api-creds", "reason": "envFrom", "line": 2},
			{"from": "shop/Ingress/web", "to": "shop/Service/web-svc", "reason": "ingressBackend", "line": 15}
		],
		"skipped": [
			{"from": "shop/Deployment/api", "to": "shop/ConfigMap/flags", "reason": "envFrom", "why": "optional",
				"line": 2}
		]
	}`, document)
}

func TestCheckCommand_InputErrors(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent")

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  string
	}{
		{name: "missing path", args: []string{absent}, want: "failed to read input file"},
		{name: "empty stdin", stdin: " \n", want: "stdin was empty"},
		{name: "not YAML", stdin: "a: [", want: "failed to parse YAML content"},
		{name: "no objects", stdin: "---\n", want: "no Kubernetes objects in stdin"},
		{name: "stdin twice", args: []string{"-", "-"}, want: "only one input can be stdin\nRun 'cartographer check --help' for usage."},
		{name: "empty PATH", args: []string{""}, want: "PATH is empty"},
		{name: "unreadable config", args: []string{"--config", absent, absent}, want: "config file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCheckError(t, tt.stdin, tt.want, tt.args...)
		})
	}
}

// A wrong flag is reported before the baseline, the input or the cluster is read.
func TestCheckCommand_FlagsAreValidatedFirst(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "absent")
	const (
		usage      = "Run 'cartographer check --help' for usage."
		noBaseline = "failed to open baseline"
	)

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{name: "cluster with PATH", args: []string{"--cluster", absent}, want: []string{"mutually exclusive", usage}},
		{name: "all namespaces without cluster", args: []string{"-A", absent}, want: []string{"--all-namespaces can only", usage}},
		{name: "context without cluster", args: []string{"--context", "x", absent}, want: []string{"--context can only", usage}},
		{name: "namespace with all namespaces", args: []string{"--cluster", "-A", "-n", "shop"}, want: []string{"cannot be used together", usage}},
		{name: "exclude", args: []string{"--cluster", "--exclude", "Sec*"}, want: []string{"--exclude: invalid kind", usage}},
		{name: "assume-exists kind alone", args: []string{"--cluster", "--assume-exists", "Secret"}, want: []string{
			`--assume-exists: "Secret" has no "/": write Kind/name, for example Secret/*`, usage}},
		{name: "assume-exists name after a pattern", args: []string{"--cluster", "--assume-exists", "Service/web, api-creds"}, want: []string{
			`--assume-exists: "api-creds" has no "/"`, usage}},
		{name: "assume-exists parts", args: []string{"--cluster", "--assume-exists", "a/b/c/d"}, want: []string{"--assume-exists: invalid pattern", usage}},
		{name: "assume-exists glob", args: []string{"--cluster", "--assume-exists", "Secret/["}, want: []string{"--assume-exists: invalid pattern", usage}},
		{name: "assume-exists empty part", args: []string{"--cluster", "--assume-exists", "Secret/"}, want: []string{"empty part", usage}},
		{name: "format", args: []string{"--cluster", "-o", "yaml"}, want: []string{`unknown output format "yaml": use text, json or github`, usage}},
		{name: "empty file name", args: []string{"--cluster", "--out", ""}, want: []string{"--out is empty", usage}},
		{name: "baseline from stdin", args: []string{"--cluster", "--baseline", "-"}, want: []string{"--baseline takes a file", usage}},
		{name: "baseline that is absent", args: []string{"--cluster", "--baseline", absent}, want: []string{noBaseline}},
		{name: "baseline without a name", args: []string{"--cluster", "--baseline", ""}, want: []string{noBaseline}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			asked := serveObjects(t, nil)

			code, stdout, stderr := call("", append([]string{"check"}, tt.args...)...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			for _, want := range tt.want {
				assert.Contains(t, stderr, want)
			}
			assert.Empty(t, asked(), "the cluster was read")
		})
	}
}

func TestCheckCommand_Exclude(t *testing.T) {
	excluded := wantReport{
		found:   []string{missingService},
		skipped: []string{optionalFlags, missingCreds + " excluded"},
		summary: "1 broken reference; 2 skipped (1 excluded, 1 optional)",
	}

	// An object that is left out is not one that the input lacks.
	for _, entry := range []string{"Secret", "shop/Secret/api-*"} {
		t.Run("declared but excluded by "+entry, func(t *testing.T) {
			want := wantReport{
				found:   []string{missingService},
				skipped: []string{optionalFlags},
				summary: "1 broken reference; 1 skipped (1 optional)",
			}
			assertCheck(t, brokenShop+"---\napiVersion: v1\nkind: Secret\nmetadata: {name: api-creds, namespace: shop}\n",
				want, "--exclude", entry)
		})

		t.Run("missing and excluded by "+entry, func(t *testing.T) {
			assertCheck(t, brokenShop, excluded, "--exclude", entry)
		})
	}

	t.Run("an excluded referrer", func(t *testing.T) {
		assertCheck(t, brokenShop, wantReport{
			found:   []string{missingCreds},
			skipped: []string{optionalFlags, missingService + " excluded"},
			summary: "1 broken reference; 2 skipped (1 excluded, 1 optional)",
		}, "--exclude", "Ingress")
	})

	t.Run("another kind changes nothing", func(t *testing.T) {
		assertCheck(t, brokenShop, shopBroken(), "--exclude", "Job")
	})

	t.Run("config", func(t *testing.T) {
		config := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, config, "exclude:\n  kinds: [Secret]\n")

		assertCheck(t, brokenShop, excluded, "--config", config)
	})
}

func TestCheckCommand_DefaultExclusions(t *testing.T) {
	const gone = "default/Pod/once -> default/Secret/gone (env)"

	t.Run("a bare Pod is checked", func(t *testing.T) {
		assertCheck(t, barePod, wantReport{found: []string{gone}, summary: "1 broken reference"})
	})

	t.Run("an owned Pod is not", func(t *testing.T) {
		assertCheck(t, ownedPod, wantReport{
			skipped: []string{"default/Pod/web-1 -> default/Secret/gone (envFrom) excluded"},
			summary: "0 broken references; 1 skipped (1 excluded)",
		})
	})

	t.Run("unless nothing is excluded", func(t *testing.T) {
		assertCheck(t, ownedPod, wantReport{
			found:   []string{"default/Pod/web-1 -> default/Secret/gone (envFrom)"},
			summary: "1 broken reference",
		}, "--exclude", "")
	})
}

func TestCheckCommand_Namespace(t *testing.T) {
	t.Run("for objects that name none", func(t *testing.T) {
		assertCheck(t, barePod, wantReport{
			found:   []string{"shop/Pod/once -> shop/Secret/gone (env)"},
			summary: "1 broken reference",
		}, "-n", "shop")
	})

	t.Run("a written one stays", func(t *testing.T) {
		assertCheck(t, brokenShop, shopBroken(), "--namespace", "other")
	})
}

func TestCheckCommand_AssumeExists(t *testing.T) {
	bothAssumed := wantReport{
		skipped: []string{optionalFlags, missingCreds + " assumed", missingService + " assumed"},
		summary: "0 broken references; 3 skipped (1 optional, 2 assumed)",
	}
	tests := []struct {
		name   string
		values []string
	}{
		{name: "repeated", values: []string{"Secret/api-creds", "shop/Service/web-*"}},
		{name: "commas", values: []string{"Secret/api-creds, Service/web-svc"}},
		{name: "line breaks", values: []string{"Secret/api-creds\r\nService/web-svc\n"}},
		{name: "by name", values: []string{"*/api-creds", "*/web-svc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var args []string
			for _, value := range tt.values {
				args = append(args, "--assume-exists", value)
			}

			assertCheck(t, brokenShop, bothAssumed, args...)
		})
	}

	// Another namespace, kind and name each leave the finding.
	for _, value := range []string{"other/Secret/api-creds", "ConfigMap/api-creds", "Secret/api", "", " , "} {
		t.Run("no match for "+value, func(t *testing.T) {
			assertCheck(t, brokenShop, shopBroken(), "--assume-exists", value)
		})
	}
}

func TestCheckCommand_AssumeExistsHelp(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "such as 'Secret/*'")
}

// A volume reserved for the claim that a StatefulSet creates later is normal,
// but a claim that names a volume needs it.
func TestCheckCommand_PreBoundVolume(t *testing.T) {
	const (
		manifests = `
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: db, namespace: shop}
spec:
  template:
    spec:
      containers: [{name: db, image: db:1}]
  volumeClaimTemplates:
    - metadata: {name: data}
      spec: {accessModes: [ReadWriteOnce]}
---
apiVersion: v1
kind: PersistentVolume
metadata: {name: data-db-0}
spec:
  claimRef: {namespace: shop, name: data-db-0}
`
		claim = `
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: logs, namespace: shop}
spec: {volumeName: absent}
`
		reserved = "PersistentVolume/data-db-0 -> shop/PersistentVolumeClaim/data-db-0 (claimRef) optional"
		unbound  = "shop/PersistentVolumeClaim/logs -> PersistentVolume/absent (volumeName)"
	)

	t.Run("its claim is not missing", func(t *testing.T) {
		assertCheck(t, manifests, wantReport{
			skipped: []string{reserved},
			summary: "0 broken references; 1 skipped (1 optional)",
		})
	})

	t.Run("a missing volume still is", func(t *testing.T) {
		assertCheck(t, manifests+claim, wantReport{
			found:   []string{unbound},
			skipped: []string{reserved},
			summary: "1 broken reference; 1 skipped (1 optional)",
		})
	})
}

// writeBaseline runs check on manifests and returns the report it wrote.
func writeBaseline(t *testing.T, manifests string, args ...string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "baseline.json")
	code, stdout, stderr := run(t, manifests, append([]string{"check", "-o", "json", "--out", file}, args...)...)
	require.NotEqual(t, exitError, code, stderr)
	require.Empty(t, stdout)
	return file
}

func TestCheckCommand_Baseline(t *testing.T) {
	baselined := wantReport{
		skipped: []string{optionalFlags, missingCreds + " baselined", missingService + " baselined"},
		summary: "0 broken references; 3 skipped (1 optional, 2 baselined)",
	}

	t.Run("of the same input", func(t *testing.T) {
		assertCheck(t, brokenShop, baselined, "--baseline", writeBaseline(t, brokenShop))
	})

	t.Run("written with a baseline replaces it", func(t *testing.T) {
		second := writeBaseline(t, brokenShop, "--baseline", writeBaseline(t, brokenShop))

		assertCheck(t, brokenShop, baselined, "--baseline", second)
	})

	t.Run("a new finding is still reported", func(t *testing.T) {
		old := writeBaseline(t, brokenShop+"---\napiVersion: v1\nkind: Secret\nmetadata: {name: api-creds, namespace: shop}\n")

		assertCheck(t, brokenShop, wantReport{
			found:   []string{missingCreds},
			skipped: []string{optionalFlags, missingService + " baselined"},
			summary: "1 broken reference; 2 skipped (1 optional, 1 baselined)",
		}, "--baseline", old)
	})

	t.Run("an entry that no longer applies is counted", func(t *testing.T) {
		old := writeBaseline(t, brokenShop)

		assertCheck(t, brokenShop+"---\napiVersion: v1\nkind: Secret\nmetadata: {name: api-creds, namespace: shop}\n",
			wantReport{
				skipped: []string{optionalFlags, missingService + " baselined"},
				summary: "0 broken references; 2 skipped (1 optional, 1 baselined); 1 baseline entry no longer applies",
			}, "--baseline", old)
	})

	unusable := []struct {
		name    string
		content string
		want    string
	}{
		{name: "not JSON", content: "ERROR a -> b", want: "read baseline"},
		{name: "not a report", content: "{}", want: "missing schemaVersion"},
		{name: "another shape", content: "[]", want: `baseline.json": read baseline: not a report from check -o json` + "\n"},
		{name: "another version", content: `{"schemaVersion":2,"findings":[]}`, want: "unsupported schemaVersion 2"},
	}
	for _, tt := range unusable {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "baseline.json")
			writeFile(t, file, tt.content)

			assertCheckError(t, brokenShop, tt.want, "--baseline", file)
			assertCheckError(t, brokenShop, "baseline.json", "--baseline", file, "-o", "json")
		})
	}
}

func TestCheckCommand_Out(t *testing.T) {
	for _, format := range []string{formatText, formatJSON} {
		for name, tt := range map[string]struct {
			manifests string
			want      wantReport
		}{
			"with findings":   {manifests: brokenShop, want: shopBroken()},
			"nothing missing": {manifests: brokenShop + shopObjects, want: shopWhole()},
		} {
			t.Run(format+" "+name, func(t *testing.T) {
				file := filepath.Join(t.TempDir(), "report")

				code, stdout, stderr := run(t, tt.manifests, "check", "-o", format, "--out", file)

				assert.Equal(t, tt.want.code(), code, stderr)
				assert.Empty(t, stdout)
				assert.Empty(t, stderr)
				data, err := os.ReadFile(file)
				require.NoError(t, err)
				if format == formatText {
					assert.Equal(t, tt.want.text(), string(data))
					return
				}
				assertJSONReport(t, data, tt.want)
			})
		}

		t.Run(format+" to a directory that is absent", func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "absent", "report")

			assertCheckError(t, brokenShop, "failed to write", "-o", format, "--out", file)
			assert.NoFileExists(t, file)
		})
	}
}

// "-" is stdout, as it is stdin for PATH, and not the name of a file.
func TestCheckCommand_OutDash(t *testing.T) {
	for _, format := range []string{formatText, formatJSON} {
		t.Run(format, func(t *testing.T) {
			t.Chdir(t.TempDir())

			code, stdout, stderr := run(t, brokenShop, "check", "-o", format, "--out", "-")

			assert.Equal(t, exitFound, code, stderr)
			assert.Empty(t, stderr)
			assert.NoFileExists(t, "-")
			if format == formatText {
				assert.Equal(t, shopBroken().text(), stdout)
				return
			}
			assertJSONReport(t, []byte(stdout), shopBroken())
		})
	}
}

func TestCheckCommand_Warnings(t *testing.T) {
	annotated := func(value string) string {
		return strings.Replace(brokenShop, "name: api, namespace: shop",
			"name: api, namespace: shop, annotations: {cartographer/ignore-missing: \""+value+"\"}", 1)
	}

	t.Run("a good annotation skips without a warning", func(t *testing.T) {
		assertCheck(t, annotated("Secret/api-creds: made elsewhere"), wantReport{
			found:   []string{missingService},
			skipped: []string{optionalFlags, missingCreds + " annotated"},
			summary: "1 broken reference; 2 skipped (1 optional, 1 annotated)",
		})
	})

	for _, format := range []string{formatText, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, annotated("Secret/api-creds"), "check", "-o", format)

			assert.Equal(t, exitFound, code)
			assert.Equal(t, "warning: shop/Deployment/api: cartographer/ignore-missing: "+
				`entry "Secret/api-creds" has no reason, want "PATTERN: reason"`+"\n", stderr)
			assert.Contains(t, stdout, "api-creds")
			assert.NotContains(t, stdout, "warning")
		})

		t.Run(format+" quiet", func(t *testing.T) {
			code, stdout, stderr := run(t, annotated("Secret/api-creds"), "check", "-o", format, "-q")

			assert.Equal(t, exitFound, code)
			assert.Empty(t, stderr)
			assert.Contains(t, stdout, "api-creds")
		})
	}

	t.Run("input notices", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "shop.yaml"), brokenShop)
		writeFile(t, filepath.Join(dir, "values.yaml"), "replicas: 1\n")

		code, _, stderr := run(t, "", "check", dir)
		assert.Equal(t, exitFound, code)
		assert.Contains(t, stderr, "warning: ")
		assert.Contains(t, stderr, "values.yaml")

		code, _, stderr = run(t, "", "check", dir, "--quiet")
		assert.Equal(t, exitFound, code)
		assert.Empty(t, stderr)
	})
}

func TestReadKinds(t *testing.T) {
	read := readKinds([]schema.GroupKind{
		{Kind: "Secret"},
		{Group: "apps", Kind: "Deployment"},
		{Group: "networking.k8s.io", Kind: "Ingress"},
		{Group: "cert-manager.io", Kind: "ClusterIssuer"},
		{Group: "networking.istio.io", Kind: "Gateway"},
		{Group: "serving.knative.dev", Kind: "Service"},
		{Group: "gateway.solo.io", Kind: "VirtualService"},
	}, []schema.GroupKind{
		{Group: "networking.istio.io", Kind: "VirtualService"},
		{Group: "example.com", Kind: "Secret"},
	})

	tests := []struct {
		name   string
		target schema.GroupKind
		want   bool
	}{
		{name: "core kind", target: schema.GroupKind{Kind: "Secret"}, want: true},
		{name: "no group written", target: schema.GroupKind{Kind: "Deployment"}, want: true},
		{name: "old group", target: schema.GroupKind{Group: "extensions", Kind: "Deployment"}, want: true},
		{name: "another built-in group", target: schema.GroupKind{Group: "apps.k8s.io", Kind: "Ingress"}, want: true},
		{name: "a custom kind", target: schema.GroupKind{Group: "argoproj.io", Kind: "Rollout"}},
		{name: "a custom kind with a built-in name", target: schema.GroupKind{Group: "kruise.io", Kind: "Deployment"}},
		{name: "a kind not listed", target: schema.GroupKind{Kind: "Node"}},
		{name: "a listed custom kind", target: schema.GroupKind{Group: "cert-manager.io", Kind: "ClusterIssuer"}, want: true},
		{name: "another custom group", target: schema.GroupKind{Group: "example.com", Kind: "ClusterIssuer"}},
		{name: "a built-in group for a custom kind", target: schema.GroupKind{Group: "gateway.networking.k8s.io", Kind: "Gateway"}},
		{name: "no group for a custom kind", target: schema.GroupKind{Kind: "ClusterIssuer"}, want: true},
		{name: "no group for a built-in name that only a custom kind was listed for", target: schema.GroupKind{Kind: "Service"}},
		{name: "a built-in group for a name that only a custom kind was listed for", target: schema.GroupKind{Group: "apps", Kind: "Service"}},
		{name: "no group and one group of the name unlisted", target: schema.GroupKind{Kind: "VirtualService"}},
		{name: "the listed group of that name", target: schema.GroupKind{Group: "gateway.solo.io", Kind: "VirtualService"}, want: true},
		{name: "the unlisted group of that name", target: schema.GroupKind{Group: "networking.istio.io", Kind: "VirtualService"}},
		{name: "a core kind whose name an unlisted custom kind has", target: schema.GroupKind{Kind: "Secret"}, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, read(tt.target))
		})
	}

	t.Run("files read every kind", func(t *testing.T) {
		assert.Nil(t, readKinds(nil, nil))
	})
}

// serveLists makes a cluster that holds the items given for each resource and
// refuses those named.
func serveLists(t *testing.T, items map[string]string, refused ...string) {
	t.Helper()
	useCluster(t, urlUser, func(w http.ResponseWriter, r *http.Request) {
		resource := path.Base(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if slices.Contains(refused, resource) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w,
				`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"no","code":403}`)
			return
		}
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":[`+items[resource]+`]}`)
	})
}

// clusterLists is a cluster with a Deployment that lacks a Secret, a ConfigMap
// and a PriorityClass, and two autoscalers: one of a Deployment that is not
// there, written without an apiVersion, and one of a custom kind.
func clusterLists() map[string]string {
	autoscaler := func(name, target string) string {
		return `{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler",` +
			`"metadata":{"name":"` + name + `","namespace":"default"},"spec":{"scaleTargetRef":` + target + `}}`
	}
	return map[string]string{
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment",` +
			`"metadata":{"name":"web","namespace":"default"},"spec":{"template":{"spec":{` +
			`"priorityClassName":"high","containers":[{"name":"c","envFrom":[` +
			`{"secretRef":{"name":"creds"}},{"configMapRef":{"name":"settings"}}]}]}}}}`,
		"priorityclasses": `{"apiVersion":"scheduling.k8s.io/v1","kind":"PriorityClass",` +
			`"metadata":{"name":"low"},"value":1}`,
		"horizontalpodautoscalers": autoscaler("old", `{"kind":"Deployment","name":"old"}`) + "," +
			autoscaler("roll", `{"apiVersion":"argoproj.io/v1alpha1","kind":"Rollout","name":"roll"}`),
	}
}

func TestCheckCommand_Cluster(t *testing.T) {
	const (
		secret    = "default/Deployment/web -> default/Secret/creds (envFrom)"
		settings  = "default/Deployment/web -> default/ConfigMap/settings (envFrom)"
		priority  = "default/Deployment/web -> PriorityClass/high (priorityClass)"
		oldTarget = "default/HorizontalPodAutoscaler/old -> default/Deployment/old (scaleTargetRef)"
		rollout   = "default/HorizontalPodAutoscaler/roll -> default/Rollout.argoproj.io/roll (scaleTargetRef)"
	)

	tests := []struct {
		name    string
		args    []string
		refused []string
		want    wantReport
		notice  string
	}{
		{
			name: "one namespace",
			args: []string{"--namespace", "default"},
			want: wantReport{
				found:   []string{settings, secret, oldTarget},
				skipped: []string{priority + " unread", rollout + " unread"},
				summary: "3 broken references; 2 skipped (2 unread)",
			},
		},
		{
			name: "all namespaces read the cluster-scoped kinds",
			args: []string{"-A"},
			want: wantReport{
				found:   []string{priority, settings, secret, oldTarget},
				skipped: []string{rollout + " unread"},
				summary: "4 broken references; 1 skipped (1 unread)",
			},
		},
		{
			name:    "refused Secrets are not missing",
			args:    []string{"--context", "x"},
			refused: []string{"secrets"},
			want: wantReport{
				found:   []string{settings, oldTarget},
				skipped: []string{priority + " unread", secret + " unread", rollout + " unread"},
				summary: "2 broken references; 3 skipped (3 unread)",
			},
			notice: "warning: secrets: forbidden\n",
		},
	}

	for _, tt := range tests {
		for _, format := range []string{formatText, formatJSON} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				isolate(t)
				serveLists(t, clusterLists(), tt.refused...)
				args := append([]string{"check", "--cluster", "-o", format}, tt.args...)

				code, stdout, stderr := call("", args...)

				assert.Equal(t, tt.want.code(), code, stderr)
				assert.Equal(t, tt.notice, stderr)
				if format == formatJSON {
					assertJSONReport(t, []byte(stdout), tt.want)
					return
				}
				// The order of the findings is that of the graph.
				assert.ElementsMatch(t,
					strings.SplitAfter(tt.want.text(), "\n"), strings.SplitAfter(stdout, "\n"))
			})
		}
	}

	t.Run("quiet hides the notice", func(t *testing.T) {
		isolate(t)
		serveLists(t, clusterLists(), "secrets")

		code, stdout, stderr := call("", "check", "--cluster", "-q")

		assert.Equal(t, exitFound, code)
		assert.Empty(t, stderr)
		assert.NotContains(t, stdout, "Secret/creds")
	})

	t.Run("an unknown context", func(t *testing.T) {
		isolate(t)
		serveLists(t, clusterLists())

		code, stdout, stderr := call("", "check", "--cluster", "--context", "other")

		assert.Equal(t, exitError, code)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "failed to create cluster client")
	})
}

// A list of all namespaces is complete, so what it lacks is missing. Files and
// one namespace hold only a part, and there the same target is skipped.
func TestCheckCommand_ClusterAllNamespaces(t *testing.T) {
	const (
		claim = `{"apiVersion":"v1","kind":"PersistentVolumeClaim",` +
			`"metadata":{"name":"data","namespace":"shop"},"spec":{"storageClassName":"fast"}}`
		role = `{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"Role",` +
			`"metadata":{"name":"reader","namespace":"shop"}}`
		binding = `{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"RoleBinding",` +
			`"metadata":{"name":"read","namespace":"shop"},` +
			`"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"Role","name":"reader"},` +
			`"subjects":[{"kind":"ServiceAccount","name":"scraper","namespace":"monitoring"}]}`
		pod = `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"once","namespace":"shop"},` +
			`"spec":{"priorityClassName":"system-node-critical"}}`

		class    = "shop/PersistentVolumeClaim/data -> StorageClass/fast (storageClass)"
		scraper  = "shop/RoleBinding/read -> monitoring/ServiceAccount/scraper (subject)"
		critical = "shop/Pod/once -> PriorityClass/system-node-critical (priorityClass)"
	)
	cluster := map[string]string{
		"persistentvolumeclaims": claim, "roles": role, "rolebindings": binding, "pods": pod,
	}
	files := strings.Join([]string{claim, role, binding, pod}, "\n---\n")

	tests := []struct {
		name    string
		args    []string
		refused []string
		want    wantReport
		notice  string
	}{
		{
			name: "all namespaces",
			args: []string{"--cluster", "-A"},
			want: wantReport{
				found:   []string{class, scraper},
				skipped: []string{critical + " assumed"},
				summary: "2 broken references; 1 skipped (1 assumed)",
			},
		},
		{
			name: "one namespace",
			args: []string{"--cluster", "-n", "shop"},
			want: wantReport{
				skipped: []string{class + " unread", scraper + " external", critical + " unread"},
				summary: "0 broken references; 3 skipped (2 unread, 1 external)",
			},
		},
		{
			name:    "a kind that may not be listed",
			args:    []string{"--cluster", "-A"},
			refused: []string{"storageclasses"},
			want: wantReport{
				found:   []string{scraper},
				skipped: []string{class + " unread", critical + " assumed"},
				summary: "1 broken reference; 2 skipped (1 unread, 1 assumed)",
			},
			notice: "warning: storageclasses.storage.k8s.io: forbidden\n",
		},
		{
			name: "files",
			args: []string{"-"},
			want: wantReport{
				skipped: []string{class + " external", scraper + " external", critical + " external"},
				summary: "0 broken references; 3 skipped (3 external)",
			},
		},
	}
	for _, tt := range tests {
		for _, format := range []string{formatText, formatJSON} {
			t.Run(tt.name+" "+format, func(t *testing.T) {
				isolate(t)
				serveLists(t, cluster, tt.refused...)

				code, stdout, stderr := call(files, append([]string{"check", "-o", format}, tt.args...)...)

				assert.Equal(t, tt.want.code(), code, stderr)
				assert.Equal(t, tt.notice, stderr)
				if format == formatJSON {
					assertJSONReport(t, []byte(stdout), tt.want)
					return
				}
				assert.ElementsMatch(t,
					strings.SplitAfter(tt.want.text(), "\n"), strings.SplitAfter(stdout, "\n"))
			})
		}
	}
}

// floating has a broken reference and two images without a fixed version, one
// of them in an owned Pod, which is excluded by default.
const floating = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec:
  template:
    spec:
      initContainers: [{name: init, image: busybox}]
      containers:
        - {name: a, image: "nginx:latest", envFrom: [{secretRef: {name: gone}}]}
        - {name: b, image: "nginx:latest"}
        - {name: c, image: "redis:7"}
---
apiVersion: v1
kind: Pod
metadata:
  name: web-1
  namespace: shop
  ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: web-abc, uid: u}]
spec:
  containers: [{name: a, image: "nginx:latest"}]
`

const (
	missingGone  = "shop/Deployment/web -> shop/Secret/gone (envFrom)"
	imageBusybox = "shop/Deployment/web -> busybox (unpinnedImage)"
	imageNginx   = "shop/Deployment/web -> nginx:latest (unpinnedImage)"
	imageOwned   = "shop/Pod/web-1 -> nginx:latest (unpinnedImage)"

	errorGone   = "ERROR " + missingGone + ": not in input\n  at stdin:2\n"
	warnBusybox = "WARN shop/Deployment/web -> busybox: image has no fixed tag or digest\n  at stdin:2\n"
	warnNginx   = "WARN shop/Deployment/web -> nginx:latest: image has no fixed tag or digest\n  at stdin:2\n"
)

// assertImages runs "check --images args" in text and in JSON, on stdout and in
// a file, each with and without -q, and asserts the report, the exit code and
// that stderr is empty. text is the whole text report.
func assertImages(t *testing.T, stdin, text string, want wantReport, args ...string) {
	t.Helper()
	for _, format := range []string{formatText, formatJSON} {
		for _, toFile := range []bool{false, true} {
			for _, quiet := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s file=%v quiet=%v", format, toFile, quiet), func(t *testing.T) {
					all := append([]string{"check", "--images", "-o", format}, args...)
					file := filepath.Join(t.TempDir(), "report")
					if toFile {
						all = append(all, "--out", file)
					}
					if quiet {
						all = append(all, "-q")
					}

					code, stdout, stderr := run(t, stdin, all...)

					assert.Equal(t, want.code(), code, stderr)
					assert.Empty(t, stderr)
					if toFile {
						assert.Empty(t, stdout)
						data, err := os.ReadFile(file)
						require.NoError(t, err)
						stdout = string(data)
					}
					if format == formatText {
						assert.Equal(t, text, stdout)
						return
					}
					assertJSONReport(t, []byte(stdout), want)
				})
			}
		}
	}
}

func TestCheckCommand_Images(t *testing.T) {
	t.Run("with a broken reference", func(t *testing.T) {
		assertImages(t, floating,
			errorGone+warnBusybox+warnNginx+"1 broken reference; 2 unpinned images; 1 skipped (1 excluded)\n",
			wantReport{found: []string{missingGone, imageBusybox, imageNginx}, skipped: []string{imageOwned + " excluded"}})
	})

	t.Run("images alone fail the run", func(t *testing.T) {
		assertImages(t, floating,
			warnBusybox+warnNginx+"0 broken references; 2 unpinned images; 2 skipped (1 excluded, 1 assumed)\n",
			wantReport{
				found:   []string{imageBusybox, imageNginx},
				skipped: []string{missingGone + " assumed", imageOwned + " excluded"},
			}, "--assume-exists", "Secret/gone")
	})

	t.Run("pinned images pass", func(t *testing.T) {
		assertImages(t, brokenShop+shopObjects, "0 broken references; 1 skipped (1 optional)\n", shopWhole())
	})

	t.Run("an owned Pod that is not excluded", func(t *testing.T) {
		assertImages(t, floating,
			errorGone+warnBusybox+warnNginx+
				"WARN shop/Pod/web-1 -> nginx:latest: image has no fixed tag or digest\n  at stdin:14\n"+
				"1 broken reference; 3 unpinned images\n",
			wantReport{found: []string{missingGone, imageBusybox, imageNginx, imageOwned}}, "--exclude", "")
	})

	for _, entry := range []string{"Deployment", "shop/Deployment/web"} {
		t.Run("excluded by "+entry, func(t *testing.T) {
			assertImages(t, floating,
				"0 broken references; 4 skipped (4 excluded)\n",
				wantReport{skipped: []string{
					missingGone + " excluded", imageBusybox + " excluded", imageNginx + " excluded", imageOwned + " excluded",
				}}, "--exclude", "Pod", "--exclude", entry)
		})
	}

	t.Run("without the flag", func(t *testing.T) {
		const report = errorGone + "1 broken reference\n"

		code, stdout, stderr := run(t, floating, "check")
		assert.Equal(t, exitFound, code)
		assert.Equal(t, report, stdout)
		assert.Empty(t, stderr)

		_, off, _ := run(t, floating, "check", "--images=false")
		assert.Equal(t, report, off)

		_, document, _ := run(t, floating, "check", "-o", "json")
		assert.Equal(t, `{
  "schemaVersion": 1,
  "findings": [
    {
      "from": "shop/Deployment/web",
      "to": "shop/Secret/gone",
      "reason": "envFrom",
      "line": 2
    }
  ],
  "skipped": []
}
`, document)

		code, stdout, _ = run(t, "apiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec: {containers: [{image: nginx}]}\n", "check")
		assert.Equal(t, exitOK, code)
		assert.Empty(t, stdout)
	})

	t.Run("an input error", func(t *testing.T) {
		assertCheckError(t, "a: [", "failed to parse YAML content", "--images")
	})
}

func TestCheckCommand_ImagesBaseline(t *testing.T) {
	const (
		baselinedRef = "0 broken references; 1 skipped (1 baselined)"
		owned        = imageOwned + " excluded"
	)
	whole := wantReport{skipped: []string{
		missingGone + " baselined", imageBusybox + " baselined", imageNginx + " baselined", owned,
	}}
	const wholeText = "0 broken references; 4 skipped (1 excluded, 3 baselined)\n"

	t.Run("written and read with images", func(t *testing.T) {
		assertImages(t, floating, wholeText, whole, "--baseline", writeBaseline(t, floating, "--images"))
	})

	t.Run("written with a baseline replaces it", func(t *testing.T) {
		second := writeBaseline(t, floating, "--images", "--baseline", writeBaseline(t, floating, "--images"))

		assertImages(t, floating, wholeText, whole, "--baseline", second)
	})

	t.Run("written with images, read without", func(t *testing.T) {
		file := writeBaseline(t, floating, "--images")

		assertCheck(t, floating, wantReport{
			skipped: []string{missingGone + " baselined"},
			summary: baselinedRef,
		}, "--baseline", file)
	})

	t.Run("written without images, read with", func(t *testing.T) {
		assertImages(t, floating,
			warnBusybox+warnNginx+"0 broken references; 2 unpinned images; 2 skipped (1 excluded, 1 baselined)\n",
			wantReport{
				found:   []string{imageBusybox, imageNginx},
				skipped: []string{missingGone + " baselined", owned},
			}, "--baseline", writeBaseline(t, floating))
	})

	t.Run("an image that is now pinned is counted", func(t *testing.T) {
		file := writeBaseline(t, floating, "--images")
		pinned := strings.ReplaceAll(floating, "image: busybox", "image: \"busybox:1\"")

		assertImages(t, pinned,
			"0 broken references; 3 skipped (1 excluded, 2 baselined); 1 baseline entry no longer applies\n",
			wantReport{skipped: []string{missingGone + " baselined", imageNginx + " baselined", owned}},
			"--baseline", file)
		assertCheck(t, pinned, wantReport{
			skipped: []string{missingGone + " baselined"},
			summary: baselinedRef,
		}, "--baseline", file)
	})
}

func TestCheckCommand_ImagesHelp(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "With --images, it also reports")
	assert.Contains(t, stdout, `no digest and either no tag or the tag "latest"`)
	assert.Contains(t, stdout, "cartographer check ./manifests --images")
	assert.Contains(t, stdout, "Also report images that have no digest and either no tag or the tag latest")
}

// Without -o, the extension of --out picks the format of the report.
func TestCheckCommand_FormatFromExtension(t *testing.T) {
	input := writeTestInput(t, brokenShop)

	tests := []struct {
		file   string
		args   []string
		format string
	}{
		{file: "report.json", format: formatJSON},
		{file: "REPORT.JSON", format: formatJSON},
		{file: "report.txt", format: formatText},
		{file: "report", format: formatText},
		{file: "comment.md", format: formatText},
		{file: "report.log", format: formatText},
		{file: "report.json", args: []string{"-o", "text"}, format: formatText},
		{file: "report.json", args: []string{"-o", "github"}, format: formatGitHub},
		{file: "report.txt", args: []string{"-o", "json"}, format: formatJSON},
	}
	for _, tt := range tests {
		t.Run(strings.Join(append([]string{tt.file}, tt.args...), " "), func(t *testing.T) {
			_, want, _ := run(t, "", "check", input, "-o", tt.format)
			file := filepath.Join(t.TempDir(), tt.file)

			code, stdout, stderr := run(t, "", append([]string{"check", input, "--out", file}, tt.args...)...)

			require.Equal(t, exitFound, code, stderr)
			assert.Empty(t, stdout)
			assert.Empty(t, stderr)
			assertContent(t, file, want)
		})
	}

	t.Run("a .json report is accepted as a baseline", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "baseline.json")
		code, _, stderr := run(t, "", "check", input, "--out", file)
		require.Equal(t, exitFound, code, stderr)

		code, _, stderr = run(t, "", "check", input, "--baseline", file)

		assert.Equal(t, exitOK, code, stderr)
	})

	for name, args := range map[string][]string{"no --out": nil, "--out -": {"--out", "-"}} {
		t.Run(name+" is text on stdout", func(t *testing.T) {
			t.Chdir(t.TempDir())
			_, want, _ := run(t, "", "check", input, "-o", formatText)

			code, stdout, stderr := run(t, "", append([]string{"check", input}, args...)...)

			require.Equal(t, exitFound, code, stderr)
			assert.Equal(t, want, stdout)
			assert.NoFileExists(t, "-")
		})
	}

	for _, format := range []string{"xml", ""} {
		t.Run("unknown format "+strconv.Quote(format), func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "report.json")

			code, stdout, stderr := run(t, "", "check", input, "-o", format, "--out", file)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, fmt.Sprintf("unknown output format %q: use text, json or github", format))
			assert.NoFileExists(t, file)
		})
	}

	t.Run("help", func(t *testing.T) {
		code, stdout, stderr := run(t, "", "check", "--help")

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, "-o, --output format")
		assert.Contains(t, stdout, "Report format: text, json or github (default: from the extension of --out, else text)")
		assert.NotContains(t, stdout, `(default "text")`)
	})
}

// A check without findings writes nothing, which would leave the manifest empty.
// --out may be the baseline, which the run reads too, so that it can be refreshed.
func TestCheckCommand_OutIsInput(t *testing.T) {
	// baselineNamed returns a baseline of brokenShop under name, and its content.
	baselineNamed := func(t *testing.T, name string) (string, string) {
		t.Helper()
		file := filepath.Join(t.TempDir(), name)
		content, err := os.ReadFile(writeBaseline(t, brokenShop))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(file, content, 0o600))
		return file, string(content)
	}
	alias := map[string]func(oldname, newname string) error{"a symlink": os.Symlink, "a hard link": os.Link}

	refused := []struct {
		name  string
		file  string
		flags []string
	}{
		{name: "-o text over the baseline", file: "baseline.json", flags: []string{"-o", "text"}},
		{name: "-o github over the baseline", file: "baseline.json", flags: []string{"-o", "github"}},
		{name: "text from the extension", file: "baseline.txt"},
		{name: "text for want of an extension", file: "baseline"},
	}
	for _, tt := range refused {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			file, content := baselineNamed(t, tt.file)

			args := append([]string{writeTestInput(t, brokenShop), "--baseline", file, "--out", file}, tt.flags...)
			assertCheckError(t, "", fmt.Sprintf(
				"Error: --out %q is the baseline, which only a JSON report may replace: use -o json\n", file), args...)
			assertContent(t, file, content)
		})
	}

	for name, link := range alias {
		t.Run("text over "+name+" to the baseline is refused", func(t *testing.T) {
			file, content := baselineNamed(t, "baseline.json")
			other := filepath.Join(filepath.Dir(file), "other.txt")
			require.NoError(t, link(file, other))

			assertCheckError(t, brokenShop, "is the baseline", "--baseline", file, "--out", other)
			assertContent(t, file, content)
		})
	}

	t.Run("-o json refreshes a baseline without an extension", func(t *testing.T) {
		file, _ := baselineNamed(t, "baseline")

		code, _, stderr := run(t, brokenShop, "check", "--baseline", file, "-o", "json", "--out", file)

		require.Equal(t, exitOK, code, stderr)
		known, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Contains(t, string(known), `"baselined"`)
	})

	// The report would follow the baseline in its file, as after `>> file`. The
	// buffers of run stand for the streams, and the files for what they go to.
	streams := []struct {
		name                   string
		onStdout, onStderr     bool
		toldStdout, toldStderr bool
	}{
		{name: "stdout", onStdout: true, toldStderr: true},
		{name: "stderr", onStderr: true, toldStdout: true},
		{name: "stdout and stderr", onStdout: true, onStderr: true},
	}
	for _, tt := range streams {
		for mode, flag := range map[string]int{"append": os.O_WRONLY | os.O_APPEND, "read-write": os.O_RDWR} {
			for _, format := range []string{"json", "text"} {
				t.Run("-o "+format+" over the baseline on "+tt.name+" "+mode+" is refused", func(t *testing.T) {
					file, content := baselineNamed(t, "baseline.json")
					if tt.onStdout {
						useAsStream(t, &os.Stdout, file, flag)
					}
					if tt.onStderr {
						useAsStream(t, &os.Stderr, file, flag)
					}

					code, stdout, stderr := run(t, brokenShop, "check", "--baseline", file, "--out", file, "-o", format)

					assert.Equal(t, exitError, code)
					refusal := fmt.Sprintf("Error: --out %q is the baseline, and writing to it through", file)
					for _, stream := range []struct {
						got  string
						told bool
					}{{stdout, tt.toldStdout}, {stderr, tt.toldStderr}} {
						if stream.told {
							assert.Contains(t, stream.got, refusal)
						} else {
							assert.Empty(t, stream.got)
						}
					}
					assertContent(t, file, content)
				})
			}
		}
	}

	t.Run("another --out with the baseline on stdout", func(t *testing.T) {
		file, content := baselineNamed(t, "baseline.json")
		useAsStream(t, &os.Stdout, file, os.O_WRONLY|os.O_APPEND)
		out := filepath.Join(t.TempDir(), "report.json")

		code, _, stderr := run(t, brokenShop, "check", "--baseline", file, "--out", out)

		require.Equal(t, exitOK, code, stderr)
		assert.FileExists(t, out)
		assertContent(t, file, content)
	})

	t.Run("the baseline with another file on stdout is refreshed", func(t *testing.T) {
		file, content := baselineNamed(t, "baseline.json")
		log := tempFile(t, "log-*", "")
		useAsStream(t, &os.Stdout, log, os.O_WRONLY|os.O_APPEND)

		code, _, stderr := run(t, brokenShop, "check", "--baseline", file, "--out", file, "-o", "json")

		require.Equal(t, exitOK, code, stderr)
		known, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.NotEqual(t, content, string(known))
		assert.Contains(t, string(known), `"baselined"`)
		assertContent(t, log, "")
	})

	t.Run("text to another file than the baseline", func(t *testing.T) {
		file, content := baselineNamed(t, "baseline.json")
		out := filepath.Join(t.TempDir(), "report.txt")

		code, _, stderr := run(t, brokenShop, "check", "--baseline", file, "--out", out)

		require.Equal(t, exitOK, code, stderr)
		assert.FileExists(t, out)
		assertContent(t, file, content)
	})

	const (
		lossRefused = "Error: --out %q is the baseline, and this run would drop %d of its %d entries: " +
			"it did not find them or did not check them. To drop them, run again without --baseline. " +
			"To keep them, write to another file\n"
		moreBroken = `---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: more, namespace: shop}
spec: {defaultBackend: {service: {name: more-svc, port: {number: 80}}}}
`
	)
	excluded := []string{"--exclude", "Secret"}
	assumed := []string{"--assume-exists", "Secret/*"}
	images := []string{"--images"}
	optional := strings.Replace(brokenShop, "{name: api-creds}", "{name: api-creds, optional: true}", 1)

	lossy := []struct {
		name          string
		before, after string
		beforeFlags   []string
		afterFlags    []string
		lost, entries int
	}{
		{name: "no --images after a baseline with it", before: floating, beforeFlags: images, after: floating,
			lost: 2, entries: 3},
		{name: "--exclude", before: brokenShop, after: brokenShop, afterFlags: excluded, lost: 1, entries: 2},
		{name: "--assume-exists", before: brokenShop, after: brokenShop, afterFlags: assumed, lost: 1, entries: 2},
		{name: "another input", before: brokenShop, after: lonelyYAML, lost: 2, entries: 2},
		{name: "an object that is now created", before: createdReader, after: createdYAML, lost: 1, entries: 1},
		{name: "a reference that is now optional", before: brokenShop, after: optional, lost: 1, entries: 2},
		{name: "a new finding and a lost one", before: brokenShop, after: brokenShop + moreBroken,
			afterFlags: excluded, lost: 1, entries: 2},
	}
	for _, tt := range lossy {
		t.Run(tt.name+" is refused", func(t *testing.T) {
			file := writeBaseline(t, tt.before, tt.beforeFlags...)
			content, err := os.ReadFile(file)
			require.NoError(t, err)

			args := append([]string{writeTestInput(t, tt.after), "--baseline", file, "--out", file}, tt.afterFlags...)
			assertCheckError(t, "", fmt.Sprintf(lossRefused, file, tt.lost, tt.entries), args...)
			assertContent(t, file, string(content))
		})
	}

	for name, link := range alias {
		t.Run("a loss through "+name+" is refused", func(t *testing.T) {
			file, content := baselineNamed(t, "baseline.json")
			other := filepath.Join(filepath.Dir(file), "other.json")
			require.NoError(t, link(file, other))

			assertCheckError(t, brokenShop, fmt.Sprintf(lossRefused, other, 1, 2),
				"--baseline", file, "--out", other, "--exclude", "Secret")
			assertContent(t, file, content)
		})
	}

	// A refresh that only adds entries loses nothing.
	for name, flags := range map[string][]string{
		"no flags": nil, "--images": images, "--exclude": excluded, "--assume-exists": assumed,
	} {
		t.Run("a new finding with "+name+" is added", func(t *testing.T) {
			file := writeBaseline(t, brokenShop, flags...)
			args := append([]string{"check", "--baseline", file, "--out", file}, flags...)

			code, _, stderr := run(t, brokenShop+moreBroken, args...)

			require.Equal(t, exitFound, code, stderr)
			code, _, stderr = run(t, brokenShop+moreBroken, args...)
			assert.Equal(t, exitOK, code, stderr)
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Contains(t, string(data), "more-svc")
		})
	}

	t.Run("a baseline refreshed in place goes on suppressing", func(t *testing.T) {
		file := writeBaseline(t, brokenShop)

		for range 2 {
			code, _, stderr := run(t, brokenShop, "check", "--baseline", file, "--out", file)
			require.Equal(t, exitOK, code, stderr)
		}

		assertCheck(t, brokenShop, wantReport{
			skipped: []string{optionalFlags, missingCreds + " baselined", missingService + " baselined"},
			summary: "0 broken references; 3 skipped (1 optional, 2 baselined)",
		}, "--baseline", file)
	})

	for name, flags := range map[string][]string{
		"json":   {"-o", "json"},
		"text":   {"-o", "text"},
		"github": {"-o", "github"},
	} {
		t.Run("a loss written to another file in "+name, func(t *testing.T) {
			file, content := baselineNamed(t, "baseline.json")
			out := filepath.Join(t.TempDir(), "other")
			writeFile(t, out, "left from an earlier run")
			args := append([]string{"check", "--baseline", file, "--out", out, "--exclude", "Secret"}, flags...)

			code, _, stderr := run(t, brokenShop, args...)

			require.Equal(t, exitOK, code, stderr)
			data, err := os.ReadFile(out)
			require.NoError(t, err)
			assert.NotContains(t, string(data), "earlier run")
			assertContent(t, file, content)
		})
	}

	t.Run("a manifest without findings", func(t *testing.T) {
		input := writeTestInput(t, lonelyYAML)

		assertRefused(t, input, map[string]string{input: lonelyYAML}, "check", input)
	})

	t.Run("a baseline is refreshed in place", func(t *testing.T) {
		input := writeTestInput(t, brokenShop)
		baseline := writeBaseline(t, brokenShop)

		code, _, stderr := run(t, "", "check", input, "--baseline", baseline, "--out", baseline)

		assert.Equal(t, exitOK, code, stderr)
		data, err := os.ReadFile(baseline)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"schemaVersion"`)
	})
}

// The help must not promise for every rule what only three of them do.
func TestCheckCommand_PlaceholderHelp(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	require.Equal(t, exitOK, code, stderr)
	text := strings.Join(strings.Fields(stdout), " ")
	assert.Contains(t, text, `A "${...}" in a name is filled in later. When the missing object, key, port or `+
		`listener has one, check skips the reference, as placeholder if no other reason comes first. A declared key, `+
		`port or listener name with a "${...}" may stand for the name that is asked for, but only where the text `+
		`around each "${...}" fits. Then nothing is said of it. With --cluster, every name is read as it is written.`)
	assert.Contains(t, text, `An image without a tag is skipped as placeholder when the part after its last "/" `+
		`has a "${...}".`)
	assert.NotContains(t, text, `is not checked for a probe or hook`)
	assert.NotContains(t, text, `may have the one that is asked for`)
	assert.NotContains(t, text, `an image without a tag that has one`)
}
