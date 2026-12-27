package dependency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func inNamespace(obj *unstructured.Unstructured, namespace string) *unstructured.Unstructured {
	obj.SetNamespace(namespace)
	return obj
}

func withAPIVersion(obj *unstructured.Unstructured, apiVersion string) *unstructured.Unstructured {
	obj.SetAPIVersion(apiVersion)
	return obj
}

// selectorParents builds one object of each selector kind, all selecting app=web.
func selectorParents() map[string]func() *unstructured.Unstructured {
	sel := func() map[string]any {
		return map[string]any{"matchLabels": map[string]any{"app": "web"}}
	}
	return map[string]func() *unstructured.Unstructured{
		"Service": func() *unstructured.Unstructured {
			return serviceWithSelector("p", map[string]any{"app": "web"})
		},
		"NetworkPolicy": func() *unstructured.Unstructured {
			return networkPolicyWithSelector("p", sel())
		},
		"PodDisruptionBudget": func() *unstructured.Unstructured {
			return pdbWithSelector("p", sel())
		},
	}
}

func TestSelector_NamespaceScoping(t *testing.T) {
	tests := []struct {
		name     string
		parentNS string
		targetNS string
		selected bool
	}{
		{"same namespace", "a", "a", true},
		{"different namespaces", "a", "b", false},
		{"parent omits namespace", "", "b", true},
		{"target omits namespace", "a", "", true},
		{"both omit namespace", "", "", true},
	}
	for kind, parent := range selectorParents() {
		for _, tt := range tests {
			t.Run(kind+"/"+tt.name, func(t *testing.T) {
				target := inNamespace(workload("Deployment", "web", map[string]any{"app": "web"}), tt.targetNS)
				ids := childIDs(t, inNamespace(parent(), tt.parentNS), target)
				if tt.selected {
					assert.Equal(t, []string{"Deployment/web"}, ids)
					return
				}
				assert.Empty(t, ids)
			})
		}
	}
}

func TestSelector_EmptySelectorStaysInNamespace(t *testing.T) {
	np := inNamespace(networkPolicyWithSelector("deny", map[string]any{}), "a")
	targets := []*unstructured.Unstructured{
		inNamespace(workload("Deployment", "here", nil), "a"),
		inNamespace(workload("Deployment", "there", nil), "b"),
		inNamespace(cronJob("nightlyhere", nil), "a"),
		inNamespace(cronJob("nightlythere", nil), "b"),
		inNamespace(pod("barehere", nil), "a"),
		inNamespace(pod("barethere", nil), "b"),
	}
	assert.Equal(t,
		[]string{"CronJob/nightlyhere", "Deployment/here", "Pod/barehere"},
		childIDs(t, np, targets...))
}

func TestSelector_CustomResourcesDrawNoSelectorEdges(t *testing.T) {
	web := func() *unstructured.Unstructured {
		return workload("Deployment", "web", map[string]any{"app": "web"})
	}
	calico := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "projectcalico.org/v3",
		"kind":       "NetworkPolicy",
		"metadata":   map[string]any{"name": "p"},
		"spec":       map[string]any{"selector": "app == 'db'"},
	}}
	knative := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "serving.knative.dev/v1",
		"kind":       "Service",
		"metadata":   map[string]any{"name": "p"},
		"spec":       map[string]any{"template": map[string]any{"spec": map[string]any{}}},
	}}

	tests := []struct {
		name   string
		parent *unstructured.Unstructured
	}{
		{"Calico NetworkPolicy", calico},
		{"Knative Service", knative},
		{"custom Service with a selector", withAPIVersion(
			serviceWithSelector("p", map[string]any{"app": "web"}), "serving.knative.dev/v1")},
		{"custom NetworkPolicy with a podSelector", withAPIVersion(
			networkPolicyWithSelector("p", map[string]any{}), "crd.example.com/v1")},
		{"custom PodDisruptionBudget", withAPIVersion(
			pdbWithSelector("p", map[string]any{}), "policy.example.com/v1")},
		{"group that only contains k8s.io", withAPIVersion(
			networkPolicyWithSelector("p", map[string]any{}), "networking.k8s.io.example.com/v1")},
		{"x-k8s.io group", withAPIVersion(
			networkPolicyWithSelector("p", map[string]any{}), "gateway.networking.x-k8s.io/v1alpha1")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Empty(t, childIDs(t, tt.parent, web()))
		})
	}
}

