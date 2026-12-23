package dependency_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func brokenChange(name string) dependency.ReferenceChange {
	return dependency.ReferenceChange{
		Reference: "shop/Deployment/api -> shop/ConfigMap/" + name + " (envFrom)",
		Problem:   "not in input",
		Location:  "at app.yaml:3",
		JSON:      map[string]string{"to": name},
	}
}

func fixedChange(name string) dependency.ReferenceChange {
	c := brokenChange(name)
	c.Location = ""
	return c
}

func TestDiff_BrokenText(t *testing.T) {
	added := []dependency.Ref{shopRef("ConfigMap", "c")}
	const brokenA = "! broken reference shop/Deployment/api -> shop/ConfigMap/a (envFrom): not in input\n" +
		"    at app.yaml:3\n"
	const fixedB = "* fixed reference shop/Deployment/api -> shop/ConfigMap/b (envFrom): not in input\n"

	tests := []struct {
		name string
		diff dependency.Diff
		want string
	}{
		{
			name: "after the changes, broken first",
			diff: dependency.Diff{
				AddedNodes: added, AddedLinks: numberedLinks(1),
				Broken: []dependency.ReferenceChange{brokenChange("a")},
				Fixed:  []dependency.ReferenceChange{fixedChange("b")},
			},
			want: "+ resource shop/ConfigMap/c\n" +
				"+ link shop/Deployment/api -> shop/ConfigMap/c00 (envFrom)\n" + brokenA + fixedB +
				"1 resource and 1 link changed; 1 reference broken, 1 fixed\n",
		},
		{
			name: "broken only",
			diff: dependency.Diff{AddedNodes: added, Broken: []dependency.ReferenceChange{brokenChange("a"), brokenChange("a")}},
			want: "+ resource shop/ConfigMap/c\n" + brokenA + brokenA + "1 resource changed; 2 references broken\n",
		},
		{
			name: "fixed only",
			diff: dependency.Diff{AddedNodes: added, Fixed: []dependency.ReferenceChange{fixedChange("b")}},
			want: "+ resource shop/ConfigMap/c\n" + fixedB + "1 resource changed; 1 reference fixed\n",
		},
		{
			name: "no resource or link",
			diff: dependency.Diff{Fixed: []dependency.ReferenceChange{fixedChange("b"), fixedChange("b")}},
			want: fixedB + fixedB + "2 references fixed\n",
		},
		{
			name: "several of both",
			diff: dependency.Diff{
				Broken: []dependency.ReferenceChange{brokenChange("a")},
				Fixed:  []dependency.ReferenceChange{fixedChange("b"), fixedChange("b")},
			},
			want: brokenA + fixedB + fixedB + "1 reference broken, 2 fixed\n",
		},
		{name: "neither", diff: dependency.Diff{AddedNodes: added}, want: "+ resource shop/ConfigMap/c\n1 resource changed\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.False(t, tt.diff.Empty())
			assert.Equal(t, tt.want, tt.diff.Text())
		})
	}
}

func TestDiff_BrokenJSON(t *testing.T) {
	t.Run("the values of pkg/check, in order", func(t *testing.T) {
		d := dependency.Diff{
			Broken: []dependency.ReferenceChange{brokenChange("a"), brokenChange("b")},
			Fixed:  []dependency.ReferenceChange{fixedChange("c")},
		}

		assert.JSONEq(t, `{"schemaVersion":1,"resources":{"added":[],"removed":[],"changed":[]},
			"links":{"added":[],"removed":[]},
			"broken":[{"to":"a"},{"to":"b"}],"fixed":[{"to":"c"}]}`, d.JSON())
	})

	t.Run("empty arrays, not null", func(t *testing.T) {
		out := dependency.Diff{}.JSON()

		assert.Contains(t, out, `"broken": []`)
		assert.Contains(t, out, `"fixed": []`)
	})
}

func TestDiff_BrokenMarkdown(t *testing.T) {
	const head = "<!-- cartographer-diff -->\n"
	const table = "### Broken by this change\n\n| Reference | Problem |\n| --- | --- |\n" +
		"| `shop/Deployment/api -> shop/ConfigMap/a (envFrom)` | `not in input` |\n\n"
	const counts = "### Resources: 0 added, 0 removed, 0 changed · Links: 0 added, 0 removed\n\n"

	tests := []struct {
		name string
		diff dependency.Diff
		want string
	}{
		{
			name: "broken and fixed",
			diff: dependency.Diff{
				Broken: []dependency.ReferenceChange{brokenChange("a")},
				Fixed:  []dependency.ReferenceChange{fixedChange("b")},
			},
			want: head + table + "Fixes 1 broken reference\n\n" + counts,
		},
		{
			name: "broken only",
			diff: dependency.Diff{Broken: []dependency.ReferenceChange{brokenChange("a")}},
			want: head + table + counts,
		},
		{
			name: "fixed only",
			diff: dependency.Diff{Fixed: []dependency.ReferenceChange{fixedChange("b"), fixedChange("c")}},
			want: head + "Fixes 2 broken references\n\n" + counts,
		},
		{
			name: "before the table of changes",
			diff: dependency.Diff{
				AddedNodes: []dependency.Ref{shopRef("ConfigMap", "c")},
				Broken:     []dependency.ReferenceChange{brokenChange("a")},
			},
			want: head + table + "### Resources: 1 added, 0 removed, 0 changed · Links: 0 added, 0 removed\n\n" +
				"| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n" +
				"| + resource | `shop/ConfigMap/c` |  |  |\n",
		},
		{name: "nothing", diff: dependency.Diff{}, want: head + "No dependency changes.\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.diff.Markdown())
		})
	}
}

