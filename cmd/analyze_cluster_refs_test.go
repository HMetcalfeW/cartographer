package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/cluster"
)

const (
	// argoRefs names Rollout without a group, as the file that Argo Rollouts
	// publishes does.
	argoRefs = `
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Rollout, path: spec/template/spec/containers/envFrom/secretRef/name}
  - kind: Service
    fieldSpecs:
      - {kind: Rollout, path: spec/strategy/canary/stableService}
`
	// cloneSetRefs is the example of the README: one true rule, which has a
	// custom workload read.
	cloneSetRefs = `
nameReference:
  - {kind: ConfigMap, fieldSpecs: [{kind: CloneSet, group: apps.kruise.io, path: spec/template/spec/volumes/configMap/name}]}
`

	certificatesResource = `{"resource":"certificates","responseKind":{"kind":"Certificate"},` +
		`"scope":"Namespaced","verbs":["get","list"]}`
	issuersResource = `{"resource":"issuers","responseKind":{"kind":"Issuer"},` +
		`"scope":"Namespaced","verbs":["get","list"]}`
	clusterIssuersResource = `{"resource":"clusterissuers","responseKind":{"kind":"ClusterIssuer"},` +
		`"scope":"Cluster","verbs":["get","list"]}`

	noDiscovery = `{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","items":[]}`

	webCertificate = `{"apiVersion":"pki.example.com/v1","kind":"Certificate",` +
		`"metadata":{"name":"web","namespace":"shop"},"spec":{"issuerRef":{"name":"internal"}}}`
	apiCertificate = `{"apiVersion":"pki.example.com/v1","kind":"Certificate",` +
		`"metadata":{"name":"api","namespace":"shop"},` +
		`"spec":{"issuerRef":{"name":"public","kind":"ClusterIssuer"}}}`
	internalIssuer = `{"apiVersion":"pki.example.com/v1","kind":"Issuer",` +
		`"metadata":{"name":"internal","namespace":"shop"}}`
	publicIssuer   = `{"apiVersion":"pki.example.com/v1","kind":"ClusterIssuer","metadata":{"name":"public"}}`
	otherIssuer    = `{"apiVersion":"pki.example.com/v1","kind":"ClusterIssuer","metadata":{"name":"other"}}`
	checkoutSecret = `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"checkout-env","namespace":"shop"}}`
	checkoutSvc    = `{"apiVersion":"v1","kind":"Service","metadata":{"name":"checkout","namespace":"shop"},` +
		`"spec":{"selector":{"app":"checkout"}}}`
	checkoutRollout = `{"apiVersion":"argoproj.io/v1alpha1","kind":"Rollout",` +
		`"metadata":{"name":"checkout","namespace":"shop"},"spec":{` +
		`"strategy":{"canary":{"stableService":"checkout"}},` +
		`"template":{"metadata":{"labels":{"app":"checkout"}},"spec":{"containers":[` +
		`{"name":"app","envFrom":[{"secretRef":{"name":"checkout-env"}}]}]}}}}`

	// customKinds are those of refsArgs that discovery looks up.
	customKinds = "Rollout, Certificate.pki.example.com, ClusterIssuer.pki.example.com, Issuer.pki.example.com"

	discoveryNotice = "warning: discovery: forbidden, so --cluster did not read " + customKinds + "\n"
	customUnread    = "warning: --cluster did not read Certificate.pki.example.com, Rollout, " +
		"so the --refs rules for these kinds do nothing\n"
)

// customShop are what a cluster with a PKI operator and Argo Rollouts holds, by
// resource.
func customShop() map[string]string {
	return map[string]string{
		"certificates":   webCertificate + "," + apiCertificate,
		"issuers":        internalIssuer,
		"clusterissuers": publicIssuer,
		"rollouts":       checkoutRollout,
		"secrets":        checkoutSecret,
		"services":       checkoutSvc,
	}
}

// groupList answers /apis as a server with Argo Rollouts and these resources of
// a PKI operator does.
func groupList(pki ...string) http.HandlerFunc { return groupListOf("pki.example.com", pki...) }

// groupListOf is groupList for an operator of another group.
func groupListOf(group string, resources ...string) http.HandlerFunc {
	return answer(http.StatusOK, `{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","items":[`+
		`{"metadata":{"name":"`+group+`"},"versions":[{"version":"v1","resources":[`+
		strings.Join(resources, ",")+`]}]},`+
		`{"metadata":{"name":"argoproj.io"},"versions":[{"version":"v1alpha1","resources":[`+
		`{"resource":"rollouts","responseKind":{"kind":"Rollout"},"scope":"Namespaced","verbs":["get","list"]}]}]}]}`)
}

func answer(code int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}
}

func forbidden() http.HandlerFunc {
	return answer(http.StatusForbidden, `{"apiVersion":"v1","kind":"Status","status":"Failure",`+
		`"message":"User \"alice\" cannot list","code":403}`)
}

