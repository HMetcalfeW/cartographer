package dependency_test

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	// webRollout names one object in each way that a pod template can, and has
	// the objects that select its pods.
	webRollout = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: web, namespace: shop}
spec:
  strategy:
    canary: {canaryService: web-canary, stableService: web-canary}
  template:
    metadata: {labels: {app: web}}
    spec:
      serviceAccountName: web
      containers:
        - name: web
          envFrom:
            - secretRef: {name: web-creds}
            - configMapRef: {name: web-config, optional: true}
      volumes:
        - name: tls
          secret: {secretName: web-tls}
---
apiVersion: v1
kind: Service
metadata: {name: web-canary, namespace: shop}
spec: {selector: {app: web}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: web, namespace: shop}
spec: {podSelector: {matchLabels: {app: web}}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: web, namespace: shop}
spec: {selector: {matchLabels: {app: web}}}
`

	// argoConfig is a part of the file that Argo Rollouts publishes.
	argoConfig = `
nameReference:
  - kind: ConfigMap
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/template/spec/containers/envFrom/configMapRef/name}
  - kind: Secret
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/template/spec/volumes/secret/secretName}
      - {kind: Rollout, path: spec/template/spec/containers/envFrom/secretRef/name}
  - kind: ServiceAccount
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/template/spec/serviceAccountName}
  - kind: Service
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/strategy/canary/canaryService}
      - {kind: Rollout, path: spec/strategy/canary/stableService}
