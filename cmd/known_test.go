package cmd

import (
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	knownCertificate = `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec: {secretName: web-tls, issuerRef: {name: letsencrypt, kind: ClusterIssuer}}
`
	knownClusterIssuer = `
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata: {name: letsencrypt}
`
	knownFrom   = "shop/Certificate.cert-manager.io/web"
	knownIssuer = "ClusterIssuer.cert-manager.io/letsencrypt"
)

// Each format shows the link of issuerRef, and none shows one to an issuer of
// another kind.
func TestAnalyzeCommand_Known_IssuerRefEveryFormat(t *testing.T) {
	// Without secretName, so that issuerRef is the only link there can be.
	certificate := strings.Replace(knownCertificate, "secretName: web-tls, ", "", 1)
	require.NotEqual(t, knownCertificate, certificate)
	linked := certificate + "---" + knownClusterIssuer
	unknown := strings.Replace(linked, "kind: ClusterIssuer}}", "kind: AWSPCAClusterIssuer}}", 1)
	require.NotEqual(t, linked, unknown)

	t.Run("tree", func(t *testing.T) {
		for manifest, want := range map[string]bool{linked: true, unknown: false} {
			code, stdout, stderr := run(t, manifest, "analyze")

			require.Equal(t, 0, code, stderr)
			link := regexp.MustCompile(`cert-manager\.io/web\n.*ClusterIssuer\.cert-manager\.io/letsencrypt +issuerRef\n`)
			assert.Equal(t, want, link.MatchString(stdout), stdout)
		}
	})

	t.Run("dot", func(t *testing.T) {
		const link = `"` + knownFrom + `" -> "` + knownIssuer + `" [tooltip="issuerRef"];`

		assert.Contains(t, string(analyze(t, linked, "dot", false)), link)
		assert.NotContains(t, string(analyze(t, unknown, "dot", false)), "issuerRef")
	})

	t.Run("mermaid", func(t *testing.T) {
		output := string(analyze(t, linked, "mermaid", false))

		id := func(name string) string {
			found := regexp.MustCompile(`(n\d+)\["[^"]*<br/>` + name + `"\]`).FindStringSubmatch(output)
			require.NotNil(t, found, output)
			return found[1]
		}
		assert.Contains(t, output, "    "+id("web")+" --> "+id("letsencrypt")+"\n")
		assert.NotContains(t, string(analyze(t, unknown, "mermaid", false)), "-->")
	})

	t.Run("json", func(t *testing.T) {
		declared, links := decodeGraph(t, analyze(t, linked, "json", false))

		assert.Equal(t, []string{knownFrom + " -issuerRef-> " + knownIssuer}, links)
		assert.True(t, declared[knownIssuer])

		_, links = decodeGraph(t, analyze(t, unknown, "json", false))
		assert.Empty(t, links)
	})

	t.Run("svg", func(t *testing.T) {
		const edge = "<title>" + knownFrom + "->" + knownIssuer + "</title>"

		assert.Contains(t, html.UnescapeString(string(analyze(t, linked, "svg", false))), edge)
		assert.NotContains(t, html.UnescapeString(string(analyze(t, unknown, "svg", false))), edge)
	})

	// A PNG has no text, so the picture with the link only has to differ.
	t.Run("png", func(t *testing.T) {
		assert.NotEqual(t, analyze(t, unknown, "png", false), analyze(t, linked, "png", false))
	})
}

