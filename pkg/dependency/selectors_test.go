package dependency_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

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

	t.Run("nil object", func(t *testing.T) {
		podLabels, ok, err := dependency.PodLabels(nil)
		require.NoError(t, err)
		assert.False(t, ok)
		assert.Nil(t, podLabels)
	})
}

// controllerWorkload is an object named name whose template has the labels.
func controllerWorkload(apiVersion, kind, name, podLabels string) string {
	return object(apiVersion, kind, name, "",
		"spec: {template: {metadata: {labels: "+podLabels+"}, spec: {containers: [{name: c}]}}}")
}

// selectedBy reports whether a NetworkPolicy with the matchExpressions is linked
// to the one object of manifest.
func selectedBy(t *testing.T, manifest, expressions string) bool {
	t.Helper()
	policy := object("networking.k8s.io/v1", "NetworkPolicy", "p", "",
		"spec: {podSelector: {matchExpressions: ["+expressions+"]}}")
	return len(buildYAML(t, manifest+policy, dependency.Options{}).Edges) > 0
}

func TestBuild_StatefulSetPodLabels(t *testing.T) {
	const (
		name  = "statefulset.kubernetes.io/pod-name"
		index = "apps.kubernetes.io/pod-index"
	)
	equal := func(key, value string) string { return "{key: " + key + ", operator: In, values: ['" + value + "']}" }
	expression := func(key, operator, values string) string {
		if values != "" {
			values = ", values: [" + values + "]"
		}
		return "{key: " + key + ", operator: " + operator + values + "}"
	}

	tests := []struct {
		name        string
		expressions string
		selected    bool
	}{
		{"first pod", equal(name, "kafka-0"), true},
		{"more than the replicas", equal(name, "kafka-12"), true},
		{"pod index", equal(index, "0"), true},
		{"pod index of a later pod", equal(index, "10"), true},
		{"name and index of one pod", equal(name, "kafka-3") + "," + equal(index, "3"), true},
		{"with a label of the template", equal("app", "kafka") + "," + equal(name, "kafka-0"), true},
		{"name Exists", expression(name, "Exists", ""), true},
		{"index Exists", expression(index, "Exists", ""), true},
		{"name In several, one of them a pod", expression(name, "In", "other-0, kafka-3"), true},
		{"name NotIn", expression(name, "NotIn", "kafka-0, kafka-1"), true},
		{"name NotIn a pod of another StatefulSet", expression(name, "NotIn", "other-0"), true},
		{"index NotIn", expression(index, "NotIn", "'0', '1', '2'"), true},
		{"name In with an index NotIn that leaves a pod",
			expression(name, "In", "kafka-0, kafka-1") + "," + expression(index, "NotIn", "'0'"), true},

		{"name and index of two pods", equal(name, "kafka-0") + "," + equal(index, "1"), false},
		{"name In with an index NotIn that leaves none",
			expression(name, "In", "kafka-0, kafka-1") + "," + expression(index, "NotIn", "'0', '1'"), false},
		{"no ordinal", equal(name, "kafka"), false},
		{"a word for the ordinal", equal(name, "kafka-x"), false},
		{"a leading zero", equal(name, "kafka-01"), false},
		{"two zeros", equal(name, "kafka-00"), false},
		{"an empty ordinal", equal(name, "kafka-"), false},
		{"an index with a leading zero", equal(index, "01"), false},
		{"an index that is a word", equal(index, "first"), false},
		{"an empty index", equal(index, ""), false},
		{"a pod of another StatefulSet", equal(name, "zookeeper-0"), false},
		{"a pod of the StatefulSet kafka-0", equal(name, "kafka-0-1"), false},
		{"another label differs", equal("app", "zookeeper") + "," + equal(name, "kafka-0"), false},
		{"name In several, none a pod", expression(name, "In", "other-0, kafka-x"), false},
		{"name DoesNotExist", expression(name, "DoesNotExist", ""), false},
		{"index DoesNotExist", expression(index, "DoesNotExist", ""), false},
		{"a Job label", equal("job-name", "kafka"), false},
	}
	sts := controllerWorkload("apps/v1", "StatefulSet", "kafka", "{app: kafka}")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.selected, selectedBy(t, sts, tt.expressions))
		})
	}

	t.Run("a name that ends in a number", func(t *testing.T) {
		assert.True(t, selectedBy(t, controllerWorkload("apps/v1", "StatefulSet", "kafka-0", "{}"), equal(name, "kafka-0-1")))
	})

	t.Run("the labels of the pod override those of the template", func(t *testing.T) {
		written := controllerWorkload("apps/v1", "StatefulSet", "kafka", "{"+name+": mine, "+index+": mine}")

		assert.False(t, selectedBy(t, written, equal(name, "mine")))
		assert.False(t, selectedBy(t, written, equal(index, "mine")))
		assert.True(t, selectedBy(t, written, equal(name, "kafka-0")))
		assert.True(t, selectedBy(t, written, equal(index, "0")))
	})

	t.Run("objects whose pod names are not known", func(t *testing.T) {
		generated := "apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {generateName: kafka}\nspec: {template: {}}\n---\n"
		for _, manifest := range []string{
			generated,
			controllerWorkload("apps.kruise.io/v1beta1", "StatefulSet", "kafka", "{}"),
			controllerWorkload("apps/v1", "Deployment", "kafka", "{}"),
		} {
			assert.False(t, selectedBy(t, manifest, equal(name, "kafka-0")), manifest)
			assert.False(t, selectedBy(t, manifest, expression(name, "Exists", "")), manifest)
		}
	})
}

