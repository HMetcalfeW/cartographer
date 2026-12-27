package dependency_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// object writes a manifest document with an optional namespace. rest holds the
// lines after metadata.
func object(apiVersion, kind, name, namespace string, rest ...string) string {
	meta := "name: " + name
	if namespace != "" {
		meta += ", namespace: " + namespace
	}
	doc := fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {%s}\n", apiVersion, kind, meta)
	return doc + strings.Join(rest, "\n") + "\n---\n"
}

func deployment(namespace string, podSpec ...string) string {
	spec := "{}"
	if len(podSpec) > 0 {
		spec = podSpec[0]
	}
	return object("apps/v1", "Deployment", "web", namespace,
		"spec: {template: {metadata: {labels: {app: web}}, spec: "+spec+"}}")
}

// mounting is a Deployment "web" that mounts the Secret "s".
func mounting(namespace string) string {
	return deployment(namespace, "{volumes: [{secret: {secretName: s}}]}")
}

func secret(namespace string) string { return object("v1", "Secret", "s", namespace) }

func serviceAccount(namespace string) string {
	return object("v1", "ServiceAccount", "bot", namespace)
}

// binding is a RoleBinding "rb" of the ClusterRole "view" to the subject "bot".
func binding(namespace, subjectNamespace string) string {
	subject := "{kind: ServiceAccount, name: bot}"
	if subjectNamespace != "" {
		subject = "{kind: ServiceAccount, name: bot, namespace: " + subjectNamespace + "}"
	}
	return object("rbac.authorization.k8s.io/v1", "RoleBinding", "rb", namespace,
		"roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}",
		"subjects: ["+subject+"]")
}

type resolveCase struct {
	name     string
	manifest string
	want     []string // every edge
	phantom  []string // every undeclared node
}

func runResolveCases(t *testing.T, tests []resolveCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{})
			assert.Equal(t, tt.want, edgeList(g))
			assert.Equal(t, tt.phantom, nodeIDs(g, false))
		})
	}
}

func secretEdge(from, to string) []string {
	return []string{from + "/Deployment/web -volume-> " + to + "/Secret/s"}
}

// Step 1: the declared target in the reference's namespace.
func TestBuild_Resolve_DeclaredInNamespace(t *testing.T) {
	runResolveCases(t, []resolveCase{
		{
			name:     "explicit namespaces",
			manifest: mounting("prod") + secret("dev") + secret("prod"),
			want:     secretEdge("prod", "prod"),
		},
		{
			name:     "the exact namespace beats an unwritten one",
			manifest: mounting("prod") + secret("prod") + secret(""),
			want:     secretEdge("prod", "prod"),
		},
		{
			name:     "both omitted",
			manifest: mounting("") + secret(""),
			want:     secretEdge("default", "default"),
		},
		{
			name:     "omitted source and explicit default",
			manifest: mounting("") + secret("default") + secret("dev"),
			want:     secretEdge("default", "default"),
		},
	})
}

// Step 2: the only declared object whose namespace, or the reference's, was
// omitted.
func TestBuild_Resolve_OmittedNamespace(t *testing.T) {
	runResolveCases(t, []resolveCase{
		{
			name:     "reference omitted, target in prod",
			manifest: mounting("") + secret("prod"),
			want:     secretEdge("default", "prod"),
		},
		{
			name:     "reference in prod, target omitted",
			manifest: mounting("prod") + secret(""),
			want:     secretEdge("prod", "default"),
		},
		{
			name:     "a target declared twice without a namespace is still unwritten",
			manifest: mounting("prod") + secret("") + secret(""),
			want:     secretEdge("prod", "default"),
		},
		{
			name:     "an explicit other namespace does not make it ambiguous",
			manifest: mounting("prod") + secret("dev") + secret(""),
			want:     secretEdge("prod", "default"),
		},
		{
			name:     "an explicit other namespace is not a candidate",
			manifest: mounting("prod") + secret("dev"),
			want:     secretEdge("prod", "prod"),
			phantom:  []string{"prod/Secret/s"},
		},
		{
			name:     "two candidates",
			manifest: mounting("") + secret("dev") + secret("prod"),
			want:     secretEdge("default", "default"),
			phantom:  []string{"default/Secret/s"},
		},
		{
			name:     "a written namespace on one declaration counts as written",
			manifest: mounting("prod") + secret("") + secret("default"),
			want:     secretEdge("prod", "prod"),
			phantom:  []string{"prod/Secret/s"},
		},
		{
			name: "a pod spec needs the core group",
			manifest: mounting("") + object("example.com/v1", "Secret", "s", "") +
				object("example.com/v1", "Secret", "s", "prod"),
			want:    secretEdge("default", "default"),
			phantom: []string{"default/Secret/s"},
		},
	})
}

