package dependency_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	diffBeforeYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          env:
            - name: KEY
              valueFrom: {secretKeyRef: {name: api-legacy, key: k}}
---
apiVersion: v1
kind: Secret
metadata: {name: api-legacy, namespace: shop}
`
	diffAfterYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          envFrom:
            - configMapRef: {name: api-flags}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: api-flags, namespace: shop}
`
)

func shopRef(kind, name string) dependency.Ref {
	r := dependency.Ref{Namespace: "shop", Name: name}
	r.Kind = kind
	return r
}

func declaredNodes(refs ...dependency.Ref) []dependency.Node {
	nodes := make([]dependency.Node, len(refs))
	for i, r := range refs {
		nodes[i] = dependency.Node{Ref: r, Declared: true}
	}
	return nodes
}

func edge(from, to dependency.Ref, reasons ...string) dependency.Edge {
	e := dependency.Edge{From: from, To: to}
	for _, name := range reasons {
		e.Reasons = append(e.Reasons, dependency.Reason{Name: name})
	}
	return e
}

func sampleDiff(t *testing.T) dependency.Diff {
	t.Helper()
	return dependency.Compare(
		buildYAML(t, diffBeforeYAML, dependency.Options{}),
		buildYAML(t, diffAfterYAML, dependency.Options{}),
	)
}

// numberedLinks returns n links from one Deployment to ConfigMaps c00, c01, ...
func numberedLinks(n int) []dependency.Link {
	links := make([]dependency.Link, n)
	for i := range links {
		links[i] = dependency.Link{
			From:   shopRef("Deployment", "api"),
			To:     shopRef("ConfigMap", fmt.Sprintf("c%02d", i)),
			Reason: "envFrom",
		}
	}
	return links
}

// mermaidLines returns the lines inside the Mermaid fence of a Markdown diff.
func mermaidLines(t *testing.T, markdown string) []string {
	t.Helper()
	_, rest, found := strings.Cut(markdown, "\n```mermaid\n")
	require.True(t, found, "no Mermaid block")
	block, after, found := strings.Cut(rest, "\n```\n")
	require.True(t, found, "Mermaid block is not closed")
	require.Equal(t, "\n</details>\n", after)
	return strings.Split(block, "\n")
}

func countContaining(lines []string, part string) int {
	n := 0
	for _, l := range lines {
		if strings.Contains(l, part) {
			n++
		}
	}
	return n
}

func tableRows(markdown string) []string {
	var rows []string
	for _, l := range strings.Split(markdown, "\n") {
		if strings.HasPrefix(l, "| + ") || strings.HasPrefix(l, "| - ") ||
			strings.HasPrefix(l, "| ~ ") || strings.HasPrefix(l, "| needs it ") {
			rows = append(rows, l)
		}
	}
	return rows
}

func TestCompare(t *testing.T) {
	api, cfg := shopRef("Deployment", "api"), shopRef("ConfigMap", "cfg")
	secret := shopRef("Secret", "key")
	withEdge := func(reasons ...dependency.Reason) *dependency.Graph {
		return &dependency.Graph{
			Nodes: declaredNodes(api, cfg),
			Edges: []dependency.Edge{{From: api, To: cfg, Reasons: reasons}},
		}
	}
	undeclared := &dependency.Graph{
		Nodes: append(declaredNodes(api), dependency.Node{Ref: secret}),
		Edges: []dependency.Edge{edge(api, secret, "env")},
	}

	tests := []struct {
		name          string
		before, after *dependency.Graph
		want          dependency.Diff
	}{
		{name: "both nil"},
		{name: "nil and empty", after: &dependency.Graph{}},
		{name: "empty and nil", before: &dependency.Graph{}},
		{
			name:   "identical",
			before: withEdge(dependency.Reason{Name: "env"}),
			after:  withEdge(dependency.Reason{Name: "env"}),
		},
		{
			name:   "only optional changes",
			before: withEdge(dependency.Reason{Name: "env"}),
			after:  withEdge(dependency.Reason{Name: "env", Optional: true}),
		},
		{name: "undeclared node on both sides", before: undeclared, after: undeclared},
		{
			name:  "everything added to nothing",
			after: withEdge(dependency.Reason{Name: "env"}),
			want: dependency.Diff{
				AddedNodes: []dependency.Ref{cfg, api},
				AddedLinks: []dependency.Link{{From: api, To: cfg, Reason: "env"}},
			},
		},
		{
			name:   "everything removed",
			before: withEdge(dependency.Reason{Name: "env"}),
			after:  &dependency.Graph{},
			want: dependency.Diff{
				RemovedNodes: []dependency.Ref{cfg, api},
				RemovedLinks: []dependency.Link{{From: api, To: cfg, Reason: "env"}},
			},
		},
		{
			name:   "one reason of an edge replaced",
			before: withEdge(dependency.Reason{Name: "env"}, dependency.Reason{Name: "volume"}),
			after:  withEdge(dependency.Reason{Name: "envFrom"}, dependency.Reason{Name: "volume"}),
			want: dependency.Diff{
				AddedLinks:   []dependency.Link{{From: api, To: cfg, Reason: "envFrom"}},
				RemovedLinks: []dependency.Link{{From: api, To: cfg, Reason: "env"}},
			},
		},
		{
			name:   "an undeclared node is no resource, its link counts",
			before: &dependency.Graph{Nodes: declaredNodes(api)},
			after:  undeclared,
			want:   dependency.Diff{AddedLinks: []dependency.Link{{From: api, To: secret, Reason: "env"}}},
		},
		{
			name:   "a referenced node that becomes declared is added",
			before: undeclared,
			after: &dependency.Graph{
				Nodes: declaredNodes(api, secret),
				Edges: undeclared.Edges,
			},
			want: dependency.Diff{AddedNodes: []dependency.Ref{secret}},
		},
		{
			name:   "a declared node that is only referenced is removed",
			before: &dependency.Graph{Nodes: declaredNodes(api, secret), Edges: undeclared.Edges},
			after:  undeclared,
			want:   dependency.Diff{RemovedNodes: []dependency.Ref{secret}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := dependency.Compare(tt.before, tt.after)

			assert.Equal(t, tt.want, d)
			assert.Equal(t, assert.ObjectsAreEqual(dependency.Diff{}, tt.want), d.Empty())
		})
	}
}