func TestCheckCommand_Known(t *testing.T) {
	const (
		otherIssuer = "\napiVersion: cert-manager.io/v1\nkind: ClusterIssuer\nmetadata: {name: selfsigned}\n"
		external    = `
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata: {name: db, namespace: shop}
spec: {secretStoreRef: {name: vault, kind: KIND}}
`
		clusterStore = "\napiVersion: external-secrets.io/v1\nkind: ClusterSecretStore\nmetadata: {name: vault}\n"
		// The ConfigMap says that the input describes the ExternalSecret's
		// namespace.
		storeElsewhere = `
apiVersion: external-secrets.io/v1
kind: SecretStore
metadata: {name: vault, namespace: ops}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: shop}
`
		kustomization = `
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: apps, namespace: shop}
spec: {postBuild: {substituteFrom: [{kind: ConfigMap, name: vars, optional: true}]}}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: c, namespace: shop}
`
	)
	store := func(kind string) string { return strings.Replace(external, "KIND", kind, 1) }
	toStore := func(to string) reportEntry {
		return reportEntry{From: "shop/ExternalSecret.external-secrets.io/db", To: to, Reason: "secretStoreRef"}
	}
	skipped := func(entry reportEntry, why string) reportEntry {
		entry.Why = why
		return entry
	}
	toIssuer := reportEntry{From: knownFrom, To: knownIssuer, Reason: "issuerRef"}
	tests := []struct {
		name     string
		manifest string
		findings []reportEntry
		skipped  []reportEntry
	}{
		{name: "the issuer is there", manifest: knownCertificate + "---" + knownClusterIssuer},
		{
			name: "no ClusterIssuer is declared", manifest: knownCertificate,
			skipped: []reportEntry{skipped(toIssuer, "external")},
		},
		{
			name: "a typo among declared ClusterIssuers", manifest: knownCertificate + "---" + otherIssuer,
			findings: []reportEntry{toIssuer},
		},
		{name: "a ClusterSecretStore without namespace", manifest: store("ClusterSecretStore") + "---" + clusterStore},
		{
			name: "a SecretStore in another namespace", manifest: store("SecretStore") + "---" + storeElsewhere,
			findings: []reportEntry{toStore("shop/SecretStore.external-secrets.io/vault")},
		},
		{
			name: "an optional substituteFrom", manifest: kustomization,
			skipped: []reportEntry{{From: "shop/Kustomization.kustomize.toolkit.fluxcd.io/apps",
				To: "shop/ConfigMap/vars", Reason: "substituteFrom", Why: "optional"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantCode := 0
			if len(tt.findings) > 0 {
				wantCode = exitFound
			}

			code, text, stderr := run(t, tt.manifest, "check")

			assert.Equal(t, wantCode, code, stderr)
			for _, f := range tt.findings {
				assert.Contains(t, text, "ERROR "+f.From+" -> "+f.To+" ("+f.Reason+"): not in input\n")
			}

			code, stdout, stderr := run(t, tt.manifest, "check", "-o", "json")

			assert.Equal(t, wantCode, code, stderr)
			var got report
			require.NoError(t, json.Unmarshal([]byte(stdout), &got))
			assert.ElementsMatch(t, tt.findings, got.Findings)
			assert.ElementsMatch(t, tt.skipped, got.Skipped)
		})
	}
}

// The usual way to make a CA of its own: a self-signed Issuer, a Certificate
// from it and an Issuer that signs with the Secret of that Certificate.
func TestCheckCommand_Known_SelfSignedCA(t *testing.T) {
	const manifest = `apiVersion: cert-manager.io/v1
kind: Issuer
metadata: {name: selfsigned, namespace: shop}
spec: {selfSigned: {}}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: root, namespace: shop}
spec: {isCA: true, secretName: root-secret, issuerRef: {name: selfsigned}}
---
apiVersion: cert-manager.io/v1
kind: Issuer
metadata: {name: ca, namespace: shop}
spec: {ca: {secretName: root-secret}}
`
	const from = "shop/Issuer.cert-manager.io/ca -> shop/Secret/"
	mistyped := strings.Replace(manifest, "ca: {secretName: root-secret}", "ca: {secretName: other-secret}", 1)
	require.NotEqual(t, manifest, mistyped)

	for name, tt := range map[string]struct {
		manifest string
		want     wantReport
	}{
		"the Certificate makes the Secret": {manifest: manifest, want: wantReport{
			skipped: []string{from + "root-secret (secretName) created"},
			summary: "0 broken references; 1 skipped (1 created)",
		}},
		"another name in the CA": {manifest: mistyped, want: wantReport{
			found:   []string{from + "other-secret (secretName)"},
			summary: "1 broken reference",
			line:    11,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			assertCheck(t, tt.manifest, tt.want)
		})
	}
}

// The rule of a --refs file corrects the known one, and an equal rule adds
// nothing.
func TestCheckCommand_Known_RefsFile(t *testing.T) {
	const own = "\napiVersion: example.com/v1\nkind: Vault\nmetadata: {name: other}\n"
	certificate := strings.Replace(knownCertificate, ", kind: ClusterIssuer", "", 1)
	// The other Issuer says that the namespace is one that the input describes.
	manifest := certificate + "---" + own + "---\napiVersion: cert-manager.io/v1\nkind: Issuer\n" +
		"metadata: {name: other, namespace: shop}\n"
	rule := func(kind string) string {
		return writeRefs(t, "nameReference:\n- {kind: "+kind+", group: cert-manager.io, "+
			"fieldSpecs: [{kind: Certificate, group: cert-manager.io, path: spec/issuerRef/name}]}\n")
	}
	const missing = "ERROR " + knownFrom + " -> shop/"

	for name, tt := range map[string]struct {
		args []string
		to   string
	}{
		"without a file":        {to: "Issuer.cert-manager.io/letsencrypt"},
		"with the same rule":    {args: []string{"--refs", rule("Issuer")}, to: "Issuer.cert-manager.io/letsencrypt"},
		"with a correcting one": {args: []string{"--refs", rule("Vault")}, to: "Vault.cert-manager.io/letsencrypt"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := run(t, manifest, append([]string{"check"}, tt.args...)...)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, missing+tt.to+" (issuerRef): not in input\n  at stdin:2\n1 broken reference\n", stdout)
		})
	}
}