`
)

func TestPodSpec_CustomKinds(t *testing.T) {
	const (
		spec     = "{containers: [{name: c}]}"
		template = "spec: {template: {spec: " + spec + "}}"
	)
	want := map[string]any{"containers": []any{map[string]any{"name": "c"}}}
	tests := []struct {
		name, apiVersion, kind, body string
		want                         any
	}{
		{name: "an Argo Rollout", apiVersion: "argoproj.io/v1alpha1", kind: "Rollout", body: template, want: want},
		{name: "a CloneSet", apiVersion: "apps.kruise.io/v1alpha1", kind: "CloneSet", body: template, want: want},
		{name: "a Knative Service", apiVersion: "serving.knative.dev/v1", kind: "Service", body: template, want: want},
		{name: "a ReplicationController", apiVersion: "v1", kind: "ReplicationController", body: template, want: want},
		{
			name: "a NodePool", apiVersion: "karpenter.sh/v1", kind: "NodePool",
			body: "spec: {template: {spec: {nodeClassRef: {name: c}}}}",
		},
		{name: "empty containers", apiVersion: "example.com/v1", kind: "Rollout", body: "spec: {template: {spec: {containers: []}}}"},
		{
			name: "containers that are not a list", apiVersion: "example.com/v1", kind: "Rollout",
			body: "spec: {template: {spec: {containers: {name: c}}}}",
		},
		{
			name: "only init containers", apiVersion: "example.com/v1", kind: "Rollout",
			body: "spec: {template: {spec: {initContainers: [{name: c}]}}}",
		},
		{name: "a template under another key", apiVersion: "example.com/v1", kind: "Rollout", body: "spec: {podTemplate: {spec: " + spec + "}}"},
		{name: "a template at the top", apiVersion: "v1", kind: "PodTemplate", body: "template: {spec: " + spec + "}"},
		{name: "a spec that is a pod spec", apiVersion: "example.com/v1", kind: "Widget", body: "spec: " + spec},
		{name: "a template that is not a mapping", apiVersion: "example.com/v1", kind: "Widget", body: "spec: {template: hunter2}"},
		// A kind with a row keeps its path, and no other place is searched.
		{name: "a custom CronJob with a plain template", apiVersion: "example.com/v1", kind: "CronJob", body: template},
		{name: "a custom Pod with a template", apiVersion: "example.com/v1", kind: "Pod", body: template, want: map[string]any{
			"template": map[string]any{"spec": want},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj := parseOne(t, "apiVersion: "+tt.apiVersion+"\nkind: "+tt.kind+"\nmetadata: {name: x}\n"+tt.body+"\n")

			got, err := dependency.PodSpec(obj)

			require.NoError(t, err)
			if tt.want == nil {
				assert.Nil(t, got)
				return
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCustom_Rollout(t *testing.T) {
	const from = "shop/Rollout.argoproj.io/web "
	builtIn := []string{
		"shop/NetworkPolicy/web -podSelector-> shop/Rollout.argoproj.io/web",
		"shop/PodDisruptionBudget/web -pdbSelector-> shop/Rollout.argoproj.io/web",
		from + "-envFrom?-> shop/ConfigMap/web-config",
		from + "-envFrom-> shop/Secret/web-creds",
		from + "-volume-> shop/Secret/web-tls",
		from + "-serviceAccount-> shop/ServiceAccount/web",
		"shop/Service/web-canary -selector-> shop/Rollout.argoproj.io/web",
	}

	t.Run("without --refs", func(t *testing.T) {
		g := buildYAML(t, webRollout, dependency.Options{})

		assert.ElementsMatch(t, builtIn, edgeList(g))
		assertInEveryFormat(t, g, "web-canary", "web-config", "web-creds", "web-tls", "ServiceAccount/web",
			"NetworkPolicy/web", "PodDisruptionBudget/web")
	})

	// Two fields that only the file knows name one Service, and each is a reason.
	t.Run("the file adds only what it alone knows", func(t *testing.T) {
		assert.ElementsMatch(t, append([]string{
			from + "-canaryService-> shop/Service/web-canary",
			from + "-stableService-> shop/Service/web-canary",
		}, builtIn...), refsEdges(t, webRollout, argoConfig))
	})

	t.Run("a custom kind is not coloured as a workload", func(t *testing.T) {
		assert.Contains(t, dependency.GenerateJSON(buildYAML(t, webRollout, dependency.Options{})), `"category": "other"`)
	})
}

func TestCustom_Selected(t *testing.T) {
	const service = "---\napiVersion: v1\nkind: Service\nmetadata: {name: s, namespace: shop}\nspec: {selector: {app: web}}\n"
	workload := func(apiVersion, kind, template string) string {
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {name: w, namespace: shop}\n" +
			"spec: {template: " + template + "}\n"
	}
	const pods = "{metadata: {labels: {app: web}}, spec: {containers: [{name: c}]}}"
	tests := []struct {
		name     string
		manifest string
		want     []string
	}{
		{
			name:     "a ReplicationController",
			manifest: workload("v1", "ReplicationController", pods),
			want:     []string{"shop/Service/s -selector-> shop/ReplicationController/w"},
		},
		{
			name:     "a custom kind named Service",
			manifest: workload("serving.knative.dev/v1", "Service", pods),
			want:     []string{"shop/Service/s -selector-> shop/Service.serving.knative.dev/w"},
		},
		{
			name:     "a template that is not a pod",
			manifest: workload("karpenter.sh/v1", "NodePool", "{metadata: {labels: {app: web}}, spec: {nodeClassRef: {name: c}}}"),
		},
		{
			name:     "empty containers",
			manifest: workload("example.com/v1", "Rollout", "{metadata: {labels: {app: web}}, spec: {containers: []}}"),
		},
		{
			name:     "containers that are not a list",
			manifest: workload("example.com/v1", "Rollout", "{metadata: {labels: {app: web}}, spec: {containers: c}}"),
		},
		{
			name: "a template under another key",
			manifest: "apiVersion: example.com/v1\nkind: Rollout\nmetadata: {name: w, namespace: shop}\n" +
				"spec: {podTemplate: " + pods + "}\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, edgeList(buildYAML(t, tt.manifest+service, dependency.Options{})))
		})
	}

	// A custom kind has selector semantics of its own.
	t.Run("a custom Service selects nothing", func(t *testing.T) {
		knative := "apiVersion: serving.knative.dev/v1\nkind: Service\nmetadata: {name: k, namespace: shop}\n" +
			"spec: {selector: {app: web}}\n---\n"

		assert.Empty(t, edgeList(buildYAML(t, knative+workload("example.com/v1", "CloneSet",
			pods), dependency.Options{})))
	})

	t.Run("a custom kind without a pod template is not warned about", func(t *testing.T) {
		logs := logtest.Capture(t, slog.LevelDebug)

		buildYAML(t, workload("example.com/v1", "Widget", "hunter2"), dependency.Options{})

		assert.Empty(t, logs.At(slog.LevelWarn))
	})
}

func TestCustom_FileRulesAndBuiltInLinks(t *testing.T) {
	const config = `
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Widget, path: spec/secretName}
      - {kind: Rollout, path: spec/secretName}
      - {kind: Deployment, path: spec/secretName}
      - {kind: Rollout, path: spec/template/spec/containers/envFrom/secretRef/name}
