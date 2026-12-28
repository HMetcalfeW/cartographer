package dependency_test

import (
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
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

func TestPodSelector_PlaceholderRejected(t *testing.T) {
	// Exists takes no values, and the error quotes those that it was given.
	policy := shopPolicy(`{matchExpressions: [{key: app, operator: Exists, values: ["${APP}"]}]}`)
	_, _, err := dependency.PodSelector(parseOne(t, policy))
	require.ErrorContains(t, err, `"${APP}"`)
	assert.NotContains(t, err.Error(), "zz")
}

func TestMayBeSame(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{"web", "web", true},
		{"web", "db", false},
		{"api-${E}", "api-prod", true},
		{"api-prod", "api-${E}", true},
		{"api-${E}", "web", false},
		{"a-${X}", "${Y}-z", true},
		{"a-${X}", "b-${Y}", false},
		// The same "${...}" is filled in the same way on both sides.
		{"${X}", "${X}", true},
		{"${X}", "${X}-a", false},
		{"${X}-a", "${X}", false},
		{"${X}", "a-${X}", false},
		{"a-${X}", "${X}", false},
		{"${X}-a", "${X}-b", false},
		{"${X:-y}", "${X:-y}-a", false},
		{"${X}-${Y}-a", "${X}-${Y}", false},
		{"a-${X}-${Y}", "a-${Y}", false},
		{"${X}", "${X}${Y}", true},
		{"${X}-${Y}", "${X}-web", true},
		// Another one may be filled in with anything, and so may one that only
		// begins or ends alike.
		{"${X}", "web", true},
		{"${X}-a", "${Y}", true},
		{"a-${X}", "${X}-a", true},
		{"${X:-a}", "${X:-b}", true},
		{"${AB}", "${AC}", true},
		{"${BA}", "${CA}", true},
	} {
		assert.Equal(t, tt.want, dependency.MayBeSame(tt.a, tt.b), "%s %s", tt.a, tt.b)
	}
	assert.True(t, dependency.CouldBecome("${A}-b-${C}", "a-b-c"))
	assert.False(t, dependency.CouldBecome("web", "web"))
}

func TestGraph_SurelySelects(t *testing.T) {
	statefulSet := shopManifest("apps/v1", "StatefulSet", "web", "{}", `{template: {metadata: {labels: {app: web}}}}`)
	job := shopManifest("batch/v1", "Job", "web", "{}", `{template: {metadata: {labels: {app: web}}}}`)
	monitor := func(selector string) string {
		return shopManifest("monitoring.coreos.com/v1", "PodMonitor", "m", "{}", "{selector: "+selector+"}")
	}
	notIn := func(key, value string) string {
		return "{matchExpressions: [{key: " + key + ", operator: NotIn, values: [" + value + "]}]}"
	}
	from := dependency.Ref{
		Group: "monitoring.coreos.com", Kind: "PodMonitor", Namespace: "shop", Name: "m",
	}

	for _, tt := range []struct {
		name, selector, target, kind string
		surely                       bool
	}{
		{"a plain label", "{matchLabels: {app: web}}", job, "Job", true},
		{"a job name", "{matchLabels: {job-name: web}}", job, "Job", true},
		{"a pod name", "{matchLabels: {statefulset.kubernetes.io/pod-name: web-3}}", statefulSet, "StatefulSet", true},
		{"a pod index", `{matchLabels: {apps.kubernetes.io/pod-index: "3"}}`, statefulSet, "StatefulSet", true},
		{"NotIn a filled in value", notIn("app", `"${X}"`), job, "Job", false},
		{"NotIn a plain value of a filled in label", notIn("app", "db"),
			shopManifest("batch/v1", "Job", "web", "{}", `{template: {metadata: {labels: {app: "${APP}"}}}}`),
			"Job", false},
		{"Exists on a filled in label", "{matchExpressions: [{key: app, operator: Exists}]}",
			shopManifest("batch/v1", "Job", "web", "{}", `{template: {metadata: {labels: {app: "${APP}"}}}}`),
			"Job", true},
		{"NotIn a filled in pod index", notIn("apps.kubernetes.io/pod-index", `"${X}"`),
			statefulSet, "StatefulSet", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, monitor(tt.selector)+"---\n"+tt.target, dependency.Options{})
			to := dependency.Ref{
				Group: "apps", Kind: tt.kind, Namespace: "shop", Name: "web",
			}
			if tt.kind == "Job" {
				to.Group = "batch"
			}
			require.Len(t, g.Edges, 1)
			require.Equal(t, to, g.Edges[0].To)

			assert.Equal(t, tt.surely, g.SurelySelects(from, to))
			assert.Equal(t, tt.surely, g.Neighborhood([]dependency.Ref{from}, 1).SurelySelects(from, to))
			// Nothing links them this way round, so nothing is in doubt.
			assert.True(t, g.SurelySelects(to, from))
		})
	}
}

