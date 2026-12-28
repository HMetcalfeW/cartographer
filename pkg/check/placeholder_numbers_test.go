package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/check"
)

// portDeployment is the Deployment shop/in, labelled app=web, whose container
// declares the ports and has the further fields.
func portDeployment(ports, more string) string {
	return inShop("apps/v1", "Deployment", "{template: {metadata: {labels: {app: web}}, spec: {containers: "+
		"[{name: c, image: app:1, ports: ["+ports+"]"+more+"}]}}}")
}

func probing(port string) string { return ", livenessProbe: {httpGet: {port: " + port + "}}" }

func targeting(port string) string {
	return portService("{selector: {app: web}, ports: [{port: 80, targetPort: " + port + "}]}")
}

var scrapingHTTP = monitorOf("ServiceMonitor", "shop",
	"{selector: {matchLabels: {app: web}}, endpoints: [{port: http}]}")

const (
	probeLine  = "shop/Deployment/in (livenessProbe): "
	targetLine = "shop/Service/web -> shop/Deployment/in (selector): "
)

// A "${...}" that is written where only a number fits is a number, and a port
// that is asked for by number needs no declaration.
func TestChanges_PlaceholderNumberPort(t *testing.T) {
	const number = `{containerPort: "${PORT}"}`
	plain := "{containerPort: 80}"

	for _, tt := range []struct {
		name          string
		before, after []string
		broken        []string
	}{
		{"a probe comes", []string{portDeployment(number, "")},
			[]string{portDeployment(number, probing(`"${PORT}"`))}, nil},
		{"a probe comes as the field goes", []string{portDeployment(number, "")},
			[]string{portDeployment(plain, probing(`"${PORT}"`))}, nil},
		{"a Service comes", []string{portDeployment(number, "")},
			[]string{portDeployment(number, ""), targeting(`"${PORT}"`)}, nil},
		{"a Service comes as the field goes", []string{portDeployment(number, "")},
			[]string{portDeployment(plain, ""), targeting(`"${PORT}"`)}, nil},
		{"the field comes with the Service", []string{portDeployment(plain, `, env: [{name: A, value: "${PORT}"}]`)},
			[]string{portDeployment(number, ""), targeting(`"${PORT}"`)}, nil},
		{"a number made of text and a placeholder", []string{portDeployment(`{containerPort: "80${N}"}`, "")},
			[]string{portDeployment(`{containerPort: "80${N}"}`, probing(`"80${N}"`))}, nil},
		{"digits around a number", []string{portDeployment(number, `, env: [{name: A, value: "1${PORT}"}]`)},
			[]string{portDeployment(number, probing(`"1${PORT}"`))}, nil},

		{"text around a number makes a name",
			[]string{portDeployment(number, `, env: [{name: A, value: "http-${PORT}"}]`)},
			[]string{portDeployment(number, probing(`"http-${PORT}"`))},
			[]string{probeLine + `port "http-${PORT}" not in its container`}},
		{"another placeholder is no number", []string{portDeployment(number, `, env: [{name: A, value: "${NAME}"}]`)},
			[]string{portDeployment(number, probing(`"${NAME}"`))},
			[]string{probeLine + `port "${NAME}" not in its container`}},
		{"a name that the change removes",
			[]string{portDeployment(`{containerPort: 80, name: "${N}"}`, probing(`"${N}"`))},
			[]string{portDeployment(plain, probing(`"${N}"`))},
			[]string{probeLine + `port "${N}" not in its container`}},
		{"a targetPort name that the change removes",
			[]string{portDeployment(`{containerPort: 80, name: "${N}"}`, ""), targeting(`"${N}"`)},
			[]string{portDeployment(plain, ""), targeting(`"${N}"`)},
			[]string{targetLine + "port ${N} not in input"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := changesOf(t, tt.before, tt.after)

			assert.ElementsMatch(t, tt.broken, references(broken))
			assert.Empty(t, fixed)
		})
	}
}