func TestCompare_SortedByID(t *testing.T) {
	// Given in reverse, and enough of them that map order cannot pass.
	var refs []dependency.Ref
	var edges []dependency.Edge
	var links []dependency.Link
	for i := 9; i >= 0; i-- {
		refs = append(refs, shopRef("ConfigMap", fmt.Sprintf("c%d", i)))
	}
	a, b := shopRef("Deployment", "a"), shopRef("Deployment", "b")
	for _, from := range []dependency.Ref{b, a} {
		for _, to := range refs {
			edges = append(edges, edge(from, to, "volume", "env"))
		}
	}
	g := &dependency.Graph{Nodes: declaredNodes(append(refs, b, a)...), Edges: edges}

	wantRefs := slices.Clone(refs)
	slices.Reverse(wantRefs)
	wantRefs = append(wantRefs, a, b)
	for _, from := range []dependency.Ref{a, b} {
		for i := range 10 {
			for _, reason := range []string{"env", "volume"} {
				links = append(links, dependency.Link{From: from, To: wantRefs[i], Reason: reason})
			}
		}
	}

	added := dependency.Compare(nil, g)
	removed := dependency.Compare(g, nil)

	assert.Equal(t, wantRefs, added.AddedNodes)
	assert.Equal(t, links, added.AddedLinks)
	assert.Equal(t, wantRefs, removed.RemovedNodes)
	assert.Equal(t, links, removed.RemovedLinks)
}

func TestDiff_Text(t *testing.T) {
	t.Run("added and removed", func(t *testing.T) {
		assert.Equal(t, lines(
			"+ resource shop/ConfigMap/api-flags",
			"- resource shop/Secret/api-legacy",
			"~ resource shop/Deployment/api",
			"+ link shop/Deployment/api -> shop/ConfigMap/api-flags (envFrom)",
			"- link shop/Deployment/api -> shop/Secret/api-legacy (env)",
			"3 resources and 2 links changed",
		), sampleDiff(t).Text())
	})

	ref := shopRef("ConfigMap", "c")
	tests := []struct {
		name    string
		diff    dependency.Diff
		summary string
	}{
		{
			name:    "one resource and two links",
			diff:    dependency.Diff{AddedNodes: []dependency.Ref{ref}, RemovedLinks: numberedLinks(2)},
			summary: "1 resource and 2 links changed",
		},
		{name: "links only", diff: dependency.Diff{AddedLinks: numberedLinks(2)}, summary: "2 links changed"},
		{name: "one link", diff: dependency.Diff{RemovedLinks: numberedLinks(1)}, summary: "1 link changed"},
		{name: "resources only", diff: dependency.Diff{RemovedNodes: []dependency.Ref{ref}}, summary: "1 resource changed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.True(t, strings.HasSuffix(tt.diff.Text(), "\n"+tt.summary+"\n"), tt.diff.Text())
		})
	}

	t.Run("nothing changed", func(t *testing.T) {
		g := buildYAML(t, diffBeforeYAML, dependency.Options{})

		assert.Empty(t, dependency.Compare(g, g).Text())
		assert.Empty(t, dependency.Diff{}.Text())
	})
}

func TestDiff_JSON(t *testing.T) {
	t.Run("added and removed", func(t *testing.T) {
		assert.JSONEq(t, `{
			"schemaVersion": 1,
			"resources": {"added": ["shop/ConfigMap/api-flags"], "removed": ["shop/Secret/api-legacy"],
				"changed": [{"id": "shop/Deployment/api", "neededBy": []}]},
			"links": {
				"added": [{"from": "shop/Deployment/api", "to": "shop/ConfigMap/api-flags", "reason": "envFrom"}],
				"removed": [{"from": "shop/Deployment/api", "to": "shop/Secret/api-legacy", "reason": "env"}]
			},
			"broken": [],
			"fixed": []
		}`, sampleDiff(t).JSON())
	})

	t.Run("nothing changed has empty arrays", func(t *testing.T) {
		g := buildYAML(t, diffBeforeYAML, dependency.Options{})

		assert.JSONEq(t, `{
			"schemaVersion": 1,
			"resources": {"added": [], "removed": [], "changed": []},
			"links": {"added": [], "removed": []},
			"broken": [],
			"fixed": []
		}`, dependency.Compare(g, g).JSON())
	})
}

func TestDiff_Markdown(t *testing.T) {
	t.Run("added and removed", func(t *testing.T) {
		assert.Equal(t, lines(
			"<!-- cartographer-diff -->",
			"### Resources: 1 added, 1 removed, 1 changed · Links: 1 added, 1 removed",
			"",
			"| Change | Resource | Depends on | Reason |",
			"| --- | --- | --- | --- |",
			"| + resource | `shop/ConfigMap/api-flags` |  |  |",
			"| - resource | `shop/Secret/api-legacy` |  |  |",
			"| ~ resource | `shop/Deployment/api` |  |  |",
			"| + link | `shop/Deployment/api` | `shop/ConfigMap/api-flags` | `envFrom` |",
			"| - link | `shop/Deployment/api` | `shop/Secret/api-legacy` | `env` |",
			"",
			"<details>",
			"<summary>Diagram of the changed links</summary>",
			"",
			"```mermaid",
			"flowchart LR",
			`    n1["shop/ConfigMap/api-flags"]`,
			`    n2["shop/Deployment/api"]`,
			`    n3["shop/Secret/api-legacy"]`,
			`    n2 --> |"envFrom"| n1`,
			`    n2 -.-> |"env"| n3`,
			"```",
			"",
			"</details>",
		), sampleDiff(t).Markdown())
	})

	t.Run("resources only have no diagram", func(t *testing.T) {
		out := dependency.Diff{AddedNodes: []dependency.Ref{shopRef("ConfigMap", "c")}}.Markdown()

		assert.Contains(t, out, "### Resources: 1 added, 0 removed, 0 changed · Links: 0 added, 0 removed\n")
		assert.NotContains(t, out, "<details>")
		assert.NotContains(t, out, "mermaid")
	})

	t.Run("nothing changed", func(t *testing.T) {
		g := buildYAML(t, diffBeforeYAML, dependency.Options{})

		assert.Equal(t, lines("<!-- cartographer-diff -->", "No dependency changes."),
			dependency.Compare(g, g).Markdown())
	})
}

func TestDiff_MarkdownTableCap(t *testing.T) {
	resources := []dependency.Ref{shopRef("ConfigMap", "a"), shopRef("ConfigMap", "b")}

	tests := []struct {
		links, rows int
		more        string
	}{
		{links: 18, rows: 20},
		{links: 19, rows: 20, more: "and 1 more"},
		{links: 43, rows: 20, more: "and 25 more"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d changes", tt.links+len(resources)), func(t *testing.T) {
			out := dependency.Diff{AddedNodes: resources, AddedLinks: numberedLinks(tt.links)}.Markdown()

			assert.Len(t, tableRows(out), tt.rows)
			if tt.more == "" {
				assert.NotContains(t, out, " more\n")
				return
			}
			assert.Contains(t, out, "|\n\n"+tt.more+"\n")
		})
	}
}

