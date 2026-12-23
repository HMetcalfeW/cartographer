package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	apiPod = `
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: shop, labels: {app: api, tier: web}}
spec:
  containers: [{name: api}]
`
	typoService = `
apiVersion: v1
kind: Service
metadata: {name: api, namespace: shop}
spec:
  selector: {app: api-v2}
`
)

var (
	selectors   = check.Options{Selectors: true}
	typoFinding = emptySelector("shop/Service/api", "app=api-v2")
)

func emptySelector(from, selector string) check.Finding {
	return check.Finding{From: from, To: selector, Reason: "emptySelector"}
}

// selecting is an object in namespace "shop" with this spec, as a flow mapping.
func selecting(apiVersion, kind, name, spec string) string {
	return "apiVersion: " + apiVersion + "\nkind: " + kind +
		"\nmetadata: {name: " + name + ", namespace: shop}\nspec: " + spec + "\n"
}

func service(spec string) string { return selecting("v1", "Service", "api", spec) }

func networkPolicy(spec string) string {
	return selecting("networking.k8s.io/v1", "NetworkPolicy", "api", spec)
}

func budget(spec string) string { return selecting("policy/v1", "PodDisruptionBudget", "api", spec) }

func TestRun_Selectors(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		// want is the finding, or the zero value for none.
		want check.Finding
	}{
		{"Service with a typo", service("{selector: {app: api-v2}}"), typoFinding},
		{"Service with one label of two wrong", service("{selector: {tier: db, app: api}}"),
			emptySelector("shop/Service/api", "app=api,tier=db")},
		{"headless Service", service("{clusterIP: None, selector: {app: api-v2}}"), typoFinding},
		{"PodDisruptionBudget with a typo", budget("{selector: {matchLabels: {app: apl}}}"),
			emptySelector("shop/PodDisruptionBudget/api", "app=apl")},
		{"NetworkPolicy with a typo", networkPolicy("{podSelector: {matchLabels: {app: apl}}}"),
			emptySelector("shop/NetworkPolicy/api", "app=apl")},
		{"matchExpressions that match nothing",
			networkPolicy("{podSelector: {matchExpressions: [{key: app, operator: NotIn, values: [api]}]}}"),
			emptySelector("shop/NetworkPolicy/api", "app notin (api)")},
		{"DoesNotExist that matches nothing",
			budget("{selector: {matchExpressions: [{key: tier, operator: DoesNotExist}]}}"),
			emptySelector("shop/PodDisruptionBudget/api", "!tier")},

		{name: "Service that matches", manifest: service("{selector: {app: api}}")},
		{name: "PodDisruptionBudget that matches", manifest: budget("{selector: {matchLabels: {app: api}}}")},
		{name: "NetworkPolicy that matches",
			manifest: networkPolicy("{podSelector: {matchExpressions: [{key: app, operator: Exists}]}}")},
		{name: "Service without a selector", manifest: service("{}")},
		{name: "Service with an empty selector", manifest: service("{selector: {}}")},
		{name: "ExternalName Service", manifest: service("{type: ExternalName, selector: {app: api-v2}}")},
		{name: "PodDisruptionBudget without a selector", manifest: budget("{}")},
		{name: "PodDisruptionBudget with an empty selector", manifest: budget("{selector: {}}")},
		{name: "policy/v1beta1 PodDisruptionBudget with an empty selector",
			manifest: selecting("policy/v1beta1", "PodDisruptionBudget", "api", "{selector: {}}")},
		{name: "NetworkPolicy without a podSelector", manifest: networkPolicy("{}")},
		{name: "NetworkPolicy with an empty podSelector", manifest: networkPolicy("{podSelector: {}}")},
		{name: "Calico NetworkPolicy", manifest: selecting("crd.projectcalico.org/v1", "NetworkPolicy", "api",
			"{podSelector: {matchLabels: {app: apl}}}")},
		{name: "Knative Service", manifest: selecting("serving.knative.dev/v1", "Service", "api",
			"{selector: {app: apl}}")},
		{name: "selector that cannot be read", manifest: service("{selector: {app: 1}}")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, apiPod, tt.manifest), selectors)

			assertSkips(t, report)
			if tt.want == (check.Finding{}) {
				assertFindings(t, report)
				return
			}
			assertFindings(t, report, tt.want)
		})
	}
}

func TestRun_SelectorsOffByDefault(t *testing.T) {
	report := check.Run(build(t, apiPod, typoService), check.Options{})

	assertFindings(t, report)
	assertSkips(t, report)
}

func TestRun_SelectorEscapes(t *testing.T) {
	const (
		deployment = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [{name: web}]}}}
`
		cronJob = `