// Each place where only a number fits tells that what is written there is one.
func TestChanges_PlaceholderNumberFields(t *testing.T) {
	const p = `"${P}"`
	object := func(apiVersion, kind, spec string) string {
		return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: other, namespace: shop}\n%s", apiVersion, kind, spec)
	}
	webhooks := "webhooks: [{name: a.b.c, clientConfig: {service: {name: api, namespace: shop, port: " + p + "}}}]"
	gatewayAPI := "gateway.networking.k8s.io/v1"
	asks := portDeployment("{containerPort: 80}", probing(p))
	line := []string{probeLine + `port "${P}" not in its container`}

	for _, tt := range []struct {
		name, field string
		number      bool
	}{
		{"containerPort", portDeployment(`{containerPort: "${P}"}`, ""), true},
		{"hostPort", portDeployment(`{containerPort: 80, hostPort: "${P}"}`, ""), true},
		{"the port of a gRPC probe", portDeployment("{containerPort: 80}", ", readinessProbe: {grpc: {port: "+p+"}}"),
			true},
		{"a Service port", object("v1", "Service", "spec: {ports: [{port: "+p+"}]}"), true},
		{"a nodePort", object("v1", "Service", "spec: {ports: [{port: 80, nodePort: "+p+"}]}"), true},
		{"the port of an Ingress backend", ingress("{service: {name: api, port: {number: " + p + "}}}"), true},
		{"the port of a default backend", inShop("networking.k8s.io/v1", "Ingress",
			"{defaultBackend: {service: {name: api, port: {number: "+p+"}}}}"), true},
		{"a backendRef", object(gatewayAPI, "HTTPRoute", "spec: {rules: [{backendRefs: [{name: api, port: "+p+"}]}]}"),
			true},
		{"a mirror", object(gatewayAPI, "HTTPRoute", "spec: {rules: [{filters: [{type: RequestMirror, "+
			"requestMirror: {backendRef: {name: api, port: "+p+"}}}]}]}"), true},
		{"a parentRef", object(gatewayAPI, "HTTPRoute", "spec: {parentRefs: [{name: gw, port: "+p+"}]}"), true},
		{"a listener", object(gatewayAPI, "Gateway", "spec: {listeners: [{name: a, port: "+p+"}]}"), true},
		{"a webhook", object("admissionregistration.k8s.io/v1", "ValidatingWebhookConfiguration", webhooks), true},
		{"a mutating webhook", object("admissionregistration.k8s.io/v1", "MutatingWebhookConfiguration", webhooks),
			true},
		{"an APIService", object("apiregistration.k8s.io/v1", "APIService",
			"spec: {service: {name: api, namespace: shop, port: "+p+"}}"), true},
		{"a conversion webhook", object("apiextensions.k8s.io/v1", "CustomResourceDefinition",
			"spec: {conversion: {webhook: {clientConfig: {service: {name: api, namespace: shop, port: "+p+"}}}}}"),
			true},
		{"the end of a port range", object("networking.k8s.io/v1", "NetworkPolicy",
			"spec: {podSelector: {}, ingress: [{ports: [{port: 80, endPort: "+p+"}]}]}"), true},
		{"a portNumber of a monitor", object("monitoring.coreos.com/v1", "PodMonitor",
			"spec: {podMetricsEndpoints: [{portNumber: "+p+"}]}"), true},

		{"an env value", portDeployment("{containerPort: 80}", ", env: [{name: A, value: "+p+"}]"), false},
		{"a port of a custom resource", object("example.com/v1", "Service", "spec: {ports: [{port: "+p+"}]}"), false},
		{"a port of a NetworkPolicy, which may be a name", object("networking.k8s.io/v1", "NetworkPolicy",
			"spec: {podSelector: {}, ingress: [{ports: [{port: "+p+"}]}]}"), false},
		{"a port name", object("v1", "Service", "spec: {ports: [{port: 80, name: "+p+"}]}"), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := changesOf(t, []string{tt.field}, []string{asks})

			if tt.number {
				assert.Empty(t, references(broken))
			} else {
				assert.Subset(t, references(broken), line)
			}
			// What the object asked for goes with it, under no port that was never judged.
			assert.NotContains(t, strings.Join(references(fixed), "\n"), "${P}")
		})
	}
}

// A field that only takes a name is not helped by one that only takes a number:
// the number names no port.
func TestChanges_PlaceholderNumberAsName(t *testing.T) {
	number := portDeployment(`{containerPort: "${P}", name: http}`, "")
	named := portService("{selector: {app: web}, ports: [{port: 80, name: web}]}")

	broken, _ := changesOf(t, []string{number, named},
		[]string{number, named, ingress(`{service: {name: web, port: {name: "${P}"}}}`)})

	assert.Equal(t, []string{"shop/Ingress/in -> shop/Service/web (ingressBackend): port ${P} not in input"},
		references(broken))
}

