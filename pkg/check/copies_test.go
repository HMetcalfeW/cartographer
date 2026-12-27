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

const (
	openShiftVersion = "apps.openshift.io/v1"
	// legacyVersion is where OpenShift also serves a DeploymentConfig.
	legacyVersion = "v1"

	readsGone = "{containers: [{name: c, image: app:1, envFrom: [{configMapRef: {name: gone}}]}]}"
	readsNone = "{containers: [{name: c, image: app:1}]}"
)

var deploymentConfigs = []struct{ apiVersion, id string }{
	{openShiftVersion, "shop/DeploymentConfig.apps.openshift.io/web"},
	{legacyVersion, "shop/DeploymentConfig/web"},
}

// podOwner is an object of shop with the pod spec spec, in its template unless
// it is a Pod. owner is empty or one owner reference.
func podOwner(apiVersion, kind, name, owner, spec string) string {
	if kind != "Pod" {
		spec = "{template: {spec: " + spec + "}}"
	}
	return fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: %s, namespace: shop, ownerReferences: [%s]}\nspec: %s\n",
		apiVersion, kind, name, owner, spec)
}

func ownerReference(apiVersion, kind, name string) string {
	return fmt.Sprintf("{apiVersion: %s, kind: %s, name: %s, uid: u}", apiVersion, kind, name)
}

func missingMap(from, name string) check.Finding {
	return check.Finding{From: from, To: "shop/ConfigMap/" + name, Reason: "envFrom"}
}

func TestRun_CopiedReferences(t *testing.T) {
	const (
		revisionID = "shop/ReplicationController/web-1"
		optional   = "{containers: [{name: c, image: app:1, envFrom: [{configMapRef: {name: gone, optional: true}}]}]}"
		readsBoth  = "{containers: [{name: c, image: app:1, envFrom: [{configMapRef: {name: gone}}, " +
			"{configMapRef: {name: other}}]}]}"
		annotations = `annotations: {cartographer/ignore-missing: "ConfigMap/gone: known"}, `
	)

	for _, dc := range deploymentConfigs {
		config := podOwner(dc.apiVersion, "DeploymentConfig", "web", "", readsGone)
		owned := ownerReference(openShiftVersion, "DeploymentConfig", "web")
		revision := podOwner("v1", "ReplicationController", "web-1", owned, readsGone)
		pod := podOwner("v1", "Pod", "web-1-x", ownerReference("v1", "ReplicationController", "web-1"), readsGone)
		fromConfig, fromRevision := missingMap(dc.id, "gone"), missingMap(revisionID, "gone")
		skip := func(why string, f check.Finding) check.Skip { return check.Skip{Finding: f, Why: why} }

		tests := []struct {
			name      string
			manifests []string
			opts      check.Options
			findings  []check.Finding
			skips     []check.Skip
		}{
			{name: "a ReplicationController and its Pod", manifests: []string{config, revision, pod},
				findings: []check.Finding{fromConfig}},
			{name: "an owner written in the group of the object", manifests: []string{config,
				podOwner("v1", "ReplicationController", "web-1", ownerReference(dc.apiVersion, "DeploymentConfig", "web"),
					readsGone)},
				findings: []check.Finding{fromConfig}},
			{name: "nothing owns the ReplicationController",
				manifests: []string{config, podOwner("v1", "ReplicationController", "web-1", "", readsGone)},
				findings:  []check.Finding{fromConfig, fromRevision}},
			{name: "the owner is not in the input", manifests: []string{revision},
				findings: []check.Finding{fromRevision}},
			{name: "a reference of the ReplicationController alone",
				manifests: []string{config, podOwner("v1", "ReplicationController", "web-1", owned, readsBoth)},
				findings:  []check.Finding{fromConfig, missingMap(revisionID, "other")}},
			{name: "optional for the DeploymentConfig only",
				manifests: []string{podOwner(dc.apiVersion, "DeploymentConfig", "web", "", optional), revision},
				findings:  []check.Finding{fromRevision},
				skips:     []check.Skip{skip("optional", fromConfig)}},
			{name: "optional for both",
				manifests: []string{podOwner(dc.apiVersion, "DeploymentConfig", "web", "", optional),
					podOwner("v1", "ReplicationController", "web-1", owned, optional)},
				skips: []check.Skip{skip("optional", fromConfig), skip("optional", fromRevision)}},
			{name: "an annotated DeploymentConfig",
				manifests: []string{replaceOnce(t, config, "namespace: shop, ", "namespace: shop, "+annotations), revision},
				skips:     []check.Skip{skip("annotated", fromConfig)}},
			{name: "a baselined DeploymentConfig", manifests: []string{config, revision},
				opts:  check.Options{Baseline: []check.Finding{fromConfig}},
				skips: []check.Skip{skip("baselined", fromConfig)}},
			{name: "both baselined", manifests: []string{config, revision},
				opts:  check.Options{Baseline: []check.Finding{fromConfig, fromRevision}},
				skips: []check.Skip{skip("baselined", fromConfig), skip("baselined", fromRevision)}},
			{name: "an excluded DeploymentConfig", manifests: []string{config, revision, pod},
				opts:     check.Options{Excluded: only(dc.id)},
				findings: []check.Finding{fromRevision},
				skips:    []check.Skip{skip("excluded", fromConfig)}},
			{name: "an excluded ReplicationController", manifests: []string{config, revision, pod},
				opts:     check.Options{Excluded: only(revisionID)},
				findings: []check.Finding{fromConfig},
				skips:    []check.Skip{skip("excluded", fromRevision)}},
		}
		for _, tt := range tests {
			t.Run(dc.apiVersion+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, tt.manifests...), tt.opts)

				assert.ElementsMatch(t, tt.findings, report.Findings)
				assert.ElementsMatch(t, tt.skips, report.Skipped)
				assert.Zero(t, report.Stale)
			})
		}
	}

	t.Run("a Deployment and its ReplicaSet", func(t *testing.T) {
		report := check.Run(build(t, podOwner("apps/v1", "Deployment", "web", "", readsGone),
			podOwner("apps/v1", "ReplicaSet", "web-1", ownerReference("apps/v1", "Deployment", "web"), readsGone)),
			check.Options{})

		assertFindings(t, report, missingMap("shop/Deployment/web", "gone"))
		assertSkips(t, report)
	})
}