func TestSelector_BuiltInGroupsDrawSelectorEdges(t *testing.T) {
	tests := []struct {
		name   string
		parent *unstructured.Unstructured
	}{
		{"core Service", serviceWithSelector("p", map[string]any{"app": "web"})},
		{"networking.k8s.io NetworkPolicy", networkPolicyWithSelector("p", map[string]any{})},
		{"extensions NetworkPolicy", withAPIVersion(
			networkPolicyWithSelector("p", map[string]any{}), "extensions/v1beta1")},
		{"policy PodDisruptionBudget", pdbWithSelector("p", map[string]any{})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := workload("Deployment", "web", map[string]any{"app": "web"})
			assert.Equal(t, []string{"Deployment/web"}, childIDs(t, tt.parent, target))
		})
	}
}

func TestSelector_CustomWorkloadWithoutPodTemplate(t *testing.T) {
	custom := func(kind string, spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "apigateway.aws.upbound.io/v1beta1",
			"kind":       kind,
			"metadata":   map[string]any{"name": "api"},
			"spec":       spec,
		}}
	}
	forProvider := map[string]any{"forProvider": map[string]any{"region": "us-east-1"}}

	tests := []struct {
		name     string
		target   *unstructured.Unstructured
		selected bool
	}{
		{name: "Upbound Deployment", target: custom("Deployment", forProvider)},
		{name: "template that is not a map", target: custom("Deployment", map[string]any{"template": "name"})},
		{name: "null template", target: custom("StatefulSet", map[string]any{"template": nil})},
		{name: "no spec", target: custom("DaemonSet", nil)},
		{name: "CronJob without jobTemplate", target: custom("CronJob", forProvider)},
		{name: "Job spec that is not a map", target: &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "batch.example.com/v1",
			"kind":       "Job",
			"metadata":   map[string]any{"name": "api"},
			"spec":       "nightly",
		}}},
		{name: "Pod is its own template", target: custom("Pod", nil), selected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			np := networkPolicyWithSelector("deny", map[string]any{})
			ids := childIDs(t, np, tt.target)
			if tt.selected {
				assert.Equal(t, []string{"Pod.apigateway.aws.upbound.io/api"}, ids)
				return
			}
			assert.Empty(t, ids)
		})
	}
}

func TestSelector_BuiltInWorkloadWithoutPodTemplateStaysTarget(t *testing.T) {
	bare := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]any{"name": "bare"},
	}}
	np := networkPolicyWithSelector("deny", map[string]any{})
	assert.Equal(t, []string{"Deployment/bare"}, childIDs(t, np, bare))
}

// Guard: OpenKruise reuses StatefulSet with a real pod template.
func TestGuard_OpenKruiseStatefulSet(t *testing.T) {
	sts := withAPIVersion(workload("StatefulSet", "db", map[string]any{"app": "db"}), "apps.kruise.io/v1beta1")
	require.NoError(t, unstructured.SetNestedSlice(sts.Object, []any{
		map[string]any{
			"name":    "db",
			"envFrom": []any{map[string]any{"secretRef": map[string]any{"name": "creds"}}},
		},
	}, "spec", "template", "spec", "containers"))
	svc := serviceWithSelector("svc", map[string]any{"app": "db"})

	deps := dependencies([]*unstructured.Unstructured{svc, sts})

	kruise := "StatefulSet.apps.kruise.io/db"
	assert.Equal(t, []dep{{ChildID: kruise, Reason: "selector"}}, deps["Service/svc"])
	assert.Equal(t, []dep{{ChildID: "Secret/creds", Reason: "envFrom"}}, deps[kruise])
}