func TestDiff_MarkdownDiagramCap(t *testing.T) {
	tests := []struct {
		name            string
		added, removed  int
		solid, dotted   int
		nodes           int
		expectedSummary string
	}{
		{name: "at the cap", added: 40, solid: 40, nodes: 41, expectedSummary: "Diagram of the changed links"},
		{name: "over the cap", added: 41, solid: 40, nodes: 41, expectedSummary: "Diagram of the first 40 of 41 changed links"},
		{
			name: "added come first", added: 30, removed: 15, solid: 30, dotted: 10, nodes: 31,
			expectedSummary: "Diagram of the first 40 of 45 changed links",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := dependency.Diff{AddedLinks: numberedLinks(tt.added), RemovedLinks: numberedLinks(tt.removed)}
			out := d.Markdown()
			block := mermaidLines(t, out)

			assert.Equal(t, tt.solid, countContaining(block, " --> "))
			assert.Equal(t, tt.dotted, countContaining(block, " -.-> "))
			assert.Equal(t, tt.nodes, countContaining(block, `["`))
			assert.Contains(t, out, "<summary>"+tt.expectedSummary+"</summary>")
		})
	}
}

// TestDiff_HostileNames gives names and a reason that try to add a line, send a
// control sequence or write markup.
func TestDiff_HostileNames(t *testing.T) {
	from := shopRef("ConfigMap", "a\n- resource x\x1b[2J\u202e")
	to := shopRef("Secret", "b|c`d<img src=x>&amp; @octocat [l](http://e.example) \"q\"\r\n")
	d := dependency.Diff{
		AddedNodes: []dependency.Ref{from, to},
		AddedLinks: []dependency.Link{{From: from, To: to, Reason: "r\n\x1b|`\"<b>@team"}},
	}

	const (
		printedFrom   = `shop/ConfigMap/a\n- resource x\x1b[2J\u202e`
		printedTo     = "shop/Secret/b|c`d<img src=x>&amp; @octocat [l](http://e.example) \"q\"\\r\\n"
		printedReason = "r\\n\\x1b|`\"<b>@team"
	)

	t.Run("text", func(t *testing.T) {
		assert.Equal(t, lines(
			"+ resource "+printedFrom,
			"+ resource "+printedTo,
			"+ link "+printedFrom+" -> "+printedTo+" ("+printedReason+")",
			"2 resources and 1 link changed",
		), d.Text())
	})

	t.Run("JSON escapes unprintable runes and decodes to the names", func(t *testing.T) {
		type link struct{ From, To, Reason string }
		var doc struct {
			Resources struct{ Added []string }
			Links     struct{ Added []link }
		}
		require.NoError(t, json.Unmarshal([]byte(d.JSON()), &doc))

		assert.Equal(t, []string{from.ID(), to.ID()}, doc.Resources.Added)
		assert.Equal(t, []link{{From: from.ID(), To: to.ID(), Reason: d.AddedLinks[0].Reason}},
			doc.Links.Added)
		assert.NotContains(t, d.JSON(), "\x1b")
		assert.NotContains(t, d.JSON(), "\u202e")
		assert.Contains(t, d.JSON(), `\u202e`)
	})

	const (
		cellTo     = `shop/Secret/b\x7cc\x60d<img src=x>&amp; @octocat [l](http://e.example) "q"\r\n`
		cellReason = `r\n\x1b\x7c\x60"<b>@team`
	)

	t.Run("Markdown table", func(t *testing.T) {
		out := d.Markdown()
		rows := tableRows(out)

		assert.Equal(t, []string{
			"| + resource | `" + printedFrom + "` |  |  |",
			"| + resource | `" + cellTo + "` |  |  |",
			"| + link | `" + printedFrom + "` | `" + cellTo + "` | `" + cellReason + "` |",
		}, rows)
		codeSpan := regexp.MustCompile("`[^`]*`")
		for _, row := range rows {
			assert.Equal(t, 5, strings.Count(row, "|"), row)
			bare := codeSpan.ReplaceAllString(row, "")
			assert.NotRegexp(t, "[`<&@\\[\\]()\\\\]|://", bare, row)
		}
	})

	t.Run("Markdown diagram", func(t *testing.T) {
		out := d.Markdown()

		assert.Equal(t, []string{
			"flowchart LR",
			`    n1["shop/ConfigMap/a#92;n- resource x#92;x1b[2J#92;u202e"]`,
			`    n2["shop/Secret/b|c#96;d#lt;img src=x#gt;#38;amp; @octocat [l](http://e.example) #quot;q#quot;#92;r#92;n"]`,
			`    n1 --> |"r#92;n#92;x1b|#96;#quot;#lt;b#gt;@team"| n2`,
		}, mermaidLines(t, out))
		assert.NotContains(t, out, "\x1b")
		assert.NotContains(t, out, "\u202e")
		assert.NotContains(t, out, "\n- resource x")
	})
}

func TestDiff_FromManifestsUndeclared(t *testing.T) {
	const pod = `
apiVersion: v1
kind: Pod
metadata: {name: web}
spec: {serviceAccountName: missing}
`
	g := buildYAML(t, pod, dependency.Options{})
	require.Equal(t, []string{"default/ServiceAccount/missing"}, nodeIDs(g, false))

	t.Run("on both sides", func(t *testing.T) {
		d := dependency.Compare(g, buildYAML(t, pod, dependency.Options{}))

		assert.True(t, d.Empty())
		assert.Empty(t, d.Text())
		assert.NotContains(t, d.JSON(), "missing")
		assert.Equal(t, lines("<!-- cartographer-diff -->", "No dependency changes."), d.Markdown())
	})

	t.Run("on one side", func(t *testing.T) {
		d := dependency.Compare(nil, g)

		assert.Equal(t, lines(
			"+ resource default/Pod/web",
			"+ link default/Pod/web -> default/ServiceAccount/missing (serviceAccount)",
			"1 resource and 1 link changed",
		), d.Text())
		assert.NotContains(t, d.Markdown(), "| + resource | `default/ServiceAccount/missing`")
	})
}

