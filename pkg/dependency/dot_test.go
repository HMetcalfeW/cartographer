package dependency_test

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestGenerateDOT ensures the DOT output gives reasons as tooltips, not labels.
func TestGenerateDOT(t *testing.T) {
	deps := map[string][]dep{
		"Deployment/my-deploy": {
			{ChildID: "Secret/my-secret", Reason: "volume"},
			{ChildID: "ServiceAccount/my-sa", Reason: "serviceAccount"},
		},
	}
	dot := dependency.GenerateDOT(graphOf(deps))
	t.Log(dot)
	assert.Contains(t, dot, `[tooltip="volume"]`)
	assert.Contains(t, dot, `[tooltip="serviceAccount"]`)
	for line := range strings.SplitSeq(dot, "\n") {
		if strings.Contains(line, "->") {
			assert.NotContains(t, line, "label")
		}
	}
}

// TestGenerateDOT_EmptyDeps verifies DOT output for an empty dependency map.
func TestGenerateDOT_EmptyDeps(t *testing.T) {
	dot := dependency.GenerateDOT(graphOf(map[string][]dep{}))
	assert.Contains(t, dot, "digraph G {")
	assert.Contains(t, dot, "}")
	// No edges should be present
	assert.NotContains(t, dot, "->")
}

// TestGenerateDOT_OrphansOmitted verifies that resources with no edges
// are not emitted in the DOT output.
func TestGenerateDOT_OrphansOmitted(t *testing.T) {
	deps := map[string][]dep{
		"ConfigMap/standalone": {},
		"Deployment/web": {
			{ChildID: "Secret/db-pass", Reason: "volume"},
		},
	}
	dot := dependency.GenerateDOT(graphOf(deps))
	assert.Contains(t, dot, `"default/Deployment/web" -> "default/Secret/db-pass"`)
	assert.NotContains(t, dot, "ConfigMap/standalone")
}

// TestGenerateDOT_ColorCoded verifies nodes are color-coded by category.
func TestGenerateDOT_ColorCoded(t *testing.T) {
	deps := map[string][]dep{
		"Deployment/web": {
			{ChildID: "Secret/db-creds", Reason: "volume"},
		},
		"Service/frontend": {
			{ChildID: "Deployment/web", Reason: "selector"},
		},
		"RoleBinding/bind": {
			{ChildID: "Role/reader", Reason: "roleRef"},
		},
	}
	dot := dependency.GenerateDOT(graphOf(deps))

	for id, color := range map[string]string{
		"default/Deployment/web":   "#DAEEF3",
		"default/Service/frontend": "#E2EFDA",
		"default/Secret/db-creds":  "#FFF2CC",
		"default/RoleBinding/bind": "#E2D9F3",
		"default/Role/reader":      "#E2D9F3",
	} {
		assert.Regexp(t, regexp.QuoteMeta(`"`+id+`" [`)+`.*fillcolor="`+color+`"`, dot)
	}

	// Categories are colors, not clusters.
	assert.NotContains(t, dot, "subgraph")

	assert.Contains(t, dot, `"default/Deployment/web" -> "default/Secret/db-creds" [tooltip="volume"];`)
	assert.Contains(t, dot,
		`"default/Service/frontend" -> "default/Deployment/web" [tooltip="selector", style=dashed];`)
	assert.Contains(t, dot, `"default/RoleBinding/bind" -> "default/Role/reader" [tooltip="roleRef"];`)
}

const (
	smallGraphDOT = `digraph G {
  rankdir="LR";
  graph [fontname="Helvetica"];
  node [shape=box, style="rounded,filled", fontname="Helvetica"];
  edge [fontname="Helvetica"];

  "default/Deployment/web" [label="Deployment\nweb", tooltip="default/Deployment/web", fillcolor="#DAEEF3"];
  "default/Secret/db-pass" [label="Secret\ndb-pass", tooltip="default/Secret/db-pass", fillcolor="#FFF2CC"];
  "default/Service/web" [label="Service\nweb", tooltip="default/Service/web", fillcolor="#E2EFDA"];

  "default/Deployment/web" -> "default/Secret/db-pass" [tooltip="volume"];
  "default/Service/web" -> "default/Deployment/web" [tooltip="selector", style=dashed];

  "legend" [shape=plaintext, style="", label=<
    <TABLE BORDER="0" CELLBORDER="1" CELLSPACING="0" CELLPADDING="6">
    <TR><TD COLSPAN="2"><B>Legend</B></TD></TR>
    <TR><TD BGCOLOR="#DAEEF3">    </TD><TD>Workloads</TD></TR>
    <TR><TD BGCOLOR="#E2EFDA">    </TD><TD>Networking</TD></TR>
    <TR><TD BGCOLOR="#FFF2CC">    </TD><TD>Config &amp; Storage</TD></TR>
    <TR><TD>solid</TD><TD>reference</TD></TR>
    <TR><TD>dashed</TD><TD>selector</TD></TR>
    </TABLE>
  >];
  { rank=sink; "legend"; }
}
`
)

