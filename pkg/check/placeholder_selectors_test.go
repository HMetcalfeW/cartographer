package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/check"
)

// labelled is the Pod shop/p with the labels.
func labelled(labels string) string {
	return "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: shop, labels: " + labels + "}\n" +
		"spec: {containers: [{name: c}]}"
}

func TestRun_PlaceholderSelectors(t *testing.T) {
	const from = "shop/Service/api"
	selects := func(labels string) string { return service("{selector: " + labels + "}") }
	expression := func(operator, values string) string {
		return networkPolicy("{podSelector: {matchExpressions: [{key: app, operator: " + operator +
			", values: " + values + "}]}}")
	}

	for _, tt := range []struct {
		name          string
		selector, pod string
		// text is the selector of the finding or skip, and "" for neither.
		text, why string
		from      string
	}{
		{name: "the same text", selector: selects(`{app: "${APP}"}`), pod: `{app: "${APP}"}`},
		{name: "the selector is filled in later", selector: selects(`{app: "${APP}"}`), pod: "{app: web}",
			text: "app=${APP}", why: "placeholder"},
		{name: "the label is filled in later", selector: selects("{app: web}"), pod: `{app: "${APP}"}`,
			text: "app=web", why: "placeholder"},
		{name: "both, by other names", selector: selects(`{app: "${APP}"}`), pod: `{app: "${NAME}"}`,
			text: "app=${APP}", why: "placeholder"},
		{name: "text around that fits", selector: selects(`{app: "api-${ENV}"}`), pod: "{app: api-prod}",
			text: "app=api-${ENV}", why: "placeholder"},
		{name: "text around a label that fits", selector: selects("{app: api-prod}"), pod: `{app: "api-${ENV}"}`,
			text: "app=api-prod", why: "placeholder"},
		{name: "both with text that may fit", selector: selects(`{app: "a-${X}"}`), pod: `{app: "${Y}-z"}`,
			text: "app=a-${X}", why: "placeholder"},

		{name: "text around that does not fit", selector: selects(`{app: "api-${ENV}"}`), pod: "{app: web}",
			text: "app=api-${ENV}"},
		{name: "text around a label that does not fit", selector: selects("{app: api}"), pod: `{app: "web-${ENV}"}`,
			text: "app=api"},
		{name: "both with text that cannot fit", selector: selects(`{app: "api-${X}"}`), pod: `{app: "web-${Y}"}`,
			text: "app=api-${X}"},
		{name: "another key", selector: selects(`{app: "${APP}"}`), pod: "{tier: web}", text: "app=${APP}"},
		{name: "the same text with more after it", selector: selects(`{app: "${APP}"}`), pod: `{app: "${APP}-a"}`,
			text: "app=${APP}"},
		{name: "the same text with more before it", selector: selects(`{app: "${APP}"}`), pod: `{app: "a-${APP}"}`,
			text: "app=${APP}"},
		{name: "the label is the shorter one", selector: selects(`{app: "${APP}-a"}`), pod: `{app: "${APP}"}`,
			text: "app=${APP}-a"},
		{name: "text on either side of the same one", selector: selects(`{app: "a-${X}"}`), pod: `{app: "${X}-a"}`,
			text: "app=a-${X}", why: "placeholder"},
		{name: "two defaults of one name", selector: selects(`{app: "${APP:-a}"}`), pod: `{app: "${APP:-b}"}`,
			text: "app=${APP:-a}", why: "placeholder"},
		{name: "another label is wrong", selector: selects(`{app: "${APP}", tier: db}`), pod: "{app: web, tier: web}",
			text: "app=${APP},tier=db"},
		{name: "a plain selector", selector: selects("{app: typo}"), pod: "{app: web}", text: "app=typo"},
		{name: "a plain selector beside a filled in label of another key", selector: selects("{app: typo}"),
			pod: `{app: web, tier: "${T}"}`, text: "app=typo"},

		{name: "In that fits", selector: expression("In", `[db, "${APP}"]`), pod: "{app: web}",
			from: "shop/NetworkPolicy/api", text: "app in (db,${APP})", why: "placeholder"},
		{name: "In that does not fit", selector: expression("In", `[db, "api-${E}"]`), pod: "{app: web}",
			from: "shop/NetworkPolicy/api", text: "app in (api-${E},db)"},
		{name: "NotIn of a filled in value", selector: expression("NotIn", `["${APP}"]`), pod: "{app: web}"},
		{name: "NotIn of the same text", selector: expression("NotIn", `["${APP}"]`), pod: `{app: "${APP}"}`,
			from: "shop/NetworkPolicy/api", text: "app notin (${APP})"},
		{name: "NotIn of a filled in label", selector: expression("NotIn", "[web]"), pod: `{app: "${APP}"}`},
		{name: "a budget", selector: budget(`{selector: {matchLabels: {app: "${APP}"}}}`), pod: "{app: web}",
			from: "shop/PodDisruptionBudget/api", text: "app=${APP}", why: "placeholder"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, labelled(tt.pod), tt.selector), selectors)

			if tt.text == "" {
				assertFindings(t, report)
				assertSkips(t, report)
				return
			}
			if tt.from == "" {
				tt.from = from
			}
			assertOutcome(t, report, emptySelector(tt.from, tt.text), tt.why)
		})
	}
}

