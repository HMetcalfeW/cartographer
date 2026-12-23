package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// keyPod is the Pod shop/api with the spec, and object the ConfigMap or
// Secret shop/cfg with further top level fields.
func keyPod(spec string) string {
	return "apiVersion: v1\nkind: Pod\nmetadata: {name: api, namespace: shop}\nspec: " + spec
}

func object(kind, fields string) string {
	return "apiVersion: v1\nkind: " + kind + "\nmetadata: {name: cfg, namespace: shop}\n" + fields
}

// envPod reads keys of the Secret shop/cfg, one entry of env for each.
func envPod(refs ...string) string {
	env := make([]string, len(refs))
	for i, ref := range refs {
		env[i] = "{name: E, valueFrom: {secretKeyRef: {name: cfg, " + ref + "}}}"
	}
	return keyPod("{containers: [{name: c, env: [" + strings.Join(env, ", ") + "]}]}")
}

func missingKey(reason, kind, key string) check.Finding {
	return check.Finding{From: "shop/Pod/api", To: "shop/" + kind + "/cfg", Reason: reason, Key: key}
}

// keySpecs holds, for each place that names a key, a pod spec that reads the
// key K of the ConfigMap or Secret cfg.
var keySpecs = []struct {
	name, reason string
	spec         func(kind string) string
}{
	{"env of containers", "env", func(kind string) string { return envSpec("containers", kind) }},
	{"env of initContainers", "env", func(kind string) string { return envSpec("initContainers", kind) }},
	{"env of ephemeralContainers", "env", func(kind string) string { return envSpec("ephemeralContainers", kind) }},
	{"items of a volume", "volume", func(kind string) string {
		return "{volumes: [{name: v, " + volumeSource(kind, "secretName", ", items: [{key: K, path: p}]") + "}]}"
	}},
	{"items of a projected source", "volume", func(kind string) string {
		return "{volumes: [{name: v, projected: {sources: [{" + volumeSource(kind, "name", ", items: [{key: K, path: p}]") + "}]}}]}"
	}},
	{"subPath of containers", "volume", func(kind string) string { return subPathSpec("containers", kind) }},
	{"subPath of initContainers", "volume", func(kind string) string { return subPathSpec("initContainers", kind) }},
}

func envSpec(list, kind string) string {
	ref := "secretKeyRef"
	if kind == "ConfigMap" {
		ref = "configMapKeyRef"
	}
	return "{" + list + ": [{name: c, env: [{name: E, valueFrom: {" + ref + ": {name: cfg, key: K}}}]}]}"
}

func volumeSource(kind, secretName, rest string) string {
	if kind == "ConfigMap" {
		return "configMap: {name: cfg" + rest + "}"
	}
	return "secret: {" + secretName + ": cfg" + rest + "}"
}

func subPathSpec(list, kind string) string {
	return "{volumes: [{name: v, " + volumeSource(kind, "secretName", "") + "}], " +
		list + ": [{name: c, volumeMounts: [{name: v, mountPath: /etc/k, subPath: K}]}]}"
}

func TestRun_Keys(t *testing.T) {
	fields := []struct{ kind, field string }{
		{"ConfigMap", "data"}, {"ConfigMap", "binaryData"},
		{"Secret", "data"}, {"Secret", "stringData"},
	}
	for _, place := range keySpecs {
		for _, f := range fields {
			t.Run(place.name+" of a "+f.kind+" with "+f.field, func(t *testing.T) {
				pod := keyPod(place.spec(f.kind))

				has := check.Run(build(t, pod, object(f.kind, f.field+": {other: eA==, K: eA==}")), check.Options{})
				lacks := check.Run(build(t, pod, object(f.kind, f.field+": {other: eA==}")), check.Options{})

				assertFindings(t, has)
				assertSkips(t, has)
				assertOutcome(t, lacks, missingKey(place.reason, f.kind, "K"), "")
			})
		}
	}
}

