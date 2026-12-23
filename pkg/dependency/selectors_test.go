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
