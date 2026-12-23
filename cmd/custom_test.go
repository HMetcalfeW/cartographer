package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// customInput holds a Rollout, everything that its pod template names but the
	// ConfigMap and one Secret, and what selects its pods.
	customInput = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: checkout, namespace: shop}
spec:
  strategy:
    canary: {stableService: checkout}
  template:
    metadata: {labels: {app: checkout}}
    spec:
      serviceAccountName: runner
      containers:
        - name: app
          image: checkout:latest
          envFrom:
            - secretRef: {name: creds}
            - configMapRef: {name: settings}
            - secretRef: {name: extra, optional: true}
---
apiVersion: v1
kind: Service
metadata: {name: checkout, namespace: shop}
spec: {selector: {app: checkout}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: fence, namespace: shop}
spec: {podSelector: {matchLabels: {app: checkout}}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: budget, namespace: shop}
spec: {selector: {matchLabels: {app: checkout}}}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: runner, namespace: shop}
---
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: shop}
`

	// customRefs names what the pod template does, as Argo's file does, and one
	// field outside it.
	customRefs = `
nameReference:
  - kind: ConfigMap
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/template/spec/containers/envFrom/configMapRef/name}
  - kind: Secret
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/template/spec/containers/envFrom/secretRef/name}
  - kind: ServiceAccount
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/template/spec/serviceAccountName}
  - kind: Service
    version: v1
    fieldSpecs:
      - {kind: Rollout, path: spec/strategy/canary/stableService}
`

	// notPods holds templates that are not pod templates, all labelled as the
	// Service selects.
	notPods = `
apiVersion: karpenter.sh/v1
kind: NodePool
metadata: {name: pool, namespace: shop}
spec: {template: {metadata: {labels: {app: web}}, spec: {nodeClassRef: {name: c}}}}
---
apiVersion: example.com/v1
kind: Empty
metadata: {name: empty, namespace: shop}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [], serviceAccountName: a}}}
---
apiVersion: example.com/v1
kind: Mapping
metadata: {name: mapping, namespace: shop}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: {image: nginx}, serviceAccountName: a}}}
---
apiVersion: example.com/v1
kind: Elsewhere
metadata: {name: elsewhere, namespace: shop}
spec: {podTemplate: {metadata: {labels: {app: web}}, spec: {containers: [{image: nginx}]}}}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: web}}
`
)

func TestAnalyzeCommand_CustomWorkloads_EveryFormat(t *testing.T) {
	tests := map[string][]string{
		"without --refs": nil,
		"with --refs":    {"--refs", writeRefs(t, customRefs)},
	}
	ids := []string{
		"shop/Rollout.argoproj.io/checkout", "shop/Service/checkout", "shop/NetworkPolicy/fence",
		"shop/PodDisruptionBudget/budget", "shop/ServiceAccount/runner", "shop/Secret/creds",
		"shop/ConfigMap/settings", "shop/Secret/extra",
	}
	drawn := []string{"checkout", "fence", "budget", "runner", "creds", "settings", "extra"}

	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			assertEveryFormat(t, customInput, resources{present: ids}, resources{present: drawn}, args...)
		})
	}
}

func TestAnalyzeCommand_CustomWorkloads_Tree(t *testing.T) {
	refs := writeRefs(t, customRefs)

	t.Run("without --refs", func(t *testing.T) {
		code, stdout, stderr := run(t, customInput, "analyze")

		require.Equal(t, 0, code, stderr)
		for _, want := range []string{
			`Service/checkout\n.*argoproj\.io/checkout \(\*\) +selector\n`,
			`ConfigMap/settings \(not in input\) +envFrom\n`,
			`Secret/creds +envFrom\n`,
			`Secret/extra \(not in input\) +envFrom\?\n`,
			`ServiceAccount/runner +serviceAccount\n`,
		} {
			assert.Regexp(t, want, stdout)
		}
	})

	t.Run("the file adds only what it alone knows", func(t *testing.T) {
		code, plain, stderr := run(t, customInput, "analyze", "-o", "json")
		require.Equal(t, 0, code, stderr)
		code, stdout, stderr := run(t, customInput, "analyze", "-o", "json", "--refs", refs)
		require.Equal(t, 0, code, stderr)

		assert.Equal(t, 1, strings.Count(stdout, `"reason": "stableService"`), stdout)
		assert.Equal(t, strings.Count(plain, `"reason": `)+1, strings.Count(stdout, `"reason": `), stdout)
	})
}

func TestCheckCommand_CustomWorkloads(t *testing.T) {
	const from = "shop/Rollout.argoproj.io/checkout -> "
	want := "ERROR " + from + "shop/ConfigMap/settings (envFrom): not in input\n  at stdin:2\n" +
		"1 broken reference; 1 skipped (1 optional)\n"
	refs := writeRefs(t, customRefs)

	for name, args := range map[string][]string{"without --refs": nil, "with --refs": {"--refs", refs}} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, customInput, append([]string{"check"}, args...)...)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, want, stdout)
		})
	}

	t.Run("an unpinned image", func(t *testing.T) {
		code, stdout, stderr := run(t, customInput, "check", "--images", "--refs", refs)

		assert.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, "WARN "+from+"checkout:latest: image has no fixed tag or digest\n")
		assert.Contains(t, stdout, "1 unpinned image")
	})

	t.Run("templates that are not pods", func(t *testing.T) {
		code, stdout, stderr := run(t, notPods, "check", "--images")

		assert.Equal(t, 0, code, stderr)
		assert.Empty(t, stdout)
		assert.Empty(t, stderr)
	})
}

// A field that only the file knows needs its target, also when the pod template
// names it as optional.
func TestCheckCommand_CustomWorkloads_RequiredByTheFile(t *testing.T) {
	const manifest = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: web, namespace: shop}
spec:
  secretName: creds
  template:
    spec:
      containers: [{name: c, envFrom: [{secretRef: {name: creds, optional: true}}]}]
`
	refs := writeRefs(t, "nameReference: [{kind: Secret, fieldSpecs: [{kind: Rollout, path: spec/secretName}]}]")

	code, stdout, stderr := run(t, manifest, "check", "--refs", refs)

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, "ERROR shop/Rollout.argoproj.io/web -> shop/Secret/creds (secretName): not in input\n  at stdin:2\n"+
		"1 broken reference; 1 skipped (1 optional)\n", stdout)
}

func TestAnalyzeCommand_NotPodTemplates(t *testing.T) {
	code, stdout, stderr := run(t, notPods, "analyze", "-o", "json")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, `"edges": []`)
	assert.Equal(t, "warning: no links found among 5 resources\n", stderr)
}

func TestWhyCommand_CustomWorkloads(t *testing.T) {
	code, stdout, stderr := run(t, customInput, "why", "Secret/creds")

	require.Equal(t, 0, code, stderr)
	assert.Regexp(t, `└─ Rollout\.argoproj\.io/checkout +envFrom\n`, stdout)
	assert.Regexp(t, `└─ Service/checkout +selector\n`, stdout)
}