apiVersion: batch/v1
kind: CronJob
metadata: {name: nightly, namespace: shop}
spec: {jobTemplate: {spec: {template: {spec: {containers: [{name: c}]}}}}}
`
		rollout = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: web, namespace: shop}
spec: {template: {spec: {containers: [{name: web}]}}}
`
		elsewhere = `
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: monitoring, labels: {app: api-v2}}
spec:
  containers: [{name: api}]
`
		config = `
apiVersion: v1
kind: ConfigMap
metadata: {name: api, namespace: shop}
`
	)
	known := []check.Finding{typoFinding}
	excludedService := check.Options{Selectors: true, Excluded: only("shop/Service/api")}

	tests := []struct {
		name      string
		manifests []string
		opts      check.Options
		why       string
	}{
		{"a Deployment in the namespace", []string{deployment}, selectors, ""},
		{"a CronJob in the namespace", []string{cronJob}, selectors, ""},
		{"a custom workload in the namespace", []string{rollout}, selectors, ""},
		{"a Deployment without a pod template", []string{selecting("apps/v1", "Deployment", "web", "{}")}, selectors, ""},
		{"an excluded pod source still counts", []string{apiPod},
			check.Options{Selectors: true, Excluded: only("shop/Pod/api")}, ""},

		{"no pod source at all", []string{config}, selectors, "external"},
		{"pod sources in another namespace only", []string{config, elsewhere}, selectors, "external"},
		{"a complete input without pod sources", []string{config},
			check.Options{Selectors: true, Complete: true}, ""},
		{"a complete input with pod sources elsewhere", []string{config, elsewhere},
			check.Options{Selectors: true, Complete: true}, ""},

		{"Pods unread", []string{apiPod}, check.Options{Selectors: true, Read: unreadKind("Pod")}, "unread"},
		{"StatefulSets unread", []string{apiPod},
			check.Options{Selectors: true, Read: unreadKind("StatefulSet")}, "unread"},
		{"CronJobs unread", []string{apiPod}, check.Options{Selectors: true, Read: unreadKind("CronJob")}, "unread"},
		{"a kind without pods unread", []string{apiPod},
			check.Options{Selectors: true, Read: unreadKind("ConfigMap")}, ""},

		{"excluded", []string{apiPod}, excludedService, "excluded"},
		{"excluded before external", []string{config}, excludedService, "excluded"},
		{"excluded before unread", []string{apiPod},
			check.Options{Selectors: true, Excluded: only("shop/Service/api"), Read: unreadKind("Job")}, "excluded"},
		{"unread before external", []string{config},
			check.Options{Selectors: true, Read: unreadKind("Job")}, "unread"},
		{"unread before baselined", []string{apiPod},
			check.Options{Selectors: true, Read: unreadKind("Job"), Baseline: known}, "unread"},
		{"unread in a complete input", []string{config},
			check.Options{Selectors: true, Read: unreadKind("Job"), Complete: true}, "unread"},
		{"baselined in a complete input", []string{config},
			check.Options{Selectors: true, Complete: true, Baseline: known}, "baselined"},
		{"external before baselined", []string{config},
			check.Options{Selectors: true, Baseline: known}, "external"},
		{"baselined", []string{apiPod}, check.Options{Selectors: true, Baseline: known}, "baselined"},
		{"baseline has another selector", []string{apiPod},
			check.Options{Selectors: true, Baseline: []check.Finding{emptySelector("shop/Service/api", "app=old")}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append(tt.manifests, typoService)...), tt.opts)

			assertOutcome(t, report, typoFinding, tt.why)
		})
	}
}

func TestRun_SelectorThatMatchesWhileUnread(t *testing.T) {
	g := build(t, apiPod, service("{selector: {app: api}}"))

	report := check.Run(g, check.Options{Selectors: true, Read: unreadKind("StatefulSet")})

	assertFindings(t, report)
	assertSkips(t, report)
}

// The graph links an object without a namespace to pods in any namespace, and
// such a guess is enough to say nothing.
func TestRun_SelectorGuessedLink(t *testing.T) {
	const (
		unwritten = `
apiVersion: v1
kind: Service
metadata: {name: api}
spec: {selector: {app: api}}
`
		local = `
apiVersion: v1
kind: Pod
metadata: {name: other, labels: {app: other}}
spec:
  containers: [{name: c}]
`
	)

	report := check.Run(build(t, unwritten, local, apiPod), selectors)

	assertFindings(t, report)
	assertSkips(t, report)
}

