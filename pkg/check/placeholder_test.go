package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// fromCluster is the run over a cluster that was read for every kind, which
// holds names as they are.
var fromCluster = check.Options{Read: func(schema.GroupKind) bool { return true }, Complete: true}

// reading is a Deployment shop/in whose container has the fields.
func reading(fields string) string {
	return deploymentWith("{name: c, image: app:1, " + fields + "}")
}

func envFromMap(name string) string {
	return reading(fmt.Sprintf("envFrom: [{configMapRef: {name: %q}}]", name))
}

func TestRun_PlaceholderObjectNames(t *testing.T) {
	const from = "shop/Deployment/in"
	missing := func(name string) check.Finding {
		return check.Finding{From: from, To: "shop/ConfigMap/" + name, Reason: "envFrom"}
	}
	optional := reading(`envFrom: [{configMapRef: {name: "${X}", optional: true}}]`)
	annotated := replaceOnce(t, envFromMap("${X}"), "namespace: shop}",
		`namespace: shop, annotations: {cartographer/ignore-missing: "ConfigMap/*: known"}}`)

	tests := []struct {
		name, manifest string
		opts           check.Options
		to, why        string
	}{
		{name: "the whole name", manifest: envFromMap("${X}"), to: "${X}", why: "placeholder"},
		{name: "a part of the name", manifest: envFromMap("app-${ENV}-config"), to: "app-${ENV}-config", why: "placeholder"},
		{name: "a default", manifest: envFromMap("${X:=cfg}"), to: "${X:=cfg}", why: "placeholder"},
		{name: "a dollar name", manifest: envFromMap("$NAME"), to: "$NAME"},
		{name: "a dollar in parentheses", manifest: envFromMap("$(NAME)"), to: "$(NAME)"},
		{name: "a plain wrong name", manifest: envFromMap("gone"), to: "gone"},
		{name: "a brace without a dollar", manifest: envFromMap("{NAME}"), to: "{NAME}"},
		{name: "optional comes first", manifest: optional, to: "${X}", why: "optional"},
		{name: "excluded comes first", manifest: envFromMap("${X}"), opts: check.Options{Excluded: only(from)},
			to: "${X}", why: "excluded"},
		{name: "before the annotation", manifest: annotated, to: "${X}", why: "placeholder"},
		{name: "before assume-exists", manifest: envFromMap("${X}"),
			opts: check.Options{AssumeExists: patterns(t, "ConfigMap/*")}, to: "${X}", why: "placeholder"},
		{name: "before the baseline", manifest: envFromMap("${X}"),
			opts: check.Options{Baseline: []check.Finding{missing("${X}")}}, to: "${X}", why: "placeholder"},
		{name: "read from a cluster", manifest: envFromMap("${X}"), opts: fromCluster, to: "${X}"},
		{name: "in a complete input", manifest: envFromMap("${X}"), opts: check.Options{Complete: true}, to: "${X}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifest), tt.opts)

			assertOutcome(t, report, missing(tt.to), tt.why)
			assert.Zero(t, report.Stale)
		})
	}

	// The name alone counts: a namespace that is filled in later changes nothing.
	subject := func(namespace, name, subjectNamespace string) string {
		return fmt.Sprintf("apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\n"+
			"metadata: {name: in, namespace: %q}\nroleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, "+
			"name: view}\nsubjects: [{kind: ServiceAccount, name: %q, namespace: %q}]", namespace, name, subjectNamespace)
	}
	bound := func(namespace, to string) check.Finding {
		return check.Finding{From: namespace + "/RoleBinding/in", To: to, Reason: "subject"}
	}
	for _, tt := range []struct {
		name, manifest string
		want           check.Finding
		why            string
	}{
		{"a name in another namespace", subject("shop", "${SA}", "ops"), bound("shop", "ops/ServiceAccount/${SA}"),
			"placeholder"},
		{"another namespace filled in later", subject("shop", "sa", "${NS}"),
			bound("shop", "${NS}/ServiceAccount/sa"), "external"},
		{"the own namespace filled in later", subject("${NS}", "sa", "${NS}"),
			bound("${NS}", "${NS}/ServiceAccount/sa"), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The role that it binds is declared, to leave the subject alone.
			role := "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: view}"

			assertOutcome(t, check.Run(build(t, tt.manifest, role), check.Options{}), tt.want, tt.why)
		})
	}
}

