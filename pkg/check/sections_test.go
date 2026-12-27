package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
)

// listenerGateway is a Gateway named gw with the listeners, in namespace if one is given.
func listenerGateway(namespace string, listeners ...string) string {
	// Without a gatewayClassName, which would be a link of its own.
	spec := "{addresses: []"
	if len(listeners) > 0 {
		names := make([]string, len(listeners))
		for i, name := range listeners {
			names[i] = "{name: " + name + ", port: 80, protocol: HTTP}"
		}
		spec += ", listeners: [" + strings.Join(names, ", ") + "]"
	}
	return "apiVersion: gateway.networking.k8s.io/v1\nkind: Gateway\nmetadata: {name: gw" +
		namespaceField(namespace) + "}\nspec: " + spec + "}"
}

// attached is a route named in, in namespace if one is given, with the parentRefs.
func attached(kind, namespace string, parentRefs ...string) string {
	return "apiVersion: gateway.networking.k8s.io/v1\nkind: " + kind + "\nmetadata: {name: in" +
		namespaceField(namespace) + "}\nspec: {parentRefs: [" + strings.Join(parentRefs, ", ") + "]}"
}

func sectionFinding(from, to, section string) check.Finding {
	return check.Finding{From: from, To: to, Reason: "parentRef", Section: section}
}

var httpsSection = sectionFinding("shop/HTTPRoute/in", "shop/Gateway/gw", "https")

// listenerSet is listenerGateway for a ListenerSet named gw.
func listenerSet(namespace string, listeners ...string) string {
	return strings.Replace(listenerGateway(namespace, listeners...), "kind: Gateway", "kind: ListenerSet", 1)
}

// assertNoSections is for inputs that lack a whole object, which is a finding
// of its own.
func assertNoSections(t *testing.T, report check.Report) {
	t.Helper()
	for _, f := range report.Findings {
		assert.Empty(t, f.Section, "finding %v", f)
	}
	for _, s := range report.Skipped {
		assert.Empty(t, s.Section, "skip %v", s)
	}
}

func TestRun_Sections(t *testing.T) {
	for _, kind := range []string{"HTTPRoute", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute"} {
		t.Run(kind, func(t *testing.T) {
			wrong := check.Run(build(t, attached(kind, "shop", "{name: gw, sectionName: https}"), listenerGateway("shop", "http")),
				check.Options{})
			right := check.Run(build(t, attached(kind, "shop", "{name: gw, sectionName: http}"), listenerGateway("shop", "http")),
				check.Options{})

			assertOutcome(t, wrong, sectionFinding("shop/"+kind+"/in", "shop/Gateway/gw", "https"), "")
			assertNothing(t, right)
		})
	}
}

// The listeners of a ListenerSet and of its Gateway are not those of each other.
func TestRun_SectionsOfAListenerSet(t *testing.T) {
	gateway, set := listenerGateway("shop", "http"), listenerSet("shop", "tls")
	ofSet := func(section string) string { return "{name: gw, kind: ListenerSet, sectionName: " + section + "}" }
	missing := func(kind, section string) check.Finding {
		return sectionFinding("shop/HTTPRoute/in", "shop/"+kind+"/gw", section)
	}

	for _, kind := range []string{"HTTPRoute", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute"} {
		t.Run(kind, func(t *testing.T) {
			wrong := check.Run(build(t, attached(kind, "shop", ofSet("https")), set), check.Options{})

			assertOutcome(t, wrong, sectionFinding("shop/"+kind+"/in", "shop/ListenerSet/gw", "https"), "")
			assertNothing(t, check.Run(build(t, attached(kind, "shop", ofSet("tls")), set), check.Options{}))
		})
	}

	t.Run("a listener of the Gateway", func(t *testing.T) {
		report := check.Run(build(t, attached("HTTPRoute", "shop", ofSet("http")), gateway, set), check.Options{})

		assertOutcome(t, report, missing("ListenerSet", "http"), "")
	})

	t.Run("a listener of the ListenerSet", func(t *testing.T) {
		route := attached("HTTPRoute", "shop", "{name: gw, sectionName: tls}")

		assertOutcome(t, check.Run(build(t, route, gateway, set), check.Options{}), missing("Gateway", "tls"), "")
	})

	t.Run("each parent by its own", func(t *testing.T) {
		route := attached("HTTPRoute", "shop", "{name: gw, sectionName: a}", ofSet("b"))

		assertFindings(t, check.Run(build(t, route, gateway, set), check.Options{}),
			missing("Gateway", "a"), missing("ListenerSet", "b"))
	})
}