// TestDiff_DiagramLabels gives names that Mermaid would read as a directive,
// Markdown, HTML or an entity.
func TestDiff_DiagramLabels(t *testing.T) {
	tests := []struct{ name, namespace, label string }{
		{
			name:      "directive",
			namespace: "%%{init: {'theme':'forest'}}%%x",
			label:     "#37;#37;{init: {'theme':'forest'}}#37;#37;x",
		},
		{name: "leading backtick", namespace: "`**x", label: "#96;**x"},
		{name: "open directive", namespace: "%%{a: ", label: "#37;#37;{a: "},
		{name: "HTML", namespace: `<a href=//e.example>x</a>`, label: "#lt;a href=//e.example#gt;x#lt;/a#gt;"},
		{name: "written entity", namespace: "#quot;", label: "#35;quot;"},
		{name: "math, backslash and icon", namespace: `$$x$$\n:fa-car`, label: "#92;x24#92;x24x#92;x24#92;x24#92;n#92;x3afa-car"},
		{name: "prefixed icon and one dollar", namespace: "fa:fa-ban$", label: "fa#92;x3afa-ban$"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			from := dependency.Ref{Namespace: tt.namespace, Name: "a"}
			from.Kind = "ConfigMap"
			d := dependency.Diff{AddedLinks: []dependency.Link{
				{From: from, To: shopRef("Secret", "s"), Reason: tt.namespace},
			}}

			block := mermaidLines(t, d.Markdown())

			require.Len(t, block, 4)
			assert.Equal(t, `    n1["`+tt.label+`/ConfigMap/a"]`, block[1])
			assert.Equal(t, `    n1 --> |"`+tt.label+`"| n2`, block[3])
		})
	}

	t.Run("two names cannot make one directive", func(t *testing.T) {
		d := dependency.Diff{AddedLinks: []dependency.Link{
			{From: shopRef("ConfigMap", "a%%{a: "), To: shopRef("Secret", "}%%b"), Reason: "env"},
		}}

		assert.Equal(t, []string{
			"flowchart LR",
			`    n1["shop/ConfigMap/a#37;#37;{a: "]`,
			`    n2["shop/Secret/}#37;#37;b"]`,
			`    n1 --> |"env"| n2`,
		}, mermaidLines(t, d.Markdown()))
	})
}

// TestDiff_DiagramNodesByID has two resources that are printed the same.
func TestDiff_DiagramNodesByID(t *testing.T) {
	from := shopRef("Deployment", "api")
	d := dependency.Diff{AddedLinks: []dependency.Link{
		{From: from, To: shopRef("Secret", "a\nb"), Reason: "env"},
		{From: from, To: shopRef("Secret", `a\nb`), Reason: "env"},
	}}

	assert.Equal(t, []string{
		"flowchart LR",
		`    n1["shop/Deployment/api"]`,
		`    n2["shop/Secret/a#92;nb"]`,
		`    n3["shop/Secret/a#92;nb"]`,
		`    n1 --> |"env"| n2`,
		`    n1 --> |"env"| n3`,
	}, mermaidLines(t, d.Markdown()))
}

// section returns the part of markdown from start up to and including end.
func section(t *testing.T, markdown, start, end string) string {
	t.Helper()
	i := strings.Index(markdown, start)
	require.GreaterOrEqual(t, i, 0, "no %q", start)
	j := strings.Index(markdown[i:], end)
	require.GreaterOrEqual(t, j, 0, "no %q", end)
	return markdown[i : i+j+len(end)]
}

func TestDiff_MarkdownTableBytes(t *testing.T) {
	resource := func(length int) dependency.Ref { return shopRef("ConfigMap", strings.Repeat("x", length)) }
	table := func(markdown string) string {
		return section(t, markdown, "| Change |", "|\n\n") // up to the blank line
	}
	// One resource, then "and 1 more" so that the table ends at a blank line.
	small := resource(1)
	one := dependency.Diff{AddedNodes: []dependency.Ref{small}}.Markdown()
	row := len(tableRows(one)[0]) + 1
	header := strings.Index(one, "| + ") - strings.Index(one, "| Change |")

	// The length of a second name that brings the table to exactly 30,000 bytes.
	fits := 30_000 - header - row - row + 1

	t.Run("at the limit", func(t *testing.T) {
		out := dependency.Diff{AddedNodes: []dependency.Ref{small, resource(fits)}}.Markdown()

		rows := tableRows(out)
		require.Len(t, rows, 2)
		assert.Equal(t, 30_000, header+len(rows[0])+1+len(rows[1])+1)
		assert.NotContains(t, out, " more\n")
	})

	t.Run("one byte over, and no later row takes its place", func(t *testing.T) {
		out := dependency.Diff{AddedNodes: []dependency.Ref{small, resource(fits + 1), small}}.Markdown()

		assert.Len(t, tableRows(out), 1)
		assert.Contains(t, out, "\nand 2 more\n")
		assert.Less(t, len(table(out)), 30_000)
	})

	t.Run("the first row alone is too long", func(t *testing.T) {
		out := dependency.Diff{AddedNodes: []dependency.Ref{resource(30_000)}}.Markdown()

		assert.Empty(t, tableRows(out))
		assert.Contains(t, out, "| --- |\n\nand 1 more\n")
	})
}

func TestDiff_MarkdownDiagramBytes(t *testing.T) {
	// Twenty resources fill the table, so the name is in the diagram only.
	short := make([]dependency.Ref, 20)
	for i := range short {
		short[i] = shopRef("ConfigMap", fmt.Sprintf("c%02d", i))
	}
	linkTo := func(length int) dependency.Diff {
		return dependency.Diff{AddedNodes: short, AddedLinks: []dependency.Link{
			{From: shopRef("Deployment", "api"), To: shopRef("Secret", strings.Repeat("x", length)), Reason: "env"},
		}}
	}
	const tooLarge = "The diagram is too large to show."
	fits := 30_000 - len(section(t, linkTo(1).Markdown(), "<details>", "</details>\n")) + 1

	t.Run("at the limit", func(t *testing.T) {
		out := linkTo(fits).Markdown()

		assert.Len(t, section(t, out, "<details>", "</details>\n"), 30_000)
		assert.NotContains(t, out, tooLarge)
	})

	t.Run("one byte over", func(t *testing.T) {
		out := linkTo(fits + 1).Markdown()

		assert.True(t, strings.HasSuffix(out, "\n\n"+tooLarge+"\n"), "no line in place of the diagram")
		assert.NotContains(t, out, "<details>")
		assert.NotContains(t, out, "mermaid")
	})
}

func TestDiff_MarkdownVeryLongNames(t *testing.T) {
	long := strings.Repeat("<", 20_000)
	d := dependency.Diff{AddedNodes: []dependency.Ref{shopRef("ConfigMap", "a"), shopRef("ConfigMap", long)}}
	for i := range 50 {
		d.RemovedLinks = append(d.RemovedLinks, dependency.Link{
			From: shopRef("Deployment", long), To: shopRef("Secret", fmt.Sprintf("%s%d", long, i)), Reason: long,
		})
	}

	out := d.Markdown()

	assert.Less(t, len(out), 65_536)
	assert.True(t, strings.HasPrefix(out, "<!-- cartographer-diff -->\n"+
		"### Resources: 2 added, 0 removed, 0 changed · Links: 0 added, 50 removed\n"), "marker or counts missing")
	assert.Len(t, tableRows(out), 2)
	assert.Contains(t, out, "\nand 50 more\n")
	assert.Contains(t, out, "\nThe diagram is too large to show.\n")
}