func TestWhyCommand_Known(t *testing.T) {
	code, stdout, stderr := run(t, knownCertificate+"---"+knownClusterIssuer, "why", "ClusterIssuer/letsencrypt")

	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "└─ Certificate.cert-manager.io/web         issuerRef\n")
}

func TestDiffCommand_Known(t *testing.T) {
	before := writeTestInput(t, knownCertificate)
	after := writeTestInput(t, strings.Replace(knownCertificate, "name: letsencrypt", "name: staging", 1))

	out := assertDiff(t, exitFound, "", before, after)

	assert.Contains(t, out, "+ link "+knownFrom+" -> ClusterIssuer.cert-manager.io/staging (issuerRef)\n")
	assert.Contains(t, out, "- link "+knownFrom+" -> "+knownIssuer+" (issuerRef)\n")
}

// Known rules make --cluster read no kind and print no notice.
func TestClusterRead_Known(t *testing.T) {
	const certificate = `{"apiVersion":"cert-manager.io/v1","kind":"Certificate",` +
		`"metadata":{"name":"web","namespace":"shop"},"spec":{"issuerRef":{"name":"internal"}}}`
	serve := func(t *testing.T) func() []string {
		t.Helper()
		isolate(t)
		items := map[string]string{
			"certificates": certificate,
			"configmaps":   `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"c","namespace":"shop"}}`,
		}
		return serveCustom(t, items, map[string]http.HandlerFunc{
			"/apis": answer(http.StatusOK, `{"kind":"APIGroupDiscoveryList","items":[`+
				discoveryGroupOf("cert-manager.io", "certificates", "Certificate", "Namespaced")+`,`+
				discoveryGroupOf("cert-manager.io", "issuers", "Issuer", "Namespaced")+`]}`),
		})
	}

	for _, command := range []string{"analyze", "check"} {
		t.Run(command+" without --refs", func(t *testing.T) {
			asked := serve(t)

			code, stdout, stderr := call("", command, "--cluster", "-A")

			require.Equal(t, 0, code, stderr)
			assert.NotContains(t, stderr, "--refs")
			assert.NotContains(t, stdout, "Certificate")
			assert.NotContains(t, asked(), "/apis")
			assert.NotContains(t, strings.Join(asked(), "\n"), "cert-manager.io")
		})
	}

	// A file that has Certificates read for a field of its own: the known rule
	// applies to them, and the Issuers that no file names stay unread.
	t.Run("a kind that the file names is read", func(t *testing.T) {
		asked := serve(t)
		refs := writeRefs(t, "nameReference:\n- {kind: ConfigMap, fieldSpecs: "+
			"[{kind: Certificate, group: cert-manager.io, path: spec/x}]}\n")

		code, stdout, stderr := call("", "check", "--cluster", "-A", "--refs", refs)

		assert.Equal(t, 0, code, stderr)
		assert.Empty(t, stderr)
		assert.Equal(t, "0 broken references; 1 skipped (1 unread)\n", stdout)
		assert.NotContains(t, strings.Join(asked(), "\n"), "issuers")
	})
}
