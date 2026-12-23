package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
)

const shop = `
apiVersion: v1
kind: ServiceAccount
metadata: {name: api, namespace: shop}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: shop
  annotations:
    cartographer/ignore-missing: "Secret/api-tls: issued by cert-manager"
spec:
  template:
    spec:
      serviceAccountName: api
      imagePullSecrets: [{name: regcred}]
      containers:
        - name: api
          envFrom:
            - secretRef: {name: api-creds}
            - configMapRef: {name: api-flags, optional: true}
      volumes:
        - {name: tls, secret: {secretName: api-tls}}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec:
  rules:
    - http:
        paths:
          - path: /
            pathType: Prefix
            backend: {service: {name: web-svc, port: {number: 80}}}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: scrape, namespace: shop}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects:
  - {kind: ServiceAccount, name: prometheus, namespace: monitoring}
`

const shopText = `ERROR shop/Deployment/api -> shop/Secret/api-creds (envFrom): not in input
ERROR shop/Ingress/web -> shop/Service/web-svc (ingressBackend): not in input
2 broken references; 5 skipped (1 optional, 2 external, 1 assumed, 1 annotated); 1 baseline entry no longer applies
`

const shopJSON = `{
  "schemaVersion": 1,
  "findings": [
    {
      "from": "shop/Deployment/api",
      "to": "shop/Secret/api-creds",
      "reason": "envFrom"
    },
    {
      "from": "shop/Ingress/web",
      "to": "shop/Service/web-svc",
      "reason": "ingressBackend"
    }
  ],
  "skipped": [
    {
      "from": "shop/Deployment/api",
      "to": "shop/ConfigMap/api-flags",
      "reason": "envFrom",
      "why": "optional"
    },
    {
      "from": "shop/Deployment/api",
      "to": "shop/Secret/api-tls",
      "reason": "volume",
      "why": "annotated"
    },
    {
      "from": "shop/Deployment/api",
      "to": "shop/Secret/regcred",
      "reason": "imagePullSecret",
      "why": "assumed"
    },
    {
      "from": "shop/RoleBinding/scrape",
      "to": "ClusterRole/view",
      "reason": "roleRef",
      "why": "external"
    },
    {
      "from": "shop/RoleBinding/scrape",
      "to": "monitoring/ServiceAccount/prometheus",
      "reason": "subject",
      "why": "external"
    }
  ]
}
`

const emptyJSON = `{
  "schemaVersion": 1,
  "findings": [],
  "skipped": []
}
`

func TestReport_FindingsAndSkips(t *testing.T) {
	report := check.Run(build(t, shop), check.Options{
		AssumeExists: patterns(t, "Secret/regcred"),
		Baseline:     []check.Finding{{From: "shop/Deployment/old", To: "shop/Secret/old", Reason: "envFrom"}},
	})

	assert.Equal(t, shopText, report.Text())
	assert.Equal(t, shopJSON, report.JSON())
}

func TestReport_Empty(t *testing.T) {
	for name, report := range map[string]check.Report{
		"from Run":   check.Run(build(t, apiDeployment, apiSecret), check.Options{}),
		"zero value": {},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, report.Text())
			assert.Equal(t, emptyJSON, report.JSON())
		})
	}
}

func TestReport_SkipsOnly(t *testing.T) {
	report := check.Run(build(t, optionalDeployment), check.Options{})

	assert.Equal(t, "0 broken references; 1 skipped (1 optional)\n", report.Text())
	assert.Equal(t, `{
  "schemaVersion": 1,
  "findings": [],
  "skipped": [
    {
      "from": "shop/Deployment/api",
      "to": "shop/Secret/api-creds",
      "reason": "envFrom",
      "why": "optional"
    }
  ]
}
`, report.JSON())
}

func TestReport_Summary(t *testing.T) {
	finding := check.Finding{From: "a", To: "b", Reason: "r"}
	skips := func(whys ...string) []check.Skip {
		var s []check.Skip
		for _, why := range whys {
			s = append(s, check.Skip{Finding: finding, Why: why})
		}
		return s
	}

	tests := []struct {
		name   string
		report check.Report
		want   string
	}{
		{"one finding", check.Report{Findings: []check.Finding{finding}},
			"ERROR a -> b (r): not in input\n1 broken reference\n"},
		{"skip reasons in escape order",
			check.Report{Skipped: skips("baselined", "annotated", "assumed", "external", "unread", "optional", "excluded", "excluded")},
			"0 broken references; 8 skipped (2 excluded, 1 optional, 1 unread, 1 external, 1 assumed, 1 annotated, 1 baselined)\n"},
		{"one stale entry", check.Report{Stale: 1}, "1 baseline entry no longer applies\n"},
		{"two stale entries", check.Report{Stale: 2}, "2 baseline entries no longer apply\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.report.Text())
		})
	}
}