func TestRun_PlaceholderSelectorEscapes(t *testing.T) {
	const config = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api, namespace: shop}"
	later := service(`{selector: {app: "${APP}"}}`)
	f := emptySelector("shop/Service/api", "app=${APP}")
	elsewhere := "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: other, labels: {app: web}}\n" +
		"spec: {containers: [{name: c}]}"

	for _, tt := range []struct {
		name      string
		manifests []string
		opts      check.Options
		why       string
	}{
		{"excluded comes first", []string{labelled("{app: web}")},
			check.Options{Selectors: true, Excluded: only("shop/Service/api")}, "excluded"},
		{"before unread", []string{labelled("{app: web}")},
			check.Options{Selectors: true, Read: nil, Baseline: []check.Finding{f}}, "placeholder"},
		{"no pods at all", []string{config}, selectors, "external"},
		{"pods of another namespace", []string{elsewhere}, selectors, "external"},
		{"a complete input reads names as written", []string{labelled("{app: web}")},
			check.Options{Selectors: true, Complete: true}, ""},
		{"a cluster reads names as written", []string{labelled("{app: web}")},
			check.Options{Selectors: true, Read: fromCluster.Read, Complete: true}, ""},
		{"as written", []string{labelled("{app: web}")}, check.Options{Selectors: true, AsWritten: true}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append(tt.manifests, later)...), tt.opts)

			assertOutcome(t, report, f, tt.why)
			assert.Zero(t, report.Stale)
		})
	}
}

// A targetPort is judged by what the selector chooses as it is written.
func TestRun_PlaceholderSelectorTargetPort(t *testing.T) {
	spec := `{selector: {app: "${APP}"}, ports: [{port: 80, targetPort: http}]}`
	pod := func(app, port string) string {
		return fmt.Sprintf("apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: shop, labels: {app: %q}}\n"+
			"spec: %s", app, listening(port))
	}
	missing := check.Finding{From: "shop/Service/web", To: "shop/Pod/p", Reason: "selector", Port: "http"}

	assertFindings(t, check.Run(build(t, portService(spec), pod("${APP}", "web")), check.Options{}), missing)
	assertFindings(t, check.Run(build(t, portService(spec), pod("${APP}", "http")), check.Options{}))
	assertFindings(t, check.Run(build(t, portService(spec), pod("web", "web")), check.Options{}))
}

