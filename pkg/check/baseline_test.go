package check_test

import (
	"errors"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
)

func TestReadBaseline(t *testing.T) {
	t.Run("reads findings and ignores unknown keys", func(t *testing.T) {
		got, err := check.ReadBaseline(strings.NewReader(`{"schemaVersion": 1, "tool": "x",
			"findings": [{"from": "shop/Deployment/api", "to": "shop/Secret/api-creds", "reason": "envFrom", "note": "y"}]}`))

		require.NoError(t, err)
		assert.Equal(t, []check.Finding{missingSecret}, got)
	})

	t.Run("takes over only the baselined skips", func(t *testing.T) {
		skip := func(why string) string {
			return `{"from": "a", "to": "` + why + `", "reason": "r", "why": "` + why + `"}`
		}
		whys := []string{"excluded", "optional", "unread", "external", "assumed", "annotated", "baselined"}
		skips := make([]string, len(whys))
		for i, why := range whys {
			skips[i] = skip(why)
		}

		got, err := check.ReadBaseline(strings.NewReader(
			`{"schemaVersion": 1, "findings": [], "skipped": [` + strings.Join(skips, ",") + `]}`))

		require.NoError(t, err)
		assert.Equal(t, []check.Finding{{From: "a", To: "baselined", Reason: "r"}}, got)
	})

	t.Run("empty findings", func(t *testing.T) {
		got, err := check.ReadBaseline(strings.NewReader(`{"schemaVersion": 1, "findings": []}`))

		require.NoError(t, err)
		assert.Empty(t, got)
	})

	const notReport = "not a report from check -o json"
	rejected := []struct{ name, input, message string }{
		{"empty file", "", "unexpected end of JSON input"},
		{"invalid JSON", `{"schemaVersion": 1,`, "unexpected end of JSON input"},
		{"trailing data", `{"schemaVersion": 1, "findings": []} x`, "invalid character"},
		{"not an object", `[]`, notReport},
		{"a list of text", `["a"]`, notReport},
		{"findings of another shape", `{"schemaVersion": 1, "findings": ["a"]}`, notReport},
		{"null", `null`, "missing schemaVersion"},
		{"no schemaVersion", `{"findings": []}`, "missing schemaVersion"},
		{"later schemaVersion", `{"schemaVersion": 2, "findings": []}`, "unsupported schemaVersion 2, want 1"},
		{"schemaVersion as text", `{"schemaVersion": "1", "findings": []}`, notReport},
		{"no findings", `{"schemaVersion": 1}`, "missing findings array"},
		{"null findings", `{"schemaVersion": 1, "findings": null}`, "missing findings array"},
		{"findings not an array", `{"schemaVersion": 1, "findings": {}}`, notReport},
		{"empty finding", `{"schemaVersion": 1, "findings": [{}]}`, "needs all three"},
		{"finding without from", `{"schemaVersion": 1, "findings": [{"to": "b", "reason": "r"}]}`, "needs all three"},
		{"finding without to", `{"schemaVersion": 1, "findings": [{"from": "a", "reason": "r"}]}`, "needs all three"},
		{"finding without reason", `{"schemaVersion": 1, "findings": [{"from": "a", "to": "b"}]}`, "needs all three"},
		{"baselined skip without to", `{"schemaVersion": 1, "findings": [],
			"skipped": [{"from": "a", "reason": "r", "why": "baselined"}]}`, "needs all three"},
		{"skipped not an array", `{"schemaVersion": 1, "findings": [], "skipped": 7}`, notReport},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			got, err := check.ReadBaseline(strings.NewReader(tt.input))

			require.ErrorContains(t, err, "read baseline: ")
			require.ErrorContains(t, err, tt.message)
			assert.Nil(t, got)
		})
	}

	t.Run("another shape is neither quoted nor described in Go", func(t *testing.T) {
		_, err := check.ReadBaseline(strings.NewReader(`{"schemaVersion": 1, "findings": "hunter2"}`))

		assert.EqualError(t, err, "read baseline: "+notReport)
	})

	t.Run("an incomplete entry is quoted", func(t *testing.T) {
		const hostile, quoted = `"a\n\u001b[2K"`, `"a\n\x1b[2K"`
		for _, tt := range []struct{ entry, message string }{
			{`{"from": ` + hostile + `}`, `from ` + quoted + `, to "", reason ""`},
			{`{"to": ` + hostile + `}`, `from "", to ` + quoted + `, reason ""`},
			{`{"reason": ` + hostile + `}`, `from "", to "", reason ` + quoted},
		} {
			_, err := check.ReadBaseline(strings.NewReader(`{"schemaVersion": 1, "findings": [` + tt.entry + `]}`))

			assert.ErrorContains(t, err, tt.message)
		}
	})

	t.Run("failed read", func(t *testing.T) {
		cause := errors.New("disk gone")

		_, err := check.ReadBaseline(iotest.ErrReader(cause))

		assert.ErrorIs(t, err, cause)
	})
}