// The report may go to a terminal, so no rune a terminal obeys is written raw,
// and the text decodes as it was.
func TestReport_JSONEscapesUnprintableRunes(t *testing.T) {
	const printable = "\u00e9 \u65e5\u672c"
	tests := []struct {
		name, text, written, decoded string
	}{
		{name: "DEL", text: "\x7f", written: `\u007f`, decoded: "\x7f"},
		{name: "C1 control", text: "\u0085", written: `\u0085`, decoded: "\u0085"},
		{name: "bidi override", text: "\u202e", written: `\u202e`, decoded: "\u202e"},
		{name: "line separator", text: "\u2028", written: `\u2028`, decoded: "\u2028"},
		{name: "private use", text: "\ue000", written: `\ue000`, decoded: "\ue000"},
		{name: "above U+FFFF", text: "\U000e0001", written: `\udb40\udc01`, decoded: "\U000e0001"},
		{name: "invalid UTF-8", text: "\xff", written: "\ufffd", decoded: "\ufffd"},
		{name: "printable non-ASCII", text: printable, written: printable, decoded: printable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			finding := check.Finding{From: "a" + tt.text, To: "b" + tt.text, Reason: "r" + tt.text}
			report := check.Report{
				Findings: []check.Finding{finding},
				Skipped:  []check.Skip{{Finding: finding, Why: "optional"}},
			}

			out := report.JSON()

			assert.Equal(t, 2, strings.Count(out, `"from": "a`+tt.written+`"`), out)
			baseline, err := check.ReadBaseline(strings.NewReader(out))
			require.NoError(t, err)
			assert.Equal(t, []check.Finding{{From: "a" + tt.decoded, To: "b" + tt.decoded, Reason: "r" + tt.decoded}},
				baseline[:1])
		})
	}
}

func TestReport_JSONKeepsAngleBracketsAndAmpersands(t *testing.T) {
	report := check.Report{Findings: []check.Finding{{From: "<a>", To: "b&c", Reason: "r"}}}

	assert.Contains(t, report.JSON(), `"from": "<a>"`)
	assert.Contains(t, report.JSON(), `"to": "b&c"`)
}

// A name in a manifest must not be able to forge a line of the report or send
// control sequences to the terminal. The data keeps the name as it is.
func TestReport_HostileNames(t *testing.T) {
	const (
		written = `"web\nERROR a -> b\x1b[2K\u202e"`
		raw     = "web\nERROR a -> b\x1b[2K\u202e"
		shown   = `web\nERROR a -> b\x1b[2K\u202e`
	)
	g := build(t, `
apiVersion: v1
kind: Pod
metadata:
  name: `+written+`
  namespace: shop
  annotations: {cartographer/ignore-missing: oops}
spec:
  volumes:
    - {name: a, secret: {secretName: `+written+`}}
`)

	report := check.Run(g, check.Options{})

	assertFindings(t, report, check.Finding{From: "shop/Pod/" + raw, To: "shop/Secret/" + raw, Reason: "volume"})
	assert.Equal(t, "ERROR shop/Pod/"+shown+" -> shop/Secret/"+shown+" (volume): not in input\n1 broken reference\n",
		report.Text())
	assert.Equal(t, []string{"shop/Pod/" + shown +
		`: cartographer/ignore-missing: entry "oops" has no reason, want "PATTERN: reason"`}, report.Warnings)

	baseline, err := check.ReadBaseline(strings.NewReader(report.JSON()))
	require.NoError(t, err)
	assert.Equal(t, report.Findings, baseline)
}

// No built-in rule has a reason that needs it, but a caller can set any.
func TestReport_TextEscapesReason(t *testing.T) {
	report := check.Report{Findings: []check.Finding{{From: "a", To: "b", Reason: "r\n\x1b[2K"}}}

	assert.Equal(t, `ERROR a -> b (r\n\x1b[2K): not in input`+"\n1 broken reference\n", report.Text())
}

