package cmd

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// probeShop has a probe that asks for a port its container does not have.
	probeShop = `apiVersion: apps/v1
kind: Deployment
metadata: {name: grafana, namespace: demo}
spec:
  template:
    spec:
      containers:
        - name: grafana
          image: grafana:1
          ports: [{name: grafana, containerPort: 3000}]
          livenessProbe: {httpGet: {path: /api/health, port: grafanna}}
          readinessProbe: {httpGet: {path: /api/health, port: grafana}}
`
	// sectionShop has a route to a listener that its Gateway does not have.
	sectionShop = `apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: web, namespace: demo}
spec:
  listeners: [{name: http, port: 80, protocol: HTTP}]
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: shop, namespace: demo}
spec:
  parentRefs: [{name: web, sectionName: https}]
`
	// monitorShop has a ServiceMonitor and a PodMonitor that scrape ports which
	// nothing they select has.
	monitorShop = `apiVersion: v1
kind: Service
metadata: {name: tempo, namespace: demo, labels: {app: tempo}}
spec: {selector: {app: tempo}, ports: [{name: http, port: 3100}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: tempo, namespace: demo}
spec:
  template:
    metadata: {labels: {app: tempo}}
    spec:
      containers: [{name: tempo, image: tempo:1, ports: [{name: http, containerPort: 3100}]}]
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: tempo, namespace: demo}
spec:
  selector: {matchLabels: {app: tempo}}
  endpoints: [{port: jaeger-metrics}, {port: http}]
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: tempo, namespace: demo}
spec:
  selector: {matchLabels: {app: tempo}}
  podMetricsEndpoints: [{port: otlp}]
`
)

// The text, the JSON and the GitHub annotations of each rule, and the same
// input with the name put right.
func TestCheckCommand_ProbeSectionMonitorPort_Formats(t *testing.T) {
	const (
		probe   = `demo/Deployment/grafana (livenessProbe): port "grafanna" not in its container`
		section = `demo/HTTPRoute/shop -> demo/Gateway/web (parentRef): section "https" not in input`
		pods    = `demo/PodMonitor.monitoring.coreos.com/tempo -> demo/Deployment/tempo (selector): port otlp not in input`
		service = `demo/ServiceMonitor.monitoring.coreos.com/tempo -> demo/Service/tempo (selector): port jaeger-metrics not in input`
	)
	tests := []struct {
		name, input, fixed, text, github, json string
	}{
		{
			name:  "Probe",
			input: probeShop,
			fixed: strings.Replace(probeShop, "grafanna", "grafana", 1),
			text:  "ERROR " + probe + "\n  at %s:1\n1 broken reference\n",
			github: "::error file=%[2]s,line=1,title=cartographer::" + probe + "; at %[1]s:1\n" +
				"1 broken reference\n",
			json: `[{"from": "demo/Deployment/grafana", "to": "demo/Deployment/grafana", "reason": "livenessProbe",
				"port": "grafanna", "file": %q, "line": 1}]`,
		},
		{
			name:  "Section",
			input: sectionShop,
			fixed: strings.Replace(sectionShop, "sectionName: https", "sectionName: http", 1),
			text:  "ERROR " + section + "\n  at %s:7\n1 broken reference\n",
			github: "::error file=%[2]s,line=7,title=cartographer::" + section + "; at %[1]s:7\n" +
				"1 broken reference\n",
			json: `[{"from": "demo/HTTPRoute/shop", "to": "demo/Gateway/web", "reason": "parentRef",
				"section": "https", "file": %q, "line": 7}]`,
		},
		{
			name:  "MonitorPort",
			input: monitorShop,
			fixed: strings.NewReplacer("port: jaeger-metrics", "port: http", "port: otlp", "port: http").Replace(monitorShop),
			text:  "ERROR " + pods + "\n  at %[1]s:22\nERROR " + service + "\n  at %[1]s:15\n2 broken references\n",
			github: "::error file=%[2]s,line=22,title=cartographer::" + pods + "; at %[1]s:22\n" +
				"::error file=%[2]s,line=15,title=cartographer::" + service + "; at %[1]s:15\n2 broken references\n",
			json: `[{"from": "demo/PodMonitor.monitoring.coreos.com/tempo", "to": "demo/Deployment/tempo",
					"reason": "selector", "port": "otlp", "file": %[1]q, "line": 22},
				{"from": "demo/ServiceMonitor.monitoring.coreos.com/tempo", "to": "demo/Service/tempo",
					"reason": "selector", "port": "jaeger-metrics", "file": %[1]q, "line": 15}]`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := writeTestInput(t, tt.input)
			marked := strings.NewReplacer("%", "%25", ":", "%3A", ",", "%2C").Replace(filepath.ToSlash(file))

			code, stdout, stderr := run(t, "", "check", file)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, fmt.Sprintf(tt.text, file), stdout)

			code, stdout, stderr = run(t, "", "check", file, "-o", "github")

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, fmt.Sprintf(tt.github, file, marked), stdout)

			code, stdout, stderr = run(t, "", "check", file, "-o", "json")

			assert.Equal(t, exitFound, code, stderr)
			assert.JSONEq(t, `{"schemaVersion": 1, "skipped": [], "findings": `+fmt.Sprintf(tt.json, file)+`}`, stdout)

			code, stdout, stderr = run(t, tt.fixed, "check")

			assert.Equal(t, exitOK, code, stderr)
			assert.Empty(t, stdout)
			assert.Empty(t, stderr)
		})
	}
}

