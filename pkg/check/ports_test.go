package check_test

import (
	"cmp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// portService is the Service shop/web with the spec.
func portService(spec string) string {
	return "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop}\nspec: " + spec
}

// portPod is the Pod shop/name, which the selector app=web selects.
func portPod(name, spec string) string {
	return "apiVersion: v1\nkind: Pod\nmetadata: {name: " + name + ", namespace: shop, labels: {app: web}}\nspec: " + spec
}

// listening is the spec of a container that declares the port names.
func listening(names ...string) string {
	ports := make([]string, len(names))
	for i, name := range names {
		ports[i] = "{containerPort: 80, name: " + name + "}"
	}
	return "{containers: [{name: c, ports: [" + strings.Join(ports, ", ") + "]}]}"
}

// inShop is the object shop/in.
func inShop(apiVersion, kind, rest string) string {
	return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {name: in, namespace: shop}\nspec: " + rest
}

func ingress(backend string) string {
	return inShop("networking.k8s.io/v1", "Ingress", "{rules: [{http: {paths: [{backend: "+backend+"}]}}]}")
}

func route(kind, ref string) string {
	return inShop("gateway.networking.k8s.io/v1", kind, "{rules: [{backendRefs: ["+ref+"]}]}")
}

func webhooks(kind, service string) string {
	return "apiVersion: admissionregistration.k8s.io/v1\nkind: " + kind +
		"\nmetadata: {name: in}\nwebhooks: [{name: a.example.com, clientConfig: {service: " + service + "}}]"
}

func apiService(service string) string {
	return "apiVersion: apiregistration.k8s.io/v1\nkind: APIService\nmetadata: {name: in}\nspec: {service: " + service + "}"
}

func conversion(service string) string {
	return "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata: {name: in}\n" +
		"spec: {conversion: {strategy: Webhook, webhook: {clientConfig: {service: " + service + "}}}}"
}

func portFinding(from, reason, port string) check.Finding {
	return check.Finding{From: from, To: "shop/Service/web", Reason: reason, Port: port}
}

func targetFinding(pod, port string) check.Finding {
	return check.Finding{From: "shop/Service/web", To: "shop/Pod/" + pod, Reason: "selector", Port: port}
}

// buildIn is build where objects without a namespace get this one, as with -n.
func buildIn(t *testing.T, namespace string, manifests ...string) *dependency.Graph {
	t.Helper()
	g := build(t, manifests...)
	var objs []*unstructured.Unstructured
	for _, n := range g.Nodes {
		objs = append(objs, g.Objects(n.Ref)...)
	}
	return dependency.Build(objs, dependency.Options{DefaultNamespace: namespace})
}

// assertNoPorts is for inputs that lack a whole object, which is a finding of
// its own.
func assertNoPorts(t *testing.T, report check.Report) {
	t.Helper()
	for _, f := range report.Findings {
		assert.Empty(t, f.Port, "finding %v", f)
	}
	for _, s := range report.Skipped {
		assert.Empty(t, s.Port, "skip %v", s)
	}
}

func assertNothing(t *testing.T, report check.Report) {
	t.Helper()
	assertFindings(t, report)
	assertSkips(t, report)
}

// One row for each place that names a port of a Service.
func TestRun_BackendPorts(t *testing.T) {
	const has = `{ports: [{port: 80, name: http}, {port: 443}]}`
	const lacks = `{ports: [{port: 81, name: web}]}`
	const ref = "{name: web, namespace: shop"

	tests := []struct {
		name, manifest, from, reason, port string
	}{
		{"Ingress rule by number", ingress("{service: {name: web, port: {number: 80}}}"),
			"shop/Ingress/in", "ingressBackend", "80"},
		{"Ingress rule by name", ingress("{service: {name: web, port: {name: http}}}"),
			"shop/Ingress/in", "ingressBackend", "http"},
		{"Ingress default backend by number", inShop("networking.k8s.io/v1", "Ingress",
			"{defaultBackend: {service: {name: web, port: {number: 80}}}}"), "shop/Ingress/in", "ingressBackend", "80"},
		{"Ingress default backend by name", inShop("networking.k8s.io/v1", "Ingress",
			"{defaultBackend: {service: {name: web, port: {name: http}}}}"), "shop/Ingress/in", "ingressBackend", "http"},
		{"Ingress number beside an empty name", ingress(`{service: {name: web, port: {name: "", number: 80}}}`),
			"shop/Ingress/in", "ingressBackend", "80"},
		{"Ingress name beside the number zero", ingress("{service: {name: web, port: {name: http, number: 0}}}"),
			"shop/Ingress/in", "ingressBackend", "http"},
		{"Ingress namespace field means nothing", ingress("{service: {name: web, namespace: other, port: {number: 80}}}"),
			"shop/Ingress/in", "ingressBackend", "80"},
		{"Ingress service block beside serviceName",
			ingress("{serviceName: web, name: web, port: {number: 9}, service: {name: web, port: {number: 80}}}"),
			"shop/Ingress/in", "ingressBackend", "80"},
		{"Ingress service block with a serviceName", ingress("{service: {name: web, serviceName: web, port: {number: 80}}}"),
			"shop/Ingress/in", "ingressBackend", "80"},
		{"route that writes a serviceName", route("HTTPRoute", "{name: web, serviceName: web, port: 80}"),
			"shop/HTTPRoute/in", "backendRef", "80"},
		{"HTTPRoute", route("HTTPRoute", "{name: web, port: 80}"), "shop/HTTPRoute/in", "backendRef", "80"},
		{"HTTPRoute declared under apps/v1 too",
			route("HTTPRoute", "{name: web, port: 80}") + "\n---\n" + inShop("apps/v1", "HTTPRoute", "{}"),
			"shop/HTTPRoute/in", "backendRef", "80"},
		{"GRPCRoute", route("GRPCRoute", "{name: web, port: 80}"), "shop/GRPCRoute/in", "backendRef", "80"},
		{"TLSRoute", route("TLSRoute", "{name: web, port: 80}"), "shop/TLSRoute/in", "backendRef", "80"},
		{"TCPRoute", route("TCPRoute", "{name: web, port: 80}"), "shop/TCPRoute/in", "backendRef", "80"},
		{"UDPRoute", route("UDPRoute", "{name: web, port: 80}"), "shop/UDPRoute/in", "backendRef", "80"},
		{"route that writes the core group", route("HTTPRoute", `{name: web, group: "", kind: Service, port: 80}`),
			"shop/HTTPRoute/in", "backendRef", "80"},
		{"route that writes an empty kind", route("HTTPRoute", `{name: web, kind: "", port: 80}`),
			"shop/HTTPRoute/in", "backendRef", "80"},
		{"ValidatingWebhookConfiguration", webhooks("ValidatingWebhookConfiguration", ref+", port: 80}"),
			"ValidatingWebhookConfiguration/in", "webhookService", "80"},
		{"MutatingWebhookConfiguration", webhooks("MutatingWebhookConfiguration", ref+", port: 80}"),
			"MutatingWebhookConfiguration/in", "webhookService", "80"},
		{"webhook without a port", webhooks("ValidatingWebhookConfiguration", ref+"}"),
			"ValidatingWebhookConfiguration/in", "webhookService", "443"},
		{"APIService", apiService(ref + ", port: 80}"), "APIService/in", "apiService", "80"},
		{"APIService without a port", apiService(ref + "}"), "APIService/in", "apiService", "443"},
		{"conversion webhook", conversion(ref + ", port: 80}"), "CustomResourceDefinition/in", "conversionWebhook", "80"},
		{"conversion webhook without a port", conversion(ref + "}"), "CustomResourceDefinition/in", "conversionWebhook", "443"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			present := check.Run(build(t, tt.manifest, portService(has)), check.Options{})
			absent := check.Run(build(t, tt.manifest, portService(lacks)), check.Options{})

			assertNothing(t, present)
			assertOutcome(t, absent, portFinding(tt.from, tt.reason, tt.port), "")
		})
	}
}

