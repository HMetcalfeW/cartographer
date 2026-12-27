package dependency_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// shopManifest is an object shop/name with the labels and spec, as flow YAML.
func shopManifest(apiVersion, kind, name, labels, spec string) string {
	return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: %q, namespace: shop, labels: %s}\nspec: %s\n",
		apiVersion, kind, name, labels, spec)
}

func shopPod(name, labels string) string {
	return shopManifest("v1", "Pod", name, labels, "{containers: [{name: c}]}")
}

func shopService(spec string) string { return shopManifest("v1", "Service", "s", "{}", spec) }

func shopPolicy(selector string) string {
	return shopManifest("networking.k8s.io/v1", "NetworkPolicy", "np", "{}", "{podSelector: "+selector+"}")
}

func shopBudget(selector string) string {
	return shopManifest("policy/v1", "PodDisruptionBudget", "pdb", "{}", "{selector: "+selector+"}")
}

// filled matches a "${...}" with no braces in it.
var filled = regexp.MustCompile(`\$\{[^{}]*\}`)

// assertAsPlainWords holds the edges of manifest against those of the same input
// with a plain word for each "${...}".
func assertAsPlainWords(t *testing.T, manifest string, edges []string) {
	t.Helper()
	words := map[string]string{}
	plain := filled.ReplaceAllStringFunc(manifest, func(s string) string {
		if words[s] == "" {
			words[s] = fmt.Sprintf("plain%dq", len(words))
		}
		return words[s]
	})
	got := edgeList(buildYAML(t, plain, dependency.Options{}))
	for i := range got {
		for later, word := range words {
			got[i] = strings.ReplaceAll(got[i], word, later)
		}
	}
	assert.ElementsMatch(t, edges, got, "with plain words")
}