// serveCustom makes a cluster that answers discovery and lists the items given
// for each resource, unless replies has the path. It returns the paths that
// were asked for.
func serveCustom(t *testing.T, items map[string]string, replies map[string]http.HandlerFunc) (asked func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		seen []string
	)
	documents := map[string]http.HandlerFunc{
		"/api":  answer(http.StatusOK, noDiscovery),
		"/apis": groupList(certificatesResource, issuersResource, clusterIssuersResource),
	}
	useCluster(t, urlUser, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		reply, ok := replies[r.URL.Path]
		if !ok {
			reply, ok = documents[r.URL.Path]
		}
		if !ok {
			reply = answer(http.StatusOK, `{"apiVersion":"v1","kind":"List","items":[`+items[path.Base(r.URL.Path)]+`]}`)
		}
		reply(w, r)
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// refsArgs are the flags that give the rules of the PKI operator and Argo
// Rollouts.
func refsArgs(t *testing.T) []string {
	t.Helper()
	return []string{"--refs", writeRefs(t, refsConfig), "--refs", writeRefs(t, argoRefs)}
}

// graphJSONOutput is what is read of the JSON of analyze.
type graphJSONOutput struct {
	Nodes []struct {
		ID       string `json:"id"`
		Declared bool   `json:"declared"`
	} `json:"nodes"`
	Edges []struct {
		From   string `json:"from"`
		To     string `json:"to"`
		Reason string `json:"reason"`
	} `json:"edges"`
}

// decodeGraph returns whether each node is declared, and each link.
func decodeGraph(t *testing.T, output []byte) (declared map[string]bool, links []string) {
	t.Helper()
	var graph graphJSONOutput
	require.NoError(t, json.Unmarshal(output, &graph))
	declared = make(map[string]bool, len(graph.Nodes))
	for _, n := range graph.Nodes {
		declared[n.ID] = n.Declared
	}
	for _, e := range graph.Edges {
		links = append(links, e.From+" -"+e.Reason+"-> "+e.To)
	}
	return declared, links
}

// analyzeToFile returns the picture that analyze writes for args.
func analyzeToFile(t *testing.T, format string, args ...string) []byte {
	t.Helper()
	file := filepath.Join(t.TempDir(), "graph."+format)
	code, _, stderr := call("", append([]string{"analyze", "-o", format, "--out", file}, args...)...)
	require.Equal(t, 0, code, stderr)
	assert.Empty(t, stderr)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	return data
}

func TestAnalyzeCommand_ClusterRefs_EveryFormat(t *testing.T) {
	drawn := resources{
		present: []string{"web", "api", "internal", "public", "checkout", "checkout-env"},
		absent:  []string{"shop/ClusterIssuer", "default/ClusterIssuer"},
	}
	// The same objects as files, where only a CRD can tell the scope.
	files := strings.Join([]string{
		webCertificate, apiCertificate, internalIssuer, publicIssuer,
		checkoutRollout, checkoutSecret, checkoutSvc, refsCRD,
	}, "\n---\n")

	for _, format := range drawnFormats {
		t.Run(format, func(t *testing.T) {
			needGraphviz(t, format)
			isolate(t)
			serveCustom(t, customShop(), nil)
			refs := refsArgs(t)
			args := append([]string{"--cluster", "-A"}, refs...)

			if isImage(format) {
				output := analyzeToFile(t, format, args...)

				assertOpening(t, format, output)
				if format == graphSVG {
					assertNamed(t, output, drawn)
					return
				}
				// A PNG has no text to read.
				assert.Equal(t, analyzeToFile(t, format, append([]string{writeTestInput(t, files)}, refs...)...), output)
				return
			}

			code, stdout, stderr := call("", append([]string{"analyze", "-o", format}, args...)...)

			require.Equal(t, 0, code, stderr)
			assert.Empty(t, stderr)
			switch format {
			case graphTree:
				assert.True(t, strings.HasPrefix(stdout, "x "), stdout)
				for _, want := range []string{
					`pki\.example\.com/web\n.*Issuer\.pki\.example\.com/internal +issuerRef`,
					`pki\.example\.com/api\n.*ClusterIssuer\.pki\.example\.com/public +issuerRef`,
					`Secret/checkout-env +envFrom\n`,
					`Service/checkout.* +stableService\n`,
					`argoproj\.io/checkout.* +selector\n`,
				} {
					assert.Regexp(t, want, stdout)
				}
				assertNamed(t, []byte(stdout), drawn)
			case graphJSON:
				declared, links := decodeGraph(t, []byte(stdout))
				assert.Equal(t, map[string]bool{
					"shop/Certificate.pki.example.com/web": true,
					"shop/Certificate.pki.example.com/api": true,
					"shop/Issuer.pki.example.com/internal": true,
					"ClusterIssuer.pki.example.com/public": true,
					"shop/Rollout.argoproj.io/checkout":    true,
					"shop/Secret/checkout-env":             true,
					"shop/Service/checkout":                true,
				}, declared)
				assert.ElementsMatch(t, []string{
					"shop/Certificate.pki.example.com/web -issuerRef-> shop/Issuer.pki.example.com/internal",
					"shop/Certificate.pki.example.com/api -issuerRef-> ClusterIssuer.pki.example.com/public",
					"shop/Rollout.argoproj.io/checkout -envFrom-> shop/Secret/checkout-env",
					"shop/Rollout.argoproj.io/checkout -stableService-> shop/Service/checkout",
					"shop/Service/checkout -selector-> shop/Rollout.argoproj.io/checkout",
				}, links)
			default:
				assertOpening(t, format, []byte(stdout))
				assertNamed(t, []byte(stdout), drawn)
			}
		})
	}
}

// With one namespace a cluster-scoped kind is not listed, and is still known to
// have none.
func TestAnalyzeCommand_ClusterRefs_OneNamespace(t *testing.T) {
	isolate(t)
	asked := serveCustom(t, customShop(), nil)

	code, stdout, stderr := call("", append([]string{"analyze", "--cluster", "-n", "shop", "-o", "json"}, refsArgs(t)...)...)

	require.Equal(t, 0, code, stderr)
	assert.Empty(t, stderr)
	declared, links := decodeGraph(t, []byte(stdout))
	assert.Contains(t, links,
		"shop/Certificate.pki.example.com/api -issuerRef-> ClusterIssuer.pki.example.com/public")
	assert.False(t, declared["ClusterIssuer.pki.example.com/public"])
	assert.Contains(t, declared, "ClusterIssuer.pki.example.com/public")
	assert.True(t, declared["shop/Issuer.pki.example.com/internal"])
	paths := asked()
	assert.Contains(t, paths, "/api")
	assert.Contains(t, paths, "/apis")
	assert.Contains(t, paths, "/apis/pki.example.com/v1/namespaces/shop/certificates")
	assert.NotContains(t, strings.Join(paths, "\n"), "clusterissuers")
}

// Only a rule that names a custom kind costs a request more than before.
func TestAnalyzeCommand_ClusterRefs_NoDiscoveryWithoutACustomKind(t *testing.T) {
	builtInRefs := `
nameReference:
  - {kind: Secret, fieldSpecs: [{kind: Deployment, group: apps, path: spec/a}]}
  - {kind: Service, fieldSpecs: [{kind: Ingress, path: spec/b}]}
`
	tests := map[string]func(t *testing.T) []string{
		"without --refs": func(*testing.T) []string { return nil },
		"rules that name built-in kinds only": func(t *testing.T) []string {
			t.Helper()
			return []string{"--refs", writeRefs(t, builtInRefs)}
		},
	}
	commands := map[string][]string{"analyze": {"analyze", "-o", "json"}, "check": {"check"}, "why": {"why", "Secret/checkout-env"}}

	for name, refs := range tests {
		for command, args := range commands {
			t.Run(command+" "+name, func(t *testing.T) {
				isolate(t)
				asked := serveCustom(t, customShop(), nil)

				code, stdout, stderr := call("", slices.Concat(args, []string{"--cluster", "-A"}, refs(t))...)

				require.Equal(t, 0, code, stderr)
				assert.NotContains(t, stdout, "Certificate")
				assert.NotContains(t, stdout, "Rollout")
				paths := asked()
				require.Contains(t, paths, "/api/v1/secrets")
				assert.NotContains(t, paths, "/api")
				assert.NotContains(t, paths, "/apis")
				assert.NotContains(t, strings.Join(paths, "\n"), "pki.example.com")
				assert.NotContains(t, strings.Join(paths, "\n"), "argoproj.io")
			})
		}
	}
}

// report is the JSON of check.
type report struct {
	Findings []reportEntry `json:"findings"`
	Skipped  []reportEntry `json:"skipped"`
}

type reportEntry struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
	Why    string `json:"why"`
}

