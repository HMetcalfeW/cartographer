package cmd

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// The data values are planted: no output may hold them.
	breakOld = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  selector: {matchLabels: {app: api}}
  template:
    metadata: {labels: {app: api}}
    spec:
      containers:
        - name: api
          ports: [{name: http, containerPort: 80}]
          envFrom: [{configMapRef: {name: api-settings}}]
          env:
            - name: PASSWORD
              valueFrom: {secretKeyRef: {name: db-creds, key: password}}
            - name: FLAGS
              valueFrom: {configMapKeyRef: {name: api-flags, key: flags}}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: api-settings, namespace: shop}
---
apiVersion: v1
kind: Secret
metadata: {name: db-creds, namespace: shop}
stringData: {password: planted-old}
---
apiVersion: v1
kind: Service
metadata: {name: api, namespace: shop}
spec: {selector: {app: api}, ports: [{name: http, port: 80}]}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: api, namespace: shop}
spec:
  defaultBackend: {service: {name: api, port: {name: http}}}
`
	breakSettings = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-settings, namespace: shop}\n"
	breakFlags    = "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: api-flags, namespace: shop}\ndata: {flags: a}\n"
	brokenConfig  = "! broken reference shop/Deployment/api -> shop/ConfigMap/api-settings (envFrom): not in input\n"
	brokenKey     = `! broken reference shop/Deployment/api -> shop/Secret/db-creds (env): key "password" not in input` + "\n"
	brokenPort    = "! broken reference shop/Ingress/api -> shop/Service/api (ingressBackend): port http not in input\n"
	fixedFlags    = "* fixed reference shop/Deployment/api -> shop/ConfigMap/api-flags (env): not in input\n"

	shopConsumer = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec: {template: {spec: {volumes: [{name: v, configMap: {name: NAME}}]}}}
`
	brokenVolume = "! broken reference shop/Deployment/api -> shop/ConfigMap/gone (volume): not in input\n"
)

var (
	removeSettings = strings.NewReplacer(breakSettings+"---\n", "")
	removeKey      = strings.NewReplacer("stringData: {password: planted-old}", "stringData: {pass: planted-new}")
	renamePort     = strings.NewReplacer("ports: [{name: http, port: 80}]", "ports: [{name: web, port: 80, targetPort: http}]")
)

// breakNew is breakOld with all three breaks and the missing ConfigMap added.
func breakNew() string {
	return renamePort.Replace(removeKey.Replace(removeSettings.Replace(breakOld))) + "---\n" + breakFlags
}

// referenceLines are the lines of a text diff about broken and fixed
// references, without their locations.
func referenceLines(out string) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(out, "\n") {
		if strings.HasPrefix(line, "! ") || strings.HasPrefix(line, "* ") {
			b.WriteString(line)
		}
	}
	return b.String()
}

// consumer declares a Deployment that mounts the ConfigMap name.
func consumer(name string) string { return strings.Replace(shopConsumer, "NAME", name, 1) }

func configMapNamed(name string) string {
	return "---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + ", namespace: shop}\n"
}

func TestDiffCommand_Broken_EachKind(t *testing.T) {
	before := writeTestInput(t, breakOld)

	for name, tt := range map[string]struct {
		edit *strings.Replacer
		want string
	}{
		"a removed ConfigMap":      {removeSettings, brokenConfig},
		"a key gone from a Secret": {removeKey, brokenKey},
		"a renamed port":           {renamePort, brokenPort},
	} {
		t.Run(name, func(t *testing.T) {
			out := assertDiff(t, exitFound, "", before, writeTestInput(t, tt.edit.Replace(breakOld)))

			assert.Equal(t, tt.want, referenceLines(out))
			assert.True(t, strings.HasSuffix(out, "; 1 reference broken\n"), out)
		})
	}
}