// Step 3: an undeclared node in the reference's namespace.
func TestBuild_Resolve_Undeclared(t *testing.T) {
	runResolveCases(t, []resolveCase{
		{
			name:     "a namespace written once stays written",
			manifest: mounting("prod") + secret("default") + secret(""),
			want:     secretEdge("prod", "prod"),
			phantom:  []string{"prod/Secret/s"},
		},
		{
			name:     "source namespace",
			manifest: mounting("prod"),
			want:     secretEdge("prod", "prod"),
			phantom:  []string{"prod/Secret/s"},
		},
		{
			name:     "no namespace anywhere",
			manifest: mounting(""),
			want:     secretEdge("default", "default"),
			phantom:  []string{"default/Secret/s"},
		},
	})
}

func TestBuild_Resolve_ChartWithPartNamespaces(t *testing.T) {
	g := buildYAML(t, object("v1", "Service", "web", "", "spec: {selector: {app: web}}")+
		object("networking.k8s.io/v1", "Ingress", "web", "",
			"spec: {tls: [{secretName: s}], rules: [{http: {paths: [{backend: {service: {name: web}}}]}}]}")+
		deployment("prod")+secret("prod"), dependency.Options{})

	assert.Equal(t, []string{
		"default/Ingress/web -ingressBackend-> default/Service/web",
		"default/Ingress/web -tlsSecret-> prod/Secret/s",
		"default/Service/web -selector-> prod/Deployment/web",
	}, edgeList(g))
	assert.Empty(t, nodeIDs(g, false))
}

func TestBuild_Resolve_ClusterScoped(t *testing.T) {
	clusterRole := object("rbac.authorization.k8s.io/v1", "ClusterRole", "view", "ignored")

	runResolveCases(t, []resolveCase{
		{
			name:     "an undeclared ClusterRole has no namespace",
			manifest: binding("prod", "") + serviceAccount("prod"),
			want: []string{
				"prod/RoleBinding/rb -roleRef-> ClusterRole/view",
				"prod/RoleBinding/rb -subject-> prod/ServiceAccount/bot",
			},
			phantom: []string{"ClusterRole/view"},
		},
		{
			name:     "a written namespace is dropped",
			manifest: binding("prod", "") + serviceAccount("prod") + clusterRole,
			want: []string{
				"prod/RoleBinding/rb -roleRef-> ClusterRole/view",
				"prod/RoleBinding/rb -subject-> prod/ServiceAccount/bot",
			},
		},
		{
			name: "a ClusterRoleBinding has no namespace to give its subject",
			manifest: object("rbac.authorization.k8s.io/v1", "ClusterRoleBinding", "crb", "ignored",
				"subjects: [{kind: ServiceAccount, name: bot}]") + serviceAccount("monitoring"),
			want: []string{"ClusterRoleBinding/crb -subject-> monitoring/ServiceAccount/bot"},
		},
		{
			name: "a cluster-scoped owner of a namespaced object",
			manifest: object("v1", "Pod", "p", "prod",
				"spec: {}") + object("v1", "ConfigMap", "c", "prod") +
				strings.Replace(object("v1", "ConfigMap", "owned", "prod"), "namespace: prod",
					"namespace: prod, ownerReferences: [{apiVersion: v1, kind: Node, name: n1}]", 1),
			want:    []string{"Node/n1 -ownerRef-> prod/ConfigMap/owned"},
			phantom: []string{"Node/n1"},
		},
	})
}