// checkBothFormats runs check of a cluster as text and as JSON.
func checkBothFormats(t *testing.T, args ...string) (code int, text string, decoded report, stderr string) {
	t.Helper()
	args = append([]string{"check", "--cluster"}, args...)
	code, text, stderr = call("", args...)
	jsonCode, stdout, jsonStderr := call("", append(args, "-o", "json")...)

	assert.Equal(t, code, jsonCode)
	assert.Equal(t, stderr, jsonStderr)
	require.NoError(t, json.Unmarshal([]byte(stdout), &decoded))
	return code, text, decoded, stderr
}

func TestCheckCommand_ClusterRefs_Findings(t *testing.T) {
	const (
		web      = "shop/Certificate.pki.example.com/web"
		internal = "shop/Issuer.pki.example.com/internal"
		api      = "shop/Certificate.pki.example.com/api"
		public   = "ClusterIssuer.pki.example.com/public"
	)
	without := func(resource, items string) map[string]string {
		objects := customShop()
		objects[resource] = items
		return objects
	}
	tests := []struct {
		name     string
		objects  map[string]string
		mode     []string
		code     int
		text     string
		findings []reportEntry
	}{
		{name: "nothing missing", objects: customShop(), mode: []string{"-A"}, findings: []reportEntry{}},
		{
			name: "a missing Issuer", objects: without("issuers", ""), mode: []string{"-A"}, code: exitFound,
			text:     "ERROR " + web + " -> " + internal + " (issuerRef): not in input\n1 broken reference\n",
			findings: []reportEntry{{From: web, To: internal, Reason: "issuerRef"}},
		},
		{
			name: "a missing Issuer with one namespace", objects: without("issuers", ""), mode: []string{"-n", "shop"},
			code: exitFound,
			text: "ERROR " + web + " -> " + internal + " (issuerRef): not in input\n" +
				"1 broken reference; 1 skipped (1 unread)\n",
			findings: []reportEntry{{From: web, To: internal, Reason: "issuerRef"}},
		},
		{
			name: "a missing ClusterIssuer", objects: without("clusterissuers", otherIssuer), mode: []string{"-A"},
			code:     exitFound,
			text:     "ERROR " + api + " -> " + public + " (issuerRef): not in input\n1 broken reference\n",
			findings: []reportEntry{{From: api, To: public, Reason: "issuerRef"}},
		},
		{
			name: "no ClusterIssuer at all", objects: without("clusterissuers", ""), mode: []string{"-A"},
			code:     exitFound,
			text:     "ERROR " + api + " -> " + public + " (issuerRef): not in input\n1 broken reference\n",
			findings: []reportEntry{{From: api, To: public, Reason: "issuerRef"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			serveCustom(t, tt.objects, nil)

			code, text, decoded, stderr := checkBothFormats(t, slices.Concat(tt.mode, refsArgs(t))...)

			assert.Equal(t, tt.code, code, stderr)
			assert.Empty(t, stderr)
			assert.Equal(t, tt.findings, decoded.Findings)
			if tt.code == exitFound {
				assert.Equal(t, tt.text, text)
			}
		})
	}
}

// What was not read is not reported as missing.
func TestCheckCommand_ClusterRefs_Unread(t *testing.T) {
	toIssuer := reportEntry{
		From: "shop/Certificate.pki.example.com/web", To: "shop/Issuer.pki.example.com/internal",
		Reason: "issuerRef", Why: "unread",
	}
	toClusterIssuer := reportEntry{
		From: "shop/Certificate.pki.example.com/api", To: "ClusterIssuer.pki.example.com/public",
		Reason: "issuerRef", Why: "unread",
	}
	noIssuers := customShop()
	noIssuers["issuers"] = ""

	tests := []struct {
		name    string
		objects map[string]string
		mode    []string
		replies map[string]http.HandlerFunc
		stderr  string
		skipped reportEntry
	}{
		{
			name: "a target kind that the server lacks", objects: noIssuers, mode: []string{"-A"},
			replies: map[string]http.HandlerFunc{"/apis": groupList(certificatesResource, clusterIssuersResource)},
			skipped: toIssuer,
		},
		{
			name: "a target kind that may not be listed", objects: noIssuers, mode: []string{"-A"},
			replies: map[string]http.HandlerFunc{"/apis/pki.example.com/v1/issuers": forbidden()},
			stderr:  "warning: issuers.pki.example.com: forbidden\n",
			skipped: toIssuer,
		},
		{
			name: "the warning names the resource as the server does", objects: noIssuers, mode: []string{"-A"},
			replies: map[string]http.HandlerFunc{
				"/apis": groupList(certificatesResource, clusterIssuersResource,
					strings.Replace(issuersResource, `"issuers"`, `"issuerz"`, 1)),
				"/apis/pki.example.com/v1/issuerz": forbidden(),
			},
			stderr:  "warning: issuerz.pki.example.com: forbidden\n",
			skipped: toIssuer,
		},
		{
			name: "a ClusterIssuer with one namespace", objects: customShop(), mode: []string{"-n", "shop"},
			skipped: toClusterIssuer,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			serveCustom(t, tt.objects, tt.replies)

			code, text, decoded, stderr := checkBothFormats(t, slices.Concat(tt.mode, refsArgs(t))...)

			assert.Equal(t, 0, code, stderr)
			assert.Equal(t, tt.stderr, stderr)
			assert.Equal(t, "0 broken references; 1 skipped (1 unread)\n", text)
			assert.Empty(t, decoded.Findings)
			assert.Equal(t, []reportEntry{tt.skipped}, decoded.Skipped)
		})
	}
}