// The graph links each of these to the Service, and none has a port to check.
func TestRun_BackendPortsOfOtherFields(t *testing.T) {
	for name, manifest := range map[string]string{
		"serviceName":                          ingress("{serviceName: web, port: {number: 80}}"),
		"serviceName beside a name, in a rule": ingress("{serviceName: web, name: web, port: {number: 80}}"),
		"serviceName beside a name, as the default": inShop("networking.k8s.io/v1", "Ingress",
			"{backend: {serviceName: web, name: web, port: {number: 80}}}"),
		"resource": ingress("{resource: {kind: Service, name: web, port: {number: 80}}}"),
		"extensions Ingress": inShop("extensions/v1beta1", "Ingress",
			"{rules: [{http: {paths: [{backend: {service: {name: web, port: {number: 80}}}}]}}]}"),
	} {
		t.Run(name, func(t *testing.T) {
			g := build(t, manifest, portService("{ports: [{port: 81}]}"))
			require.Len(t, g.Edges, 1)

			assertNothing(t, check.Run(g, check.Options{}))
		})
	}
}

func TestRun_BackendPortsOfAServiceWithoutAny(t *testing.T) {
	for name, service := range map[string]string{
		"no spec":  "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop}",
		"no ports": portService("{type: ClusterIP}"),
		"headless": portService("{clusterIP: None, ports: []}"),
		// It cannot be asked for by a number, and does not spoil the others.
		"a port without a number": portService("{ports: [{name: http}]}"),
	} {
		t.Run(name, func(t *testing.T) {
			report := check.Run(build(t, ingress("{service: {name: web, port: {number: 80}}}"), service), check.Options{})

			assertOutcome(t, report, portFinding("shop/Ingress/in", "ingressBackend", "80"), "")
		})
	}
}

// Each input names a port that looks to be missing and must not be reported.
func TestRun_BackendPortsNotReported(t *testing.T) {
	other := portService("{ports: [{port: 81}]}")
	byNumber := ingress("{service: {name: web, port: {number: 80}}}")
	backend := func(port string) []string {
		return []string{ingress("{service: {name: web, port: " + port + "}}"), other}
	}
	toService := func(spec string) []string { return []string{byNumber, portService(spec)} }
	ref := func(r string) []string { return []string{route("HTTPRoute", r), other} }

	tests := []struct {
		name      string
		manifests []string
	}{
		{"port as a float", []string{ingress("{service: {name: web, port: {number: 80.0}}}"), portService("{ports: [{port: 80}]}")}},
		{"Service port as a float", toService("{ports: [{port: 80.0}]}")},
		{"port in the second declaration", []string{byNumber, other, portService("{ports: [{port: 80}]}")}},
		{"ExternalName", toService("{type: ExternalName, externalName: a.example.com}")},
		{"one of two declarations is ExternalName", []string{byNumber, other, portService("{type: ExternalName}")}},
		{"the first of two declarations is ExternalName", []string{byNumber, portService("{type: ExternalName}"), other}},
		{"spec is a list", toService("[a]")},
		{"type is not a string", toService("{type: 7}")},
		{"ports is a mapping", toService("{ports: {port: 81}}")},
		{"a port entry is a value", toService("{ports: [81]}")},
		{"a Service port is a string", toService(`{ports: [{port: "80"}]}`)},
		{"a Service port name is a number", toService("{ports: [{port: 81, name: 7}]}")},
		{"one of two declarations cannot be read", []string{byNumber, other, portService("{ports: x}")}},

		{"use-annotation", backend("{name: use-annotation}")},
		{"no port", []string{ingress("{service: {name: web}}"), other}},
		{"empty port", backend("{}")},
		{"port is a value", backend("80")},
		{"number is a string", backend(`{number: "80"}`)},
		{"number is zero", backend("{number: 0}")},
		{"number is not whole", backend("{number: 80.5}")},
		{"name is not a string", backend("{name: 7}")},
		{"name is a number in quotes", backend(`{name: "80"}`)},
		{"both a name and a number", backend("{name: http, number: 80}")},
		{"resource backend", []string{ingress("{resource: {kind: Service, name: web}}"), other}},
		{"fields of networking.k8s.io/v1beta1", []string{ingress("{serviceName: web, servicePort: 80}"), other}},

		{"route without a port", ref("{name: web}")},
		{"route port is a string", ref(`{name: web, port: "80"}`)},
		{"route namespace is not a string", ref("{name: web, namespace: 7, port: 80}")},
		{"webhook port is a string", []string{webhooks("ValidatingWebhookConfiguration", "{name: web, namespace: shop, port: https}"), other}},
		{"webhook without a namespace", []string{webhooks("ValidatingWebhookConfiguration", "{name: web}"), other}},
		{"webhook with a url", []string{
			"apiVersion: admissionregistration.k8s.io/v1\nkind: ValidatingWebhookConfiguration\n" +
				"metadata: {name: in}\nwebhooks: [{clientConfig: {url: https://a.example.com}}]", other}},
		{"Ingress of a custom group", []string{inShop("acme.io/v1", "Ingress",
			"{defaultBackend: {service: {name: web, port: {number: 80}}}}"), other}},

		{"route port only in a second declaration under v1", []string{route("HTTPRoute", "{name: web}"),
			inShop("v1", "HTTPRoute", "{rules: [{backendRefs: [{name: web, port: 80}]}]}"), other}},
		{"Ingress defaultBackend port only in a second declaration under v1", []string{ingress("{service: {name: web}}"),
			inShop("v1", "Ingress", "{defaultBackend: {service: {name: web, port: {number: 80}}}}"), other}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertNothing(t, check.Run(build(t, tt.manifests...), check.Options{}))
		})
	}
}