// Guard: only the selector kinds are judged by API group.
func TestGuard_OtherGroupsKeepReferenceEdges(t *testing.T) {
	binding := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "authorization.openshift.io/v1",
		"kind":       "RoleBinding",
		"metadata":   map[string]any{"name": "rb"},
		"roleRef":    map[string]any{"kind": "Role", "name": "reader"},
		"subjects":   []any{map[string]any{"kind": "ServiceAccount", "name": "bot"}},
	}}
	ingress := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "networking.example.com/v1",
		"kind":       "Ingress",
		"metadata":   map[string]any{"name": "ing"},
		"spec":       map[string]any{"tls": []any{map[string]any{"secretName": "cert"}}},
	}}
	hpa := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "autoscaling.example.com/v1",
		"kind":       "HorizontalPodAutoscaler",
		"metadata":   map[string]any{"name": "hpa"},
		"spec":       map[string]any{"scaleTargetRef": map[string]any{"kind": "Deployment", "name": "web"}},
	}}

	deps := dependencies([]*unstructured.Unstructured{binding, ingress, hpa})

	assert.Equal(t, []dep{
		{ChildID: "Role/reader", Reason: "roleRef"},
		{ChildID: "ServiceAccount/bot", Reason: "subject"},
	}, deps["RoleBinding.authorization.openshift.io/rb"])
	assert.Equal(t, []dep{{ChildID: "Secret/cert", Reason: "tlsSecret"}}, deps["Ingress.networking.example.com/ing"])
	assert.Equal(t, []dep{{ChildID: "Deployment/web", Reason: "scaleTargetRef"}},
		deps["HorizontalPodAutoscaler.autoscaling.example.com/hpa"])
}

func TestSelector_NullLabels(t *testing.T) {
	nullMapPod := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": "bare", "labels": nil},
	}}
	nullMapJob := workload("Job", "migrate", nil)
	require.NoError(t, unstructured.SetNestedField(nullMapJob.Object, nil, "spec", "template", "metadata", "labels"))

	t.Run("null label map is selected by an empty selector", func(t *testing.T) {
		np := networkPolicyWithSelector("deny", map[string]any{})
		assert.Equal(t, []string{"Job/migrate", "Pod/bare"}, childIDs(t, np, nullMapJob, nullMapPod))
	})
	t.Run("null label map carries no labels", func(t *testing.T) {
		np := networkPolicyWithSelector("np", exprSelector("app", "Exists"))
		assert.Empty(t, childIDs(t, np, nullMapJob, nullMapPod))
	})
	t.Run("null label value is an empty string", func(t *testing.T) {
		target := workload("Deployment", "web", map[string]any{"app": "web", "canary": nil})
		svc := serviceWithSelector("svc", map[string]any{"app": "web"})
		assert.Equal(t, []string{"Deployment/web"}, childIDs(t, svc, target))

		np := networkPolicyWithSelector("np", map[string]any{"matchLabels": map[string]any{"canary": ""}})
		assert.Equal(t, []string{"Deployment/web"}, childIDs(t, np, target))
	})
	t.Run("non-string label value still drops the target", func(t *testing.T) {
		np := networkPolicyWithSelector("deny", map[string]any{})
		target := workload("Deployment", "web", map[string]any{"replicas": int64(3)})
		assert.Empty(t, childIDs(t, np, target))
	})
}

func TestBuild_InputUnchanged(t *testing.T) {
	nullMap := workload("Job", "migrate", nil)
	require.NoError(t, unstructured.SetNestedField(nullMap.Object, nil, "spec", "template", "metadata", "labels"))
	objs := []*unstructured.Unstructured{
		networkPolicyWithSelector("deny", map[string]any{}),
		serviceWithSelector("svc", map[string]any{"app": "web"}),
		workload("Deployment", "web", map[string]any{"app": "web", "canary": nil}),
		nullMap,
	}
	want := make([]*unstructured.Unstructured, 0, len(objs))
	for _, obj := range objs {
		want = append(want, obj.DeepCopy())
	}

	build(objs...)

	assert.Equal(t, want, objs)
}