func TestRun_CopiedParts(t *testing.T) {
	const (
		keyed = "{containers: [{name: c, image: app:1, env: [{name: A, " +
			"valueFrom: {configMapKeyRef: {name: cfg, key: a}}}]}]}"
		probed = "{containers: [{name: c, image: app:1, ports: [{name: http, containerPort: 80}], " +
			"readinessProbe: {httpGet: {port: typo}}}]}"
		unnamed      = "{containers: [{name: c, image: app:1, readinessProbe: {httpGet: {port: http}}}]}"
		cfg          = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cfg, namespace: shop}\ndata: {b: x}\n"
		revision, id = "web-1", "shop/ReplicationController/web-1"
	)
	probe := func(from, port string) check.Finding {
		return check.Finding{From: from, To: from, Reason: "readinessProbe", Port: port}
	}
	key := func(from string) check.Finding {
		return check.Finding{From: from, To: "shop/ConfigMap/cfg", Reason: "env", Key: "a"}
	}

	for _, dc := range deploymentConfigs {
		owned := ownerReference(openShiftVersion, "DeploymentConfig", "web")
		pair := func(spec string) []string {
			return []string{podOwner(dc.apiVersion, "DeploymentConfig", "web", "", spec),
				podOwner("v1", "ReplicationController", revision, owned, spec)}
		}

		for _, tt := range []struct {
			name      string
			manifests []string
			findings  []check.Finding
		}{
			{"a missing key", append(pair(keyed), cfg), []check.Finding{key(dc.id)}},
			{"a missing key that nothing copies",
				[]string{podOwner(dc.apiVersion, "DeploymentConfig", "web", "", readsNone),
					podOwner("v1", "ReplicationController", revision, owned, keyed), cfg},
				[]check.Finding{key(id)}},
			{"a port that a probe names", pair(probed), []check.Finding{probe(dc.id, "typo")}},
			// The operator may add ports to a container of a DeploymentConfig that
			// has none, so only the built-in kind is reported.
			{"a probe of a container without ports", pair(unnamed), []check.Finding{probe(id, "http")}},
		} {
			t.Run(dc.apiVersion+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, tt.manifests...), check.Options{})

				assert.Equal(t, tt.findings, report.Findings)
			})
		}

		t.Run(dc.apiVersion+" a targetPort of containers without ports", func(t *testing.T) {
			labelled := replaceOnce(t, podOwner(dc.apiVersion, "DeploymentConfig", "web", "", readsNone),
				"{template: {", "{template: {metadata: {labels: {app: web}}, ")
			service := "apiVersion: v1\nkind: Service\nmetadata: {name: web, namespace: shop}\n" +
				"spec: {selector: {app: web}, ports: [{port: 80, targetPort: http}]}\n"

			assertFindings(t, check.Run(build(t, labelled, service), check.Options{}))
		})
	}
}

