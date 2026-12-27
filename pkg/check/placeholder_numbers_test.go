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

// A Service whose port number is filled in later is still read for its names,
// so that diff does not take what was broken all along for new.
func TestChanges_PlaceholderServiceNumber(t *testing.T) {
	service := func(number, more string) string {
		return portService("{selector: {app: web}, ports: [{port: " + number + more + "}]}")
	}
	const later = `"${P}"`
	asking := func(port string) string { return ingress("{service: {name: web, port: " + port + "}}") }
	byName, byNumber := asking("{name: http}"), asking("{number: 80}")
	scraping := monitorOf("ServiceMonitor", "shop", "{selector: {matchLabels: {app: web}}, endpoints: [{port: http}]}")
	labelled := func(number string) string {
		return "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop, labels: {app: web}}\n" +
			"spec: {ports: [{port: " + number + "}]}"
	}
	pod := portPod("p", listening("metrics"))
	const askLine = "shop/Ingress/in -> shop/Service/web (ingressBackend): "
	const nameLine = askLine + "port http not in input"

	for _, tt := range []struct {
		name          string
		before, after []string
		broken        []string
	}{
		{"a name that never was", []string{byName, service(later, "")}, []string{byName, service("80", "")}, nil},
		{"a targetPort that never was",
			[]string{pod, service(later, ", targetPort: http")},
			[]string{pod, service("80", ", targetPort: http")}, nil},
		{"a name that a monitor never found", []string{scraping, labelled(later)}, []string{scraping, labelled("80")}, nil},
		{"a number that may be the one", []string{byNumber, service(later, "")},
			[]string{byNumber, service(later, ", name: http")}, nil},

		{"a name that the change removes",
			[]string{byName, service(later, ", name: http")}, []string{byName, service(later, "")},
			[]string{nameLine}},
		{"a name that the change removes with the field",
			[]string{byName, service(later, ", name: http")}, []string{byName, service("80", "")},
			[]string{nameLine}},
		{"a number that the change removes", []string{byNumber, service("80", "")},
			[]string{byNumber, service("81", "")},
			[]string{askLine + "port 80 not in input"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broken, _ := changesOf(t, tt.before, tt.after)

			assert.ElementsMatch(t, tt.broken, references(broken))
		})
	}

	t.Run("check does not judge it", func(t *testing.T) {
		report := check.Run(build(t, byName, service(later, "")), check.Options{})

		assert.Empty(t, report.Findings)
	})
}
