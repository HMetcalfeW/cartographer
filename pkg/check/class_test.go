package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// buildRefs is build with the rules of a refs file, which lists one nameReference
// for each target.
func buildRefs(t *testing.T, refs []string, manifests ...string) *dependency.Graph {
	t.Helper()
	rules, err := dependency.LoadRules(strings.NewReader("nameReference: [" + strings.Join(refs, ", ") + "]"))
	require.NoError(t, err)
	return buildWith(t, dependency.Options{Rules: rules}, manifests...)
}

// annotated is manifest with these annotations, written as a flow mapping.
func annotated(manifest, annotations string) string {
	return strings.Replace(manifest, "namespace: shop", "namespace: shop, annotations: "+annotations, 1)
}

// A rule called "ownerRef" is a reference. Only the image of a real owner is
// repeated by the object that the owner makes.
func TestRun_ImagesOfRefsRulesCalledOwnerRef(t *testing.T) {
	const (
		gadget = "apiVersion: example.com/v1\nkind: Gadget\nmetadata: {name: g, namespace: shop}\n" +
			"spec: {ownerRef: {name: p}, template: {spec: {containers: [{image: app}]}}}"
		pod     = "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: shop}\nspec: {containers: [{image: app}]}"
		cronJob = "apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: backup, namespace: shop}\n" +
			"spec: {jobTemplate: {spec: {template: {spec: {containers: [{image: app}]}}}}}"
		job = "apiVersion: batch/v1\nkind: Job\nmetadata: {name: run, namespace: shop, " +
			"ownerReferences: [{apiVersion: batch/v1, kind: CronJob, name: backup, uid: u}]}\n" +
			"spec: {template: {spec: {containers: [{image: app}]}}}"
	)

	t.Run("a refs rule makes no owner", func(t *testing.T) {
		g := buildRefs(t, []string{"{kind: Pod, fieldSpecs: [{kind: Gadget, path: spec/ownerRef/name}]}"}, gadget, pod)

		assertFindings(t, check.Run(g, images),
			unpinnedImage("shop/Gadget.example.com/g", "app"), unpinnedImage("shop/Pod/p", "app"))
	})

	t.Run("a Job of a CronJob is still reported once", func(t *testing.T) {
		g := build(t, cronJob, job)

		assertFindings(t, check.Run(g, images), unpinnedImage("shop/CronJob/backup", "app"))
	})

	t.Run("a rule called ownerRef on the pair of a real owner", func(t *testing.T) {
		g := buildRefs(t, []string{"{kind: Job, group: batch, fieldSpecs: [{kind: CronJob, path: metadata/annotations/ownerRef}]}"},
			annotated(cronJob, "{ownerRef: run}"), job)

		assertFindings(t, check.Run(g, images), unpinnedImage("shop/CronJob/backup", "app"))
	})
}

func TestRun_PortsOfRefsRulesCalledSelector(t *testing.T) {
	const (
		service = "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop}\n" +
			"spec: {selector: {app: web}, ports: [{port: 80, targetPort: http}]}"
		bare = "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop}\n" +
			"spec: {ports: [{port: 80, targetPort: http}]}"
		monitor = "apiVersion: monitoring.coreos.com/v1\nkind: PodMonitor\nmetadata: {name: m, namespace: shop}\n" +
			"spec: {selector: {matchLabels: {app: none}}, podMetricsEndpoints: [{port: http}]}"
	)
	rules := []string{"{kind: Deployment, group: apps, fieldSpecs: [" +
		"{kind: Service, path: metadata/annotations/selector}, " +
		"{kind: PodMonitor, path: metadata/annotations/selector}]}"}
	deployment := workload("apps/v1", "Deployment", "api", listening("web"))
	missing := check.Finding{From: "shop/Service/web", To: "shop/Deployment/api", Reason: "selector", Port: "http"}

	t.Run("a real selector stays one beside the rule", func(t *testing.T) {
		g := buildRefs(t, rules, annotated(service, "{selector: api}"), deployment)

		assertFindings(t, check.Run(g, check.Options{}), missing)
	})

	for name, manifest := range map[string]string{"Service": bare, "PodMonitor": monitor} {
		t.Run("the rule alone selects nothing of a "+name, func(t *testing.T) {
			g := buildRefs(t, rules, annotated(manifest, "{selector: api}"), deployment)

			require.Len(t, g.Edges, 1)
			assertNothing(t, check.Run(g, check.Options{}))
		})
	}
}

// A rule called "ownerRef" makes no owner, so each source that lacks the port
// is blamed.
func TestRun_PortsOfRefsRulesCalledOwnerRef(t *testing.T) {
	const service = "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop}\n" +
		"spec: {selector: {app: web}, ports: [{port: 80, targetPort: http}]}"
	rules := []string{"{kind: Deployment, group: apps, fieldSpecs: [{kind: Deployment, path: metadata/annotations/ownerRef}]}"}
	api := annotated(workload("apps/v1", "Deployment", "api", listening("web")), "{ownerRef: worker}")
	worker := workload("apps/v1", "Deployment", "worker", listening("web"))

	report := check.Run(buildRefs(t, rules, service, api, worker), check.Options{})

	assertFindings(t, report,
		check.Finding{From: "shop/Service/web", To: "shop/Deployment/api", Reason: "selector", Port: "http"},
		check.Finding{From: "shop/Service/web", To: "shop/Deployment/worker", Reason: "selector", Port: "http"})
}