func TestBuild_JobPodLabels(t *testing.T) {
	const template = "spec: {template: {spec: {containers: [{name: c}]}}}"
	job := controllerWorkload("batch/v1", "Job", "mig", "{app: db}")
	written := controllerWorkload("batch/v1", "Job", "mig", "{job-name: mine}")
	manual := object("batch/v1", "Job", "mig", "",
		"spec: {manualSelector: true, template: {metadata: {labels: {job-name: mine}}}}")

	tests := []struct {
		name        string
		manifest    string
		expressions string
		selected    bool
	}{
		{"job-name", job, "{key: job-name, operator: In, values: [mig]}", true},
		{"prefixed job-name", job, "{key: batch.kubernetes.io/job-name, operator: In, values: [mig]}", true},
		{"Exists", job, "{key: job-name, operator: Exists}", true},
		{"In several", job, "{key: job-name, operator: In, values: [a, mig]}", true},
		{"with a label of the template", job,
			"{key: app, operator: In, values: [db]}, {key: job-name, operator: In, values: [mig]}", true},
		{"over the template", written, "{key: job-name, operator: In, values: [mig]}", true},
		{"selector written by hand, label of the template", manual, "{key: job-name, operator: In, values: [mine]}", true},

		{"another name", job, "{key: job-name, operator: In, values: [other]}", false},
		{"NotIn", job, "{key: job-name, operator: NotIn, values: [mig]}", false},
		{"DoesNotExist", job, "{key: batch.kubernetes.io/job-name, operator: DoesNotExist}", false},
		{"a StatefulSet label", job, "{key: statefulset.kubernetes.io/pod-name, operator: Exists}", false},
		{"overridden template label", written, "{key: job-name, operator: In, values: [mine]}", false},
		{"selector written by hand", manual, "{key: job-name, operator: In, values: [mig]}", false},
		{"generateName", "apiVersion: batch/v1\nkind: Job\nmetadata: {generateName: mig}\n" + template + "\n---\n",
			"{key: job-name, operator: Exists}", false},
		{"CronJob", object("batch/v1", "CronJob", "mig", "", "spec: {jobTemplate: {"+template+"}}"),
			"{key: job-name, operator: Exists}", false},
		{"custom Job", controllerWorkload("example.com/v1", "Job", "mig", "{}"),
			"{key: job-name, operator: Exists}", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.selected, selectedBy(t, tt.manifest, tt.expressions))
		})
	}
}

