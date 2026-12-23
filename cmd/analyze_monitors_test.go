package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// monitorsYAML has the monitors in a namespace of their own. Neither of the
	// objects in namespace b is in reach.
	monitorsYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: a}
spec:
  template:
    metadata: {labels: {app: api}}
    spec: {containers: [{name: c, image: "c:1"}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: worker, namespace: a}
spec:
  template:
    metadata: {labels: {app: worker}}
    spec: {containers: [{name: c, image: "c:1"}]}
---
apiVersion: v1
kind: Service
metadata: {name: api, namespace: a, labels: {app: api}}
spec:
  ports: [{name: http, port: 80}]
  selector: {app: api}
---
apiVersion: v1
kind: Service
metadata: {name: api, namespace: b, labels: {app: api}}
spec: {ports: [{name: http, port: 80}]}
---
apiVersion: v1
kind: Pod
metadata: {name: worker, namespace: b, labels: {app: worker}}
spec: {containers: [{name: c, image: "c:1"}]}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: api, namespace: monitoring}
spec:
  endpoints: [{port: http}]
  namespaceSelector: {matchNames: [a]}
  selector: {matchLabels: {app: api}}
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: workers, namespace: monitoring}
spec:
  namespaceSelector: {matchNames: [a]}
  selector: {matchLabels: {app: worker}}
`

	// idleMonitorsYAML selects what a cluster provides, and so nothing here.
	idleMonitorsYAML = `
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: apiserver, namespace: a}
spec:
  endpoints: [{port: https}]
  namespaceSelector: {matchNames: [default]}
  selector: {matchLabels: {component: apiserver, provider: kubernetes}}
---
apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: flux, namespace: a}
spec:
  podMetricsEndpoints: [{port: http-prom}]
  selector: {matchLabels: {app: source-controller}}
`
)

func TestAnalyzeCommand_MonitorLinks(t *testing.T) {
	const (
		podMonitor     = "monitoring/PodMonitor.monitoring.coreos.com/workers"
		serviceMonitor = "monitoring/ServiceMonitor.monitoring.coreos.com/api"
	)
	want := map[string][]string{
		"json": {
			"a/Service/api selector a/Deployment/api",
			podMonitor + " selector a/Deployment/worker",
			serviceMonitor + " selector a/Service/api",
		},
		"dot": {
			`"a/Service/api" -> "a/Deployment/api" [tooltip="selector"`,
			`"` + podMonitor + `" -> "a/Deployment/worker" [tooltip="selector"`,
			`"` + serviceMonitor + `" -> "a/Service/api" [tooltip="selector"`,
		},
		// The drawn nodes are numbered in the order of their IDs.
		"mermaid": {"n3 -.-> n1", "n4 -.-> n2", "n5 -.-> n3"},
		"svg": {
			"<title>a/Service/api->a/Deployment/api</title>",
			"<title>" + podMonitor + "->a/Deployment/worker</title>",
			"<title>" + serviceMonitor + "->a/Service/api</title>",
		},
	}
	for format, edges := range want {
		t.Run(format, func(t *testing.T) {
			assert.ElementsMatch(t, edges, drawnEdges(t, format, analyze(t, monitorsYAML, format, false)))
		})
	}

	t.Run("png", func(t *testing.T) {
		unlinked := strings.NewReplacer("matchLabels: {app: api}", "matchLabels: {app: other}",
			"matchLabels: {app: worker}", "matchLabels: {app: other}").Replace(monitorsYAML)

		assert.NotEqual(t, analyze(t, unlinked, "png", false), analyze(t, monitorsYAML, "png", false))
	})

	t.Run("tree", func(t *testing.T) {
		code, stdout, stderr := run(t, monitorsYAML, "analyze", "-")

		require.Equal(t, exitOK, code, stderr)
		assert.Regexp(t, `ServiceMonitor\.monitoring\.coreos\.com/api\n└─ (a/)?Service/api +selector`, stdout)
		assert.Regexp(t, `PodMonitor\.monitoring\.coreos\.com/workers\n└─ (a/)?Deployment/worker +selector`, stdout)
	})
}

// kubePrometheusStackYAML follows the kube-prometheus-stack chart, installed as
// "kps" in namespace monitoring: it puts the Services of the control plane in
// kube-system and labels each with a "release", as it does its own.
const kubePrometheusStackYAML = `
apiVersion: v1
kind: Service
metadata:
  name: kps-coredns
  namespace: kube-system
  labels: {app: kube-prometheus-stack-coredns, release: kps, jobLabel: coredns}
spec: {clusterIP: None, ports: [{name: http-metrics, port: 9153}], selector: {k8s-app: kube-dns}}
---
apiVersion: v1
kind: Service
metadata:
  name: kps-kube-proxy
  namespace: kube-system
  labels: {app: kube-prometheus-stack-kube-proxy, release: kps, jobLabel: kube-proxy}
spec: {clusterIP: None, ports: [{name: http-metrics, port: 10249}], selector: {k8s-app: kube-proxy}}
---
apiVersion: v1
kind: Service
metadata:
  name: kps-kube-state-metrics
  namespace: monitoring
  labels: {app.kubernetes.io/name: kube-state-metrics, app.kubernetes.io/instance: kps}
spec:
  ports: [{name: http, port: 8080}]
  selector: {app.kubernetes.io/name: kube-state-metrics, app.kubernetes.io/instance: kps}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: kps-kube-state-metrics, namespace: monitoring}
spec:
  template:
    metadata: {labels: {app.kubernetes.io/name: kube-state-metrics, app.kubernetes.io/instance: kps}}
    spec: {containers: [{name: kube-state-metrics, image: "ksm:1"}]}
---
apiVersion: v1
kind: Service
metadata:
  name: kps-prometheus
  namespace: monitoring
  labels: {app: kube-prometheus-stack-prometheus, release: kps, self-monitor: "true"}
spec: {ports: [{name: http-web, port: 9090}]}
---
apiVersion: v1
kind: Service
metadata:
  name: kps-thanos-discovery
  namespace: monitoring
  labels: {app: kube-prometheus-stack-prometheus, release: kps}
spec: {ports: [{name: grpc, port: 10901}]}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: kps-apiserver, namespace: monitoring}
spec:
  endpoints: [{port: https, scheme: https}]
  jobLabel: component
  namespaceSelector: {matchNames: [default]}
  selector: {matchLabels: {component: apiserver, provider: kubernetes}}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: kps-coredns, namespace: monitoring}
