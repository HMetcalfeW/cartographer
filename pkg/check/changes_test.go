package check_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

func changeFinding(to, key string) check.Finding {
	return check.Finding{From: "shop/Deployment/api", To: "shop/ConfigMap/" + to, Reason: "env", Key: key}
}

// references are the sentences of changes, as Text joins them.
func references(changes []dependency.ReferenceChange) []string {
	var out []string
	for _, c := range changes {
		out = append(out, c.Reference+": "+c.Problem)
	}
	return out
}

func TestChanges(t *testing.T) {
	skip := func(why string, f check.Finding) check.Report {
		return check.Report{Skipped: []check.Skip{{Finding: f, Why: why}}}
	}
	found := func(findings ...check.Finding) check.Report { return check.Report{Findings: findings} }
	gone := changeFinding("gone", "")
	const sentence = "shop/Deployment/api -> shop/ConfigMap/gone (env): not in input"

	tests := []struct {
		name          string
		before, after check.Report
		renamed       map[string]string
		broken, fixed []string
	}{
		{name: "nothing on either side"},
		{name: "new finding", after: found(gone), broken: []string{sentence}},
		{name: "finding on both sides", before: found(gone), after: found(gone)},
		{name: "finding that is gone", before: found(gone), fixed: []string{sentence}},
		{name: "skipped as external before", before: skip("external", gone), after: found(gone)},
		{name: "skipped as optional before", before: skip("optional", gone), after: found(gone), broken: []string{sentence}},
		{name: "skipped as annotated before", before: skip("annotated", gone), after: found(gone), broken: []string{sentence}},
		{name: "skipped as created before", before: skip("created", gone), after: found(gone), broken: []string{sentence}},
		{name: "skipped as external after", before: found(gone), after: skip("external", gone)},
		{name: "skipped as created after", before: found(gone), after: skip("created", gone)},
		{name: "skipped as annotated after", before: found(gone), after: skip("annotated", gone)},
		{name: "skipped as optional after", before: found(gone), after: skip("optional", gone)},
		{
			name:   "skipped after but never found",
			before: skip("annotated", gone), after: skip("annotated", gone),
		},
		{
			name:   "another key of the same object",
			before: found(changeFinding("cfg", "a")), after: found(changeFinding("cfg", "b")),
			broken: []string{`shop/Deployment/api -> shop/ConfigMap/cfg (env): key "b" not in input`},
			fixed:  []string{`shop/Deployment/api -> shop/ConfigMap/cfg (env): key "a" not in input`},
		},
		{
			name:   "a renamed target",
			before: found(changeFinding("cfg-old", "a")), after: found(changeFinding("cfg-new", "a")),
			renamed: map[string]string{"shop/ConfigMap/cfg-old": "shop/ConfigMap/cfg-new"},
		},
		{
			name:    "a renamed consumer",
			before:  found(check.Finding{From: "old", To: "t", Reason: "env"}),
			after:   found(check.Finding{From: "new", To: "t", Reason: "env"}),
			renamed: map[string]string{"old": "new"},
		},
		{
			name:    "an external skip of a renamed target",
			before:  skip("external", changeFinding("cfg-old", "")),
			after:   found(changeFinding("cfg-new", "")),
			renamed: map[string]string{"shop/ConfigMap/cfg-old": "shop/ConfigMap/cfg-new"},
		},
		{
			name:    "the old name still used after",
			before:  found(),
			after:   found(changeFinding("cfg-old", "")),
			renamed: map[string]string{"shop/ConfigMap/cfg-old": "shop/ConfigMap/cfg-new"},
			broken:  []string{"shop/Deployment/api -> shop/ConfigMap/cfg-old (env): not in input"},
		},
		{
			name:    "a fixed finding of a renamed target has its new name",
			before:  found(changeFinding("cfg-old", "a")),
			renamed: map[string]string{"shop/ConfigMap/cfg-old": "shop/ConfigMap/cfg-new"},
			fixed:   []string{`shop/Deployment/api -> shop/ConfigMap/cfg-new (env): key "a" not in input`},
		},
		{
			name:   "order of each report",
			before: found(changeFinding("z", ""), changeFinding("a", "")),
			after:  found(changeFinding("y", ""), changeFinding("b", "")),
			broken: []string{
				"shop/Deployment/api -> shop/ConfigMap/y (env): not in input",
				"shop/Deployment/api -> shop/ConfigMap/b (env): not in input",
			},
			fixed: []string{
				"shop/Deployment/api -> shop/ConfigMap/z (env): not in input",
				"shop/Deployment/api -> shop/ConfigMap/a (env): not in input",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := check.Changes(tt.before, tt.after, tt.renamed)

			assert.Equal(t, tt.broken, references(broken))
			assert.Equal(t, tt.fixed, references(fixed))
		})
	}
}

// entry is what check -o json writes for the only finding of r.
func entry(t *testing.T, r check.Report) string {
	t.Helper()
	var doc struct {
		Findings []json.RawMessage `json:"findings"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.JSON()), &doc))
	require.Len(t, doc.Findings, 1)
	return string(doc.Findings[0])
}

func TestChanges_Entry(t *testing.T) {
	report := check.Report{
		Findings: []check.Finding{changeFinding("cfg", "a")},
		Sources: map[string]parser.Source{
			"shop/Deployment/api": {File: "app.yaml", Line: 7, Template: "chart/templates/api.yaml"},
		},
	}

	t.Run("broken has the location of after", func(t *testing.T) {
		before := check.Report{Sources: map[string]parser.Source{"shop/Deployment/api": {File: "old.yaml", Line: 1}}}
		broken, fixed := check.Changes(before, report, nil)

		assert.Empty(t, fixed)
		require.Len(t, broken, 1)
		assert.Equal(t, "at app.yaml:7 (chart/templates/api.yaml)", broken[0].Location)
		data, err := json.Marshal(broken[0].JSON)
		require.NoError(t, err)
		assert.JSONEq(t, entry(t, report), string(data))
	})

	t.Run("fixed has no location", func(t *testing.T) {
		broken, fixed := check.Changes(report, check.Report{Sources: report.Sources}, nil)

		assert.Empty(t, broken)
		require.Len(t, fixed, 1)
		assert.Empty(t, fixed[0].Location)
		data, err := json.Marshal(fixed[0].JSON)
		require.NoError(t, err)
		assert.JSONEq(t, `{"from":"shop/Deployment/api","to":"shop/ConfigMap/cfg","reason":"env","key":"a"}`,
			string(data))
	})
}

func TestChanges_Printable(t *testing.T) {
	after := check.Report{
		Findings: []check.Finding{{From: "shop/Deployment/a\n! x", To: "shop/Secret/s\x1b[2J", Reason: "env", Key: "k: v\r"}},
		Sources:  map[string]parser.Source{"shop/Deployment/a\n! x": {File: "f\n.yaml", Line: 2}},
	}

	broken, _ := check.Changes(check.Report{}, after, nil)

	require.Len(t, broken, 1)
	assert.Equal(t, `shop/Deployment/a\n! x -> shop/Secret/s\x1b[2J (env)`, broken[0].Reference)
	assert.Equal(t, `key "k: v\r" not in input`, broken[0].Problem)
	assert.Equal(t, `at f\n.yaml:2`, broken[0].Location)
	assert.NotContains(t, strings.Join(references(broken), ""), "\n")
}