// The key that a subPath takes is the path after cleaning.
func TestRun_KeysSubPathIsCleaned(t *testing.T) {
	tests := []struct{ name, subPath, key string }{
		{"a path that cleans to the key", "./dir/../K", "K"},
		{"a key that starts with a dot", ".dockerconfigjson", ".dockerconfigjson"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := keyPod("{volumes: [{name: v, secret: {secretName: cfg}}]," +
				" containers: [{volumeMounts: [{name: v, mountPath: /m, subPath: " + tt.subPath + "}]}]}")

			report := check.Run(build(t, pod, object("Secret", "data: {a: eA==}")), check.Options{})

			assertOutcome(t, report, missingKey("volume", "Secret", tt.key), "")
		})
	}
}

func TestRun_KeysOfWorkloads(t *testing.T) {
	spec := "{containers: [{name: c, env: [{name: E, valueFrom: {secretKeyRef: {name: cfg, key: K}}}]}]}"
	tests := []struct{ name, manifest, from string }{
		{
			name: "CronJob",
			manifest: `
apiVersion: batch/v1
kind: CronJob
metadata: {name: api, namespace: shop}
spec: {jobTemplate: {spec: {template: {spec: ` + spec + `}}}}`,
			from: "shop/CronJob/api",
		},
		{
			name: "custom workload with a pod template",
			manifest: `
apiVersion: apps.kruise.io/v1alpha1
kind: CloneSet
metadata: {name: api, namespace: shop}
spec: {template: {spec: ` + spec + `}}`,
			from: "shop/CloneSet.apps.kruise.io/api",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifest, object("Secret", "data: {other: eA==}")), check.Options{})

			assertOutcome(t, report, check.Finding{From: tt.from, To: "shop/Secret/cfg", Reason: "env", Key: "K"}, "")
		})
	}
}

// Each input reads a key that looks to be missing and must not be reported.
func TestRun_KeysNotReported(t *testing.T) {
	secret := object("Secret", "data: {app.yaml: eA==}")
	mount := func(volume, mounts string) string {
		return keyPod("{volumes: [{name: v, " + volume + "}], containers: [{name: c, volumeMounts: [" + mounts + "]}]}")
	}
	subPath := func(rest string) string { return "{name: v, mountPath: /m, " + rest + "}" }
	const whole = "secret: {secretName: cfg}"

	tests := []struct {
		name      string
		manifests []string
	}{
		{"the key is there", []string{envPod("key: app.yaml"), secret}},
		{"the key is in the second declaration", []string{envPod("key: app.yaml"), object("Secret", "data: {a: eA==}"), secret}},
		{"data is a list", []string{envPod("key: K"), object("Secret", "data: [a]")}},
		{"stringData is a value", []string{envPod("key: K"), object("Secret", "data: {a: eA==}\nstringData: x")}},
		{"one of two declarations cannot be read", []string{envPod("key: K"), secret, object("Secret", "data: x")}},
		{"empty key", []string{envPod(`key: ""`), secret}},
		{"key that is not a string", []string{envPod("key: 7"), secret}},
		{"name that is not a string", []string{keyPod("{containers: [{env: [{valueFrom: {secretKeyRef: {name: 7, key: K}}}]}]}"), secret}},
		{"envFrom", []string{keyPod("{containers: [{envFrom: [{secretRef: {name: cfg}}]}]}"), secret}},
		{"fieldRef", []string{keyPod("{containers: [{env: [{valueFrom: {fieldRef: {fieldPath: metadata.name}}}]}]}"), secret}},
		{"subPath with items", []string{mount("secret: {secretName: cfg, items: [{key: app.yaml, path: x}]}", subPath("subPath: x")), secret}},
		{"subPathExpr", []string{mount(whole, subPath("subPath: K, subPathExpr: $(POD)")), secret}},
		{"subPath of a projected volume", []string{mount("projected: {sources: [{secret: {name: cfg}}]}", subPath("subPath: K")), secret}},
		{"subPath that cleans to the key", []string{mount(whole, subPath("subPath: ./app.yaml")), secret}},
		{"subPath that is the whole volume", []string{mount(whole, subPath("subPath: .")), secret}},
		{"subPath through the kubelet's link", []string{mount(whole, subPath("subPath: ..data/app.yaml")), secret}},
		{"subPath through the kubelet's link, once cleaned", []string{mount(whole, subPath("subPath: ./..data/app.yaml")), secret}},
		{"mount without subPath", []string{mount(whole, "{name: v, mountPath: /m}"), secret}},
		{"subPath of another volume", []string{mount(whole, "{name: w, mountPath: /m, subPath: K}"), secret}},
		{"subPath of an emptyDir beside the volume", []string{keyPod(
			"{volumes: [{name: v, secret: {secretName: cfg}}, {name: tmp, emptyDir: {}}]," +
				" containers: [{volumeMounts: [{name: tmp, mountPath: /m, subPath: K}]}]}"), secret}},
		{"subPath of ephemeralContainers", []string{keyPod(
			"{volumes: [{name: v, secret: {secretName: cfg}}]," +
				" ephemeralContainers: [{volumeMounts: [{name: v, mountPath: /m, subPath: K}]}]}"), secret}},
		{"pod spec that is a list", []string{keyPod("[a]"), secret}},

		{"optional key reference", []string{envPod("key: K, optional: true"), secret}},
		{"optional volume", []string{keyPod("{volumes: [{name: v, secret: {secretName: cfg, optional: true, items: [{key: K, path: p}]}}]}"), secret}},
		{"optional projected source", []string{keyPod("{volumes: [{name: v, projected: {sources: [{secret: {name: cfg, optional: true, items: [{key: K, path: p}]}}]}}]}"), secret}},
		{"subPath of an optional volume", []string{mount("secret: {secretName: cfg, optional: true}", subPath("subPath: K")), secret}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), check.Options{})

			assertFindings(t, report)
			assertSkips(t, report)
		})
	}
}