func TestBuild_Resolve_Subjects(t *testing.T) {
	roleEdge := func(namespace string) string {
		return namespace + "/RoleBinding/rb -roleRef-> ClusterRole/view"
	}
	subjectEdge := func(from, to string) string {
		return from + "/RoleBinding/rb -subject-> " + to + "/ServiceAccount/bot"
	}

	runResolveCases(t, []resolveCase{
		{
			name:     "a subject's own namespace beats a same-named account",
			manifest: binding("", "kube-system") + serviceAccount("monitoring"),
			want:     []string{roleEdge("default"), subjectEdge("default", "kube-system")},
			phantom:  []string{"ClusterRole/view", "kube-system/ServiceAccount/bot"},
		},
		{
			name:     "a RoleBinding in prod names a subject in monitoring",
			manifest: binding("prod", "monitoring") + serviceAccount("monitoring") + serviceAccount("prod"),
			want:     []string{roleEdge("prod"), subjectEdge("prod", "monitoring")},
			phantom:  []string{"ClusterRole/view"},
		},
		{
			name:     "no namespace on binding or subject, account in prod",
			manifest: binding("", "") + serviceAccount("prod"),
			want:     []string{roleEdge("default"), subjectEdge("default", "prod")},
			phantom:  []string{"ClusterRole/view"},
		},
		{
			name:     "a subject in prod finds an account with no namespace",
			manifest: binding("", "prod") + serviceAccount(""),
			want:     []string{roleEdge("default"), subjectEdge("default", "default")},
			phantom:  []string{"ClusterRole/view"},
		},
		{
			name:     "a subject without a namespace takes the binding's",
			manifest: binding("prod", "") + serviceAccount("prod") + serviceAccount("dev"),
			want:     []string{roleEdge("prod"), subjectEdge("prod", "prod")},
			phantom:  []string{"ClusterRole/view"},
		},
	})
}