// A Service whose port number is filled in later is read for its names, and
// what asks it for a number that it may be is skipped.
func TestRun_PlaceholderServiceNumber(t *testing.T) {
	const later = `"${P}"`
	service := func(ports string) string { return portService("{selector: {app: web}, ports: [" + ports + "]}") }
	asking := func(port string) string { return ingress("{service: {name: web, port: " + port + "}}") }
	byName, byNumber := asking("{name: http}"), asking("{number: 80}")
	pod := portPod("p", listening("metrics"))
	name := check.Finding{From: "shop/Ingress/in", To: "shop/Service/web", Reason: "ingressBackend", Port: "http"}
	number := name
	number.Port = "80"
	target := check.Finding{From: "shop/Service/web", To: "shop/Pod/p", Reason: "selector", Port: "http"}
	scraped := check.Finding{
		From: "shop/ServiceMonitor.monitoring.coreos.com/m", To: "shop/Service/web", Reason: "selector", Port: "http",
	}
	routed := check.Finding{
		From: "shop/HTTPRoute/in", To: "shop/Service/web", Reason: "backendRef", Port: "80",
	}
	backendRef := route("HTTPRoute", "{name: web, port: 80}")

	for _, tt := range []struct {
		name   string
		inputs []string
		want   *check.Finding
		why    string
	}{
		{"a name that it lacks", []string{byName, service("{port: " + later + ", name: metrics}")}, &name, ""},
		{"a name that it has", []string{byName, service("{port: " + later + ", name: http}")}, nil, ""},
		{"a targetPort that no pod has",
			[]string{pod, service("{port: " + later + ", targetPort: http}")}, &target, ""},
		{"a targetPort that a pod has",
			[]string{pod, service("{port: " + later + ", targetPort: metrics}")}, nil, ""},
		{"a name that a monitor does not find",
			[]string{scrapingHTTP, webService("{port: " + later + "}")}, &scraped, ""},
		{"a name that a monitor finds",
			[]string{scrapingHTTP, webService("{port: " + later + ", name: http}")}, nil, ""},
		{"a number", []string{byNumber, service("{port: " + later + "}")}, &number, "placeholder"},
		{"a number that a route asks for", []string{backendRef, service("{port: " + later + "}")},
			&routed, "placeholder"},
		{"a number that another port writes",
			[]string{byNumber, service("{port: " + later + ", name: a}, {port: 80, name: b}")}, nil, ""},
		{"a number that no placeholder stands for", []string{byNumber, service("{port: 81}")}, &number, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.inputs...), check.Options{})

			if tt.want == nil {
				assertFindings(t, report)
				assertSkips(t, report)
				return
			}
			assertOutcome(t, report, *tt.want, tt.why)
		})
	}
}

// What a Service with a port number that is filled in later lacked all along is
// not new, and a number that it may be is neither broken nor fixed.
func TestChanges_PlaceholderServiceNumber(t *testing.T) {
	service := func(number, more string) string {
		return portService("{selector: {app: web}, ports: [{port: " + number + more + "}]}")
	}
	const later = `"${P}"`
	asking := func(port string) string { return ingress("{service: {name: web, port: " + port + "}}") }
	byName, byNumber := asking("{name: http}"), asking("{number: 80}")
	pod := portPod("p", listening("metrics"))
	const askLine = "shop/Ingress/in -> shop/Service/web (ingressBackend): "
	nameLine := []string{askLine + "port http not in input"}
	numberLine := []string{askLine + "port 80 not in input"}

	for _, tt := range []struct {
		name          string
		before, after []string
		broken, fixed []string
	}{
		{name: "a name that never was",
			before: []string{byName, service(later, "")}, after: []string{byName, service("80", "")}},
		{name: "a targetPort that never was",
			before: []string{pod, service(later, ", targetPort: http")},
			after:  []string{pod, service("80", ", targetPort: http")}},
		{name: "a name that a monitor never found",
			before: []string{scrapingHTTP, webService("{port: " + later + "}")},
			after:  []string{scrapingHTTP, webService("{port: 80}")}},
		{name: "a number that may be the one", before: []string{byNumber, service(later, "")},
			after: []string{byNumber, service(later, ", name: http")}},
		{name: "a number that is now filled in later",
			before: []string{byNumber, service("81", "")}, after: []string{byNumber, service(later, "")}},
		{name: "the number that was there is now filled in later",
			before: []string{byNumber, service("80", "")}, after: []string{byNumber, service(later, "")}},

		{name: "a name that the change removes",
			before: []string{byName, service(later, ", name: http")},
			after:  []string{byName, service(later, "")}, broken: nameLine},
		{name: "a name that the change removes with the field",
			before: []string{byName, service(later, ", name: http")},
			after:  []string{byName, service("80", "")}, broken: nameLine},
		{name: "a number that the change removes",
			before: []string{byNumber, service("80", "")},
			after:  []string{byNumber, service("81", "")}, broken: numberLine},
		{name: "another number written over the placeholder",
			before: []string{byNumber, service(later, "")},
			after:  []string{byNumber, service("81", "")}, broken: numberLine},
		{name: "a number that the change adds",
			before: []string{byNumber, service("81", "")},
			after:  []string{byNumber, service("80", "")}, fixed: numberLine},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := changesOf(t, tt.before, tt.after)

			assert.ElementsMatch(t, tt.broken, references(broken))
			assert.ElementsMatch(t, tt.fixed, references(fixed))
		})
	}
}