// The target is missing as a whole, or is not a core Service at all.
func TestRun_BackendPortsWithoutACoreService(t *testing.T) {
	core := portService("{ports: [{port: 80}]}")
	other := portService("{ports: [{port: 81}]}")
	knative := "apiVersion: serving.knative.dev/v1\nkind: Service\nmetadata: {name: web, namespace: shop}\nspec: {}"
	byNumber := ingress("{service: {name: web, port: {number: 80}}}")

	tests := []struct {
		name      string
		manifests []string
	}{
		{"Service not declared", []string{byNumber, apiSecret}},
		{"Knative Service", []string{byNumber, knative}},
		{"route to a Knative Service", []string{
			route("HTTPRoute", "{group: serving.knative.dev, kind: Service, name: web, port: 80}"), knative}},
		// The link of the core reference must not stand in for the custom one.
		{"route to a custom Service beside the core one", []string{route("HTTPRoute",
			"{name: web, port: 81}, {group: serving.knative.dev, kind: Service, name: web, port: 80}"), other, knative}},
		{"route to another kind of the name", []string{route("HTTPRoute",
			"{name: web, port: 80}, {group: multicluster.x-k8s.io, kind: ServiceImport, name: web, port: 9}"), core}},
		{"route to another core kind of the name", []string{route("HTTPRoute",
			"{name: web, port: 80}, {kind: ServiceImport, name: web, port: 9}"), core}},
		{"route with an apiGroup", []string{route("HTTPRoute",
			"{name: web, port: 81}, {apiGroup: acme.io, name: web, port: 80}"), other}},
		{"route with an apiVersion", []string{route("HTTPRoute",
			"{name: web, port: 81}, {apiVersion: acme.io/v1, name: web, port: 80}"), other}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertNoPorts(t, check.Run(build(t, tt.manifests...), check.Options{}))
		})
	}
}

