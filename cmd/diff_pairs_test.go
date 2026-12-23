package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	// The data values are planted: no output may hold them.
	pairOld = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          envFrom: [{secretRef: {name: db-creds-8tkmmtbg66}}]
      volumes:
        - name: config
          configMap: {name: app-config-2748f727mg}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: app-config-2748f727mg, namespace: shop}
data: {LEVEL: planted-info}
---
apiVersion: v1
kind: Secret
metadata: {name: db-creds-8tkmmtbg66, namespace: shop}
data: {password: cGxhbnRlZC1vbGQ=}
`
	pairNewConfig = "app-config-t84bgbmfg7"
	pairNewSecret = "db-creds-g9ff4ff886"
)

// pairNew is pairOld after a content change: other data and so other hashes.
func pairNew() string {
	return strings.NewReplacer(
		"app-config-2748f727mg", pairNewConfig,
		"db-creds-8tkmmtbg66", pairNewSecret,
		"planted-info", "planted-debug",
		"cGxhbnRlZC1vbGQ=", "cGxhbnRlZC1uZXc=",
	).Replace(pairOld)
}

func TestDiffCommand_HashedPair(t *testing.T) {
	before, after := writeTestInput(t, pairOld), writeTestInput(t, pairNew())
	assertNoValues := func(t *testing.T, out string) {
		t.Helper()
		for _, value := range []string{"planted", "cGxhbnRlZC1vbGQ=", "cGxhbnRlZC1uZXc="} {
			assert.NotContains(t, out, value)
		}
	}

	t.Run("text", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after)

		assert.Equal(t, "~ resource shop/ConfigMap/app-config-t84bgbmfg7 (was app-config-2748f727mg)\n"+
			"    needed by shop/Deployment/api (volume), also changed\n"+
			"~ resource shop/Deployment/api\n"+
			"~ resource shop/Secret/db-creds-g9ff4ff886 (was db-creds-8tkmmtbg66)\n"+
			"    needed by shop/Deployment/api (envFrom), also changed\n"+
			"3 resources changed\n", out)
		assertNoValues(t, out)
	})

	t.Run("json", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "-o", "json")

		assert.JSONEq(t, `{"schemaVersion":1,"resources":{"added":[],"removed":[],"changed":[
			{"id":"shop/ConfigMap/app-config-t84bgbmfg7","was":"shop/ConfigMap/app-config-2748f727mg",
				"neededBy":[{"from":"shop/Deployment/api","reason":"volume","changed":true}]},
			{"id":"shop/Deployment/api","neededBy":[]},
			{"id":"shop/Secret/db-creds-g9ff4ff886","was":"shop/Secret/db-creds-8tkmmtbg66",
				"neededBy":[{"from":"shop/Deployment/api","reason":"envFrom","changed":true}]}]},
			"links":{"added":[],"removed":[]},"broken":[],"fixed":[]}`, out)
		assertNoValues(t, out)
	})

	t.Run("markdown", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "-o", "markdown")

		assert.Equal(t, "<!-- cartographer-diff -->\n"+
			"### Resources: 0 added, 0 removed, 3 changed · Links: 0 added, 0 removed\n\n"+
			"| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n"+
			"| ~ resource | `shop/ConfigMap/app-config-t84bgbmfg7` (was `app-config-2748f727mg`) |  |  |\n"+
			"| needs it | `shop/Deployment/api` | `shop/ConfigMap/app-config-t84bgbmfg7` | `volume` |\n"+
			"| ~ resource | `shop/Deployment/api` |  |  |\n"+
			"| ~ resource | `shop/Secret/db-creds-g9ff4ff886` (was `db-creds-8tkmmtbg66`) |  |  |\n"+
			"| needs it | `shop/Deployment/api` | `shop/Secret/db-creds-g9ff4ff886` | `envFrom` |\n", out)
		assertNoValues(t, out)
	})

	t.Run("an excluded kind has no pair", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "--exclude", "ConfigMap")

		assert.NotContains(t, out, "app-config")
		assert.Contains(t, out, "(was db-creds-8tkmmtbg66)")
	})

	t.Run("two equal inputs still differ in nothing", func(t *testing.T) {
		assert.Empty(t, assertDiff(t, exitOK, "", before, before))
	})
}

// web still names the old hash, which a rename line would hide, so both names
// are listed, and the reference of web as broken.
func TestDiffCommand_HashedOldNameStillUsed(t *testing.T) {
	manifest := func(configMap, api, web string) string {
		deployment := func(name, mounted string) string {
			return "---\napiVersion: apps/v1\nkind: Deployment\nmetadata: {name: " + name + ", namespace: shop}\n" +
				"spec: {template: {spec: {volumes: [{name: v, configMap: {name: " + mounted + "}}]}}}\n"
		}
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + configMap + ", namespace: shop}\n" +
			deployment("api", api) + deployment("web", web)
	}
	const oldName, newName = "cfg-4d7m6k5b42", "cfg-db69mc56tf"
	before := writeTestInput(t, manifest(oldName, oldName, oldName))
	after := writeTestInput(t, manifest(newName, newName, oldName))

	tests := map[string]string{
		"text": "+ resource shop/ConfigMap/cfg-db69mc56tf\n" +
			"- resource shop/ConfigMap/cfg-4d7m6k5b42\n" +
			"~ resource shop/Deployment/api\n" +
			"+ link shop/Deployment/api -> shop/ConfigMap/cfg-db69mc56tf (volume)\n" +
			"- link shop/Deployment/api -> shop/ConfigMap/cfg-4d7m6k5b42 (volume)\n" +
			"! broken reference shop/Deployment/web -> shop/ConfigMap/cfg-4d7m6k5b42 (volume): not in input\n" +
			"    at " + after + ":10\n" +
			"3 resources and 2 links changed; 1 reference broken\n",
		"json": `{
  "schemaVersion": 1,
  "resources": {
    "added": [
      "shop/ConfigMap/cfg-db69mc56tf"
    ],
    "removed": [
      "shop/ConfigMap/cfg-4d7m6k5b42"
    ],
    "changed": [
      {
        "id": "shop/Deployment/api",
        "neededBy": []
      }
    ]
  },
  "links": {
    "added": [
      {
        "from": "shop/Deployment/api",
        "to": "shop/ConfigMap/cfg-db69mc56tf",
        "reason": "volume"
      }
    ],
    "removed": [
      {
        "from": "shop/Deployment/api",
        "to": "shop/ConfigMap/cfg-4d7m6k5b42",
        "reason": "volume"
      }
    ]
  },
  "broken": [
    {
      "from": "shop/Deployment/web",
      "to": "shop/ConfigMap/cfg-4d7m6k5b42",
      "reason": "volume",
      "file": "` + after + `",
      "line": 10
    }
  ],
  "fixed": []
}
`,
		"markdown": "<!-- cartographer-diff -->\n" +
			"### Broken by this change\n\n| Reference | Problem |\n| --- | --- |\n" +
			"| `shop/Deployment/web -> shop/ConfigMap/cfg-4d7m6k5b42 (volume)` | `not in input` |\n\n" +
			"### Resources: 1 added, 1 removed, 1 changed · Links: 1 added, 1 removed\n\n" +
			"| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n" +
			"| + resource | `shop/ConfigMap/cfg-db69mc56tf` |  |  |\n" +
			"| - resource | `shop/ConfigMap/cfg-4d7m6k5b42` |  |  |\n" +
			"| ~ resource | `shop/Deployment/api` |  |  |\n" +
			"| + link | `shop/Deployment/api` | `shop/ConfigMap/cfg-db69mc56tf` | `volume` |\n" +
			"| - link | `shop/Deployment/api` | `shop/ConfigMap/cfg-4d7m6k5b42` | `volume` |\n" +
			"\n<details>\n<summary>Diagram of the changed links</summary>\n\n```mermaid\nflowchart LR\n" +
			"    n1[\"shop/ConfigMap/cfg-4d7m6k5b42\"]\n" +
			"    n2[\"shop/ConfigMap/cfg-db69mc56tf\"]\n" +
			"    n3[\"shop/Deployment/api\"]\n" +
			"    n3 --> |\"volume\"| n2\n" +
			"    n3 -.-> |\"volume\"| n1\n" +
			"```\n\n</details>\n",
	}
	for format, want := range tests {
		t.Run(format, func(t *testing.T) {
			assert.Equal(t, want, assertDiff(t, exitFound, "", before, after, "-o", format))
		})
	}
}