func TestCompare_ByID(t *testing.T) {
	const (
		ingress = `
apiVersion: extensions/v1beta1
kind: Ingress
metadata: {name: web}
spec:
  rules:
    - http:
        paths:
          - backend: {serviceName: web, servicePort: 80}
---
apiVersion: v1
kind: Service
metadata: {name: web}
`
		movedIngress = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  rules:
    - http:
        paths:
          - backend:
              service: {name: web, port: {number: 80}}
---
apiVersion: v1
kind: Service
metadata: {name: web}
`
		deployment = `
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
`
	)
	hpa := func(target string) string {
		return `
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata: {name: web}
spec:
  scaleTargetRef: {` + target + `kind: Deployment, name: web}
`
	}
	compare := func(t *testing.T, before, after string) dependency.Diff {
		t.Helper()
		b, a := buildYAML(t, before, dependency.Options{}), buildYAML(t, after, dependency.Options{})
		require.NotEmpty(t, b.Edges, "no link before")
		require.NotEmpty(t, a.Edges, "no link after")
		return dependency.Compare(b, a)
	}

	t.Run("an Ingress moves between built-in groups", func(t *testing.T) {
		d := compare(t, ingress, movedIngress)

		assert.Equal(t, lines("~ resource default/Ingress/web", "1 resource changed"), d.Text())
	})

	t.Run("a target without apiVersion becomes declared", func(t *testing.T) {
		d := compare(t, hpa(""), hpa("")+deployment)

		assert.Equal(t, lines("+ resource default/Deployment/web", "1 resource changed"), d.Text())
	})

	t.Run("a corrected apiVersion", func(t *testing.T) {
		d := compare(t, hpa("apiVersion: extensions/v1beta1, "), hpa("apiVersion: apps/v1, "))

		assert.Equal(t, lines("~ resource default/HorizontalPodAutoscaler/web", "1 resource changed"), d.Text())
	})

	t.Run("groups outside Kubernetes are different resources", func(t *testing.T) {
		certificate := func(group string) *dependency.Graph {
			return buildYAML(t, "apiVersion: "+group+"/v1\nkind: Certificate\nmetadata: {name: web}\n",
				dependency.Options{})
		}

		d := dependency.Compare(certificate("cert-manager.io"), certificate("example.com"))

		assert.Equal(t, lines(
			"+ resource default/Certificate.example.com/web",
			"- resource default/Certificate.cert-manager.io/web",
			"2 resources changed",
		), d.Text())
	})

	t.Run("two Refs of one graph with one ID", func(t *testing.T) {
		old, current := shopRef("Deployment", "a"), shopRef("Deployment", "a")
		old.Group, current.Group = "extensions", "apps"
		to := shopRef("Secret", "s")
		g := &dependency.Graph{
			Nodes: declaredNodes(old, current),
			Edges: []dependency.Edge{edge(old, to, "env"), edge(current, to, "env")},
		}

		want := dependency.Diff{
			AddedNodes: []dependency.Ref{current},
			AddedLinks: []dependency.Link{{From: current, To: to, Reason: "env"}},
		}
		for range 20 {
			require.Equal(t, want, dependency.Compare(nil, g))
		}
	})
}

// changedObject is a manifest of the object shop/kind/name, with rest after its
// metadata.
func changedObject(apiVersion, kind, name, rest string) string {
	return "apiVersion: " + apiVersion + "\nkind: " + kind +
		"\nmetadata: {name: " + name + ", namespace: shop}\n" + rest + "\n"
}

// manifests joins documents into one input.
func manifests(docs ...string) string { return strings.Join(docs, "---\n") }

func compareYAML(t *testing.T, before, after string) dependency.Diff {
	t.Helper()
	return dependency.Compare(
		buildYAML(t, before, dependency.Options{}),
		buildYAML(t, after, dependency.Options{}),
	)
}

func TestCompare_Changed(t *testing.T) {
	config := func(rest string) string { return changedObject("v1", "ConfigMap", "cfg", rest) }
	annotated := func(annotations string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cfg, namespace: shop" + annotations + "}\n"
	}
	deployment := func(templateMeta string) string {
		return changedObject("apps/v1", "Deployment", "api",
			"spec: {template: {metadata: {"+templateMeta+"}, spec: {containers: [{name: api}]}}}")
	}

	tests := []struct {
		name          string
		before, after string
		changed       bool
	}{
		{name: "ConfigMap data", before: config("data: {a: one}"), after: config("data: {a: two}"), changed: true},
		{
			name:    "Secret stringData",
			before:  changedObject("v1", "Secret", "s", "stringData: {a: one}"),
			after:   changedObject("v1", "Secret", "s", "stringData: {a: two}"),
			changed: true,
		},
		{name: "a top-level field appears", before: config(""), after: config("immutable: true"), changed: true},
		{name: "a top-level field goes", before: config("immutable: true"), after: config(""), changed: true},
		{name: "a top-level null appears", before: config(""), after: config("data: null"), changed: true},
		{
			name:    "pod template annotation",
			before:  deployment("annotations: {checksum/config: one}"),
			after:   deployment("annotations: {checksum/config: two}"),
			changed: true,
		},
		{
			name:    "pod template label",
			before:  deployment("labels: {version: one}"),
			after:   deployment("labels: {version: two}"),
			changed: true,
		},
		{
			name:    "annotation of the object",
			before:  annotated(", annotations: {role: one}"),
			after:   annotated(", annotations: {role: two}"),
			changed: true,
		},
		{name: "first annotation", before: annotated(""), after: annotated(", annotations: {role: one}"), changed: true},
		{
			name:    "annotation beside one that is not a string",
			before:  annotated(", annotations: {on: true, role: one}"),
			after:   annotated(", annotations: {on: true, role: two}"),
			changed: true,
		},
		{
			name:    "apiVersion alone",
			before:  changedObject("autoscaling/v1", "HorizontalPodAutoscaler", "web", ""),
			after:   changedObject("autoscaling/v2", "HorizontalPodAutoscaler", "web", ""),
			changed: true,
		},
		{
			name:    "the second of two declarations",
			before:  manifests(config("data: {a: one}"), config("data: {a: two}")),
			after:   manifests(config("data: {a: one}"), config("data: {a: three}")),
			changed: true,
		},
		{
			name:    "one declaration more",
			before:  config("data: {a: one}"),
			after:   manifests(config("data: {a: one}"), config("data: {a: one}")),
			changed: true,
		},
		{
			name:    "two declarations in another order",
			before:  manifests(config("data: {a: one}"), config("data: {a: two}")),
			after:   manifests(config("data: {a: two}"), config("data: {a: one}")),
			changed: true,
		},
		{name: "label only", before: annotated(", labels: {chart: one}"), after: annotated(", labels: {chart: two}")},
		{
			name:   "other metadata only",
			before: annotated(""),
			after:  annotated(", uid: abc, resourceVersion: '7', generation: 2, finalizers: [x]"),
		},
		{name: "status only", before: config("status: {phase: one}"), after: config("status: {phase: two}")},
		{name: "status appears", before: config(""), after: config("status: {}")},
		{name: "status goes", before: config("status: {}"), after: config("")},
		{name: "no annotations and empty ones", before: annotated(""), after: annotated(", annotations: {}")},
		{name: "no annotations and null", before: annotated(""), after: annotated(", annotations: null")},
		{name: "empty annotations and null", before: annotated(", annotations: {}"), after: annotated(", annotations: null")},
		{
			name:   "keys in another order",
			before: config("data: {a: one, b: two}\nimmutable: true"),
			after:  config("immutable: true\ndata: {b: two, a: one}"),
		},
		{
			name:   "YAML and JSON with numbers",
			before: config("spec: {a: 3, b: 3.5, c: [1000]}"),
			after: `{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "cfg", "namespace": "shop"},
				"spec": {"a": 3.0, "b": 3.5, "c": [1e3]}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := compareYAML(t, tt.before, tt.after)

			if !tt.changed {
				assert.Equal(t, dependency.Diff{}, d)
				assert.True(t, d.Empty())
				return
			}
			require.Len(t, d.ChangedNodes, 1)
			assert.Empty(t, d.ChangedNodes[0].NeededBy)
			assert.Empty(t, d.AddedNodes)
			assert.Empty(t, d.RemovedNodes)
			assert.False(t, d.Empty())
		})
	}

	t.Run("an object on one side only is added or removed, not changed", func(t *testing.T) {
		d := compareYAML(t, config("data: {a: one}"), changedObject("v1", "ConfigMap", "other", ""))

		assert.Len(t, d.AddedNodes, 1)
		assert.Len(t, d.RemovedNodes, 1)
		assert.Empty(t, d.ChangedNodes)
	})

	t.Run("sorted by ID", func(t *testing.T) {
		var before, after []string
		for i := 9; i >= 0; i-- {
			name := fmt.Sprintf("c%d", i)
			before = append(before, changedObject("v1", "ConfigMap", name, "data: {a: one}"))
			after = append(after, changedObject("v1", "ConfigMap", name, "data: {a: two}"))
		}
		d := compareYAML(t, manifests(before...), manifests(after...))

		require.Len(t, d.ChangedNodes, 10)
		for i, n := range d.ChangedNodes {
			assert.Equal(t, fmt.Sprintf("shop/ConfigMap/c%d", i), n.ID())
		}
	})
}