func TestRun_SelectorDeclarations(t *testing.T) {
	t.Run("one that matches is enough", func(t *testing.T) {
		report := check.Run(build(t, apiPod, typoService, service("{selector: {app: api}}")), selectors)

		assertFindings(t, report)
		assertSkips(t, report)
	})

	t.Run("an object that it owns is not a pod", func(t *testing.T) {
		slice := ownedBy("v1", "Service", "api", "apiVersion: discovery.k8s.io/v1\nkind: EndpointSlice\n"+
			"metadata: {name: api-x, namespace: shop}\naddressType: IPv4\nendpoints: []")

		report := check.Run(build(t, apiPod, typoService, slice), selectors)

		assertFindings(t, report, typoFinding)
	})

	t.Run("each selector is reported once", func(t *testing.T) {
		apl := service("{selector: {app: apl}}")

		report := check.Run(build(t, apiPod, apl, typoService, apl), selectors)

		assertFindings(t, report, typoFinding, emptySelector("shop/Service/api", "app=apl"))
	})
}

// Selector findings come after the images, sorted by the object.
func TestRun_SelectorOrder(t *testing.T) {
	g := build(t, apiPod+"  initContainers: [{name: i, image: busybox}]\n",
		selecting("v1", "Service", "z", "{selector: {app: a}}"),
		networkPolicy("{podSelector: {matchLabels: {app: z}}}"),
		selecting("v1", "Service", "a", "{selector: {app: z}}"))

	report := check.Run(g, check.Options{Images: true, Selectors: true})

	assertFindings(t, report,
		unpinnedImage("shop/Pod/api", "busybox"),
		emptySelector("shop/NetworkPolicy/api", "app=z"),
		emptySelector("shop/Service/a", "app=z"),
		emptySelector("shop/Service/z", "app=a"),
	)
}

func TestRun_SelectorStaleEntries(t *testing.T) {
	baseline := []check.Finding{typoFinding}
	fixed := build(t, apiPod, service("{selector: {app: api}}"))

	assert.Equal(t, 1, check.Run(fixed, check.Options{Selectors: true, Baseline: baseline}).Stale)
	assert.Zero(t, check.Run(fixed, check.Options{Baseline: baseline}).Stale)

	broken := build(t, apiPod, typoService)
	report := check.Run(broken, check.Options{Baseline: baseline})

	assertFindings(t, report)
	assertSkips(t, report)
	assert.Zero(t, report.Stale)
	assert.Zero(t, check.Run(broken, check.Options{Selectors: true, Baseline: baseline}).Stale)

	unread := check.Options{Selectors: true, Baseline: baseline, Read: unreadKind("StatefulSet")}
	assert.Zero(t, check.Run(broken, unread).Stale)
}

// No pod template has the labels that Kubernetes sets on running pods, so a
// selector that asks about one is neither a finding nor a skip.
func TestRun_SelectorRuntimeLabels(t *testing.T) {
	equals := func(key string) string { return service(`{selector: {app: apl, "` + key + `": x}}`) }
	expression := func(operator, values string) string {
		return "{matchLabels: {app: apl}, matchExpressions: [{key: statefulset.kubernetes.io/pod-name, operator: " +
			operator + values + "}]}"
	}
	runtime := []string{
		"kubernetes.io/hostname",
		"k8s.io/x",
		"statefulset.kubernetes.io/pod-name",
		"apps.kubernetes.io/pod-index",
		"batch.kubernetes.io/job-name",
		"gateway.networking.k8s.io/gateway-name",
		"job-name",
		"controller-uid",
		"pod-template-hash",
		"controller-revision-hash",
		"pod-template-generation",
	}
	written := []string{
		"app.kubernetes.io/name",
		"apps.kubernetes.io/name",
		"apps.kubernetes.io/pod-name",
		"mykubernetes.io/x",
		"kubernetes.io.example.com/x",
		"myk8s.io/x",
		"kubernetes.io",
		"my-job-name",
		"example.com/job-name",
	}

	for _, key := range runtime {
		t.Run(key, func(t *testing.T) {
			report := check.Run(build(t, apiPod, equals(key)), selectors)

			assertFindings(t, report)
			assertSkips(t, report)
		})
	}
	for _, key := range written {
		t.Run(key, func(t *testing.T) {
			report := check.Run(build(t, apiPod, equals(key)), selectors)

			assertFindings(t, report, emptySelector("shop/Service/api", "app=apl,"+key+"=x"))
		})
	}

	operators := []struct{ operator, values string }{
		{"In", ", values: [kafka-0]"},
		{"NotIn", ", values: [kafka-0]"},
		{"Exists", ""},
		{"DoesNotExist", ""},
	}
	for _, o := range operators {
		t.Run(o.operator, func(t *testing.T) {
			report := check.Run(build(t, apiPod,
				networkPolicy("{podSelector: "+expression(o.operator, o.values)+"}"),
				budget("{selector: "+expression(o.operator, o.values)+"}"),
			), selectors)

			assertFindings(t, report)
			assertSkips(t, report)
		})
	}

	t.Run("no skip in a namespace without pods", func(t *testing.T) {
		report := check.Run(build(t, equals("job-name")), selectors)

		assertFindings(t, report)
		assertSkips(t, report)
	})
}

