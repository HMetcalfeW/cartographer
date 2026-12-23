package cmd

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	createdCertificate = `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web}
spec: {secretName: web-tls}
`
	createdReader = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  tls:
    - {hosts: [web.example.com], secretName: web-tls}
`
	createdYAML = createdCertificate + "---" + createdReader

	// createdSecretNameRule says that a Certificate needs the Secret it makes.
	createdSecretNameRule = `
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Certificate, group: cert-manager.io, path: spec/secretName}
`

	certificateCreates = "default/Certificate.cert-manager.io/web -> default/Secret/web-tls (creates)"
)

func TestAnalyzeCommand_Creates_TreeStdout(t *testing.T) {
	code, stdout, stderr := run(t, createdYAML, "analyze")

	require.Equal(t, 0, code, stderr)
	assert.Regexp(t, `Certificate\.cert-manager\.io/web\n└─ Secret/web-tls \(created\) +creates\n`, stdout)
	assert.Contains(t, stdout, "Secret/web-tls (created) (*)")
	assert.NotContains(t, stdout, "not in input")
}

func TestAnalyzeCommand_Creates_DOT(t *testing.T) {
	output := string(analyze(t, createdYAML, "dot", false))

	assert.Contains(t, output,
		`"default/Certificate.cert-manager.io/web" -> "default/Secret/web-tls" [tooltip="creates"];`)
	assert.Regexp(t, `"default/Secret/web-tls" \[label=[^\n]*style="rounded,dashed"`, output)
}

// The flowchart labels no link, so the arrow is all there is of one.
func TestAnalyzeCommand_Creates_Mermaid(t *testing.T) {
	output := string(analyze(t, createdCertificate, "mermaid", false))

	assert.Contains(t, output, "n1 --> n2\n")
	assert.Contains(t, output, `n2["Secret<br/>web-tls"]`)
	assert.Contains(t, output, "class n2 missing\n")
}

func TestAnalyzeCommand_Creates_JSON(t *testing.T) {
	output := analyze(t, createdCertificate, "json", false)

	var doc dependency.JSONGraph
	require.NoError(t, json.Unmarshal(output, &doc))
	assert.Equal(t, []dependency.JSONEdge{{
		From: "default/Certificate.cert-manager.io/web", To: "default/Secret/web-tls", Reason: "creates",
	}}, doc.Edges)
	require.Len(t, doc.Nodes, 2)
	assert.False(t, doc.Nodes[1].Declared)
	assert.NotContains(t, string(output), `"created"`)
}

func TestAnalyzeCommand_Creates_SVG(t *testing.T) {
	output := string(analyze(t, createdCertificate, "svg", false))

	assert.Contains(t, output, `xlink:title="creates"`)
	assert.Contains(t, output, "stroke-dasharray")
}

// A PNG has no text. Without its link the Certificate is not drawn, so the
// image shows whether the link is there.
func TestAnalyzeCommand_Creates_PNG(t *testing.T) {
	const other = "---\napiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec: {serviceAccountName: sa}\n"
	empty := "apiVersion: cert-manager.io/v1\nkind: Certificate\nmetadata: {name: web}\nspec: {secretName: \"\"}\n"

	with := analyze(t, createdCertificate+other, "png", false)
	without := analyze(t, empty+other, "png", false)

	assert.NotEqual(t, without, with)
}

func TestAnalyzeCommand_Created_DerivedGraphs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		code int
	}{
		{name: "focus on the reader", args: []string{"analyze", "--focus", "Ingress/web"}},
		{name: "the maker excluded", args: []string{"analyze", "--exclude", "Certificate"}},
		{name: "why with a path", args: []string{"why", "Secret/web-tls", "Ingress/web"}},
		{name: "why with the maker excluded", args: []string{"why", "Secret/web-tls", "--exclude", "Certificate"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, createdYAML, tt.args...)

			require.Equal(t, 0, code, stderr)
			assert.Contains(t, stdout, "Secret/web-tls (created)")
			assert.NotContains(t, stdout, "not in input")
			assert.NotContains(t, stdout, "Certificate")
		})
	}

	t.Run("a Secret with no maker", func(t *testing.T) {
		code, stdout, stderr := run(t, createdReader, "analyze", "--focus", "Ingress/web")

		require.Equal(t, 0, code, stderr)
		assert.Contains(t, stdout, "Secret/web-tls (not in input)")
		assert.NotContains(t, stdout, "(created)")
	})
}

func TestAnalyzeCommand_Creates_Why(t *testing.T) {
	code, stdout, stderr := run(t, createdYAML, "why", "Secret/web-tls")

	require.Equal(t, 0, code, stderr)
	assert.Regexp(t, `^Secret/web-tls \(created\)\n├─ Certificate\.cert-manager\.io/web +creates\n`, stdout)
}

func TestAnalyzeCommand_Creates_AnnotatedIngressHasBothReasons(t *testing.T) {
	annotated := `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, annotations: {cert-manager.io/cluster-issuer: ca}}