// Only the user writes a namespace, so the old name it keeps is linked in shop
// while the ConfigMap that had it is in default. NEW has neither, so the
// reference is broken.
func TestDiffCommand_HashedOldNameInAnotherNamespace(t *testing.T) {
	manifest := func(configMap string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + configMap + "}\n" +
			"---\napiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api, namespace: shop}\n" +
			"spec: {template: {spec: {volumes: [{name: v, configMap: {name: cfg-4d7m6k5b42}}]}}}\n"
	}
	before := writeTestInput(t, manifest("cfg-4d7m6k5b42"))
	after := writeTestInput(t, manifest("cfg-db69mc56tf"))

	tests := map[string]string{
		"text": "+ resource default/ConfigMap/cfg-db69mc56tf\n" +
			"- resource default/ConfigMap/cfg-4d7m6k5b42\n" +
			"+ link shop/Deployment/api -> shop/ConfigMap/cfg-4d7m6k5b42 (volume)\n" +
			"- link shop/Deployment/api -> default/ConfigMap/cfg-4d7m6k5b42 (volume)\n" +
			"! broken reference shop/Deployment/api -> shop/ConfigMap/cfg-4d7m6k5b42 (volume): not in input\n" +
			"    at " + after + ":5\n" +
			"2 resources and 2 links changed; 1 reference broken\n",
		"json": `{
  "schemaVersion": 1,
  "resources": {
    "added": [
      "default/ConfigMap/cfg-db69mc56tf"
    ],
    "removed": [
      "default/ConfigMap/cfg-4d7m6k5b42"
    ],
    "changed": []
  },
  "links": {
    "added": [
      {
        "from": "shop/Deployment/api",
        "to": "shop/ConfigMap/cfg-4d7m6k5b42",
        "reason": "volume"
      }
    ],
    "removed": [
      {
        "from": "shop/Deployment/api",
        "to": "default/ConfigMap/cfg-4d7m6k5b42",
        "reason": "volume"
      }
    ]
  },
  "broken": [
    {
      "from": "shop/Deployment/api",
      "to": "shop/ConfigMap/cfg-4d7m6k5b42",
      "reason": "volume",
      "file": "` + after + `",
      "line": 5
    }
  ],
  "fixed": []
}
`,
		"markdown": "<!-- cartographer-diff -->\n" +
			"### Broken by this change\n\n| Reference | Problem |\n| --- | --- |\n" +
			"| `shop/Deployment/api -> shop/ConfigMap/cfg-4d7m6k5b42 (volume)` | `not in input` |\n\n" +
			"### Resources: 1 added, 1 removed, 0 changed · Links: 1 added, 1 removed\n\n" +
			"| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n" +
			"| + resource | `default/ConfigMap/cfg-db69mc56tf` |  |  |\n" +
			"| - resource | `default/ConfigMap/cfg-4d7m6k5b42` |  |  |\n" +
			"| + link | `shop/Deployment/api` | `shop/ConfigMap/cfg-4d7m6k5b42` | `volume` |\n" +
			"| - link | `shop/Deployment/api` | `default/ConfigMap/cfg-4d7m6k5b42` | `volume` |\n" +
			"\n<details>\n<summary>Diagram of the changed links</summary>\n\n```mermaid\nflowchart LR\n" +
			"    n1[\"default/ConfigMap/cfg-4d7m6k5b42\"]\n" +
			"    n2[\"shop/ConfigMap/cfg-4d7m6k5b42\"]\n" +
			"    n3[\"shop/Deployment/api\"]\n" +
			"    n3 --> |\"volume\"| n2\n" +
			"    n3 -.-> |\"volume\"| n1\n" +
			"```\n\n</details>\n",
	}
	for format, want := range tests {
		t.Run(format, func(t *testing.T) {
			assert.Equal(t, want, assertDiff(t, exitFound, "", before, after, "-o", format))
		})
	}
}

