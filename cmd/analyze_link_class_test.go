package cmd

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// Each field of the Widget is named after a reason of a selector or owner
	// link, and a refs rule takes its reason from the field.
	linkNamesManifest = `
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: shop}
spec: {selector: a, podSelector: b, pdbSelector: c, ownerRef: d}
---
apiVersion: v1
kind: Secret
metadata: {name: a, namespace: shop}
---
apiVersion: v1
kind: Secret
metadata: {name: b, namespace: shop}
---
apiVersion: v1
kind: Secret
metadata: {name: c, namespace: shop}
---
apiVersion: v1
kind: Secret
metadata: {name: d, namespace: shop}
`
	linkNamesRefs = `
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Widget, path: spec/selector}
      - {kind: Widget, path: spec/podSelector}
      - {kind: Widget, path: spec/pdbSelector}
      - {kind: Widget, path: spec/ownerRef}
`
	// The rules of realLinksRefs repeat two real links under the same reasons.
	realLinksManifest = `
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop, labels: {app: web}, annotations: {selector: api}}
spec: {selector: {app: api}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop, annotations: {ownerRef: api-1}}
spec: {template: {metadata: {labels: {app: api}}, spec: {containers: [{name: c, image: app}]}}}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: api-1
  namespace: shop
  ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: api, uid: u}]
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: allow, namespace: shop}
spec: {podSelector: {matchLabels: {app: api}}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: budget, namespace: shop}
spec: {selector: {matchLabels: {app: api}}}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: scrape, namespace: shop}
spec: {selector: {matchLabels: {app: web}}}
`
	realLinksRefs = `
nameReference:
  - kind: Deployment
    group: apps
    fieldSpecs:
      - {kind: Service, path: metadata/annotations/selector}
  - kind: ConfigMap
    fieldSpecs:
      - {kind: Deployment, path: metadata/annotations/ownerRef}
`
	claimRefs = `
nameReference:
  - kind: PersistentVolumeClaim
    fieldSpecs:
      - {kind: Widget, path: spec/claimRef/name}
`
	claimWidget = `
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: shop}
spec: {claimRef: {name: data}}
`
	claimData = `
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data, namespace: shop}
`
	claimFinding = "shop/Widget.example.com/w -> shop/PersistentVolumeClaim/data (claimRef): not in input"
)

// refsFlag writes refs to a file and returns the flag that reads the file.
func refsFlag(t *testing.T, refs string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "refs.yaml")
	writeFile(t, path, refs)
	return "--refs=" + path
}

func TestAnalyzeCommand_RefsLinkNames_DOT(t *testing.T) {
	out := string(analyze(t, linkNamesManifest, "dot", false, refsFlag(t, linkNamesRefs)))

	for target, reason := range map[string]string{"a": "selector", "b": "podSelector", "c": "pdbSelector", "d": "ownerRef"} {
		assert.Contains(t, out, fmt.Sprintf(`"shop/Widget.example.com/w" -> "shop/Secret/%s" [tooltip="%s"];`, target, reason))
	}
	assert.Contains(t, out, "<TD>solid</TD><TD>reference</TD>")
	assert.NotContains(t, out, "dashed")
	assert.NotContains(t, out, "dotted")
}

func TestAnalyzeCommand_RefsLinkNames_Mermaid(t *testing.T) {
	out := string(analyze(t, linkNamesManifest, "mermaid", false, refsFlag(t, linkNamesRefs)))

	assert.Equal(t, 4, strings.Count(out, " --> "), out)
	assert.NotContains(t, out, "-.->")
	assert.NotContains(t, out, "==>")
}

func TestAnalyzeCommand_RefsLinkNames_SVG(t *testing.T) {
	out := string(analyze(t, linkNamesManifest, "svg", false, refsFlag(t, linkNamesRefs)))

	assert.Contains(t, out, ">reference<")
	assert.NotContains(t, out, ">selector<")
	assert.NotContains(t, out, ">owner<")
	assert.NotContains(t, out, "stroke-dasharray")
}

