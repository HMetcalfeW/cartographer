package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// monitorOf is a ServiceMonitor or PodMonitor named m, in namespace if one is
// given.
func monitorOf(kind, namespace, spec string) string {
	return "apiVersion: monitoring.coreos.com/v1\nkind: " + kind + "\nmetadata: {name: m" +
		namespaceField(namespace) + "}\nspec: " + spec
}

// namespaceField is what follows the name in metadata.
func namespaceField(namespace string) string {
	if namespace == "" {
		return ""
	}
	return ", namespace: " + namespace
}

// scraped is a Service labelled app=web with the ports, in namespace if one is
// given.
func scraped(name, namespace, ports string) string {
	return "apiVersion: v1\nkind: Service\nmetadata: {name: " + name + namespaceField(namespace) +
		", labels: {app: web}}\nspec: {ports: " + ports + "}"
}

// app is a workload labelled app=web whose one container has the port names.
func app(apiVersion, kind, name string, ports ...string) string {
	return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {name: " + name + ", namespace: shop}\n" +
		"spec: {template: {metadata: {labels: {app: web}}, spec: " + listening(ports...) + "}}"
}

const webSelector = "selector: {matchLabels: {app: web}}, "

func serviceMonitor(ports ...string) string {
	return monitorOf("ServiceMonitor", "shop", "{"+webSelector+"endpoints: ["+endpoints(ports)+"]}")
}

func podMonitor(ports ...string) string {
	return monitorOf("PodMonitor", "shop", "{"+webSelector+"podMetricsEndpoints: ["+endpoints(ports)+"]}")
}

func endpoints(ports []string) string {
	entries := make([]string, len(ports))
	for i, p := range ports {
		entries[i] = "{port: " + p + "}"
	}
	return strings.Join(entries, ", ")
}

func monitorFinding(kind, to, port string) check.Finding {
	return check.Finding{From: "shop/" + kind + ".monitoring.coreos.com/m", To: to, Reason: "selector", Port: port}
}

var serviceFinding = monitorFinding("ServiceMonitor", "shop/Service/web", "metrics")

func TestRun_MonitorPortOfServices(t *testing.T) {
	const (
		http    = "[{name: http, port: 80}]"
		metrics = "[{name: metrics, port: 9090}]"
	)
	web := scraped("web", "shop", http)

	t.Run("on no linked Service", func(t *testing.T) {
		report := check.Run(build(t, serviceMonitor("metrics"), scraped("www", "shop", http), web), check.Options{})

		assertOutcome(t, report, serviceFinding, "")
	})
	t.Run("on one of two linked Services", func(t *testing.T) {
		assertNothing(t, check.Run(build(t, serviceMonitor("metrics"), web, scraped("www", "shop", metrics)), check.Options{}))
		assertNothing(t, check.Run(build(t, serviceMonitor("metrics"), scraped("a", "shop", metrics), web), check.Options{}))
	})
	t.Run("each name once, and only the lacking ones", func(t *testing.T) {
		report := check.Run(build(t, serviceMonitor("b", "http", "a", "b"), web), check.Options{})

		assertFindings(t, report,
			monitorFinding("ServiceMonitor", "shop/Service/web", "a"),
			monitorFinding("ServiceMonitor", "shop/Service/web", "b"))
	})
	t.Run("a Service without ports", func(t *testing.T) {
		report := check.Run(build(t, serviceMonitor("metrics"), scraped("web", "shop", "[]")), check.Options{})

		assertOutcome(t, report, serviceFinding, "")
	})
	// The port of an Endpoint is a name, so a number in quotes matches none.
	t.Run("a number as a name", func(t *testing.T) {
		report := check.Run(build(t, serviceMonitor(`"80"`), web), check.Options{})

		assertOutcome(t, report, monitorFinding("ServiceMonitor", "shop/Service/web", "80"), "")
	})
}