spec:
  endpoints: [{port: http-metrics}]
  jobLabel: jobLabel
  namespaceSelector: {matchNames: [kube-system]}
  selector: {matchLabels: {app: kube-prometheus-stack-coredns, release: kps}}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: kps-kube-proxy, namespace: monitoring}
spec:
  endpoints: [{port: http-metrics}]
  jobLabel: jobLabel
  namespaceSelector: {matchNames: [kube-system]}
  selector: {matchLabels: {app: kube-prometheus-stack-kube-proxy, release: kps}}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: kps-kubelet, namespace: monitoring}
spec:
  attachMetadata: {node: false}
  endpoints: [{port: https-metrics, scheme: https}]
  jobLabel: k8s-app
  namespaceSelector: {matchNames: [kube-system]}
  selector: {matchLabels: {app.kubernetes.io/name: kubelet, k8s-app: kubelet}}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: kps-kube-state-metrics, namespace: monitoring}
spec:
  endpoints: [{port: http, honorLabels: true}]
  jobLabel: app.kubernetes.io/name
  selector: {matchLabels: {app.kubernetes.io/name: kube-state-metrics, app.kubernetes.io/instance: kps}}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: kps-prometheus, namespace: monitoring}
spec:
  endpoints: [{port: http-web}]
  namespaceSelector: {matchNames: [monitoring]}
  selector: {matchLabels: {app: kube-prometheus-stack-prometheus, release: kps, self-monitor: "true"}}
`

func TestAnalyzeCommand_MonitorLinks_KubePrometheusStack(t *testing.T) {
	const monitor = "monitoring/ServiceMonitor.monitoring.coreos.com/kps-"

	edges := drawnEdges(t, "json", analyze(t, kubePrometheusStackYAML, "json", false))

	assert.ElementsMatch(t, []string{
		monitor + "coredns selector kube-system/Service/kps-coredns",
		monitor + "kube-proxy selector kube-system/Service/kps-kube-proxy",
		monitor + "kube-state-metrics selector monitoring/Service/kps-kube-state-metrics",
		monitor + "prometheus selector monitoring/Service/kps-prometheus",
		"monitoring/Service/kps-kube-state-metrics selector monitoring/Deployment/kps-kube-state-metrics",
	}, edges)
}

// A monitor that selects nothing mostly selects what the cluster provides, so
// check says nothing about it.
func TestCheckCommand_MonitorSelectsNothing(t *testing.T) {
	// The Service selects no pods, so --selectors has something to report.
	const base = `
apiVersion: v1
kind: Service
metadata: {name: typo, namespace: a}
spec: {selector: {app: typo}}
---
apiVersion: v1
kind: Pod
metadata: {name: web, namespace: a, labels: {app: web}}
spec: {containers: [{name: c, image: "c:1"}]}
`
	for _, args := range [][]string{
		{"check", "-"},
		{"check", "-", "--selectors"},
		{"check", "-", "--selectors", "-o", "json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			wantCode, wantOut, wantErr := run(t, base, args...)

			code, stdout, stderr := run(t, base+idleMonitorsYAML, args...)

			assert.Equal(t, wantCode, code, stderr)
			assert.Equal(t, wantOut, stdout)
			assert.Equal(t, wantErr, stderr)
			assert.NotContains(t, stdout+stderr, "Monitor")
		})
	}

	t.Run("the Service selector is reported", func(t *testing.T) {
		code, stdout, stderr := run(t, base+idleMonitorsYAML, "check", "-", "--selectors")

		assert.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, "a/Service/typo")
	})

	t.Run("monitors that select something", func(t *testing.T) {
		code, stdout, stderr := run(t, monitorsYAML, "check", "-", "--selectors")

		assert.Equal(t, exitOK, code, stderr)
		assert.Empty(t, stdout)
	})
}