// A reference means a Service in the namespace it writes, else in that of the
// object that holds it. The graph also guesses one elsewhere.
func TestRun_BackendPortsNamespaces(t *testing.T) {
	const port81, port80 = "{ports: [{port: 81}]}", "{ports: [{port: 80}]}"
	service := func(namespace, spec string) string {
		return "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: " + namespace + "}\nspec: " + spec
	}
	unwritten := func(manifest string) string { return strings.Replace(manifest, ", namespace: shop}", "}", 1) }
	byNumber := ingress("{service: {name: web, port: {number: 80}}}")
	hook := webhooks("ValidatingWebhookConfiguration", "{name: web, namespace: shop, port: 80}")
	toOther := route("HTTPRoute", "{name: web, namespace: other, port: 80}")
	inOther := check.Finding{From: "shop/HTTPRoute/in", To: "other/Service/web", Reason: "backendRef", Port: "80"}

	tests := []struct {
		name string
		g    *dependency.Graph
		want []check.Finding
	}{
		{"Ingress without a namespace", build(t, unwritten(byNumber), portService(port81)), nil},
		{"Ingress without a namespace, which is that of the Service",
			buildIn(t, "shop", unwritten(byNumber), portService(port81)),
			[]check.Finding{portFinding("shop/Ingress/in", "ingressBackend", "80")}},
		{"Service without a namespace", build(t, byNumber, unwritten(portService(port81))), nil},
		{"neither writes one", build(t, unwritten(byNumber), unwritten(portService(port81))),
			[]check.Finding{{From: "default/Ingress/in", To: "default/Service/web", Reason: "ingressBackend", Port: "80"}}},
		{"route without a namespace",
			build(t, unwritten(route("HTTPRoute", "{name: web, port: 80}")), portService(port81)), nil},
		{"route that writes an empty namespace",
			build(t, route("HTTPRoute", `{name: web, namespace: "", port: 80}`), portService(port81)),
			[]check.Finding{portFinding("shop/HTTPRoute/in", "backendRef", "80")}},
		{"route that writes a namespace", build(t, toOther, service("other", port81), portService(port80)),
			[]check.Finding{inOther}},
		{"route that writes the namespace of another Service", build(t, toOther, service("other", port80), portService(port81)), nil},
		{"webhook and a Service without a namespace", build(t, hook, unwritten(portService(port81))), nil},
		{"webhook and a Service that gets its namespace", buildIn(t, "shop", hook, unwritten(portService(port81))),
			[]check.Finding{portFinding("ValidatingWebhookConfiguration/in", "webhookService", "80")}},
		{"each namespace has its own port",
			build(t, route("HTTPRoute", "{name: web, port: 80}, {name: web, namespace: other, port: 81}"),
				portService(port80), service("other", port81)), nil},
		{"each namespace has the port of the other",
			build(t, route("HTTPRoute", "{name: web, port: 81}, {name: web, namespace: other, port: 80}"),
				portService(port80), service("other", port81)),
			[]check.Finding{inOther, portFinding("shop/HTTPRoute/in", "backendRef", "81")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(tt.g, check.Options{})

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

func TestRun_TargetPorts(t *testing.T) {
	web := portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}")
	const none = "{containers: [{name: c}]}"
	one, two := targetFinding("one", "http"), targetFinding("two", "http")

	tests := []struct {
		name string
		pods []string
		want []check.Finding
	}{
		{"the only source lacks it", []string{portPod("one", listening("web"))}, []check.Finding{one}},
		{"the only Pod declares no port", []string{portPod("one", none)}, nil},
		{"the port has no name", []string{portPod("one", "{containers: [{ports: [{containerPort: 80}]}]}")}, []check.Finding{one}},
		{"neither of two has it", []string{portPod("two", listening("web")), portPod("one", listening("web"))}, []check.Finding{one, two}},
		{"neither of two Pods declares a port", []string{portPod("one", none), portPod("two", none)}, nil},
		// A test Pod with the labels of the app.
		{"one without ports is not blamed", []string{portPod("one", listening("web")), portPod("two", none)}, []check.Finding{one}},
		{"one of two has it", []string{portPod("one", listening("web")), portPod("two", listening("http"))}, nil},
		{"one of two has it and the other declares none", []string{portPod("one", none), portPod("two", listening("http"))}, nil},
		{"first of two ports of a container", []string{portPod("one", listening("http", "web"))}, nil},
		{"second container", []string{portPod("one", "{containers: [{name: a}, {ports: [{name: http}]}]}")}, nil},
		{"sidecar", []string{portPod("one",
			"{containers: [{name: a}], initContainers: [{restartPolicy: Always, ports: [{name: http}]}]}")}, nil},
		{"init container that ends", []string{portPod("one",
			"{containers: [{name: a}], initContainers: [{ports: [{name: http}]}]}")},
			[]check.Finding{targetFinding("one", "http")}},
		{"second declaration of the source", []string{portPod("one", listening("web")), portPod("one", listening("http"))}, nil},
		{"no source", nil, nil},

		{"pod spec is a list", []string{portPod("one", "[a]")}, nil},
		{"no containers", []string{portPod("one", "{}")}, nil},
		{"containers is a mapping", []string{portPod("one", "{containers: {name: a}}")}, nil},
		{"a container is a value", []string{portPod("one", "{containers: [a]}")}, nil},
		{"initContainers is a value", []string{portPod("one", "{containers: [{name: a}], initContainers: x}")}, nil},
		{"ports is a mapping", []string{portPod("one", "{containers: [{ports: {name: http}}]}")}, nil},
		{"a port is a value", []string{portPod("one", "{containers: [{ports: [80]}]}")}, nil},
		{"a port name is a number", []string{portPod("one", "{containers: [{ports: [{name: 7}]}]}")}, nil},
		{"a container beside a value", []string{portPod("one", "{containers: [{ports: [{name: web}]}, x]}")}, nil},
		{"initContainers is a value beside ports",
			[]string{portPod("one", "{containers: [{ports: [{name: web}]}], initContainers: x}")}, nil},
		{"init containers alone", []string{portPod("one", "{initContainers: [{ports: [{name: web}]}]}")}, nil},
		// It may be the one that has the name.
		{"one of two cannot be read", []string{portPod("one", listening("web")), portPod("two", "{containers: x}")}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append([]string{web}, tt.pods...)...), check.Options{})

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

func TestRun_TargetPortsOfTheService(t *testing.T) {
	pod := portPod("one", listening("web"))
	service := func(rest string) string { return portService("{selector: {app: web}, " + rest + "}") }
	named := service("ports: [{port: 80, targetPort: http}]")
	slice := ownedBy("v1", "Service", "web", "apiVersion: discovery.k8s.io/v1\nkind: EndpointSlice\n"+
		"metadata: {name: web-x, namespace: shop}\naddressType: IPv4\nendpoints: []")
	monitor := inShop("monitoring.coreos.com/v1", "PodMonitor",
		"{selector: {matchLabels: {app: web}}, ports: [{targetPort: http}]}")

	tests := []struct {
		name      string
		manifests []string
		want      []check.Finding
	}{
		{"name that the pod has", []string{service("ports: [{port: 80, targetPort: web}]")}, nil},
		{"number", []string{service("ports: [{port: 80, targetPort: 9}]")}, nil},
		{"number in quotes", []string{service(`ports: [{port: 80, targetPort: "9"}]`)}, nil},
		{"empty", []string{service(`ports: [{port: 80, targetPort: ""}]`)}, nil},
		{"none", []string{service("ports: [{port: 80, name: http}]")}, nil},
		{"headless", []string{service("clusterIP: None, ports: [{port: 80, targetPort: http}]")}, nil},
		{"one of two declarations is headless", []string{named, service("clusterIP: None")}, nil},
		{"the first of two declarations is headless", []string{service("clusterIP: None"), named}, nil},
		// What it owns is not among the pods that it selects.
		{"Service that owns an object", []string{named, slice}, []check.Finding{targetFinding("one", "http")}},
		{"another object that selects the pod", []string{monitor}, nil},
		{"cluster IP", []string{service("clusterIP: 10.0.0.1, ports: [{port: 80, targetPort: http}]")},
			[]check.Finding{targetFinding("one", "http")}},
		{"ExternalName", []string{service("type: ExternalName, ports: [{port: 80, targetPort: http}]")}, nil},
		{"one of two declarations is ExternalName", []string{named, service("type: ExternalName")}, nil},
		{"ports cannot be read", []string{service("ports: [{port: x, targetPort: http}]")}, nil},
		{"one of two declarations cannot be read", []string{named, service("ports: x")}, nil},
		{"two names, and one twice", []string{service(
			"ports: [{port: 3, targetPort: web}, {port: 2, targetPort: b}, {port: 1, targetPort: a}, {port: 4, targetPort: b}]")},
			[]check.Finding{targetFinding("one", "a"), targetFinding("one", "b")}},
		{"Knative Service", []string{strings.Replace(named, "apiVersion: v1", "apiVersion: serving.knative.dev/v1", 1)}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append(tt.manifests, pod)...), check.Options{})

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

func TestRun_TargetPortsOfWorkloads(t *testing.T) {
	const template = "template: {metadata: {labels: {app: web}}, spec: {containers: [{ports: [{name: web}]}]}}"
	tests := []struct{ name, manifest, to string }{
		{"Deployment", inShop("apps/v1", "Deployment", "{"+template+"}"), "shop/Deployment/in"},
		{"CronJob", inShop("batch/v1", "CronJob", "{jobTemplate: {spec: {"+template+"}}}"), "shop/CronJob/in"},
		{"custom workload", inShop("apps.kruise.io/v1alpha1", "CloneSet", "{"+template+"}"), "shop/CloneSet.apps.kruise.io/in"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lacks := portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}")
			has := portService("{selector: {app: web}, ports: [{port: 80, targetPort: web}]}")

			report := check.Run(build(t, lacks, tt.manifest), check.Options{})

			assertOutcome(t, report, check.Finding{From: "shop/Service/web", To: tt.to, Reason: "selector", Port: "http"}, "")
			assertNothing(t, check.Run(build(t, has, tt.manifest), check.Options{}))
		})
	}
}

// workload is the object shop/name, whose pods the selector app=web selects.
func workload(apiVersion, kind, name, pod string) string {
	spec := "{template: {metadata: {labels: {app: web}}, spec: " + pod + "}}"
	if kind == "CronJob" {
		spec = "{jobTemplate: {spec: " + spec + "}}"
	}
	return "apiVersion: " + apiVersion + "\nkind: " + kind +
		"\nmetadata: {name: " + name + ", namespace: shop}\nspec: " + spec
}

// Each source lacks the name that the targetPort gives.
func TestRun_TargetPortsBlame(t *testing.T) {
	const none = "{containers: [{name: c}]}"
	ports, metrics := listening("web"), listening("metrics")
	deployment := func(name, pod string) string { return workload("apps/v1", "Deployment", name, pod) }
	job := func(name, pod string) string { return workload("batch/v1", "Job", name, pod) }
	cronJob := func(pod string) string { return workload("batch/v1", "CronJob", "nightly", pod) }
	cloneSet := func(pod string) string { return workload("apps.kruise.io/v1alpha1", "CloneSet", "set", pod) }

	tests := []struct {
		name    string
		sources []string
		want    []string
	}{
		{"custom workload without ports", []string{cloneSet(none)}, nil},
		{"custom workload without ports beside others", []string{cloneSet(none), deployment("api", ports)}, nil},
		{"custom workload with ports", []string{cloneSet(ports)}, []string{"CloneSet.apps.kruise.io/set"}},
		{"custom workload with ports before a Deployment without", []string{cloneSet(ports), deployment("api", none)},
			[]string{"CloneSet.apps.kruise.io/set"}},

		{"Deployment without ports", []string{deployment("api", none)}, []string{"Deployment/api"}},
		{"ReplicationController without ports", []string{workload("v1", "ReplicationController", "old", none)},
			[]string{"ReplicationController/old"}},
		{"Deployment with ports before one without", []string{deployment("api", ports), deployment("web", none)},
			[]string{"Deployment/api"}},
		{"Deployment with ports after one without", []string{deployment("api", none), deployment("web", ports)},
			[]string{"Deployment/web"}},
		{"Job without ports beside a Deployment", []string{deployment("api", ports), job("load", none)},
			[]string{"Deployment/api"}},
		{"Deployment without ports before a Job with", []string{deployment("api", none), job("load", metrics)},
			[]string{"Deployment/api"}},
		{"Deployment without ports before a Pod with", []string{deployment("api", none), portPod("one", ports)},
			[]string{"Deployment/api"}},
		{"Deployment with ports before a Job with", []string{deployment("api", ports), job("load", metrics)},
			[]string{"Deployment/api"}},

		{"Job and Pod with ports", []string{job("load", metrics), portPod("one", ports)},
			[]string{"Job/load", "Pod/one"}},
		{"CronJob with ports", []string{cronJob(metrics)}, []string{"CronJob/nightly"}},
		{"Job with ports beside a Pod without", []string{job("load", metrics), portPod("one", none)},
			[]string{"Job/load"}},
		{"Pod without ports", []string{portPod("one", none)}, nil},
		{"Job without ports", []string{job("load", none)}, nil},
		{"CronJob without ports", []string{cronJob(none)}, nil},

		{"a Job has the name", []string{deployment("api", none), job("load", listening("http"))}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}")
			var want []check.Finding
			for _, to := range tt.want {
				want = append(want, check.Finding{From: "shop/Service/web", To: "shop/" + to, Reason: "selector", Port: "http"})
			}

			report := check.Run(build(t, append([]string{service}, tt.sources...)...), check.Options{})

			assertFindings(t, report, want...)
			assertSkips(t, report)
		})
	}
}

// ownedBy is manifest with an owner reference, without the UID that a manifest
// cannot know.
func ownedBy(apiVersion, kind, name, manifest string) string {
	owner := "namespace: shop, ownerReferences: [{apiVersion: " + apiVersion + ", kind: " + kind + ", name: " + name + "}]"
	return strings.Replace(manifest, "namespace: shop", owner, 1)
}

// A source that another source owns is not blamed when the owner can be, but its
// names count.
func TestRun_TargetPortsOfOwnedSources(t *testing.T) {
	const none = "{containers: [{name: c}]}"
	ports := listening("web")
	deployment := workload("apps/v1", "Deployment", "api", none)
	replicaSet := func(pod string) string { return workload("apps/v1", "ReplicaSet", "api-1", pod) }
	owned := ownedBy("apps/v1", "Deployment", "api", replicaSet(ports))
	rollout := func(pod string) string { return workload("argoproj.io/v1alpha1", "Rollout", "api", pod) }
	rolled := ownedBy("argoproj.io/v1alpha1", "Rollout", "api", replicaSet(ports))
	cronJob := workload("batch/v1", "CronJob", "nightly", none)
	run := ownedBy("batch/v1", "CronJob", "nightly", workload("batch/v1", "Job", "nightly-1", ports))

	tests := []struct {
		name    string
		sources []string
		want    []string
	}{
		{"old ReplicaSet with ports", []string{deployment, owned}, []string{"Deployment/api"}},
		{"Pod of the ReplicaSet", []string{deployment, owned,
			ownedBy("apps/v1", "ReplicaSet", "api-1", portPod("api-1-x", ports))}, []string{"Deployment/api"}},
		{"owner that is not selected", []string{owned}, []string{"ReplicaSet/api-1"}},
		{"owner of another name", []string{deployment, ownedBy("apps/v1", "Deployment", "web", replicaSet(ports))},
			[]string{"ReplicaSet/api-1"}},
		{"owner of another kind", []string{deployment, ownedBy("apps/v1", "StatefulSet", "api", replicaSet(ports))},
			[]string{"ReplicaSet/api-1"}},
		{"owned source that has the name", []string{deployment,
			ownedBy("apps/v1", "Deployment", "api", replicaSet(listening("http")))}, nil},
		{"custom owner without ports", []string{rollout(none), rolled}, nil},
		{"custom owner with ports", []string{rollout(ports), rolled}, []string{"Rollout.argoproj.io/api"}},
		// A CronJob without ports is never blamed, so it cannot stand for its Job.
		{"Job of a CronJob without ports", []string{cronJob, run}, []string{"Job/nightly-1"}},
		{"Job of a CronJob with ports", []string{workload("batch/v1", "CronJob", "nightly", ports), run},
			[]string{"CronJob/nightly"}},
		{"Pod of a Job without ports",
			[]string{workload("batch/v1", "Job", "load", none), ownedBy("batch/v1", "Job", "load", portPod("load-x", ports))},
			[]string{"Pod/load-x"}},
		{"Pod of a Pod without ports",
			[]string{portPod("one", none), ownedBy("v1", "Pod", "one", portPod("two", ports))}, []string{"Pod/two"}},
		{"owned Job without ports of a CronJob without", []string{cronJob,
			ownedBy("batch/v1", "CronJob", "nightly", workload("batch/v1", "Job", "nightly-1", none))}, nil},
		{"Job with the name of a CronJob without ports", []string{cronJob,
			ownedBy("batch/v1", "CronJob", "nightly", workload("batch/v1", "Job", "nightly-1", listening("http")))}, nil},
	}
	service := portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}")
	finding := func(to string) check.Finding {
		return check.Finding{From: "shop/Service/web", To: "shop/" + to, Reason: "selector", Port: "http"}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var want []check.Finding
			for _, to := range tt.want {
				want = append(want, finding(to))
			}

			report := check.Run(build(t, append([]string{service}, tt.sources...)...), check.Options{})

			assertFindings(t, report, want...)
			assertSkips(t, report)
		})
	}

	t.Run("a link that is not ownership", func(t *testing.T) {
		rules, err := dependency.LoadRules(strings.NewReader("nameReference: [{kind: Deployment, group: apps, " +
			"fieldSpecs: [{kind: Deployment, group: apps, path: metadata/annotations/after}]}]"))
		require.NoError(t, err)
		after := strings.Replace(deployment, "namespace: shop", "namespace: shop, annotations: {after: web}", 1)
		var objs []*unstructured.Unstructured
		linked := build(t, service, after, workload("apps/v1", "Deployment", "web", ports))
		for _, n := range linked.Nodes {
			objs = append(objs, linked.Objects(n.Ref)...)
		}

		report := check.Run(dependency.Build(objs, dependency.Options{Rules: rules}), check.Options{})

		assertFindings(t, report, finding("Deployment/web"))
	})

	t.Run("an excluded owner keeps the blame", func(t *testing.T) {
		job := workload("batch/v1", "Job", "load", ports)

		report := check.Run(build(t, service, deployment, owned, job),
			check.Options{Excluded: only("shop/Deployment/api")})

		assertOutcome(t, report, finding("Deployment/api"), "excluded")
	})
}