// A NotIn that leaves out a value filled in later may select nothing of what it
// selects as written, so its port cannot be judged.
func TestRun_PlaceholderMonitorNotIn(t *testing.T) {
	monitor := func(kind, field, operator, value string) string {
		return monitorOf(kind, "shop", "{selector: {matchExpressions: [{key: app, operator: "+operator+
			", values: ["+value+"]}]}, "+field+": [{port: metrics}]}")
	}
	for _, kind := range []struct{ name, field, target, to string }{
		{"ServiceMonitor", "endpoints", scraped("web", "shop", "[{name: http, port: 80}]"), "shop/Service/web"},
		{"PodMonitor", "podMetricsEndpoints", app("apps/v1", "Deployment", "web", "http"), "shop/Deployment/web"},
	} {
		f := check.Finding{From: "shop/" + kind.name + ".monitoring.coreos.com/m", To: kind.to,
			Reason: "selector", Port: "metrics"}
		for _, tt := range []struct {
			name, operator, value string
			opts                  check.Options
			why                   string
		}{
			{name: "NotIn of a filled in value", operator: "NotIn", value: `"${X}"`, why: "placeholder"},
			{name: "NotIn of a value that may be it", operator: "NotIn", value: `"w${X}"`, why: "placeholder"},
			{name: "NotIn of a value that cannot be it", operator: "NotIn", value: `"db-${X}"`},
			{name: "a plain NotIn", operator: "NotIn", value: "db"},
			{name: "as written", operator: "NotIn", value: `"${X}"`, opts: asWritten},
			{name: "in a complete input", operator: "NotIn", value: `"${X}"`, opts: check.Options{Complete: true}},
		} {
			t.Run(kind.name+" "+tt.name, func(t *testing.T) {
				m := monitor(kind.name, kind.field, tt.operator, tt.value)

				report := check.Run(build(t, m, kind.target), tt.opts)

				assertOutcome(t, report, f, tt.why)
			})
		}
	}

	t.Run("one that is surely selected lacks it", func(t *testing.T) {
		m := monitor("ServiceMonitor", "endpoints", "NotIn", `"${X}"`)
		bare := "apiVersion: v1\nkind: Service\nmetadata: {name: db, namespace: shop}\nspec: {ports: [{port: 80}]}"

		report := check.Run(build(t, m, scraped("web", "shop", "[{port: 80}]"), bare), check.Options{})

		assert.Len(t, report.Findings, 1)
		assert.Empty(t, report.Skipped)
	})
}

func TestChanges_PlaceholderSelector(t *testing.T) {
	spec := `{selector: {app: "${APP}"}, ports: [{port: 80, targetPort: http}]}`
	pod := func(port string) string {
		return "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: shop, labels: {app: \"${APP}\"}}\n" +
			"spec: " + listening(port)
	}
	line := []string{"shop/Service/web -> shop/Pod/p (selector): port http not in input"}

	t.Run("the named targetPort goes", func(t *testing.T) {
		broken, fixed := changesBetween(t,
			[]string{portService(spec), pod("http")}, []string{portService(spec), pod("web")})

		assert.Equal(t, line, broken)
		assert.Empty(t, fixed)
	})
	t.Run("it comes", func(t *testing.T) {
		broken, fixed := changesBetween(t,
			[]string{portService(spec), pod("web")}, []string{portService(spec), pod("http")})

		assert.Empty(t, broken)
		assert.Equal(t, line, fixed)
	})
	t.Run("it stays", func(t *testing.T) {
		broken, fixed := changesBetween(t,
			[]string{portService(spec), pod("http")}, []string{portService(spec), pod("http")})

		assert.Empty(t, broken)
		assert.Empty(t, fixed)
	})
}

// A monitor selects by the labels that the graph gave its pods, some of which no
// template shows. Only a "${...}" leaves in doubt whether it does.
func TestRun_MonitorRuntimeLabels(t *testing.T) {
	workload := func(apiVersion, kind, name, app string) string {
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {name: " + fmt.Sprintf("%q", name) +
			", namespace: shop}\nspec: {template: {metadata: {labels: {app: " + app + "}}, spec: " +
			listening("http") + "}}"
	}
	statefulSet := workload("apps/v1", "StatefulSet", "web", "web")
	job := workload("batch/v1", "Job", "web", "web")
	notIn := func(key, value string) string {
		return "{matchExpressions: [{key: " + key + ", operator: NotIn, values: [" + value + "]}]}"
	}

	for _, tt := range []struct {
		name, selector, pods, to string
		why                      string
	}{
		{name: "pod index", selector: `{matchLabels: {apps.kubernetes.io/pod-index: "0"}}`,
			pods: statefulSet, to: "shop/StatefulSet/web"},
		{name: "pod name beside a template label",
			selector: "{matchLabels: {app: web, statefulset.kubernetes.io/pod-name: web-2}}",
			pods:     statefulSet, to: "shop/StatefulSet/web"},
		{name: "NotIn of one pod", selector: notIn("statefulset.kubernetes.io/pod-name", "web-0"),
			pods: statefulSet, to: "shop/StatefulSet/web"},
		{name: "job name", selector: "{matchLabels: {job-name: web}}", pods: job, to: "shop/Job/web"},
		{name: "prefixed job name", selector: "{matchLabels: {batch.kubernetes.io/job-name: web}}",
			pods: job, to: "shop/Job/web"},
		{name: "the same text beside a pod index",
			selector: `{matchLabels: {app: "${APP}", apps.kubernetes.io/pod-index: "0"}}`,
			pods:     workload("apps/v1", "StatefulSet", "web", `"${APP}"`), to: "shop/StatefulSet/web"},
		{name: "NotIn of a filled in pod name",
			selector: notIn("statefulset.kubernetes.io/pod-name", `"${X}"`),
			pods:     statefulSet, to: "shop/StatefulSet/web", why: "placeholder"},
		{name: "NotIn of a filled in job name", selector: notIn("job-name", `"${X}"`),
			pods: job, to: "shop/Job/web", why: "placeholder"},
		{name: "a filled in label beside a pod index",
			selector: "{matchExpressions: [{key: app, operator: NotIn, values: [db]}," +
				" {key: apps.kubernetes.io/pod-index, operator: Exists}]}",
			pods: workload("apps/v1", "StatefulSet", "web", `"${APP}"`), to: "shop/StatefulSet/web",
			why: "placeholder"},
		// However the name is filled in, another pod of it is left.
		{name: "NotIn of one pod of a filled in StatefulSet",
			selector: notIn("statefulset.kubernetes.io/pod-name", "db-0"),
			pods:     workload("apps/v1", "StatefulSet", "${N}", "web"), to: "shop/StatefulSet/${N}"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := monitorOf("PodMonitor", "shop",
				"{selector: "+tt.selector+", podMetricsEndpoints: [{port: metrics}]}")
			f := check.Finding{From: "shop/PodMonitor.monitoring.coreos.com/m", To: tt.to,
				Reason: "selector", Port: "metrics"}

			assertOutcome(t, check.Run(build(t, m, tt.pods), check.Options{}), f, tt.why)

			// One that has the port is not at fault, whatever is in doubt.
			named := monitorOf("PodMonitor", "shop",
				"{selector: "+tt.selector+", podMetricsEndpoints: [{port: http}]}")
			report := check.Run(build(t, named, tt.pods), check.Options{})
			assertFindings(t, report)
			assertSkips(t, report)
		})
	}
}