// webService is the Service shop/web, labelled app=web, with the one port.
func webService(port string) string {
	return "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop, labels: {app: web}}\n" +
		"spec: {ports: [" + port + "]}"
}

// Port numbers with different texts are different ports, so the protocol of one
// says nothing of another.
func TestRun_PlaceholderServiceNumbersDiffer(t *testing.T) {
	pod := func(dns string) string {
		return portPod("p", "{containers: [{name: c, ports: [{containerPort: 80, name: http, protocol: UDP}, "+
			"{containerPort: 53, name: dns, protocol: "+dns+"}]}]}")
	}
	service := func(ports string) string { return portService("{selector: {app: web}, ports: [" + ports + "]}") }
	lacking := func(name, protocol string) check.Finding {
		return check.Finding{From: "shop/Service/web", To: "shop/Pod/p", Reason: "selector", Port: name,
			Protocol: protocol}
	}
	for _, numbers := range []struct{ name, first, second string }{
		{"filled in later", `"${A}"`, `"${B}"`},
		{"written", "80", "53"},
	} {
		base := service("{port: " + numbers.first + ", targetPort: http}, " +
			"{port: " + numbers.second + ", targetPort: dns, protocol: UDP}")
		for _, tt := range []struct {
			name, patch, dns string
			want             []check.Finding
		}{
			{"another port", "{port: " + numbers.first + ", targetPort: dns}", "UDP",
				[]check.Finding{lacking("dns", "TCP"), lacking("http", "TCP")}},
			{"another port whose protocol the pod has", "{port: " + numbers.first + ", targetPort: dns}", "TCP",
				[]check.Finding{lacking("dns", "UDP"), lacking("http", "TCP")}},
			// The patch may leave out the protocol of the port that it changes.
			{"the same port", "{port: " + numbers.second + ", targetPort: dns}", "UDP",
				[]check.Finding{lacking("http", "TCP")}},
		} {
			t.Run(numbers.name+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, base, service(tt.patch), pod(tt.dns)), check.Options{})

				assertFindings(t, report, tt.want...)
				assertSkips(t, report)
			})
		}

		t.Run(numbers.name+" a break", func(t *testing.T) {
			patch := service("{port: " + numbers.first + ", targetPort: dns}")

			broken, fixed := changesOf(t, []string{base, patch, pod("TCP")}, []string{base, patch, pod("UDP")})

			const from = "shop/Service/web -> shop/Pod/p (selector): "
			assert.Equal(t, []string{from + "TCP port dns not in input"}, references(broken))
			assert.Equal(t, []string{from + "UDP port dns not in input"}, references(fixed))
		})
	}
}

// Container port numbers with different texts are different ports too.
func TestRun_PlaceholderContainerNumbersDiffer(t *testing.T) {
	spec := "{selector: {app: web}, ports: [{port: 80, targetPort: http, protocol: UDP}]}"
	pod := func(port string) string { return portPod("p", "{containers: [{name: c, ports: ["+port+"]}]}") }
	f := check.Finding{From: "shop/Service/web", To: "shop/Pod/p", Reason: "selector", Port: "http", Protocol: "UDP"}

	for _, tt := range []struct {
		name, first, second string
		missing             bool
	}{
		{"filled in later", `"${B}"`, `"${A}"`, true},
		{"written", "53", "80", true},
		// A patch may leave out the protocol of the port that it changes.
		{"the same port", `"${A}"`, `"${A}"`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := pod("{containerPort: " + tt.first + ", name: dns, protocol: UDP}")
			patch := pod("{containerPort: " + tt.second + ", name: http}")

			report := check.Run(build(t, portService(spec), base, patch), check.Options{})

			assertSkips(t, report)
			if tt.missing {
				assertFindings(t, report, f)
				return
			}
			assertFindings(t, report)
		})
	}
}