// discoveryGroupOf is a group of discovery that serves one kind.
func discoveryGroupOf(group, resource, kind, scope string) string {
	return `{"metadata":{"name":"` + group + `"},"versions":[{"version":"v1","resources":[{"resource":"` + resource +
		`","responseKind":{"kind":"` + kind + `"},"scope":"` + scope + `","verbs":["list"]}]}]}`
}

// A kind that was listed does not stand for another of the same name.
func TestCheckCommand_ClusterRefs_KindsOfOneName(t *testing.T) {
	certificate := func(spec string) string {
		return `{"apiVersion":"cert-manager.io/v1","kind":"Certificate",` +
			`"metadata":{"name":"web","namespace":"shop"},"spec":{` + spec + `}}`
	}
	const from = "shop/Certificate.cert-manager.io/web"
	certificates := discoveryGroupOf("cert-manager.io", "certificates", "Certificate", "Namespaced")

	tests := []struct {
		name     string
		rules    string
		spec     string
		group    string
		replies  map[string]http.HandlerFunc
		code     int
		text     string
		stderr   string
		findings []reportEntry
		skipped  []reportEntry
	}{
		{
			name: "an Istio Gateway is not a Gateway API one",
			rules: `
  - {kind: Gateway, group: gateway.networking.k8s.io, fieldSpecs: [{kind: Certificate, group: cert-manager.io, path: spec/gateway}]}
  - {kind: Secret, fieldSpecs: [{kind: Gateway, group: networking.istio.io, path: spec/credential}]}`,
			spec:     `"gateway":"edge"`,
			group:    discoveryGroupOf("networking.istio.io", "gateways", "Gateway", "Namespaced"),
			text:     "0 broken references; 1 skipped (1 unread)\n",
			findings: []reportEntry{},
			skipped:  []reportEntry{{From: from, To: "shop/Gateway/edge", Reason: "gateway", Why: "unread"}},
		},
		{
			name: "a Knative Service is not the core Service that may not be listed",
			rules: `
  - {kind: Service, fieldSpecs: [{kind: Certificate, group: cert-manager.io, path: spec/service}]}
  - {kind: Secret, fieldSpecs: [{kind: Service, group: serving.knative.dev, path: spec/credential}]}`,
			spec:     `"service":"backend"`,
			group:    discoveryGroupOf("serving.knative.dev", "ksvcs", "Service", "Namespaced"),
			replies:  map[string]http.HandlerFunc{"/api/v1/services": forbidden()},
			text:     "0 broken references; 1 skipped (1 unread)\n",
			stderr:   "warning: services: forbidden\n",
			findings: []reportEntry{},
			skipped:  []reportEntry{{From: from, To: "shop/Service/backend", Reason: "service", Why: "unread"}},
		},
		{
			name: "a ClusterIssuer written without a group is missing",
			rules: `
  - {kind: ClusterIssuer, fieldSpecs: [{kind: Certificate, group: cert-manager.io, path: spec/issuerRef/name}]}`,
			spec:     `"issuerRef":{"name":"gone"}`,
			code:     exitFound,
			text:     "ERROR " + from + " -> shop/ClusterIssuer/gone (issuerRef): not in input\n1 broken reference\n",
			findings: []reportEntry{{From: from, To: "shop/ClusterIssuer/gone", Reason: "issuerRef"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			groups := certificates + "," +
				discoveryGroupOf("cert-manager.io", "clusterissuers", "ClusterIssuer", "Cluster")
			if tt.group != "" {
				groups = certificates + "," + tt.group
			}
			replies := map[string]http.HandlerFunc{"/apis": answer(http.StatusOK,
				`{"kind":"APIGroupDiscoveryList","items":[`+groups+`]}`)}
			maps.Copy(replies, tt.replies)
			serveCustom(t, map[string]string{"certificates": certificate(tt.spec)}, replies)

			code, text, decoded, stderr := checkBothFormats(t, "-A", "--refs", writeRefs(t, "nameReference:"+tt.rules+"\n"))

			assert.Equal(t, tt.code, code, stderr)
			assert.Equal(t, tt.stderr, stderr)
			assert.Equal(t, tt.text, text)
			assert.Equal(t, tt.findings, decoded.Findings)
			assert.ElementsMatch(t, tt.skipped, decoded.Skipped)
		})
	}
}

// A rule without a group may mean a kind of any group that serves it, so one of
// them that was not read leaves the target unread.
func TestCheckCommand_ClusterRefs_GroupNotRead(t *testing.T) {
	const (
		rules = `
nameReference:
  - {kind: VirtualService, fieldSpecs: [{kind: Certificate, group: cert-manager.io, path: spec/virtualService}]}
`
		certificate = `{"apiVersion":"cert-manager.io/v1","kind":"Certificate",` +
			`"metadata":{"name":"web","namespace":"shop"},"spec":{"virtualService":"x"}}`
		from   = "shop/Certificate.cert-manager.io/web"
		target = "shop/VirtualService/x"
	)
	entry := reportEntry{From: from, To: target, Reason: "virtualService"}
	unread := reportEntry{From: from, To: target, Reason: "virtualService", Why: "unread"}
	broken := func(status int) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{"/apis/networking.istio.io/v1/virtualservices": answer(status,
			`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"no","code":`+strconv.Itoa(status)+`}`)}
	}

	tests := []struct {
		name    string
		mode    []string
		scope   string // of the Istio kind
		replies map[string]http.HandlerFunc
		notice  string
		unread  bool
	}{
		{name: "both listed", mode: []string{"-A"}, scope: "Namespaced"},
		{name: "both listed with one cluster-scoped", mode: []string{"-A"}, scope: "Cluster"},
		{name: "both listed with one namespace", mode: []string{"-n", "shop"}, scope: "Namespaced"},
		{
			name: "one forbidden", mode: []string{"-A"}, scope: "Namespaced", unread: true,
			replies: broken(http.StatusForbidden),
			notice:  "warning: virtualservices.networking.istio.io: forbidden",
		},
		{
			name: "one fails and is excluded", scope: "Namespaced", unread: true,
			mode:    []string{"-A", "--exclude", "VirtualService.networking.istio.io"},
			replies: broken(http.StatusInternalServerError),
			notice:  "warning: virtualservices.networking.istio.io: 500",
		},
		{name: "one cluster-scoped and not listed", mode: []string{"-n", "shop"}, scope: "Cluster", unread: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			groups := []string{
				discoveryGroupOf("cert-manager.io", "certificates", "Certificate", "Namespaced"),
				discoveryGroupOf("gateway.solo.io", "virtualservices", "VirtualService", "Namespaced"),
				discoveryGroupOf("networking.istio.io", "virtualservices", "VirtualService", tt.scope),
			}
			replies := map[string]http.HandlerFunc{"/apis": answer(http.StatusOK,
				`{"kind":"APIGroupDiscoveryList","items":[`+strings.Join(groups, ",")+`]}`)}
			maps.Copy(replies, tt.replies)
			serveCustom(t, map[string]string{"certificates": certificate}, replies)

			code, text, decoded, stderr := checkBothFormats(t, slices.Concat(tt.mode, []string{"--refs", writeRefs(t, rules)})...)

			if tt.notice == "" {
				assert.Empty(t, stderr)
			} else {
				assert.Contains(t, stderr, tt.notice)
			}
			if tt.unread {
				assert.Equal(t, 0, code, stderr)
				assert.Equal(t, "0 broken references; 1 skipped (1 unread)\n", text)
				assert.Empty(t, decoded.Findings)
				assert.Equal(t, []reportEntry{unread}, decoded.Skipped)
				return
			}
			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, "ERROR "+from+" -> "+target+" (virtualService): not in input\n1 broken reference\n", text)
			assert.Equal(t, []reportEntry{entry}, decoded.Findings)
			assert.Empty(t, decoded.Skipped)
		})
	}
}