func TestRun_PlaceholderAskedNames(t *testing.T) {
	const (
		workload = "shop/Deployment/in"
		cfg      = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cfg, namespace: shop}\ndata: {a: x}"
		http     = "{ports: [{port: 80, name: http}]}"
	)
	gateway := listenerGateway("shop", "http")
	part := func(from, to, reason string) check.Finding {
		return check.Finding{From: from, To: to, Reason: reason}
	}

	// Each row asks for the name, of something that declares others.
	rows := []struct {
		name      string
		manifests func(asked string) []string
		want      func(asked string) check.Finding
	}{
		{"a probe", func(asked string) []string {
			return []string{reading(fmt.Sprintf("ports: [{name: http, containerPort: 80}], "+
				"readinessProbe: {httpGet: {port: %q}}", asked))}
		}, func(asked string) check.Finding {
			return probeFinding(workload, "readinessProbe", asked)
		}},
		{"a lifecycle hook", func(asked string) []string {
			return []string{reading(fmt.Sprintf("ports: [{name: http, containerPort: 80}], "+
				"lifecycle: {preStop: {httpGet: {port: %q}}}", asked))}
		}, func(asked string) check.Finding {
			return probeFinding(workload, "preStop", asked)
		}},
		{"a ServiceMonitor", func(asked string) []string {
			return []string{serviceMonitor(fmt.Sprintf("%q", asked)), scraped("web", "shop", "[{name: http, port: 80}]")}
		}, func(asked string) check.Finding {
			return monitorFinding("ServiceMonitor", "shop/Service/web", asked)
		}},
		{"a PodMonitor", func(asked string) []string {
			return []string{podMonitor(fmt.Sprintf("%q", asked)), app("apps/v1", "Deployment", "web", "http")}
		}, func(asked string) check.Finding {
			return monitorFinding("PodMonitor", "shop/Deployment/web", asked)
		}},
		{"a sectionName", func(asked string) []string {
			return []string{attached("HTTPRoute", "shop", fmt.Sprintf("{name: gw, sectionName: %q}", asked)), gateway}
		}, func(asked string) check.Finding {
			f := part("shop/HTTPRoute/in", "shop/Gateway/gw", "parentRef")
			f.Section = asked
			return f
		}},
		{"a key of env", func(asked string) []string {
			return []string{reading(fmt.Sprintf("env: [{name: A, valueFrom: {configMapKeyRef: {name: cfg, key: %q}}}]",
				asked)), cfg}
		}, func(asked string) check.Finding {
			f := part(workload, "shop/ConfigMap/cfg", "env")
			f.Key = asked
			return f
		}},
		{"a key of a volume", func(asked string) []string {
			return []string{inShop("v1", "Pod", fmt.Sprintf("{containers: [{name: c, image: app:1}], volumes: "+
				"[{name: v, configMap: {name: cfg, items: [{key: %q, path: p}]}}]}", asked)), cfg}
		}, func(asked string) check.Finding {
			f := part("shop/Pod/in", "shop/ConfigMap/cfg", "volume")
			f.Key = asked
			return f
		}},
		{"an Ingress port name", func(asked string) []string {
			return []string{ingress(fmt.Sprintf("{service: {name: web, port: {name: %q}}}", asked)), portService(http)}
		}, func(asked string) check.Finding {
			return portFinding("shop/Ingress/in", "ingressBackend", asked)
		}},
		{"a targetPort", func(asked string) []string {
			return []string{portService(fmt.Sprintf("{selector: {app: web}, ports: [{port: 80, targetPort: %q}]}", asked)),
				portPod("web", listening("http"))}
		}, func(asked string) check.Finding {
			return targetFinding("web", asked)
		}},
	}
	for _, row := range rows {
		for _, tt := range []struct {
			name, asked string
			opts        check.Options
			why         string
		}{
			{"filled in later", "${P}", check.Options{}, "placeholder"},
			{"a part filled in later", "a-${P}", check.Options{}, "placeholder"},
			{"a dollar name", "$NAME", check.Options{}, ""},
			{"a dollar in parentheses", "$(NAME)", check.Options{}, ""},
			{"a typo", "htp", check.Options{}, ""},
			{"read from a cluster", "${P}", fromCluster, ""},
		} {
			t.Run(row.name+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, row.manifests(tt.asked)...), tt.opts)

				assertOutcome(t, report, row.want(tt.asked), tt.why)
			})
		}
	}
}

// What declares a name that is filled in later may declare the one that is asked
// for, so nothing is said, but only if the text around the "${...}" fits.
func TestRun_PlaceholderDeclaredNames(t *testing.T) {
	for _, tt := range []struct{ later, kind string }{
		{later: `"${N}"`, kind: "may become it"},
		{later: `"app-${N}"`, kind: "can never become it"},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			assertDeclaredNames(t, tt.later, tt.kind == "may become it")
		})
	}

	// Only a name may turn out to be the one that is filled in.
	const later = `"${N}"`
	service := portService("{selector: {app: web}, ports: [{port: 80, name: " + later + ", targetPort: htp}]}")
	t.Run("a number asked of a Service with such a port name", func(t *testing.T) {
		report := check.Run(build(t, ingress("{service: {name: web, port: {number: 81}}}"), service), check.Options{})

		assertFindings(t, report, portFinding("shop/Ingress/in", "ingressBackend", "81"))
	})
	t.Run("a targetPort of a Service with such a port name", func(t *testing.T) {
		report := check.Run(build(t, service, portPod("web", listening("http"))), check.Options{})

		assertFindings(t, report, targetFinding("web", "htp"))
	})
}

