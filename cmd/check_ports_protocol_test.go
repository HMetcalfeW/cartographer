package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
		"shop/Service/dns -> shop/Deployment/dns (selector): UDP port dns",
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
			{"from":"shop/Service/dns","to":"shop/Deployment/dns","reason":"selector","port":"dns","protocol":"UDP"},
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
		assert.Contains(t, out, "| `shop/Service/dns -> shop/Deployment/dns (selector)` | `UDP port dns not in input` |\n")
		assert.Contains(t, out, "| `shop/HTTPRoute/web -> shop/ListenerSet/web (parentRef)` | "+
			"`section \"https\" not in input` |\n")
	})
}

// A port that had the name under another protocol and now does not have it at
// all, or the other way round, is neither newly broken nor fixed. Nor is one
// fixed because the selector no longer leads to the pods.
func TestDiffCommand_PortProtocolStillBroken(t *testing.T) {
	mismatched := writeTestInput(t, protocolShop)
	absent := writeTestInput(t, strings.Replace(protocolShop, "name: dns, containerPort", "name: other, containerPort", 1))
	const port = "port dns not in input"

	t.Run("mismatched then absent", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", mismatched, absent)

		assert.NotContains(t, out, "broken reference")
		assert.NotContains(t, out, "fixed reference")
	})

	t.Run("absent then mismatched", func(t *testing.T) {
		assert.NotContains(t, assertDiff(t, exitFound, "", absent, mismatched), port)
	})

	t.Run("no longer selected", func(t *testing.T) {
		moved := writeTestInput(t, strings.Replace(protocolShop, "labels: {app: dns}", "labels: {app: other}", 1))

		assert.NotContains(t, assertDiff(t, exitFound, "", mismatched, moved), "fixed reference")
	})
}

// bothProtocols asks for the port name dns under TCP and under UDP. containers
// are those of the pods that the Service selects.
func bothProtocols(containers string) string {
	return `
apiVersion: v1
kind: Service
metadata: {name: dns, namespace: shop}
spec:
  selector: {app: dns}
  ports:
    - {name: tcp, port: 53, targetPort: dns}
    - {name: udp, port: 53, protocol: UDP, targetPort: dns}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: dns, namespace: shop}
spec:
  template:
    metadata: {labels: {app: dns}}
    spec:
      containers:
        - name: dns
          ports: [` + containers + `]
`
}

// A port that was broken under one protocol only does not hide that it now is
// under the other.
func TestDiffCommand_PortProtocolsOfOneName(t *testing.T) {
	const (
		reference = "shop/Service/dns -> shop/Deployment/dns (selector)"
		whole     = "port dns not in input"
		tcp       = "TCP port dns not in input"
		udp       = "UDP port dns not in input"
	)
	var (
		tcpOnly = writeTestInput(t, bothProtocols("{name: dns, containerPort: 53}"))
		udpOnly = writeTestInput(t, bothProtocols("{name: dns, containerPort: 53, protocol: UDP}"))
		neither = writeTestInput(t, bothProtocols("{name: dns, containerPort: 53, protocol: SCTP}"))
		renamed = writeTestInput(t, bothProtocols("{name: other, containerPort: 53}"))
	)

	tests := []struct {
		name, before, after string
		broken, fixed       []string
	}{
		{"UDP broken, then the name goes", tcpOnly, renamed, []string{whole}, nil},
		{"the name comes back for TCP", renamed, tcpOnly, nil, []string{whole}},
		{"TCP broken, then the name goes", udpOnly, renamed, []string{whole}, nil},
		{"the name comes back for UDP", renamed, udpOnly, nil, []string{whole}},
		{"TCP to UDP", tcpOnly, udpOnly, []string{tcp}, []string{udp}},
		{"UDP to TCP", udpOnly, tcpOnly, []string{udp}, []string{tcp}},
		{"both broken, then the name goes", neither, renamed, nil, nil},
		{"the name comes back for neither", renamed, neither, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("text", func(t *testing.T) {
				out := assertDiff(t, exitFound, "", tt.before, tt.after)

				assert.Equal(t, len(tt.broken), strings.Count(out, "! broken reference "))
				assert.Equal(t, len(tt.fixed), strings.Count(out, "* fixed reference "))
				for _, problem := range tt.broken {
					assert.Contains(t, out, "! broken reference "+reference+": "+problem+"\n")
				}
				for _, problem := range tt.fixed {
					assert.Contains(t, out, "* fixed reference "+reference+": "+problem+"\n")
				}
			})

			t.Run("json", func(t *testing.T) {
				var doc struct {
					Broken, Fixed []struct{ Port, Protocol string }
				}
				decode(t, assertDiff(t, exitFound, "", tt.before, tt.after, "-o", "json"), &doc)
				problems := func(entries []struct{ Port, Protocol string }) []string {
					var out []string
					for _, e := range entries {
						out = append(out, strings.TrimPrefix(e.Protocol+" port "+e.Port+" not in input", " "))
					}
					return out
				}

				assert.Equal(t, tt.broken, problems(doc.Broken))
				assert.Equal(t, tt.fixed, problems(doc.Fixed))
			})

			t.Run("markdown", func(t *testing.T) {
				out := assertDiff(t, exitFound, "", tt.before, tt.after, "-o", "markdown")

				assert.Equal(t, len(tt.broken), strings.Count(out, "| `"+reference+"` |"))
				for _, problem := range tt.broken {
					assert.Contains(t, out, "| `"+reference+"` | `"+problem+"` |\n")
				}
				if len(tt.fixed) == 0 {
					assert.NotContains(t, out, "Fixes ")
					return
				}
				assert.Contains(t, out, "Fixes 1 broken reference\n")
			})
		})
	}
}