// A workload of a kind that was not read may have the name.
func TestRun_TargetPortsUnreadKinds(t *testing.T) {
	g := build(t, portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}"),
		portPod("one", listening("web")), ingress("{service: {name: web, port: {number: 81}}}"))
	backend := portFinding("shop/Ingress/in", "ingressBackend", "81")
	target := targetFinding("one", "http")

	tests := []struct {
		unread string
		why    string
	}{
		{"Pod", "unread"},
		{"Deployment", "unread"},
		{"StatefulSet", "unread"},
		{"DaemonSet", "unread"},
		{"ReplicaSet", "unread"},
		{"Job", "unread"},
		{"CronJob", "unread"},
		// A cluster read never lists it.
		{"ReplicationController", ""},
		{"ConfigMap", ""},
	}
	for _, tt := range tests {
		t.Run(tt.unread, func(t *testing.T) {
			report := check.Run(g, check.Options{Read: unreadKind(tt.unread), Baseline: []check.Finding{backend, target}})

			why := cmp.Or(tt.why, "baselined")
			assertFindings(t, report)
			assertSkips(t, report, check.Skip{Finding: backend, Why: "baselined"}, check.Skip{Finding: target, Why: why})
			assert.Zero(t, report.Stale)
		})
	}
}

// A Service selects pods of its own namespace only. The graph also guesses those
// elsewhere when one side writes none, and then nothing is said of the Service.
func TestRun_TargetPortsNamespaces(t *testing.T) {
	unwritten := func(manifest string) string { return strings.Replace(manifest, ", namespace: shop", "", 1) }
	service := portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}")
	lacks := portPod("one", listening("web"))
	finding := []check.Finding{targetFinding("one", "http")}
	deployment := func(name string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web}\n" +
			"spec: {template: {metadata: {labels: {app: web}}, spec: " + listening(name) + "}}"
	}
	testPod := portPod("test", "{containers: [{name: t}]}")

	tests := []struct {
		name string
		g    *dependency.Graph
		want []check.Finding
	}{
		{"Service without a namespace", build(t, unwritten(service), lacks), nil},
		{"Service that gets the namespace of the pod", buildIn(t, "shop", unwritten(service), lacks), finding},
		{"pod without a namespace", build(t, service, unwritten(lacks)), nil},
		{"neither writes one", build(t, unwritten(service), unwritten(lacks)),
			[]check.Finding{{From: "default/Service/web", To: "default/Pod/one", Reason: "selector", Port: "http"}}},
		{"a guessed pod is not blamed", build(t, service, lacks, unwritten(portPod("two", listening("web")))), nil},
		{"a guessed pod may have the name", build(t, service, lacks, unwritten(portPod("two", listening("http")))), nil},
		{"a guessed Deployment has the name", build(t, service, deployment("http"), testPod), nil},
		{"the Deployment with the name is in the namespace", buildIn(t, "shop", service, deployment("http"), testPod), nil},
		{"a guessed Deployment lacks the name", build(t, service, deployment("web"), testPod), nil},
		{"the Deployment without the name is in the namespace", buildIn(t, "shop", service, deployment("web"), testPod),
			[]check.Finding{{From: "shop/Service/web", To: "shop/Deployment/web", Reason: "selector", Port: "http"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(tt.g, check.Options{})

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

func TestRun_PortsWithoutTheObjects(t *testing.T) {
	built := build(t, ingress("{service: {name: web, port: {number: 80}}}"),
		portService("{selector: {app: web}, ports: [{port: 81, targetPort: http}]}"), portPod("one", listening("web")))

	assertNothing(t, check.Run(&dependency.Graph{Nodes: built.Nodes, Edges: built.Edges}, check.Options{}))
}

// Port findings follow those about keys and come before those about images, and
// each is there once.
func TestRun_PortsOnceEachAndSorted(t *testing.T) {
	path := func(port string) string { return "{backend: {service: {name: web, port: " + port + "}}}" }
	in := inShop("networking.k8s.io/v1", "Ingress", "{rules: [{http: {paths: ["+
		strings.Join([]string{path("{number: 9}"), path("{name: b}"), path("{number: 10}"), path("{number: 9}")}, ", ")+"]}}]}")
	service := portService("{selector: {app: web}, ports: [{port: 81, targetPort: http}]}")
	pod := portPod("one", "{serviceAccountName: gone, containers: [{name: c, image: a, ports: [{containerPort: 80}], "+
		"env: [{name: E, valueFrom: {secretKeyRef: {name: cfg, key: K}}}]}]}")

	report := check.Run(build(t, service, in, in, pod, object("Secret", "data: {a: eA==}")), check.Options{Images: true})

	assertFindings(t, report,
		check.Finding{From: "shop/Pod/one", To: "shop/ServiceAccount/gone", Reason: "serviceAccount"},
		check.Finding{From: "shop/Pod/one", To: "shop/Secret/cfg", Reason: "env", Key: "K"},
		portFinding("shop/Ingress/in", "ingressBackend", "10"),
		portFinding("shop/Ingress/in", "ingressBackend", "9"),
		portFinding("shop/Ingress/in", "ingressBackend", "b"),
		targetFinding("one", "http"),
		check.Finding{From: "shop/Pod/one", To: "a", Reason: "unpinnedImage"},
	)
}

func TestRun_PortEscapes(t *testing.T) {
	in := ingress("{service: {name: web, port: {number: 80}}}")
	service := portService("{selector: {app: web}, ports: [{port: 81, targetPort: http}]}")
	pod := portPod("one", listening("web"))
	annotate := func(manifest, pattern string) string {
		return strings.Replace(manifest, "namespace: shop}",
			`namespace: shop, annotations: {cartographer/ignore-missing: "`+pattern+`: on purpose"}}`, 1)
	}
	backend := portFinding("shop/Ingress/in", "ingressBackend", "80")
	target := targetFinding("one", "http")
	baseline := []check.Finding{backend, target}

	tests := []struct {
		name            string
		ingress, svc    string
		opts            check.Options
		backend, target string
	}{
		{"excluded source", in, service, check.Options{Excluded: only("shop/Ingress/in")}, "excluded", ""},
		{"excluded Service", in, service, check.Options{Excluded: only("shop/Service/web")}, "excluded", "excluded"},
		{"excluded pod", in, service, check.Options{Excluded: only("shop/Pod/one")}, "", "excluded"},
		{"annotated", annotate(in, "Service/web"), annotate(service, "Pod/one"), check.Options{}, "annotated", "annotated"},
		{"baselined", in, service, check.Options{Baseline: baseline}, "baselined", "baselined"},
		{"unread", in, service, check.Options{Read: unreadKind("Job")}, "", "unread"},
		{"baseline has other ports", in, service, check.Options{Baseline: []check.Finding{
			portFinding("shop/Ingress/in", "ingressBackend", "81"), targetFinding("one", "web")}}, "", ""},
		{"excluded before annotated", annotate(in, "Service/web"), service,
			check.Options{Excluded: only("shop/Ingress/in"), Baseline: baseline}, "excluded", "baselined"},
		{"annotated before baselined", annotate(in, "Service/web"), service, check.Options{Baseline: baseline}, "annotated", "baselined"},
		{"excluded before unread", in, service,
			check.Options{Excluded: only("shop/Pod/one"), Read: unreadKind("Job")}, "", "excluded"},
		{"unread before annotated", in, annotate(service, "Pod/one"), check.Options{Read: unreadKind("Job")}, "", "unread"},
		{"assume-exists says nothing of a port", in, service,
			check.Options{AssumeExists: patterns(t, "*", "Service/web", "Pod/one")}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.ingress, tt.svc, pod), tt.opts)

			findings, skips := []check.Finding{}, []check.Skip{}
			for _, x := range []struct {
				f   check.Finding
				why string
			}{{backend, tt.backend}, {target, tt.target}} {
				if x.why == "" {
					findings = append(findings, x.f)
					continue
				}
				skips = append(skips, check.Skip{Finding: x.f, Why: x.why})
			}
			assertFindings(t, report, findings...)
			assertSkips(t, report, skips...)
		})
	}
}

// The name of an excluded pod source still counts for the others.
func TestRun_PortsOfAnExcludedSource(t *testing.T) {
	service := portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}")

	report := check.Run(build(t, service, portPod("one", listening("web")), portPod("two", listening("http"))),
		check.Options{Excluded: only("shop/Pod/two")})

	assertNothing(t, report)
}