// assertDeclaredNames declares the name later where each rule looks for another.
// silent says that later may become that one.
func assertDeclaredNames(t *testing.T, later string, silent bool) {
	t.Helper()
	keyed := func(kind, field string) []string {
		ref := map[string]string{"ConfigMap": "configMapKeyRef", "Secret": "secretKeyRef"}[kind]
		return []string{reading("env: [{name: A, valueFrom: {" + ref + ": {name: cfg, key: a}}}]"),
			"apiVersion: v1\nkind: " + kind + "\nmetadata: {name: cfg, namespace: shop}\n" + field + ": {" + later + ": x}"}
	}
	declaring := func(name string) string {
		return "{containers: [{name: c, ports: [{containerPort: 80, name: " + name + "}]}]}"
	}
	target := portService("{selector: {app: web}, ports: [{port: 80, targetPort: http}]}")
	byName := ingress("{service: {name: web, port: {name: http}}}")

	tests := []struct {
		name      string
		manifests []string
		// inCluster is how many findings the same objects of a cluster have.
		inCluster int
	}{
		{"a container port that a probe names", []string{reading("ports: [{containerPort: 80, name: " + later + "}], " +
			"readinessProbe: {httpGet: {port: http}}")}, 1},
		{"a container port that a targetPort names", []string{target, portPod("web", declaring(later))}, 1},
		{"the container port of one of two pods",
			[]string{target, portPod("web", declaring(later)), portPod("other", declaring("grpc"))}, 2},
		{"a container port that a PodMonitor names",
			[]string{podMonitor("http"), app("apps/v1", "Deployment", "web", later)}, 1},
		{"a Service port that an Ingress names",
			[]string{byName, portService("{ports: [{port: 80, name: " + later + "}]}")}, 1},
		{"a Service port that a ServiceMonitor names",
			[]string{serviceMonitor("metrics"), scraped("web", "shop", "[{name: "+later+", port: 80}]")}, 1},
		{"a listener", []string{attached("HTTPRoute", "shop", "{name: gw, sectionName: https}"),
			listenerGateway("shop", "http", later)}, 1},
		{"a key of data", keyed("ConfigMap", "data"), 1},
		{"a key of binaryData", keyed("ConfigMap", "binaryData"), 1},
		{"a key of stringData", keyed("Secret", "stringData"), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := build(t, tt.manifests...)

			report := check.Run(g, check.Options{})

			if silent {
				assertNothing(t, report)
			} else {
				assert.Len(t, report.Findings, tt.inCluster)
				assert.Empty(t, report.Skipped)
			}
			assert.Len(t, check.Run(g, fromCluster).Findings, tt.inCluster)
		})
	}
}

// A "${...}" may be filled in with any text, or none, and the rest stays.
func TestRun_PlaceholderCouldBecome(t *testing.T) {
	tests := []struct {
		declared, asked string
		// why is "" for a finding, and "none" when nothing is said.
		why string
	}{
		{"${N}", "b", "none"},
		{"app-${ENV}.yaml", "b", ""},
		{"app-${ENV}.yaml", "app-prod.yaml", "none"},
		{"app-${ENV}.yaml", "app-.yaml", "none"},
		{"app-${ENV}.yaml", "app-prod.yml", ""},
		{"app-${ENV}.yaml", "my-app-prod.yaml", ""},
		{"x${N}x", "xx", "none"},
		{"x${N}x", "x", ""},
		{"${A}-${B}", "a-b", "none"},
		{"${A}-${B}", "ab", ""},
		{"${A}${B}", "ab", "none"},
		{"a${X}b${Y}c", "a1b2c", "none"},
		{"a${X}b${Y}c", "acb", ""},
		{"a${X}bb${Y}c", "abc", ""},
		{"app-${E:-a-${F}}.yaml", "app-z.yaml", "none"},
		{"app-${E:-a-${F}}.yaml", "app-z}.yaml.bak", ""},
		{"app-${E:={x}}", "app-z", "none"},
		{"k-${N", "k-anything", "none"},
		{"k-${N", "other", ""},
		{"$N", "b", ""},
		// A name that is asked for with a "${...}" is matched as it is written.
		{"${K}", "${K}", "none"},
		{"app-${K}", "app-${K}", "none"},
		{"${OTHER}", "${K}", "placeholder"},
	}
	for _, tt := range tests {
		t.Run(tt.declared+" for "+tt.asked, func(t *testing.T) {
			workload := reading(fmt.Sprintf("env: [{name: A, valueFrom: {configMapKeyRef: {name: cfg, key: %q}}}]", tt.asked))
			cfg := fmt.Sprintf("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cfg, namespace: shop}\ndata: {%q: x}",
				tt.declared)
			want := check.Finding{From: "shop/Deployment/in", To: "shop/ConfigMap/cfg", Reason: "env", Key: tt.asked}

			report := check.Run(build(t, workload, cfg), check.Options{})

			if tt.why == "none" {
				assertNothing(t, report)
				return
			}
			assertOutcome(t, report, want, tt.why)
		})
	}
}