func TestWhyCommand_ClusterRefs_NamesTheCertificate(t *testing.T) {
	for target, certificate := range map[string]string{"Issuer/internal": "web", "ClusterIssuer/public": "api"} {
		t.Run(target, func(t *testing.T) {
			isolate(t)
			serveCustom(t, customShop(), nil)
			args := []string{"why", target, "--cluster", "-n", "shop"}

			code, stdout, stderr := call("", append(args, refsArgs(t)...)...)

			require.Equal(t, 0, code, stderr)
			assert.Regexp(t, `└─ Certificate\.pki\.example\.com/`+certificate+` +issuerRef\n`, stdout)

			code, _, stderr = call("", args...)

			assert.Equal(t, exitError, code)
			assert.Contains(t, stderr, "no resource matches")
		})
	}
}

func TestAnalyzeCommand_ClusterRefs_Notices(t *testing.T) {
	const (
		noLinks = "warning: no links found among 2 resources\n"
		failed  = "Error: failed to read the cluster in full, so nothing is written:\n\tdiscovery: "
		hint    = ", so --cluster did not read " + customKinds + "\n" +
			"To run without a kind, name it in --exclude or in the config's exclude.kinds, as in --exclude " +
			"Rollout,Certificate.pki.example.com,ClusterIssuer.pki.example.com,Issuer.pki.example.com\n"
	)
	groups := answer(http.StatusOK, `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"apps"}]}`)
	tests := []struct {
		name    string
		replies map[string]http.HandlerFunc
		want    string
		// fails is the error, which --quiet leaves.
		fails string
	}{
		{name: "every source kind was read"},
		{
			name:    "the server lacks a source kind",
			replies: map[string]http.HandlerFunc{"/apis": groupList(issuersResource, clusterIssuersResource)},
			want: "warning: --cluster did not read Certificate.pki.example.com, " +
				"so the --refs rules for these kinds do nothing\n",
		},
		{
			name:    "discovery is forbidden",
			replies: map[string]http.HandlerFunc{"/apis": forbidden()},
			want:    discoveryNotice + customUnread + noLinks,
		},
		{
			name:    "the server answers with an APIGroupList",
			replies: map[string]http.HandlerFunc{"/apis": groups},
			want:    customUnread,
			fails:   failed + "unsupported: no aggregated discovery, which needs Kubernetes 1.30 or newer" + hint,
		},
		{
			name: "discovery is unavailable",
			replies: map[string]http.HandlerFunc{"/api": answer(http.StatusServiceUnavailable,
				`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"the backend is down","code":503}`)},
			want:  customUnread,
			fails: failed + "503: the backend is down" + hint,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			serveCustom(t, customShop(), tt.replies)
			args := append([]string{"analyze", "--cluster", "-A"}, refsArgs(t)...)

			wantCode := exitOK
			if tt.fails != "" {
				wantCode = exitError
			}

			code, _, stderr := call("", args...)

			require.Equal(t, wantCode, code, stderr)
			assert.Equal(t, tt.want+tt.fails, stderr)
			assert.NotContains(t, stderr, "alice")
			assert.NotContains(t, stderr, urlUser)

			code, _, stderr = call("", append(args, "-q")...)

			require.Equal(t, wantCode, code, stderr)
			assert.Equal(t, tt.fails, stderr)
		})
	}
}

