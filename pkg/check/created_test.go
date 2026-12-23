package check_test

import (
	"cmp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

const (
	tlsCertificate = `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec: {secretName: web-tls}
`
	tlsIngress = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec:
  tls:
    - {hosts: [web.example.com], secretName: web-tls}
`
)

var missingTLS = check.Finding{From: "shop/Ingress/web", To: "shop/Secret/web-tls", Reason: "tlsSecret"}

// externalSecret is the ExternalSecret shop/store with the spec.
func externalSecret(spec string) string {
	return "apiVersion: external-secrets.io/v1\nkind: ExternalSecret\n" +
		"metadata: {name: web-tls, namespace: shop}\nspec: " + spec + "\n"
}

func annotatedIngress(annotations string) string {
	return strings.Replace(tlsIngress, "namespace: shop}", "namespace: shop, annotations: {"+annotations+"}}", 1)
}

// gateway reads the Secret shop/web-tls through a certificateRef.
func gateway(kind, listener, ref string) string {
	return "apiVersion: gateway.networking.k8s.io/v1\nkind: " + kind + "\n" +
		"metadata: {name: web, namespace: shop, annotations: {cert-manager.io/issuer: ca}}\n" +
		"spec: {listeners: [{name: l, " + listener + ", certificateRefs: [" + ref + "]}}]}\n"
}

func TestRun_CreatedByMaker(t *testing.T) {
	const https = "protocol: HTTPS, hostname: a.example.com, tls: {mode: Terminate"
	issuer := annotatedIngress("cert-manager.io/cluster-issuer: ca")
	certificateRef := func(from string) check.Finding {
		return check.Finding{From: from, To: "shop/Secret/web-tls", Reason: "certificateRef"}
	}
	fromGateway := certificateRef("shop/Gateway/web")

	tests := []struct {
		name      string
		manifests []string
		finding   check.Finding
		why       string
	}{
		{"no maker", []string{tlsIngress}, missingTLS, ""},
		{"Certificate", []string{tlsIngress, tlsCertificate}, missingTLS, "created"},
		{"Certificate without a secretName", []string{
			tlsIngress, strings.Replace(tlsCertificate, "secretName: web-tls", `secretName: ""`, 1),
		}, missingTLS, ""},
		{"ExternalSecret by its own name", []string{tlsIngress, externalSecret("{}")}, missingTLS, "created"},
		{"ExternalSecret by its target name", []string{
			tlsIngress, externalSecret("{target: {name: web-tls}}"),
		}, missingTLS, "created"},
		{"ExternalSecret with another target name", []string{
			tlsIngress, externalSecret("{target: {name: other}}"),
		}, missingTLS, ""},
		{"ExternalSecret that merges", []string{
			tlsIngress, externalSecret("{target: {creationPolicy: Merge}}"),
		}, missingTLS, ""},
		{"ExternalSecret that creates none", []string{
			tlsIngress, externalSecret("{target: {creationPolicy: None}}"),
		}, missingTLS, ""},
		{"ExternalSecret with a manifest", []string{
			tlsIngress, externalSecret("{target: {manifest: {kind: ConfigMap, apiVersion: v1}}}"),
		}, missingTLS, ""},

		{"annotated Ingress counts once", []string{issuer}, missingTLS, "created"},
		{"annotated Ingress without hosts", []string{
			strings.Replace(issuer, "hosts: [web.example.com], ", "", 1),
		}, missingTLS, ""},

		{"Gateway", []string{gateway("Gateway", https, "{name: web-tls}")}, fromGateway, "created"},
		{"ListenerSet", []string{gateway("ListenerSet", https, "{name: web-tls}")},
			certificateRef("shop/ListenerSet/web"), "created"},
		{"Gateway with Passthrough", []string{gateway("Gateway",
			"protocol: TLS, hostname: a.example.com, tls: {mode: Passthrough", "{name: web-tls}")}, fromGateway, ""},
		{"Gateway without a hostname", []string{gateway("Gateway",
			"protocol: HTTPS, tls: {mode: Terminate", "{name: web-tls}")}, fromGateway, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), check.Options{})

			assertOutcome(t, report, tt.finding, tt.why)
		})
	}
}

// What a ref to a ConfigMap or to another namespace names is not made.
func TestRun_CreatedNotByListenerRefs(t *testing.T) {
	const https = "protocol: HTTPS, hostname: a.example.com, tls: {mode: Terminate"
	tests := []struct {
		name, ref, to string
	}{
		{"another kind", "{kind: ConfigMap, name: web-tls}", "shop/ConfigMap/web-tls"},
		{"another namespace", "{name: web-tls, namespace: certs}", "certs/Secret/web-tls"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := build(t, gateway("Gateway", https, tt.ref),
				"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: certs}\n")

			report := check.Run(g, check.Options{})

			assertOutcome(t, report,
				check.Finding{From: "shop/Gateway/web", To: tt.to, Reason: "certificateRef"}, "")
		})
	}
}

// What a maker makes is not something it needs.
func TestRun_CreatesIsNoCandidate(t *testing.T) {
	for name, opts := range map[string]check.Options{
		"files":   {},
		"cluster": {Read: unreadKind("ConfigMap"), Complete: true},
	} {
		t.Run(name, func(t *testing.T) {
			report := check.Run(build(t, tlsCertificate, externalSecret("{target: {name: db}}")), opts)

			assertFindings(t, report)
			assertSkips(t, report)
		})
	}
}

// A Secret that a cluster lacks is missing, whatever was meant to make it.
func TestRun_CreatedInACluster(t *testing.T) {
	readAll := func(schema.GroupKind) bool { return true }
	manifests := map[string][]string{
		"Certificate":       {tlsCertificate, tlsIngress},
		"annotated Ingress": {annotatedIngress("cert-manager.io/issuer: ca")},
	}
	tests := []struct {
		name string
		opts check.Options
		why  string
	}{
		{"one namespace", check.Options{Read: readAll}, ""},
		{"the whole cluster", check.Options{Read: readAll, Complete: true}, ""},
		{"Secrets not read", check.Options{Read: unreadKind("Secret")}, "unread"},
	}
	for name, input := range manifests {
		for _, tt := range tests {
			t.Run(name+" "+tt.name, func(t *testing.T) {
				report := check.Run(build(t, input...), tt.opts)

				assertOutcome(t, report, missingTLS, tt.why)
			})
		}
	}
}

func TestRun_CreatedEscapeOrder(t *testing.T) {
	optional := strings.Replace(optionalDeployment, "api-creds", "web-tls", 1)
	ignoring := strings.Replace(tlsIngress, "namespace: shop}",
		`namespace: shop, annotations: {cartographer/ignore-missing: "Secret/web-tls: made later"}}`, 1)

	tests := []struct {
		name      string
		manifests []string
		opts      check.Options
		finding   check.Finding
		why       string
	}{
		{"before assumed", []string{tlsIngress}, check.Options{AssumeExists: patterns(t, "Secret/*")}, missingTLS, "created"},
		{"before annotated", []string{ignoring}, check.Options{}, missingTLS, "created"},
		{"before baselined", []string{tlsIngress}, check.Options{Baseline: []check.Finding{missingTLS}}, missingTLS, "created"},
		{"after excluded", []string{tlsIngress}, check.Options{Excluded: only("shop/Ingress/web")}, missingTLS, "excluded"},
		{
			"after optional", []string{optional}, check.Options{},
			check.Finding{From: "shop/Deployment/api", To: "shop/Secret/web-tls", Reason: "envFrom"}, "optional",
		},
		{
			"the maker is excluded", []string{tlsIngress},
			check.Options{Excluded: only("shop/Certificate.cert-manager.io/web")}, missingTLS, "created",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append(tt.manifests, tlsCertificate)...), tt.opts)

			assertOutcome(t, report, tt.finding, tt.why)
			// The entry of a candidate is not out of date.
			assert.Zero(t, report.Stale)
		})
	}
}

// A derived graph may hold the Secret and not its maker.
func TestRun_CreatedInADerivedGraph(t *testing.T) {
	g := build(t, tlsIngress, tlsCertificate).
		Without(func(n dependency.Node) bool { return n.Kind == "Certificate" })
	require.Len(t, g.Edges, 1)

	report := check.Run(g, check.Options{})

	assertOutcome(t, report, missingTLS, "created")
}

func TestRun_CreatedInAnotherNamespace(t *testing.T) {
	g := build(t, tlsIngress, strings.Replace(tlsCertificate, "namespace: shop", "namespace: other", 1))

	report := check.Run(g, check.Options{})

	assertOutcome(t, report, missingTLS, "")
}

// The maker of a declared Secret fills in keys that its manifest does not show.
func TestRun_CreatedKeys(t *testing.T) {
	const declared = "apiVersion: v1\nkind: Secret\nmetadata: {name: cfg, namespace: shop}\ndata: {other: eA==}\n"
	pod := envPod("key: wanted")
	maker := strings.Replace(tlsCertificate, "web-tls", "cfg", 1)
	finding := missingKey("env", "Secret", "wanted")

	tests := []struct {
		name      string
		manifests []string
		opts      check.Options
		why       string
	}{
		{"no maker", []string{pod, declared}, check.Options{}, ""},
		{"a maker", []string{pod, declared, maker}, check.Options{}, "created"},
		{"before assumed", []string{pod, strings.Replace(declared, "{other: eA==}", "{}", 1), maker}, check.Options{}, "created"},
		{"in a cluster", []string{pod, declared, maker}, check.Options{Read: unreadKind("ConfigMap")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), tt.opts)

			assertOutcome(t, report, finding, tt.why)
		})
	}

	t.Run("a Secret that is only made has no known keys", func(t *testing.T) {
		report := check.Run(build(t, pod, maker), check.Options{})

		assertOutcome(t, report, check.Finding{From: finding.From, To: finding.To, Reason: "env"}, "created")
	})
}

func TestRun_CreatedOutputs(t *testing.T) {
	other := strings.ReplaceAll(tlsIngress, "web", "api")
	g := build(t, tlsCertificate, tlsIngress, other,
		strings.Replace(clusterBinding, "acme-reader", "absent", 1),
		"apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: shop}\nspec: {serviceAccountName: default}\n")

	report := check.Run(g, check.Options{})

	assert.Equal(t, "ERROR shop/Ingress/api -> shop/Secret/api-tls (tlsSecret): not in input\n"+
		"1 broken reference; 3 skipped (1 external, 1 created, 1 assumed)\n", report.Text())
	assert.Contains(t, report.JSON(), `"reason": "tlsSecret",
      "why": "created"`)
	assert.NotContains(t, report.GitHub(), "web-tls")
}

func TestRun_CreatedBuiltInNames(t *testing.T) {
	rules, err := dependency.LoadRules(strings.NewReader(`
nameReference:
  - kind: GitRepository
    fieldSpecs:
      - {kind: Kustomization, path: spec/sourceRef}
`))
	require.NoError(t, err)

	binding := func(namespace, account string) string {
		return "apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\n" +
			"metadata: {name: b, namespace: " + namespace + "}\n" +
			"subjects: [{kind: ServiceAccount, name: " + account + "}]\n"
	}
	kustomization := func(namespace, source string) string {
		return "apiVersion: kustomize.toolkit.fluxcd.io/v1\nkind: Kustomization\n" +
			"metadata: {name: k, namespace: " + namespace + "}\n" +
			"spec: {sourceRef: {kind: GitRepository, name: " + source + "}}\n"
	}
	tests := []struct {
		name     string
		manifest string
		assumed  bool
	}{
		{"the autoscaler account", binding("kube-system", "horizontal-pod-autoscaler"), true},
		{"the autoscaler account elsewhere", binding("shop", "horizontal-pod-autoscaler"), false},
		{"another account", binding("kube-system", "vertical-pod-autoscaler"), false},
		{"the Flux source", kustomization("flux-system", "flux-system"), true},
		{"the Flux source elsewhere", kustomization("apps", "flux-system"), false},
		{"another Flux source", kustomization("flux-system", "apps"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs, _, err := parser.ParseYAML([]byte(tt.manifest))
			require.NoError(t, err)

			report := check.Run(dependency.Build(objs, dependency.Options{Rules: rules}), check.Options{})

			if tt.assumed {
				assert.Empty(t, report.Findings)
				require.Len(t, report.Skipped, 1)
				assert.Equal(t, "assumed", report.Skipped[0].Why)
				return
			}
			assert.Len(t, report.Findings, 1)
			assert.Empty(t, report.Skipped)
		})
	}
}

// A refs file names a reason after its field, which may be called "creates".
// Such a link is a reference like any other.
func TestRun_CreatesAsTheNameOfARefsRule(t *testing.T) {
	rules, err := dependency.LoadRules(strings.NewReader(`
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Widget, path: spec/creates}
`))
	require.NoError(t, err)
	const widget = "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: shop}\nspec: {creates: web-tls}\n"
	objs, _, err := parser.ParseYAML([]byte(widget + "---" + tlsIngress))
	require.NoError(t, err)
	g := dependency.Build(objs, dependency.Options{Rules: rules})

	report := check.Run(g, check.Options{})

	assertFindings(t, report, missingTLS,
		check.Finding{From: "shop/Widget.example.com/w", To: "shop/Secret/web-tls", Reason: "creates"})
	assertSkips(t, report)
	for _, n := range g.Nodes {
		assert.False(t, n.Created, n.ID())
	}
}

// A maker that wrote no namespace makes nothing in another one.
func TestRun_CreatedNotInAnotherNamespaceOfAMakerWithoutOne(t *testing.T) {
	const (
		maker  = "apiVersion: cert-manager.io/v1\nkind: Certificate\nmetadata: {name: web}\nspec: {secretName: cfg}\n"
		secret = "apiVersion: v1\nkind: Secret\nmetadata: {name: cfg, namespace: a}\ndata: {other: eA==}\n"
		pod    = "apiVersion: v1\nkind: Pod\nmetadata: {name: p, namespace: a}\n" +
			"spec: {containers: [{name: c, env: [{name: V, valueFrom: {secretKeyRef: {name: cfg, key: wanted}}}]}]}\n"
	)

	report := check.Run(build(t, maker, secret, pod), check.Options{})

	assertOutcome(t, report,
		check.Finding{From: "a/Pod/p", To: "a/Secret/cfg", Reason: "env", Key: "wanted"}, "")
}

func TestRun_CreatedWithoutANamespace(t *testing.T) {
	maker := strings.Replace(tlsCertificate, ", namespace: shop", "", 1)
	reader := strings.Replace(tlsIngress, ", namespace: shop", "", 1)

	for _, namespace := range []string{"", "shop"} {
		t.Run("namespace "+namespace, func(t *testing.T) {
			g := buildWith(t, dependency.Options{DefaultNamespace: namespace}, maker, reader)

			report := check.Run(g, check.Options{})

			in := cmp.Or(namespace, "default")
			assertOutcome(t, report,
				check.Finding{From: in + "/Ingress/web", To: in + "/Secret/web-tls", Reason: "tlsSecret"}, "created")
		})
	}
}

// A rule that says the maker needs what it makes is a reference of its own: the
// maker explains it in files, and not in a cluster.
func TestRun_CreatedByTheMakerThatARefsRuleSaysNeedsIt(t *testing.T) {
	tests := []struct {
		reason, manifest string
	}{
		{"secretName", tlsCertificate},
		// The name of the link that the maker gives.
		{"creates", strings.Replace(tlsCertificate, "secretName: web-tls", "secretName: web-tls, creates: web-tls", 1)},
	}
	for _, tt := range tests {
		t.Run(tt.reason, func(t *testing.T) {
			rules, err := dependency.LoadRules(strings.NewReader("nameReference:\n  - kind: Secret\n" +
				"    fieldSpecs:\n      - {kind: Certificate, path: spec/" + tt.reason + "}\n"))
			require.NoError(t, err)
			g := buildWith(t, dependency.Options{Rules: rules}, tt.manifest)
			needed := check.Finding{From: "shop/Certificate.cert-manager.io/web", To: "shop/Secret/web-tls", Reason: tt.reason}

			assertOutcome(t, check.Run(g, check.Options{}), needed, "created")
			assertOutcome(t, check.Run(g, check.Options{Read: unreadKind("ConfigMap")}), needed, "")
		})
	}
}