// A Service cannot reach an init container that is not a sidecar, so its names
// say nothing of a targetPort. A PodMonitor reads the names of every container.
func TestRun_PlaceholderUnreachablePorts(t *testing.T) {
	const later = `{name: i, ports: [{name: "${N}", containerPort: 81}]`
	pod := func(main, init string) string {
		return portPod("web", "{containers: [{name: c, ports: [{containerPort: 80, name: "+main+"}]}], "+
			"initContainers: ["+init+"]}")
	}
	target := func(name string) string {
		return portService(fmt.Sprintf("{selector: {app: web}, ports: [{port: 80, targetPort: %q}]}", name))
	}

	t.Run("an ordinary init container", func(t *testing.T) {
		report := check.Run(build(t, target("htp"), pod("http", later+"}")), check.Options{})

		assertOutcome(t, report, targetFinding("web", "htp"), "")
	})
	t.Run("an ordinary init container of a filled in targetPort", func(t *testing.T) {
		report := check.Run(build(t, target("${T}"), pod("http", later+"}")), check.Options{})

		assertOutcome(t, report, targetFinding("web", "${T}"), "placeholder")
	})
	for name, manifests := range map[string][]string{
		"a sidecar":                   {target("htp"), pod("http", later+", restartPolicy: Always}")},
		"a sidecar that may be one":   {target("htp"), pod("http", later+`, restartPolicy: "${P}"}`)},
		"a container":                 {target("htp"), pod(`"${N}"`, "")},
		"a PodMonitor reads them all": {podMonitor("htp"), pod("http", later+"}")},
	} {
		t.Run(name, func(t *testing.T) {
			assertNothing(t, check.Run(build(t, manifests...), check.Options{}))
		})
	}
}

func TestRun_PlaceholderImages(t *testing.T) {
	const from = "shop/Deployment/in"
	found := func(image string) check.Finding {
		return check.Finding{From: from, To: image, Reason: "unpinnedImage"}
	}
	pod := func(image string) string { return deploymentWith(fmt.Sprintf("{name: c, image: %q}", image)) }
	images := check.Options{Images: true}

	tests := []struct {
		image string
		opts  check.Options
		// why is "" for a finding, and "none" when nothing is said.
		why string
	}{
		{image: "${IMAGE}", opts: images, why: "placeholder"},
		{image: " ${IMAGE} ", opts: images, why: "placeholder"},
		{image: "registry.example.com:5000/${APP}", opts: images, why: "placeholder"},
		{image: "${REGISTRY}/${APP}", opts: images, why: "placeholder"},
		{image: "registry/app-${ARCH}", opts: images, why: "placeholder"},
		{image: "${IMAGE}:latest", opts: images},
		{image: "${REGISTRY}/app", opts: images},
		{image: "$IMAGE", opts: images},
		{image: "$(IMAGE)", opts: images},
		{image: "nginx", opts: images},
		{image: "app:${TAG}", opts: images, why: "none"},
		{image: "${IMAGE}@sha256:abc", opts: images, why: "none"},
		{image: "${IMAGE}", why: "none"},
		{image: "${IMAGE}", opts: check.Options{Images: true, Excluded: only(from)}, why: "excluded"},
		{image: "${IMAGE}", opts: check.Options{Images: true, Baseline: []check.Finding{found("${IMAGE}")}},
			why: "placeholder"},
		{image: "${IMAGE}", opts: check.Options{Images: true, Read: fromCluster.Read, Complete: true}},
		// What is written inside a placeholder splits nothing.
		{image: "${IMAGE:-reg.io/nginx}", opts: images, why: "placeholder"},
		{image: "${IMAGE:-nginx}", opts: images, why: "placeholder"},
		{image: "${IMAGE:=nginx:latest}", opts: images, why: "placeholder"},
		{image: "${IMAGE:-app@sha256:abc}", opts: images, why: "placeholder"},
		{image: "${IMAGE:-${DEFAULT}}", opts: images, why: "placeholder"},
		{image: "${IMAGE:-${DEFAULT:-reg.io/nginx}}", opts: images, why: "placeholder"},
		{image: "${IMAGE:-{{x}/y}}", opts: images, why: "placeholder"},
		{image: "registry/app-${V:-a/b}", opts: images, why: "placeholder"},
		{image: "${IMAGE:-reg.io/nginx", opts: images, why: "placeholder"},
		{image: "${IMAGE:-${DEFAULT:-a:1}}:latest", opts: images},
		{image: "${REGISTRY:-reg.io:5000}/app", opts: images},
		{image: "${REGISTRY:-reg.io/a}/app:latest", opts: images},
		{image: "app:${TAG:-latest}", opts: images, why: "none"},
		{image: "${REGISTRY:-reg.io}/app:${TAG:=a/b}", opts: images, why: "none"},
		{image: "${IMAGE:-nginx}@sha256:abc", opts: images, why: "none"},
		// A cluster holds an image as it is written, braces and all.
		{image: "${IMAGE:-reg.io/nginx}", opts: check.Options{Images: true, Read: fromCluster.Read, Complete: true}},
		{image: "${IMAGE:-nginx}", opts: check.Options{Images: true, Read: fromCluster.Read, Complete: true}, why: "none"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%q %s", tt.image, tt.why), func(t *testing.T) {
			report := check.Run(build(t, pod(tt.image)), tt.opts)

			if tt.why == "none" {
				assertNothing(t, report)
				return
			}
			assertOutcome(t, report, found(tt.image), tt.why)
			assert.Zero(t, report.Stale)
		})
	}
}