// brokenRows are the rows of the table of broken references.
func brokenRows(markdown string) []string {
	var rows []string
	for _, l := range strings.Split(markdown, "\n") {
		if strings.HasPrefix(l, "| `") {
			rows = append(rows, l)
		}
	}
	return rows
}

func TestDiff_BrokenMarkdownRowCap(t *testing.T) {
	for _, tt := range []struct {
		broken, rows int
		more         string
	}{
		{broken: 20, rows: 20},
		{broken: 21, rows: 20, more: "|\n\nand 1 more\n\n### Resources"},
	} {
		t.Run(fmt.Sprint(tt.broken), func(t *testing.T) {
			d := dependency.Diff{}
			for i := range tt.broken {
				d.Broken = append(d.Broken, brokenChange(fmt.Sprintf("c%02d", i)))
			}

			out := d.Markdown()

			assert.Len(t, brokenRows(out), tt.rows)
			if tt.more == "" {
				assert.NotContains(t, out, " more\n")
				return
			}
			assert.Contains(t, out, tt.more)
		})
	}
}

// bigDiff has n broken references, added resources and added links, each with a
// name of length bytes.
func bigDiff(n, length int) dependency.Diff {
	d := dependency.Diff{}
	for i := range n {
		name := fmt.Sprintf("%s%04d", strings.Repeat("x", length), i)
		d.Broken = append(d.Broken, brokenChange(name))
		d.Fixed = append(d.Fixed, fixedChange(name))
		d.AddedNodes = append(d.AddedNodes, shopRef("ConfigMap", name))
		d.AddedLinks = append(d.AddedLinks, dependency.Link{
			From: shopRef("Deployment", "api"), To: shopRef("ConfigMap", name), Reason: "envFrom",
		})
	}
	return d
}

func TestDiff_BrokenMarkdownSize(t *testing.T) {
	tests := []struct {
		name   string
		length int
		// The rows shown of each table, and whether the diagram is.
		broken, changes int
		diagram         bool
	}{
		{name: "short names", length: 10, broken: 20, changes: 20, diagram: true},
		{name: "the diagram goes first", length: 700, broken: 20, changes: 20},
		{name: "then changes", length: 2_500, broken: 20, changes: 2},
		{name: "broken are the last", length: 3_500, broken: 16, changes: 0},
		{name: "one row is too long", length: 70_000},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := bigDiff(2_000, tt.length).Markdown()

			assert.Less(t, len(out), 60_000)
			assert.Len(t, brokenRows(out), tt.broken)
			assert.Len(t, tableRows(out), tt.changes)
			assert.Contains(t, out, fmt.Sprintf("\nand %d more\n", 2_000-tt.broken))
			assert.Contains(t, out, fmt.Sprintf("\nand %d more\n", 4_000-tt.changes))
			assert.Contains(t, out, "Fixes 2000 broken references\n")
			if tt.diagram {
				assert.Contains(t, out, "<summary>Diagram of the first 40 of 2000 changed links</summary>")
				return
			}
			assert.True(t, strings.HasSuffix(out, "\nThe diagram is too large to show.\n"))
		})
	}
}

// The limit is on the whole comment, also without a broken reference.
func TestDiff_MarkdownTotalBytesWithoutBroken(t *testing.T) {
	name := strings.Repeat("x", 29_800)
	d := dependency.Diff{AddedLinks: []dependency.Link{
		{From: shopRef("Deployment", "api"), To: shopRef("Secret", name), Reason: "env"},
	}}

	out := d.Markdown()

	assert.Less(t, len(out), 60_000)
	require.Len(t, tableRows(out), 1)
	assert.True(t, strings.HasSuffix(out, "\nThe diagram is too large to show.\n"))
}

func TestDiff_BrokenHostileText(t *testing.T) {
	d := dependency.Diff{Broken: []dependency.ReferenceChange{{
		Reference: "a|b`c<img> @octocat (env)", Problem: "key \"`|\" not in input",
	}}}

	rows := brokenRows(d.Markdown())

	require.Len(t, rows, 1)
	assert.Equal(t, "| `a\\x7cb\\x60c<img> @octocat (env)` | `key \"\\x60\\x7c\" not in input` |", rows[0])
}