func TestBuild_FromClusterReadsSelectorsLiterally(t *testing.T) {
	pod := shopPod("p", `{app: web}`)
	service := shopService(`{selector: {app: "${APP}"}}`)
	policy := shopPolicy(`{matchExpressions: [{key: app, operator: NotIn, values: ["${APP}"]}]}`)
	monitor := shopManifest("monitoring.coreos.com/v1", "PodMonitor", "m", "{}",
		`{selector: {matchLabels: {app: "${APP}"}}}`)
	manifest := pod + "---\n" + service + "---\n" + policy + "---\n" + monitor

	for _, tt := range []struct {
		name            string
		fromCluster     bool
		edges, warnings int
	}{
		// The Service and the monitor ask for a value that no label has.
		{"files", false, 1, 0},
		{"a cluster", true, 0, 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelWarn)

			g := buildYAML(t, manifest, dependency.Options{FromCluster: tt.fromCluster})

			assert.Len(t, g.Edges, tt.edges)
			assert.Len(t, logs.Records(), tt.warnings)
			_, _, err := g.PodSelector(parseOne(t, service))
			assert.Equal(t, tt.fromCluster, err != nil, "%v", err)
		})
	}
}

func TestBuild_MonitorPlaceholder(t *testing.T) {
	monitor := func(value string) string {
		return shopManifest("monitoring.coreos.com/v1", "PodMonitor", "m", "{}",
			"{selector: {matchLabels: {app: "+value+"}}}")
	}
	pod := shopPod("p", `{app: "${APP}"}`)

	assert.Len(t, buildYAML(t, monitor(`"${APP}"`)+"---\n"+pod, dependency.Options{}).Edges, 1)

	warnings := buildWarnings(t, monitor(`"my ${APP}"`))
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0].err, `"my ${APP}"`)
}