// A read that found nothing still says why it did.
func TestAnalyzeCommand_ClusterRefs_NoticeWithNoObjects(t *testing.T) {
	isolate(t)
	serveCustom(t, nil, map[string]http.HandlerFunc{"/api": forbidden()})

	code, stdout, stderr := call("", append([]string{"analyze", "--cluster", "-n", "shop"}, refsArgs(t)...)...)

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout)
	assert.Equal(t, discoveryNotice+customUnread+"Error: no Kubernetes objects in namespace shop\n", stderr)
}

// The resource names of custom kinds come from the server.
func TestAnalyzeCommand_ClusterRefs_ResourceNamesAreEscaped(t *testing.T) {
	isolate(t)
	serveCustom(t, customShop(), map[string]http.HandlerFunc{
		"/apis": groupList(certificatesResource, clusterIssuersResource,
			strings.Replace(issuersResource, `"issuers"`, `"issuers\u001b[2J\nwarning: forged"`, 1)),
		"/apis/pki.example.com/v1/issuers\x1b[2J\nwarning: forged": forbidden(),
	})

	code, _, stderr := call("", append([]string{"analyze", "--cluster", "-A"}, refsArgs(t)...)...)

	require.Equal(t, 0, code, stderr)
	assert.Equal(t, `warning: issuers\x1b[2J\nwarning: forged.pki.example.com: forbidden`+"\n", stderr)
}