// replaceOnce is strings.Replace of a text that manifest must hold.
func replaceOnce(t *testing.T, manifest, old, new string) string {
	t.Helper()
	require.Contains(t, manifest, old)
	return strings.Replace(manifest, old, new, 1)
}

// Changes compares what each side reports, and a side lists only one of the two
// that a DeploymentConfig and its ReplicationController share.
func TestChanges_CopiedReferences(t *testing.T) {
	config := func(spec string) string { return podOwner(openShiftVersion, "DeploymentConfig", "web", "", spec) }
	revision := func(spec string) string {
		return podOwner("v1", "ReplicationController", "web-1",
			ownerReference(openShiftVersion, "DeploymentConfig", "web"), spec)
	}
	const (
		sentence     = "shop/DeploymentConfig.apps.openshift.io/web -> shop/ConfigMap/gone (envFrom): not in input"
		ownsSentence = "shop/ReplicationController/web-1 -> shop/ConfigMap/gone (envFrom): not in input"
	)

	for _, tt := range []struct {
		name          string
		before, after []string
		broken, fixed []string
	}{
		{name: "both break", before: []string{config(readsNone)},
			after: []string{config(readsGone), revision(readsGone)}, broken: []string{sentence}},
		{name: "both are fixed", before: []string{config(readsGone), revision(readsGone)},
			after: []string{config(readsNone)}, fixed: []string{sentence}},
		{name: "the DeploymentConfig gains it", before: []string{config(readsNone), revision(readsGone)},
			after: []string{config(readsGone), revision(readsGone)}, broken: []string{sentence}},
		{name: "the DeploymentConfig drops it", before: []string{config(readsGone), revision(readsGone)},
			after: []string{config(readsNone), revision(readsGone)}, fixed: []string{sentence}},
		{name: "only the ReplicationController breaks", before: []string{config(readsNone), revision(readsNone)},
			after: []string{config(readsNone), revision(readsGone)}, broken: []string{ownsSentence}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			after := build(t, tt.after...)

			broken, fixed := check.Changes(check.Run(build(t, tt.before...), check.Options{}),
				check.Run(after, check.Options{}), check.Run(after, check.Options{Complete: true}), dependency.Diff{})

			assert.Equal(t, tt.broken, references(broken))
			assert.Equal(t, tt.fixed, references(fixed))
		})
	}
}

// selectedPair is a DeploymentConfig and its ReplicationController with the pod
// spec spec, both of which the selector app=web selects.
func selectedPair(t *testing.T, apiVersion, spec string) []string {
	t.Helper()
	owned := ownerReference(openShiftVersion, "DeploymentConfig", "web")
	labelled := func(manifest string) string {
		return replaceOnce(t, manifest, "{template: {", "{template: {metadata: {labels: {app: web}}, ")
	}
	return []string{
		labelled(podOwner(apiVersion, "DeploymentConfig", "web", "", spec)),
		labelled(podOwner("v1", "ReplicationController", "web-1", owned, spec)),
	}
}

// dnsService asks what the selector app=web selects for the port dns under
// protocol.
func dnsService(protocol string) string {
	return portService("{selector: {app: web}, ports: [{port: 53, protocol: " + protocol + ", targetPort: dns}]}")
}

const onTCPOnly = "{containers: [{name: c, image: app:1, ports: [{containerPort: 53, name: dns}]}]}"