func TestBuild_Resolve_LooseGroup(t *testing.T) {
	hpa := func(apiVersion string) string {
		ref := "kind: Deployment, name: web"
		if apiVersion != "" {
			ref += ", apiVersion: " + apiVersion
		}
		return object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "",
			"spec: {scaleTargetRef: {"+ref+"}}")
	}
	scales := []string{"default/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/Deployment/web"}
	widget := func(group string) string { return object(group+"/v1", "Widget", "w", "") }
	scalesWidget := object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "",
		"spec: {scaleTargetRef: {kind: Widget, name: w}}")
	scalesSet := func(ref string) string {
		return object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "prod",
			"spec: {scaleTargetRef: {"+ref+"kind: StatefulSet, name: web}}")
	}
	set := func(apiVersion, namespace string) string { return object(apiVersion, "StatefulSet", "web", namespace) }
	owned := func(apiVersion, namespace string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: " + namespace +
			"\n  ownerReferences: [{apiVersion: " + apiVersion + ", kind: Widget, name: w}]\n---\n"
	}

	runResolveCases(t, []resolveCase{
		{name: "HPA target without apiVersion", manifest: hpa("") + deployment("prod"), want: scales},
		{name: "HPA target with an old group", manifest: hpa("extensions/v1beta1") + deployment("prod"), want: scales},
		{
			name: "the same namespace comes before an unwritten one",
			manifest: object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "prod",
				"spec: {scaleTargetRef: {kind: Deployment, name: web}}") +
				deployment("prod") + deployment(""),
			want: []string{"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/Deployment/web"},
		},
		{
			name: "HPA and Deployment in prod, target with an old group",
			manifest: object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "prod",
				"spec: {scaleTargetRef: {apiVersion: extensions/v1beta1, kind: Deployment, name: web}}") +
				deployment("prod"),
			want: []string{"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/Deployment/web"},
		},
		{
			// Built-in groups share an ID, so only a custom group shows that the
			// target in the same namespace was chosen.
			name: "HPA and custom target in prod, target with an old group",
			manifest: object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "prod",
				"spec: {scaleTargetRef: {apiVersion: old.example.com/v1, kind: Rollout, name: web}}") +
				object("example.com/v1", "Rollout", "web", "prod"),
			want: []string{"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/Rollout.example.com/web"},
		},
		{
			name:     "without a group, a custom target in the namespace comes before a built-in one outside it",
			manifest: scalesSet("") + set("apps.kruise.io/v1", "prod") + set("apps/v1", ""),
			want: []string{
				"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/StatefulSet.apps.kruise.io/web",
			},
		},
		{
			name: "without a group, two custom targets in the namespace are ambiguous",
			manifest: scalesSet("") + set("apps.kruise.io/v1", "prod") + set("apps.example.com/v1", "prod") +
				set("apps/v1", ""),
			want:    []string{"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/StatefulSet/web"},
			phantom: []string{"prod/StatefulSet/web"},
		},
		{
			name:     "a written built-in group is not a missing one",
			manifest: scalesSet("apiVersion: extensions/v1beta1, ") + set("apps.kruise.io/v1", "prod") + set("apps/v1", ""),
			want:     []string{"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> default/StatefulSet/web"},
		},
		{
			name: "a core object comes before a custom one in the namespace",
			manifest: binding("prod", "") + object("example.com/v1", "ServiceAccount", "bot", "prod") +
				serviceAccount(""),
			want: []string{
				"prod/RoleBinding/rb -roleRef-> ClusterRole/view",
				"prod/RoleBinding/rb -subject-> default/ServiceAccount/bot",
			},
			phantom: []string{"ClusterRole/view"},
		},
		{
			name: "the referring object is not a match in the namespace",
			manifest: "apiVersion: apps.kruise.io/v1\nkind: StatefulSet\nmetadata:\n  name: web\n" +
				"  ownerReferences: [{kind: StatefulSet, name: web}]\n---\n" +
				set("apps/v1", "blog") + set("apps.example.com/v1", "dev"),
			want: []string{"blog/StatefulSet/web -ownerRef-> default/StatefulSet.apps.kruise.io/web"},
		},
		{
			name:     "two objects that fit",
			manifest: scalesWidget + widget("a.example.com") + widget("b.example.com"),
			want:     []string{"default/HorizontalPodAutoscaler/h -scaleTargetRef-> default/Widget/w"},
			phantom:  []string{"default/Widget/w"},
		},
		{
			name:     "the exact group wins",
			manifest: owned("b.example.com/v1", "prod") + widget("a.example.com") + widget("b.example.com"),
			want:     []string{"default/Widget.b.example.com/w -ownerRef-> prod/ConfigMap/c"},
		},
		{
			name:     "an owner with a wrong group",
			manifest: owned("old.example.com/v1", "default") + widget("a.example.com"),
			want:     []string{"default/Widget.a.example.com/w -ownerRef-> default/ConfigMap/c"},
		},
		{
			name: "an owner without apiVersion",
			manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n" +
				"  ownerReferences: [{kind: Widget, name: w}]\n---\n" + widget("a.example.com"),
			want: []string{"default/Widget.a.example.com/w -ownerRef-> default/ConfigMap/c"},
		},
		{
			name: "a roleRef without apiGroup",
			manifest: object("rbac.authorization.k8s.io/v1", "RoleBinding", "rb", "",
				"roleRef: {kind: Role, name: r}") +
				object("rbac.authorization.k8s.io/v1", "Role", "r", "prod"),
			want: []string{"default/RoleBinding/rb -roleRef-> prod/Role/r"},
		},
		{
			name: "a roleRef finds a Role of another group",
			manifest: object("rbac.authorization.k8s.io/v1", "RoleBinding", "rb", "",
				"roleRef: {kind: Role, name: r}") +
				object("authorization.openshift.io/v1", "Role", "r", ""),
			want: []string{"default/RoleBinding/rb -roleRef-> default/Role.authorization.openshift.io/r"},
		},
		{
			name: "a roleRef without a kind names nothing",
			manifest: object("rbac.authorization.k8s.io/v1", "RoleBinding", "rb", "",
				"roleRef: {name: r}"),
		},
	})
}