// smallGraphDeps contains one orphan, which must not appear in any format.
func smallGraphDeps() map[string][]dep {
	return map[string][]dep{
		"ConfigMap/orphan": {},
		"Service/web":      {{ChildID: "Deployment/web", Reason: "selector"}},
		"Deployment/web":   {{ChildID: "Secret/db-pass", Reason: "volume"}},
	}
}

// TestGenerateDOT_ExactOutput pins the full DOT output, including the legend
// node's explicit empty style so its cells are not filled grey.
func TestGenerateDOT_ExactOutput(t *testing.T) {
	assert.Equal(t, smallGraphDOT, dependency.GenerateDOT(graphOf(smallGraphDeps())))
}

// TestGenerateDOT_LegendOnlyActiveCategories verifies the legend lists only
// categories present in the graph.
func TestGenerateDOT_LegendOnlyActiveCategories(t *testing.T) {
	dot := dependency.GenerateDOT(graphOf(map[string][]dep{
		"Service/web": {{ChildID: "Deployment/web", Reason: "selector"}},
	}))
	assert.Contains(t, dot, "<TD>Workloads</TD>")
	assert.Contains(t, dot, "<TD>Networking</TD>")
	assert.NotContains(t, dot, "<TD>RBAC</TD>")
	assert.NotContains(t, dot, "Config &amp; Storage")
}

// TestGenerateDOT_DeterministicOrder verifies output is byte-identical across runs.
func TestGenerateDOT_DeterministicOrder(t *testing.T) {
	deps := smallGraphDeps()
	first := dependency.GenerateDOT(graphOf(deps))
	for i := range 20 {
		require.Equal(t, first, dependency.GenerateDOT(graphOf(deps)), "run %d differs", i)
	}
}

func TestGenerateDOT_EscapesQuotesAndBackslashes(t *testing.T) {
	dot := dependency.GenerateDOT(graphOf(map[string][]dep{
		`ClusterRoleBinding/team "a"`: {{ChildID: `ClusterRole/back\slash`, Reason: "roleRef"}},
	}))

	assert.Contains(t, dot, `"ClusterRoleBinding/team \"a\"" [label="ClusterRoleBinding\nteam \"a\"", `+
		`tooltip="ClusterRoleBinding/team \"a\"", `)
	assert.Contains(t, dot, `"ClusterRole/back\\slash" [label="ClusterRole\nback\\slash", `+
		`tooltip="ClusterRole/back\\slash", `)
	assert.Contains(t, dot, `"ClusterRoleBinding/team \"a\"" -> "ClusterRole/back\\slash" [tooltip="roleRef"];`)
	assert.NotContains(t, dot, `team "a"`)
}

// Each pair would share an identifier, or lose it, under a looser escape.
func TestGenerateDOT_DistinctIdentifiers(t *testing.T) {
	names := map[string]string{
		"a newline":          "a\nb",
		"a written newline":  `a\nb`,
		"a quote":            `a"b`,
		"an escaped quote":   `a\"b`,
		"an ampersand":       "a&b",
		"a written entity":   "a&amp;b",
		"an escape byte":     "a\x1bb",
		"a written escape":   `a\x1bb`,
		"a trailing slash":   `a\`,
		"two trailing slash": `a\\`,
	}
	ids := make(map[string]string, len(names))
	for name, value := range names {
		dot := dependency.GenerateDOT(graphOf(map[string][]dep{
			"ClusterRole/" + value: {{ChildID: "ClusterRole/other", Reason: "roleRef"}},
		}))
		match := regexp.MustCompile(`(?m)^  ("ClusterRole/a(?:[^"\\]|\\.)*") \[`).FindStringSubmatch(dot)
		require.Len(t, match, 2, "%s: %s", name, dot)
		assert.NotContains(t, ids, match[1], "%s and %s share an identifier", name, ids[match[1]])
		ids[match[1]] = name
	}
}

// GraphViz drops a name that starts with "%".
func TestGenerateDOT_LeadingPercent(t *testing.T) {
	g := buildYAML(t, `
apiVersion: v1
kind: Pod
metadata: {name: web, namespace: "%ns"}
spec: {serviceAccountName: web}
`, dependency.Options{})

	assert.Contains(t, dependency.GenerateDOT(g), `"\%ns/Pod/web" -> "\%ns/ServiceAccount/web"`)

	requireGraphviz(t)
	svg, err := dependency.RenderImage(t.Context(), g, "svg")
	require.NoError(t, err)
	assert.Contains(t, html.UnescapeString(string(svg)), `%ns/Pod/web</title>`)
}