// The selector of each kind reaches the pods, within the namespace rules, and a
// real Pod keeps being judged by the labels that it has.
func TestBuild_NumberedPodSelectors(t *testing.T) {
	const selector = "{statefulset.kubernetes.io/pod-name: kafka-0}"
	sts := func(namespace string) string {
		return object("apps/v1", "StatefulSet", "kafka", namespace, "spec: {template: {}}")
	}
	manifest := object("v1", "Service", "s", "a", "spec: {selector: "+selector+"}") +
		object("policy/v1", "PodDisruptionBudget", "d", "a", "spec: {selector: {matchLabels: "+selector+"}}") +
		sts("a") + sts("b") +
		object("v1", "Pod", "kafka-0", "a") +
		object("v1", "Pod", "labelled", "a, labels: "+selector)

	g := buildYAML(t, manifest, dependency.Options{})

	assert.ElementsMatch(t, []string{
		"a/PodDisruptionBudget/d -pdbSelector-> a/StatefulSet/kafka",
		"a/PodDisruptionBudget/d -pdbSelector-> a/Pod/labelled",
		"a/Service/s -selector-> a/StatefulSet/kafka",
		"a/Service/s -selector-> a/Pod/labelled",
	}, edgeList(g))

	t.Run("a StatefulSet without a namespace", func(t *testing.T) {
		g := buildYAML(t, object("v1", "Service", "s", "a", "spec: {selector: "+selector+"}")+sts(""),
			dependency.Options{})

		assert.Equal(t, []string{"a/Service/s -selector-> default/StatefulSet/kafka"}, edgeList(g))
	})
}

// workload builds a controller whose pods carry podLabels via spec.template.
// The controller's own metadata carries no labels.
func workload(kind, name string, podLabels map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       kind,
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"template": map[string]any{
				"metadata": map[string]any{"labels": podLabels},
			},
		},
	}}
}

func cronJob(name string, podLabels map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "CronJob",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"jobTemplate": map[string]any{
				"spec": map[string]any{
					"template": map[string]any{
						"metadata": map[string]any{"labels": podLabels},
					},
				},
			},
		},
	}}
}

func pod(name string, podLabels map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": name, "labels": podLabels},
	}}
}

func serviceWithSelector(name string, selector any) *unstructured.Unstructured {
	spec := map[string]any{}
	if selector != nil {
		spec["selector"] = selector
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	}}
}

func networkPolicyWithSelector(name string, selector any) *unstructured.Unstructured {
	spec := map[string]any{}
	if selector != nil {
		spec["podSelector"] = selector
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "NetworkPolicy",
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	}}
}

func pdbWithSelector(name string, selector any) *unstructured.Unstructured {
	spec := map[string]any{}
	if selector != nil {
		spec["selector"] = selector
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "policy/v1",
		"kind":       "PodDisruptionBudget",
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	}}
}

func exprSelector(key, operator string, values ...any) map[string]any {
	expr := map[string]any{"key": key, "operator": operator}
	if values != nil {
		expr["values"] = values
	}
	return map[string]any{"matchExpressions": []any{expr}}
}

// kindName is a ref as these tests write it: the ID without its namespace.
func kindName(r dependency.Ref) string {
	r.Namespace = ""
	return r.ID()
}

// childIDs builds parent with targets and returns the parent's children in edge
// order.
func childIDs(t *testing.T, parent *unstructured.Unstructured, targets ...*unstructured.Unstructured) []string {
	t.Helper()
	want := kindName(dependency.RefOf(parent, ""))
	ids := []string{}
	for _, e := range build(append([]*unstructured.Unstructured{parent}, targets...)...).Edges {
		if kindName(e.From) == want {
			ids = append(ids, kindName(e.To))
		}
	}
	return ids
}