`
	deployment := func(spec, env string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d, namespace: shop}\n" +
			"spec: {" + spec + "template: {spec: {containers: [{name: c, envFrom: [" + env + "]}]}}}\n"
	}
	rollout := func(name, spec, env string) string {
		return "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: " + name + ", namespace: shop}\n" +
			"spec: {" + spec + "template: {spec: {containers: [{name: c, envFrom: [" + env + "]}]}}}\n"
	}
	from := func(name string) string { return "shop/Rollout.argoproj.io/" + name + " " }
	tests := []struct {
		name     string
		manifest string
		want     []string
	}{
		{
			name:     "a required field of the file beside an optional built-in one",
			manifest: rollout("a", "secretName: s, ", "{secretRef: {name: s, optional: true}}"),
			want:     []string{from("a") + "-envFrom?-> shop/Secret/s", from("a") + "-secretName-> shop/Secret/s"},
		},
		{
			name:     "the same in a Deployment",
			manifest: deployment("secretName: s, ", "{secretRef: {name: s, optional: true}}"),
			want: []string{
				"shop/Deployment/d -envFrom?-> shop/Secret/s",
				"shop/Deployment/d -secretName-> shop/Secret/s",
			},
		},
		{
			name:     "optional for both stays optional and single",
			manifest: rollout("a", "", "{secretRef: {name: s, optional: true}}"),
			want:     []string{from("a") + "-envFrom?-> shop/Secret/s"},
		},
		{
			name:     "one required built-in link among optional ones",
			manifest: rollout("a", "secretName: s, ", "{secretRef: {name: s, optional: true}}, {secretRef: {name: s}}"),
			want:     []string{from("a") + "-envFrom-> shop/Secret/s"},
		},
		{
			name:     "another target of the same field",
			manifest: rollout("a", "", "{secretRef: {name: s, namespace: ops}}"),
			want:     []string{from("a") + "-secretRef-> ops/Secret/s", from("a") + "-envFrom-> shop/Secret/s"},
		},
		{
			name:     "a second object's link, after the built-in one",
			manifest: rollout("a", "", "{secretRef: {name: s}}") + "---\n" + widget("{secretName: s}"),
			want: []string{
				from("a") + "-envFrom-> shop/Secret/s",
				"shop/Widget.example.com/w -secretName-> shop/Secret/s",
			},
		},
		{
			name:     "a second object's link, before the built-in one",
			manifest: widget("{secretName: s}") + "---\n" + rollout("a", "", "{secretRef: {name: s}}"),
			want: []string{
				from("a") + "-envFrom-> shop/Secret/s",
				"shop/Widget.example.com/w -secretName-> shop/Secret/s",
			},
		},
		{
			name: "one object declared twice, the file's field first",
			manifest: "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: a, namespace: shop}\n" +
				"spec: {secretName: s}\n---\n" + rollout("a", "", "{secretRef: {name: s}}"),
			want: []string{from("a") + "-envFrom-> shop/Secret/s"},
		},
		{
			name: "an optional volume beside a required envFrom",
			manifest: "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: a, namespace: shop}\n" +
				"spec: {secretName: s, template: {spec: {volumes: [{secret: {secretName: s, optional: true}}], " +
				"containers: [{name: c, envFrom: [{secretRef: {name: s}}]}]}}}\n",
			want: []string{from("a") + "-envFrom-> shop/Secret/s", from("a") + "-volume?-> shop/Secret/s"},
		},
		{
			name: "a required env before an optional envFrom",
			manifest: "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: a, namespace: shop}\n" +
				"spec: {secretName: s, template: {spec: {containers: [{name: c, " +
				"env: [{name: P, valueFrom: {secretKeyRef: {name: s, key: k}}}], " +
				"envFrom: [{secretRef: {name: s, optional: true}}]}]}}}\n",
			want: []string{from("a") + "-env-> shop/Secret/s", from("a") + "-envFrom?-> shop/Secret/s"},
		},
		{
			name: "one kind declared under two built-in groups",
			manifest: "apiVersion: extensions/v1beta1\nkind: Deployment\nmetadata: {name: d, namespace: shop}\n" +
				"spec: {secretName: s}\n---\n" + deployment("", "{secretRef: {name: s}}"),
			want: []string{"shop/Deployment/d -envFrom-> shop/Secret/s"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, tt.want, refsEdges(t, tt.manifest, config))
		})
	}

	// The graph leaves a built-in group out of an ID, so these are one node.
	t.Run("the same ID under another built-in group", func(t *testing.T) {
		deployment := "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: d, namespace: shop}\n" +
			"spec: {template: {spec: {serviceAccountName: s}}}\n"
		old := "apiVersion: extensions/v1beta1\nkind: Deployment\nmetadata: {name: d, namespace: shop}\n" +
			"spec: {account: s}\n"
		edge := []string{"shop/Deployment/d -serviceAccount-> shop/ServiceAccount/s"}

		assert.Equal(t, edge, refsEdges(t, deployment,
			entry("kind: ServiceAccount, group: core", "kind: Deployment, path: spec/template/spec/serviceAccountName")))
		assert.Equal(t, edge, refsEdges(t, deployment+"---\n"+old,
			entry("kind: ServiceAccount", "kind: Deployment, path: spec/account")))
	})

	// An owner is not a reference, so it says nothing about a field.
	t.Run("an owned object named in a field", func(t *testing.T) {
		secret := "---\napiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: shop, " +
			"ownerReferences: [{apiVersion: example.com/v1, kind: Widget, name: w}]}\n"

		assert.Equal(t, []string{
			"shop/Widget.example.com/w -ownerRef-> shop/Secret/s",
			"shop/Widget.example.com/w -secretName-> shop/Secret/s",
		}, refsEdges(t, widget("{secretName: s}")+secret, config))
	})
}

// "X" and "X/name" reach the same name, so they are one path.
func TestRefs_PathWithAndWithoutName(t *testing.T) {
	const (
		issuerPath = "kind: Certificate, path: spec/issuerRef/name"
		shortPath  = "kind: Certificate, path: spec/issuerRef"
		from       = "shop/Certificate.pki.example.com/web -issuerRef-> shop/"
	)
	certificate := func(ref string) string {
		return "apiVersion: pki.example.com/v1\nkind: Certificate\nmetadata: {name: web, namespace: shop}\n" +
			"spec: {issuerRef: " + ref + "}\n"
	}
	rules := func(issuer, cluster string) []string {
		return []string{
			entry("kind: Issuer, group: pki.example.com", issuer),
			entry("kind: ClusterIssuer, group: pki.example.com", cluster),
		}
	}
	// A mapping is read by the first rule that agrees, and a string at X only by
	// a rule written as X.
	orders := map[string]struct {
		configs []string
		string  string
	}{
		"X/name first": {configs: rules(issuerPath, shortPath), string: "ClusterIssuer"},
		"X first":      {configs: rules(shortPath, issuerPath), string: "Issuer"},
		// The "[]" of a list is no part of the path.
		"X with a list mark": {configs: rules(issuerPath, "kind: Certificate, path: 'spec/issuerRef[]'"), string: "ClusterIssuer"},
	}
	for name, order := range orders {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, []string{from + "Issuer.pki.example.com/a"},
				refsEdges(t, certificate("{name: a}"), order.configs...))
			assert.Equal(t, []string{from + order.string + ".pki.example.com/a"},
				refsEdges(t, certificate("a"), order.configs...))
			assert.Equal(t, []string{from + "ClusterIssuer.pki.example.com/a"},
				refsEdges(t, certificate("{name: a, kind: ClusterIssuer}"), order.configs...))
		})
	}

	t.Run("strings in a list", func(t *testing.T) {
		assert.Equal(t, []string{
			from + "ClusterIssuer.pki.example.com/a",
			from + "Issuer.pki.example.com/b",
		}, refsEdges(t, certificate("[a, {name: b}]"), rules(issuerPath, shortPath)...))
	})

	t.Run("X/name alone does not read a string", func(t *testing.T) {
		assert.Empty(t, refsEdges(t, certificate("a"), entry("kind: Issuer", issuerPath)))
	})
}

// An escaped slash is part of a key, so these are two paths.
func TestRefs_EscapedSlashIsNotASeparator(t *testing.T) {
	got := refsEdges(t, widget("{a/b: x, a: {b: z}}"),
		entry("kind: Secret", `kind: Widget, path: 'spec/a\/b'`),
		entry("kind: ConfigMap", "kind: Widget, path: spec/a/b"))

	assert.ElementsMatch(t, []string{
		"shop/Widget.example.com/w -a/b-> shop/Secret/x",
		"shop/Widget.example.com/w -b-> shop/ConfigMap/z",
	}, got)
}

func TestRefs_EscapedPaths(t *testing.T) {
	tests := []struct {
		name, path, spec, want string
	}{
		{name: "ends in a backslash", path: `spec/a\`, spec: `{'a\': x}`, want: `a\`},
		{name: "two escaped slashes in one segment", path: `spec/a\/b\/c`, spec: "{a/b/c: x}", want: "a/b/c"},
		{name: "an escaped slash before name", path: `spec/a\/name`, spec: "{a/name: x}", want: "a/name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := entry("kind: Secret", "kind: Widget, path: '"+tt.path+"'")

			assert.Equal(t, []string{"shop/Widget.example.com/w -" + tt.want + "-> shop/Secret/x"},
				refsEdges(t, widget(tt.spec), config))
		})
	}
}