// A port that the containers have under another protocol, or lack, is changed at
// the DeploymentConfig, and the operator may add one where none is declared.
func TestRun_CopiedSelectedPorts(t *testing.T) {
	for _, dc := range deploymentConfigs {
		monitored := func(id, port string) check.Finding { return monitorFinding("PodMonitor", id, port) }

		for _, tt := range []struct {
			name     string
			spec     string
			asker    string
			findings []check.Finding
		}{
			{"UDP asked of a TCP port", onTCPOnly, dnsService("UDP"), []check.Finding{
				{From: "shop/Service/web", To: dc.id, Reason: "selector", Port: "dns", Protocol: "UDP"}}},
			{"TCP asked of a TCP port", onTCPOnly, dnsService("TCP"), nil},
			{"UDP asked of containers without ports", readsNone, dnsService("UDP"), nil},
			{"a PodMonitor of another name", listening("http"), podMonitor("metrics"),
				[]check.Finding{monitored(dc.id, "metrics")}},
			{"a PodMonitor of containers without ports", readsNone, podMonitor("metrics"), nil},
		} {
			t.Run(dc.apiVersion+" "+tt.name, func(t *testing.T) {
				manifests := append(selectedPair(t, dc.apiVersion, tt.spec), tt.asker)

				report := check.Run(build(t, manifests...), check.Options{})

				assertFindings(t, report, tt.findings...)
				assertSkips(t, report)
			})
		}
	}
}

// A copy is compared as what is reported is: by its protocol, its port and its
// whole object.
func TestChanges_CopiedParts(t *testing.T) {
	const (
		configID   = "shop/DeploymentConfig.apps.openshift.io/web"
		revisionID = "shop/ReplicationController/web-1"
		udp        = "shop/Service/web -> " + configID + " (selector): UDP port dns not in input"
		probed     = "{containers: [{name: c, image: app:1, ports: [{name: http, containerPort: 80}], " +
			"readinessProbe: {httpGet: {port: typo}}}]}"
		keyed = "{containers: [{name: c, image: app:1, env: [{name: A, " +
			"valueFrom: {configMapKeyRef: {name: cfg, key: a}}}]}]}"
		cfg = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cfg, namespace: shop}\ndata: {b: x}\n"
	)
	config := func(spec string) string { return podOwner(openShiftVersion, "DeploymentConfig", "web", "", spec) }
	revision := func(spec string) string {
		return podOwner("v1", "ReplicationController", "web-1",
			ownerReference(openShiftVersion, "DeploymentConfig", "web"), spec)
	}
	selected := func(protocol string) []string {
		return append(selectedPair(t, openShiftVersion, onTCPOnly), dnsService(protocol))
	}

	for _, tt := range []struct {
		name          string
		before, after []string
		broken, fixed []string
	}{
		{name: "a protocol breaks once", before: selected("TCP"), after: selected("UDP"), broken: []string{udp}},
		{name: "a protocol is fixed once", before: selected("UDP"), after: selected("TCP"), fixed: []string{udp}},
		{name: "a protocol stays broken", before: selected("UDP"), after: selected("UDP")},
		{name: "a copy of a probe stays", before: []string{config(probed), revision(probed)},
			after: []string{config(readsNone), revision(probed)},
			fixed: []string{configID + ` (readinessProbe): port "typo" not in its container`}},
		{name: "a probe that nothing copied breaks", before: []string{config(readsNone), revision(readsNone)},
			after:  []string{config(readsNone), revision(probed)},
			broken: []string{revisionID + ` (readinessProbe): port "typo" not in its container`}},
		{name: "a key of an object that the copy lacked", before: []string{config(keyed), revision(keyed)},
			after: []string{config(readsNone), revision(keyed), cfg},
			fixed: []string{configID + " -> shop/ConfigMap/cfg (env): not in input"}},
		{name: "a key that nothing lacked", before: []string{config(readsNone), revision(readsNone)},
			after:  []string{config(readsNone), revision(keyed), cfg},
			broken: []string{revisionID + ` -> shop/ConfigMap/cfg (env): key "a" not in input`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := build(t, tt.before...), build(t, tt.after...)

			broken, fixed := check.Changes(check.Run(before, check.Options{}), check.Run(after, check.Options{}),
				check.Run(after, check.Options{Complete: true}), dependency.Compare(before, after))

			assert.Equal(t, tt.broken, references(broken))
			assert.Equal(t, tt.fixed, references(fixed))
		})
	}
}