func TestDiffCommand_Broken_Formats(t *testing.T) {
	before, after := writeTestInput(t, breakOld), writeTestInput(t, breakNew())
	assertNoValues := func(t *testing.T, out string) {
		t.Helper()
		assert.NotContains(t, out, "planted")
	}

	t.Run("text", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after)

		assert.Equal(t, "+ resource shop/ConfigMap/api-flags\n"+
			"- resource shop/ConfigMap/api-settings\n"+
			"~ resource shop/Secret/db-creds\n"+
			"    needed by shop/Deployment/api (env)\n"+
			"~ resource shop/Service/api\n"+
			"    needed by shop/Ingress/api (ingressBackend)\n"+
			brokenConfig+"    at "+after+":1\n"+
			brokenKey+"    at "+after+":1\n"+
			brokenPort+"    at "+after+":29\n"+
			fixedFlags+
			"4 resources changed; 3 references broken, 1 fixed\n", out)
		assertNoValues(t, out)
	})

	t.Run("json", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "-o", "json")
		at := fmt.Sprintf(`"file":%q`, after)

		var doc struct {
			SchemaVersion int
			Broken, Fixed []map[string]any
		}
		decode(t, out, &doc)
		assert.Equal(t, 1, doc.SchemaVersion)
		assertEntries(t, `[
			{"from":"shop/Deployment/api","to":"shop/ConfigMap/api-settings","reason":"envFrom",`+at+`,"line":1},
			{"from":"shop/Deployment/api","to":"shop/Secret/db-creds","reason":"env","key":"password",`+at+`,"line":1},
			{"from":"shop/Ingress/api","to":"shop/Service/api","reason":"ingressBackend","port":"http",`+at+`,"line":29}
		]`, doc.Broken)
		assertEntries(t, `[{"from":"shop/Deployment/api","to":"shop/ConfigMap/api-flags","reason":"env"}]`, doc.Fixed)
		assertNoValues(t, out)
	})

	t.Run("json entries are those of check", func(t *testing.T) {
		var diffDoc struct{ Broken []map[string]any }
		var checkDoc struct{ Findings []map[string]any }
		decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &diffDoc)
		code, stdout, stderr := run(t, "", "check", after, "-o", "json")
		require.Equal(t, exitFound, code, stderr)
		decode(t, stdout, &checkDoc)

		assert.Equal(t, checkDoc.Findings, diffDoc.Broken)
	})

	t.Run("markdown", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "-o", "markdown")

		assert.True(t, strings.HasPrefix(out, "<!-- cartographer-diff -->\n"+
			"### Broken by this change\n\n| Reference | Problem |\n| --- | --- |\n"+
			"| `shop/Deployment/api -> shop/ConfigMap/api-settings (envFrom)` | `not in input` |\n"+
			"| `shop/Deployment/api -> shop/Secret/db-creds (env)` | `key \"password\" not in input` |\n"+
			"| `shop/Ingress/api -> shop/Service/api (ingressBackend)` | `port http not in input` |\n\n"+
			"Fixes 1 broken reference\n\n"+
			"### Resources: 1 added, 1 removed, 2 changed · Links: 0 added, 0 removed\n\n"), out)
		assertNoValues(t, out)
	})
}

// decode reads the JSON document out into doc.
func decode(t *testing.T, out string, doc any) {
	t.Helper()
	require.NoError(t, json.Unmarshal([]byte(out), doc), out)
}

func assertEntries(t *testing.T, want string, got []map[string]any) {
	t.Helper()
	data, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, want, string(data))
}

// Fixed is broken read the other way round.
func TestDiffCommand_Broken_Reversed(t *testing.T) {
	out := assertDiff(t, exitFound, "", writeTestInput(t, breakNew()), writeTestInput(t, breakOld))

	assert.Equal(t, "! broken reference shop/Deployment/api -> shop/ConfigMap/api-flags (env): not in input\n"+
		strings.ReplaceAll(brokenConfig+brokenKey+brokenPort, "! broken", "* fixed"), referenceLines(out))
}