// Kubernetes reads a null label as an empty one, and so does the graph.
func TestRun_MonitorOfNullLabel(t *testing.T) {
	svc := "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop, labels: {app: web, note: null}}\n" +
		"spec: {ports: [{port: 80}]}"

	assertFindings(t, check.Run(build(t, serviceMonitor("metrics"), svc), check.Options{}),
		check.Finding{From: "shop/ServiceMonitor.monitoring.coreos.com/m", To: "shop/Service/web",
			Reason: "selector", Port: "metrics"})
}

// A declaration without a namespace looks in every one, but the other one of the
// same object does not. A pod elsewhere makes no plain selector a placeholder.
func TestRun_SelectorOfTwoDeclarations(t *testing.T) {
	bare := "apiVersion: v1\nkind: Service\nmetadata: {name: api}\nspec: {selector: {app: other}}"
	written := "apiVersion: v1\nkind: Service\nmetadata: {name: api, namespace: default}\n" +
		"spec: {selector: {app: web}}"
	pod := "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: elsewhere, labels: {app: web}}\n" +
		"spec: {containers: [{name: c}]}"
	local := "apiVersion: v1\nkind: Pod\nmetadata: {name: q, namespace: default, labels: {app: db}}\n" +
		"spec: {containers: [{name: c}]}"

	report := check.Run(build(t, written, bare, pod, local), selectors)

	assertFindings(t, report,
		emptySelector("default/Service/api", "app=other"), emptySelector("default/Service/api", "app=web"))
	assertSkips(t, report)
}

// labelledScraped is the Service shop/name, labelled app, with the one port name.
func labelledScraped(name, app, port string) string {
	return fmt.Sprintf("apiVersion: v1\nkind: Service\nmetadata: {name: %s, namespace: shop, labels: {app: %q}}\n"+
		"spec: {ports: [{name: %q, port: 80}]}", name, app, port)
}

// labelledApp is the Deployment shop/name, labelled app, with the one port name.
func labelledApp(name, app, port string) string {
	return fmt.Sprintf("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: %s, namespace: shop}\n"+
		"spec: {template: {metadata: {labels: {app: %q}}, spec: %s}}", name, app, listening(port))
}