// A loose reference to a built-in cluster-scoped kind takes its group, so that
// it has no namespace.
func TestBuild_Resolve_LooseClusterScoped(t *testing.T) {
	owned := func(owner string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n  namespace: prod\n" +
			"  ownerReferences: [{" + owner + ", name: x}]\n---\n"
	}
	clusterRole := object("rbac.authorization.k8s.io/v1", "ClusterRole", "x", "")
	ownedBy := func(owner string) []string { return []string{owner + " -ownerRef-> prod/ConfigMap/c"} }

	runResolveCases(t, []resolveCase{
		{
			name:     "no apiVersion, declared",
			manifest: owned("kind: ClusterRole") + clusterRole,
			want:     ownedBy("ClusterRole/x"),
		},
		{
			name:     "no apiVersion, undeclared",
			manifest: owned("kind: StorageClass"),
			want:     ownedBy("StorageClass/x"),
			phantom:  []string{"StorageClass/x"},
		},
		{
			name:     "an outdated built-in group",
			manifest: owned("apiVersion: extensions/v1beta1, kind: IngressClass"),
			want:     ownedBy("IngressClass/x"),
			phantom:  []string{"IngressClass/x"},
		},
		{
			name:     "a custom group is left alone",
			manifest: owned("apiVersion: example.com/v1, kind: ClusterRole") + clusterRole,
			want:     ownedBy("prod/ClusterRole.example.com/x"),
			phantom:  []string{"prod/ClusterRole.example.com/x"},
		},
	})
}

func TestBuild_Resolve_LooseLimits(t *testing.T) {
	ownedWidget := func(group, ownerGroup string) string {
		return "apiVersion: " + group + "/v1\nkind: Widget\nmetadata:\n  name: w\n  namespace: prod\n" +
			"  ownerReferences: [{apiVersion: " + ownerGroup + "/v1, kind: Widget, name: w}]\n---\n"
	}
	dep := func(apiVersion, namespace string) string { return object(apiVersion, "Deployment", "web", namespace) }

	runResolveCases(t, []resolveCase{
		{
			name:     "the referring object is never the target",
			manifest: ownedWidget("a.example.com", "old.example.com"),
			want: []string{
				"prod/Widget.old.example.com/w -ownerRef-> prod/Widget.a.example.com/w",
			},
			phantom: []string{"prod/Widget.old.example.com/w"},
		},
		{
			name: "the referring object does not make a match ambiguous",
			manifest: ownedWidget("a.example.com", "old.example.com") +
				object("b.example.com/v1", "Widget", "w", "prod"),
			want: []string{"prod/Widget.b.example.com/w -ownerRef-> prod/Widget.a.example.com/w"},
		},
		{
			name: "an ambiguous exact group does not fall back to another group",
			manifest: object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "",
				"spec: {scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: web}}") +
				dep("apps/v1", "dev") + dep("apps/v1", "prod") + dep("custom.example.com/v1", "default"),
			want:    []string{"default/HorizontalPodAutoscaler/h -scaleTargetRef-> default/Deployment/web"},
			phantom: []string{"default/Deployment/web"},
		},
		{
			name: "two matches in the namespace do not fall back to an unwritten one",
			manifest: object("autoscaling/v2", "HorizontalPodAutoscaler", "h", "prod",
				"spec: {scaleTargetRef: {kind: Deployment, name: web}}") +
				dep("apps/v1", "prod") + dep("custom.io/v1", "prod") + dep("apps/v1", ""),
			// The reference's ID is that of the apps Deployment in prod.
			want: []string{"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/Deployment/web"},
		},
	})
}