func TestRun_SectionsFound(t *testing.T) {
	const written = "{name: gw, namespace: shop, group: gateway.networking.k8s.io, kind: Gateway, sectionName: https}"

	tests := []struct {
		name      string
		manifests []string
		want      check.Finding
	}{
		{"group and kind written", []string{attached("HTTPRoute", "shop", written), listenerGateway("shop", "http")}, httpsSection},
		{"an empty kind, which is a Gateway",
			[]string{attached("HTTPRoute", "shop", `{name: gw, kind: "", sectionName: https}`), listenerGateway("shop", "http")},
			httpsSection},
		{"a Gateway in the written namespace",
			[]string{attached("HTTPRoute", "apps", written), listenerGateway("shop", "http")},
			sectionFinding("apps/HTTPRoute/in", "shop/Gateway/gw", "https")},
		{"neither writes a namespace",
			[]string{attached("HTTPRoute", "", "{name: gw, sectionName: https}"), listenerGateway("", "http")},
			sectionFinding("default/HTTPRoute/in", "default/Gateway/gw", "https")},
		{"no Gateway of the ID has it",
			[]string{attached("HTTPRoute", "shop", "{name: gw, sectionName: https}"), listenerGateway("shop", "http"), listenerGateway("shop", "tcp")},
			httpsSection},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertOutcome(t, check.Run(build(t, tt.manifests...), check.Options{}), tt.want, "")
		})
	}
}

func TestRun_SectionOnTheSecondGatewayOfAnID(t *testing.T) {
	route := attached("HTTPRoute", "shop", "{name: gw, sectionName: https}")

	assertNothing(t, check.Run(build(t, route, listenerGateway("shop", "http"), listenerGateway("shop", "https")), check.Options{}))
	assertNothing(t, check.Run(build(t, route, listenerGateway("shop", "https"), listenerGateway("shop", "http")), check.Options{}))
}