func TestReport_Keys(t *testing.T) {
	report := check.Run(build(t,
		envPod("key: K", "key: L"),
		object("Secret", "data: {a: eA==}"),
	), check.Options{Baseline: []check.Finding{missingKey("env", "Secret", "L")}})

	assert.Equal(t, `ERROR shop/Pod/api -> shop/Secret/cfg (env): key "K" not in input
1 broken reference; 1 skipped (1 baselined)
`, report.Text())
	assert.Equal(t, `{
  "schemaVersion": 1,
  "findings": [
    {
      "from": "shop/Pod/api",
      "to": "shop/Secret/cfg",
      "reason": "env",
      "key": "K"
    }
  ],
  "skipped": [
    {
      "from": "shop/Pod/api",
      "to": "shop/Secret/cfg",
      "reason": "env",
      "key": "L",
      "why": "baselined"
    }
  ]
}
`, report.JSON())
}

func TestReport_Ports(t *testing.T) {
	const (
		written = `"p\nERROR a -> b\x1b[2K\u202e"`
		raw     = "p\nERROR a -> b\x1b[2K\u202e"
		shown   = `p\nERROR a -> b\x1b[2K\u202e`
	)

	report := check.Run(build(t,
		ingress("{service: {name: web, port: {number: 8080}}}"),
		portService("{selector: {app: web}, ports: [{port: 80, targetPort: "+written+"}]}"),
		portPod("one", listening("web")),
	), check.Options{Baseline: []check.Finding{portFinding("shop/Ingress/in", "ingressBackend", "8080")}})

	assert.Equal(t, "ERROR shop/Service/web -> shop/Pod/one (selector): port "+shown+
		" not in input\n1 broken reference; 1 skipped (1 baselined)\n", report.Text())
	assert.Equal(t, `{
  "schemaVersion": 1,
  "findings": [
    {
      "from": "shop/Service/web",
      "to": "shop/Pod/one",
      "reason": "selector",
      "port": "p\nERROR a -> b\u001b[2K\u202e"
    }
  ],
  "skipped": [
    {
      "from": "shop/Ingress/in",
      "to": "shop/Service/web",
      "reason": "ingressBackend",
      "port": "8080",
      "why": "baselined"
    }
  ]
}
`, report.JSON())
	baseline, err := check.ReadBaseline(strings.NewReader(report.JSON()))
	require.NoError(t, err)
	assert.Contains(t, baseline, targetFinding("one", raw))
}

// A port that a backend names by a hostile string is escaped too.
func TestReport_HostileBackendPort(t *testing.T) {
	report := check.Run(build(t,
		ingress(`{service: {name: web, port: {name: "a\tb\r\n::error"}}}`),
		portService("{}"),
	), check.Options{})

	assert.Equal(t, `ERROR shop/Ingress/in -> shop/Service/web (ingressBackend): port a\tb\r\n::error not in input`+
		"\n1 broken reference\n", report.Text())
}

func TestReport_Selectors(t *testing.T) {
	report := check.Run(build(t,
		apiPod,
		typoService,
		networkPolicy("{podSelector: {matchLabels: {app: apl}}}"),
		budget("{selector: {matchLabels: {app: old}}}"),
	), check.Options{Selectors: true, Baseline: []check.Finding{emptySelector("shop/PodDisruptionBudget/api", "app=old")}})

	assert.Equal(t, `WARN shop/NetworkPolicy/api -> app=apl: selects no pods in the input
WARN shop/Service/api -> app=api-v2: selects no pods in the input
0 broken references; 2 empty selectors; 1 skipped (1 baselined)
`, report.Text())
	assert.Equal(t, `{
  "schemaVersion": 1,
  "findings": [
    {
      "from": "shop/NetworkPolicy/api",
      "to": "app=apl",
      "reason": "emptySelector"
    },
    {
      "from": "shop/Service/api",
      "to": "app=api-v2",
      "reason": "emptySelector"
    }
  ],
  "skipped": [
    {
      "from": "shop/PodDisruptionBudget/api",
      "to": "app=old",
      "reason": "emptySelector",
      "why": "baselined"
    }
  ]
}
`, report.JSON())
	baseline, err := check.ReadBaseline(strings.NewReader(report.JSON()))
	require.NoError(t, err)
	assert.Contains(t, baseline, typoFinding)
}

func TestReport_SelectorSummary(t *testing.T) {
	report := check.Report{Findings: []check.Finding{
		{From: "a", To: "b", Reason: "r"},
		unpinnedImage("c", "d"),
		emptySelector("e\x1b[2K", "f\nERROR"),
	}}

	assert.Equal(t, `ERROR a -> b (r): not in input
WARN c -> d: image has no fixed tag or digest
WARN e\x1b[2K -> f\nERROR: selects no pods in the input
1 broken reference; 1 unpinned image; 1 empty selector
`, report.Text())
}