// An ID leaves out a built-in API group, so these groups are one when the
// namespace is guessed.
func TestBuild_Resolve_BuiltInGroups(t *testing.T) {
	vpa := func(namespace, ref string) string {
		return object("autoscaling.k8s.io/v1", "VerticalPodAutoscaler", "v", namespace, "spec: {targetRef: "+ref+"}")
	}
	hpa := func(namespace string) string {
		return object("autoscaling/v2", "HorizontalPodAutoscaler", "h", namespace,
			"spec: {scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: web}}")
	}
	dep := func(apiVersion, namespace string) string { return object(apiVersion, "Deployment", "web", namespace) }
	const (
		appsDeployment = "{apiVersion: apps/v1, kind: Deployment, name: web}"
		old            = "extensions/v1beta1"
	)
	targets := func(from, to string) []string {
		return []string{from + "/VerticalPodAutoscaler/v -targetRef-> " + to + "/Deployment/web"}
	}
	scales := func(from, to string) []string {
		return []string{from + "/HorizontalPodAutoscaler/h -scaleTargetRef-> " + to + "/Deployment/web"}
	}

	runResolveCases(t, []resolveCase{
		{
			name:     "VPA without a namespace, old group in prod",
			manifest: vpa("", appsDeployment) + dep(old, "prod"),
			want:     targets("default", "prod"),
		},
		{
			name:     "VPA in prod, old group without a namespace",
			manifest: vpa("prod", appsDeployment) + dep(old, ""),
			want:     targets("prod", "default"),
		},
		{name: "HPA without a namespace, old group in prod", manifest: hpa("") + dep(old, "prod"), want: scales("default", "prod")},
		{name: "HPA in prod, old group without a namespace", manifest: hpa("prod") + dep(old, ""), want: scales("prod", "default")},
		{
			name:     "declared under two groups is one candidate",
			manifest: vpa("prod", appsDeployment) + dep("apps/v1", "") + dep(old, ""),
			want:     targets("prod", "default"),
		},
		{
			name:     "a namespace written under one group counts as written",
			manifest: vpa("prod", appsDeployment) + dep(old, "") + dep("apps/v1", "default"),
			want:     targets("prod", "prod"),
			phantom:  []string{"prod/Deployment/web"},
		},
		{
			name:     "and in either order of declaration",
			manifest: vpa("prod", appsDeployment) + dep("apps/v1", "default") + dep(old, ""),
			want:     targets("prod", "prod"),
			phantom:  []string{"prod/Deployment/web"},
		},
		{
			name:     "two namespaces are two candidates",
			manifest: vpa("", appsDeployment) + dep(old, "dev") + dep("apps/v1", "prod"),
			want:     targets("default", "default"),
			phantom:  []string{"default/Deployment/web"},
		},
		{
			name:     "the namespace of the reference comes before an unwritten one",
			manifest: vpa("prod", appsDeployment) + dep(old, "prod") + dep("apps/v1", ""),
			want:     targets("prod", "prod"),
		},
		{
			name:     "and so for a loose reference",
			manifest: hpa("prod") + dep(old, "prod") + dep("apps/v1", ""),
			want:     scales("prod", "prod"),
		},
		{
			name:     "a custom Deployment is another kind",
			manifest: vpa("", appsDeployment) + dep("example.com/v1", "prod"),
			want:     targets("default", "default"),
			phantom:  []string{"default/Deployment/web"},
		},
		{
			name: "a Knative Service is not the core one",
			manifest: vpa("", "{kind: Service, name: web}") +
				object("serving.knative.dev/v1", "Service", "web", "prod"),
			want:    []string{"default/VerticalPodAutoscaler/v -targetRef-> default/Service/web"},
			phantom: []string{"default/Service/web"},
		},
		{
			name: "an Istio Gateway is not the Gateway API one",
			manifest: vpa("", "{kind: Gateway, name: web}") +
				object("networking.istio.io/v1", "Gateway", "web", "prod"),
			want:    []string{"default/VerticalPodAutoscaler/v -targetRef-> default/Gateway/web"},
			phantom: []string{"default/Gateway/web"},
		},
	})
}