func TestServiceSelector_LabelSource(t *testing.T) {
	podLabels := map[string]any{"app": "nginx"}

	metadataOnly := func(kind string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       kind,
			"metadata":   map[string]any{"name": "x", "labels": podLabels},
		}}
	}

	tests := []struct {
		name     string
		target   *unstructured.Unstructured
		selected bool
	}{
		{"Deployment template labels", workload("Deployment", "x", podLabels), true},
		{"DaemonSet template labels", workload("DaemonSet", "x", podLabels), true},
		{"StatefulSet template labels only", workload("StatefulSet", "x", podLabels), true},
		{"ReplicaSet template labels", workload("ReplicaSet", "x", podLabels), true},
		{"Job template labels", workload("Job", "x", podLabels), true},
		{"CronJob jobTemplate labels", cronJob("x", podLabels), true},
		{"bare Pod metadata labels", pod("x", podLabels), true},
		{"Deployment metadata labels only", metadataOnly("Deployment"), false},
		{"StatefulSet metadata labels only", metadataOnly("StatefulSet"), false},
		{"CronJob metadata labels only", metadataOnly("CronJob"), false},
		{"Deployment with non-matching template labels", workload("Deployment", "x", map[string]any{"app": "other"}), false},
		{"Deployment with no template labels", workload("Deployment", "x", nil), false},
		{"Pod with no labels", pod("x", nil), false},
		{"ConfigMap with matching metadata labels", metadataOnly("ConfigMap"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceWithSelector("svc", map[string]any{"app": "nginx"})
			ids := childIDs(t, svc, tt.target)
			if tt.selected {
				require.Len(t, ids, 1)
				assert.Equal(t, kindName(dependency.RefOf(tt.target, "")), ids[0])
				return
			}
			assert.Empty(t, ids)
		})
	}
}

func TestServiceSelector_MultipleLabels(t *testing.T) {
	full := workload("Deployment", "full", map[string]any{"app": "web", "tier": "frontend", "extra": "yes"})
	partial := workload("Deployment", "partial", map[string]any{"app": "web"})

	svc := serviceWithSelector("svc", map[string]any{"app": "web", "tier": "frontend"})
	assert.Equal(t, []string{"Deployment/full"}, childIDs(t, svc, full, partial))
}

func TestServiceSelector_NoEdges(t *testing.T) {
	target := workload("Deployment", "web", map[string]any{"app": "web"})

	tests := []struct {
		name     string
		selector any
	}{
		{"absent selector", nil},
		{"empty selector", map[string]any{}},
		{"numeric value", map[string]any{"app": int64(1)}},
		{"numeric value alongside valid key", map[string]any{"app": "web", "replicas": int64(3)}},
		{"boolean value", map[string]any{"app": true}},
		{"selector that is not a map", "app=web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceWithSelector("svc", tt.selector)
			assert.NotPanics(t, func() {
				assert.Empty(t, childIDs(t, svc, target))
			})
		})
	}
	t.Run("no spec", func(t *testing.T) {
		svc := serviceWithSelector("svc", nil)
		delete(svc.Object, "spec")
		assert.Empty(t, childIDs(t, svc, target))
	})
}

// The target carries the same invalid value, so only validation can block the edge.
func TestServiceSelector_InvalidLabelValue(t *testing.T) {
	target := workload("Deployment", "web", map[string]any{"app": "not valid!"})
	svc := serviceWithSelector("svc", map[string]any{"app": "not valid!"})
	assert.Empty(t, childIDs(t, svc, target))
}