// selectingApps are what selects app=${APP} and asks for the port "metrics", each
// with the kind that it selects.
var selectingApps = []struct {
	name, asks, from, kind string
	target                 func(name, app, port string) string
}{
	{"ServiceMonitor", monitorOf("ServiceMonitor", "shop",
		`{selector: {matchLabels: {app: "${APP}"}}, endpoints: [{port: metrics}]}`),
		"shop/ServiceMonitor.monitoring.coreos.com/m", "Service", labelledScraped},
	{"PodMonitor", monitorOf("PodMonitor", "shop",
		`{selector: {matchLabels: {app: "${APP}"}}, podMetricsEndpoints: [{port: metrics}]}`),
		"shop/PodMonitor.monitoring.coreos.com/m", "Deployment", labelledApp},
	{"Service", portService(`{selector: {app: "${APP}"}, ports: [{port: 80, targetPort: metrics}]}`),
		"shop/Service/web", "Deployment", labelledApp},
}

// One object with the port is enough, and another may be selected once the
// "${...}" is filled in.
func TestRun_PlaceholderMaybeSelected(t *testing.T) {
	for _, s := range selectingApps {
		lacking := s.target("b", "${APP}", "other")
		f := check.Finding{From: s.from, To: "shop/" + s.kind + "/b", Reason: "selector", Port: "metrics"}
		for _, tt := range []struct {
			name  string
			other string
			opts  check.Options
			why   string
		}{
			{name: "one that may be selected has it", other: s.target("c", "web", "metrics"), why: "placeholder"},
			{name: "one that may be selected lacks it", other: s.target("c", "web", "other")},
			{name: "one that cannot be selected has it",
				other: strings.Replace(s.target("c", "web", "metrics"), "app: ", "tier: ", 1)},
			{name: "one in another namespace has it",
				other: strings.Replace(s.target("c", "web", "metrics"), "namespace: shop", "namespace: ops", 1)},
			{name: "as written", other: s.target("c", "web", "metrics"), opts: asWritten},
			{name: "in a complete input", other: s.target("c", "web", "metrics"), opts: check.Options{Complete: true}},
		} {
			t.Run(s.name+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, s.asks, lacking, tt.other), tt.opts)

				assertOutcome(t, report, f, tt.why)
			})
		}
	}
}

// What check skips as unsure was never reported, so it is not fixed.
func TestChanges_PlaceholderUnsure(t *testing.T) {
	for _, s := range selectingApps {
		lacking := s.target("b", "${APP}", "other")
		line := []string{s.from + " -> shop/" + s.kind + "/b (selector): port metrics not in input"}

		t.Run(s.name+" one that may be selected has the port", func(t *testing.T) {
			has := s.target("c", "web", "metrics")

			broken, fixed := changesOf(t, []string{s.asks, lacking, has},
				[]string{s.asks, s.target("b", "${APP}", "metrics"), has})

			assert.Empty(t, broken)
			assert.Empty(t, fixed)
		})
		t.Run(s.name+" none may be selected besides", func(t *testing.T) {
			broken, fixed := changesOf(t, []string{s.asks, lacking},
				[]string{s.asks, s.target("b", "${APP}", "metrics")})

			assert.Empty(t, broken)
			assert.Equal(t, line, references(fixed))
		})
	}

	for _, kind := range []struct {
		name, field, kind string
		target            func(name, app, port string) string
	}{
		{"ServiceMonitor", "endpoints", "Service", labelledScraped},
		{"PodMonitor", "podMetricsEndpoints", "Deployment", labelledApp},
	} {
		monitor := monitorOf(kind.name, "shop", "{selector: {matchExpressions: [{key: app, operator: NotIn, "+
			"values: [web]}]}, "+kind.field+": [{port: metrics}]}")
		for _, tt := range []struct {
			name, app string
			fixed     []string
		}{
			{name: "of one that may be left out", app: "${APP}"},
			{name: "of one that is surely selected", app: "db",
				fixed: []string{"shop/" + kind.name + ".monitoring.coreos.com/m -> shop/" + kind.kind +
					"/b (selector): port metrics not in input"}},
		} {
			t.Run(kind.name+" NotIn "+tt.name, func(t *testing.T) {
				broken, fixed := changesOf(t, []string{monitor, kind.target("b", tt.app, "other")},
					[]string{monitor, kind.target("b", tt.app, "metrics")})

				assert.Empty(t, broken)
				assert.ElementsMatch(t, tt.fixed, references(fixed))
			})
		}
	}
}