// A name that was missing altogether says nothing of a protocol that the Service
// did not ask for, or no longer asks for.
func TestDiffCommand_PortProtocolNotAsked(t *testing.T) {
	const (
		reference = "shop/Service/dns -> shop/Deployment/dns (selector): "
		whole     = "port dns not in input"
		udp       = "UDP port dns not in input"
		udpPort   = "    - {name: udp, port: 53, protocol: UDP, targetPort: dns}\n"
		onTCP     = "{name: dns, containerPort: 53}"
		absent    = "{name: other, containerPort: 53}"
	)
	tcpService := func(container string) string {
		return writeTestInput(t, strings.Replace(bothProtocols(container), udpPort, "", 1))
	}
	var (
		tcpAbsent  = tcpService(absent)
		tcpServed  = tcpService(onTCP)
		bothOnTCP  = writeTestInput(t, bothProtocols(onTCP))
		bothAbsent = writeTestInput(t, bothProtocols(absent))
	)

	tests := []struct {
		name, before, after string
		broken, fixed       []string
	}{
		{"UDP is new as the name comes back for TCP", tcpAbsent, bothOnTCP, []string{udp}, []string{whole}},
		{"UDP goes as the name does", bothOnTCP, tcpAbsent, []string{whole}, []string{udp}},
		{"UDP is new and the name stays missing", tcpAbsent, bothAbsent, nil, nil},
		{"the name comes back for the only protocol", tcpAbsent, tcpServed, nil, []string{whole}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("text", func(t *testing.T) {
				out := assertDiff(t, exitFound, "", tt.before, tt.after)

				assert.Equal(t, len(tt.broken), strings.Count(out, "! broken reference "))
				assert.Equal(t, len(tt.fixed), strings.Count(out, "* fixed reference "))
				for _, problem := range tt.broken {
					assert.Contains(t, out, "! broken reference "+reference+problem+"\n")
				}
				for _, problem := range tt.fixed {
					assert.Contains(t, out, "* fixed reference "+reference+problem+"\n")
				}
			})

			t.Run("json", func(t *testing.T) {
				var doc struct{ Broken, Fixed []struct{ Protocol string } }
				decode(t, assertDiff(t, exitFound, "", tt.before, tt.after, "-o", "json"), &doc)

				assert.Len(t, doc.Broken, len(tt.broken))
				assert.Len(t, doc.Fixed, len(tt.fixed))
			})

			t.Run("markdown", func(t *testing.T) {
				out := assertDiff(t, exitFound, "", tt.before, tt.after, "-o", "markdown")

				for _, problem := range tt.broken {
					assert.Contains(t, out, "| `"+strings.TrimSuffix(reference, ": ")+"` | `"+problem+"` |\n")
				}
				if len(tt.broken) == 0 {
					assert.NotContains(t, out, "### Broken by this change")
				}
				if len(tt.fixed) == 0 {
					assert.NotContains(t, out, "Fixes ")
					return
				}
				assert.Contains(t, out, "Fixes 1 broken reference\n")
			})
		})
	}
}