func TestSelectorOperators(t *testing.T) {
	web := workload("Deployment", "web", map[string]any{"app": "web", "env": "prod"})
	api := workload("Deployment", "api", map[string]any{"app": "api", "env": "prod"})
	worker := workload("Deployment", "worker", map[string]any{"app": "worker", "env": "staging", "canary": "true"})

	tests := []struct {
		name     string
		selector map[string]any
		want     []string
	}{
		{"In", exprSelector("env", "In", "prod", "dev"), []string{"Deployment/api", "Deployment/web"}},
		{"In no value matches", exprSelector("env", "In", "dev"), nil},
		{"NotIn", exprSelector("env", "NotIn", "staging"), []string{"Deployment/api", "Deployment/web"}},
		{"NotIn missing key matches", exprSelector("canary", "NotIn", "true"), []string{"Deployment/api", "Deployment/web"}},
		{"Exists", exprSelector("canary", "Exists"), []string{"Deployment/worker"}},
		{"DoesNotExist", exprSelector("canary", "DoesNotExist"), []string{"Deployment/api", "Deployment/web"}},
		{"matchLabels and matchExpressions", map[string]any{
			"matchLabels":      map[string]any{"env": "prod"},
			"matchExpressions": exprSelector("app", "In", "api")["matchExpressions"],
		}, []string{"Deployment/api"}},
		{"matchLabels and NotIn", map[string]any{
			"matchLabels":      map[string]any{"env": "prod"},
			"matchExpressions": exprSelector("app", "NotIn", "web")["matchExpressions"],
		}, []string{"Deployment/api"}},
	}
	for _, tt := range tests {
		for _, parent := range []struct {
			kind string
			make func(string, any) *unstructured.Unstructured
		}{
			{"NetworkPolicy", networkPolicyWithSelector},
			{"PodDisruptionBudget", pdbWithSelector},
		} {
			t.Run(tt.name+"/"+parent.kind, func(t *testing.T) {
				ids := childIDs(t, parent.make("p", tt.selector), web, api, worker)
				if tt.want == nil {
					assert.Empty(t, ids)
					return
				}
				assert.Equal(t, tt.want, ids)
			})
		}
	}
}

func TestSelector_InvalidSelectorsProduceNoEdges(t *testing.T) {
	target := workload("Deployment", "web", map[string]any{"app": "web"})

	tests := []struct {
		name     string
		selector any
	}{
		{"unknown operator", exprSelector("app", "Equals", "web")},
		{"In with empty values", exprSelector("app", "In")},
		{"NotIn with empty values", exprSelector("app", "NotIn")},
		{"Exists with values", exprSelector("app", "Exists", "web")},
		{"numeric matchLabels value", map[string]any{"matchLabels": map[string]any{"app": int64(1)}}},
		{"matchExpressions that is not a list", map[string]any{"matchExpressions": "app"}},
		{"selector that is not a map", "app=web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				assert.Empty(t, childIDs(t, networkPolicyWithSelector("np", tt.selector), target), "NetworkPolicy")
				assert.Empty(t, childIDs(t, pdbWithSelector("pdb", tt.selector), target), "PodDisruptionBudget")
			})
		})
	}
}

func TestSelector_AbsentSelector(t *testing.T) {
	target := workload("Deployment", "web", map[string]any{"app": "web"})
	unlabelled := workload("Job", "migrate", nil)

	t.Run("NetworkPolicy absent podSelector selects all", func(t *testing.T) {
		ids := childIDs(t, networkPolicyWithSelector("np", nil), target, unlabelled)
		assert.Equal(t, []string{"Deployment/web", "Job/migrate"}, ids)
	})
	t.Run("NetworkPolicy null podSelector selects all", func(t *testing.T) {
		np := networkPolicyWithSelector("np", nil)
		require.NoError(t, unstructured.SetNestedField(np.Object, nil, "spec", "podSelector"))
		ids := childIDs(t, np, target, unlabelled)
		assert.Equal(t, []string{"Deployment/web", "Job/migrate"}, ids)
	})
	t.Run("PodDisruptionBudget absent selector selects nothing", func(t *testing.T) {
		assert.Empty(t, childIDs(t, pdbWithSelector("pdb", nil), target, unlabelled))
	})
	t.Run("PodDisruptionBudget null selector selects nothing", func(t *testing.T) {
		pdb := pdbWithSelector("pdb", nil)
		require.NoError(t, unstructured.SetNestedField(pdb.Object, nil, "spec", "selector"))
		assert.Empty(t, childIDs(t, pdb, target, unlabelled))
	})
}

