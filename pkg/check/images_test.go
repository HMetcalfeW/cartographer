package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

var images = check.Options{Images: true}

// podWith is a Pod whose container has the given YAML as its image.
func podWith(image string) string {
	return "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: shop}\n" +
		"spec:\n  containers:\n    - name: c\n      image: " + image + "\n"
}

// webDeployment has these containers and init containers, as flow sequences.
func webDeployment(containers, initContainers string) string {
	return "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: shop}\n" +
		"spec: {template: {spec: {containers: " + containers + ", initContainers: " + initContainers + "}}}\n"
}

func unpinnedImage(from, image string) check.Finding {
	return check.Finding{From: from, To: image, Reason: "unpinnedImage"}
}

func TestRun_ImageStrings(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)

	tests := []struct {
		name string
		yaml string
		// want is the image reported, or "" for none.
		want string
	}{
		{name: "no tag", yaml: "nginx", want: "nginx"},
		{name: "latest", yaml: "nginx:latest", want: "nginx:latest"},
		{name: "path without tag", yaml: "docker.io/library/nginx", want: "docker.io/library/nginx"},
		{name: "empty tag", yaml: `"nginx:"`, want: "nginx:"},
		{name: "a repository called latest", yaml: "latest", want: "latest"},
		{name: "a version", yaml: "nginx:1.27"},
		{name: "a tag that starts with latest", yaml: "nginx:latest-alpine"},
		{name: "a repository called latest with a version", yaml: "example.com/latest:1"},
		{name: "digest alone", yaml: "nginx" + digest},
		{name: "digest with latest", yaml: "nginx:latest" + digest},
		{name: "digest with a version", yaml: "nginx:1.27" + digest},
		{name: "the form of a digest is not checked", yaml: "nginx@abc"},
		{name: "registry port without a tag", yaml: "registry.local:5000/nginx", want: "registry.local:5000/nginx"},
		{name: "registry port with latest", yaml: "registry.local:5000/nginx:latest", want: "registry.local:5000/nginx:latest"},
		{name: "registry port with a version", yaml: "registry.local:5000/nginx:1.27"},
		{name: "registry port with a digest", yaml: "registry.local:5000/nginx" + digest},
		{name: "upper case without a tag", yaml: "Example.COM/Nginx", want: "Example.COM/Nginx"},
		{name: "a tag in upper case is another tag", yaml: "nginx:LATEST"},
		{name: "trailing space after latest", yaml: `"nginx:latest "`, want: "nginx:latest "},
		{name: "trailing line break after latest", yaml: `"nginx:latest\n"`, want: "nginx:latest\n"},
		{name: "spaces around latest", yaml: `" nginx:latest\t"`, want: " nginx:latest\t"},
		{name: "spaces around no tag", yaml: `" nginx "`, want: " nginx "},
		{name: "trailing space after a version", yaml: `"nginx:1.27 "`},
		{name: "spaces around a version", yaml: `" registry.local:5000/nginx:1.27 "`},
		{name: "trailing space after a digest", yaml: `"nginx` + digest + ` "`},
		{name: "only white space", yaml: `"  "`, want: "  "},
		{name: "empty", yaml: `""`},
		{name: "null", yaml: "null"},
		{name: "a number", yaml: "5"},
		{name: "a boolean", yaml: "true"},
		{name: "a list", yaml: "[nginx]"},
		{name: "a mapping", yaml: "{name: nginx}"},
		{name: "unprintable characters", yaml: `"a\e[31m\nERROR b"`, want: "a\x1b[31m\nERROR b"},
		{name: "unprintable characters with a version", yaml: `"a\e[31m:1"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, podWith(tt.yaml)), images)

			assertSkips(t, report)
			if tt.want == "" {
				assertFindings(t, report)
				return
			}
			assertFindings(t, report, unpinnedImage("shop/Pod/p", tt.want))
		})
	}
}

func TestRun_ImagesOfEveryKindWithAPodSpec(t *testing.T) {
	const spec = "{containers: [{name: c, image: app}], initContainers: [{name: i, image: \"init:latest\"}], " +
		"ephemeralContainers: [{name: e, image: debug}]}"
	template := "{template: {spec: " + spec + "}}"

	tests := []struct {
		apiVersion, kind, spec string
	}{
		{apiVersion: "v1", kind: "Pod", spec: spec},
		{apiVersion: "apps/v1", kind: "Deployment", spec: template},
		{apiVersion: "apps/v1", kind: "DaemonSet", spec: template},
		{apiVersion: "apps/v1", kind: "StatefulSet", spec: template},
		{apiVersion: "apps/v1", kind: "ReplicaSet", spec: template},
		{apiVersion: "batch/v1", kind: "Job", spec: template},
		{apiVersion: "batch/v1", kind: "CronJob", spec: "{jobTemplate: {spec: " + template + "}}"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			manifest := fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: x, namespace: shop}\nspec: %s\n",
				tt.apiVersion, tt.kind, tt.spec)
			from := "shop/" + tt.kind + "/x"

			report := check.Run(build(t, manifest), images)

			assertFindings(t, report, unpinnedImage(from, "app"), unpinnedImage(from, "init:latest"))
			assertSkips(t, report)
		})
	}
}

// Kinds are matched as the references of a pod spec are, and what is not a
// container is not read.
func TestRun_ImagesElsewhere(t *testing.T) {
	object := func(apiVersion, kind, body string) string {
		return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: x, namespace: shop}\n%s\n", apiVersion, kind, body)
	}

	tests := []struct {
		name     string
		manifest string
		want     []check.Finding
	}{
		{
			name:     "a custom kind that shares a workload's name",
			manifest: object("apps.kruise.io/v1beta1", "StatefulSet", "spec: {template: {spec: {containers: [{image: app}]}}}"),
			want:     []check.Finding{unpinnedImage("shop/StatefulSet.apps.kruise.io/x", "app")},
		},
		{name: "a kind without a pod spec", manifest: object("v1", "ConfigMap", "spec: {containers: [{image: app}]}\ndata: {image: app}")},
		{
			name:     "a custom kind with a pod template",
			manifest: object("example.com/v1", "Rollout", "spec: {template: {spec: {containers: [{image: app}]}}}"),
			want:     []check.Finding{unpinnedImage("shop/Rollout.example.com/x", "app")},
		},
		{
			name:     "init containers of a custom kind",
			manifest: object("example.com/v1", "Rollout", "spec: {template: {spec: {containers: [{}], initContainers: [{image: init}]}}}"),
			want:     []check.Finding{unpinnedImage("shop/Rollout.example.com/x", "init")},
		},
		{name: "a template without containers", manifest: object("example.com/v1", "NodePool", "spec: {template: {spec: {initContainers: [{image: app}]}}}")},
		{name: "a custom kind with empty containers", manifest: object("example.com/v1", "Rollout", "spec: {template: {spec: {containers: [], initContainers: [{image: app}]}}}")},
		{name: "a custom kind with containers that are not a list", manifest: object("example.com/v1", "Rollout", "spec: {template: {spec: {containers: {image: app}, initContainers: [{image: app}]}}}")},
		{name: "a custom kind with its pods under another key", manifest: object("example.com/v1", "Rollout", "spec: {podTemplate: {spec: {containers: [{image: app}]}}}")},
		{name: "no pod spec", manifest: object("apps/v1", "Deployment", "spec: {}")},
		{name: "a pod spec that is not a mapping", manifest: object("v1", "Pod", "spec: [{containers: [{image: app}]}]")},
		{name: "a template that is not a mapping", manifest: object("apps/v1", "Deployment", "spec: {template: app}")},
		{name: "containers that are not a list", manifest: object("v1", "Pod", "spec: {containers: {image: app}}")},
		{name: "a container that is not a mapping", manifest: object("v1", "Pod", "spec: {containers: [app, null]}")},
		{name: "a container without an image", manifest: object("v1", "Pod", "spec: {containers: [{name: app}]}")},
		{name: "an image volume", manifest: object("v1", "Pod", "spec: {volumes: [{name: v, image: {reference: app}}]}")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifest), images)

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

func TestRun_ImagesOnceForEachObject(t *testing.T) {
	other := strings.Replace(webDeployment("[{image: app}]", "[]"), "name: web", "name: api", 1)
	report := check.Run(build(t,
		webDeployment("[{name: b, image: zed}, {name: a, image: app}, {name: c, image: app}]", "[{name: i, image: app}]"),
		other,
	), images)

	assertFindings(t, report,
		unpinnedImage("shop/Deployment/api", "app"),
		unpinnedImage("shop/Deployment/web", "app"),
		unpinnedImage("shop/Deployment/web", "zed"))
}

// A folder may hold an object and the overlay that changes its image.
func TestRun_ImagesOfAnObjectDeclaredTwice(t *testing.T) {
	report := check.Run(build(t,
		webDeployment(`[{image: "app:1"}]`, "[]"),
		webDeployment("[{image: app}]", "[]"),
		webDeployment("[{image: app}, {image: zed}]", "[]"),
	), images)

	assertFindings(t, report, unpinnedImage("shop/Deployment/web", "app"), unpinnedImage("shop/Deployment/web", "zed"))
}

func TestRun_ImagesFollowBrokenReferences(t *testing.T) {
	// api sorts after the images of "a", so only the order of the two parts
	// puts its reference first.
	first := "apiVersion: v1\nkind: Pod\nmetadata: {name: a, namespace: a}\nspec: {containers: [{image: app}]}\n"

	report := check.Run(build(t, first, apiDeployment), images)

	assertFindings(t, report, missingSecret, unpinnedImage("a/Pod/a", "app"))
}

func TestRun_ImagesAreOffByDefault(t *testing.T) {
	g := build(t, apiDeployment, podWith("nginx"))
	baseline := []check.Finding{unpinnedImage("shop/Pod/p", "nginx"), unpinnedImage("shop/Pod/gone", "nginx")}

	report := check.Run(g, check.Options{Baseline: baseline})

	assert.Equal(t, check.Run(g, check.Options{}), report)
	assertFindings(t, report, missingSecret)
	assertSkips(t, report)
	assert.Zero(t, report.Stale)
}

func TestRun_ImageEscapes(t *testing.T) {
	annotated := strings.Replace(podWith("nginx"), "namespace: shop",
		`namespace: shop, annotations: {cartographer/ignore-missing: "*/*: known; nginx: known"}`, 1)
	f := unpinnedImage("shop/Pod/p", "nginx")

	tests := []struct {
		name     string
		manifest string
		opts     check.Options
		why      string
	}{
		{name: "none", manifest: podWith("nginx")},
		{name: "the object is excluded", manifest: podWith("nginx"), opts: check.Options{Excluded: only("shop/Pod/p")}, why: "excluded"},
		{name: "another object is excluded", manifest: podWith("nginx"), opts: check.Options{Excluded: only("shop/Pod/q")}},
		{name: "in the baseline", manifest: podWith("nginx"), opts: check.Options{Baseline: []check.Finding{f}}, why: "baselined"},
		{
			name:     "excluded comes before the baseline",
			manifest: podWith("nginx"),
			opts:     check.Options{Excluded: only("shop/Pod/p"), Baseline: []check.Finding{f}},
			why:      "excluded",
		},
		{name: "assumed to exist", manifest: podWith("nginx"), opts: check.Options{AssumeExists: patterns(t, "*/*", "nginx")}},
		{name: "annotated", manifest: annotated},
		{name: "a kind that was not read", manifest: podWith("nginx"), opts: check.Options{Read: unreadKind("Pod")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.Images = true

			report := check.Run(build(t, tt.manifest), tt.opts)

			assertOutcome(t, report, f, tt.why)
			assert.Zero(t, report.Stale)
		})
	}
}

func TestRun_ImagesOfOwners(t *testing.T) {
	const cronJob = "apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: backup, namespace: shop}\n" +
		"spec: {jobTemplate: {spec: {template: {spec: {containers: [{image: app}]}}}}}\n"
	owned := func(kind, name, owner, spec string) string {
		return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: %s, namespace: shop, "+
			"ownerReferences: [{apiVersion: batch/v1, kind: %s, uid: u}]}\nspec: %s\n",
			map[string]string{"Job": "batch/v1", "Pod": "v1"}[kind], kind, name, owner, spec)
	}
	const (
		appSpec  = "{containers: [{image: app}]}"
		bothSpec = "{containers: [{image: app}, {image: sidecar}]}"
	)
	job := owned("Job", "backup-1", "CronJob, name: backup", "{template: {spec: "+appSpec+"}}")
	pod := owned("Pod", "backup-1-x", "Job, name: backup-1", bothSpec)

	fromCronJob := unpinnedImage("shop/CronJob/backup", "app")
	fromJob := unpinnedImage("shop/Job/backup-1", "app")
	fromPod := unpinnedImage("shop/Pod/backup-1-x", "app")
	sidecar := unpinnedImage("shop/Pod/backup-1-x", "sidecar")

	t.Run("only the first owner's is reported", func(t *testing.T) {
		report := check.Run(build(t, cronJob, job, pod), images)

		assertFindings(t, report, fromCronJob, sidecar)
		assertSkips(t, report)
	})

	template := "{template: {spec: " + appSpec + "}}"
	workload := func(apiVersion, kind, name, owner, spec string) string {
		return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: %s, namespace: shop, ownerReferences: [%s]}\nspec: %s\n",
			apiVersion, kind, name, owner, spec)
	}
	ownerOf := func(apiVersion, kind, name string) string {
		return fmt.Sprintf("{apiVersion: %s, kind: %s, name: %s, uid: u}", apiVersion, kind, name)
	}
	pairs := []struct{ ownerVersion, owner, madeVersion, made string }{
		{"apps/v1", "Deployment", "apps/v1", "ReplicaSet"},
		{"apps/v1", "DaemonSet", "v1", "Pod"},
		{"batch/v1", "Job", "v1", "Pod"},
		{"apps/v1", "ReplicaSet", "v1", "Pod"},
		{"apps/v1", "StatefulSet", "v1", "Pod"},
		{"v1", "ReplicationController", "v1", "Pod"},
		// The group that apps took over from.
		{"extensions/v1beta1", "Deployment", "extensions/v1beta1", "ReplicaSet"},
		{"extensions/v1beta1", "Deployment", "apps/v1", "ReplicaSet"},
		{"apps/v1", "Deployment", "extensions/v1beta1", "ReplicaSet"},
		{"extensions/v1beta1", "DaemonSet", "v1", "Pod"},
	}
	for _, pair := range pairs {
		t.Run(pair.ownerVersion+" "+pair.owner+" makes "+pair.madeVersion+" "+pair.made, func(t *testing.T) {
			spec := template
			if pair.made == "Pod" {
				spec = appSpec
			}

			report := check.Run(build(t, workload(pair.ownerVersion, pair.owner, "o", "", template),
				workload(pair.madeVersion, pair.made, "made", ownerOf(pair.ownerVersion, pair.owner, "o"), spec)), images)

			assertFindings(t, report, unpinnedImage("shop/"+pair.owner+"/o", "app"))
		})
	}

	controller := workload("v1", "ReplicationController", "old", "", template)
	ownedByController := ownerOf("v1", "ReplicationController", "old")
	fromController := unpinnedImage("shop/ReplicationController/old", "app")

	t.Run("a Pod of a ReplicationController with another image", func(t *testing.T) {
		made := workload("v1", "Pod", "old-x", ownedByController, bothSpec)

		report := check.Run(build(t, controller, made), images)

		assertFindings(t, report, unpinnedImage("shop/Pod/old-x", "sidecar"), fromController)
	})

	t.Run("a ReplicationController makes no ReplicaSet", func(t *testing.T) {
		owned := workload("apps/v1", "ReplicaSet", "r", ownedByController, template)

		report := check.Run(build(t, controller, owned), images)

		assertFindings(t, report, unpinnedImage("shop/ReplicaSet/r", "app"), fromController)
	})

	t.Run("an excluded ReplicationController", func(t *testing.T) {
		made := workload("v1", "Pod", "old-x", ownedByController, appSpec)

		report := check.Run(build(t, controller, made),
			check.Options{Images: true, Excluded: only("shop/ReplicationController/old")})

		assertFindings(t, report, unpinnedImage("shop/Pod/old-x", "app"))
		assertSkips(t, report, check.Skip{Finding: fromController, Why: "excluded"})
	})

	ownedByConfig := ownerOf(openShiftVersion, "DeploymentConfig", "web")
	revision := workload("v1", "ReplicationController", "web-1", ownedByConfig, template)
	revisionPod := workload("v1", "Pod", "web-1-x", ownerOf("v1", "ReplicationController", "web-1"), appSpec)
	fromRevision := unpinnedImage("shop/ReplicationController/web-1", "app")

	for _, dc := range deploymentConfigs {
		config := workload(dc.apiVersion, "DeploymentConfig", "web", "", template)
		fromConfig := unpinnedImage(dc.id, "app")

		revisions := []struct {
			name      string
			manifests []string
			findings  []check.Finding
		}{
			{
				name:      "a DeploymentConfig makes a ReplicationController and its Pod",
				manifests: []string{config, revision, revisionPod},
				findings:  []check.Finding{fromConfig},
			},
			{
				name:      "a ReplicationController that nothing owns",
				manifests: []string{config, workload("v1", "ReplicationController", "web-1", "", template)},
				findings:  []check.Finding{fromConfig, fromRevision},
			},
			{
				name:      "a ReplicationController whose owner is not in the input",
				manifests: []string{revision},
				findings:  []check.Finding{fromRevision},
			},
			{
				name: "a ReplicationController with a second image",
				manifests: []string{config, workload("v1", "ReplicationController", "web-1", ownedByConfig,
					"{template: {spec: "+bothSpec+"}}")},
				findings: []check.Finding{fromConfig, unpinnedImage("shop/ReplicationController/web-1", "sidecar")},
			},
		}
		for _, tt := range revisions {
			t.Run(dc.apiVersion+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, tt.manifests...), images)

				assertFindings(t, report, tt.findings...)
			})
		}
	}

	// A custom kind that shares a name with one that a controller makes is not
	// made by it. Else the two would leave their images to each other, and
	// neither would be reported. What it owns is still a copy.
	t.Run("a custom kind called Pod owns its owner", func(t *testing.T) {
		custom := workload("example.com/v1", "Pod", "p", ownerOf("apps/v1", "ReplicaSet", "r"), appSpec)
		set := workload("apps/v1", "ReplicaSet", "r", ownerOf("example.com/v1", "Pod", "p"), template)

		report := check.Run(build(t, set, custom), images)

		assertFindings(t, report, unpinnedImage("shop/Pod.example.com/p", "app"))
	})

	t.Run("a custom kind called Job under a CronJob", func(t *testing.T) {
		custom := workload("example.com/v1", "Job", "j", ownerOf("batch/v1", "CronJob", "backup"), template)

		report := check.Run(build(t, cronJob, custom), images)

		assertFindings(t, report, fromCronJob, unpinnedImage("shop/Job.example.com/j", "app"))
	})

	deployment := workload("apps/v1", "Deployment", "web", "", template)
	set := workload("apps/v1", "ReplicaSet", "web-1", ownerOf("apps/v1", "Deployment", "web"), template)
	replica := workload("v1", "Pod", "web-1-x", ownerOf("apps/v1", "ReplicaSet", "web-1"), appSpec)
	fromDeployment := unpinnedImage("shop/Deployment/web", "app")
	fromSet := unpinnedImage("shop/ReplicaSet/web-1", "app")
	fromReplica := unpinnedImage("shop/Pod/web-1-x", "app")

	excludedChains := []struct {
		name     string
		excluded []string
		findings []check.Finding
		skipped  []check.Finding
	}{
		{
			name:     "an excluded middle controller",
			excluded: []string{"shop/ReplicaSet/web-1"},
			findings: []check.Finding{fromDeployment},
		},
		{
			name:     "an excluded top controller",
			excluded: []string{"shop/Deployment/web"},
			findings: []check.Finding{fromSet},
			skipped:  []check.Finding{fromDeployment},
		},
		{
			name:     "every controller excluded",
			excluded: []string{"shop/Deployment/web", "shop/ReplicaSet/web-1"},
			findings: []check.Finding{fromReplica},
			skipped:  []check.Finding{fromDeployment, fromSet},
		},
		{
			name:     "an excluded pod under an excluded controller",
			excluded: []string{"shop/ReplicaSet/web-1", "shop/Pod/web-1-x"},
			findings: []check.Finding{fromDeployment},
		},
	}
	for _, tt := range excludedChains {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, deployment, set, replica),
				check.Options{Images: true, Excluded: only(tt.excluded...)})

			assertFindings(t, report, tt.findings...)
			var skips []check.Skip
			for _, f := range tt.skipped {
				skips = append(skips, check.Skip{Finding: f, Why: "excluded"})
			}
			assertSkips(t, report, skips...)
		})
	}

	// The pod did not get the image through a controller that lacks it.
	t.Run("an excluded middle controller with another image", func(t *testing.T) {
		other := strings.Replace(set, "image: app", "image: old", 1)

		report := check.Run(build(t, deployment, other, replica),
			check.Options{Images: true, Excluded: only("shop/ReplicaSet/web-1")})

		assertFindings(t, report, fromDeployment, fromReplica)
		assertSkips(t, report, check.Skip{Finding: unpinnedImage("shop/ReplicaSet/web-1", "old"), Why: "excluded"})
	})

	// The operator of a custom workload, such as an Argo Rollout, copies its pod
	// template to what it owns.
	ownedByRollout := []struct {
		name, apiVersion, kind, spec string
		copied                       bool
	}{
		{"ReplicaSet of a custom workload", "apps/v1", "ReplicaSet", template, true},
		{"Pod of a custom workload", "v1", "Pod", appSpec, true},
		{"Deployment of a custom workload", "apps/v1", "Deployment", template, false},
		{"Job of a custom workload", "batch/v1", "Job", template, false},
		{"custom ReplicaSet of a custom workload", "x/v1", "ReplicaSet", template, false},
		{"custom Pod of a custom workload", "x/v1", "Pod", appSpec, false},
	}
	for _, tt := range ownedByRollout {
		t.Run(tt.name, func(t *testing.T) {
			rollout := "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: o, namespace: shop}\n" +
				"spec: " + template + "\n"
			made := fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: made, namespace: shop, ownerReferences: "+
				"[{apiVersion: argoproj.io/v1alpha1, kind: Rollout, name: o, uid: u}]}\nspec: %s\n",
				tt.apiVersion, tt.kind, tt.spec)

			report := check.Run(build(t, rollout, made), images)

			want := 2
			if tt.copied {
				want = 1
			}
			assert.Len(t, report.Findings, want)
			assert.Contains(t, report.Findings, unpinnedImage("shop/Rollout.argoproj.io/o", "app"))
		})
	}

	t.Run("a custom workload without the image", func(t *testing.T) {
		const rollout = "apiVersion: argoproj.io/v1alpha1\nkind: Rollout\nmetadata: {name: o, namespace: shop}\n" +
			"spec: {workloadRef: {apiVersion: apps/v1, kind: Deployment, name: web}}\n"
		made := "apiVersion: v1\nkind: Pod\nmetadata: {name: made, namespace: shop, ownerReferences: " +
			"[{apiVersion: argoproj.io/v1alpha1, kind: Rollout, name: o, uid: u}]}\nspec: " + appSpec + "\n"

		assertFindings(t, check.Run(build(t, rollout, made), images), unpinnedImage("shop/Pod/made", "app"))
	})

	t.Run("a copy that the baseline lists stays baselined", func(t *testing.T) {
		known := []check.Finding{fromJob}

		report := check.Run(build(t, cronJob, job), check.Options{Images: true, Baseline: known})

		assertFindings(t, report, fromCronJob)
		assertSkips(t, report, check.Skip{Finding: fromJob, Why: "baselined"})
		assert.Zero(t, report.Stale)
		assert.Zero(t, report.Lost(known))
	})

	t.Run("a baseline entry for an image that a copy lacks is out of date", func(t *testing.T) {
		known := []check.Finding{unpinnedImage("shop/Job/backup-1", "gone")}

		report := check.Run(build(t, cronJob, job), check.Options{Images: true, Baseline: known})

		assertFindings(t, report, fromCronJob)
		assertSkips(t, report)
		assert.Equal(t, 1, report.Stale)
		assert.Equal(t, 1, report.Lost(known))
	})

	t.Run("an excluded copy that the baseline lists is skipped as excluded", func(t *testing.T) {
		report := check.Run(build(t, cronJob, job), check.Options{
			Images: true, Baseline: []check.Finding{fromJob}, Excluded: only("shop/Job/backup-1")})

		assertFindings(t, report, fromCronJob)
		assertSkips(t, report, check.Skip{Finding: fromJob, Why: "excluded"})
		assert.Zero(t, report.Stale)
	})

	t.Run("a baseline written without the controller is kept when it is back", func(t *testing.T) {
		g := build(t, cronJob, job)
		without := check.Run(g, check.Options{Images: true, Excluded: only("shop/CronJob/backup")})
		known, err := check.ReadBaseline(strings.NewReader(without.JSON()))
		require.NoError(t, err)

		report := check.Run(g, check.Options{Images: true, Baseline: known})

		assertFindings(t, report, fromCronJob)
		assertSkips(t, report, check.Skip{Finding: fromJob, Why: "baselined"})
		assert.Zero(t, report.Lost(known))
	})

	t.Run("an owner that is not in the input", func(t *testing.T) {
		assertFindings(t, check.Run(build(t, job), images), fromJob)
	})

	t.Run("an owner that has another image", func(t *testing.T) {
		other := strings.Replace(cronJob, "image: app", "image: app:latest", 1)

		assertFindings(t, check.Run(build(t, other, job), images),
			unpinnedImage("shop/CronJob/backup", "app:latest"), fromJob)
	})

	t.Run("an excluded owner", func(t *testing.T) {
		report := check.Run(build(t, cronJob, job, pod), check.Options{Images: true, Excluded: only("shop/CronJob/backup")})

		assertFindings(t, report, fromJob, sidecar)
		assertSkips(t, report, check.Skip{Finding: fromCronJob, Why: "excluded"})
	})

	t.Run("an owner in the baseline", func(t *testing.T) {
		report := check.Run(build(t, cronJob, job),
			check.Options{Images: true, Baseline: []check.Finding{fromCronJob, fromPod}})

		assertFindings(t, report)
		assertSkips(t, report, check.Skip{Finding: fromCronJob, Why: "baselined"})
		assert.Equal(t, 1, report.Stale)
	})

	t.Run("an owner of a kind that makes no such object", func(t *testing.T) {
		loop := func(name, owner string) string { return owned("Pod", name, "Pod, name: "+owner, appSpec) }

		report := check.Run(build(t, loop("a", "b"), loop("b", "a"), loop("c", "c")), images)

		assertFindings(t, report,
			unpinnedImage("shop/Pod/a", "app"), unpinnedImage("shop/Pod/b", "app"), unpinnedImage("shop/Pod/c", "app"))
	})

	t.Run("another link is not an owner", func(t *testing.T) {
		g := build(t, cronJob, job)
		require.Len(t, g.Edges, 1)
		g.Edges[0].Reasons = []dependency.Reason{{Name: "selector"}}

		assertFindings(t, check.Run(g, images), fromCronJob, fromJob)
	})
}

func TestRun_ImageBaseline(t *testing.T) {
	pod := unpinnedImage("shop/Pod/p", "nginx")

	t.Run("an entry that no longer applies is counted", func(t *testing.T) {
		tests := []struct {
			name     string
			manifest string
			entry    check.Finding
		}{
			{name: "the image is pinned", manifest: podWith("nginx:1.27"), entry: pod},
			{name: "another image", manifest: podWith("httpd"), entry: pod},
			{name: "another object", manifest: podWith("nginx"), entry: unpinnedImage("shop/Pod/q", "nginx")},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				report := check.Run(build(t, tt.manifest), check.Options{Images: true, Baseline: []check.Finding{tt.entry}})

				assert.Equal(t, 1, report.Stale)
				assert.Empty(t, report.Skipped)
			})
		}
	})

	t.Run("a reference entry is counted with and without images", func(t *testing.T) {
		for _, on := range []bool{false, true} {
			report := check.Run(build(t, podWith("nginx:1")), check.Options{Images: on, Baseline: []check.Finding{missingSecret}})

			assert.Equal(t, 1, report.Stale, "images: %v", on)
		}
	})

	manifests := []string{apiDeployment, podWith("nginx")}
	read := func(t *testing.T, report check.Report) []check.Finding {
		t.Helper()
		known, err := check.ReadBaseline(strings.NewReader(report.JSON()))
		require.NoError(t, err)
		return known
	}
	run := func(t *testing.T, on bool, baseline []check.Finding) check.Report {
		t.Helper()
		return check.Run(build(t, manifests...), check.Options{Images: on, Baseline: baseline})
	}

	t.Run("written with images, read without", func(t *testing.T) {
		report := run(t, false, read(t, run(t, true, nil)))

		assertFindings(t, report)
		assertSkips(t, report, check.Skip{Finding: missingSecret, Why: "baselined"})
		assert.Zero(t, report.Stale)
	})

	t.Run("written without images, read with", func(t *testing.T) {
		report := run(t, true, read(t, run(t, false, nil)))

		assertFindings(t, report, pod)
		assertSkips(t, report, check.Skip{Finding: missingSecret, Why: "baselined"})
		assert.Zero(t, report.Stale)
	})

	t.Run("written with a baseline replaces it", func(t *testing.T) {
		second := run(t, true, read(t, run(t, true, nil)))

		report := run(t, true, read(t, second))

		assert.Equal(t, second, report)
		assertFindings(t, report)
		assertSkips(t, report,
			check.Skip{Finding: missingSecret, Why: "baselined"},
			check.Skip{Finding: pod, Why: "baselined"})
	})

	t.Run("an image with unprintable characters", func(t *testing.T) {
		g := build(t, podWith(`"a\e\u202E\U000E0001<&>"`))

		report := check.Run(g, check.Options{Images: true, Baseline: read(t, check.Run(g, images))})

		assertFindings(t, report)
		assert.Len(t, report.Skipped, 1)
		assert.Zero(t, report.Stale)
	})
}

func TestReport_Images(t *testing.T) {
	two := webDeployment(`[{image: app}, {image: "nginx:latest"}]`, "[]")
	excluded := check.Options{Images: true, Excluded: only("shop/Pod/p")}

	tests := []struct {
		name      string
		manifests []string
		opts      check.Options
		want      string
	}{
		{
			name:      "with a broken reference",
			manifests: []string{apiDeployment, two, podWith("nginx")},
			opts:      excluded,
			want: "ERROR shop/Deployment/api -> shop/Secret/api-creds (envFrom): not in input\n" +
				"WARN shop/Deployment/web -> app: image has no fixed tag or digest\n" +
				"WARN shop/Deployment/web -> nginx:latest: image has no fixed tag or digest\n" +
				"1 broken reference; 2 unpinned images; 1 skipped (1 excluded)\n",
		},
		{
			name:      "one image alone",
			manifests: []string{podWith("nginx")},
			opts:      images,
			want: "WARN shop/Pod/p -> nginx: image has no fixed tag or digest\n" +
				"0 broken references; 1 unpinned image\n",
		},
		{
			name:      "only a skipped image",
			manifests: []string{podWith("nginx")},
			opts:      excluded,
			want:      "0 broken references; 1 skipped (1 excluded)\n",
		},
		{
			name:      "unprintable characters",
			manifests: []string{podWith(`"a\e[2J\nERROR b"`)},
			opts:      images,
			want: `WARN shop/Pod/p -> a\x1b[2J\nERROR b: image has no fixed tag or digest` + "\n" +
				"0 broken references; 1 unpinned image\n",
		},
		{
			name:      "an object with unprintable characters",
			manifests: []string{strings.Replace(podWith("nginx"), "name: p,", `name: "p\e[2J\nERROR b",`, 1)},
			opts:      images,
			want: `WARN shop/Pod/p\x1b[2J\nERROR b -> nginx: image has no fixed tag or digest` + "\n" +
				"0 broken references; 1 unpinned image\n",
		},
		{name: "nothing to say", manifests: []string{podWith("nginx:1")}, opts: images},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, check.Run(build(t, tt.manifests...), tt.opts).Text())
		})
	}

	t.Run("JSON", func(t *testing.T) {
		report := check.Run(build(t, apiDeployment, two, podWith("nginx")), excluded)

		assert.JSONEq(t, `{
			"schemaVersion": 1,
			"findings": [
				{"from": "shop/Deployment/api", "to": "shop/Secret/api-creds", "reason": "envFrom"},
				{"from": "shop/Deployment/web", "to": "app", "reason": "unpinnedImage"},
				{"from": "shop/Deployment/web", "to": "nginx:latest", "reason": "unpinnedImage"}
			],
			"skipped": [
				{"from": "shop/Pod/p", "to": "nginx", "reason": "unpinnedImage", "why": "excluded"}
			]
		}`, report.JSON())
	})
}

func TestRun_ImagesOfGraphsWithoutObjects(t *testing.T) {
	built := build(t, podWith("nginx"))

	report := check.Run(&dependency.Graph{Nodes: built.Nodes, Edges: built.Edges}, images)

	assertFindings(t, report)
	assertSkips(t, report)
}