func TestRun_EmptySelectorsBesideRefsRules(t *testing.T) {
	const other = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: other, namespace: shop}"
	rules := []string{"{kind: ConfigMap, fieldSpecs: [" +
		"{kind: Service, path: metadata/annotations/selector}, " +
		"{kind: NetworkPolicy, path: metadata/annotations/podSelector}, " +
		"{kind: PodDisruptionBudget, path: metadata/annotations/pdbSelector}]}"}

	tests := []struct {
		name, apiVersion, kind, rule, spec string
	}{
		{"Service", "v1", "Service", "selector", "{selector: {app: VALUE}}"},
		{"NetworkPolicy", "networking.k8s.io/v1", "NetworkPolicy", "podSelector", "{podSelector: {matchLabels: {app: VALUE}}}"},
		{"PodDisruptionBudget", "policy/v1", "PodDisruptionBudget", "pdbSelector", "{selector: {matchLabels: {app: VALUE}}}"},
	}
	for _, tt := range tests {
		object := func(value string) string {
			return annotated(selecting(tt.apiVersion, tt.kind, "s", strings.Replace(tt.spec, "VALUE", value, 1)),
				"{"+tt.rule+": other}")
		}

		t.Run(tt.name+" that matches no pods", func(t *testing.T) {
			g := buildRefs(t, rules, object("api-v2"), apiPod, other)

			assertFindings(t, check.Run(g, selectors), emptySelector("shop/"+tt.kind+"/s", "app=api-v2"))
		})

		t.Run(tt.name+" that matches a pod", func(t *testing.T) {
			g := buildRefs(t, rules, object("api"), apiPod, other)

			assertNothing(t, check.Run(g, selectors))
		})
	}
}

func TestRun_ClaimRefOfOtherKinds(t *testing.T) {
	const (
		refs = "{kind: PersistentVolumeClaim, fieldSpecs: [{kind: Widget, path: spec/claimRef/name}, " +
			"{kind: PersistentVolume, group: example.com, path: spec/claimRef/name}]}"
		claim = "apiVersion: v1\nkind: PersistentVolumeClaim\nmetadata: {name: other, namespace: shop}"
	)
	custom := func(kind string) string {
		return "apiVersion: example.com/v1\nkind: " + kind + "\nmetadata: {name: w, namespace: shop}\n" +
			"spec: {claimRef: {name: data}}"
	}

	for kind, id := range map[string]string{
		"Widget":           "shop/Widget.example.com/w",
		"PersistentVolume": "shop/PersistentVolume.example.com/w",
	} {
		t.Run("a custom "+kind+" needs its claim", func(t *testing.T) {
			g := buildRefs(t, []string{refs}, custom(kind), claim)

			assertFindings(t, check.Run(g, check.Options{}),
				check.Finding{From: id, To: "shop/PersistentVolumeClaim/data", Reason: "claimRef"})
		})
	}

	t.Run("a PersistentVolume works without its claim", func(t *testing.T) {
		report := check.Run(build(t, reservedVolume, claim), check.Options{})

		assertOutcome(t, report, missingClaim, "optional")
	})
}

// A refs file names a reason after its field, which may be the reason of an
// opt-in rule. The reference stays a broken reference.
func TestRun_ClassOfRefsRulesNamedAsOptInRules(t *testing.T) {
	const gadget = "apiVersion: example.com/v1\nkind: Gadget\nmetadata: {name: g, namespace: shop}\n" +
		"spec: {unpinnedImage: a, emptySelector: {name: b}, secretName: c}"
	rules := []string{"{kind: Secret, fieldSpecs: [{kind: Gadget, path: spec/unpinnedImage}, " +
		"{kind: Gadget, path: spec/emptySelector/name}, {kind: Gadget, path: spec/secretName}]}"}
	missing := func(to, reason string) check.Finding {
		return check.Finding{From: "shop/Gadget.example.com/g", To: "shop/Secret/" + to, Reason: reason}
	}
	want := []check.Finding{
		missing("a", "refs:unpinnedImage"), missing("b", "refs:emptySelector"), missing("c", "secretName"),
	}

	for _, opts := range []check.Options{{}, {Images: true, Selectors: true}} {
		report := check.Run(buildRefs(t, rules, gadget), opts)

		assertFindings(t, report, want...)
		assert.Equal(t, "ERROR shop/Gadget.example.com/g -> shop/Secret/a (refs:unpinnedImage): not in input\n"+
			"ERROR shop/Gadget.example.com/g -> shop/Secret/b (refs:emptySelector): not in input\n"+
			"ERROR shop/Gadget.example.com/g -> shop/Secret/c (secretName): not in input\n"+
			"3 broken references\n", report.Text())
	}

	t.Run("in a baseline", func(t *testing.T) {
		report := check.Run(buildRefs(t, rules, gadget), check.Options{Baseline: want})

		assertFindings(t, report)
		assert.Len(t, report.Skipped, 3)
		assert.Zero(t, report.Stale)
	})

	t.Run("the opt-in rules still warn", func(t *testing.T) {
		report := check.Run(build(t, podWith("nginx")), images)

		assert.Equal(t, "WARN shop/Pod/p -> nginx: image has no fixed tag or digest\n"+
			"0 broken references; 1 unpinned image\n", report.Text())
	})
}
