package check_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/check"
)

// annotatedPod has two missing Secrets. annotation is YAML for the value.
func annotatedPod(annotation string) string {
	return `
apiVersion: v1
kind: Pod
metadata:
  name: api
  namespace: shop
  annotations:
    other: kept
    cartographer/ignore-missing: ` + annotation + `
spec:
  volumes:
    - {name: a, secret: {secretName: tls}}
    - {name: b, secret: {secretName: flags-blue}}
`
}

func TestRun_Annotation(t *testing.T) {
	const prefix = "shop/Pod/api: cartographer/ignore-missing: "
	const both, none = 2, 0

	tests := []struct {
		name     string
		value    string
		skipped  int
		warnings []string
	}{
		{name: "entries split by semicolon", value: `"Secret/tls: cert-manager; Secret/flags-*: operator"`, skipped: both},
		{name: "entries split by newline", value: "|\n      Secret/tls: cert-manager\n      Secret/flags-*: operator\n", skipped: both},
		{name: "empty entries are ignored", value: `";Secret/tls: cert-manager;; "`, skipped: 1},
		{name: "empty value", value: `""`, skipped: none},
		{
			name: "missing reason", value: `"Secret/tls; Secret/flags-*: operator"`, skipped: 1,
			warnings: []string{prefix + `entry "Secret/tls" has no reason, want "PATTERN: reason"`},
		},
		{
			name: "blank reason", value: `"Secret/tls:  "`, skipped: none,
			warnings: []string{prefix + `entry "Secret/tls:" has no reason, want "PATTERN: reason"`},
		},
		{
			name: "bad pattern", value: `"Secret/[: broken; a//b: broken; Secret/tls: fine"`, skipped: 1,
			warnings: []string{
				prefix + `invalid pattern "Secret/[": syntax error in pattern`,
				prefix + `invalid pattern "a//b": empty part`,
			},
		},
		{
			name: "not a string", value: `[Secret/tls]`, skipped: none,
			warnings: []string{prefix + "the value is not a string"},
		},
		{name: "another annotation is not a string", value: "\"Secret/tls: cert-manager\"\n    count: 3", skipped: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, annotatedPod(tt.value)), check.Options{})

			assert.Len(t, report.Skipped, tt.skipped)
			assert.Len(t, report.Findings, both-tt.skipped)
			assert.Equal(t, tt.warnings, report.Warnings)
		})
	}
}

func TestRun_AnnotationRBACNameWithColons(t *testing.T) {
	binding := func(entry string) string {
		return `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: bind
  annotations:
    cartographer/ignore-missing: "` + entry + `"
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: "acme:node:reader"}
`
	}
	finding := check.Finding{From: "ClusterRoleBinding/bind", To: "ClusterRole/acme:node:reader", Reason: "roleRef"}

	t.Run("matches", func(t *testing.T) {
		report := check.Run(build(t, binding("ClusterRole/acme:node:reader: shipped by acme"), otherClusterRole), check.Options{})

		assertOutcome(t, report, finding, "annotated")
		assert.Empty(t, report.Warnings)
	})

	t.Run("does not match a prefix", func(t *testing.T) {
		report := check.Run(build(t, binding("ClusterRole/acme:node: shipped by acme"), otherClusterRole), check.Options{})

		assertOutcome(t, report, finding, "")
		assert.Empty(t, report.Warnings)
	})
}

func TestRun_AnnotationOnThePodTemplateDoesNothing(t *testing.T) {
	g := build(t, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    metadata:
      annotations: {cartographer/ignore-missing: "Secret/api-creds: known"}
    spec:
      containers: [{name: api, envFrom: [{secretRef: {name: api-creds}}]}]
`)

	report := check.Run(g, check.Options{})

	assertOutcome(t, report, missingSecret, "")
	assert.Empty(t, report.Warnings)
}

func TestRun_AnnotationWarnings(t *testing.T) {
	broken := `
apiVersion: v1
kind: ConfigMap
metadata:
  name: flags
  namespace: shop
  annotations: {cartographer/ignore-missing: oops}
`

	t.Run("on an object without references", func(t *testing.T) {
		report := check.Run(build(t, broken), check.Options{})

		assert.Len(t, report.Warnings, 1)
	})

	t.Run("not on an excluded object", func(t *testing.T) {
		report := check.Run(build(t, broken), check.Options{Excluded: only("shop/ConfigMap/flags")})

		assert.Empty(t, report.Warnings)
	})
}