func TestRun_KeysOfAMissingObject(t *testing.T) {
	report := check.Run(build(t, envPod("key: K"), apiSecret), check.Options{})

	assertOutcome(t, report, check.Finding{From: "shop/Pod/api", To: "shop/Secret/cfg", Reason: "env"}, "")
}

func TestRun_KeysRequiredBesideOptional(t *testing.T) {
	const optional, required = "key: K, optional: true", "key: K"
	volumes := func(first, second string) string {
		source := func(rest string) string {
			return "{name: v, secret: {secretName: cfg, items: [{key: K, path: p}]" + rest + "}}"
		}
		return keyPod("{volumes: [" + source(first) + ", " + source(second) + "]}")
	}
	tests := []struct{ name, pod, reason string }{
		{"env, optional first", envPod(optional, required), "env"},
		{"env, required first", envPod(required, optional), "env"},
		{"volume, optional first", volumes(", optional: true", ""), "volume"},
		{"volume, required first", volumes("", ", optional: true"), "volume"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.pod, object("Secret", "data: {a: eA==}")), check.Options{})

			assertOutcome(t, report, missingKey(tt.reason, "Secret", "K"), "")
		})
	}
}

// One finding for each From, To, Reason and Key, after those about missing
// objects, however the input orders them.
func TestRun_KeysOnceEachAndSorted(t *testing.T) {
	read := func(kind, key string) string {
		return "{name: E, valueFrom: {" + kind + ": {name: cfg, key: " + key + "}}}"
	}
	env := strings.Join([]string{read("secretKeyRef", "b"), read("secretKeyRef", "a"), read("configMapKeyRef", "z")}, ", ")
	pod := keyPod("{containers: [{env: [" + env + "]}, {env: [" + env + "]}]," +
		" volumes: [{name: v, secret: {secretName: cfg, items: [{key: a, path: a}]}}]}")
	later := `
apiVersion: v1
kind: Pod
metadata: {name: web, namespace: shop}
spec: {serviceAccountName: gone}`

	report := check.Run(build(t, later, pod, pod,
		object("Secret", "data: {c: eA==}"), object("ConfigMap", "data: {c: x}")), check.Options{})

	assertFindings(t, report,
		check.Finding{From: "shop/Pod/web", To: "shop/ServiceAccount/gone", Reason: "serviceAccount"},
		missingKey("env", "ConfigMap", "z"),
		missingKey("env", "Secret", "a"),
		missingKey("env", "Secret", "b"),
		missingKey("volume", "Secret", "a"),
	)
}