// A rule that is true of a custom workload has it read, and the pod template
// gives its links, each once.
func TestAnalyzeCommand_ClusterRefs_OneRuleReadsAWorkload(t *testing.T) {
	cloneSet := `{"apiVersion":"apps.kruise.io/v1alpha1","kind":"CloneSet",` +
		`"metadata":{"name":"web","namespace":"shop"},"spec":{"template":{"spec":{` +
		`"serviceAccountName":"runner",` +
		`"volumes":[{"name":"c","configMap":{"name":"settings"}},` +
		`{"name":"o","configMap":{"name":"extra","optional":true}}],` +
		`"containers":[{"name":"app","envFrom":[{"secretRef":{"name":"creds"}}]}]}}}}`
	groups := answer(http.StatusOK, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"apps.kruise.io"},`+
		`"versions":[{"version":"v1alpha1","resources":[{"resource":"clonesets","responseKind":{"kind":"CloneSet"},`+
		`"scope":"Namespaced","verbs":["list"]}]}]}]}`)
	serve := func(t *testing.T) []string {
		t.Helper()
		isolate(t)
		serveCustom(t, map[string]string{"clonesets": cloneSet}, map[string]http.HandlerFunc{"/apis": groups})
		return []string{"--cluster", "-n", "shop", "--refs", writeRefs(t, cloneSetRefs)}
	}

	t.Run("analyze", func(t *testing.T) {
		code, stdout, stderr := call("", append([]string{"analyze", "-o", "json"}, serve(t)...)...)

		require.Equal(t, 0, code, stderr)
		assert.Empty(t, stderr)
		_, links := decodeGraph(t, []byte(stdout))
		const from = "shop/CloneSet.apps.kruise.io/web"
		assert.ElementsMatch(t, []string{
			from + " -serviceAccount-> shop/ServiceAccount/runner",
			from + " -volume-> shop/ConfigMap/settings",
			from + " -volume-> shop/ConfigMap/extra",
			from + " -envFrom-> shop/Secret/creds",
		}, links)
		assert.Equal(t, 1, strings.Count(stdout, `"optional": true`), stdout)
	})

	t.Run("check", func(t *testing.T) {
		code, stdout, stderr := call("", append([]string{"check"}, serve(t)...)...)

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, 1, strings.Count(stdout, "shop/ConfigMap/settings"), stdout)
		assert.Contains(t, stdout, "3 broken references; 1 skipped (1 optional)\n")
	})
}

// processStderr records what is written past the command's own stderr, which is
// where client-go's klog writes.
func processStderr(t *testing.T) (read func() string) {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stderr")
	require.NoError(t, err)
	saved := os.Stderr
	os.Stderr = file
	t.Cleanup(func() {
		os.Stderr = saved
		assert.NoError(t, file.Close())
	})
	return func() string {
		data, err := os.ReadFile(file.Name())
		require.NoError(t, err)
		return string(data)
	}
}

func TestAnalyzeCommand_Cluster_WarningHeaders(t *testing.T) {
	const (
		header  = "299 - \"policy/v1 is old \u202e forged\""
		logged  = `level=DEBUG msg="Warning from the API server" text="policy/v1 is old \u202e forged"`
		noLinks = "warning: no links found among 1 resource\n"
	)
	tests := []struct {
		name  string
		flags []string
		lines int
	}{
		{name: "not shown by default"},
		{name: "not shown with -q", flags: []string{"-q"}},
		{name: "one escaped line with -v", flags: []string{"-v"}, lines: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var answers atomic.Int32
			isolate(t)
			useCluster(t, urlUser, func(w http.ResponseWriter, _ *http.Request) {
				answers.Add(1)
				w.Header().Set("Warning", header)
				answer(http.StatusOK, heldList)(w, nil)
			})
			klog := processStderr(t)

			code, stderr := runAnalyzeCluster(tt.flags...)

			require.Equal(t, 0, code, stderr)
			require.Greater(t, answers.Load(), int32(1), "many answers carry the header")
			assert.Empty(t, klog())
			assert.Equal(t, tt.lines, strings.Count(stderr, logged+"\n"), stderr)
			assert.Equal(t, tt.lines, strings.Count(stderr, "is old"), stderr)
			assert.NotContains(t, stderr, "\u202e")
			switch {
			case slices.Contains(tt.flags, "-q"):
				assert.Empty(t, stderr)
			case tt.lines == 0:
				assert.Equal(t, noLinks, stderr)
			}
		})
	}
}

func TestAnalyzeCommand_Cluster_FailedAnswers(t *testing.T) {
	const (
		total = "Error: failed to fetch cluster resources: failed to list any resource type (21 failed): " +
			"failed to list deployments: "
		secrets = "Error: failed to read the cluster in full, so nothing is written:\n\tsecrets: "
		hint    = "\nTo run without a kind, name it in --exclude or in the config's exclude.kinds, as in --exclude Secret\n"
	)
	page := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "<html>\n<body>\n<h1>Bad Gateway</h1>\n</body>\n</html>\n")
	}
	status := func(message string) http.HandlerFunc {
		return answer(http.StatusInternalServerError,
			`{"apiVersion":"v1","kind":"Status","status":"Failure","message":"`+message+`","code":500}`)
	}
	tests := []struct {
		name  string
		reply http.HandlerFunc
		// every makes reply the answer to every list, not to that of Secrets.
		every bool
		code  int
		want  string
	}{
		{
			name: "an error page for one kind", reply: page,
			code: exitError, want: secrets + "502 Bad Gateway" + hint,
		},
		{
			name: "an error page for every kind", reply: page, every: true,
			code: exitError, want: total + "502 Bad Gateway\n",
		},
		{
			name: "a Status for one kind", reply: status("etcdserver: request timed out"),
			code: exitError, want: secrets + "500: etcdserver: request timed out" + hint,
		},
		{
			name: "a Status for every kind", reply: status("etcdserver: request timed out"), every: true,
			code: exitError, want: total + "etcdserver: request timed out\n",
		},
		{
			name: "a Status with a line break cannot forge a line", reply: status(`down\nwarning: forged`), every: true,
			code: exitError, want: total + `down\nwarning: forged` + "\n",
		},
		{
			name: "a body without a kind is not quoted", reply: answer(http.StatusOK, `{"page":"<html>"}`),
			code: exitError, want: secrets + "unreadable: the answer cannot be decoded" + hint,
		},
		{
			name: "an HTML page as a list", reply: answer(http.StatusOK, "<html></html>"),
			code: exitError, want: secrets + "unreadable: the answer cannot be decoded" + hint,
		},
		{
			name: "a list of the wrong shape", reply: answer(http.StatusOK, `{"kind":"List","items":"<html>"}`),
			code: exitError, want: secrets + "unreadable: the answer cannot be decoded" + hint,
		},
		{
			name: "an HTML page for every kind", reply: answer(http.StatusOK, "<html></html>"), every: true,
			code: exitError, want: total + "the answer cannot be decoded\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolate(t)
			useCluster(t, urlUser, func(w http.ResponseWriter, r *http.Request) {
				if tt.every || path.Base(r.URL.Path) == "secrets" {
					tt.reply(w, r)
					return
				}
				answer(http.StatusOK, heldList)(w, r)
			})
			klog := processStderr(t)

			code, stderr := runAnalyzeCluster("-n", "prod")

			assert.Equal(t, tt.code, code)
			assert.Equal(t, tt.want, stderr)
			assert.Empty(t, klog())

			_, stderr = runAnalyzeCluster("-n", "prod", "-v")

			assert.NotContains(t, stderr, "<html")
		})
	}

	discovery := []struct {
		name  string
		reply http.HandlerFunc
		want  string
	}{
		{name: "an error page", reply: page, want: "502 Bad Gateway"},
		{
			name: "an HTML page", reply: answer(http.StatusOK, "<html></html>"),
			want: "unreadable: the answer cannot be decoded",
		},
		{
			name: "the wrong shape", reply: answer(http.StatusOK, `{"items":"<html>"}`),
			want: "unreadable: the answer cannot be decoded",
		},
	}
	for _, tt := range discovery {
		t.Run(tt.name+" for discovery", func(t *testing.T) {
			isolate(t)
			serveCustom(t, customShop(), map[string]http.HandlerFunc{"/apis": tt.reply})

			code, _, stderr := call("", append([]string{"analyze", "--cluster", "-A"}, refsArgs(t)...)...)

			require.Equal(t, exitError, code, stderr)
			assert.Equal(t, customUnread+"Error: failed to read the cluster in full, so nothing is written:\n"+
				"\tdiscovery: "+tt.want+", so --cluster did not read "+customKinds+"\n"+
				"To run without a kind, name it in --exclude or in the config's exclude.kinds, as in --exclude "+
				"Rollout,Certificate.pki.example.com,ClusterIssuer.pki.example.com,Issuer.pki.example.com\n", stderr)
		})
	}
}

func TestSkipNotice(t *testing.T) {
	tests := []struct {
		name   string
		reason string
		err    error
		want   string
	}{
		{name: "no error", reason: "forbidden", want: "secrets: forbidden"},
		{name: "an error", reason: "500", err: errors.New("etcd down"), want: "secrets: 500: etcd down"},
		{name: "a code without a text", reason: "599", err: errors.New("599"), want: "secrets: 599"},
		{name: "a code with its text", reason: "502", err: errors.New("502 Bad Gateway"), want: "secrets: 502 Bad Gateway"},
		{
			name: "a longer number is not the reason", reason: "503", err: errors.New("5030 requests queued"),
			want: "secrets: 503: 5030 requests queued",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, skipNotice("secrets", cluster.Skipped{Reason: tt.reason, Err: tt.err}))
		})
	}
}