func TestRun_SectionsNotReported(t *testing.T) {
	https := func(ref string) string {
		return attached("HTTPRoute", "shop", "{name: gw, sectionName: https"+ref+"}")
	}
	http := listenerGateway("shop", "http")
	withListeners := func(listeners string) string {
		return "apiVersion: gateway.networking.k8s.io/v1\nkind: Gateway\nmetadata: {name: gw, namespace: shop}\n" +
			"spec: {listeners: " + listeners + "}"
	}

	tests := []struct {
		name      string
		manifests []string
	}{
		{"no section", []string{attached("HTTPRoute", "shop", "{name: gw}"), http}},
		{"Gateway not in input", []string{https("")}},
		{"Gateway only in another namespace", []string{https(""), listenerGateway("ops", "http")}},
		{"route without a namespace", []string{attached("HTTPRoute", "", "{name: gw, sectionName: https}"), listenerGateway("ops", "http")}},
		{"Gateway without a namespace", []string{https(""), listenerGateway("", "http")}},
		{"another namespace written", []string{https(", namespace: ops"), http}},
		{"namespace is not a string", []string{https(", namespace: 7"), http}},
		{"ListenerSet with the listener", []string{https(", kind: ListenerSet"), listenerSet("shop", "https")}},
		{"ListenerSet not in input", []string{https(", kind: ListenerSet"), http}},
		{"ListenerSet only in another namespace", []string{https(", kind: ListenerSet"), listenerSet("ops", "http")}},
		{"ListenerSet without listeners", []string{https(", kind: ListenerSet"), listenerSet("shop")}},
		{"ListenerSet of another group", []string{https(", kind: ListenerSet, group: example.com"), listenerSet("shop", "http")}},
		{"section in the parentRef of a ListenerSet", []string{
			"apiVersion: gateway.networking.k8s.io/v1\nkind: ListenerSet\nmetadata: {name: in, namespace: shop}\n" +
				"spec: {parentRef: {name: gw, sectionName: https}}", http}},
		{"section only in a second declaration of the route under v1", []string{
			attached("HTTPRoute", "shop", "{name: gw}"),
			strings.Replace(https(""), "gateway.networking.k8s.io/v1", "v1", 1), http}},
		{"Service", []string{https(`, kind: Service, group: ""`), http,
			"apiVersion: v1\nkind: Service\nmetadata: {name: gw, namespace: shop}"}},
		{"Gateway of another group", []string{https(", group: networking.istio.io"), http}},
		{"core group", []string{https(`, group: ""`), http}},
		{"route of another group", []string{
			strings.Replace(https(""), "gateway.networking.k8s.io/v1", "example.com/v1", 1), http}},
		{"section filled in later", []string{attached("HTTPRoute", "shop", `{name: gw, sectionName: "${SECTION}"}`), http}},
		{"listener filled in later", []string{https(""), listenerGateway("shop", "http", `"${NAME}"`)}},
		{"no listeners", []string{https(""), listenerGateway("shop")}},
		{"empty listeners", []string{https(""), withListeners("[]")}},
		{"listeners is a mapping", []string{https(""), withListeners("{name: http}")}},
		{"a listener is a value", []string{https(""), withListeners("[http]")}},
		{"a listener name is a number", []string{https(""), withListeners("[{name: 7}]")}},
		{"a listener without a name", []string{https(""), withListeners("[{port: 80}]")}},
		{"one of two declarations cannot be read", []string{https(""), http, withListeners("x")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertNoSections(t, check.Run(build(t, tt.manifests...), check.Options{}))
		})
	}
}

// A parentRef to something else of the name is not one to the Gateway, which
// the route is linked to as well.
func TestRun_SectionOfAnotherParentOfTheName(t *testing.T) {
	for name, ref := range map[string]string{
		"ListenerSet":             "kind: ListenerSet",
		"Service":                 `kind: Service, group: ""`,
		"another group":           "group: networking.istio.io",
		"core group":              `group: ""`,
		"apiGroup of another":     "apiGroup: networking.istio.io",
		"apiVersion of another":   "apiVersion: networking.istio.io/v1",
		"apiGroup not a string":   "apiGroup: 7",
		"apiVersion not a string": "apiVersion: 7",
	} {
		t.Run(name, func(t *testing.T) {
			route := attached("HTTPRoute", "shop", "{name: gw}", "{name: gw, sectionName: https, "+ref+"}")

			assertNoSections(t, check.Run(build(t, route, listenerGateway("shop", "http")), check.Options{}))
		})
	}
}

// The missing Gateway is the only finding of its route.
func TestRun_SectionOfAGatewayNotInInput(t *testing.T) {
	report := check.Run(build(t,
		attached("HTTPRoute", "shop", "{name: gw, sectionName: https}"),
		"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: shop}",
	), check.Options{})

	assertFindings(t, report, check.Finding{From: "shop/HTTPRoute/in", To: "shop/Gateway/gw", Reason: "parentRef"})
}

func TestRun_SectionsOfOneRoute(t *testing.T) {
	report := check.Run(build(t,
		attached("HTTPRoute", "shop", "{name: gw, sectionName: web}", "{name: gw, sectionName: https}",
			"{name: gw, sectionName: http}", "{name: gw, sectionName: web, port: 80}"),
		listenerGateway("shop", "http"),
	), check.Options{})

	assertFindings(t, report, httpsSection, sectionFinding("shop/HTTPRoute/in", "shop/Gateway/gw", "web"))
}

