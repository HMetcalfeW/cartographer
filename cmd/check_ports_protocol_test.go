package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	// protocolShop has four ports and sections that Kubernetes would not
	// resolve: a UDP targetPort whose container port is TCP, a targetPort that
	// only an init container has, the port of a mirror backend, and a listener
	// of a ListenerSet.
	protocolShop = `
apiVersion: v1
kind: Service
metadata: {name: dns, namespace: shop}
spec:
  selector: {app: dns}
  ports:
    - {name: query, port: 53, protocol: UDP, targetPort: dns}
    - {name: metrics, port: 9, targetPort: metrics}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: dns, namespace: shop}
spec:
  template:
    metadata: {labels: {app: dns}}
    spec:
      initContainers:
        - name: exporter
          ports: [{name: metrics, containerPort: 9}]
      containers:
        - name: dns
          ports: [{name: dns, containerPort: 53}]
---
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata: {name: web, namespace: shop}
spec: {listeners: [{name: http, port: 80, protocol: HTTP}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: web, namespace: shop}
spec:
  parentRefs: [{kind: ListenerSet, name: web, sectionName: https}]
  rules:
    - filters:
        - type: RequestMirror
          requestMirror: {backendRef: {name: dns, port: 81}}
`
)

var (
	protocolFindings = []string{
		"shop/HTTPRoute/web -> shop/Service/dns (backendRef): port 81",
		"shop/Service/dns -> shop/Deployment/dns (selector): port dns",
		"shop/Service/dns -> shop/Deployment/dns (selector): port metrics",
		`shop/HTTPRoute/web -> shop/ListenerSet/web (parentRef): section "https"`,
	}
	mendProtocols = strings.NewReplacer(
		"containerPort: 53}", "containerPort: 53, protocol: UDP}",
		"- name: exporter\n", "- name: exporter\n          restartPolicy: Always\n",
		"port: 81}", "port: 53}",
		"sectionName: https", "sectionName: http",
	)
)

func TestCheckCommand_PortProtocols(t *testing.T) {
	t.Run("text", func(t *testing.T) {
		code, stdout, stderr := run(t, protocolShop, "check")

		assert.Equal(t, exitFound, code, stderr)
		for _, finding := range protocolFindings {
			assert.Contains(t, stdout, "ERROR "+finding+" not in input\n")
		}
		assert.Contains(t, stdout, "\n4 broken references\n")
	})

	t.Run("json", func(t *testing.T) {
		code, stdout, stderr := run(t, protocolShop, "check", "-o", "json")

		assert.Equal(t, exitFound, code, stderr)
		var doc struct{ Findings, Skipped []map[string]any }
		decode(t, stdout, &doc)
		for _, f := range doc.Findings {
			delete(f, "line")
		}
		assertEntries(t, `[
			{"from":"shop/HTTPRoute/web","to":"shop/Service/dns","reason":"backendRef","port":"81"},
			{"from":"shop/Service/dns","to":"shop/Deployment/dns","reason":"selector","port":"dns"},
			{"from":"shop/Service/dns","to":"shop/Deployment/dns","reason":"selector","port":"metrics"},
			{"from":"shop/HTTPRoute/web","to":"shop/ListenerSet/web","reason":"parentRef","section":"https"}
		]`, doc.Findings)
		assert.Empty(t, doc.Skipped)
	})

	t.Run("github", func(t *testing.T) {
		code, stdout, stderr := run(t, protocolShop, "check", "-o", "github")

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, 4, strings.Count(stdout, "::error "))
		for _, finding := range protocolFindings {
			assert.Contains(t, stdout, "::"+finding+" not in input; at stdin:")
		}
	})

	t.Run("as Kubernetes resolves them", func(t *testing.T) {
		code, stdout, stderr := run(t, mendProtocols.Replace(protocolShop), "check")

		assert.Equal(t, exitOK, code, stderr)
		assert.Empty(t, stdout)
	})
}

func TestDiffCommand_PortProtocols(t *testing.T) {
	good := writeTestInput(t, mendProtocols.Replace(protocolShop))
	bad := writeTestInput(t, protocolShop)

	t.Run("text", func(t *testing.T) {
		broken := assertDiff(t, exitFound, "", good, bad)
		fixed := assertDiff(t, exitFound, "", bad, good)

		for _, finding := range protocolFindings {
			assert.Contains(t, broken, "! broken reference "+finding+" not in input\n")
			assert.Contains(t, fixed, "* fixed reference "+finding+" not in input\n")
		}
	})

	t.Run("json", func(t *testing.T) {
		var doc struct{ Broken, Fixed []map[string]any }
		decode(t, assertDiff(t, exitFound, "", good, bad, "-o", "json"), &doc)

		assert.Len(t, doc.Broken, 4)
		assert.Empty(t, doc.Fixed)
	})

	t.Run("markdown", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", good, bad, "-o", "markdown")

		assert.Contains(t, out, "### Broken by this change")
		assert.Contains(t, out, "| `shop/Service/dns -> shop/Deployment/dns (selector)` | `port dns not in input` |\n")
		assert.Contains(t, out, "| `shop/HTTPRoute/web -> shop/ListenerSet/web (parentRef)` | "+
			"`section \"https\" not in input` |\n")
	})
}