func TestRun_MonitorPortNotReported(t *testing.T) {
	web := scraped("web", "shop", "[{name: http, port: 80}]")
	endpoint := func(e string) string {
		return monitorOf("ServiceMonitor", "shop", "{"+webSelector+"endpoints: ["+e+"]}")
	}

	for name, manifests := range map[string][]string{
		"no link":                   {serviceMonitor("metrics")},
		"selects nothing":           {monitorOf("ServiceMonitor", "shop", "{selector: {matchLabels: {app: db}}, endpoints: [{port: x}]}"), web},
		"no endpoints":              {monitorOf("ServiceMonitor", "shop", "{"+webSelector+"}"), web},
		"no port":                   {endpoint("{path: /metrics}"), web},
		"targetPort":                {endpoint("{targetPort: metrics}"), web},
		"portNumber":                {endpoint("{portNumber: 9090}"), web},
		"port is a number":          {endpoint("{port: 9090}"), web},
		"filled in later":           {serviceMonitor(`"${METRICS}"`), web},
		"Service name filled later": {serviceMonitor("metrics"), scraped("web", "shop", `[{name: "${NAME}", port: 80}]`)},
		"unreadable Service":        {serviceMonitor("metrics"), web, scraped("www", "shop", "{name: metrics}")},
		"the pod monitor's field":   {monitorOf("ServiceMonitor", "shop", "{"+webSelector+"podMetricsEndpoints: [{port: x}]}"), web},
		"a custom kind of the name": {strings.Replace(serviceMonitor("metrics"), "monitoring.coreos.com", "example.com", 1), web},
	} {
		t.Run(name, func(t *testing.T) {
			assertNothing(t, check.Run(build(t, manifests...), check.Options{}))
		})
	}
}

func TestRun_MonitorPortNamespaces(t *testing.T) {
	const http = "[{name: http, port: 80}]"
	monitor := func(namespace, selector string) string {
		return monitorOf("ServiceMonitor", namespace, "{"+webSelector+selector+"endpoints: [{port: metrics}]}")
	}

	tests := []struct {
		name      string
		manifests []string
		// to is the target of the finding, and empty when there is none.
		to string
	}{
		{"own namespace", []string{monitor("shop", ""), scraped("web", "shop", http)}, "shop/Service/web"},
		{"neither writes one", []string{monitor("", ""), scraped("web", "", http)}, "default/Service/web"},
		{"matchNames", []string{monitor("mon", "namespaceSelector: {matchNames: [shop]}, "), scraped("web", "shop", http)},
			"shop/Service/web"},
		{"any", []string{monitor("mon", "namespaceSelector: {any: true}, "), scraped("web", "shop", http)}, "shop/Service/web"},
		{"any, with a Service without one", []string{monitor("mon", "namespaceSelector: {any: true}, "), scraped("web", "", http)},
			"default/Service/web"},
		{"a monitor without a namespace", []string{monitor("", ""), scraped("web", "shop", http)}, ""},
		{"a Service without one", []string{monitor("shop", ""), scraped("web", "", http)}, ""},
		{"a Service without one, by matchNames", []string{
			monitor("mon", "namespaceSelector: {matchNames: [shop]}, "), scraped("web", "", http)}, ""},
		{"one of two is a guess", []string{monitor("shop", ""), scraped("web", "shop", http), scraped("old", "", http)}, ""},
		{"not named by matchNames", []string{
			monitor("shop", "namespaceSelector: {matchNames: [ops]}, "), scraped("web", "shop", http)}, ""},
		// The Service is given the namespace of the monitor, which matchNames replaces.
		{"own namespace not named by matchNames", []string{
			monitor("default", "namespaceSelector: {matchNames: [ops]}, "), scraped("web", "", http)}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), check.Options{})

			if tt.to == "" {
				assertNothing(t, report)
				return
			}
			require.Len(t, report.Findings, 1)
			assert.Equal(t, tt.to, report.Findings[0].To)
			assert.Equal(t, "metrics", report.Findings[0].Port)
		})
	}
}