// A finding on both sides is listed in no format, and nothing else differs from
// an output without references.
func TestDiffCommand_Broken_OnBothSides(t *testing.T) {
	before := writeTestInput(t, consumer("gone"))
	after := writeTestInput(t, consumer("gone")+configMapNamed("other"))

	assert.Equal(t, "+ resource shop/ConfigMap/other\n1 resource changed\n",
		assertDiff(t, exitFound, "", before, after))
	assert.Equal(t, "<!-- cartographer-diff -->\n"+
		"### Resources: 1 added, 0 removed, 0 changed · Links: 0 added, 0 removed\n\n"+
		"| Change | Resource | Depends on | Reason |\n| --- | --- | --- | --- |\n"+
		"| + resource | `shop/ConfigMap/other` |  |  |\n",
		assertDiff(t, exitFound, "", before, after, "-o", "markdown"))
	assert.JSONEq(t, `{"schemaVersion":1,"resources":{"added":["shop/ConfigMap/other"],"removed":[],"changed":[]},
		"links":{"added":[],"removed":[]},"broken":[],"fixed":[]}`,
		assertDiff(t, exitFound, "", before, after, "-o", "json"))

	assert.Empty(t, assertDiff(t, exitOK, "", before, before))
}

func TestDiffCommand_Broken_Skips(t *testing.T) {
	const (
		ignore = "metadata: {name: api, namespace: shop, annotations: {cartographer/ignore-missing: \"ConfigMap/gone: made elsewhere\"}}"
		plain  = "metadata: {name: api, namespace: shop}"
		// The subject is in a namespace that only other objects can bring in.
		binding = `apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: prom, namespace: shop}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: prom, namespace: monitoring}]
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec: {ingressClassName: nginx}
`
		inMonitoring = "---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: rules, namespace: monitoring}\n"
		ingressClass = "---\napiVersion: networking.k8s.io/v1\nkind: IngressClass\nmetadata: {name: traefik}\n"
		tlsIngress   = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec: {tls: [{secretName: web-tls}]}
`
		certificate = `---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec: {secretName: web-tls, issuerRef: {name: ca}}
---
apiVersion: cert-manager.io/v1
kind: Issuer
metadata: {name: ca, namespace: shop}
spec: {selfSigned: {}}
`
	)
	annotated := strings.Replace(consumer("gone"), plain, ignore, 1)
	require.Contains(t, annotated, "ignore-missing")

	tests := []struct {
		name          string
		before, after string
		want          string
	}{
		{name: "a new reference is broken", before: consumer("here") + configMapNamed("here"),
			after: consumer("gone") + configMapNamed("here"), want: brokenVolume},
		{name: "a new annotated reference", before: consumer("here") + configMapNamed("here"),
			after: annotated + configMapNamed("here")},
		{name: "annotated after is not fixed", before: consumer("gone"), after: annotated},
		{name: "annotated before, then not", before: annotated, after: consumer("gone"), want: brokenVolume},
		{name: "unrelated objects end an external skip", before: binding,
			after: binding + inMonitoring + ingressClass},
		{name: "external after is not fixed", before: binding + inMonitoring + ingressClass, after: binding},
		{name: "a Secret that a new Certificate makes", before: consumer("here") + configMapNamed("here"),
			after: consumer("here") + configMapNamed("here") + "---\n" + tlsIngress + certificate},
		{name: "created after is not fixed", before: tlsIngress, after: tlsIngress + certificate},
		{name: "the missing object is added", before: consumer("gone"), after: consumer("gone") + configMapNamed("gone"),
			want: "* fixed reference shop/Deployment/api -> shop/ConfigMap/gone (volume): not in input\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			code, stdout, stderr := run(t, "", "diff", before, after)

			assert.NotEqual(t, exitError, code, stderr)
			assert.Equal(t, tt.want, referenceLines(stdout))
		})
	}
}

func TestDiffCommand_Broken_Hashed(t *testing.T) {
	const oldName, newName = "cfg-4d7m6k5b42", "cfg-db69mc56tf"
	manifest := func(used, declared, key string) string {
		return `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          env: [{name: A, valueFrom: {configMapKeyRef: {name: ` + used + `, key: a}}}]
` + configMapNamed(declared) + "data: {" + key + ": x}\n"
	}
	before := writeTestInput(t, manifest(oldName, oldName, "b"))

	t.Run("a key missing on both sides", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, writeTestInput(t, manifest(newName, newName, "c")))

		assert.Contains(t, out, "(was "+oldName+")")
		assert.Empty(t, referenceLines(out))
	})

	t.Run("a key that the new one has", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, writeTestInput(t, manifest(newName, newName, "a")))

		assert.Equal(t, "* fixed reference shop/Deployment/api -> shop/ConfigMap/"+newName+
			` (env): key "a" not in input`+"\n", referenceLines(out))
	})

	t.Run("the old name still used", func(t *testing.T) {
		out := assertDiff(t, exitFound, "",
			writeTestInput(t, manifest(oldName, oldName, "a")), writeTestInput(t, manifest(oldName, newName, "a")))

		assert.NotContains(t, out, "(was ")
		assert.Equal(t, "! broken reference shop/Deployment/api -> shop/ConfigMap/"+oldName+
			" (env): not in input\n", referenceLines(out))
	})
}

// An excluded maker is in neither graph and still counts for check, so without
// it the broken reference is all that the change shows, and it is a change.
func TestDiffCommand_Broken_Excluded(t *testing.T) {
	const ingress = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec: {tls: [{secretName: web-tls}]}
`
	const certificate = `---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec: {secretName: web-tls}
`
	before, after := writeTestInput(t, ingress+certificate), writeTestInput(t, ingress)
	const broken = "! broken reference shop/Ingress/web -> shop/Secret/web-tls (tlsSecret): not in input\n"

	t.Run("an excluded maker goes", func(t *testing.T) {
		out := assertDiff(t, exitFound, "", before, after, "--exclude", "Certificate")

		assert.Equal(t, broken+"    at "+after+":1\n1 reference broken\n", out)
		markdown := assertDiff(t, exitFound, "", before, after, "--exclude", "Certificate", "-o", "markdown")
		assert.Contains(t, markdown, "### Broken by this change\n")
		assert.NotContains(t, markdown, "| Change |")
		assert.NotContains(t, markdown, "No dependency changes.")
	})

	t.Run("an excluded target is not broken", func(t *testing.T) {
		out := assertDiff(t, exitOK, "", writeTestInput(t, breakOld),
			writeTestInput(t, removeSettings.Replace(breakOld)), "--exclude", "ConfigMap/api-settings")

		assert.Empty(t, out)
	})
}

func TestDiffCommand_Broken_Refs(t *testing.T) {
	refs := writeTestInput(t, "nameReference:\n- {kind: ConfigMap, version: v1, "+
		"fieldSpecs: [{kind: Widget, group: example.com, path: spec/configName}]}\n")
	const widget = "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: shop}\n" +
		"spec: {configName: cfg}\n"
	before := writeTestInput(t, widget+configMapNamed("cfg"))
	after := writeTestInput(t, widget+configMapNamed("other"))

	assert.Contains(t, assertDiff(t, exitFound, "", before, after, "--refs", refs),
		"! broken reference shop/Widget.example.com/w -> shop/ConfigMap/cfg (configName): not in input\n")
	assert.NotContains(t, assertDiff(t, exitFound, "", before, after), "! broken")
}

func TestDiffCommand_Broken_Warnings(t *testing.T) {
	bad := func(entry string) string {
		return writeTestInput(t, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cfg, namespace: shop, "+
			"annotations: {cartographer/ignore-missing: "+entry+"}}\n")
	}
	before, after := bad("old-entry"), bad("new-entry")
	warning := `warning: shop/ConfigMap/cfg: cartographer/ignore-missing: entry "new-entry" has no reason`

	code, _, stderr := run(t, "", "diff", before, after)

	assert.Equal(t, exitFound, code)
	assert.Equal(t, 1, strings.Count(stderr, "warning: "), stderr)
	assert.Contains(t, stderr, warning)

	t.Run("for two equal inputs, once", func(t *testing.T) {
		code, _, stderr := run(t, "", "diff", after, after)

		assert.Equal(t, exitOK, code)
		assert.Equal(t, 1, strings.Count(stderr, "warning: "), stderr)
	})

	t.Run("quiet", func(t *testing.T) {
		code, _, stderr := run(t, "", "diff", before, after, "-q")

		assert.Equal(t, exitFound, code)
		assert.Empty(t, stderr)
	})
}

func TestDiffCommand_Broken_Hostile(t *testing.T) {
	before := writeTestInput(t, consumer("here")+configMapNamed("here"))
	after := writeTestInput(t, consumer(`"a|b\x60c\e[31m\n! x ##[error]<img>"`)+configMapNamed("here"))
	const printed = "a|b`c\\x1b[31m\\n! x ##\\x5berror]<img>"

	text := assertDiff(t, exitFound, "", before, after)
	assert.Equal(t, "! broken reference shop/Deployment/api -> shop/ConfigMap/"+printed+" (volume): not in input\n",
		referenceLines(text))
	assert.NotContains(t, text, "\x1b")

	markdown := assertDiff(t, exitFound, "", before, after, "-o", "markdown")
	assert.Contains(t, markdown, "| `shop/Deployment/api -> shop/ConfigMap/a\\x7cb\\x60c\\x1b[31m\\n! x "+
		"##\\x5berror]<img> (volume)` | `not in input` |\n")
	assert.NotContains(t, markdown, "\x1b")

	doc := assertDiff(t, exitFound, "", before, after, "-o", "json")
	assert.NotContains(t, doc, "\x1b")
	assert.NotContains(t, doc, "##[")
}

func TestDiffCommand_Broken_Size(t *testing.T) {
	var before, after strings.Builder
	for i := range 2_000 {
		name := fmt.Sprintf("%s-%04d", strings.Repeat("x", 60), i)
		head := "---\napiVersion: apps/v1\nkind: Deployment\nmetadata: {name: " + name + ", namespace: shop}\n" +
			"spec: {template: {spec: {volumes: [{name: v, configMap: {name: " + name + "}}]}}}\n"
		before.WriteString(head + configMapNamed(name))
		after.WriteString(head)
	}

	out := assertDiff(t, exitFound, "", writeTestInput(t, before.String()), writeTestInput(t, after.String()),
		"-o", "markdown")

	assert.Less(t, len(out), 60_000)
	assert.Equal(t, 20, strings.Count(out, "| `not in input` |"))
	assert.Contains(t, out, "\nand 1980 more\n\n### Resources: 0 added, 2000 removed")
}

func TestDiffCommand_Broken_Help(t *testing.T) {
	out := strings.Join(strings.Fields(assertDiff(t, exitOK, "", "--help")), " ")

	assert.Contains(t, out, "without --images, --selectors or a baseline. "+
		"A CustomResourceDefinition in either OLD or NEW counts for both.")
	assert.Contains(t, out, "A reference is listed as broken when check reports it for NEW, "+
		"and for OLD neither reports it nor skips it as external.")
	assert.Contains(t, out, "A reference is listed as fixed when check reports it for OLD, "+
		"and for NEW neither reports nor skips it.")
	assert.Contains(t, out, "check skips a reference as external when NEW declares no object in the namespace that it "+
		"points to, or none of its cluster-scoped kind.")
	assert.Contains(t, out, "A port that a Service or monitor selects is the same reference whichever object is named for it.")
	assert.Contains(t, out, "It is not fixed when the Service or monitor stays and no longer selects that object.")
	assert.Contains(t, out, "ConfigMaps and Secrets whose names differ only in a Kustomize hash are matched too")
}

// A reference that gets worse, or that NEW skips, is not fixed.
func TestDiffCommand_Broken_Parts(t *testing.T) {
	const (
		reader = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          env:
            - {name: A, valueFrom: {secretKeyRef: {name: db, key: password}}}
            - {name: B, valueFrom: {secretKeyRef: {name: db, key: user}}}
`
		bare    = "---\napiVersion: v1\nkind: Secret\nmetadata: {name: db, namespace: shop}\n"
		partial = bare + "stringData: {password: x}\n"
		other   = bare + "stringData: {pass: x}\n"
		full    = bare + "stringData: {password: x, user: y}\n"
		maker   = "---\napiVersion: external-secrets.io/v1\nkind: ExternalSecret\n" +
			"metadata: {name: db, namespace: shop}\nspec: {}\n"
		caller = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec: {defaultBackend: {service: {name: api, port: {name: http}}}}
`
		service = "---\napiVersion: v1\nkind: Service\nmetadata: {name: api, namespace: shop}\n"
		noPort  = service + "spec: {ports: [{name: web, port: 80}]}\n"

		secretGone = "! broken reference shop/Deployment/api -> shop/Secret/db (env): not in input\n"
		wasGone    = "* fixed reference shop/Deployment/api -> shop/Secret/db (env): not in input\n"
	)
	ignoring := func(manifest, name, target string) string {
		return strings.Replace(manifest, "name: "+name+", namespace: shop}",
			"name: "+name+", namespace: shop, annotations: {cartographer/ignore-missing: \""+target+": made elsewhere\"}}", 1)
	}

	tests := []struct {
		name          string
		before, after string
		want          string
	}{
		{"keys, the Secret goes", reader + bare, reader, secretGone},
		{"keys, the annotated Secret goes", reader + bare, ignoring(reader, "api", "Secret/db"), ""},
		{"keys, an ExternalSecret makes the Secret", reader + bare, reader + maker, ""},
		{"keys, the missing Secret comes without them", reader, reader + other, ""},
		// check skips the keys of both, so nothing says that the reference works.
		{"keys, the missing Secret comes empty", reader, reader + bare, ""},
		{"keys, the missing Secret comes without them, annotated", reader, ignoring(reader, "api", "Secret/db") + other, ""},
		{"keys, the missing Secret comes with one", reader, reader + partial, ""},
		{"keys, the missing Secret comes with both", reader, reader + full, wasGone},
		{"a port, the Service goes", caller + noPort, caller,
			"! broken reference shop/Ingress/web -> shop/Service/api (ingressBackend): not in input\n"},
		{"a port, the annotated Service goes", caller + noPort, ignoring(caller, "web", "Service/api"), ""},
		{"a port, the missing Service comes without it", caller, caller + noPort, ""},
		{"a port, the missing Service comes with it", caller, caller + service + "spec: {ports: [{name: http, port: 80}]}\n",
			"* fixed reference shop/Ingress/web -> shop/Service/api (ingressBackend): not in input\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			code, stdout, stderr := run(t, "", "diff", before, after)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, tt.want, referenceLines(stdout))
		})
	}
}

