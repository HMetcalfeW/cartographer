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
	warningMarker = "hunter-2!x"

	podSpecWarning  = "Error retrieving podSpec"
	labelsWarning   = "Ignoring pod labels that are not a string map"
	selectorWarning = "Ignoring invalid selector"

	quoteAdvice = "; quote numbers and booleans"

	deploymentHead = "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web}\n"
	cronJobHead    = "apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: web}\n"
	podHead        = "apiVersion: v1\nkind: Pod\n"
	serviceHead    = "apiVersion: v1\nkind: Service\nmetadata: {name: web}\n"
	policyHead     = "apiVersion: networking.k8s.io/v1\nkind: NetworkPolicy\nmetadata: {name: web}\n"
	budgetHead     = "apiVersion: policy/v1\nkind: PodDisruptionBudget\nmetadata: {name: web}\n"
)

type warning struct{ message, id, err string }

// buildWarnings returns what Build logs at warning level and worse, and fails if
// any of it holds the marker.
func buildWarnings(t *testing.T, manifest string) []warning {
	t.Helper()
	logs := logtest.Capture(t, slog.LevelWarn)

	buildYAML(t, manifest, dependency.Options{})

	var warnings []warning
	for _, record := range logs.Records() {
		assert.NotContains(t, record.String(), warningMarker)

		require.Len(t, record.Attrs, 2)
		id, _ := record.Attrs["id"].(string)
		cause, ok := record.Attrs["error"].(error)
		require.True(t, ok)
		warnings = append(warnings, warning{record.Message, id, cause.Error()})
	}
	return warnings
}

func TestBuild_WarningsQuoteNoValue(t *testing.T) {
	const (
		env    = "{containers: [{name: a, env: [{name: PASSWORD, value: hunter-2!x}]}]}"
		nested = "{app: {password: hunter-2!x}}"
	)
	podSpec := func(id, why string) warning { return warning{podSpecWarning, id, why} }
	podLabels := func(id, why string) warning { return warning{labelsWarning, id, why} }
	selector := func(id, why string) warning { return warning{selectorWarning, id, why} }

	const (
		deployment = "default/Deployment/web"
		cronJob    = "default/CronJob/web"
		pod        = "default/Pod/web"
		service    = "default/Service/web"
		policy     = "default/NetworkPolicy/web"
		budget     = "default/PodDisruptionBudget/web"
	)

	tests := []struct {
		name     string
		manifest string
		want     []warning
	}{
		{
			name:     "a Deployment with a list for its template",
			manifest: deploymentHead + "spec: {template: [{spec: " + env + "}]}\n",
			want: []warning{
				podLabels(deployment, ".spec.template is a list, expected a mapping"),
				podSpec(deployment, ".spec.template is a list, expected a mapping"),
			},
		},
		{
			name:     "a Deployment with a list for its pod labels",
			manifest: deploymentHead + "spec: {template: {metadata: {labels: [hunter-2!x]}}}\n",
			want:     []warning{podLabels(deployment, ".spec.template.metadata.labels is a list, expected a mapping")},
		},
		{
			name:     "a CronJob with a value for its job template",
			manifest: cronJobHead + "spec: {jobTemplate: hunter-2!x}\n",
			want: []warning{
				podLabels(cronJob, ".spec.jobTemplate is a single value, expected a mapping"),
				podSpec(cronJob, ".spec.jobTemplate is a single value, expected a mapping"),
			},
		},
		{
			name:     "a Pod with a mapping for a label",
			manifest: podHead + "metadata: {name: web, labels: {app: [hunter-2!x]}}\n",
			want:     []warning{podLabels(pod, ".metadata.labels is a mapping with a value that is not a string"+quoteAdvice)},
		},
		{
			name:     "a Service with a value for its spec",
			manifest: serviceHead + "spec: hunter-2!x\n",
			want:     []warning{selector(service, ".spec is a single value, expected a mapping")},
		},
		{
			name:     "a Service with a list for its selector",
			manifest: serviceHead + "spec: {selector: [{app: hunter-2!x}]}\n",
			want:     []warning{selector(service, ".spec.selector is a list, expected a mapping")},
		},
		{
			name:     "a Service with a mapping in its selector",
			manifest: serviceHead + "spec: {selector: " + nested + "}\n",
			want:     []warning{selector(service, ".spec.selector is a mapping with a value that is not a string"+quoteAdvice)},
		},
		{
			name:     "a NetworkPolicy with a list for its spec",
			manifest: policyHead + "spec: [hunter-2!x]\n",
			want:     []warning{selector(policy, ".spec is a list, expected a mapping")},
		},
		{
			name:     "a NetworkPolicy with a value for its selector",
			manifest: policyHead + "spec: {podSelector: hunter-2!x}\n",
			want:     []warning{selector(policy, ".spec.podSelector is a single value, expected a mapping")},
		},
		{
			name:     "a NetworkPolicy with a list for matchLabels",
			manifest: policyHead + "spec: {podSelector: {matchLabels: [hunter-2!x]}}\n",
			want:     []warning{selector(policy, ".spec.podSelector has a field of the wrong type"+quoteAdvice)},
		},
		{
			name:     "a PodDisruptionBudget with a list for its selector",
			manifest: budgetHead + "spec: {selector: [hunter-2!x]}\n",
			want:     []warning{selector(budget, ".spec.selector is a list, expected a mapping")},
		},
		{
			name:     "a PodDisruptionBudget with a mapping for a label",
			manifest: budgetHead + "spec: {selector: {matchLabels: " + nested + "}}\n",
			want:     []warning{selector(budget, ".spec.selector has a field of the wrong type"+quoteAdvice)},
		},
		{
			name:     "a Service with a number for a selector value",
			manifest: serviceHead + "spec: {selector: {tier: 1}}\n",
			want:     []warning{selector(service, ".spec.selector is a mapping with a value that is not a string"+quoteAdvice)},
		},
		{
			name:     "a Pod with a boolean for a label",
			manifest: podHead + "metadata: {name: web, labels: {canary: true}}\n",
			want:     []warning{podLabels(pod, ".metadata.labels is a mapping with a value that is not a string"+quoteAdvice)},
		},
		{
			name:     "a PodDisruptionBudget with a number for a label",
			manifest: budgetHead + "spec: {selector: {matchLabels: {tier: 1}}}\n",
			want:     []warning{selector(budget, ".spec.selector has a field of the wrong type"+quoteAdvice)},
		},
		// A label is not a secret, and the text is how the mistake is found.
		{
			name:     "a selector with an unknown operator",
			manifest: budgetHead + "spec: {selector: {matchExpressions: [{key: app, operator: Among}]}}\n",
			want:     []warning{selector(budget, `"Among" is not a valid label selector operator`)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, tt.want, buildWarnings(t, tt.manifest))
		})
	}
}