func TestGraph_MaySelect(t *testing.T) {
	service := func(selector string) string { return shopService("{selector: " + selector + "}") }
	monitor := func(selector string) string {
		return shopManifest("monitoring.coreos.com/v1", "PodMonitor", "s", "{}", "{selector: "+selector+"}")
	}
	pod := func(labels string) string { return shopPod("p", labels) }
	serviceMonitor := func(selector string) string {
		return shopManifest("monitoring.coreos.com/v1", "ServiceMonitor", "s", "{}", "{selector: "+selector+"}")
	}
	labelled := func(labels string) string { return shopManifest("v1", "Service", "t", labels, "{}") }
	statefulSet := shopManifest("apps/v1", "StatefulSet", "web-${N}", "{}",
		`{template: {metadata: {labels: {app: web}}}}`)
	podName := "statefulset.kubernetes.io/pod-name"
	named := func(names string) string {
		return monitor("{matchLabels: {app: web}}, namespaceSelector: {matchNames: " + names + "}")
	}
	elsewhere := func(labels string) string {
		return strings.Replace(pod(labels), "namespace: shop", "namespace: prod", 1)
	}

	for _, tt := range []struct {
		name, selector, target string
		may                    bool
		fromCluster            bool
	}{
		{name: "a filled in selector", selector: service(`{app: "${APP}"}`), target: pod("{app: web}"), may: true},
		{name: "a filled in label", selector: service("{app: web}"), target: pod(`{app: "${APP}"}`), may: true},
		{name: "a filled in pod name", selector: monitor("{matchLabels: {" + podName + ": web-a-1}}"),
			target: statefulSet, may: true},
		{name: "NotIn the same text, which is left out however it is filled in",
			selector: monitor(`{matchExpressions: [{key: app, operator: NotIn, values: ["${APP}"]}]}`),
			target:   pod(`{app: "${APP}"}`)},
		{name: "what is linked", selector: service(`{app: "${APP}"}`), target: pod(`{app: "${APP}"}`)},
		{name: "another key", selector: service(`{app: "${APP}"}`), target: pod("{tier: web}")},
		{name: "text that does not fit", selector: service(`{app: "api-${E}"}`), target: pod("{app: web}")},
		{name: "another pod name", selector: monitor("{matchLabels: {" + podName + ": db-1}}"), target: statefulSet},
		{name: "plain", selector: service("{app: db}"), target: pod("{app: web}")},
		{name: "the same text with more after it", selector: service(`{app: "${APP}"}`),
			target: pod(`{app: "${APP}-worker"}`)},
		{name: "the same text with more before it", selector: service(`{app: "${APP}"}`),
			target: pod(`{app: "a-${APP}"}`)},
		{name: "a PodMonitor and the same text with more after it",
			selector: monitor(`{matchLabels: {app: "${APP}"}}`), target: pod(`{app: "${APP}-a"}`)},
		{name: "a PodMonitor and the same text with more before it",
			selector: monitor(`{matchExpressions: [{key: app, operator: In, values: ["a-${APP}"]}]}`),
			target:   pod(`{app: "${APP}"}`)},
		{name: "a ServiceMonitor and the same text with more after it",
			selector: serviceMonitor(`{matchLabels: {app: "${APP}"}}`), target: labelled(`{app: "${APP}-a"}`)},
		{name: "a ServiceMonitor and the same text with more before it",
			selector: serviceMonitor(`{matchLabels: {app: "${APP}"}}`), target: labelled(`{app: "a-${APP}"}`)},
		{name: "a ServiceMonitor and a plain label", selector: serviceMonitor(`{matchLabels: {app: "${APP}"}}`),
			target: labelled("{app: web}"), may: true},
		{name: "text after one and another one", selector: service(`{app: "${X}-a"}`),
			target: pod(`{app: "${Y}"}`), may: true},
		{name: "text on either side of the same one", selector: service(`{app: "a-${X}"}`),
			target: pod(`{app: "${X}-a"}`), may: true},
		{name: "two defaults of one name", selector: service(`{app: "${APP:-a}"}`),
			target: pod(`{app: "${APP:-b}"}`), may: true},
		{name: "a filled in namespace of a monitor", selector: named(`["${NS}"]`),
			target: elsewhere("{app: web}"), may: true},
		{name: "a filled in namespace and label", selector: named(`["${NS}"]`),
			target: elsewhere(`{app: "${APP}"}`), may: true},
		{name: "a namespace that cannot be it", selector: named(`["a-${NS}"]`), target: elsewhere("{app: web}")},
		{name: "a namespace that is not selected", selector: named(`["${NS}"]`), target: elsewhere("{app: db}")},
		{name: "a plain namespace of a monitor", selector: named("[shop]"), target: elsewhere("{app: web}")},
		{name: "a filled in namespace of the target", selector: named("[prod]"),
			target: strings.Replace(elsewhere("{app: web}"), "namespace: prod", `namespace: "${NS}"`, 1), may: true},
		{name: "a filled in namespace of the target that cannot be it", selector: named("[prod]"),
			target: strings.Replace(elsewhere("{app: web}"), "namespace: prod", `namespace: "a-${NS}"`, 1)},
		{name: "a filled in namespace of the target and matchNames with that of the monitor", selector: named("[shop]"),
			target: strings.Replace(elsewhere("{app: web}"), "namespace: prod", `namespace: "${NS}"`, 1), may: true},
		{name: "a filled in namespace of the target and no matchNames",
			selector: monitor("{matchLabels: {app: web}}"),
			target:   strings.Replace(elsewhere("{app: web}"), "namespace: prod", `namespace: "${NS}"`, 1)},
		{name: "a filled in namespace of the object itself",
			selector: strings.Replace(service("{app: web}"), "namespace: shop", `namespace: "${NS}"`, 1),
			target:   elsewhere("{app: web}")},
		{name: "no selector", selector: shopService("{}"), target: pod(`{app: "${APP}"}`)},
		{name: "from a cluster", selector: service(`{app: web}`), target: pod(`{app: "${APP}"}`), fromCluster: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.selector+"---\n"+tt.target, dependency.Options{FromCluster: tt.fromCluster})
			var from, to dependency.Ref
			for _, n := range g.Nodes {
				if n.Name == "s" {
					from = n.Ref
				} else {
					to = n.Ref
				}
			}
			var want []dependency.Ref
			if tt.may {
				want = []dependency.Ref{to}
			}

			assert.Equal(t, want, g.MaySelect(from))
			assert.Equal(t, want, g.Neighborhood([]dependency.Ref{from}, 1).MaySelect(from))
			assert.Empty(t, g.MaySelect(to))
		})
	}
}