// The last object of a namespace or of a cluster-scoped kind makes check skip
// what needs it as external, and the input did hold it.
func TestDiffCommand_Broken_RemovedExternal(t *testing.T) {
	const (
		ingress = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec: {ingressClassName: nginx}
`
		class   = "---\napiVersion: networking.k8s.io/v1\nkind: IngressClass\nmetadata: {name: nginx}\n"
		binding = `apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: prom}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: NAME, namespace: monitoring}]
`
		account = "---\napiVersion: v1\nkind: ServiceAccount\nmetadata: {name: NAME, namespace: monitoring}\n"
		gateway = `apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: web, namespace: shop}
spec:
  listeners: [{name: l, protocol: HTTPS, tls: {certificateRefs: [{name: NAME, namespace: certs}]}}]
`
		secret      = "---\napiVersion: v1\nkind: Secret\nmetadata: {name: NAME, namespace: certs}\nstringData: {a: b}\n"
		brokenClass = "! broken reference shop/Ingress/web -> IngressClass/nginx (ingressClass): not in input\n"
	)
	named := func(manifest, name string) string { return strings.ReplaceAll(manifest, "NAME", name) }
	annotated := strings.Replace(ingress, "namespace: shop}",
		"namespace: shop, annotations: {cartographer/ignore-missing: \"IngressClass/nginx: of the cluster\"}}", 1)

	tests := []struct {
		name          string
		before, after string
		flags         []string
		want          string
	}{
		{name: "the only IngressClass", before: ingress + class, after: ingress, want: brokenClass},
		{name: "a ServiceAccount whose namespace empties", before: named(binding+account, "prom"),
			after: named(binding, "prom"),
			want:  "! broken reference ClusterRoleBinding/prom -> monitoring/ServiceAccount/prom (subject): not in input\n"},
		{name: "a target that was never declared", before: ingress + configMapNamed("old"),
			after: strings.Replace(ingress, "nginx", "other", 1)},
		{name: "an excluded target", before: ingress + class, after: ingress, flags: []string{"--exclude", "IngressClass"}},
		{name: "an annotated reference", before: ingress + class, after: annotated},
		{name: "a target that the cluster has anyway", before: named(binding+account, "default"),
			after: named(binding, "default")},
		{name: "a hashed rename", before: named(gateway+secret, "tls-4d7m6k5b42"),
			after: named(gateway+secret, "tls-db69mc56tf")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			code, stdout, stderr := run(t, "", append([]string{"diff", before, after}, tt.flags...)...)

			assert.NotEqual(t, exitError, code, stderr)
			assert.Equal(t, tt.want, referenceLines(stdout))
		})
	}

	t.Run("listed after the findings, at its line of NEW", func(t *testing.T) {
		const second = `---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: zed, namespace: shop}