// As kube-prometheus-stack has it: several monitors in one namespace, some of
// which scrape what runs in kube-system.
func TestRun_MonitorPortKubePrometheusStack(t *testing.T) {
	monitor := func(name, namespaces, app, port string) string {
		return "apiVersion: monitoring.coreos.com/v1\nkind: ServiceMonitor\nmetadata: {name: " + name +
			", namespace: monitoring}\nspec: {jobLabel: jobLabel, " + namespaces +
			"selector: {matchLabels: {app: " + app + "}}, endpoints: [{port: " + port +
			", bearerTokenFile: /var/run/secrets/kubernetes.io/serviceaccount/token}]}"
	}
	service := func(name, namespace, app, port string) string {
		return "apiVersion: v1\nkind: Service\nmetadata: {name: " + name + ", namespace: " + namespace +
			", labels: {app: " + app + "}}\nspec: {clusterIP: None, ports: [{name: " + port + ", port: 1}]}"
	}
	const kubeSystem = "namespaceSelector: {matchNames: [kube-system]}, "

	report := check.Run(build(t,
		monitor("coredns", kubeSystem, "coredns", "http-metrics"),
		monitor("etcd", kubeSystem, "etcd", "http-metrics"),
		monitor("kubelet", kubeSystem, "kubelet", "https-metrics"),
		monitor("grafana", "", "grafana", "http-web"),
		service("coredns", "kube-system", "coredns", "http-metrics"),
		service("etcd", "kube-system", "etcd", "metrics"),
		service("grafana", "monitoring", "grafana", "http-web"),
	), check.Options{})

	assertFindings(t, report, check.Finding{From: "monitoring/ServiceMonitor.monitoring.coreos.com/etcd",
		To: "kube-system/Service/etcd", Reason: "selector", Port: "http-metrics"})
}

func TestRun_MonitorPortOfPods(t *testing.T) {
	finding := monitorFinding("PodMonitor", "shop/Deployment/web", "metrics")
	web := app("apps/v1", "Deployment", "web", "http")

	t.Run("on no linked workload", func(t *testing.T) {
		report := check.Run(build(t, podMonitor("metrics"), web, app("apps/v1", "StatefulSet", "db", "http")),
			check.Options{})

		assertOutcome(t, report, finding, "")
	})
	t.Run("on one of two", func(t *testing.T) {
		assertNothing(t, check.Run(build(t, podMonitor("metrics"), web, app("apps/v1", "StatefulSet", "db", "metrics")),
			check.Options{}))
	})
	t.Run("on an init container", func(t *testing.T) {
		assertNothing(t, check.Run(build(t, podMonitor("metrics"), inShop("apps/v1", "Deployment",
			"{template: {metadata: {labels: {app: web}}, spec: {containers: [{name: c}], "+
				"initContainers: [{name: s, ports: [{name: metrics, containerPort: 1}]}]}}}")), check.Options{}))
	})
	t.Run("a custom workload with other ports", func(t *testing.T) {
		report := check.Run(build(t, podMonitor("metrics"), app("argoproj.io/v1alpha1", "Rollout", "web", "http")),
			check.Options{})

		assertOutcome(t, report, monitorFinding("PodMonitor", "shop/Rollout.argoproj.io/web", "metrics"), "")
	})
	t.Run("a custom workload without ports", func(t *testing.T) {
		assertNothing(t, check.Run(build(t, podMonitor("metrics"), web, app("argoproj.io/v1alpha1", "Rollout", "r")),
			check.Options{}))
	})
	// An operator may run the pods that the selector is for.
	t.Run("only a test Pod without ports", func(t *testing.T) {
		assertNothing(t, check.Run(build(t, podMonitor("metrics"), portPod("test", listening())), check.Options{}))
	})
	t.Run("an unreadable workload", func(t *testing.T) {
		unread := inShop("apps/v1", "Deployment",
			"{template: {metadata: {labels: {app: web}}, spec: {containers: [{name: c, ports: x}]}}}")

		assertNothing(t, check.Run(build(t, podMonitor("metrics"), unread), check.Options{}))
	})
	t.Run("a port name filled in later", func(t *testing.T) {
		assertNothing(t, check.Run(build(t, podMonitor("metrics"), app("apps/v1", "Deployment", "web", `"${P}"`)),
			check.Options{}))
	})
	t.Run("portNumber and targetPort", func(t *testing.T) {
		monitor := monitorOf("PodMonitor", "shop",
			"{"+webSelector+"podMetricsEndpoints: [{portNumber: 9}, {targetPort: x}]}")

		assertNothing(t, check.Run(build(t, monitor, web), check.Options{}))
	})
	t.Run("a workload without a namespace", func(t *testing.T) {
		unwritten := strings.Replace(web, ", namespace: shop", "", 1)

		assertNothing(t, check.Run(build(t, podMonitor("metrics"), unwritten), check.Options{}))
	})
	// A StatefulSet that could not be listed may have the port.
	t.Run("not every kind with pods read", func(t *testing.T) {
		report := check.Run(build(t, podMonitor("metrics"), web), check.Options{Read: unreadKind("StatefulSet")})

		assertOutcome(t, report, finding, "unread")
	})
}