func TestMatchFilled_SelectsNothing(t *testing.T) {
	may, surely := dependency.MatchFilled(labels.Nothing(), labels.Set{"app": "web"}, dependency.MayBeSame)

	assert.False(t, may)
	assert.False(t, surely)
}

// The name of a pod is that of its StatefulSet with an ordinal, which a stand-in
// for the name may leave no room for.
func TestBuild_PlaceholderLongPodName(t *testing.T) {
	const key = "statefulset.kubernetes.io/pod-name"
	prefix := strings.Repeat("n", 52)
	name := prefix + "${X}"
	set := shopManifest("apps/v1", "StatefulSet", name, "{}", "{template: {metadata: {labels: {app: web}}}}")
	quoted := func(value string) string { return `"` + value + `"` }
	service := func(value string) string { return shopService("{selector: {" + key + ": " + quoted(value) + "}}") }

	for _, tt := range []struct {
		name, selector string
		linked         bool
		// surely is false when some filling in makes the selector not match.
		surely bool
	}{
		{"the first pod", service(name + "-0"), true, true},
		{"another pod", service(name + "-12"), true, true},
		{"one of two", shopPolicy("{matchExpressions: [{key: " + key + ", operator: In, values: [web-0, " +
			quoted(name+"-1") + "]}]}"), true, true},
		{"another name", service(strings.Repeat("m", 52) + "${X}-0"), false, true},
		{"another placeholder", service(prefix + "${Y}-0"), false, true},
		{"no ordinal", service(name), false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.selector+"---\n"+set, dependency.Options{})

			if !tt.linked {
				assert.Empty(t, g.Edges)
				return
			}
			require.Len(t, g.Edges, 1)
			edge := g.Edges[0]
			assert.Equal(t, "shop/StatefulSet/"+name, edge.To.ID())
			assert.Equal(t, tt.surely, g.SurelySelects(edge.From, edge.To))
		})
	}
}

// A label that nothing fills in settles a pair on its own, so no value of the
// pair is then compared as filled in, however the keys sort. Services and
// workloads that differ in such a label are almost every pair there is.
func TestMatchFilled_LiteralMismatch(t *testing.T) {
	tests := []struct {
		name     string
		selector string
		set      labels.Set
		may      bool
		compared bool
	}{
		{
			name: "a later key differs", selector: `{matchLabels: {a: "${V}", z: web}}`,
			set: labels.Set{"a": "${V}", "z": "db"},
		},
		{
			name: "an earlier key differs", selector: `{matchLabels: {a: web, z: "${V}"}}`,
			set: labels.Set{"a": "db", "z": "${V}"},
		},
		{
			name: "a key is missing", selector: `{matchLabels: {a: "${V}", z: web}}`,
			set: labels.Set{"a": "${V}"},
		},
		{
			name:     "a value that NotIn excludes",
			selector: `{matchExpressions: [{key: a, operator: In, values: ["${V}"]}, {key: z, operator: NotIn, values: [db]}]}`,
			set:      labels.Set{"a": "web", "z": "db"},
		},
		{
			name: "literal labels agree", selector: `{matchLabels: {a: "${V}", z: web}}`,
			set: labels.Set{"a": "one", "z": "web"}, may: true, compared: true,
		},
		{
			name: "the value asked for is filled in", selector: `{matchLabels: {z: "w${E}"}}`,
			set: labels.Set{"z": "web"}, may: true, compared: true,
		},
		{
			name: "the label is filled in", selector: `{matchLabels: {z: web}}`,
			set: labels.Set{"z": "w${E}"}, may: true, compared: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			obj := parseOne(t, shopBudget(tc.selector))
			selector, _, err := dependency.PodSelector(obj)
			require.NoError(t, err)
			compared := false
			same := func(asked, has string) bool {
				compared = true
				return dependency.MayBeSame(asked, has)
			}

			may, surely := dependency.MatchFilled(selector, tc.set, same)

			assert.Equal(t, tc.may, may)
			assert.False(t, surely)
			assert.Equal(t, tc.compared, compared)
		})
	}
}
