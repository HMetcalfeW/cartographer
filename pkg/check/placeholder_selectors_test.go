package check_test

import (
	"fmt"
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