// Two names of one base on the new side leave nothing paired, and what is
// printed is what was printed before there were pairs.
func TestDiffCommand_HashedWithoutPair(t *testing.T) {
	const configMap = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: NAME, namespace: shop}\n"
	named := func(name string) string { return strings.Replace(configMap, "NAME", name, 1) }
	before := writeTestInput(t, named("cfg-4d7m6k5b42"))
	after := writeTestInput(t, named("cfg-db69mc56tf")+"---\n"+named("cfg-tttttttttt"))

	tests := map[string]string{
		"text": "+ resource shop/ConfigMap/cfg-db69mc56tf\n" +
			"+ resource shop/ConfigMap/cfg-tttttttttt\n" +
			"- resource shop/ConfigMap/cfg-4d7m6k5b42\n" +
			"3 resources changed\n",
		"json": `{
  "schemaVersion": 1,
  "resources": {
    "added": [
      "shop/ConfigMap/cfg-db69mc56tf",
      "shop/ConfigMap/cfg-tttttttttt"
    ],
    "removed": [
      "shop/ConfigMap/cfg-4d7m6k5b42"
    ],
    "changed": []
  },
  "links": {
    "added": [],
    "removed": []
  },
  "broken": [],
  "fixed": []
}
`,
		"markdown": "<!-- cartographer-diff -->\n" +
			"### Resources: 2 added, 1 removed, 0 changed · Links: 0 added, 0 removed\n\n" +
			"| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n" +
			"| + resource | `shop/ConfigMap/cfg-db69mc56tf` |  |  |\n" +
			"| + resource | `shop/ConfigMap/cfg-tttttttttt` |  |  |\n" +
			"| - resource | `shop/ConfigMap/cfg-4d7m6k5b42` |  |  |\n",
	}
	for format, want := range tests {
		t.Run(format, func(t *testing.T) {
			assert.Equal(t, want, assertDiff(t, exitFound, "", before, after, "-o", format))
		})
	}
}