func TestChanges_Placeholder(t *testing.T) {
	const gone = "shop/Deployment/in -> shop/ConfigMap/gone (envFrom): not in input"

	for _, tt := range []struct {
		name          string
		before, after string
		broken, fixed []string
	}{
		{name: "a name filled in later comes", before: reading("tty: true"), after: envFromMap("${X}")},
		{name: "a name filled in later goes", before: envFromMap("${X}"), after: reading("tty: true")},
		{name: "it stays", before: envFromMap("${X}"), after: envFromMap("${X}")},
		{name: "a plain name replaces it", before: envFromMap("${X}"), after: envFromMap("gone"), broken: []string{gone}},
		{name: "it replaces a plain name", before: envFromMap("gone"), after: envFromMap("${X}"), fixed: []string{gone}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := build(t, tt.before), build(t, tt.after)

			broken, fixed := check.Changes(check.Run(before, check.Options{}), check.Run(after, check.Options{}),
				check.Run(after, check.Options{Complete: true}), dependency.Compare(before, after))

			assert.Equal(t, tt.broken, references(broken))
			assert.Equal(t, tt.fixed, references(fixed))
		})
	}
}

// changesBetween is what Changes says of two inputs, run as diff runs them.
func changesBetween(t *testing.T, old, changed []string) (broken, fixed []string) {
	t.Helper()
	before, after := build(t, old...), build(t, changed...)
	b, f := check.Changes(check.Run(before, check.Options{}), check.Run(after, check.Options{}),
		check.Run(after, check.Options{Complete: true}), dependency.Compare(before, after))
	return references(b), references(f)
}

// A target that the change removes was there under the very name, so the break
// is certain.
func TestChanges_PlaceholderTargetRemoved(t *testing.T) {
	const (
		role  = "apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: view}"
		sa    = "apiVersion: v1\nkind: ServiceAccount\nmetadata: {name: \"${SA}\", namespace: ops}"
		spare = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: spare, namespace: ops}"
		cfg   = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: \"${APP}-cfg\", namespace: shop}"
		bound = "apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata: {name: in, namespace: shop}\n" +
			"roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}\n" +
			"subjects: [{kind: ServiceAccount, name: \"${SA}\", namespace: ops}]"
		ownLine   = "shop/Deployment/in -> shop/ConfigMap/${APP}-cfg (envFrom): not in input"
		otherLine = "shop/RoleBinding/in -> ops/ServiceAccount/${SA} (subject): not in input"
	)
	reads := envFromMap("${APP}-cfg")
	optional := reading(`envFrom: [{configMapRef: {name: "${APP}-cfg", optional: true}}]`)
	annotated := replaceOnce(t, reads, "namespace: shop}",
		`namespace: shop, annotations: {cartographer/ignore-missing: "ConfigMap/*: known"}}`)

	for _, tt := range []struct {
		name          string
		before, after []string
		broken        []string
	}{
		{"of the own namespace", []string{reads, cfg}, []string{reads}, []string{ownLine}},
		{"read by one that comes", []string{cfg}, []string{reads}, []string{ownLine}},
		{"the last of another namespace", []string{bound, role, sa}, []string{bound, role}, []string{otherLine}},
		{"one of another namespace", []string{bound, role, sa, spare}, []string{bound, role, spare}, []string{otherLine}},
		{"optional", []string{optional, cfg}, []string{optional}, nil},
		{"annotated", []string{annotated, cfg}, []string{annotated}, nil},
		{"never there", []string{reads, spare}, []string{reads}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := changesBetween(t, tt.before, tt.after)

			assert.Equal(t, tt.broken, broken)
			assert.Empty(t, fixed)
		})
	}
}