func TestRun_SectionEscapes(t *testing.T) {
	route := attached("HTTPRoute", "shop", "{name: gw, sectionName: https}")
	annotated := strings.Replace(route, "namespace: shop}",
		`namespace: shop, annotations: {cartographer/ignore-missing: "Gateway/gw: known"}}`, 1)

	tests := []struct {
		name, route string
		opts        check.Options
		why         string
	}{
		{"excluded route", route, check.Options{Excluded: only("shop/HTTPRoute/in")}, "excluded"},
		{"excluded Gateway", route, check.Options{Excluded: only("shop/Gateway/gw")}, "excluded"},
		{"annotated", annotated, check.Options{}, "annotated"},
		{"baselined", route, check.Options{Baseline: []check.Finding{httpsSection}}, "baselined"},
		{"assumed to exist", route, check.Options{AssumeExists: patterns(t, "Gateway/*")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertOutcome(t, check.Run(build(t, tt.route, listenerGateway("shop", "http")), tt.opts), httpsSection, tt.why)
		})
	}
}

func TestReport_Section(t *testing.T) {
	report := check.Run(build(t,
		attached("HTTPRoute", "shop", "{name: gw, sectionName: https}"), listenerGateway("shop", "http"),
	), check.Options{})

	const message = `shop/HTTPRoute/in -> shop/Gateway/gw (parentRef): section "https" not in input`
	assert.Equal(t, "ERROR "+message+"\n1 broken reference\n", report.Text())
	assert.Equal(t, "::error title=cartographer::"+message+"\n1 broken reference\n", report.GitHub())
	assert.Equal(t, `{
  "schemaVersion": 1,
  "findings": [
    {
      "from": "shop/HTTPRoute/in",
      "to": "shop/Gateway/gw",
      "reason": "parentRef",
      "section": "https"
    }
  ],
  "skipped": []
}
`, report.JSON())
}

func TestReport_SectionHostile(t *testing.T) {
	report := check.Run(build(t,
		attached("HTTPRoute", "shop", `{name: gw, sectionName: "a\r\n::error::x\u001b[2K"}`), listenerGateway("shop", "http"),
	), check.Options{})

	assert.Equal(t, `ERROR shop/HTTPRoute/in -> shop/Gateway/gw (parentRef): section "a\r\n::error::x\x1b[2K" not in input`+
		"\n1 broken reference\n", report.Text())
	assert.Equal(t, 2, strings.Count(report.GitHub(), "\n"))
}

func TestReadBaseline_Section(t *testing.T) {
	g := build(t, attached("HTTPRoute", "shop", "{name: gw, sectionName: https}"), listenerGateway("shop", "http"))
	baseline, err := check.ReadBaseline(strings.NewReader(check.Run(g, check.Options{}).JSON()))
	require.NoError(t, err)
	require.Equal(t, []check.Finding{httpsSection}, baseline)

	report := check.Run(g, check.Options{Baseline: baseline})

	assertOutcome(t, report, httpsSection, "baselined")
	assert.Zero(t, report.Stale)
}

// An entry written before findings had a section reads as before, and does not
// stand for a section of the same link.
func TestReadBaseline_WithoutSection(t *testing.T) {
	baseline, err := check.ReadBaseline(strings.NewReader(`{"schemaVersion": 1, "findings": [
		{"from": "shop/HTTPRoute/in", "to": "shop/Gateway/gw", "reason": "parentRef"}]}`))
	require.NoError(t, err)

	route := attached("HTTPRoute", "shop", "{name: gw, sectionName: https}")
	report := check.Run(build(t, route, listenerGateway("shop", "http")), check.Options{Baseline: baseline})

	assertFindings(t, report, httpsSection)
	assert.Equal(t, 1, report.Stale)

	gone := check.Run(build(t, route, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c, namespace: shop}"),
		check.Options{Baseline: baseline})

	assertFindings(t, gone)
	assert.Zero(t, gone.Stale)
}
