package dependency_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

func TestRef_ID(t *testing.T) {
	tests := []struct {
		group, kind, namespace, name, want string
	}{
		{"", "Secret", "prod", "s", "prod/Secret/s"},
		{"apps", "Deployment", "default", "web", "default/Deployment/web"},
		{"rbac.authorization.k8s.io", "ClusterRole", "", "view", "ClusterRole/view"},
		{"serving.knative.dev", "Service", "prod", "api", "prod/Service.serving.knative.dev/api"},
		{"example.com", "Thing", "", "t", "Thing.example.com/t"},
	}
	for _, tt := range tests {
		ref := dependency.Ref{
			Group: tt.group, Kind: tt.kind,
			Namespace: tt.namespace,
			Name:      tt.name,
		}
		assert.Equal(t, tt.want, ref.ID())
	}
}

func TestRefOf(t *testing.T) {
	tests := []struct {
		name, manifest, namespace, want string
	}{
		{"omitted", secret(""), "", "default/Secret/s"},
		{"omitted with a default", secret(""), "prod", "prod/Secret/s"},
		{"written", secret("dev"), "prod", "dev/Secret/s"},
		{"cluster-scoped", object("v1", "Namespace", "ns1", "dev"), "prod", "Namespace/ns1"},
		{"custom kind", object("example.com/v1", "Namespace", "ns1", ""), "", "default/Namespace.example.com/ns1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{DefaultNamespace: tt.namespace})
			assert.Equal(t, []string{tt.want}, nodeIDs(g, true))

			obj := parseOne(t, tt.manifest)
			assert.Equal(t, tt.want, dependency.RefOf(obj, tt.namespace).ID())
		})
	}

	t.Run("nil object", func(t *testing.T) {
		assert.Equal(t, dependency.Ref{}, dependency.RefOf(nil, ""))
		assert.Equal(t, dependency.Ref{}, dependency.RefOf(nil, "prod"))
	})
}

func TestBuild_DefaultNamespace(t *testing.T) {
	g := buildYAML(t, mounting("")+secret("prod"), dependency.Options{DefaultNamespace: "prod"})

	assert.Equal(t, secretEdge("prod", "prod"), edgeList(g))
	assert.Empty(t, nodeIDs(g, false))
}

func TestBuild_Nodes(t *testing.T) {
	g := buildYAML(t, mounting("")+object("v1", "ConfigMap", "lonely", "")+secret("")+secret(""),
		dependency.Options{})

	assert.Equal(t, []string{
		"default/ConfigMap/lonely", "default/Deployment/web", "default/Secret/s",
	}, nodeIDs(g, true), "declared objects are nodes with or without edges")
	connected := []string{}
	for _, n := range g.Connected() {
		connected = append(connected, n.ID())
	}
	assert.Equal(t, []string{"default/Deployment/web", "default/Secret/s"}, connected)
	assert.Len(t, g.Nodes, 3, "Connected must not change the graph")
}

func TestBuild_GenerateName(t *testing.T) {
	job := "apiVersion: batch/v1\nkind: Job\nmetadata: {generateName: mig-}\n" +
		"spec: {template: {spec: {volumes: [{secret: {secretName: s}}]}}}\n---\n"
	g := buildYAML(t, job+job+job+secret("")+secret(""), dependency.Options{})

	assert.Equal(t, []string{
		"default/Job/mig-* -volume-> default/Secret/s",
		"default/Job/mig-*(2) -volume-> default/Secret/s",
		"default/Job/mig-*(3) -volume-> default/Secret/s",
	}, edgeList(g))
	assert.Len(t, g.Nodes, 4, "objects with one real name stay one node")
}