// A PNG holds no tooltip, so a field that is named after a selector must draw
// the same picture as any other field.
func TestAnalyzeCommand_RefsLinkNames_PNG(t *testing.T) {
	draw := func(field string) []byte {
		manifest := "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: shop}\n" +
			"spec: {" + field + ": data}\n---\n" +
			"apiVersion: v1\nkind: Secret\nmetadata: {name: data, namespace: shop}\n"
		refs := "nameReference: [{kind: Secret, fieldSpecs: [{kind: Widget, path: spec/" + field + "}]}]"
		return analyze(t, manifest, "png", false, refsFlag(t, refs))
	}

	assert.Equal(t, draw("other"), draw("selector"))
}

func TestAnalyzeCommand_RefsLinkNames_JSON(t *testing.T) {
	out := string(analyze(t, linkNamesManifest, "json", false, refsFlag(t, linkNamesRefs)))

	assert.Contains(t, out, `"reason": "selector"`)
	assert.NotContains(t, out, `"class"`)
}

func TestAnalyzeCommand_RealLinks(t *testing.T) {
	links := []struct{ from, to, reason, style string }{
		{"Service/web", "Deployment/api", "selector", "dashed"},
		{"NetworkPolicy/allow", "Deployment/api", "podSelector", "dashed"},
		{"PodDisruptionBudget/budget", "Deployment/api", "pdbSelector", "dashed"},
		{"ServiceMonitor.monitoring.coreos.com/scrape", "Service/web", "selector", "dashed"},
		{"Deployment/api", "ConfigMap/api-1", "ownerRef", "dotted"},
	}
	for name, args := range map[string][]string{
		"alone":                             nil,
		"with refs rules of the same names": {refsFlag(t, realLinksRefs)},
	} {
		t.Run(name, func(t *testing.T) {
			dot := string(analyze(t, realLinksManifest, "dot", false, args...))
			mermaid := string(analyze(t, realLinksManifest, "mermaid", false, args...))

			for _, l := range links {
				assert.Contains(t, dot, fmt.Sprintf(`"shop/%s" -> "shop/%s" [tooltip="%s", style=%s];`,
					l.from, l.to, l.reason, l.style))
			}
			assert.Equal(t, 4, strings.Count(mermaid, " -.-> "), mermaid)
			assert.Equal(t, 1, strings.Count(mermaid, " ==> "), mermaid)
			assert.NotContains(t, mermaid, " --> ")
		})
	}
}

func TestAnalyzeCommand_RefsClaimRef_Check(t *testing.T) {
	refs := refsFlag(t, claimRefs)
	wants := map[string]string{
		"text":   claimFinding,
		"json":   `"reason": "claimRef"`,
		"github": "::error ",
	}
	for format, want := range wants {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, claimWidget, "check", "-", "-o", format, refs)

			require.Equal(t, 1, code, stderr)
			assert.Contains(t, stdout, want)
			assert.Contains(t, stdout, "claimRef")
		})
	}

	t.Run("the claim is in the input", func(t *testing.T) {
		code, stdout, stderr := run(t, claimWidget+"---"+claimData, "check", "-", refs)

		require.Equal(t, 0, code, stderr)
		assert.Empty(t, stdout)
	})

	t.Run("a PersistentVolume works without its claim", func(t *testing.T) {
		const volume = "apiVersion: v1\nkind: PersistentVolume\nmetadata: {name: v}\n" +
			"spec: {claimRef: {namespace: shop, name: data}}\n"

		code, stdout, stderr := run(t, claimWidget+"---"+claimData+"---\n"+volume+
			"---\napiVersion: v1\nkind: PersistentVolume\nmetadata: {name: u}\n"+
			"spec: {claimRef: {namespace: shop, name: gone}}\n", "check", "-", refs)

		require.Equal(t, 0, code, stderr)
		assert.Equal(t, "0 broken references; 1 skipped (1 optional)\n", stdout)
	})
}

func TestAnalyzeCommand_RefsClaimRef_Diff(t *testing.T) {
	refs := refsFlag(t, claimRefs)
	dir := writeDir(t, map[string]string{"old.yaml": claimWidget + "---" + claimData, "new.yaml": claimWidget})
	wants := map[string]string{
		"text":     "! broken reference " + claimFinding,
		"json":     `"broken": [` + "\n    {",
		"markdown": "### Broken by this change",
	}
	for format, want := range wants {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, "", "diff",
				filepath.Join(dir, "old.yaml"), filepath.Join(dir, "new.yaml"), "-o", format, refs)

			require.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, want)
		})
	}
}