func TestBuild_PlaceholderSelectors(t *testing.T) {
	const (
		service = "shop/Service/s -selector-> shop/Pod/p"
		policy  = "shop/NetworkPolicy/np -podSelector-> shop/Pod/p"
		budget  = "shop/PodDisruptionBudget/pdb -pdbSelector-> shop/Pod/p"
		monitor = "shop/ServiceMonitor.monitoring.coreos.com/m -selector-> shop/Service/s"
		scraper = "shop/PodMonitor.monitoring.coreos.com/m -selector-> shop/Pod/p"
	)
	later := shopPod("p", `{app: "${APP}"}`)
	plain := shopPod("p", "{app: web}")
	monitorOf := func(kind, selector string) string {
		return shopManifest("monitoring.coreos.com/v1", kind, "m", "{}", "{selector: "+selector+"}")
	}
	expression := func(operator, values string) string {
		return "{matchExpressions: [{key: app, operator: " + operator + ", values: " + values + "}]}"
	}
	// More words than a label value has room for.
	long := strings.Repeat("${A}", 12)

	for _, tt := range []struct {
		name      string
		manifests []string
		edges     []string
	}{
		{"Service", []string{shopService(`{selector: {app: "${APP}"}}`), later}, []string{service}},
		{"Service, another name", []string{shopService(`{selector: {app: "${NAME}"}}`), later}, nil},
		{"Service, a plain label", []string{shopService(`{selector: {app: "${APP}"}}`), plain}, nil},
		{"a plain Service", []string{shopService("{selector: {app: web}}"), later}, nil},
		{"with text around", []string{shopService(`{selector: {app: "a-${APP}-z"}}`),
			shopPod("p", `{app: "a-${APP}-z"}`)}, []string{service}},
		{"with other text around", []string{shopService(`{selector: {app: "a-${APP}"}}`),
			shopPod("p", `{app: "b-${APP}"}`)}, nil},
		{"with a default", []string{shopService(`{selector: {app: "${APP:-my app}"}}`),
			shopPod("p", `{app: "${APP:-my app}"}`)}, []string{service}},
		{"a long value", []string{shopService(fmt.Sprintf("{selector: {app: %q}}", long)),
			shopPod("p", fmt.Sprintf("{app: %q}", long))}, []string{service}},
		{"one label of two", []string{shopService(`{selector: {app: "${APP}", tier: db}}`), later}, nil},
		{"both labels", []string{shopService(`{selector: {app: "${APP}", tier: "${TIER}"}}`),
			shopPod("p", `{app: "${APP}", tier: "${TIER}"}`)}, []string{service}},

		{"NetworkPolicy matchLabels", []string{shopPolicy(`{matchLabels: {app: "${APP}"}}`), later}, []string{policy}},
		{"NetworkPolicy matchLabels, a plain label", []string{shopPolicy(`{matchLabels: {app: "${APP}"}}`), plain}, nil},
		{"In", []string{shopPolicy(expression("In", `[db, "${APP}"]`)), later}, []string{policy}},
		{"In, another name", []string{shopPolicy(expression("In", `[db, "${NAME}"]`)), later}, nil},
		{"NotIn of the label", []string{shopPolicy(expression("NotIn", `["${APP}"]`)), later}, nil},
		{"NotIn of another name", []string{shopPolicy(expression("NotIn", `["${NAME}"]`)), later}, []string{policy}},
		{"NotIn beside a plain label", []string{shopPolicy(expression("NotIn", `["${APP}"]`)), plain}, []string{policy}},
		{"PodDisruptionBudget", []string{shopBudget(`{matchLabels: {app: "${APP}"}}`), later}, []string{budget}},
		{"PodDisruptionBudget, another name", []string{shopBudget(`{matchLabels: {app: "${NAME}"}}`), later}, nil},

		{"ServiceMonitor", []string{monitorOf("ServiceMonitor", `{matchLabels: {app: "${APP}"}}`),
			shopManifest("v1", "Service", "s", `{app: "${APP}"}`, "{}")}, []string{monitor}},
		{"ServiceMonitor, another name", []string{monitorOf("ServiceMonitor", `{matchLabels: {app: "${NAME}"}}`),
			shopManifest("v1", "Service", "s", `{app: "${APP}"}`, "{}")}, nil},
		{"PodMonitor", []string{monitorOf("PodMonitor", expression("In", `["${APP}"]`)), later}, []string{scraper}},

		{"the pod name of a StatefulSet", []string{
			shopService(`{selector: {statefulset.kubernetes.io/pod-name: "${APP}-0"}}`),
			shopManifest("apps/v1", "StatefulSet", "${APP}", "{}", "{template: {}}"),
		}, []string{"shop/Service/s -selector-> shop/StatefulSet/${APP}"}},
		{"the pod name of another StatefulSet", []string{
			shopService(`{selector: {statefulset.kubernetes.io/pod-name: "${APP}-0"}}`),
			shopManifest("apps/v1", "StatefulSet", "${NAME}", "{}", "{template: {}}"),
		}, nil},
		{"the name of a Job", []string{
			shopPolicy(`{matchLabels: {job-name: "${APP}-migrate"}}`),
			shopManifest("batch/v1", "Job", "${APP}-migrate", "{}", "{template: {}}"),
		}, []string{"shop/NetworkPolicy/np -podSelector-> shop/Job/${APP}-migrate"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			manifest := strings.Join(tt.manifests, "---\n")

			edges := edgeList(buildYAML(t, manifest, dependency.Options{}))

			assert.ElementsMatch(t, tt.edges, edges)
			// A default with a space is no plain word, and plain words for all of
			// the long value are too long to be one.
			if !strings.Contains(manifest, ":-") && !strings.Contains(manifest, long) {
				assertAsPlainWords(t, manifest, edges)
			}
		})
	}
}

// A value that is invalid beside its "${...}", or without one, is warned about
// as it is written and ignored.
func TestBuild_PlaceholderSelectorInvalid(t *testing.T) {
	for _, value := range []string{"my app ${APP}", "${APP}/", "-${APP}", "$APP", "$(APP)",
		strings.Repeat("a", 64) + "${APP}"} {
		for _, selector := range []string{
			shopService(fmt.Sprintf("{selector: {app: %q}}", value)),
			shopPolicy(fmt.Sprintf("{matchLabels: {app: %q}}", value)),
		} {
			warnings := buildWarnings(t, selector)

			require.Len(t, warnings, 1, value)
			assert.Equal(t, selectorWarning, warnings[0].message)
			assert.Contains(t, warnings[0].err, fmt.Sprintf("Invalid value: %q", value))
			edges := edgeList(buildYAML(t, selector+"---\n"+shopPod("p", fmt.Sprintf("{app: %q}", value)),
				dependency.Options{}))
			assert.Empty(t, edges, value)
		}
	}

	t.Run("a valid one logs nothing", func(t *testing.T) {
		assert.Empty(t, buildWarnings(t, shopService(`{selector: {app: "${APP}"}}`)))
		assert.Empty(t, buildWarnings(t, shopPolicy(`{matchLabels: {app: "a-${APP}"}}`)))
	})
}