func TestSelector_EmptySelectorSelectsEveryTarget(t *testing.T) {
	web := workload("Deployment", "web", map[string]any{"app": "web"})
	db := workload("StatefulSet", "db", map[string]any{"app": "db"})
	nightly := cronJob("nightly", map[string]any{"app": "batch"})
	bare := pod("bare", map[string]any{"app": "bare"})
	unlabelled := workload("Deployment", "unlabelled", nil)
	cm := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "cfg", "labels": map[string]any{"app": "cfg"}},
	}}
	want := []string{"CronJob/nightly", "Deployment/unlabelled", "Deployment/web", "Pod/bare", "StatefulSet/db"}

	t.Run("NetworkPolicy", func(t *testing.T) {
		ids := childIDs(t, networkPolicyWithSelector("np", map[string]any{}), web, db, nightly, bare, unlabelled, cm)
		assert.Equal(t, want, ids)
	})
	t.Run("PodDisruptionBudget policy/v1", func(t *testing.T) {
		ids := childIDs(t, pdbWithSelector("pdb", map[string]any{}), web, db, nightly, bare, unlabelled, cm)
		assert.Equal(t, want, ids)
	})
	t.Run("PodDisruptionBudget policy/v1beta1 selects nothing", func(t *testing.T) {
		pdb := pdbWithSelector("pdb", map[string]any{})
		pdb.SetAPIVersion("policy/v1beta1")
		assert.Empty(t, childIDs(t, pdb, web, db, nightly, bare, unlabelled, cm))
	})
	t.Run("PodDisruptionBudget policy/v1beta1 with labels", func(t *testing.T) {
		pdb := pdbWithSelector("pdb", map[string]any{"matchLabels": map[string]any{"app": "web"}})
		pdb.SetAPIVersion("policy/v1beta1")
		assert.Equal(t, []string{"Deployment/web"}, childIDs(t, pdb, web, db))
	})
	t.Run("Service selects nothing", func(t *testing.T) {
		assert.Empty(t, childIDs(t, serviceWithSelector("svc", map[string]any{}), web, db, nightly, bare, unlabelled))
	})
}

func TestSelector_UnlabelledPodSources(t *testing.T) {
	job := workload("Job", "migrate", nil)
	nightly := cronJob("nightly", nil)
	bare := pod("bare", nil)
	labelled := workload("Deployment", "web", map[string]any{"env": "prod"})

	t.Run("default-deny selects unlabelled Job, CronJob and Pod", func(t *testing.T) {
		np := networkPolicyWithSelector("default-deny", map[string]any{})
		assert.Equal(t, []string{"CronJob/nightly", "Job/migrate", "Pod/bare"}, childIDs(t, np, job, nightly, bare))
	})
	t.Run("DoesNotExist selects unlabelled Job", func(t *testing.T) {
		np := networkPolicyWithSelector("np", exprSelector("env", "DoesNotExist"))
		assert.Equal(t, []string{"Job/migrate"}, childIDs(t, np, job, labelled))
	})
	t.Run("NotIn selects unlabelled Job", func(t *testing.T) {
		np := networkPolicyWithSelector("np", exprSelector("env", "NotIn", "prod"))
		assert.Equal(t, []string{"Job/migrate"}, childIDs(t, np, job, labelled))
	})
	t.Run("Exists skips unlabelled Job", func(t *testing.T) {
		np := networkPolicyWithSelector("np", exprSelector("env", "Exists"))
		assert.Equal(t, []string{"Deployment/web"}, childIDs(t, np, job, labelled))
	})
	t.Run("Service never selects unlabelled Job", func(t *testing.T) {
		svc := serviceWithSelector("svc", map[string]any{"env": "prod"})
		assert.Equal(t, []string{"Deployment/web"}, childIDs(t, svc, job, labelled))
	})
}

// Edge order follows the IDs, not the order of the documents.
func TestSelector_DeterministicEdgeOrder(t *testing.T) {
	names := []string{"h", "b", "e", "a", "g", "c", "f", "d"}
	objs := []*unstructured.Unstructured{
		networkPolicyWithSelector("all", exprSelector("app", "Exists")),
	}
	for _, n := range names {
		objs = append(objs, workload("Deployment", n, map[string]any{"app": n}))
	}
	want := make([]dep, 0, len(names))
	for _, n := range slices.Sorted(slices.Values(names)) {
		want = append(want, dep{ChildID: "Deployment/" + n, Reason: "podSelector"})
	}

	for i := range 20 {
		require.Equal(t, want, dependencies(objs)["NetworkPolicy/all"], "run %d", i)
		slices.Reverse(objs)
	}
}