// Each row asks for the name ${P}, of something that declares a name.
func TestChanges_PlaceholderPartRemoved(t *testing.T) {
	const asked = `"${P}"`
	keys := func(name string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cfg, namespace: shop}\ndata: {" + name + ": x, z: x}"
	}
	for _, row := range []struct {
		name      string
		manifests func(declared string) []string
		line      string
	}{
		{"a probe", func(declared string) []string {
			return []string{reading("ports: [{name: " + declared + ", containerPort: 80}], " +
				"readinessProbe: {httpGet: {port: " + asked + "}}")}
		}, `shop/Deployment/in (readinessProbe): port "${P}" not in its container`},
		{"a lifecycle hook", func(declared string) []string {
			return []string{reading("ports: [{name: " + declared + ", containerPort: 80}], " +
				"lifecycle: {preStop: {httpGet: {port: " + asked + "}}}")}
		}, `shop/Deployment/in (preStop): port "${P}" not in its container`},
		{"a targetPort", func(declared string) []string {
			return []string{portService("{selector: {app: web}, ports: [{port: 80, targetPort: " + asked + "}]}"),
				portPod("web", listening(declared))}
		}, "shop/Service/web -> shop/Pod/web (selector): port ${P} not in input"},
		{"an Ingress port name", func(declared string) []string {
			return []string{ingress("{service: {name: web, port: {name: " + asked + "}}}"),
				portService("{ports: [{port: 80, name: " + declared + "}]}")}
		}, "shop/Ingress/in -> shop/Service/web (ingressBackend): port ${P} not in input"},
		{"a ServiceMonitor", func(declared string) []string {
			return []string{serviceMonitor(asked), scraped("web", "shop", "[{name: "+declared+", port: 80}]")}
		}, "shop/ServiceMonitor.monitoring.coreos.com/m -> shop/Service/web (selector): port ${P} not in input"},
		{"a PodMonitor", func(declared string) []string {
			return []string{podMonitor(asked), app("apps/v1", "Deployment", "web", declared)}
		}, "shop/PodMonitor.monitoring.coreos.com/m -> shop/Deployment/web (selector): port ${P} not in input"},
		{"a listener", func(declared string) []string {
			return []string{attached("HTTPRoute", "shop", "{name: gw, sectionName: "+asked+"}"),
				listenerGateway("shop", "other", declared)}
		}, `shop/HTTPRoute/in -> shop/Gateway/gw (parentRef): section "${P}" not in input`},
		{"a key of env", func(declared string) []string {
			return []string{reading("env: [{name: A, valueFrom: {configMapKeyRef: {name: cfg, key: " + asked + "}}}]"),
				keys(declared)}
		}, `shop/Deployment/in -> shop/ConfigMap/cfg (env): key "${P}" not in input`},
		{"a key of a volume", func(declared string) []string {
			return []string{inShop("v1", "Pod", "{containers: [{name: c, image: app:1}], volumes: "+
				"[{name: v, configMap: {name: cfg, items: [{key: "+asked+", path: p}]}}]}"), keys(declared)}
		}, `shop/Pod/in -> shop/ConfigMap/cfg (volume): key "${P}" not in input`},
	} {
		for _, tt := range []struct {
			name, before, after string
			broken              bool
		}{
			{"goes", asked, "gone", true},
			{"gets another filled in name", asked, `"${Q}"`, true},
			{"stays", asked, asked, false},
			{"was never there", "old", "gone", false},
			{"comes", "gone", asked, false},
		} {
			t.Run(row.name+" "+tt.name, func(t *testing.T) {
				broken, fixed := changesBetween(t, row.manifests(tt.before), row.manifests(tt.after))

				var want []string
				if tt.broken {
					want = []string{row.line}
				}
				assert.Equal(t, want, broken)
				assert.Empty(t, fixed)
			})
		}
	}
}

// The name may go from somewhere else than where the reference was before.
func TestChanges_PlaceholderPartMoved(t *testing.T) {
	const later = `"${P}"`
	keys := func(name, data string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + ", namespace: shop}\ndata: {" + data + ": x}"
	}
	consumer := func(name, config string) string {
		return inShop("v1", "Pod", "{containers: [{name: c, image: app:1, env: [{name: A, valueFrom: "+
			"{configMapKeyRef: {name: "+config+", key: "+later+"}}}]}]}") + "\n---\n" +
			"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + ", namespace: shop}"
	}
	keyLine := func(config string) []string {
		return []string{"shop/Pod/in -> shop/ConfigMap/" + config + ` (env): key "${P}" not in input`}
	}
	target := func(selector string) string {
		return portService("{selector: {app: " + selector + "}, ports: [{port: 80, targetPort: " + later + "}]}")
	}
	targetLine := func(pod, protocol string) []string {
		return []string{"shop/Service/web -> shop/Pod/" + pod + " (selector): " + protocol + "port ${P} not in input"}
	}
	other := strings.Replace(portPod("other", listening("x")), "app: web", "app: new", 1)
	// Two containers, of which only the second asks.
	probed := func(first string) string {
		return deploymentWith("{name: a, image: app:1, ports: [{name: "+first+", containerPort: 80}]}",
			"{name: b, image: app:1, readinessProbe: {httpGet: {port: "+later+"}}}")
	}
	udp := portPod("web", "{containers: [{name: c, ports: [{containerPort: 80, name: "+later+", protocol: UDP}]}]}")
	const hashed, rehashed = "cfg-2456789bcd", "cfg-fghkmt2456"
	// An operator may add any port to a custom workload that declares none.
	custom := strings.Replace(app("apps/v1", "Deployment", "web"), "apps/v1\nkind: Deployment",
		"argoproj.io/v1alpha1\nkind: Rollout", 1)
	listeners := attached("HTTPRoute", "shop", "{name: gw, sectionName: "+later+"}")
	overUDP := portService("{selector: {app: web}, ports: [{port: 80, protocol: UDP, targetPort: " + later + "}]}")
	twice := portService("{selector: {app: web}, ports: [{port: 80, targetPort: " + later + "}, " +
		"{port: 80, protocol: UDP, targetPort: " + later + "}]}")

	for _, tt := range []struct {
		name          string
		before, after []string
		broken        []string
	}{
		{"a consumer that comes reads a key that goes",
			[]string{keys("cfg", later)}, []string{keys("cfg", "a"), consumer("x", "cfg")}, keyLine("cfg")},
		{"a consumer that comes reads a key that was never there",
			[]string{keys("cfg", "a")}, []string{keys("cfg", "a"), consumer("x", "cfg")}, nil},
		{"a ConfigMap of another hash loses the key",
			[]string{consumer("x", hashed), keys(hashed, later)}, []string{consumer("x", rehashed), keys(rehashed, "a")},
			keyLine(rehashed)},
		{"the pod that has the port goes",
			[]string{target("web"), portPod("web", listening(later)), portPod("other", listening("x"))},
			[]string{target("web"), portPod("other", listening("x"))}, targetLine("other", "")},
		{"the selector leaves the port",
			[]string{target("web"), portPod("web", listening(later)), other},
			[]string{target("new"), portPod("web", listening(later)), other}, targetLine("other", "")},
		{"the port changes its protocol",
			[]string{target("web"), portPod("web", listening(later))}, []string{target("web"), udp},
			targetLine("web", "TCP ")},
		{"the protocol asked for changes as the pod that has the port goes",
			[]string{target("web"), portPod("web", listening(later))}, []string{overUDP, portPod("other", listening("x"))},
			targetLine("other", "")},
		{"the protocol asked for changes of a port that was never there",
			[]string{target("web"), portPod("web", listening("x"))}, []string{overUDP, portPod("other", listening("x"))},
			nil},
		{"a reference that was broken before", []string{probed(later)}, []string{probed("gone")}, nil},
		{"a monitor selected only what may have any port",
			[]string{podMonitor(later), custom},
			[]string{podMonitor(later), app("apps/v1", "Deployment", "web", "x")}, nil},
		{"a Gateway had no listener",
			[]string{listeners, listenerGateway("shop")}, []string{listeners, listenerGateway("shop", "http")}, nil},
		{"a protocol never had the port",
			[]string{twice, portPod("web", listening(later))}, []string{twice, portPod("web", listening(later))}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := changesBetween(t, tt.before, tt.after)

			assert.Equal(t, tt.broken, broken)
			assert.Empty(t, fixed)
		})
	}
}

