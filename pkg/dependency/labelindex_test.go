package dependency_test

import (
	"slices"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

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

func TestServiceSelector_MetadataLabelsMatchButTemplateDoesNot(t *testing.T) {
	deploy := workload("Deployment", "web", map[string]any{"app": "other"})
	deploy.SetLabels(map[string]string{"app": "web"})

	svc := serviceWithSelector("svc", map[string]any{"app": "web"})
	assert.Empty(t, childIDs(t, svc, deploy))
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

func TestSelector_EdgeReasons(t *testing.T) {
	target := workload("Deployment", "web", map[string]any{"app": "web"})
	sel := map[string]any{"matchLabels": map[string]any{"app": "web"}}

	tests := []struct {
		name   string
		parent *unstructured.Unstructured
		reason string
	}{
		{"Service", serviceWithSelector("p", map[string]any{"app": "web"}), "selector"},
		{"NetworkPolicy", networkPolicyWithSelector("p", sel), "podSelector"},
		{"PodDisruptionBudget", pdbWithSelector("p", sel), "pdbSelector"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := dependencies([]*unstructured.Unstructured{tt.parent, target})
			edges := deps[kindName(dependency.RefOf(tt.parent, ""))]
			require.Len(t, edges, 1)
			assert.Equal(t, dep{ChildID: "Deployment/web", Reason: tt.reason}, edges[0])
		})
	}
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