// changedPair changes a ConfigMap that four Deployments read: one that stays the
// same, one that changes, one that NEW adds and one that OLD alone has.
func changedPair() (before, after string) {
	config := func(level string) string {
		return changedObject("v1", "ConfigMap", "cfg", "data: {level: "+level+"}")
	}
	reader := func(name, image, env string) string {
		return changedObject("apps/v1", "Deployment", name,
			"spec: {template: {spec: {containers: [{name: app, image: '"+image+"', "+env+"}]}}}")
	}
	const (
		envFrom = "envFrom: [{configMapRef: {name: cfg}}]"
		both    = envFrom + ", env: [{name: L, valueFrom: {configMapKeyRef: {name: cfg, key: level}}}]"
	)
	before = manifests(config("info"), reader("same", "a:1", both), reader("edited", "a:1", envFrom),
		reader("gone", "a:1", envFrom))
	after = manifests(config("debug"), reader("same", "a:1", both), reader("edited", "a:2", envFrom),
		reader("new", "a:1", envFrom))
	return before, after
}

func TestCompare_ChangedNeededBy(t *testing.T) {
	before, after := changedPair()

	d := compareYAML(t, before, after)

	require.Len(t, d.ChangedNodes, 2)
	cfg := d.ChangedNodes[0]
	assert.Equal(t, "shop/ConfigMap/cfg", cfg.ID())
	ref := func(name string) dependency.Ref {
		r := shopRef("Deployment", name)
		r.Group = "apps"
		return r
	}
	assert.Equal(t, []dependency.Dependent{
		{From: ref("edited"), Reason: "envFrom", Changed: true},
		{From: ref("new"), Reason: "envFrom", Changed: true, Added: true},
		{From: ref("same"), Reason: "env"},
		{From: ref("same"), Reason: "envFrom"},
	}, cfg.NeededBy)
	assert.Equal(t, "shop/Deployment/edited", d.ChangedNodes[1].ID())
	assert.Empty(t, d.ChangedNodes[1].NeededBy)
}

// Enough dependents that the order of a map cannot pass for sorted.
func TestCompare_ChangedNeededBySorted(t *testing.T) {
	manifest := func(level string) string {
		docs := []string{changedObject("v1", "ConfigMap", "cfg", "data: {level: "+level+"}")}
		for i := 29; i >= 0; i-- {
			docs = append(docs, changedObject("v1", "Pod", fmt.Sprintf("p%02d", i),
				"spec: {containers: [{name: a, envFrom: [{configMapRef: {name: cfg}}]}]}"))
		}
		return manifests(docs...)
	}

	d := compareYAML(t, manifest("info"), manifest("debug"))

	require.Len(t, d.ChangedNodes, 1)
	require.Len(t, d.ChangedNodes[0].NeededBy, 30)
	for i, dep := range d.ChangedNodes[0].NeededBy {
		assert.Equal(t, fmt.Sprintf("shop/Pod/p%02d", i), dep.From.ID())
	}
}