// What something made before and nothing makes now was there, so it is lost. Each
// case has the same outcome whether the name is filled in later or not.
func TestChanges_PlaceholderMakerRemoved(t *testing.T) {
	for _, name := range []string{"${APP}", "app"} {
		secret := name + "-tls"
		reads := reading(fmt.Sprintf("envFrom: [{secretRef: {name: %q}}]", secret))
		optional := reading(fmt.Sprintf("envFrom: [{secretRef: {name: %q, optional: true}}]", secret))
		annotated := replaceOnce(t, reads, "namespace: shop}",
			`namespace: shop, annotations: {cartographer/ignore-missing: "Secret/*: known"}}`)
		external := externalSecret(fmt.Sprintf("{target: {name: %q}}", secret))
		other := externalSecret("{target: {name: other}}")
		certificate := inShop("cert-manager.io/v1", "Certificate", fmt.Sprintf("{secretName: %q}", secret))
		sealed := fmt.Sprintf("apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\n"+
			"metadata: {name: %q, namespace: shop}", secret)
		declared := fmt.Sprintf("apiVersion: v1\nkind: Secret\nmetadata: {name: %q, namespace: shop}", secret)
		line := "shop/Deployment/in -> shop/Secret/" + secret + " (envFrom): not in input"

		set := inShop("apps/v1", "StatefulSet", "{volumeClaimTemplates: [{metadata: {name: data}}]}")
		claims := inShop("v1", "Pod", fmt.Sprintf("{containers: [{name: c, image: app:1}], "+
			"volumes: [{name: v, persistentVolumeClaim: {claimName: %q}}]}", "data-in-"+name+"-0"))
		set = replaceOnce(t, set, "name: in,", fmt.Sprintf("name: %q,", "in-"+name))
		claimLine := "shop/Pod/in -> shop/PersistentVolumeClaim/data-in-" + name + "-0 (volume): not in input"

		// The Gateway is in another namespace than the Secret, which the change
		// leaves empty.
		gw := inShop("gateway.networking.k8s.io/v1", "Gateway", fmt.Sprintf("{listeners: [{name: l, port: 443, "+
			"protocol: HTTPS, tls: {certificateRefs: [{name: %q, namespace: certs}]}}]}", secret))
		elsewhere := replaceOnce(t, certificate, "namespace: shop", "namespace: certs")
		otherLine := "shop/Gateway/in -> certs/Secret/" + secret + " (certificateRef): not in input"

		for _, tt := range []struct {
			name          string
			before, after []string
			broken        []string
		}{
			{"an ExternalSecret goes", []string{reads, external}, []string{reads}, []string{line}},
			{"a Certificate goes", []string{reads, certificate}, []string{reads}, []string{line}},
			{"a SealedSecret goes", []string{reads, sealed}, []string{reads}, []string{line}},
			{"the maker makes another", []string{reads, external}, []string{reads, other}, []string{line}},
			{"read by one that comes", []string{external}, []string{reads}, []string{line}},
			{"a StatefulSet goes", []string{claims, set}, []string{claims}, []string{claimLine}},
			{"a maker of another namespace goes", []string{gw, elsewhere}, []string{gw}, []string{otherLine}},
			{"the maker stays", []string{reads, external}, []string{reads, external}, nil},
			{"one of two makers stays", []string{reads, external, sealed}, []string{reads, sealed}, nil},
			{"declared, then made", []string{reads, declared}, []string{reads, external}, nil},
			{"made, then declared", []string{reads, external}, []string{reads, declared}, nil},
			{"the declared one goes and the maker stays",
				[]string{reads, declared, external}, []string{reads, external}, nil},
			{"optional", []string{optional, external}, []string{optional}, nil},
			{"annotated", []string{annotated, external}, []string{annotated}, nil},
			{"never made", []string{reads, other}, []string{reads}, nil},
		} {
			t.Run(name+" "+tt.name, func(t *testing.T) {
				broken, fixed := changesBetween(t, tt.before, tt.after)

				assert.Equal(t, tt.broken, broken)
				assert.Empty(t, fixed)
			})
		}
	}
}