func TestRun_MonitorPortEscapes(t *testing.T) {
	web := scraped("web", "shop", "[]")
	annotated := strings.Replace(serviceMonitor("metrics"), "namespace: shop}",
		`namespace: shop, annotations: {cartographer/ignore-missing: "Service/web: known"}}`, 1)

	tests := []struct {
		name, monitor string
		opts          check.Options
		why           string
	}{
		{"excluded monitor", serviceMonitor("metrics"),
			check.Options{Excluded: func(r dependency.Ref) bool { return r.Kind == "ServiceMonitor" }}, "excluded"},
		{"annotated", annotated, check.Options{}, "annotated"},
		{"baselined", serviceMonitor("metrics"), check.Options{Baseline: []check.Finding{serviceFinding}}, "baselined"},
		{"assumed to exist", serviceMonitor("metrics"), check.Options{AssumeExists: patterns(t, "Service/*")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertOutcome(t, check.Run(build(t, tt.monitor, web), tt.opts), serviceFinding, tt.why)
		})
	}
}

func TestRun_MonitorPortBlamesAWorkload(t *testing.T) {
	cron := inShop("batch/v1", "CronJob",
		"{jobTemplate: {spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [{name: c}]}}}}}")
	ownedPod := "apiVersion: v1\nkind: Pod\nmetadata: {name: db-0, namespace: shop, labels: {app: web}, " +
		"ownerReferences: [{apiVersion: apps/v1, kind: StatefulSet, name: db, uid: u, controller: true}]}\n" +
		"spec: " + listening("http")

	tests := []struct {
		name      string
		manifests []string
		opts      check.Options
		to        string
	}{
		{"not a CronJob without ports", []string{cron, app("apps/v1", "Deployment", "web", "http")},
			check.Options{}, "shop/Deployment/web"},
		{"nor when the CronJob is excluded", []string{cron, app("apps/v1", "Deployment", "web", "http")},
			check.Options{Excluded: only("shop/CronJob/in")}, "shop/Deployment/web"},
		{"not a Pod before its StatefulSet", []string{ownedPod, app("apps/v1", "StatefulSet", "db", "http")},
			check.Options{}, "shop/StatefulSet/db"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append(tt.manifests, podMonitor("metrics"))...), tt.opts)

			assertOutcome(t, report, monitorFinding("PodMonitor", tt.to, "metrics"), "")
		})
	}
}