// The same "${...}" is filled in the same way wherever it is written, so more
// text beside it makes another value, which nothing that is selected can be.
func TestRun_PlaceholderSameText(t *testing.T) {
	pod := func(name, app, port string) string {
		return fmt.Sprintf("apiVersion: v1\nkind: Pod\nmetadata: {name: %s, namespace: shop, labels: {app: %q}}\n"+
			"spec: %s", name, app, listening(port))
	}
	svc := func(name, app, port string) string {
		return fmt.Sprintf("apiVersion: v1\nkind: Service\nmetadata: {name: %s, namespace: shop, labels: {app: %q}}\n"+
			"spec: {ports: [{port: 80, name: %s}]}", name, app, port)
	}
	monitor := func(kind, field, app string) string {
		return monitorOf(kind, "shop", fmt.Sprintf("{selector: {matchLabels: {app: %q}}, %s: [{port: http}]}", app, field))
	}
	for _, kind := range []struct {
		name     string
		selector func(app string) string
		target   func(name, app, port string) string
		finding  check.Finding
	}{
		{"Service", func(app string) string {
			return portService(fmt.Sprintf("{selector: {app: %q}, ports: [{port: 80, targetPort: http}]}", app))
		}, pod, check.Finding{From: "shop/Service/web", To: "shop/Pod/web", Reason: "selector", Port: "http"}},
		{"PodMonitor", func(app string) string { return monitor("PodMonitor", "podMetricsEndpoints", app) },
			pod, check.Finding{From: "shop/PodMonitor.monitoring.coreos.com/m", To: "shop/Pod/web",
				Reason: "selector", Port: "http"}},
		{"ServiceMonitor", func(app string) string { return monitor("ServiceMonitor", "endpoints", app) },
			svc, check.Finding{From: "shop/ServiceMonitor.monitoring.coreos.com/m", To: "shop/Service/web",
				Reason: "selector", Port: "http"}},
	} {
		for _, tt := range []struct {
			name, asked, other string
			why                string
		}{
			{name: "text after it", asked: "${APP}", other: "${APP}-a"},
			{name: "text before it", asked: "${APP}", other: "a-${APP}"},
			{name: "text after the one asked for", asked: "${APP}-a", other: "${APP}"},
			{name: "text before the one asked for", asked: "a-${APP}", other: "${APP}"},
			{name: "a plain one", asked: "${APP}", other: "web", why: "placeholder"},
			{name: "another one beside text", asked: "${APP}-a", other: "${NAME}", why: "placeholder"},
			{name: "text on either side", asked: "a-${APP}", other: "${APP}-a", why: "placeholder"},
			{name: "two defaults", asked: "${APP:-a}", other: "${APP:-b}", why: "placeholder"},
		} {
			t.Run(kind.name+" "+tt.name, func(t *testing.T) {
				g := build(t, kind.selector(tt.asked), kind.target("web", tt.asked, "web"),
					kind.target("worker", tt.other, "http"))

				report := check.Run(g, check.Options{})

				assertOutcome(t, report, kind.finding, tt.why)
			})
		}
	}
}

// A source that is never blamed does not make the finding sure, when what lacks
// the port may be left out.
func TestRun_PlaceholderMonitorNeverBlamed(t *testing.T) {
	monitor := monitorOf("PodMonitor", "shop", "{selector: {matchExpressions: "+
		"[{key: tier, operator: NotIn, values: [batch]}]}, podMetricsEndpoints: [{port: metrics}]}")
	source := func(apiVersion, kind, name, tier, spec string) string {
		if kind != "Pod" {
			spec = "{template: {metadata: {labels: {tier: " + tier + "}}, spec: " + spec + "}}"
		}
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {name: " + name +
			", namespace: shop, labels: {tier: " + tier + "}}\nspec: " + spec
	}
	const bare = "{containers: [{name: c}]}"
	worker := func(tier string) string { return source("apps/v1", "Deployment", "worker", tier, listening("http")) }
	pod := source("v1", "Pod", "smoke", "test", bare)
	f := check.Finding{From: "shop/PodMonitor.monitoring.coreos.com/m", To: "shop/Deployment/worker",
		Reason: "selector", Port: "metrics"}

	for _, tt := range []struct {
		name    string
		sources []string
		opts    check.Options
		why     string
	}{
		{"a Pod without ports", []string{pod, worker(`"${TIER}"`)}, check.Options{}, "placeholder"},
		{"a Job without ports", []string{source("batch/v1", "Job", "j", "test", bare), worker(`"${TIER}"`)},
			check.Options{}, "placeholder"},
		{"no filled in label", []string{pod, worker("web")}, check.Options{}, ""},
		{"a Pod that can be blamed", []string{source("v1", "Pod", "smoke", "test", listening("http")),
			worker(`"${TIER}"`)}, check.Options{}, ""},
		{"a workload that is surely selected", []string{source("apps/v1", "StatefulSet", "db", "db", bare),
			worker(`"${TIER}"`)}, check.Options{}, ""},
		{"as written", []string{pod, worker(`"${TIER}"`)}, asWritten, ""},
		{"in a complete input", []string{pod, worker(`"${TIER}"`)}, check.Options{Complete: true}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append(tt.sources, monitor)...), tt.opts)

			assertOutcome(t, report, f, tt.why)
		})
	}
}

