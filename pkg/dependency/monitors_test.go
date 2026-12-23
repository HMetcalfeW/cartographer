package dependency_test

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	monitoringAPI = "monitoring.coreos.com/v1"
)

// monitor is a ServiceMonitor or PodMonitor named m.
func monitor(kind, namespace, spec string) string {
	return object(monitoringAPI, kind, "m", namespace, "spec: "+spec)
}

// labelledService is a Service with its own labels, written after its namespace.
func labelledService(name, namespace, labels string) string {
	return "apiVersion: v1\nkind: Service\nmetadata: {name: " + name + namespaceField(namespace) +
		", labels: " + labels + "}\n---\n"
}

func namespaceField(namespace string) string {
	if namespace == "" {
		return ""
	}
	return ", namespace: " + namespace
}

func TestBuild_ServiceMonitorSelector(t *testing.T) {
	services := labelledService("web", "a", "{app: web, tier: front}") +
		labelledService("api", "a", "{app: api}") +
		labelledService("bare", "a", "{}")
	all := []string{"a/Service/web", "a/Service/api", "a/Service/bare"}

	tests := []struct {
		name string
		spec string
		want []string
	}{
		{"matchLabels", "{selector: {matchLabels: {app: web}}}", []string{"a/Service/web"}},
		{"matchExpressions In", "{selector: {matchExpressions: [{key: app, operator: In, values: [web, api]}]}}",
			[]string{"a/Service/web", "a/Service/api"}},
		{"matchExpressions DoesNotExist", "{selector: {matchExpressions: [{key: app, operator: DoesNotExist}]}}",
			[]string{"a/Service/bare"}},
		{"no selector selects everything", "{endpoints: [{port: http}]}", all},
		{"an empty selector selects everything", "{selector: {}}", all},
		{"a null selector selects everything", "{selector: null}", all},

		{"another value", "{selector: {matchLabels: {app: db}}}", nil},
		{"one label of two", "{selector: {matchLabels: {app: web, tier: back}}}", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, services+monitor("ServiceMonitor", "a", tt.spec), dependency.Options{})

			want := make([]string, len(tt.want))
			for i, to := range tt.want {
				want[i] = "a/ServiceMonitor.monitoring.coreos.com/m -selector-> " + to
			}
			assert.ElementsMatch(t, want, edgeList(g))
		})
	}
}

// selects reports whether the monitor is linked to the one other object of
// manifest.
func selects(t *testing.T, target, monitor string) bool {
	t.Helper()
	return len(buildYAML(t, target+monitor, dependency.Options{}).Edges) > 0
}

func TestBuild_ServiceMonitorTargets(t *testing.T) {
	const spec = "{selector: {matchLabels: {app: web}}}"
	serviceMonitor := monitor("ServiceMonitor", "", spec)

	tests := []struct {
		name     string
		target   string
		selected bool
	}{
		{"own labels", labelledService("web", "", "{app: web}"), true},
		{"ExternalName Service", "apiVersion: v1\nkind: Service\n" +
			"metadata: {name: web, labels: {app: web}}\nspec: {type: ExternalName}\n---\n", true},

		{"labels of its selector only", object("v1", "Service", "web", "", "spec: {selector: {app: web}}"), false},
		{"a Deployment with the label", controllerWorkload("apps/v1", "Deployment", "web", "{app: web}"), false},
		{"a Pod with the label", object("v1", "Pod", "web", "", "") +
			"apiVersion: v1\nkind: Pod\nmetadata: {name: p, labels: {app: web}}\n---\n", false},
		{"a Service of another group", "apiVersion: serving.knative.dev/v1\nkind: Service\n" +
			"metadata: {name: web, labels: {app: web}}\n---\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.selected, selects(t, tt.target, serviceMonitor))
		})
	}

	t.Run("pods carry the label and the Service does not", func(t *testing.T) {
		manifest := object("v1", "Service", "web", "", "spec: {selector: {app: web}}") +
			controllerWorkload("apps/v1", "Deployment", "web", "{app: web}") + serviceMonitor

		assert.Equal(t, []string{"default/Service/web -selector-> default/Deployment/web"},
			edgeList(buildYAML(t, manifest, dependency.Options{})))
	})

	t.Run("a Service selector does not choose a Service by its labels", func(t *testing.T) {
		manifest := object("v1", "Service", "front", "", "spec: {selector: {app: web}}") +
			labelledService("web", "", "{app: web}") +
			object("networking.k8s.io/v1", "NetworkPolicy", "all", "", "spec: {podSelector: {}}")

		assert.Empty(t, edgeList(buildYAML(t, manifest, dependency.Options{})))
	})

	t.Run("custom resources of the same kinds", func(t *testing.T) {
		manifest := labelledService("web", "", "{app: web}") +
			controllerWorkload("apps/v1", "Deployment", "web", "{app: web}") +
			object("azmonitoring.coreos.com/v1", "ServiceMonitor", "m", "", "spec: "+spec) +
			object("azmonitoring.coreos.com/v1", "PodMonitor", "m", "", "spec: "+spec)

		assert.Empty(t, edgeList(buildYAML(t, manifest, dependency.Options{})))
	})
}