func TestPodSelector_Placeholder(t *testing.T) {
	for _, tt := range []struct{ manifest, text string }{
		{shopService(`{selector: {tier: db, app: "a-${APP}-${ENV}"}}`), "app=a-${APP}-${ENV},tier=db"},
		{shopBudget(`{matchExpressions: [{key: app, operator: NotIn, values: ["${APP}"]}]}`), "app notin (${APP})"},
	} {
		selector, _, err := dependency.PodSelector(parseOne(t, tt.manifest))

		require.NoError(t, err)
		assert.Equal(t, tt.text, selector.String())
	}
}

func TestPlaceholderSpans(t *testing.T) {
	for value, want := range map[string][]string{
		"web":          nil,
		"$APP $(APP)":  nil,
		"${A}-b-${C}":  {"${A}", "${C}"},
		"a-${B:-${C}}": {"${B:-${C}}"},
		"a-${B-c":      {"${B-c"},
	} {
		var got []string
		for _, span := range dependency.PlaceholderSpans(value) {
			got = append(got, value[span[0]:span[1]])
		}
		assert.Equal(t, want, got, value)
	}
}

func TestMatchFilled(t *testing.T) {
	// Any two that a "${...}" is part of may be the same.
	same := func(a, b string) bool { return a == b || strings.Contains(a+b, "${") }
	tests := []struct {
		name, selector string
		set            labels.Set
		may, surely    bool
	}{
		{"the same text", "matchLabels: {app: \"${APP}\"}", labels.Set{"app": "${APP}"}, true, true},
		{"a label filled in", "matchLabels: {app: web}", labels.Set{"app": "${APP}"}, true, false},
		{"a value filled in", "matchLabels: {app: \"${APP}\"}", labels.Set{"app": "web"}, true, false},
		{"another label", "matchLabels: {app: \"${APP}\"}", labels.Set{"tier": "web"}, false, false},
		{"two plain ones", "matchLabels: {app: web}", labels.Set{"app": "db"}, false, false},
		{"NotIn the same text", "matchExpressions: [{key: app, operator: NotIn, values: [\"${APP}\"]}]",
			labels.Set{"app": "${APP}"}, false, false},
		{"NotIn what may be the label", "matchExpressions: [{key: app, operator: NotIn, values: [\"${APP}\"]}]",
			labels.Set{"app": "db"}, true, false},
		{"NotIn a label that is not there", "matchExpressions: [{key: app, operator: NotIn, values: [\"${APP}\"]}]",
			nil, true, true},
		{"Exists", "matchExpressions: [{key: app, operator: Exists}]", labels.Set{"app": "${APP}"}, true, true},
		{"one label of two", "matchLabels: {app: \"${APP}\", tier: db}",
			labels.Set{"app": "web", "tier": "db"}, true, false},
		{"one label of two that are plain", "matchLabels: {app: web, tier: db}",
			labels.Set{"app": "web", "tier": "web"}, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			selector, _, err := dependency.PodSelector(parseOne(t, shopPolicy("{"+tc.selector+"}")))
			require.NoError(t, err)
			may, surely := dependency.MatchFilled(selector, tc.set, same)
			assert.Equal(t, tc.may, may, "may")
			assert.Equal(t, tc.surely, surely, "surely")
		})
	}
}

func TestMonitorSelector(t *testing.T) {
	monitor := func(spec string) *unstructured.Unstructured {
		return parseOne(t, shopManifest("monitoring.coreos.com/v1", "ServiceMonitor", "m", "{}", spec))
	}
	selector, err := dependency.MonitorSelector(monitor(`{selector: {matchLabels: {app: "${APP}"}}}`))
	require.NoError(t, err)
	assert.Equal(t, "app=${APP}", selector.String())
	everything, err := dependency.MonitorSelector(monitor("{}"))
	require.NoError(t, err)
	assert.True(t, everything.Matches(labels.Set{"app": "web"}))
	_, err = dependency.MonitorSelector(monitor(`{selector: {matchLabels: {app: "my ${APP}"}}}`))
	assert.ErrorContains(t, err, `"my ${APP}"`)
}

func TestPodSelector_PlaceholderRejected(t *testing.T) {
	// Exists takes no values, and the error quotes those that it was given.
	policy := shopPolicy(`{matchExpressions: [{key: app, operator: Exists, values: ["${APP}"]}]}`)
	_, _, err := dependency.PodSelector(parseOne(t, policy))
	require.ErrorContains(t, err, `"${APP}"`)
	assert.NotContains(t, err.Error(), "zz")
}