func TestServiceSelector_Type(t *testing.T) {
	tests := []struct {
		serviceType string
		selected    bool
	}{
		{"", true},
		{"ClusterIP", true},
		{"NodePort", true},
		{"LoadBalancer", true},
		{"ExternalName", false},
	}
	for _, tt := range tests {
		t.Run("type "+tt.serviceType, func(t *testing.T) {
			svc := serviceWithSelector("svc", map[string]any{"app": "web"})
			if tt.serviceType != "" {
				require.NoError(t, unstructured.SetNestedField(svc.Object, tt.serviceType, "spec", "type"))
			}
			ids := childIDs(t, svc, workload("Deployment", "web", map[string]any{"app": "web"}))
			if tt.selected {
				assert.Equal(t, []string{"Deployment/web"}, ids)
				return
			}
			assert.Empty(t, ids)
		})
	}
}

func TestSelector_NamespaceGiven(t *testing.T) {
	given := dependency.Options{DefaultNamespace: "prod", NamespaceGiven: true}
	tests := []struct {
		name     string
		parentNS string
		targetNS string
		selected bool
	}{
		{"both omit namespace", "", "", true},
		{"parent omits namespace, target writes the given one", "", "prod", true},
		{"target omits namespace, parent writes the given one", "prod", "", true},
		{"parent omits namespace, target writes another", "", "b", false},
		{"target omits namespace, parent writes another", "a", "", false},
		{"both write another", "a", "a", true},
	}
	for kind, parent := range selectorParents() {
		for _, tt := range tests {
			t.Run(kind+"/"+tt.name, func(t *testing.T) {
				target := inNamespace(workload("Deployment", "web", map[string]any{"app": "web"}), tt.targetNS)
				g := dependency.Build(
					[]*unstructured.Unstructured{inNamespace(parent(), tt.parentNS), target}, given)

				if tt.selected {
					require.Len(t, g.Edges, 1)
					assert.Equal(t, "web", g.Edges[0].To.Name)
					return
				}
				assert.Empty(t, g.Edges)
			})
		}
	}
}

func TestBuild_MonitorNamespaces_NamespaceGiven(t *testing.T) {
	const link = "prod/ServiceMonitor.monitoring.coreos.com/m -selector-> "
	services := labelledService("here", "", "{}") + labelledService("there", "staging", "{}")
	tests := []struct {
		name     string
		selector string // spec.namespaceSelector, none when empty
		want     []string
	}{
		{"no namespaceSelector", "", []string{link + "prod/Service/here"}},
		{"an empty one", "{}", []string{link + "prod/Service/here"}},
		{"another namespace named", "{matchNames: [staging]}", []string{link + "staging/Service/there"}},
		{"the given namespace named", "{matchNames: [prod]}", []string{link + "prod/Service/here"}},
		{"any", "{any: true}", []string{link + "prod/Service/here", link + "staging/Service/there"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := "{}"
			if tt.selector != "" {
				spec = "{namespaceSelector: " + tt.selector + "}"
			}

			g := buildYAML(t, services+monitor("ServiceMonitor", "", spec),
				dependency.Options{DefaultNamespace: "prod", NamespaceGiven: true})

			assert.Equal(t, tt.want, edgeList(g))
		})
	}
}

func TestBuild_PodMonitorNamespace_NamespaceGiven(t *testing.T) {
	given := dependency.Options{DefaultNamespace: "prod", NamespaceGiven: true}
	pod := object("v1", "Pod", "web", "staging")

	t.Run("a pod of another namespace is not selected", func(t *testing.T) {
		g := buildYAML(t, pod+monitor("PodMonitor", "", "{}"), given)

		assert.Empty(t, g.Edges)
	})

	t.Run("a pod of the given namespace is selected", func(t *testing.T) {
		g := buildYAML(t, object("v1", "Pod", "web", "")+monitor("PodMonitor", "", "{}"), given)

		assert.Equal(t, []string{"prod/PodMonitor.monitoring.coreos.com/m -selector-> prod/Pod/web"}, edgeList(g))
	})
}