// The groups are kept by the kind of the source, which includes its group.
func TestRefs_RulesOfEachKind(t *testing.T) {
	source := func(apiVersion, kind, name string) string {
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {name: " + name + ", namespace: shop}\n" +
			"spec: {ref: " + name + "}\n---\n"
	}
	manifest := source("example.com/v1", "Widget", "a") + source("other.io/v1", "Widget", "b") +
		source("example.com/v1", "Gadget", "c") + strings.TrimSuffix(source("example.com/v1", "Widget", "d"), "---\n")

	got := refsEdges(t, manifest,
		entry("kind: Secret", "kind: Widget, group: example.com, path: spec/ref"),
		entry("kind: ConfigMap", "kind: Widget, group: other.io, path: spec/ref"),
		entry("kind: ServiceAccount", "kind: Gadget, path: spec/ref"))

	assert.Equal(t, []string{
		"shop/Gadget.example.com/c -ref-> shop/ServiceAccount/c",
		"shop/Widget.example.com/a -ref-> shop/Secret/a",
		"shop/Widget.example.com/d -ref-> shop/Secret/d",
		"shop/Widget.other.io/b -ref-> shop/ConfigMap/b",
	}, got)
}

// "group": "" next to the name of a core object is the core group, as before.
func TestRefs_EmptyGroupOfACoreTarget(t *testing.T) {
	const custom = "---\napiVersion: example.com/v1\nkind: Secret\nmetadata: {name: a, namespace: shop}\n"
	tests := []struct {
		name, ref, want string
	}{
		{name: "an empty group", ref: `{name: a, group: ""}`, want: "shop/Secret/a"},
		// Without a group the declared object of that name is found.
		{name: "no group", ref: "{name: a}", want: "shop/Secret.example.com/a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := refsEdges(t, widget("{ref: "+tt.ref+"}")+custom, entry("kind: Secret", "kind: Widget, path: spec/ref/name"))

			assert.Equal(t, []string{"shop/Widget.example.com/w -ref-> " + tt.want}, got)
		})
	}
}