func TestDiff_ChangedFormats(t *testing.T) {
	before, after := changedPair()
	d := compareYAML(t, before, after)

	t.Run("text", func(t *testing.T) {
		assert.Equal(t, lines(
			"+ resource shop/Deployment/new",
			"- resource shop/Deployment/gone",
			"~ resource shop/ConfigMap/cfg",
			"    needed by shop/Deployment/edited (envFrom), also changed",
			"    needed by shop/Deployment/new (envFrom), added",
			"    needed by shop/Deployment/same (env)",
			"    needed by shop/Deployment/same (envFrom)",
			"~ resource shop/Deployment/edited",
			"+ link shop/Deployment/new -> shop/ConfigMap/cfg (envFrom)",
			"- link shop/Deployment/gone -> shop/ConfigMap/cfg (envFrom)",
			"4 resources and 2 links changed",
		), d.Text())
	})

	t.Run("JSON", func(t *testing.T) {
		assert.JSONEq(t, `{
			"schemaVersion": 1,
			"resources": {
				"added": ["shop/Deployment/new"],
				"removed": ["shop/Deployment/gone"],
				"changed": [
					{"id": "shop/ConfigMap/cfg", "neededBy": [
						{"from": "shop/Deployment/edited", "reason": "envFrom", "changed": true},
						{"from": "shop/Deployment/new", "reason": "envFrom", "changed": true},
						{"from": "shop/Deployment/same", "reason": "env", "changed": false},
						{"from": "shop/Deployment/same", "reason": "envFrom", "changed": false}
					]},
					{"id": "shop/Deployment/edited", "neededBy": []}
				]
			},
			"links": {
				"added": [{"from": "shop/Deployment/new", "to": "shop/ConfigMap/cfg", "reason": "envFrom"}],
				"removed": [{"from": "shop/Deployment/gone", "to": "shop/ConfigMap/cfg", "reason": "envFrom"}]
			},
			"broken": [],
			"fixed": []
		}`, d.JSON())
	})

	t.Run("Markdown", func(t *testing.T) {
		out := d.Markdown()

		assert.Contains(t, out, "\n### Resources: 1 added, 1 removed, 2 changed · Links: 1 added, 1 removed\n")
		assert.Equal(t, []string{
			"| + resource | `shop/Deployment/new` |  |  |",
			"| - resource | `shop/Deployment/gone` |  |  |",
			"| ~ resource | `shop/ConfigMap/cfg` |  |  |",
			"| needs it | `shop/Deployment/edited` | `shop/ConfigMap/cfg` | `envFrom` |",
			"| needs it | `shop/Deployment/new` | `shop/ConfigMap/cfg` | `envFrom` |",
			"| needs it | `shop/Deployment/same` | `shop/ConfigMap/cfg` | `env` |",
			"| needs it | `shop/Deployment/same` | `shop/ConfigMap/cfg` | `envFrom` |",
			"| ~ resource | `shop/Deployment/edited` |  |  |",
			"| + link | `shop/Deployment/new` | `shop/ConfigMap/cfg` | `envFrom` |",
			"| - link | `shop/Deployment/gone` | `shop/ConfigMap/cfg` | `envFrom` |",
		}, tableRows(out))
		assert.Len(t, mermaidLines(t, out), 6, "the diagram draws the two changed links only")
	})

	t.Run("Markdown of changed resources alone", func(t *testing.T) {
		config := func(level string) string {
			return changedObject("v1", "ConfigMap", "cfg", "data: {level: "+level+"}")
		}

		assert.Equal(t, lines(
			"<!-- cartographer-diff -->",
			"### Resources: 0 added, 0 removed, 1 changed · Links: 0 added, 0 removed",
			"",
			"| Change | Resource | Depends on | Reason |",
			"| --- | --- | --- | --- |",
			"| ~ resource | `shop/ConfigMap/cfg` |  |  |",
		), compareYAML(t, config("info"), config("debug")).Markdown())
	})
}

// changedNode is a changed ConfigMap that n Deployments d00, d01, ... need.
func changedNode(name string, n int) dependency.ChangedNode {
	node := dependency.ChangedNode{Ref: shopRef("ConfigMap", name)}
	for i := range n {
		node.NeededBy = append(node.NeededBy,
			dependency.Dependent{From: shopRef("Deployment", fmt.Sprintf("d%02d", i)), Reason: "envFrom"})
	}
	return node
}

// neededByRows are the table rows of the first n dependents of changedNode(name, ...).
func neededByRows(name string, n int) []string {
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf("| needs it | `shop/Deployment/d%02d` | `shop/ConfigMap/%s` | `envFrom` |", i, name)
	}
	return rows
}

func TestDiff_MarkdownManyDependents(t *testing.T) {
	d := dependency.Diff{
		ChangedNodes: []dependency.ChangedNode{changedNode("cfg", 25), changedNode("e", 0), changedNode("f", 0)},
		AddedLinks:   numberedLinks(1),
	}

	t.Run("Markdown keeps every change", func(t *testing.T) {
		out := d.Markdown()

		want := append([]string{"| ~ resource | `shop/ConfigMap/cfg` |  |  |"}, neededByRows("cfg", 5)...)
		want = append(want,
			"| needs it | and 20 more | `shop/ConfigMap/cfg` |  |",
			"| ~ resource | `shop/ConfigMap/e` |  |  |",
			"| ~ resource | `shop/ConfigMap/f` |  |  |",
			"| + link | `shop/Deployment/api` | `shop/ConfigMap/c00` | `envFrom` |",
		)
		assert.Equal(t, want, tableRows(out))
		assert.NotContains(t, out, " more\n")
	})

	t.Run("text and JSON are complete", func(t *testing.T) {
		text, doc := d.Text(), d.JSON()

		assert.Equal(t, 25, strings.Count(text, "    needed by "))
		assert.Equal(t, 25, strings.Count(doc, `"from": "shop/Deployment/d`))
		assert.NotContains(t, text+doc, " more")
	})

	for dependents, last := range map[int]string{5: "", 6: "| needs it | and 1 more | `shop/ConfigMap/cfg` |  |"} {
		t.Run(fmt.Sprintf("%d dependents", dependents), func(t *testing.T) {
			out := dependency.Diff{ChangedNodes: []dependency.ChangedNode{changedNode("cfg", dependents)}}.Markdown()

			want := append([]string{"| ~ resource | `shop/ConfigMap/cfg` |  |  |"}, neededByRows("cfg", 5)...)
			if last != "" {
				want = append(want, last)
			}
			assert.Equal(t, want, tableRows(out))
		})
	}

	t.Run("21 changes", func(t *testing.T) {
		out := dependency.Diff{
			ChangedNodes: []dependency.ChangedNode{changedNode("cfg", 6)},
			AddedLinks:   numberedLinks(20),
		}.Markdown()

		rows := tableRows(out)
		assert.Len(t, rows, 1+6+19)
		assert.Equal(t, 19, countContaining(rows, "| + link |"))
		assert.Contains(t, out, "|\n\nand 1 more\n")
	})
}