func TestRun_PortBaseline(t *testing.T) {
	g := build(t, ingress("{service: {name: web, port: {number: 80}}}"), portService("{ports: [{port: 81}]}"))
	before := check.Run(g, check.Options{})
	known, err := check.ReadBaseline(strings.NewReader(before.JSON()))
	require.NoError(t, err)

	after := check.Run(g, check.Options{Baseline: known})

	assertSkips(t, after, check.Skip{Finding: portFinding("shop/Ingress/in", "ingressBackend", "80"), Why: "baselined"})
	assert.Zero(t, after.Stale)
	assert.Equal(t, 1, check.Run(build(t, portService("{}")), check.Options{Baseline: known}).Stale)

	// An entry about the whole Service does not stand for one about its port.
	whole := check.Finding{From: "shop/Ingress/in", To: "shop/Service/web", Reason: "ingressBackend"}
	report := check.Run(g, check.Options{Baseline: []check.Finding{whole}})
	assertOutcome(t, report, portFinding("shop/Ingress/in", "ingressBackend", "80"), "")
	assert.Equal(t, 1, report.Stale)
}

// A cluster gives numbers as integers, while a file gives them as floats.
func TestRun_PortsAsIntegers(t *testing.T) {
	object := func(apiVersion, kind string, spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": apiVersion, "kind": kind,
			"metadata": map[string]any{"name": "web", "namespace": "shop"}, "spec": spec,
		}}
	}
	backend := func(port map[string]any) map[string]any {
		return map[string]any{"service": map[string]any{"name": "web", "port": port}}
	}
	service := object("v1", "Service", map[string]any{"ports": []any{map[string]any{"port": int64(80), "name": "http"}}})

	tests := []struct {
		name string
		port map[string]any
		want string
	}{
		{"number there", map[string]any{"number": int64(80)}, ""},
		{"number missing", map[string]any{"number": int64(8080)}, "8080"},
		{"number zero without a name", map[string]any{"number": int64(0)}, ""},
		{"name beside the number zero", map[string]any{"name": "web", "number": int64(0)}, "web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := object("networking.k8s.io/v1", "Ingress", map[string]any{"defaultBackend": backend(tt.port)})

			report := check.Run(dependency.Build([]*unstructured.Unstructured{in, service}, dependency.Options{}), check.Options{})

			if tt.want == "" {
				assertNothing(t, report)
				return
			}
			assertOutcome(t, report, portFinding("shop/Ingress/web", "ingressBackend", tt.want), "")
		})
	}
}