func TestReadBaseline_RoundTrip(t *testing.T) {
	g := build(t, shop)
	opts := check.Options{AssumeExists: patterns(t, "Secret/regcred")}
	first := check.Run(g, opts)
	require.NotEmpty(t, first.Findings)

	baseline, err := check.ReadBaseline(strings.NewReader(first.JSON()))
	require.NoError(t, err)
	opts.Baseline = baseline
	second := check.Run(g, opts)

	assert.Empty(t, second.Findings)
	assert.Zero(t, second.Stale)
	assert.Len(t, second.Skipped, len(first.Skipped)+len(first.Findings))
}

func TestReadBaseline_ReportWrittenWithABaselineReplacesIt(t *testing.T) {
	pod := func(secrets ...string) string {
		volumes := make([]string, len(secrets))
		for i, s := range secrets {
			volumes[i] = "{name: " + s + ", secret: {secretName: " + s + "}}"
		}
		return `
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: shop}
spec:
  volumes: [` + strings.Join(volumes, ", ") + `]
`
	}
	finding := func(secret string) check.Finding {
		return check.Finding{From: "shop/Pod/api", To: "shop/Secret/" + secret, Reason: "volume"}
	}
	g := build(t, pod("b", "c"))

	first := check.Run(g, check.Options{Baseline: []check.Finding{finding("a"), finding("b")}})
	assertFindings(t, first, finding("c"))
	assertSkips(t, first, check.Skip{Finding: finding("b"), Why: "baselined"})
	require.Equal(t, 1, first.Stale)

	baseline, err := check.ReadBaseline(strings.NewReader(first.JSON()))
	require.NoError(t, err)
	assert.ElementsMatch(t, []check.Finding{finding("b"), finding("c")}, baseline)
	second := check.Run(g, check.Options{Baseline: baseline})

	assertFindings(t, second)
	assert.Zero(t, second.Stale)
}

func TestReadBaseline_OtherSkipsAreNotTakenOver(t *testing.T) {
	g := build(t, `
apiVersion: v1
kind: Pod
metadata:
  name: api
  namespace: shop
  annotations: {cartographer/ignore-missing: "Secret/tls: cert-manager"}
spec:
  volumes:
    - {name: a, secret: {secretName: tls}}
    - {name: b, secret: {secretName: flags, optional: true}}
`)
	report := check.Run(g, check.Options{})
	require.Len(t, report.Skipped, 2)

	baseline, err := check.ReadBaseline(strings.NewReader(report.JSON()))

	require.NoError(t, err)
	assert.Empty(t, baseline)
}

func TestReadBaseline_Keys(t *testing.T) {
	g := build(t, envPod("key: K"), object("Secret", "data: {a: eA==}"))
	finding := missingKey("env", "Secret", "K")

	t.Run("a report with keys is read back", func(t *testing.T) {
		baseline, err := check.ReadBaseline(strings.NewReader(check.Run(g, check.Options{}).JSON()))
		require.NoError(t, err)
		require.Equal(t, []check.Finding{finding}, baseline)

		report := check.Run(g, check.Options{Baseline: baseline})

		assertOutcome(t, report, finding, "baselined")
		assert.Zero(t, report.Stale)
		again, err := check.ReadBaseline(strings.NewReader(report.JSON()))
		require.NoError(t, err)
		assert.Equal(t, baseline, again)
	})

	t.Run("an entry for a key that is there again is stale", func(t *testing.T) {
		report := check.Run(g, check.Options{Baseline: []check.Finding{finding, missingKey("env", "Secret", "gone")}})

		assert.Equal(t, 1, report.Stale)
	})

	t.Run("an entry without a key is not one about a key", func(t *testing.T) {
		old, err := check.ReadBaseline(strings.NewReader(`{"schemaVersion": 1, "findings": [
			{"from": "shop/Pod/api", "to": "shop/Secret/cfg", "reason": "env"}]}`))
		require.NoError(t, err)

		missing := check.Run(build(t, envPod("key: K")), check.Options{Baseline: old})
		lacking := check.Run(g, check.Options{Baseline: old})

		assertOutcome(t, missing, check.Finding{From: finding.From, To: finding.To, Reason: "env"}, "baselined")
		assert.Zero(t, missing.Stale)
		assertOutcome(t, lacking, finding, "")
		assert.Equal(t, 1, lacking.Stale)
	})
}

func TestReport_Lost(t *testing.T) {
	entry := func(to, reason string) check.Finding {
		return check.Finding{From: "shop/Deployment/api", To: to, Reason: reason}
	}
	found, baselined, excluded := entry("found", "envFrom"), entry("baselined", "envFrom"), entry("excluded", "envFrom")
	report := check.Report{
		Findings: []check.Finding{found},
		Skipped:  []check.Skip{{Finding: baselined, Why: "baselined"}, {Finding: excluded, Why: "excluded"}},
	}

	tests := []struct {
		name     string
		baseline []check.Finding
		want     int
	}{
		{name: "no entries"},
		{name: "a finding and a baselined skip", baseline: []check.Finding{found, baselined, baselined}},
		{name: "a skip that no baseline took", baseline: []check.Finding{excluded}, want: 1},
		{name: "an entry that the report lacks", baseline: []check.Finding{entry("gone", "envFrom"), found}, want: 1},
		{name: "another reason", baseline: []check.Finding{entry("found", "volume")}, want: 1},
		{name: "another key", baseline: []check.Finding{{From: found.From, To: found.To, Reason: found.Reason, Key: "k"}},
			want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, report.Lost(tt.baseline))
		})
	}
}