spec: {defaultBackend: {service: {name: api, port: {number: 80}}}}
`
		const service = "---\napiVersion: v1\nkind: Service\nmetadata: {name: api, namespace: shop}\n"
		before := writeTestInput(t, ingress+second+class+service)
		after := writeTestInput(t, ingress+second)

		out := assertDiff(t, exitFound, "", before, after)

		assert.Contains(t, out, "! broken reference shop/Ingress/zed -> shop/Service/api (ingressBackend): not in input\n"+
			"    at "+after+":6\n"+brokenClass+"    at "+after+":1\n")
	})
}

// check reports these with --images and --selectors only.
func TestDiffCommand_Broken_OptInRules(t *testing.T) {
	before := consumer("here") + configMapNamed("here")
	after := writeTestInput(t, before+`---
apiVersion: apps/v1
kind: Deployment
metadata: {name: untagged, namespace: shop}
spec: {template: {metadata: {labels: {app: a}}, spec: {containers: [{name: c, image: nginx}]}}}
---
apiVersion: v1
kind: Service
metadata: {name: none, namespace: shop}
spec: {selector: {app: nothing}}
`)
	code, stdout, stderr := run(t, "", "check", after, "--images", "--selectors")
	require.Equal(t, exitFound, code, stderr)
	require.Contains(t, stdout, "image has no fixed tag or digest")
	require.Contains(t, stdout, "selects no pods in the input")

	out := assertDiff(t, exitFound, "", writeTestInput(t, before), after)

	assert.Empty(t, referenceLines(out))
}

func TestDiffCommand_Broken_Section(t *testing.T) {
	manifest := func(section string) string {
		return writeTestInput(t, `apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: web, namespace: shop}