// A Service reaches a named port of its own protocol only, and TCP is the
// protocol of either where none is written. An init container that ends is not
// running by then, so only a sidecar's ports count.
func TestRun_TargetPortProtocolAndSidecars(t *testing.T) {
	service := func(ports string) string {
		return portService("{selector: {app: web}, ports: [" + ports + "]}")
	}
	target := func(protocol string) string {
		return service("{port: 53, targetPort: dns" + protocol + "}")
	}
	container := func(ports string) string { return "{containers: [{name: c, ports: [" + ports + "]}]}" }
	dns := func(protocol string) string { return "{containerPort: 53, name: dns" + protocol + "}" }
	init := func(fields string) string {
		return "{containers: [{name: c}], initContainers: [{name: i" + fields + ", ports: [" + dns("") + "]}]}"
	}
	const (
		udp  = ", protocol: UDP"
		tcp  = ", protocol: TCP"
		sctp = ", protocol: SCTP"
	)
	both := dns(tcp) + ", " + dns(udp)
	absent := []check.Finding{targetFinding("web", "dns")}
	noTCP, noUDP, noSCTP := lacking("TCP"), lacking("UDP"), lacking("SCTP")

	tests := []struct {
		name, service, pod string
		want               []check.Finding
	}{
		{"UDP asked, the protocol of the port not written", target(udp), container(dns("")), noUDP},
		{"UDP asked of a TCP port", target(udp), container(dns(tcp)), noUDP},
		{"no protocol asked of a UDP port", target(""), container(dns(udp)), noTCP},
		{"SCTP asked of a UDP port", target(sctp), container(dns(udp)), noSCTP},
		{"UDP asked of a UDP port", target(udp), container(dns(udp)), nil},
		{"SCTP asked of an SCTP port", target(sctp), container(dns(sctp)), nil},
		{"TCP written on the Service only", target(tcp), container(dns("")), nil},
		{"TCP written on the container only", target(""), container(dns(tcp)), nil},
		{"an empty protocol, which is TCP", target(`, protocol: ""`), container(dns(tcp)), nil},
		{"both protocols, UDP asked", target(udp), container(both), nil},
		{"both protocols, TCP asked", target(""), container(both), nil},
		{"the protocol of the container port is not a string", target(udp), container(dns(", protocol: 7")), nil},
		{"the protocol of the Service port is not a string", target(", protocol: 7"), container(dns("")), nil},
		{"the protocol of the container port is a placeholder", target(udp), container(dns(", protocol: \"${P}\"")), nil},
		{"the protocol of the Service port is a placeholder", target(", protocol: \"${P}\""), container(dns(udp)), nil},
		{"a port of another name, the protocol not a string", target(""),
			container("{containerPort: 53, name: other, protocol: 7}"), absent},
		{"an init container", target(""), init(""), absent},
		{"an init container that restarts on failure", target(""), init(", restartPolicy: OnFailure"), absent},
		{"a sidecar", target(""), init(", restartPolicy: Always"), nil},
		{"a sidecar of another protocol", target(udp), init(", restartPolicy: Always"), noUDP},
		{"an init container whose restartPolicy is a placeholder", target(""), init(", restartPolicy: \"${R}\""), nil},
		{"two Service ports of one name, one served",
			service("{name: a, port: 53, targetPort: dns}, {name: b, port: 53, targetPort: dns" + udp + "}"),
			container(dns(tcp)), noUDP},
		{"two Service ports of one name, both served",
			service("{name: a, port: 53, targetPort: dns}, {name: b, port: 53, targetPort: dns" + udp + "}"),
			container(both), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.service, portPod("web", tt.pod)), check.Options{})

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

// lacking is the finding that no pod has the port dns under protocol, though one
// has the name.
func lacking(protocol string) []check.Finding {
	f := targetFinding("web", "dns")
	f.Protocol = protocol
	return []check.Finding{f}
}

// A patch leaves out what it does not change. Kubernetes merges the ports of a
// Service by number, those of a container by number too, and containers by name.
func TestRun_TargetPortsOfAPatchedObject(t *testing.T) {
	service := func(ports string) string {
		return portService("{selector: {app: web}, ports: [" + ports + "]}")
	}
	pod := func(spec string) string { return portPod("web", spec) }
	container := func(name, ports string) string {
		return pod("{containers: [{name: " + name + ", ports: [" + ports + "]}]}")
	}
	sidecar := func(name, fields string) string {
		return pod("{containers: [{name: c}], initContainers: [{name: " + name + fields + "}]}")
	}
	const (
		asked  = "{port: 53, targetPort: dns}"
		asUDP  = "{port: 53, protocol: UDP, targetPort: dns}"
		asTCP  = "{port: 53, protocol: TCP, targetPort: dns}"
		onUDP  = "{containerPort: 53, name: dns, protocol: UDP}"
		onTCP  = "{containerPort: 53, name: dns}"
		ported = ", ports: [" + onTCP + "]"
		always = ", restartPolicy: Always"
		// beside is a TCP port of the name and a UDP port of the same number.
		beside = onTCP + ", {containerPort: 53, name: dns-udp, protocol: UDP}"
	)
	absent := []check.Finding{targetFinding("web", "dns")}

	tests := []struct {
		name      string
		manifests []string
		want      []check.Finding
	}{
		{"a Service patch without the protocol",
			[]string{service(asUDP), service(asked), container("c", onUDP)}, nil},
		{"the patch read first",
			[]string{service(asked), service(asUDP), container("c", onUDP)}, nil},
		{"the base still asks for its protocol",
			[]string{service(asUDP), service(asked), container("c", onTCP)}, lacking("UDP")},
		{"a Service patch that writes only the protocol",
			[]string{service(asked), service("{port: 53, protocol: UDP}"), container("c", onUDP)}, nil},
		{"one declaration with the number twice",
			[]string{service(asUDP + ", " + asked), container("c", onUDP)}, lacking("TCP")},
		{"and a patch without ports",
			[]string{service(asUDP + ", " + asked), portService("{selector: {app: web}}"), container("c", onUDP)},
			lacking("TCP")},
		// A declaration that writes UDP too means TCP where it writes none.
		{"a Service with both declared twice",
			[]string{service(asUDP + ", " + asked), service(asUDP + ", " + asked), container("c", onUDP)},
			lacking("TCP")},
		{"a Service with both declared twice and served",
			[]string{service(asUDP + ", " + asked), service(asUDP + ", " + asked), container("c", beside),
				container("c", beside)},
			lacking("UDP")},
		{"a container with both declared twice",
			[]string{service(asUDP), container("c", beside), container("c", beside)}, lacking("UDP")},
		{"a container with both declared twice, TCP asked",
			[]string{service(asked), container("c", beside), container("c", beside)}, nil},
		{"a Service declared twice, then a patch without the protocol",
			[]string{service(asUDP), service(asUDP), service(asked), container("c", onUDP)}, nil},
		{"a container declared twice, then a patch without the protocol",
			[]string{service(asUDP), container("c", onUDP), container("c", onUDP), container("c", onTCP)}, nil},
		{"another number patched",
			[]string{service(asked), service("{port: 54, protocol: UDP}"), container("c", onUDP)}, lacking("TCP")},
		{"a patch that writes TCP",
			[]string{service(asked), service("{port: 53, protocol: TCP}"), container("c", onUDP)}, lacking("TCP")},
		// Kustomize merges Service ports by port and protocol, so both stay.
		{"a patch of another protocol keeps the TCP port of the base",
			[]string{service(asTCP), service(asUDP), container("c", onUDP)}, lacking("TCP")},
		{"a patch of another protocol asks for its own too",
			[]string{service(asTCP), service(asUDP), container("c", onTCP)}, lacking("UDP")},
		{"a container patch that names the port",
			[]string{service(asUDP), container("c", "{containerPort: 53, protocol: UDP}"), container("c", onTCP)}, nil},
		{"a container patch that writes only the protocol",
			[]string{service(asUDP), container("c", onTCP), container("c", "{containerPort: 53, protocol: UDP}")}, nil},
		{"another container patched",
			[]string{service(asUDP), container("c", onTCP), container("d", "{containerPort: 53, protocol: UDP}")},
			lacking("UDP")},
		{"another container port patched",
			[]string{service(asUDP), container("c", onTCP), container("c", "{containerPort: 54, protocol: UDP}")},
			lacking("UDP")},
		{"a sidecar patch that adds the port",
			[]string{service(asked), sidecar("i", always), sidecar("i", ported)}, nil},
		{"a patch that makes a sidecar of it",
			[]string{service(asked), sidecar("i", ported), sidecar("i", always)}, nil},
		{"another init container is the sidecar",
			[]string{service(asked), sidecar("i", ported), sidecar("j", always)}, absent},
		{"no declaration says it is a sidecar",
			[]string{service(asked), sidecar("i", ported), sidecar("i", "")}, absent},
		{"the sidecar is of another pod",
			[]string{service(asked), sidecar("i", ported),
				portPod("other", "{containers: [{name: c}], initContainers: [{name: i"+always+"}]}")},
			absent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), check.Options{})

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

// Only a finding about a name that a pod has under another protocol says which
// one was asked for, so that the others still match their baseline entries.
func TestRun_TargetPortProtocolInOutputs(t *testing.T) {
	service := portService("{selector: {app: web}, ports: [" +
		"{name: a, port: 53, protocol: UDP, targetPort: dns}, {name: b, port: 53, targetPort: dns}]}")
	named := func(name, protocol string) string {
		return portPod("web", "{containers: [{name: c, ports: [{containerPort: 53, name: "+name+
			", protocol: "+protocol+"}]}]}")
	}

	t.Run("another protocol", func(t *testing.T) {
		report := check.Run(build(t, service, named("dns", "SCTP")), check.Options{})

		assertFindings(t, report, append(lacking("TCP"), lacking("UDP")...)...)
		const udp = "shop/Service/web -> shop/Pod/web (selector): UDP port dns not in input"
		assert.Contains(t, report.Text(), "ERROR "+udp+"\n")
		assert.Contains(t, report.GitHub(), "::"+udp+"\n")
		assert.Contains(t, report.JSON(), "\"port\": \"dns\",\n      \"protocol\": \"UDP\"")

		known, err := check.ReadBaseline(strings.NewReader(report.JSON()))
		require.NoError(t, err)
		again := check.Run(build(t, service, named("dns", "SCTP")), check.Options{Baseline: known})
		assert.Empty(t, again.Findings)
		assert.Zero(t, again.Stale)
	})

	t.Run("no port of the name", func(t *testing.T) {
		report := check.Run(build(t, service, named("other", "SCTP")), check.Options{})

		assertFindings(t, report, targetFinding("web", "dns"))
		assert.Contains(t, report.Text(), "(selector): port dns not in input\n")
		assert.NotContains(t, report.JSON(), "protocol")
	})
}

// A mirror backend asks for a port as any backend does.
func TestRun_MirrorPorts(t *testing.T) {
	service := portService("{ports: [{port: 80}]}")
	mirrored := func(port string) string {
		return "{type: RequestMirror, requestMirror: {backendRef: {name: web, port: " + port + "}}}"
	}
	for _, kind := range []string{"HTTPRoute", "GRPCRoute"} {
		on := map[string]func(string) string{
			"a rule": func(port string) string {
				return inShop("gateway.networking.k8s.io/v1", kind, "{rules: [{filters: ["+mirrored(port)+"]}]}")
			},
			"a backendRef": func(port string) string {
				return route(kind, "{name: web, port: 80, filters: ["+mirrored(port)+"]}")
			},
		}
		for name, manifest := range on {
			t.Run(kind+" on "+name, func(t *testing.T) {
				assertFindings(t, check.Run(build(t, manifest("81"), service), check.Options{}),
					portFinding("shop/"+kind+"/in", "backendRef", "81"))
				assertNothing(t, check.Run(build(t, manifest("80"), service), check.Options{}))
			})
		}
	}
}