func TestRun_MonitorPortWithOneAtFaultExcluded(t *testing.T) {
	for _, tt := range []struct {
		kind, a, b string
		manifests  []string
	}{
		{"ServiceMonitor", "shop/Service/a", "shop/Service/b", []string{
			serviceMonitor("metrics"), scraped("a", "shop", "[]"), scraped("b", "shop", "[]")}},
		{"PodMonitor", "shop/Deployment/a", "shop/Deployment/b", []string{podMonitor("metrics"),
			app("apps/v1", "Deployment", "a", "http"), app("apps/v1", "Deployment", "b", "http")}},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			g := build(t, tt.manifests...)

			assertOutcome(t, check.Run(g, check.Options{}), monitorFinding(tt.kind, tt.a, "metrics"), "")
			assertOutcome(t, check.Run(g, check.Options{Excluded: only(tt.a)}), monitorFinding(tt.kind, tt.b, "metrics"), "")
			assertOutcome(t, check.Run(g, check.Options{Excluded: only(tt.a, tt.b)}),
				monitorFinding(tt.kind, tt.a, "metrics"), "excluded")
		})
	}
}

// A read of one namespace of a cluster says nothing of what is in the others.
func TestRun_MonitorPortBeyondTheNamespaceRead(t *testing.T) {
	read := func(schema.GroupKind) bool { return true }
	one, all := check.Options{Read: read}, check.Options{Read: read, Complete: true}
	monitors := map[string]struct {
		field, target string
		manifest      string
	}{
		"ServiceMonitor": {"endpoints", "shop/Service/web", scraped("web", "shop", "[]")},
		"PodMonitor":     {"podMetricsEndpoints", "shop/Deployment/web", app("apps/v1", "Deployment", "web", "http")},
	}

	tests := []struct {
		name, selector string
		opts           check.Options
		why            string
	}{
		{"any", "namespaceSelector: {any: true}, ", one, "unread"},
		{"another namespace named", "namespaceSelector: {matchNames: [shop, ops]}, ", one, "unread"},
		{"own namespace named", "namespaceSelector: {matchNames: [shop]}, ", one, ""},
		{"no namespaceSelector", "", one, ""},
		{"any, with all namespaces read", "namespaceSelector: {any: true}, ", all, ""},
		{"any, in files", "namespaceSelector: {any: true}, ", check.Options{}, ""},
	}
	for kind, m := range monitors {
		for _, tt := range tests {
			t.Run(kind+" "+tt.name, func(t *testing.T) {
				monitor := monitorOf(kind, "shop", "{"+webSelector+tt.selector+m.field+": [{port: metrics}]}")

				report := check.Run(build(t, monitor, m.manifest), tt.opts)

				assertOutcome(t, report, monitorFinding(kind, m.target, "metrics"), tt.why)
			})
		}
	}
}

// A monitor that selects nothing is not an empty selector to report.
func TestRun_MonitorPortWithSelectors(t *testing.T) {
	assertNothing(t, check.Run(build(t, serviceMonitor("metrics")), check.Options{Selectors: true}))
}

func TestReport_MonitorPort(t *testing.T) {
	report := check.Run(build(t,
		monitorOf("ServiceMonitor", "shop", `{`+webSelector+`endpoints: [{port: "a\n::x"}]}`),
		scraped("web", "shop", "[]"),
	), check.Options{})

	const message = `shop/ServiceMonitor.monitoring.coreos.com/m -> shop/Service/web (selector): port a\n::x not in input`
	assert.Equal(t, "ERROR "+message+"\n1 broken reference\n", report.Text())
	assert.Equal(t, "::error title=cartographer::"+message+"\n1 broken reference\n", report.GitHub())
	assert.JSONEq(t, `{"schemaVersion": 1, "skipped": [], "findings": [
		{"from": "shop/ServiceMonitor.monitoring.coreos.com/m", "to": "shop/Service/web", "reason": "selector",
			"port": "a\n::x"}
	]}`, report.JSON())
}