// A port that is asked for by a number that is filled in later may be any number
// of the Service, so it is skipped unless the Service writes the same text.
func TestRun_PlaceholderAskedNumber(t *testing.T) {
	const later = `"${PORT}"`
	service := func(number string) string { return portService("{ports: [{name: http, port: " + number + "}]}") }
	hooked := func(port string) string { return "{namespace: shop, name: web, port: " + port + "}" }

	for _, asker := range []struct {
		name, from, reason string
		asks               func(port string) string
	}{
		{"an Ingress", "shop/Ingress/in", "ingressBackend",
			func(port string) string { return ingress("{service: {name: web, port: {number: " + port + "}}}") }},
		{"a route", "shop/HTTPRoute/in", "backendRef",
			func(port string) string { return route("HTTPRoute", "{name: web, port: "+port+"}") }},
		{"a webhook", "ValidatingWebhookConfiguration/in", "webhookService",
			func(port string) string { return webhooks("ValidatingWebhookConfiguration", hooked(port)) }},
		{"an APIService", "APIService/in", "apiService",
			func(port string) string { return apiService(hooked(port)) }},
	} {
		asked := portFinding(asker.from, asker.reason, "${PORT}")
		number := portFinding(asker.from, asker.reason, "81")
		for _, tt := range []struct {
			name, port, service string
			want                *check.Finding
			why                 string
		}{
			{"a number that is not written", later, "80", &asked, "placeholder"},
			{"a number that another text stands for", later, `"${OTHER}"`, &asked, "placeholder"},
			{"a number that the Service writes alike", later, later, nil, ""},
			{"a plain number that it lacks", "81", "80", &number, ""},
		} {
			t.Run(asker.name+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, asker.asks(tt.port), service(tt.service)), check.Options{})

				if tt.want == nil {
					assertFindings(t, report)
					assertSkips(t, report)
					return
				}
				assertOutcome(t, report, *tt.want, tt.why)
			})
		}
		t.Run(asker.name+" in a complete input", func(t *testing.T) {
			g := build(t, asker.asks(later), service("80"))

			assertOutcome(t, check.Run(g, check.Options{Complete: true}), asked, "")
		})
	}
}

// Which number is asked for cannot be told, so diff lists it neither as broken
// nor as fixed.
func TestChanges_PlaceholderAskedNumber(t *testing.T) {
	const later = `"${PORT}"`
	service := func(number string) string { return portService("{ports: [{name: http, port: " + number + "}]}") }
	asks := ingress("{service: {name: web, port: {number: " + later + "}}}")
	routed := route("HTTPRoute", "{name: web, port: "+later+"}")
	writes := portDeployment("{containerPort: 80}", ", env: [{name: A, value: "+later+"}]")

	for _, tt := range []struct {
		name          string
		before, after []string
	}{
		{"the Ingress comes", []string{writes, service("80")}, []string{writes, service("80"), asks}},
		{"the route comes", []string{writes, service("80")}, []string{writes, service("80"), routed}},
		{"the number that it asks for goes", []string{asks, service(later)}, []string{asks, service("81")}},
		{"the number that it asks for comes", []string{asks, service("81")}, []string{asks, service(later)}},
		{"the Ingress goes", []string{asks, service("80")}, []string{service("80")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := changesOf(t, tt.before, tt.after)

			assert.Empty(t, references(broken))
			assert.Empty(t, references(fixed))
		})
	}
}

// Filling in may make a Service headless, whose targetPorts are ignored, or an
// ExternalName one, whose ports are.
func TestRun_PlaceholderServiceKind(t *testing.T) {
	service := func(more string) string {
		return portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]" + more + "}")
	}
	pod := portPod("p", listening("metrics"))
	asks := ingress("{service: {name: web, port: {number: 81}}}")
	target := targetFinding("p", "http")
	backend := portFinding("shop/Ingress/in", "ingressBackend", "81")

	for _, tt := range []struct {
		name, more   string
		target, port string
	}{
		{"a filled in clusterIP", `, clusterIP: "${IP}"`, "placeholder", ""},
		{"a plain clusterIP", ", clusterIP: 10.0.0.1", "", ""},
		{"a clusterIP that cannot be None", `, clusterIP: "10.0.0.${N}"`, "", ""},
		{"a filled in type", `, type: "${TYPE}"`, "placeholder", "placeholder"},
		{"a plain type", ", type: ClusterIP", "", ""},
		{"a type that cannot be ExternalName", `, type: "Node${KIND}"`, "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, service(tt.more), pod), check.Options{})
			assertOutcome(t, report, target, tt.target)

			report = check.Run(build(t, portService("{ports: [{port: 80}]"+tt.more+"}"), asks), check.Options{})
			assertOutcome(t, report, backend, tt.port)
		})
	}

	t.Run("a finding that was skipped as unsure is not fixed", func(t *testing.T) {
		_, fixed := changesOf(t, []string{service(`, type: "${TYPE}"`), pod},
			[]string{service(""), portPod("p", listening("http"))})

		assert.Empty(t, references(fixed))
	})
}