// A namespace that a monitor names may be filled in with that of any object.
func TestRun_PlaceholderMonitorNamespace(t *testing.T) {
	monitored := func(kind, field, names string) string {
		return monitorOf(kind, "mon", "{selector: {matchLabels: {app: web}}, namespaceSelector: {matchNames: "+
			names+"}, "+field+": [{port: http}]}")
	}
	service := func(namespace, app, port string) string {
		return "apiVersion: v1\nkind: Service\nmetadata: {name: s, namespace: " + namespace +
			", labels: {app: " + app + "}}\nspec: {ports: [{name: " + port + ", port: 80}]}"
	}
	deployment := func(namespace, app, port string) string {
		return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: s, namespace: " + namespace + "}\n" +
			"spec: {template: {metadata: {labels: {app: " + app + "}}, spec: " + listening(port) + "}}"
	}
	for _, kind := range []struct {
		name, field, kind string
		target            func(namespace, app, port string) string
	}{
		{"ServiceMonitor", "endpoints", "Service", service},
		{"PodMonitor", "podMetricsEndpoints", "Deployment", deployment},
	} {
		f := check.Finding{From: "mon/" + kind.name + ".monitoring.coreos.com/m", To: "a/" + kind.kind + "/s",
			Reason: "selector", Port: "http"}
		for _, tt := range []struct {
			name, names, other string
			opts               check.Options
			why                string
		}{
			{name: "one there has it", names: `[a, "${NS}"]`, other: kind.target("prod", "web", "http"),
				why: "placeholder"},
			{name: "one there with a filled in label has it", names: `[a, "${NS}"]`,
				other: kind.target("prod", `"${APP}"`, "http"), why: "placeholder"},
			{name: "text around that fits", names: `[a, "p-${NS}"]`, other: kind.target("p-eu", "web", "http"),
				why: "placeholder"},
			{name: "one in a filled in namespace has it", names: "[a, prod]",
				other: kind.target(`"${NS}"`, "web", "http"), why: "placeholder"},
			{name: "one in a filled in namespace that fits has it", names: "[a, p-eu]",
				other: kind.target(`"p-${NS}"`, "web", "http"), why: "placeholder"},
			{name: "one in a filled in namespace lacks it", names: "[a, prod]",
				other: kind.target(`"${NS}"`, "web", "other")},
			{name: "one in a filled in namespace that does not fit", names: "[a, prod]",
				other: kind.target(`"x-${NS}"`, "web", "http")},
			{name: "no filled in namespace", names: "[a]", other: kind.target("prod", "web", "http")},
			{name: "text around that does not fit", names: `[a, "p-${NS}"]`,
				other: kind.target("prod", "web", "http")},
			{name: "one there lacks it", names: `[a, "${NS}"]`, other: kind.target("prod", "web", "other")},
			{name: "one there that is not selected", names: `[a, "${NS}"]`,
				other: kind.target("prod", "db", "http")},
			{name: "as written", names: `[a, "${NS}"]`, other: kind.target("prod", "web", "http"), opts: asWritten},
			{name: "in a complete input", names: `[a, "${NS}"]`, other: kind.target("prod", "web", "http"),
				opts: check.Options{Complete: true}},
		} {
			t.Run(kind.name+" "+tt.name, func(t *testing.T) {
				g := build(t, monitored(kind.name, kind.field, tt.names), kind.target("a", "web", "other"), tt.other)

				report := check.Run(g, tt.opts)

				assertOutcome(t, report, f, tt.why)
			})
		}
	}
}