// declaredTwice holds, for each side of a port, an input of bothProtocols that
// breaks under one protocol, once and with a document repeated.
func declaredTwice() []struct{ name, protocol, once, twice string } {
	input := func(containers string, repeated int) (once, twice string) {
		once = bothProtocols(containers)
		return once, once + "---" + strings.Split(once, "---")[repeated]
	}
	service, serviceTwice := input("{name: dns, containerPort: 53, protocol: UDP}", 0)
	pod, podTwice := input("{name: dns, containerPort: 53}, {name: dns-udp, containerPort: 53, protocol: UDP}", 1)
	return []struct{ name, protocol, once, twice string }{
		{"Service", "TCP", service, serviceTwice},
		{"Deployment", "UDP", pod, podTwice},
	}
}

func TestCheckCommand_PortDeclaredTwice(t *testing.T) {
	const reference = "shop/Service/dns -> shop/Deployment/dns (selector): "

	for _, tt := range declaredTwice() {
		finding := reference + tt.protocol + " port dns not in input"
		for name, input := range map[string]string{"once": tt.once, "twice": tt.twice} {
			t.Run(tt.name+" "+name, func(t *testing.T) {
				t.Run("text", func(t *testing.T) {
					code, stdout, stderr := run(t, input, "check")

					assert.Equal(t, exitFound, code, stderr)
					assert.Contains(t, stdout, "ERROR "+finding+"\n")
					assert.Contains(t, stdout, "\n1 broken reference\n")
				})

				t.Run("json", func(t *testing.T) {
					code, stdout, stderr := run(t, input, "check", "-o", "json")

					assert.Equal(t, exitFound, code, stderr)
					var doc struct{ Findings []map[string]any }
					decode(t, stdout, &doc)
					for _, f := range doc.Findings {
						delete(f, "line")
					}
					assertEntries(t, `[{"from":"shop/Service/dns","to":"shop/Deployment/dns",
						"reason":"selector","port":"dns","protocol":"`+tt.protocol+`"}]`, doc.Findings)
				})

				t.Run("github", func(t *testing.T) {
					code, stdout, stderr := run(t, input, "check", "-o", "github")

					assert.Equal(t, exitFound, code, stderr)
					assert.Equal(t, 1, strings.Count(stdout, "::error "))
					assert.Contains(t, stdout, "::"+finding+"; at stdin:")
				})
			})
		}
	}
}

// A patch that leaves the protocol out, on a port that another declaration
// writes as UDP, still cannot be told.
func TestCheckCommand_PortPatchedWithoutProtocol(t *testing.T) {
	const onUDP = "{name: dns, containerPort: 53, protocol: UDP}"
	udpOnly := strings.Replace(bothProtocols(onUDP), "    - {name: tcp, port: 53, targetPort: dns}\n", "", 1)
	documents := strings.Split(udpOnly, "---")
	service, deployment := documents[0], documents[1]

	tests := map[string]string{
		"Service": udpOnly + "---" + service +
			"---" + strings.Replace(service, "protocol: UDP, ", "", 1),
		"Deployment": udpOnly + "---" + deployment +
			"---" + strings.Replace(deployment, ", protocol: UDP", "", 1),
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, input, "check")

			assert.Equal(t, exitOK, code, stderr)
			assert.Empty(t, stdout)
		})
	}
}

// Repeating a document neither fixes a port nor breaks one.
func TestDiffCommand_PortDeclaredTwice(t *testing.T) {
	for _, tt := range declaredTwice() {
		once, twice := writeTestInput(t, tt.once), writeTestInput(t, tt.twice)
		for name, files := range map[string][2]string{"repeated": {once, twice}, "no longer repeated": {twice, once}} {
			t.Run(tt.name+" "+name, func(t *testing.T) {
				t.Run("text", func(t *testing.T) {
					out := assertDiff(t, exitFound, "", files[0], files[1])

					assert.NotContains(t, out, "broken reference")
					assert.NotContains(t, out, "fixed reference")
				})

				t.Run("json", func(t *testing.T) {
					var doc struct{ Broken, Fixed []map[string]any }
					decode(t, assertDiff(t, exitFound, "", files[0], files[1], "-o", "json"), &doc)

					assert.Empty(t, doc.Broken)
					assert.Empty(t, doc.Fixed)
				})

				t.Run("markdown", func(t *testing.T) {
					out := assertDiff(t, exitFound, "", files[0], files[1], "-o", "markdown")

					assert.NotContains(t, out, "### Broken by this change")
					assert.NotContains(t, out, "Fixes ")
				})
			})
		}
	}
}

// A ListenerSet has listeners of its own, and the help says so.
func TestCheckCommand_SectionNameHelp(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	require.Equal(t, exitOK, code, stderr)
	assert.Contains(t, strings.Join(strings.Fields(stdout), " "),
		"A route's sectionName is reported when its Gateway or ListenerSet is in the input, "+
			"lists listeners and has none of that name.")
}
