package dependency_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
		if strings.HasPrefix(l, "| + ") || strings.HasPrefix(l, "| - ") {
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
			"+ link shop/Deployment/api -> shop/ConfigMap/api-flags (envFrom)",
			"- link shop/Deployment/api -> shop/Secret/api-legacy (env)",
			"2 resources and 2 links changed",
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
			"resources": {"added": ["shop/ConfigMap/api-flags"], "removed": ["shop/Secret/api-legacy"]},
			"links": {
				"added": [{"from": "shop/Deployment/api", "to": "shop/ConfigMap/api-flags", "reason": "envFrom"}],
				"removed": [{"from": "shop/Deployment/api", "to": "shop/Secret/api-legacy", "reason": "env"}]
			}
		}`, sampleDiff(t).JSON())
	})

	t.Run("nothing changed has empty arrays", func(t *testing.T) {
		g := buildYAML(t, diffBeforeYAML, dependency.Options{})

		assert.JSONEq(t, `{
			"schemaVersion": 1,
			"resources": {"added": [], "removed": []},
			"links": {"added": [], "removed": []}
		}`, dependency.Compare(g, g).JSON())
	})
}

func TestDiff_Markdown(t *testing.T) {
	t.Run("added and removed", func(t *testing.T) {
		assert.Equal(t, lines(
			"<!-- cartographer-diff -->",
			"### Resources: 1 added, 1 removed · Links: 1 added, 1 removed",
			"",
			"| Change | Resource | Depends on | Reason |",
			"| --- | --- | --- | --- |",
			"| + resource | `shop/ConfigMap/api-flags` |  |  |",
			"| - resource | `shop/Secret/api-legacy` |  |  |",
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

		assert.Contains(t, out, "### Resources: 1 added, 0 removed · Links: 0 added, 0 removed\n")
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

	t.Run("JSON keeps the raw text", func(t *testing.T) {
		var doc struct {
			Resources struct{ Added []string }
			Links     struct{ Added []dependency.JSONEdge }
		}
		require.NoError(t, json.Unmarshal([]byte(d.JSON()), &doc))

		assert.Equal(t, []string{from.ID(), to.ID()}, doc.Resources.Added)
		assert.Equal(t, []dependency.JSONEdge{{From: from.ID(), To: to.ID(), Reason: d.AddedLinks[0].Reason}},
			doc.Links.Added)
		assert.NotContains(t, d.JSON(), "\x1b")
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
			`    n1["` + printedFrom + `"]`,
			`    n2["shop/Secret/b|c` + "`" + `d<img src=x>&amp; @octocat [l](http://e.example) #quot;q#quot;\r\n"]`,
			`    n1 --> |"r\n\x1b|` + "`" + `#quot;<b>@team"| n2`,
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