func TestCheckCommand_ProbeSectionMonitorPort_Baseline(t *testing.T) {
	input := probeShop + "---\n" + sectionShop + "---\n" + monitorShop

	baseline := writeBaseline(t, input)
	code, stdout, stderr := run(t, input, "check", "--baseline", baseline)

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 4 skipped (4 baselined)\n", stdout)

	// Another section of the same route is new.
	code, stdout, stderr = run(t, strings.Replace(input, "sectionName: https", "sectionName: tls", 1),
		"check", "--baseline", baseline)

	assert.Equal(t, exitFound, code, stderr)
	assert.Contains(t, stdout, `section "tls" not in input`)
	assert.Contains(t, stdout, "1 broken reference; 3 skipped (3 baselined); 1 baseline entry no longer applies\n")
}

func TestCheckCommand_MonitorPort_Exclude(t *testing.T) {
	code, stdout, stderr := run(t, monitorShop, "check", "--exclude", "ServiceMonitor,PodMonitor")

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 2 skipped (2 excluded)\n", stdout)
}

// The CronJob has no ports, and is not what the monitor is blamed on.
func TestCheckCommand_MonitorPort_ExcludeCronJob(t *testing.T) {
	const input = `apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: web, namespace: demo}
spec: {selector: {matchLabels: {app: web}}, podMetricsEndpoints: [{port: metrics}]}
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: backup, namespace: demo}
spec:
  schedule: "0 0 * * *"
  jobTemplate: {spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [{name: c, image: c:1}]}}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: demo}
spec:
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: c, image: c:1, ports: [{name: metrcs, containerPort: 80}]}]}
`
	for _, args := range [][]string{{"check"}, {"check", "--exclude", "CronJob"}} {
		code, stdout, stderr := run(t, input, args...)

		assert.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, "-> demo/Deployment/web (selector): port metrics not in input")
		assert.Contains(t, stdout, "\n1 broken reference\n")
	}

	code, stdout, stderr := run(t, input, "check", "--exclude", "Deployment")

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 1 skipped (1 excluded)\n", stdout)
}

func TestCheckCommand_ProbeSection_Annotation(t *testing.T) {
	input := strings.Replace(probeShop, "namespace: demo}",
		`namespace: demo, annotations: {cartographer/ignore-missing: "Deployment/grafana: a sidecar is added"}}`, 1) +
		"---\n" + strings.Replace(sectionShop, "{name: shop, namespace: demo}",
		`{name: shop, namespace: demo, annotations: {cartographer/ignore-missing: "Gateway/web: added later"}}`, 1)

	code, stdout, stderr := run(t, input, "check")

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 2 skipped (2 annotated)\n", stdout)
}

// A cluster read leaves out what a controller owns, so the Deployment is
// reported once.
func TestCheckCommand_ProbePort_Cluster(t *testing.T) {
	const spec = `"spec":{"containers":[{"name":"c","image":"c:1","livenessProbe":{"httpGet":{"port":"htp"}}}]}`
	owned := func(kind, name, owner string) string {
		return `"metadata":{"name":"` + name + `","namespace":"default","ownerReferences":` +
			`[{"apiVersion":"apps/v1","kind":"` + kind + `","name":"` + owner + `","uid":"1","controller":true}]}`
	}
	cluster := map[string]string{
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"template":{` + spec + `}}}`,
		"replicasets": `{"apiVersion":"apps/v1","kind":"ReplicaSet",` + owned("Deployment", "web-1", "web") + `,` +
			`"spec":{"template":{` + spec + `}}}`,
		"pods": `{"apiVersion":"v1","kind":"Pod",` + owned("ReplicaSet", "web-1-x", "web-1") + `,` + spec + `}`,
	}
	isolate(t)
	serveLists(t, cluster)

	code, stdout, stderr := call("", "check", "--cluster")

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, `ERROR default/Deployment/web (livenessProbe): port "htp" not in its container`+
		"\n1 broken reference; 2 skipped (2 excluded)\n", stdout)
}

func TestCheckCommand_ProbeSectionMonitorPort_Help(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	require.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "when a probe or lifecycle hook names one that its own\ncontainer does not have")
	assert.Contains(t, stdout, "when a ServiceMonitor or PodMonitor names one that\nnothing it selects has")
	assert.Contains(t, stdout, "A route's sectionName is reported")
	assert.Contains(t, stdout, `cartographer/ignore-missing: "Secret/db-password: added by the deploy job"`)
	assert.NotContains(t, stdout, "cert-manager")
}