// The byte limit falls inside the rows of a changed resource: they are written
// whole or not at all.
func TestDiff_MarkdownDependentBytes(t *testing.T) {
	withLastDependent := func(length int) dependency.Diff {
		node := changedNode("cfg", 2)
		node.NeededBy[1].From.Name = strings.Repeat("x", length)
		return dependency.Diff{
			AddedNodes:   []dependency.Ref{shopRef("ConfigMap", "a")},
			ChangedNodes: []dependency.ChangedNode{node},
		}
	}
	short := withLastDependent(1).Markdown()
	fits := 30_000 - len(short[strings.Index(short, "| Change |"):]) + 1

	t.Run("at the limit", func(t *testing.T) {
		out := withLastDependent(fits).Markdown()

		assert.Len(t, out[strings.Index(out, "| Change |"):], 30_000)
		assert.Len(t, tableRows(out), 4)
		assert.NotContains(t, out, " more\n")
	})

	t.Run("one byte over", func(t *testing.T) {
		out := withLastDependent(fits + 1).Markdown()

		assert.Equal(t, []string{"| + resource | `shop/ConfigMap/a` |  |  |"}, tableRows(out))
		assert.Contains(t, out, "|\n\nand 1 more\n")
	})

	t.Run("very long hostile names", func(t *testing.T) {
		long := strings.Repeat("<|`\n", 5_000)
		node := changedNode(long, 25)
		for i := range node.NeededBy {
			node.NeededBy[i].From.Name = long
		}

		out := dependency.Diff{ChangedNodes: []dependency.ChangedNode{node, changedNode("b", 0)}}.Markdown()

		assert.Less(t, len(out), 65_536)
		assert.Empty(t, tableRows(out))
		assert.Contains(t, out, "| --- |\n\nand 2 more\n")
	})
}

// TestDiff_ChangedSecretValues changes every part of a Secret, and no field name
// or value of it may appear in any output or log.
func TestDiff_ChangedSecretValues(t *testing.T) {
	secret := func(n string) string {
		return "apiVersion: v1\nkind: Secret\n" +
			"metadata: {name: creds, namespace: shop, annotations: {marker-note: marker-note-" + n + "}}\n" +
			"data: {marker-key: marker-data-" + n + "}\n" +
			"stringData: {marker-plain: marker-string-" + n + "}\n" +
			"marker-field-" + n + ": marker-top\n" +
			"---\n" + changedObject("v1", "Pod", "web", "spec: {containers: [{name: a, envFrom: [{secretRef: {name: creds}}]}]}")
	}
	logs := logtest.Capture(t, slog.LevelDebug)

	d := compareYAML(t, secret("one"), secret("two"))

	require.Contains(t, d.Text(), "~ resource shop/Secret/creds\n    needed by shop/Pod/web (envFrom)\n")
	require.Contains(t, logs.Messages(slog.LevelDebug), "Compared graphs")
	logged := fmt.Sprint(logs.Records())
	for name, out := range map[string]string{
		"text": d.Text(), "JSON": d.JSON(), "Markdown": d.Markdown(), "logs": logged,
	} {
		assert.NotContains(t, out, "marker-", name)
		assert.NotContains(t, out, "stringData", name)
	}
}

func TestDiff_ChangedHostileNames(t *testing.T) {
	changed := shopRef("Secret", "b|c`d<img>\r\n")
	d := dependency.Diff{ChangedNodes: []dependency.ChangedNode{{
		Ref: changed,
		NeededBy: []dependency.Dependent{
			{From: shopRef("ConfigMap", "a\n~ resource x\x1b[2J\u202e"), Reason: "r\n\x1b|`"},
		},
	}}}
	const from = `shop/ConfigMap/a\n~ resource x\x1b[2J\u202e`

	assert.Equal(t, lines(
		"~ resource shop/Secret/b|c`d<img>\\r\\n",
		"    needed by "+from+" (r\\n\\x1b|`)",
		"1 resource changed",
	), d.Text())
	assert.Equal(t, []string{
		"| ~ resource | `shop/Secret/b\\x7cc\\x60d<img>\\r\\n` |  |  |",
		"| needs it | `" + from + "` | `shop/Secret/b\\x7cc\\x60d<img>\\r\\n` | `r\\n\\x1b\\x7c\\x60` |",
	}, tableRows(d.Markdown()))

	// The row that counts the further dependents names the resource too.
	many := dependency.ChangedNode{Ref: changed, NeededBy: changedNode("cfg", 6).NeededBy}
	assert.Contains(t, dependency.Diff{ChangedNodes: []dependency.ChangedNode{many}}.Markdown(),
		"\n| needs it | and 1 more | `shop/Secret/b\\x7cc\\x60d<img>\\r\\n` |  |\n")

	out := d.JSON()
	assert.True(t, json.Valid([]byte(out)), out)
	assert.NotContains(t, out, "\x1b")
	assert.NotContains(t, out, "\u202e")
	assert.Contains(t, out, `\u202e`)
}

// An owner reference draws a link from the owner, which need not be declared.
func TestCompare_ChangedOwner(t *testing.T) {
	secret := func(value string) string {
		return "apiVersion: v1\nkind: Secret\nmetadata: {name: db, namespace: s, ownerReferences: " +
			"[{apiVersion: bitnami.com/v1alpha1, kind: SealedSecret, name: db, uid: u}]}\n" +
			"data: {k: " + value + "}\n"
	}
	const (
		owner = "apiVersion: bitnami.com/v1alpha1\nkind: SealedSecret\nmetadata: {name: db, namespace: s}\n"
		id    = "s/SealedSecret.bitnami.com/db"
	)
	before, after := secret("b25l"), secret("dHdv")

	tests := []struct {
		name          string
		before, after string
		resource      string
		mark          string
		changed       bool
	}{
		{name: "declared by neither", before: before, after: after},
		{name: "declared by OLD only", before: manifests(before, owner), after: after, resource: "- resource " + id},
		{
			name: "declared by NEW only", before: before, after: manifests(after, owner),
			resource: "+ resource " + id, mark: ", added", changed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := compareYAML(t, tt.before, tt.after)

			want := []string{"~ resource s/Secret/db", "    needed by " + id + " (ownerRef)" + tt.mark, "1 resource changed"}
			if tt.resource != "" {
				want = []string{tt.resource, want[0], want[1], "2 resources changed"}
			}
			assert.Equal(t, lines(want...), d.Text())

			var doc struct {
				Resources struct {
					Changed []struct {
						NeededBy []struct{ Changed bool }
					}
				}
			}
			require.NoError(t, json.Unmarshal([]byte(d.JSON()), &doc))
			require.Len(t, doc.Resources.Changed, 1)
			require.Len(t, doc.Resources.Changed[0].NeededBy, 1)
			assert.Equal(t, tt.changed, doc.Resources.Changed[0].NeededBy[0].Changed)
		})
	}
}