func TestBuild_MonitorNamespaces(t *testing.T) {
	tests := []struct {
		name string
		// selector is the namespaceSelector, and left out when empty.
		selector string
		monitor  string
		target   string
		selected bool
	}{
		{"own namespace", "", "a", "a", true},
		{"own namespace, empty selector", "{}", "a", "a", true},
		{"own namespace, any false", "{any: false}", "a", "a", true},
		{"own namespace, empty matchNames", "{matchNames: []}", "a", "a", true},
		{"any", "{any: true}", "a", "b", true},
		{"any wins over matchNames", "{any: true, matchNames: [c]}", "a", "b", true},
		{"matchNames", "{matchNames: [c, b]}", "a", "b", true},
		{"target without a namespace", "", "a", "", true},
		{"target without a namespace, matchNames", "{matchNames: [b]}", "a", "", true},
		{"monitor without a namespace", "", "", "b", true},

		{"another namespace", "", "a", "b", false},
		{"another namespace, any false", "{any: false}", "a", "b", false},
		{"not named", "{matchNames: [c]}", "a", "b", false},
		{"own namespace not named", "{matchNames: [c]}", "a", "a", false},
		{"monitor without a namespace, not named", "{matchNames: [c]}", "", "b", false},
	}
	for _, kind := range []string{"ServiceMonitor", "PodMonitor"} {
		for _, tt := range tests {
			t.Run(kind+"/"+tt.name, func(t *testing.T) {
				spec := "{}"
				if tt.selector != "" {
					spec = "{namespaceSelector: " + tt.selector + "}"
				}
				target := labelledService("web", tt.target, "{}")
				if kind == "PodMonitor" {
					target = object("v1", "Pod", "web", tt.target)
				}

				assert.Equal(t, tt.selected, selects(t, target, monitor(kind, tt.monitor, spec)))
			})
		}
	}

	t.Run("the default namespace does not narrow a monitor without one", func(t *testing.T) {
		manifest := labelledService("web", "b", "{}") + monitor("ServiceMonitor", "", "{}")

		g := buildYAML(t, manifest, dependency.Options{DefaultNamespace: "a"})

		assert.Equal(t, []string{"a/ServiceMonitor.monitoring.coreos.com/m -selector-> b/Service/web"}, edgeList(g))
	})
}

func TestBuild_PodMonitorTargets(t *testing.T) {
	const spec = "{selector: {matchLabels: {app: web}}}"
	cronJob := func(labels string) string {
		return object("batch/v1", "CronJob", "c", "",
			"spec: {jobTemplate: {spec: {template: {metadata: {labels: "+labels+"}}}}}")
	}

	tests := []struct {
		name     string
		target   string
		selected bool
	}{
		{"Deployment", controllerWorkload("apps/v1", "Deployment", "web", "{app: web}"), true},
		{"CronJob", cronJob("{app: web}"), true},
		{"Pod", "apiVersion: v1\nkind: Pod\nmetadata: {name: p, labels: {app: web}}\n---\n", true},
		{"custom workload", controllerWorkload("argoproj.io/v1alpha1", "Rollout", "web", "{app: web}"), true},

		{"CronJob with other labels", cronJob("{app: batch}"), false},
		{"labels of the Deployment only", "apiVersion: apps/v1\nkind: Deployment\n" +
			"metadata: {name: web, labels: {app: web}}\nspec: {template: {}}\n---\n", false},
		{"a Service with the label", labelledService("web", "", "{app: web}"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.selected, selects(t, tt.target, monitor("PodMonitor", "", spec)))
		})
	}

	t.Run("a pod name of a StatefulSet", func(t *testing.T) {
		sts := controllerWorkload("apps/v1", "StatefulSet", "kafka", "{}")
		byName := monitor("PodMonitor", "", "{selector: {matchLabels: {statefulset.kubernetes.io/pod-name: kafka-0}}}")

		assert.True(t, selects(t, sts, byName))
	})

	t.Run("the link", func(t *testing.T) {
		manifest := controllerWorkload("apps/v1", "Deployment", "web", "{app: web}") + monitor("PodMonitor", "", spec)

		assert.Equal(t, []string{"default/PodMonitor.monitoring.coreos.com/m -selector-> default/Deployment/web"},
			edgeList(buildYAML(t, manifest, dependency.Options{})))
	})
}