// An ID leaves out a built-in group, so refs that differ only in one are a
// single node.
func TestBuild_UniqueIDs(t *testing.T) {
	hpa := func(name, apiVersion string) string {
		return object("autoscaling/v2", "HorizontalPodAutoscaler", name, "",
			"spec: {scaleTargetRef: {"+apiVersion+"kind: Deployment, name: web}}")
	}
	manifest := hpa("a", "") + hpa("b", "apiVersion: apps/v1, ") + hpa("c", "apiVersion: extensions/v1beta1, ")

	t.Run("undeclared target", func(t *testing.T) {
		g := buildYAML(t, manifest, dependency.Options{})
		assert.Equal(t, []string{"default/Deployment/web"}, nodeIDs(g, false))
		assert.Equal(t, "apps", g.Nodes[0].Group)
		for _, e := range g.Edges {
			assert.Equal(t, g.Nodes[0].Ref, e.To)
		}
	})

	t.Run("declared twice under two groups", func(t *testing.T) {
		g := buildYAML(t, manifest+deployment("")+object("extensions/v1beta1", "Deployment", "web", ""),
			dependency.Options{})
		assert.Len(t, g.Nodes, 4)
		assert.Empty(t, nodeIDs(g, false))
	})
}

func TestRef_String(t *testing.T) {
	ref := dependency.Ref{
		Group: "apps", Kind: "Deployment",
		Namespace: "prod",
		Name:      "web",
	}

	assert.Equal(t, "prod/Deployment/web", ref.String())
	assert.Equal(t, "prod/Deployment/web prod/Deployment/web", fmt.Sprintf("%v %s", ref, dependency.Node{Ref: ref}))
}

func TestBuild_GenerateNameCounters(t *testing.T) {
	job := func(prefix, namespace string) string {
		return "apiVersion: batch/v1\nkind: Job\nmetadata: {generateName: " + prefix + namespace + "}\n---\n"
	}
	g := buildYAML(t, job("mig-", "")+job("seed-", "")+job("mig-", "")+job("seed-", "")+
		job("mig-", ", namespace: other"), dependency.Options{})

	assert.Equal(t, []string{
		"default/Job/mig-*", "default/Job/mig-*(2)",
		"default/Job/seed-*", "default/Job/seed-*(2)",
		"other/Job/mig-*",
	}, nodeIDs(g, true))
}

// Built-in groups share an ID, so their objects are numbered together.
func TestBuild_GenerateNameAcrossGroups(t *testing.T) {
	workload := func(apiVersion, account string) string {
		return "apiVersion: " + apiVersion + "\nkind: Deployment\nmetadata: {generateName: w-}\n" +
			"spec: {template: {spec: {serviceAccountName: " + account + "}}}\n---\n"
	}
	g := buildYAML(t, workload("apps/v1", "a")+workload("extensions/v1beta1", "b"), dependency.Options{})

	assert.Equal(t, []string{"default/Deployment/w-*", "default/Deployment/w-*(2)"}, nodeIDs(g, true))
	assert.Equal(t, []string{
		"default/Deployment/w-* -serviceAccount-> default/ServiceAccount/a",
		"default/Deployment/w-*(2) -serviceAccount-> default/ServiceAccount/b",
	}, edgeList(g))
}