func TestGenerateDOT_Grouped(t *testing.T) {
	g := buildYAML(t, groupedYAML, dependency.Options{})

	assert.Equal(t, `digraph G {
  rankdir="LR";
  graph [fontname="Helvetica"];
  node [shape=box, style="rounded,filled", fontname="Helvetica"];
  edge [fontname="Helvetica"];

  subgraph "cluster_1" {
    label="namespace one";
    subgraph "cluster_2" {
      label="shop";
      "one/ConfigMap/cfg" [label="ConfigMap\ncfg", tooltip="one/ConfigMap/cfg", fillcolor="#FFF2CC"];
      "one/Deployment/web" [label="Deployment\nweb", tooltip="one/Deployment/web", fillcolor="#DAEEF3"];
      "one/Service/web" [label="Service\nweb", tooltip="one/Service/web", fillcolor="#E2EFDA"];
    }
    "one/Release.example.com/shop" [label="Release\nshop", tooltip="one/Release.example.com/shop", style="rounded,dashed"];
  }
  subgraph "cluster_3" {
    label="namespace two";
    subgraph "cluster_4" {
      label="blog";
      "two/Deployment/web" [label="Deployment\nweb", tooltip="two/Deployment/web", fillcolor="#DAEEF3"];
    }
    "two/ServiceAccount/web" [label="ServiceAccount\nweb", tooltip="two/ServiceAccount/web", style="rounded,dashed"];
  }

  "one/Deployment/web" -> "one/ConfigMap/cfg" [tooltip="envFrom, volume"];
  "one/Release.example.com/shop" -> "one/Deployment/web" [tooltip="ownerRef", style=dotted];
  "one/Service/web" -> "one/Deployment/web" [tooltip="selector", style=dashed];
  "two/Deployment/web" -> "two/ServiceAccount/web" [tooltip="serviceAccount"];

  "legend" [shape=plaintext, style="", label=<
    <TABLE BORDER="0" CELLBORDER="1" CELLSPACING="0" CELLPADDING="6">
    <TR><TD COLSPAN="2"><B>Legend</B></TD></TR>
    <TR><TD BGCOLOR="#DAEEF3">    </TD><TD>Workloads</TD></TR>
    <TR><TD BGCOLOR="#E2EFDA">    </TD><TD>Networking</TD></TR>
    <TR><TD BGCOLOR="#FFF2CC">    </TD><TD>Config &amp; Storage</TD></TR>
    <TR><TD>solid</TD><TD>reference</TD></TR>
    <TR><TD>dashed</TD><TD>selector</TD></TR>
    <TR><TD>dotted</TD><TD>owner</TD></TR>
    <TR><TD STYLE="dashed">    </TD><TD>not in input</TD></TR>
    </TABLE>
  >];
  { rank=sink; "legend"; }
}
`, dependency.GenerateDOT(g))

	t.Run("two runs agree", func(t *testing.T) {
		first := dependency.GenerateDOT(g)
		for range 20 {
			require.Equal(t, first, dependency.GenerateDOT(buildYAML(t, groupedYAML, dependency.Options{})))
		}
	})
	t.Run("SVG titles each node with its ID", func(t *testing.T) {
		requireGraphviz(t)
		svg, err := dependency.RenderImage(t.Context(), g, "svg")
		require.NoError(t, err)
		text := html.UnescapeString(string(svg))
		assert.Contains(t, text, "<title>one/Deployment/web</title>")
		assert.Contains(t, text, `xlink:title="envFrom, volume"`)
		assert.Contains(t, text, `xlink:title="two/ServiceAccount/web"`)
	})
}

func TestGenerateDOT_Legend(t *testing.T) {
	rows := []string{
		"<TD>reference</TD>", "<TD>selector</TD>", "<TD>owner</TD>", "<TD>not in input</TD>",
	}
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"a reference between declared nodes", mounting("") + object("v1", "Secret", "s", ""),
			[]string{"<TD>reference</TD>"}},
		{"a reference to a missing node", mounting(""),
			[]string{"<TD>reference</TD>", "<TD>not in input</TD>"}},
		{"an owner that is not in the input", `
apiVersion: v1
kind: ConfigMap
metadata: {name: c, ownerReferences: [{apiVersion: v1, kind: ConfigMap, name: p}]}
`, []string{"<TD>owner</TD>", "<TD>not in input</TD>"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dot := dependency.GenerateDOT(buildYAML(t, tt.yaml, dependency.Options{}))
			for _, row := range rows {
				assert.Equal(t, slices.Contains(tt.want, row), strings.Contains(dot, row), "row %s", row)
			}
		})
	}
}

// A color that no node is filled with has no row.
func TestGenerateDOT_LegendNoColorForMissingNodes(t *testing.T) {
	dot := dependency.GenerateDOT(buildYAML(t, mounting(""), dependency.Options{}))

	assert.Contains(t, dot, "<TD>Workloads</TD>")
	assert.NotContains(t, dot, "Config &amp; Storage")
}

func TestGenerateDOT_GenerateName(t *testing.T) {
	dot := dependency.GenerateDOT(buildYAML(t, generatedYAML, dependency.Options{}))

	assert.Contains(t, dot,
		`"default/Job/mig-*" [label="Job\nmig-*", tooltip="default/Job/mig-*", fillcolor="#DAEEF3"];`)
	assert.Contains(t, dot,
		`"default/Job/mig-*(2)" [label="Job\nmig-*(2)", tooltip="default/Job/mig-*(2)", fillcolor="#DAEEF3"];`)
}