// A maker fills in the keys of what it makes, so a key may go with the maker.
func TestChanges_PlaceholderKeyMakerRemoved(t *testing.T) {
	const hashed, rehashed = "s-2456789bcd", "s-fghkmt2456"
	reads := func(name, key string) string {
		return reading(fmt.Sprintf("env: [{name: A, valueFrom: {secretKeyRef: {name: %q, key: %q}}}]", name, key))
	}
	declared := func(name, key string) string {
		return fmt.Sprintf("apiVersion: v1\nkind: Secret\nmetadata: {name: %q, namespace: shop}\n"+
			"data: {%q: eA==}", name, key)
	}
	maker := func(name string) string {
		return externalSecret(fmt.Sprintf("{target: {name: %q}}", name))
	}

	for _, names := range []struct{ secret, key string }{
		{"${A}", "${A}"}, {"a", "${A}"}, {"${A}", "a"}, {"a", "a"},
	} {
		s, k := names.secret, names.key
		line := fmt.Sprintf("shop/Deployment/in -> shop/Secret/%s (env): key %q not in input", s, k)
		lacks, has := declared(s, "other"), declared(s, k)

		for _, tt := range []struct {
			name          string
			before, after []string
			broken        []string
		}{
			{"the maker goes", []string{reads(s, k), lacks, maker(s)}, []string{reads(s, k), lacks}, []string{line}},
			{"the maker makes another",
				[]string{reads(s, k), lacks, maker(s)}, []string{reads(s, k), lacks, maker("other")}, []string{line}},
			{"made, then declared without it",
				[]string{reads(s, k), maker(s)}, []string{reads(s, k), lacks}, []string{line}},
			{"made, then declared with it", []string{reads(s, k), maker(s)}, []string{reads(s, k), has}, nil},
			{"declared, then made", []string{reads(s, k), has}, []string{reads(s, k), maker(s)}, nil},
			{"the maker stays",
				[]string{reads(s, k), lacks, maker(s)}, []string{reads(s, k), lacks, maker(s)}, nil},
			{"never made", []string{reads(s, k), lacks}, []string{reads(s, k), lacks}, nil},
		} {
			t.Run("secret "+s+" key "+k+" "+tt.name, func(t *testing.T) {
				broken, fixed := changesBetween(t, tt.before, tt.after)

				assert.Equal(t, tt.broken, broken)
				assert.Empty(t, fixed)
			})
		}
	}

	t.Run("the maker goes from a Secret of another hash", func(t *testing.T) {
		broken, fixed := changesBetween(t,
			[]string{reads(hashed, "${K}"), declared(hashed, "other"), maker(hashed)},
			[]string{reads(rehashed, "${K}"), declared(rehashed, "other")})

		assert.Equal(t, []string{`shop/Deployment/in -> shop/Secret/` + rehashed + ` (env): key "${K}" not in input`},
			broken)
		assert.Empty(t, fixed)
	})
	t.Run("the new hash was read before anything had it", func(t *testing.T) {
		for _, name := range []string{"${A}", "a"} {
			read, made := name+"-2456789bcd", name+"-fghkmt2456"
			broken, fixed := changesBetween(t,
				[]string{reads(read, "${K}"), declared(made, "other"), maker(made)},
				[]string{reads(read, "${K}"), declared(read, "other")})

			assert.Empty(t, broken, name)
			assert.Empty(t, fixed, name)
		}
	})
	t.Run("the maker follows the other hash", func(t *testing.T) {
		broken, fixed := changesBetween(t,
			[]string{reads(hashed, "${K}"), declared(hashed, "other"), maker(hashed)},
			[]string{reads(rehashed, "${K}"), declared(rehashed, "other"), maker(rehashed)})

		assert.Empty(t, broken)
		assert.Empty(t, fixed)
	})
}