// Pods whose labels cannot be read may have any of them.
func TestRun_SelectorUnreadableLabels(t *testing.T) {
	const (
		deployment = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: shop}
spec: {template: {metadata: {labels: {app: api-v2, version: 1.2}}, spec: {containers: [{name: c}]}}}
`
		cronJob = `
apiVersion: batch/v1
kind: CronJob
metadata: {name: nightly, namespace: shop}
spec: {jobTemplate: {spec: {template: {metadata: {labels: {on: true}}, spec: {containers: [{name: c}]}}}}}
`
		rollout = `
apiVersion: argoproj.io/v1alpha1
kind: Rollout
metadata: {name: web, namespace: shop}
spec: {template: {metadata: {labels: [app]}, spec: {containers: [{name: c}]}}}
`
		pod = `
apiVersion: v1
kind: Pod
metadata: {name: bad, namespace: shop, labels: {version: 2}}
spec:
  containers: [{name: c}]
`
	)
	policy := networkPolicy("{podSelector: {matchLabels: {app: apl}}}")
	disruption := budget("{selector: {matchLabels: {app: apl}}}")
	elsewhere := strings.Replace(deployment, "namespace: shop", "namespace: monitoring", 1)

	for name, source := range map[string]string{
		"Deployment": deployment, "CronJob": cronJob, "custom workload": rollout, "Pod": pod,
	} {
		t.Run(name, func(t *testing.T) {
			report := check.Run(build(t, apiPod, source, typoService, policy, disruption), selectors)

			assertFindings(t, report)
			assertSkips(t, report)
		})
	}

	t.Run("the only pod source of the namespace", func(t *testing.T) {
		report := check.Run(build(t, deployment, typoService), selectors)

		assertFindings(t, report)
		assertSkips(t, report)
	})

	t.Run("an excluded one still silences", func(t *testing.T) {
		report := check.Run(build(t, apiPod, deployment, typoService),
			check.Options{Selectors: true, Excluded: only("shop/Deployment/web")})

		assertFindings(t, report)
		assertSkips(t, report)
	})

	t.Run("in another namespace", func(t *testing.T) {
		report := check.Run(build(t, apiPod, elsewhere, typoService), selectors)

		assertFindings(t, report, typoFinding)
		assertSkips(t, report)
	})
}

// An omitted namespace on either side lets the graph compare a selector with
// pods of any namespace, and so do unreadable labels.
func TestRun_SelectorUnreadableLabelsWithoutNamespace(t *testing.T) {
	const bad = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: monitoring}
spec: {template: {metadata: {labels: {version: 1.2}}, spec: {containers: [{name: c}]}}}
`
	unwritten := func(manifest string) string {
		return strings.NewReplacer(", namespace: shop", "", ", namespace: monitoring", "").Replace(manifest)
	}
	readable := strings.Replace(unwritten(bad), "1.2", `"1.2"`, 1)
	// A kind without a namespace has none to write.
	clusterScoped := "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n" +
		"metadata: {name: fleets.example.com}\n" +
		"spec: {group: example.com, scope: Cluster, names: {kind: Fleet}}\n---\n" +
		strings.Replace(unwritten(bad), "apps/v1\nkind: Deployment", "example.com/v1\nkind: Fleet", 1)
	defaulted := emptySelector("default/Service/api", "app=api-v2")

	tests := []struct {
		name  string
		graph *dependency.Graph
		want  []check.Finding
	}{
		{"the source writes none", build(t, apiPod, unwritten(bad), typoService), nil},
		{"the source gets the namespace of -n", buildIn(t, "monitoring", apiPod, unwritten(bad), typoService), nil},
		{"the selecting object writes none", build(t, unwritten(apiPod), bad, unwritten(typoService)), nil},
		// The one with a namespace sorts after the one without.
		{"one of two writes none", build(t, apiPod, unwritten(bad), bad, typoService), nil},
		{"a cluster-scoped source writes none", build(t, apiPod, clusterScoped, typoService), []check.Finding{typoFinding}},
		{"readable labels and no namespace", build(t, apiPod, readable, typoService), []check.Finding{typoFinding}},
		{"nothing unreadable", build(t, unwritten(apiPod), unwritten(typoService)), []check.Finding{defaulted}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(tt.graph, selectors)

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}

	t.Run("a silenced finding uses its baseline entry", func(t *testing.T) {
		gone := emptySelector("shop/Service/api", "app=gone")
		graph := build(t, apiPod, unwritten(bad), typoService)

		report := check.Run(graph, check.Options{Selectors: true, Baseline: []check.Finding{typoFinding, gone}})

		assertFindings(t, report)
		assertSkips(t, report)
		assert.Equal(t, 1, report.Stale)
	})
}