func TestBuild_MonitorExclusions(t *testing.T) {
	manifest := labelledService("web", "a", "{}") + monitor("ServiceMonitor", "a", "{}")

	for _, kind := range []string{"Service", "ServiceMonitor"} {
		t.Run(kind, func(t *testing.T) {
			g := buildYAML(t, manifest, dependency.Options{}).
				Without(func(n dependency.Node) bool { return n.Kind == kind })

			assert.Empty(t, g.Edges)
			assert.Len(t, g.Nodes, 1)
		})
	}
}

func TestBuild_MonitorWarnings(t *testing.T) {
	const (
		selectorMessage  = "Ignoring invalid selector"
		namespaceMessage = "Ignoring invalid namespaceSelector"
		labelsMessage    = "Ignoring Service labels that are not a string map"

		monitorID = "a/ServiceMonitor.monitoring.coreos.com/m"
		wrongType = ".spec.namespaceSelector has a field of the wrong type"
	)
	service := labelledService("web", "a", "{}")
	tests := []struct {
		name     string
		manifest string
		want     warning
	}{
		{
			name:     "selector that is a list",
			manifest: service + monitor("ServiceMonitor", "a", "{selector: [a]}"),
			want:     warning{selectorMessage, monitorID, ".spec.selector is a list, expected a mapping"},
		},
		{
			name:     "selector with a number",
			manifest: service + monitor("ServiceMonitor", "a", "{selector: {matchLabels: {v: 1}}}"),
			want:     warning{selectorMessage, monitorID, ".spec.selector has a field of the wrong type" + quoteAdvice},
		},
		{
			name:     "spec that is a list",
			manifest: service + monitor("ServiceMonitor", "a", "[a]"),
			want:     warning{selectorMessage, monitorID, ".spec is a list, expected a mapping"},
		},
		{
			name:     "namespaceSelector that is a string",
			manifest: service + monitor("ServiceMonitor", "a", "{namespaceSelector: hunter-2!x}"),
			want: warning{namespaceMessage, monitorID,
				".spec.namespaceSelector is a single value, expected a mapping"},
		},
		{
			name:     "any that is a string",
			manifest: service + monitor("ServiceMonitor", "a", "{namespaceSelector: {any: hunter-2!x}}"),
			want:     warning{namespaceMessage, monitorID, wrongType},
		},
		{
			name:     "matchNames that is a string",
			manifest: service + monitor("ServiceMonitor", "a", "{namespaceSelector: {matchNames: hunter-2!x}}"),
			want:     warning{namespaceMessage, monitorID, wrongType},
		},
		{
			name:     "matchNames with a number",
			manifest: service + monitor("ServiceMonitor", "a", "{namespaceSelector: {matchNames: [a, 1]}}"),
			want:     warning{namespaceMessage, monitorID, wrongType},
		},
		{
			name:     "labels of a Service with a number",
			manifest: labelledService("web", "a", "{v: 1}") + monitor("ServiceMonitor", "a", "{}"),
			want: warning{labelsMessage, "a/Service/web",
				".metadata.labels is a mapping with a value that is not a string" + quoteAdvice},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, []warning{tt.want}, buildWarnings(t, tt.manifest))

			assert.Empty(t, buildYAML(t, tt.manifest, dependency.Options{}).Edges)
		})
	}

	t.Run("none for a monitor that selects nothing", func(t *testing.T) {
		logs := logtest.Capture(t, slog.LevelWarn)

		g := buildYAML(t, service+monitor("ServiceMonitor", "a", "{selector: {matchLabels: {app: none}}}"),
			dependency.Options{})

		assert.Empty(t, g.Edges)
		require.Empty(t, logs.Records())
	})
}