func TestGraph_Object(t *testing.T) {
	build := func(manifest string, opts dependency.Options) ([]*unstructured.Unstructured, *dependency.Graph) {
		objs, _, err := parser.ParseYAML([]byte(manifest))
		require.NoError(t, err)
		return objs, dependency.Build(objs, opts)
	}
	ref := func(g *dependency.Graph, id string) dependency.Ref {
		t.Helper()
		for _, n := range g.Nodes {
			if n.ID() == id {
				return n.Ref
			}
		}
		require.Failf(t, "no node", "%s", id)
		return dependency.Ref{}
	}

	t.Run("a declared node", func(t *testing.T) {
		objs, g := build(mounting("")+secret(""), dependency.Options{})
		assert.Same(t, objs[0], g.Object(ref(g, "default/Deployment/web")))
		assert.Same(t, objs[1], g.Object(ref(g, "default/Secret/s")))
	})

	t.Run("objects sharing a generateName", func(t *testing.T) {
		job := "apiVersion: batch/v1\nkind: Job\nmetadata: {generateName: mig-}\n---\n"
		objs, g := build(job+job, dependency.Options{})
		assert.Same(t, objs[0], g.Object(ref(g, "default/Job/mig-*")))
		assert.Same(t, objs[1], g.Object(ref(g, "default/Job/mig-*(2)")))
	})

	t.Run("a node declared twice", func(t *testing.T) {
		objs, g := build(secret("")+secret("default"), dependency.Options{})
		assert.Same(t, objs[0], g.Object(ref(g, "default/Secret/s")))
		assertObjects(t, objs, g.Objects(ref(g, "default/Secret/s")))
	})

	t.Run("a node declared under two groups", func(t *testing.T) {
		old := object("extensions/v1beta1", "Deployment", "web", "")
		for _, manifest := range []string{old + deployment(""), deployment("") + old} {
			objs, g := build(manifest, dependency.Options{})
			require.Len(t, g.Nodes, 1)
			assert.Same(t, objs[0], g.Object(g.Nodes[0].Ref))
			assertObjects(t, objs, g.Objects(g.Nodes[0].Ref))
		}
	})

	t.Run("nodes without an object", func(t *testing.T) {
		_, g := build(mounting(""), dependency.Options{})
		assert.Nil(t, g.Object(ref(g, "default/Secret/s")), "undeclared")
		assert.Empty(t, g.Objects(ref(g, "default/Secret/s")), "undeclared")
		assert.Nil(t, g.Object(dependency.Ref{}), "the empty Ref")
		assert.Nil(t, g.Object(dependency.Ref{Name: "nothing"}), "not in the graph")
		assert.Nil(t, (&dependency.Graph{}).Object(dependency.Ref{}), "a graph that Build did not make")
	})
}

// assertObjects asserts that got holds the very objects of want, in order.
func assertObjects(t *testing.T, want, got []*unstructured.Unstructured) {
	t.Helper()
	require.Len(t, got, len(want))
	for i := range want {
		assert.Same(t, want[i], got[i])
	}
}

// refFrom returns the Ref of the node of g whose ID is id.
func refFrom(t *testing.T, g *dependency.Graph, id string) dependency.Ref {
	t.Helper()
	i := slices.IndexFunc(g.Nodes, func(n dependency.Node) bool { return n.ID() == id })
	require.GreaterOrEqual(t, i, 0, "no node %s", id)
	return g.Nodes[i].Ref
}

// field returns what each of the mappings holds under name.
func field(mappings []map[string]any, name string) []any {
	var values []any
	for _, m := range mappings {
		values = append(values, m[name])
	}
	return values
}

// routeTo is the HTTPRoute "in" with the parentRefs and the backendRefs.
func routeTo(parentRefs, backendRefs string) string {
	return object("gateway.networking.k8s.io/v1", "HTTPRoute", "in", "",
		"spec: {parentRefs: ["+parentRefs+"], rules: [{backendRefs: ["+backendRefs+"]}]}")
}

func TestGraph_References(t *testing.T) {
	const gateway, route = "default/Gateway/gw", "default/HTTPRoute/in"
	gw := object("gateway.networking.k8s.io/v1", "Gateway", "gw", "")

	tests := []struct {
		name, manifest   string
		from, to, reason string
		field            string
		want             []any
	}{
		{"two references to one target",
			gw + routeTo("{name: gw, sectionName: a}, {name: other}, {name: gw, sectionName: b}", ""),
			route, gateway, "parentRef", "sectionName", []any{"a", "b"}},
		{"one object in two files",
			routeTo("{name: gw, sectionName: b}", "") + gw + routeTo("{name: gw, sectionName: a}", ""),
			route, gateway, "parentRef", "sectionName", []any{"b", "a"}},
		{"a target declared without its API group",
			object("v1", "Gateway", "gw", "") + routeTo("{name: gw, sectionName: a}", ""),
			route, gateway, "parentRef", "sectionName", []any{"a"}},
		{"a source under two API groups, in input order",
			object("extensions/v1beta1", "Ingress", "in", "", "spec: {tls: [{secretName: s, hosts: [old]}]}") +
				object("networking.k8s.io/v1", "Ingress", "in", "", "spec: {tls: [{secretName: s, hosts: [new]}]}"),
			"default/Ingress/in", "default/Secret/s", "tlsSecret", "hosts", []any{[]any{"old"}, []any{"new"}}},
		{"a reference in a pod spec",
			deployment("", "{containers: [{envFrom: [{secretRef: {name: s, optional: true}}]}]}"),
			"default/Deployment/web", "default/Secret/s", "envFrom", "optional", []any{true}},
		{"a target that is not in the input",
			routeTo("", "{name: web, port: a}"),
			route, "default/Service/web", "backendRef", "port", []any{"a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{})

			got := g.References(refFrom(t, g, tt.from), refFrom(t, g, tt.to), tt.reason)

			assert.Equal(t, tt.want, field(got, tt.field))
		})
	}
}