spec: {listeners: [{name: https, protocol: HTTPS}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: api, namespace: shop}
spec: {parentRefs: [{name: web, sectionName: `+section+`}]}
`)
	}

	var doc struct{ Broken, Fixed []map[string]any }
	decode(t, assertDiff(t, exitFound, "", manifest("old"), manifest("new"), "-o", "json"), &doc)

	require.Len(t, doc.Broken, 1)
	require.Len(t, doc.Fixed, 1)
	assert.Equal(t, "new", doc.Broken[0]["section"])
	assert.Equal(t, "old", doc.Fixed[0]["section"])
}

func TestDiffCommand_Broken_Probe(t *testing.T) {
	manifest := func(port string) string {
		return writeTestInput(t, `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          image: api:1
          ports: [{name: http, containerPort: 80}]
          readinessProbe: {httpGet: {port: `+port+`}}
`)
	}
	good, typo := manifest("http"), manifest("htpp")
	const found = `shop/Deployment/api (readinessProbe): port "htpp" not in its container`

	assert.Equal(t, "! broken reference "+found+"\n", referenceLines(assertDiff(t, exitFound, "", good, typo)))
	assert.Equal(t, "* fixed reference "+found+"\n", referenceLines(assertDiff(t, exitFound, "", typo, good)))
	assert.Contains(t, assertDiff(t, exitFound, "", good, typo, "-o", "markdown"),
		"| `shop/Deployment/api (readinessProbe)` | `port \"htpp\" not in its container` |\n")
}