// matchNames may name the namespace of the monitor itself, and an object in a
// filled in namespace may be in that one too. Without matchNames the monitor
// looks in its own namespace as written.
func TestRun_PlaceholderMonitorNamesOwnNamespace(t *testing.T) {
	for _, kind := range []struct {
		name, field, kind string
		target            func(name, app, port string) string
	}{
		{"ServiceMonitor", "endpoints", "Service", labelledScraped},
		{"PodMonitor", "podMetricsEndpoints", "Deployment", labelledApp},
	} {
		monitor := func(names string) string {
			return monitorOf(kind.name, "shop",
				"{selector: {matchLabels: {app: web}}, "+names+kind.field+": [{port: metrics}]}")
		}
		const named = "namespaceSelector: {matchNames: [shop]}, "
		elsewhere := func(namespace, port string) string {
			return strings.Replace(kind.target("c", "web", port), "namespace: shop", "namespace: "+namespace, 1)
		}
		f := check.Finding{From: "shop/" + kind.name + ".monitoring.coreos.com/m", To: "shop/" + kind.kind + "/b",
			Reason: "selector", Port: "metrics"}
		for _, tt := range []struct {
			name, names, other string
			why                string
		}{
			{"one in a filled in namespace has it", named, elsewhere(`"${NS}"`, "metrics"), "placeholder"},
			{"one in a plain namespace has it", named, elsewhere("prod", "metrics"), ""},
			{"one in a filled in namespace lacks it", named, elsewhere(`"${NS}"`, "other"), ""},
			{"without matchNames", "", elsewhere(`"${NS}"`, "metrics"), ""},
		} {
			t.Run(kind.name+" "+tt.name, func(t *testing.T) {
				g := build(t, monitor(tt.names), kind.target("b", "web", "other"), tt.other)

				assertOutcome(t, check.Run(g, check.Options{}), f, tt.why)
			})
		}
	}
}

// A StatefulSet name with a "${...}" may leave no room for a stand-in in the name
// of its pod, which is still selected by that name.
func TestRun_PlaceholderLongPodName(t *testing.T) {
	prefix := strings.Repeat("n", 52)
	for _, tt := range []struct {
		name, set, ordinal, port string
		missing                  bool
	}{
		{"a long name", prefix + "${X}", "0", "http", true},
		{"another ordinal", prefix + "${X}", "2", "http", true},
		{"a long name whose pod has the port", prefix + "${X}", "0", "web", false},
		{"the same without the placeholder", prefix, "0", "http", true},
		{"a short name", "n${X}", "0", "http", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := portService(`{selector: {statefulset.kubernetes.io/pod-name: "` + tt.set + "-" + tt.ordinal +
				`"}, ports: [{port: 80, targetPort: ` + tt.port + `}]}`)
			set := "apiVersion: apps/v1\nkind: StatefulSet\nmetadata: {name: \"" + tt.set + "\", namespace: shop}\n" +
				"spec: {template: {metadata: {labels: {a: b}}, spec: " + listening("web") + "}}"

			report := check.Run(build(t, svc, set), check.Options{Selectors: true})

			assertSkips(t, report)
			if !tt.missing {
				assertFindings(t, report)
				return
			}
			assertFindings(t, report, check.Finding{From: "shop/Service/web", To: "shop/StatefulSet/" + tt.set,
				Reason: "selector", Port: tt.port})
		})
	}
}

// Filling in may make a Service ExternalName, whose selector Kubernetes ignores.
func TestRun_PlaceholderServiceTypeSelector(t *testing.T) {
	typo := func(more string) string { return service("{selector: {app: api-v2}" + more + "}") }
	const later = `, type: "${TYPE}"`

	for _, tt := range []struct {
		name      string
		manifests []string
		opts      check.Options
		why       string
	}{
		{name: "a filled in type", manifests: []string{typo(later)}, why: "placeholder"},
		{name: "a type that may be ExternalName", manifests: []string{typo(`, type: "External${KIND}"`)},
			why: "placeholder"},
		{name: "a type in another declaration", manifests: []string{typo(""), service("{type: \"${TYPE}\"}")},
			why: "placeholder"},
		{name: "a plain type", manifests: []string{typo(", type: ClusterIP")}},
		{name: "a type that cannot be ExternalName", manifests: []string{typo(`, type: "Node${KIND}"`)}},
		{name: "a filled in clusterIP, which leaves the selector", manifests: []string{typo(`, clusterIP: "${IP}"`)}},
		{name: "as written", manifests: []string{typo(later)}, opts: check.Options{AsWritten: true}},
		{name: "in a complete input", manifests: []string{typo(later)}, opts: check.Options{Complete: true}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.Selectors = true
			g := build(t, append(tt.manifests, labelled("{app: api}"))...)

			assertOutcome(t, check.Run(g, tt.opts), typoFinding, tt.why)
		})
	}
}