spec:
  tls:
    - {hosts: [web.example.com], secretName: web-tls}
`

	code, stdout, stderr := run(t, annotated, "analyze")

	require.Equal(t, 0, code, stderr)
	assert.Regexp(t, `Secret/web-tls \(created\) +creates, tlsSecret\n`, stdout)
}

func TestAnalyzeCommand_Creates_RefsRuleAddsItsReason(t *testing.T) {
	rules := writeTestInput(t, createdSecretNameRule)

	code, stdout, stderr := run(t, createdYAML, "analyze", "--refs", rules)

	require.Equal(t, 0, code, stderr)
	assert.Regexp(t,
		`Certificate\.cert-manager\.io/web\n└─ Secret/web-tls \(created\) +creates, secretName\n`, stdout)
}

// A new maker is a resource and a link like any other.
func TestAnalyzeCommand_Creates_Diff(t *testing.T) {
	before, after := writeTestInput(t, createdReader), writeTestInput(t, createdYAML)

	t.Run("text", func(t *testing.T) {
		code, stdout, stderr := run(t, "", "diff", before, after)

		require.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, "+ resource default/Certificate.cert-manager.io/web\n")
		assert.Contains(t, stdout, "+ link "+certificateCreates+"\n")
	})

	t.Run("markdown", func(t *testing.T) {
		code, stdout, stderr := run(t, "", "diff", before, after, "-o", "markdown")

		require.Equal(t, exitFound, code, stderr)
		assert.Contains(t, stdout, `--> |"creates"|`)
	})
}

// A cluster was read, so what it does not hold is absent and not to come.
func TestAnalyzeCommand_Creates_AbsentFromACluster(t *testing.T) {
	const (
		certificate = `{"apiVersion":"cert-manager.io/v1","kind":"Certificate",` +
			`"metadata":{"name":"web","namespace":"shop"},"spec":{"secretName":"web-tls"}}`
		ingress = `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress",` +
			`"metadata":{"name":"web","namespace":"shop","annotations":{"cert-manager.io/issuer":"ca"}},` +
			`"spec":{"tls":[{"hosts":["web.example.com"],"secretName":"web-tls"}]}}`
	)
	commands := [][]string{
		{"analyze", "--cluster", "-n", "shop"},
		{"analyze", "--cluster"},
		{"analyze", "--cluster", "-A"},
		{"why", "Secret/web-tls", "--cluster", "-n", "shop"},
		{"why", "Secret/web-tls", "--cluster", "-A"},
	}
	for _, args := range commands {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			isolate(t)
			serveLists(t, map[string]string{"ingresses": ingress})

			code, stdout, stderr := call("", args...)

			require.Equal(t, exitOK, code, stderr)
			assert.Contains(t, stdout, "Secret/web-tls (not in input)")
			assert.NotContains(t, stdout, "(created)")
		})
	}

	// The link of the maker stays.
	t.Run("maker", func(t *testing.T) {
		isolate(t)
		serveCustom(t, map[string]string{"certificates": certificate, "ingresses": ingress},
			map[string]http.HandlerFunc{"/apis": groupListOf("cert-manager.io", certificatesResource)})
		rules := writeTestInput(t, createdSecretNameRule)

		code, stdout, stderr := call("", "why", "Secret/web-tls", "--cluster", "-n", "shop", "--refs", rules)

		require.Equal(t, exitOK, code, stderr)
		assert.Regexp(t, `Secret/web-tls \(not in input\)`, stdout)
		assert.Regexp(t, `Certificate\.cert-manager\.io/web +creates, secretName`, stdout)
		assert.NotContains(t, stdout, "(created)")
	})
}
