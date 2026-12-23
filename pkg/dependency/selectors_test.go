package dependency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func TestPodSelector(t *testing.T) {
	object := func(apiVersion, kind, spec string) string {
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {name: x}\nspec: " + spec + "\n"
	}

	tests := []struct {
		name     string
		manifest string
		reason   string
		// text is the selector as text.
		text string
	}{
		{"Service", object("v1", "Service", "{selector: {tier: web, app: api}}"), "selector", "app=api,tier=web"},
		{"Service without a selector", object("v1", "Service", "{}"), "selector", ""},
		{"ExternalName Service", object("v1", "Service", "{type: ExternalName, selector: {app: api}}"), "selector", ""},
		{"NetworkPolicy", object("networking.k8s.io/v1", "NetworkPolicy",
			"{podSelector: {matchExpressions: [{key: app, operator: In, values: [b, a]}]}}"), "podSelector", "app in (a,b)"},
		{"NetworkPolicy without a podSelector", object("networking.k8s.io/v1", "NetworkPolicy", "{}"), "podSelector", ""},
		{"PodDisruptionBudget", object("policy/v1", "PodDisruptionBudget", "{selector: {matchLabels: {app: api}}}"),
			"pdbSelector", "app=api"},
		{"policy/v1beta1 PodDisruptionBudget", object("policy/v1beta1", "PodDisruptionBudget", "{selector: {}}"),
			"pdbSelector", ""},

		{"Calico NetworkPolicy", object("crd.projectcalico.org/v1", "NetworkPolicy", "{selector: app == 'api'}"), "", ""},
		{"Knative Service", object("serving.knative.dev/v1", "Service", "{selector: {app: api}}"), "", ""},
		{"Deployment", object("apps/v1", "Deployment", "{selector: {matchLabels: {app: api}}}"), "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			selector, reason, err := dependency.PodSelector(parseOne(t, tt.manifest))

			require.NoError(t, err)
			assert.Equal(t, tt.reason, reason)
			if tt.reason == "" {
				assert.Nil(t, selector)
				return
			}
			require.NotNil(t, selector)
			assert.Equal(t, tt.text, selector.String())
		})
	}

	t.Run("a selector that cannot be read", func(t *testing.T) {
		_, _, err := dependency.PodSelector(parseOne(t, object("v1", "Service", "{selector: {app: 1}}")))

		assert.Error(t, err)
	})
}

func TestPodLabels(t *testing.T) {
	object := func(apiVersion, kind, rest string) string {
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\n" + rest + "\n"
	}
	named := func(apiVersion, kind, rest string) string {
		return object(apiVersion, kind, "metadata: {name: x}\n"+rest)
	}
	const template = "spec: {template: {metadata: {labels: {app: api}}, spec: {containers: [{name: c}]}}}"

	tests := []struct {
		name     string
		manifest string
		ok       bool
		labels   map[string]string
	}{
		{"Pod", object("v1", "Pod", "metadata: {name: x, labels: {app: api}}"), true, map[string]string{"app": "api"}},
		{"Deployment", named("apps/v1", "Deployment", template), true, map[string]string{"app": "api"}},
		{"CronJob", named("batch/v1", "CronJob",
			"spec: {jobTemplate: {spec: {template: {metadata: {labels: {app: api}}}}}}"), true, map[string]string{"app": "api"}},
		{"Deployment without a template", named("apps/v1", "Deployment", "spec: {}"), true, nil},
		{"null labels", object("v1", "Pod", "metadata: {name: x, labels: null}"), true, nil},
		{"custom workload", named("argoproj.io/v1alpha1", "Rollout", template), true, map[string]string{"app": "api"}},

		{"custom Deployment without a template", named("example.com/v1", "Deployment", "spec: {}"), false, nil},
		{"ConfigMap", object("v1", "ConfigMap", "metadata: {name: x, labels: {app: api}}"), false, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			podLabels, ok, err := dependency.PodLabels(parseOne(t, tt.manifest))

			require.NoError(t, err)
			assert.Equal(t, tt.ok, ok)
			assert.Len(t, podLabels, len(tt.labels))
			for key, value := range tt.labels {
				assert.Equal(t, value, podLabels.Get(key))
			}
		})
	}

	t.Run("labels that cannot be read", func(t *testing.T) {
		podLabels, ok, err := dependency.PodLabels(parseOne(t,
			object("v1", "Pod", "metadata: {name: x, labels: {app: api, version: 1.2}}")))

		assert.True(t, ok)
		assert.Nil(t, podLabels)
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "1.2")
	})
}