// With a namespace given, an object that omits its own is in that one, so
// nothing is left to guess. Each case also shows the guess without it.
func TestBuild_Resolve_NamespaceGiven(t *testing.T) {
	webhook := object("admissionregistration.k8s.io/v1", "ValidatingWebhookConfiguration", "hook", "",
		"webhooks: [{name: a, clientConfig: {service: {name: api, namespace: staging}}}]")
	service := object("v1", "Service", "api", "")
	owned := func(namespace string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: " + namespace +
			", ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: web}]}\n---\n"
	}
	autoscaler := func(namespace string) string {
		return object("autoscaling/v2", "HorizontalPodAutoscaler", "h", namespace,
			"spec: {scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: web}}")
	}
	clusterBinding := object("rbac.authorization.k8s.io/v1", "ClusterRoleBinding", "crb", "",
		"roleRef: {kind: ClusterRole, name: view}",
		"subjects: [{kind: ServiceAccount, name: bot}]")
	certificate := object("cert-manager.io/v1", "Certificate", "c", "staging", "spec: {secretName: s}")

	tests := []struct {
		name     string
		manifest string
		guessed  []string // every edge without a namespace given
		given    []string // every edge with "prod" given
	}{
		{
			name:     "the referrer omits its namespace",
			manifest: mounting("") + secret("staging"),
			guessed:  secretEdge("default", "staging"),
			given:    secretEdge("prod", "prod"),
		},
		{
			name:     "the target omits its namespace",
			manifest: mounting("staging") + secret(""),
			guessed:  secretEdge("staging", "default"),
			given:    secretEdge("staging", "staging"),
		},
		{
			name:     "both omit it",
			manifest: mounting("") + secret(""),
			guessed:  secretEdge("default", "default"),
			given:    secretEdge("prod", "prod"),
		},
		{
			name:     "the referrer writes the given one",
			manifest: mounting("prod") + secret(""),
			guessed:  secretEdge("prod", "default"),
			given:    secretEdge("prod", "prod"),
		},
		{
			name:     "a RoleBinding subject in another namespace",
			manifest: serviceAccount("") + binding("", "staging"),
			guessed: []string{
				"default/RoleBinding/rb -roleRef-> ClusterRole/view",
				"default/RoleBinding/rb -subject-> default/ServiceAccount/bot",
			},
			given: []string{
				"prod/RoleBinding/rb -roleRef-> ClusterRole/view",
				"prod/RoleBinding/rb -subject-> staging/ServiceAccount/bot",
			},
		},
		{
			name:     "a RoleBinding subject in the given namespace",
			manifest: serviceAccount("") + binding("", "prod"),
			guessed: []string{
				"default/RoleBinding/rb -roleRef-> ClusterRole/view",
				"default/RoleBinding/rb -subject-> default/ServiceAccount/bot",
			},
			given: []string{
				"prod/RoleBinding/rb -roleRef-> ClusterRole/view",
				"prod/RoleBinding/rb -subject-> prod/ServiceAccount/bot",
			},
		},
		{
			// -n says nothing about where a cluster-scoped object looks.
			name:     "a ClusterRoleBinding subject without a namespace",
			manifest: serviceAccount("staging") + clusterBinding,
			guessed: []string{
				"ClusterRoleBinding/crb -roleRef-> ClusterRole/view",
				"ClusterRoleBinding/crb -subject-> staging/ServiceAccount/bot",
			},
			given: []string{
				"ClusterRoleBinding/crb -roleRef-> ClusterRole/view",
				"ClusterRoleBinding/crb -subject-> staging/ServiceAccount/bot",
			},
		},
		{
			name:     "a namespace written in the reference",
			manifest: webhook + service,
			guessed:  []string{"ValidatingWebhookConfiguration/hook -webhookService-> default/Service/api"},
			given:    []string{"ValidatingWebhookConfiguration/hook -webhookService-> staging/Service/api"},
		},
		{
			name:     "an owner",
			manifest: deployment("") + owned("staging"),
			guessed:  []string{"default/Deployment/web -ownerRef-> staging/ConfigMap/c"},
			given:    []string{"staging/Deployment/web -ownerRef-> staging/ConfigMap/c"},
		},
		{
			name:     "a scale target",
			manifest: deployment("") + autoscaler("staging"),
			guessed: []string{
				"staging/HorizontalPodAutoscaler/h -scaleTargetRef-> default/Deployment/web",
			},
			given: []string{
				"staging/HorizontalPodAutoscaler/h -scaleTargetRef-> staging/Deployment/web",
			},
		},
		{
			name:     "a Secret that is made",
			manifest: certificate + secret(""),
			guessed:  []string{"staging/Certificate.cert-manager.io/c -creates-> default/Secret/s"},
			given:    []string{"staging/Certificate.cert-manager.io/c -creates-> staging/Secret/s"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			guessed := buildYAML(t, tt.manifest, dependency.Options{})
			assert.Equal(t, tt.guessed, edgeList(guessed), "no namespace given")

			given := buildYAML(t, tt.manifest, dependency.Options{DefaultNamespace: "prod", NamespaceGiven: true})
			assert.Equal(t, tt.given, edgeList(given), "namespace given")
		})
	}

	t.Run("the default namespace given by name ends the guessing too", func(t *testing.T) {
		g := buildYAML(t, mounting("")+secret("staging"), dependency.Options{NamespaceGiven: true})

		assert.Equal(t, secretEdge("default", "default"), edgeList(g))
		assert.Equal(t, []string{"default/Secret/s"}, nodeIDs(g, false))
	})

	t.Run("a built-in group written differently still resolves", func(t *testing.T) {
		manifest := deployment("") + autoscaler("")
		manifest = strings.Replace(manifest, "apiVersion: apps/v1, kind", "apiVersion: extensions/v1beta1, kind", 1)

		g := buildYAML(t, manifest, dependency.Options{DefaultNamespace: "prod", NamespaceGiven: true})

		assert.Equal(t, []string{"prod/HorizontalPodAutoscaler/h -scaleTargetRef-> prod/Deployment/web"}, edgeList(g))
		assert.Empty(t, nodeIDs(g, false))
	})

	// -n says nothing about the scope of a custom kind that has no CRD.
	t.Run("a cluster-wide reference to a custom object that omits its namespace", func(t *testing.T) {
		manifest := object("networking.k8s.io/v1", "IngressClass", "c", "",
			"spec: {parameters: {apiGroup: example.com, kind: Params, name: p}}") +
			object("example.com/v1", "Params", "p", "")

		g := buildYAML(t, manifest, dependency.Options{DefaultNamespace: "prod", NamespaceGiven: true})

		assert.Equal(t, []string{"IngressClass/c -parameters-> prod/Params.example.com/p"}, edgeList(g))
		assert.Empty(t, nodeIDs(g, false))
	})
}