// A name may hold what ends the reference in the sentence.
func TestDiffCommand_Broken_ColonInName(t *testing.T) {
	before := writeTestInput(t, consumer("here")+configMapNamed("here"))
	after := writeTestInput(t, consumer(`"a: b"`)+configMapNamed("here"))

	assert.Contains(t, assertDiff(t, exitFound, "", before, after, "-o", "markdown"),
		"| `shop/Deployment/api -> shop/ConfigMap/a: b (volume)` | `not in input` |\n")
}

// check reports a port that a selector leads to only when nothing selected has
// it, and the object that it names is only one of those that lack it.
func TestDiffCommand_Broken_Selected(t *testing.T) {
	// workload has the container port, and service none of that name.
	workload := func(name, app, port string) string {
		return fmt.Sprintf(`---
apiVersion: apps/v1
kind: Deployment
metadata: {name: %s, namespace: shop}
spec:
  template:
    metadata: {labels: {app: %s}}
    spec: {containers: [{name: c, image: api:1, ports: [{name: %s, containerPort: 80}]}]}
`, name, app, port)
	}
	service := func(name, port string) string {
		return fmt.Sprintf(`---
apiVersion: v1
kind: Service
metadata: {name: %s, namespace: shop, labels: {app: api}}
spec: {selector: {app: api}, ports: [{name: %s, port: 80, targetPort: http}]}
`, name, port)
	}
	const (
		monitor = `---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: api, namespace: shop}
spec: {selector: {matchLabels: {app: api}}, endpoints: [{port: metrics}]}
`
		caller = `---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec: {defaultBackend: {service: {name: NAME, port: {name: admin}}}}
`
		reads = `---
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec: {template: {spec: {containers: [{name: c, image: api:1}]}}}
`
		secretKey = `---
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers: [{name: c, image: api:1, env: [{name: A, valueFrom: {secretKeyRef: {name: db, key: user}}}]}]
---
apiVersion: v1
kind: Secret
metadata: {name: db, namespace: shop}
stringData: {other: x}
`
		scraped = "shop/ServiceMonitor.monitoring.coreos.com/api -> shop/Service/a (selector): port metrics not in input\n"
		toA     = "shop/Service/api -> shop/Deployment/a (selector): port http not in input\n"
		toB     = "shop/Service/api -> shop/Deployment/b (selector): port http not in input\n"
	)
	svc := service("api", "web")
	a, b := workload("a", "api", "web"), workload("b", "api", "web")
	sa, sb := service("a", "web"), service("b", "web")

	tests := []struct {
		name          string
		before, after string
		want          string
	}{
		{name: "the named Service under a monitor goes", before: monitor + sa + sb, after: monitor + sb},
		{name: "the other Service under a monitor goes", before: monitor + sa + sb, after: monitor + sa},
		{name: "both Services under a monitor go", before: monitor + sa + sb, after: monitor},
		{name: "the monitor and its Service go", before: monitor + sa, want: "* fixed reference " + scraped},
		{name: "the first workload under a Service goes", before: svc + a + b, after: svc + b},
		{name: "the second workload under a Service goes", before: svc + a + b, after: svc + a},
		{name: "both workloads under a Service go", before: svc + a + b, after: svc},
		{name: "the Service and its workload go", before: svc + a, want: "* fixed reference " + toA},
		{name: "nothing is selected after a relabel", before: svc + a, after: svc + workload("a", "other", "web")},
		{name: "a relabel, and another workload has the port", before: svc + a,
			after: svc + workload("a", "other", "web") + workload("b", "api", "http")},
		{name: "the workload gains the port", before: svc + a, after: svc + workload("a", "api", "http"),
			want: "* fixed reference " + toA},
		{name: "a Service breaks with two workloads at fault",
			before: svc + workload("a", "api", "http") + workload("b", "api", "http"), after: svc + a + b,
			want: "! broken reference " + toA + "! broken reference " + toB},
		{name: "an Ingress names another Service", before: strings.Replace(caller, "NAME", "a", 1) + sa,
			after: strings.Replace(caller, "NAME", "b", 1) + sa + service("b", "admin"),
			want:  "* fixed reference shop/Ingress/web -> shop/Service/a (ingressBackend): port admin not in input\n"},
		{name: "a Secret goes with its reference", before: secretKey, after: reads,
			want: `* fixed reference shop/Deployment/api -> shop/Secret/db (env): key "user" not in input` + "\n"},
	}
	// Something that stays, so that neither side is empty.
	kept := configMapNamed("kept")
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, kept+tt.before), writeTestInput(t, kept+tt.after)

			out := assertDiff(t, exitFound, "", before, after)

			assert.Equal(t, tt.want, referenceLines(out))
		})
	}
}
