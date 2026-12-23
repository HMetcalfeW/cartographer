package cmd

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	createdMissing = "default/Ingress/web -> default/Secret/web-tls (tlsSecret)"
)

func TestCheckCommand_Created(t *testing.T) {
	annotated := strings.Replace(createdReader, "{name: web}",
		"{name: web, annotations: {cert-manager.io/cluster-issuer: ca}}", 1)
	skipped := wantReport{
		skipped: []string{createdMissing + " created"},
		summary: "0 broken references; 1 skipped (1 created)",
	}
	broken := wantReport{found: []string{createdMissing}, summary: "1 broken reference", line: 2}

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  wantReport
	}{
		{name: "a Certificate makes it", stdin: createdYAML, want: skipped},
		{name: "an annotated Ingress counts once", stdin: annotated, want: skipped},
		{name: "the maker excluded", stdin: createdYAML, args: []string{"--exclude", "Certificate"}, want: skipped},
		{name: "no maker", stdin: createdReader, want: broken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCheck(t, tt.stdin, tt.want, tt.args...)
		})
	}

	t.Run("no line for GitHub", func(t *testing.T) {
		code, stdout, stderr := run(t, createdYAML, "check", "-o", "github")

		assert.Equal(t, exitOK, code, stderr)
		assert.NotContains(t, stdout, "::error")
		assert.Contains(t, stdout, "1 skipped (1 created)")
	})
}

// The skip is about files: what a cluster lacks is missing, whatever was meant
// to make it.
func TestCheckCommand_Created_Cluster(t *testing.T) {
	ingress := `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress",` +
		`"metadata":{"name":"web","namespace":"default",` +
		`"annotations":{"cert-manager.io/cluster-issuer":"ca"}},` +
		`"spec":{"tls":[{"hosts":["web.example.com"],"secretName":"web-tls"}]}}`
	want := wantReport{found: []string{createdMissing}, summary: "1 broken reference"}

	for name, args := range map[string][]string{
		"one namespace":  {"--namespace", "default"},
		"all namespaces": {"-A"},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			serveLists(t, map[string]string{"ingresses": ingress})

			code, stdout, stderr := call("", append([]string{"check", "--cluster"}, args...)...)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, want.text(), stdout)
		})
	}
}

// A rule of --refs on the field that a maker makes from is a reference of its
// own, which the maker explains in files and not in a cluster.
func TestCheckCommand_Created_RefsRule(t *testing.T) {
	const needs = "shop/Certificate.cert-manager.io/web -> shop/Secret/web-tls (secretName)"

	t.Run("files", func(t *testing.T) {
		manifest := strings.Replace(createdCertificate, "{name: web}", "{name: web, namespace: shop}", 1)

		code, stdout, stderr := run(t, manifest, "check", "--refs", writeTestInput(t, createdSecretNameRule))

		assert.Equal(t, exitOK, code, stderr)
		assert.Equal(t, "0 broken references; 1 skipped (1 created)\n", stdout)
	})

	t.Run("cluster", func(t *testing.T) {
		isolate(t)
		rules := writeTestInput(t, createdSecretNameRule)
		serveCustom(t, map[string]string{
			"certificates": `{"apiVersion":"cert-manager.io/v1","kind":"Certificate",` +
				`"metadata":{"name":"web","namespace":"shop"},"spec":{"secretName":"web-tls"}}`,
		}, map[string]http.HandlerFunc{"/apis": groupListOf("cert-manager.io", certificatesResource)})
		want := wantReport{found: []string{needs}, summary: "1 broken reference"}

		code, stdout, stderr := call("", "check", "--cluster", "-n", "shop", "--refs", rules)

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, want.text(), stdout)
	})
}