func TestGraph_References_None(t *testing.T) {
	rules := loadRules(t, "nameReference: [{kind: Secret, fieldSpecs: [{kind: Thing, path: spec/secretName}]}]")
	service := object("v1", "Service", "web", "", "spec: {selector: {app: web}}")
	pod := object("v1", "Pod", "p", "", "spec: {containers: [{name: c}]}")
	labelled := "apiVersion: v1\nkind: Pod\nmetadata: {name: web, labels: {app: web}, " +
		"ownerReferences: [{apiVersion: v1, kind: Service, name: web}]}\nspec: {containers: [{name: c}]}\n---\n"

	tests := []struct {
		name, manifest   string
		from, to, reason string
	}{
		{"a selector", service + labelled, "default/Service/web", "default/Pod/web", "selector"},
		{"an owner", service + labelled, "default/Service/web", "default/Pod/web", "ownerRef"},
		{"a refs rule", object("example.com/v1", "Thing", "t", "", "spec: {secretName: s}"),
			"default/Thing.example.com/t", "default/Secret/s", "secretName"},
		{"a field without a default kind",
			object("networking.k8s.io/v1", "Ingress", "in", "",
				"spec: {defaultBackend: {resource: {kind: Service, name: web}}}"),
			"default/Ingress/in", "default/Service/web", "ingressBackend"},
		{"a pair without a link", pod + secret(""), "default/Pod/p", "default/Secret/s", "envFrom"},
		{"another reason of a link", mounting("") + secret(""), "default/Deployment/web", "default/Secret/s", "envFrom"},
		{"the other direction", mounting("") + secret(""), "default/Secret/s", "default/Deployment/web", "volume"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{Rules: rules})

			assert.Empty(t, g.References(refFrom(t, g, tt.from), refFrom(t, g, tt.to), tt.reason))
		})
	}
}

// An old Ingress backend is linked, and the "name" and "port" beside its
// "serviceName" are not read.
func TestGraph_References_OldIngressBackend(t *testing.T) {
	const backend = "{serviceName: web, name: web, port: {number: 9}}"
	ingress := func(apiVersion, spec string) string {
		return object(apiVersion, "Ingress", "in", "", "spec: "+spec)
	}

	for name, manifest := range map[string]string{
		"in a rule":      ingress("networking.k8s.io/v1", "{rules: [{http: {paths: [{backend: "+backend+"}]}}]}"),
		"as the default": ingress("networking.k8s.io/v1", "{backend: "+backend+"}"),
		"extensions":     ingress("extensions/v1beta1", "{backend: "+backend+"}"),
	} {
		t.Run(name, func(t *testing.T) {
			g := buildYAML(t, manifest, dependency.Options{})
			require.Equal(t, []string{"default/Ingress/in -ingressBackend-> default/Service/web"}, edgeList(g))

			assert.Empty(t, g.References(refFrom(t, g, "default/Ingress/in"),
				refFrom(t, g, "default/Service/web"), "ingressBackend"))
		})
	}
}

func TestBuiltInGroup(t *testing.T) {
	for group, want := range map[string]bool{
		"":                  true,
		"apps":              true,
		"networking.k8s.io": true,
		"argoproj.io":       false,
		"k8s.io.example":    false,
	} {
		assert.Equal(t, want, dependency.BuiltInGroup(group), "%q", group)
	}
}