func TestBuild_InvalidLabelKeepsItsText(t *testing.T) {
	warnings := buildWarnings(t, serviceHead+"spec: {selector: {app: not valid}}\n")

	require.Len(t, warnings, 1)
	assert.Equal(t, selectorWarning, warnings[0].message)
	assert.Contains(t, warnings[0].err, `Invalid value: "not valid"`)
}

func TestBuild_WellFormedObjectsLogNoWarning(t *testing.T) {
	const template = "{metadata: {labels: {app: web}}, spec: {containers: [{name: a, env: [{name: PASSWORD, value: hunter-2!x}]}]}}"
	manifest := strings.Join([]string{
		deploymentHead + "spec: {template: " + template + "}\n",
		cronJobHead + "spec: {jobTemplate: {spec: {template: " + template + "}}}\n",
		podHead + "metadata: {name: web, labels: {app: web}}\nspec: {containers: [{name: a}]}\n",
		serviceHead + "spec: {selector: {app: web}}\n",
		policyHead + "spec: {podSelector: {matchLabels: {app: web}}}\n",
		budgetHead + "spec: {selector: {matchExpressions: [{key: app, operator: In, values: [web]}]}}\n",
	}, "---\n")

	assert.Empty(t, buildWarnings(t, manifest))
}

// Progress is not logged: a well formed input gives debug lines at most.
func TestBuild_LogsNoProgress(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelDebug)

	g := buildYAML(t, serviceHead+"spec: {selector: {app: web}}\n---\n"+podHead+"metadata: {name: web, labels: {app: web}}\n", dependency.Options{})
	dependency.GenerateDOT(g)
	dependency.GenerateMermaid(g)
	dependency.GenerateJSON(g)
	dependency.GenerateTree(g, dependency.TreeOptions{})
	dependency.Compare(g, g)

	want := []string{
		"Generated DOT graph", "Generated Mermaid graph", "Generated JSON graph",
		"Generated tree", "Compared graphs",
	}
	assert.Equal(t, want, logs.Messages(slog.LevelDebug))
	assert.Len(t, logs.Records(), len(want), "nothing above debug level")
}