// kubectl apply -n gives a cluster-scoped object no namespace, so with one given
// its reference that writes none is matched as without it. A kind is
// cluster-scoped if it is known to be or its CRD says so.
func TestBuild_Resolve_NamespaceGiven_ReferrerScope(t *testing.T) {
	const crd = "apiextensions.k8s.io/v1"
	definition := func(scope string) string {
		return object(crd, "CustomResourceDefinition", "widgets.example.com", "",
			"spec: {group: example.com, scope: "+scope+", names: {kind: Widget}}")
	}
	referrer := func(apiVersion, kind, namespace string) string {
		return object(apiVersion, kind, "a", namespace, "spec: {secretName: s}")
	}
	clusterIssuer := referrer("cert-manager.io/v1", "ClusterIssuer", "")
	widget := referrer("example.com/v1", "Widget", "")
	rules := loadRules(t, entry("kind: Secret",
		"kind: ClusterIssuer, group: cert-manager.io, path: spec/secretName}, "+
			"{kind: Issuer, group: cert-manager.io, path: spec/secretName}, "+
			"{kind: Widget, group: example.com, path: spec/secretName"))

	tests := []struct {
		name     string
		manifest string
		want     string // the edge with "prod" given
	}{
		{
			name:     "a kind known to be cluster-scoped",
			manifest: clusterIssuer + secret("cert-manager"),
			want:     "ClusterIssuer.cert-manager.io/a -secretName-> cert-manager/Secret/s",
		},
		{
			name:     "a kind that its CRD makes cluster-scoped",
			manifest: definition("Cluster") + widget + secret("staging"),
			want:     "Widget.example.com/a -secretName-> staging/Secret/s",
		},
		{
			name:     "a namespaced kind",
			manifest: referrer("cert-manager.io/v1", "Issuer", "") + secret("cert-manager"),
			want:     "prod/Issuer.cert-manager.io/a -secretName-> prod/Secret/s",
		},
		{
			name:     "a custom kind that its CRD makes namespaced",
			manifest: definition("Namespaced") + widget + secret("staging"),
			want:     "prod/Widget.example.com/a -secretName-> prod/Secret/s",
		},
		{
			// The graph puts it in the given namespace, and so does the guess.
			name:     "a custom kind without its CRD",
			manifest: widget + secret("staging"),
			want:     "prod/Widget.example.com/a -secretName-> prod/Secret/s",
		},
		{
			name:     "the Secret of the given namespace comes first",
			manifest: clusterIssuer + secret("staging") + secret("prod"),
			want:     "ClusterIssuer.cert-manager.io/a -secretName-> prod/Secret/s",
		},
		{
			name:     "two other namespaces are ambiguous",
			manifest: clusterIssuer + secret("staging") + secret("qa"),
			want:     "ClusterIssuer.cert-manager.io/a -secretName-> prod/Secret/s",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest,
				dependency.Options{Rules: rules, DefaultNamespace: "prod", NamespaceGiven: true})

			assert.Equal(t, []string{tt.want}, edgeList(g))
		})
	}
}