// buildWith is build with options, such as those of -n and --refs.
func buildWith(t *testing.T, opts dependency.Options, manifests ...string) *dependency.Graph {
	t.Helper()
	g := build(t, manifests...)
	var objs []*unstructured.Unstructured
	for _, n := range g.Nodes {
		objs = append(objs, g.Objects(n.Ref)...)
	}
	return dependency.Build(objs, opts)
}

// A pod reads from its own namespace only, while the graph links one without a
// namespace to the only Secret of the name, wherever that is.
func TestRun_KeysOfTheOwnNamespaceOnly(t *testing.T) {
	const (
		deployment = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api}
spec:
  template:
    spec:
      containers:
        - env: [{name: P, valueFrom: {secretKeyRef: {name: db-creds, key: password}}}]`
		secret = `
apiVersion: v1
kind: Secret
metadata: {name: db-creds, namespace: monitoring}
data: {token: eA==}`
	)

	for name, namespace := range map[string]string{"no default namespace": "", "another default namespace": "shop"} {
		t.Run(name, func(t *testing.T) {
			g := buildWith(t, dependency.Options{DefaultNamespace: namespace}, deployment, secret)
			require.Len(t, g.Edges, 1)
			require.Equal(t, "monitoring/Secret/db-creds", g.Edges[0].To.ID())

			report := check.Run(g, check.Options{})

			assertFindings(t, report)
			assertSkips(t, report)
		})
	}

	t.Run("the default namespace is that of the Secret", func(t *testing.T) {
		g := buildWith(t, dependency.Options{DefaultNamespace: "monitoring"}, deployment, secret)

		report := check.Run(g, check.Options{})

		assertOutcome(t, report, check.Finding{From: "monitoring/Deployment/api",
			To: "monitoring/Secret/db-creds", Reason: "env", Key: "password"}, "")
	})
}

// A --refs path that ends in "env/name" has the reason of an env entry, and may
// name a Secret of another namespace, which the pod does not read.
func TestRun_KeysNotOfAReferenceToAnotherNamespace(t *testing.T) {
	rules, err := dependency.LoadRules(strings.NewReader(
		`nameReference: [{kind: Secret, fieldSpecs: [{kind: Runner, path: spec/env/name}]}]`))
	require.NoError(t, err)
	g := buildWith(t, dependency.Options{Rules: rules}, `
apiVersion: acme.io/v1
kind: Runner
metadata: {name: r, namespace: a}
spec:
  env: {name: cfg, namespace: b}
  template:
    spec:
      containers:
        - env: [{name: E, valueFrom: {secretKeyRef: {name: cfg, key: K}}}]`, `
apiVersion: v1
kind: Secret
metadata: {name: cfg, namespace: a}
data: {K: eA==}`, `
apiVersion: v1
kind: Secret
metadata: {name: cfg, namespace: b}
data: {other: eA==}`)
	require.Len(t, g.Edges, 2)

	report := check.Run(g, check.Options{})

	assertFindings(t, report)
	assertSkips(t, report)
}

func TestRun_KeysWithoutTheObjects(t *testing.T) {
	built := build(t, envPod("key: K"), object("Secret", "data: {a: eA==}"))

	report := check.Run(&dependency.Graph{Nodes: built.Nodes, Edges: built.Edges}, check.Options{})

	assertFindings(t, report)
	assertSkips(t, report)
}

func TestRun_KeysFilledBySomethingElse(t *testing.T) {
	const tokenType = "type: kubernetes.io/service-account-token\ndata: {extra: eA==}"

	tests := []struct {
		name    string
		key     string
		secrets []string
		why     string
	}{
		{"no data", "K", []string{""}, "assumed"},
		{"null data", "K", []string{"data: null"}, "assumed"},
		{"empty data", "K", []string{"data: {}\nstringData: {}"}, "assumed"},
		{"two empty declarations", "K", []string{"data: {}", ""}, "assumed"},
		{"one of two declarations has a key", "K", []string{"", "data: {a: eA==}"}, ""},
		{"a key, then an empty declaration", "K", []string{"data: {a: eA==}", "data: {}"}, ""},
		{"data with a key and empty stringData", "K", []string{"data: {a: eA==}\nstringData: {}"}, ""},
		{"token of a token Secret", "token", []string{tokenType}, "assumed"},
		{"CA of a token Secret", "ca.crt", []string{tokenType}, "assumed"},
		{"namespace of a token Secret", "namespace", []string{tokenType}, "assumed"},
		{"another key of a token Secret", "K", []string{tokenType}, ""},
		{"token of an Opaque Secret", "token", []string{"type: Opaque\ndata: {a: eA==}"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manifests := []string{envPod("key: " + tt.key)}
			for _, fields := range tt.secrets {
				manifests = append(manifests, object("Secret", fields))
			}

			report := check.Run(build(t, manifests...), check.Options{})

			assertOutcome(t, report, missingKey("env", "Secret", tt.key), tt.why)
		})
	}
}

func TestRun_KeysOfAConfigMapWithoutAny(t *testing.T) {
	pod := keyPod(envSpec("containers", "ConfigMap"))
	for name, fields := range map[string]string{"absent": "", "only stringData": "stringData: {K: x}"} {
		t.Run(name, func(t *testing.T) {
			report := check.Run(build(t, pod, object("ConfigMap", fields)), check.Options{})

			assertOutcome(t, report, missingKey("env", "ConfigMap", "K"), "assumed")
		})
	}
}

func TestRun_KeyEscapes(t *testing.T) {
	finding := missingKey("env", "Secret", "K")
	secret := object("Secret", "data: {a: eA==}")
	annotated := strings.Replace(envPod("key: K"), "namespace: shop}",
		`namespace: shop, annotations: {cartographer/ignore-missing: "Secret/cfg: filled by a job"}}`, 1)
	baseline := []check.Finding{finding}

	tests := []struct {
		name      string
		manifests []string
		opts      check.Options
		why       string
	}{
		{"excluded source", []string{envPod("key: K"), secret}, check.Options{Excluded: only(finding.From)}, "excluded"},
		{"excluded target", []string{envPod("key: K"), secret}, check.Options{Excluded: only(finding.To)}, "excluded"},
		{"annotated", []string{annotated, secret}, check.Options{}, "annotated"},
		{"baselined", []string{envPod("key: K"), secret}, check.Options{Baseline: baseline}, "baselined"},
		{"baseline has another key", []string{envPod("key: K"), secret},
			check.Options{Baseline: []check.Finding{missingKey("env", "Secret", "a")}}, ""},

		{"excluded before assumed", []string{annotated, object("Secret", "")},
			check.Options{Excluded: only(finding.From), Baseline: baseline}, "excluded"},
		{"assumed before annotated", []string{annotated, object("Secret", "")}, check.Options{Baseline: baseline}, "assumed"},
		{"annotated before baselined", []string{annotated, secret}, check.Options{Baseline: baseline}, "annotated"},

		{"assume-exists says nothing of a key", []string{envPod("key: K"), secret},
			check.Options{AssumeExists: patterns(t, "*", "Secret/cfg")}, ""},
		{"never unread", []string{envPod("key: K"), secret},
			check.Options{Read: func(schema.GroupKind) bool { return false }}, ""},
		{"never external", []string{envPod("key: K"), secret}, check.Options{Complete: false}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), tt.opts)

			assertOutcome(t, report, finding, tt.why)
		})
	}
}

// A key in a manifest must not be able to forge a line of the report or send
// control sequences to the terminal. The data keeps the key as it is.
func TestReport_HostileKeys(t *testing.T) {
	const (
		written = `"k\nERROR a -> b\x1b[2K\u202e"`
		raw     = "k\nERROR a -> b\x1b[2K\u202e"
		shown   = `k\nERROR a -> b\x1b[2K\u202e`
	)

	report := check.Run(build(t, envPod("key: "+written), object("Secret", "data: {a: eA==}")), check.Options{})

	assertFindings(t, report, missingKey("env", "Secret", raw))
	assert.Equal(t, `ERROR shop/Pod/api -> shop/Secret/cfg (env): key "`+shown+"\" not in input\n1 broken reference\n",
		report.Text())
	assert.Contains(t, report.JSON(), `"key": "k\nERROR a -> b\u001b[2K\u202e"`)
	baseline, err := check.ReadBaseline(strings.NewReader(report.JSON()))
	require.NoError(t, err)
	assert.Equal(t, report.Findings, baseline)
}
