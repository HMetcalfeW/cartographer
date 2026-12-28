package cmd

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// placeholderShop holds one reference for each kind of name that is filled in
	// later.
	placeholderShop = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    metadata: {labels: {app: web}}
    spec:
      containers:
        - name: c
          image: ${IMAGE}
          ports: [{name: http, containerPort: 80}]
          readinessProbe: {httpGet: {port: "${PROBE}"}}
          envFrom: [{configMapRef: {name: "${CONFIG}"}}]
          env: [{name: A, valueFrom: {configMapKeyRef: {name: cfg, key: "${KEY}"}}}]
---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: shop}
data: {a: x}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop, labels: {app: web}}
spec: {selector: {app: web}, ports: [{name: http, port: 80, targetPort: "${TARGET}"}]}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: in, namespace: shop}
spec: {rules: [{http: {paths: [{backend: {service: {name: web, port: {name: "${PORT}"}}}}]}}]}
---
apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: m, namespace: shop}
spec: {selector: {matchLabels: {app: web}}, endpoints: [{port: "${METRICS}"}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: gw, namespace: shop}
spec: {listeners: [{name: http, port: 80, protocol: HTTP}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: r, namespace: shop}
spec: {parentRefs: [{name: gw, sectionName: "${SECTION}"}]}
`
	// notPlaceholders only looks like it.
	notPlaceholders = `apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop}
spec:
  containers:
    - name: c
      image: ${IMAGE}:latest
      envFrom:
        - configMapRef: {name: $NAME}
        - configMapRef: {name: $(NAME)}
        - configMapRef: {name: gone}
    - {name: d, image: "${REGISTRY}/app"}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: read, namespace: shop}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: sa, namespace: "${NS}"}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: view}
`
)

func TestCheckCommand_Placeholder(t *testing.T) {
	want := []struct{ id, text string }{
		{"shop/Deployment/api -> shop/ConfigMap/${CONFIG} (envFrom)", ""},
		{"shop/Deployment/api -> shop/ConfigMap/cfg (env)", ""},
		{"shop/Deployment/api -> shop/Deployment/api (readinessProbe)", ""},
		{"shop/Service/web -> shop/Deployment/api (selector)", ""},
		{"shop/Ingress/in -> shop/Service/web (ingressBackend)", ""},
		{"shop/ServiceMonitor.monitoring.coreos.com/m -> shop/Service/web (selector)", ""},
		{"shop/HTTPRoute/r -> shop/Gateway/gw (parentRef)", ""},
		{"shop/Deployment/api -> ${IMAGE} (unpinnedImage)", ""},
	}
	var skipped []string
	for _, w := range want {
		skipped = append(skipped, w.id+" placeholder")
	}
	const summary = "0 broken references; 8 skipped (8 placeholder)\n"

	for format, stdout := range map[string]string{formatText: summary, formatGitHub: summary, formatJSON: ""} {
		t.Run(format, func(t *testing.T) {
			code, got, stderr := run(t, placeholderShop, "check", "--images", "-o", format)

			assert.Equal(t, exitOK, code, stderr)
			assert.Empty(t, stderr)
			if format == formatJSON {
				assertJSONReport(t, []byte(got), wantReport{skipped: skipped})
				return
			}
			assert.Equal(t, stdout, got)
		})
	}
}

func TestCheckCommand_PlaceholderNotOne(t *testing.T) {
	const from = "shop/Pod/p -> "
	broken := []string{
		from + "shop/ConfigMap/$NAME (envFrom)",
		from + "shop/ConfigMap/$(NAME) (envFrom)",
		from + "shop/ConfigMap/gone (envFrom)",
	}
	warned := []string{from + "${IMAGE}:latest", from + "${REGISTRY}/app"}
	found := slices.Concat(broken, []string{warned[0] + " (unpinnedImage)", warned[1] + " (unpinnedImage)"})
	const summary = "3 broken references; 2 unpinned images; 1 skipped (1 external)\n"

	for _, format := range []string{formatText, formatGitHub, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, notPlaceholders, "check", "--images", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			if format == formatJSON {
				assertJSONReport(t, []byte(stdout), wantReport{
					found:   found,
					skipped: []string{"shop/RoleBinding/read -> ${NS}/ServiceAccount/sa (subject) external"},
				})
				return
			}
			level := map[string][2]string{
				formatText:   {"ERROR ", "WARN "},
				formatGitHub: {"::error title=cartographer::", "::warning title=cartographer::"},
			}[format]
			for _, id := range broken {
				assert.Contains(t, stdout, level[0]+id+": not in input")
			}
			for _, id := range warned {
				assert.Contains(t, stdout, level[1]+id+": image has no fixed tag or digest")
			}
			assert.Contains(t, stdout, summary)
		})
	}
}

func TestCheckCommand_PlaceholderImageDefaults(t *testing.T) {
	const manifest = `apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop}
spec:
  containers:
    - {name: a, image: "${A:-reg.io/nginx}"}
    - {name: b, image: "${B:-nginx}"}
    - {name: c, image: "${C:=nginx:latest}"}
    - {name: d, image: "${D:-a/b}:latest"}
    - {name: e, image: "${E:-reg.io:5000}/app"}
    - {name: f, image: "app:${F:-latest}"}
`
	const from = "shop/Pod/p -> "
	found := []string{from + "${D:-a/b}:latest (unpinnedImage)", from + "${E:-reg.io:5000}/app (unpinnedImage)"}
	skipped := []string{
		from + "${A:-reg.io/nginx} (unpinnedImage) placeholder",
		from + "${B:-nginx} (unpinnedImage) placeholder",
		from + "${C:=nginx:latest} (unpinnedImage) placeholder",
	}

	for format, warn := range map[string]string{formatText: "WARN ", formatGitHub: "::warning ", formatJSON: ""} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, manifest, "check", "--images", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			if format == formatJSON {
				assertJSONReport(t, []byte(stdout), wantReport{found: found, skipped: skipped})
				return
			}
			assert.Equal(t, 2, strings.Count(stdout, warn), stdout)
			assert.Contains(t, stdout, "2 unpinned images; 3 skipped (3 placeholder)\n")
		})
	}
}

// A templated name that a Service cannot reach hides no wrong targetPort.
func TestCheckCommand_PlaceholderUnreachablePort(t *testing.T) {
	manifest := func(target string) string {
		return `apiVersion: v1
kind: Pod
metadata: {name: web, namespace: shop, labels: {app: web}}
spec:
  containers: [{name: c, image: app:1, ports: [{name: http, containerPort: 80}]}]
  initContainers: [{name: i, image: app:1, ports: [{name: "${N}", containerPort: 81}]}]
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: web}, ports: [{port: 80, targetPort: ` + target + `}]}
`
	}
	const (
		id   = "shop/Service/web -> shop/Pod/web (selector)"
		line = id + ": port htp not in input"
	)

	for format, level := range map[string]string{formatText: "ERROR ", formatGitHub: "::error ", formatJSON: ""} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, manifest("htp"), "check", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			if format == formatJSON {
				assertJSONReport(t, []byte(stdout), wantReport{found: []string{id}})
				return
			}
			assert.Contains(t, stdout, level)
			assert.Contains(t, stdout, line)

			code, stdout, stderr = run(t, manifest("http"), "check", "-o", format)
			assert.Equal(t, exitOK, code, stderr)
			assert.Empty(t, stdout)
		})
	}

	t.Run("diff", func(t *testing.T) {
		before, after := writeTestInput(t, manifest("http")), writeTestInput(t, manifest("htp"))

		assert.Equal(t, "! broken reference "+line+"\n", referenceLines(assertDiff(t, exitFound, "", before, after)))
		var doc struct{ Broken []struct{ Port string } }
		decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &doc)
		require.Len(t, doc.Broken, 1)
		assert.Equal(t, "htp", doc.Broken[0].Port)
		assert.Contains(t, assertDiff(t, exitFound, "", before, after, "-o", "markdown"), "### Broken by this change")
	})
}

// A declared name counts only as far as it could become the one that is asked
// for.
func TestCheckCommand_PlaceholderDeclaredName(t *testing.T) {
	const manifest = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    metadata: {labels: {app: web}}
    spec:
      containers:
        - name: c
          image: app:1
          ports: [{name: "metrics-${N}", containerPort: 80}]
          readinessProbe: {httpGet: {port: http}}
          env: [{name: A, valueFrom: {configMapKeyRef: {name: cfg, key: b}}}]
---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: shop}
data: {"app-${ENV}.yaml": x}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: web}, ports: [{name: "web-${N}", port: 80, targetPort: http}]}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: in, namespace: shop}
spec: {rules: [{http: {paths: [{backend: {service: {name: web, port: {name: http}}}}]}}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: gw, namespace: shop}
spec: {listeners: [{name: "tls-${N}", port: 443, protocol: HTTPS}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: r, namespace: shop}
spec: {parentRefs: [{name: gw, sectionName: https}]}
`
	lines := map[string]string{
		"shop/Deployment/api -> shop/ConfigMap/cfg (env)":      `key "b" not in input`,
		"shop/Deployment/api (readinessProbe)":                 `port "http" not in its container`,
		"shop/Service/web -> shop/Deployment/api (selector)":   "port http not in input",
		"shop/Ingress/in -> shop/Service/web (ingressBackend)": "port http not in input",
		"shop/HTTPRoute/r -> shop/Gateway/gw (parentRef)":      `section "https" not in input`,
	}

	for _, format := range []string{formatText, formatGitHub, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, manifest, "check", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			if format == formatJSON {
				assertJSONReport(t, []byte(stdout), wantReport{found: []string{
					"shop/Deployment/api -> shop/ConfigMap/cfg (env)",
					"shop/Deployment/api -> shop/Deployment/api (readinessProbe)",
					"shop/Service/web -> shop/Deployment/api (selector)",
					"shop/Ingress/in -> shop/Service/web (ingressBackend)",
					"shop/HTTPRoute/r -> shop/Gateway/gw (parentRef)",
				}})
				return
			}
			for id, problem := range lines {
				assert.Contains(t, stdout, id+": "+problem)
			}
			assert.Contains(t, stdout, "5 broken references\n")
		})
	}

	// A key that can never be the missing one does not fix it when it comes.
	const before = `apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop}
spec:
  containers: [{name: c, image: app:1, env: [{name: A, valueFrom: {configMapKeyRef: {name: cfg, key: b}}}]}]
---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: shop}
data: {a: x}
`
	for _, tt := range []struct {
		name, added, want string
	}{
		{"diff of a key that cannot be it", `"app-${ENV}.yaml"`, ""},
		{"diff of a key that may be it", `"${KEY}"`,
			"* fixed reference shop/Pod/p -> shop/ConfigMap/cfg (env): key \"b\" not in input\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			after := strings.Replace(before, "data: {a: x}", "data: {a: x, "+tt.added+": y}", 1)
			old, changed := writeTestInput(t, before), writeTestInput(t, after)

			assert.Equal(t, tt.want, referenceLines(assertDiff(t, exitFound, "", old, changed)))
			var doc struct{ Broken, Fixed []struct{ Key string } }
			decode(t, assertDiff(t, exitFound, "", old, changed, "-o", "json"), &doc)
			assert.Empty(t, doc.Broken)
			assert.Len(t, doc.Fixed, strings.Count(tt.want, "\n"))
			markdown := assertDiff(t, exitFound, "", old, changed, "-o", "markdown")
			assert.Equal(t, tt.want != "", strings.Contains(markdown, "Fixes 1 broken reference"))
		})
	}
}

// A cluster holds a name as it is, and nothing fills it in later.
func TestCheckCommand_PlaceholderFromCluster(t *testing.T) {
	const id = "default/Deployment/web -> default/ConfigMap/${CONFIG} (envFrom)"
	isolate(t)
	serveLists(t, map[string]string{
		"deployments": `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default"},` +
			`"spec":{"template":{"spec":{"containers":[{"name":"c","envFrom":[{"configMapRef":{"name":"${CONFIG}"}}]}]}}}}`,
	})

	code, stdout, stderr := call("", "check", "--cluster", "-o", "json")

	assert.Equal(t, exitFound, code, stderr)
	assertJSONReport(t, []byte(stdout), wantReport{found: []string{id}})
}

func TestDiffCommand_Placeholder(t *testing.T) {
	const (
		plain = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: [{name: c, image: app:1,
  ports: [{name: http, containerPort: 80}], envFrom: [{configMapRef: {name: gone}}]}]}}}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: shop}
data: {a: x}
`
		line = "shop/Deployment/api -> shop/ConfigMap/gone (envFrom): not in input\n"
	)
	later := strings.Replace(plain, "name: gone", `name: "${CONFIG}"`, 1)

	for _, tt := range []struct {
		name          string
		before, after string
		want          string
	}{
		{"names filled in later come", plain, placeholderShop, "* fixed reference " + line},
		{"names filled in later go", placeholderShop, plain, "! broken reference " + line},
		{"they stay", placeholderShop, placeholderShop + "---\n" + configMapNamed("other"), ""},
		{"one comes alone", later, later + "---\n" + configMapNamed("other"), ""},
		{"one goes alone", later, strings.Replace(later, `envFrom: [{configMapRef: {name: "${CONFIG}"}}]`, "tty: true", 1), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			out := assertDiff(t, exitFound, "", before, after)
			assert.Equal(t, tt.want, referenceLines(out))

			var doc struct{ Broken, Fixed []struct{ From string } }
			decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &doc)
			assert.Len(t, append(doc.Broken, doc.Fixed...), strings.Count(tt.want, "\n"))

			markdown := assertDiff(t, exitFound, "", before, after, "-o", "markdown")
			assert.Equal(t, strings.HasPrefix(tt.want, "!"), strings.Contains(markdown, "### Broken by this change"))
			assert.Equal(t, strings.HasPrefix(tt.want, "*"), strings.Contains(markdown, "Fixes 1 broken reference"))
		})
	}
}

// What the change removes was there under the very name, so diff reports it.
func TestDiffCommand_PlaceholderRemoved(t *testing.T) {
	const (
		consumers = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    metadata: {labels: {app: web}}
    spec:
      containers:
        - name: c
          image: app:1
          envFrom: [{configMapRef: {name: "${APP}-cfg"}}]
          env: [{name: A, valueFrom: {configMapKeyRef: {name: cfg, key: "${KEY}"}}}]
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: in, namespace: shop}
spec: {rules: [{http: {paths: [{backend: {service: {name: web, port: {name: "${PORT}"}}}}]}}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata: {name: r, namespace: shop}
spec: {parentRefs: [{name: gw, sectionName: "${SECTION}"}]}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: read, namespace: shop}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: "${SA}", namespace: ops}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: view}
`
		parts = `---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: shop}
data: {"${KEY}": x}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {ports: [{name: "${PORT}", port: 80}]}
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata: {name: gw, namespace: shop}
spec: {listeners: [{name: "${SECTION}", port: 80, protocol: HTTP}]}
`
		targets = `---
apiVersion: v1
kind: ConfigMap
metadata: {name: "${APP}-cfg", namespace: shop}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: "${SA}", namespace: ops}
`
	)
	gone := strings.NewReplacer(`data: {"${KEY}": x}`, "data: {a: x}", `name: "${PORT}", port: 80`,
		"name: http, port: 80", `listeners: [{name: "${SECTION}"`, "listeners: [{name: http").Replace(parts)
	before := writeTestInput(t, consumers+parts+targets)
	after := writeTestInput(t, consumers+gone)
	lines := []string{
		"shop/Deployment/api -> shop/ConfigMap/${APP}-cfg (envFrom): not in input",
		"shop/RoleBinding/read -> ops/ServiceAccount/${SA} (subject): not in input",
		`shop/Deployment/api -> shop/ConfigMap/cfg (env): key "${KEY}" not in input`,
		"shop/Ingress/in -> shop/Service/web (ingressBackend): port ${PORT} not in input",
		`shop/HTTPRoute/r -> shop/Gateway/gw (parentRef): section "${SECTION}" not in input`,
	}

	t.Run(formatText, func(t *testing.T) {
		got := referenceLines(assertDiff(t, exitFound, "", before, after))

		for _, line := range lines {
			assert.Contains(t, got, "! broken reference "+line+"\n")
		}
		assert.Equal(t, len(lines), strings.Count(got, "\n"), got)
	})
	t.Run(formatJSON, func(t *testing.T) {
		var doc struct{ Broken, Fixed []struct{ To string } }
		decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &doc)

		assert.Len(t, doc.Broken, len(lines))
		assert.Empty(t, doc.Fixed)
	})
	t.Run(formatMarkdown, func(t *testing.T) {
		got := assertDiff(t, exitFound, "", before, after, "-o", "markdown")

		assert.Contains(t, got, "### Broken by this change")
		for _, name := range []string{"${APP}-cfg", "${SA}", "${KEY}", "${PORT}", "${SECTION}"} {
			assert.Contains(t, got, name)
		}
		assert.NotContains(t, got, "Fixes ")
	})
	t.Run("nothing removed", func(t *testing.T) {
		more := writeTestInput(t, consumers+parts+targets+configMapNamed("other"))

		assert.Empty(t, referenceLines(assertDiff(t, exitFound, "", before, more)))
	})

	// Only one of a consumer and its target may write metadata.namespace.
	bare := strings.NewReplacer(", namespace: shop}", "}")
	for _, side := range []struct {
		name, before, after, from, to string
	}{
		{
			name: "the target writes no namespace", before: consumers + bare.Replace(targets), after: consumers,
			from: "shop/Deployment/api", to: "shop/ConfigMap/${APP}-cfg",
		},
		{
			name: "the consumer writes no namespace", before: bare.Replace(consumers) + targets,
			after: bare.Replace(consumers),
			from:  "default/Deployment/api", to: "default/ConfigMap/${APP}-cfg",
		},
	} {
		before, after := writeTestInput(t, side.before), writeTestInput(t, side.after)

		t.Run(side.name+" "+formatText, func(t *testing.T) {
			got := referenceLines(assertDiff(t, exitFound, "", before, after))

			assert.Contains(t, got, "! broken reference "+side.from+" -> "+side.to+" (envFrom): not in input\n")
		})
		t.Run(side.name+" "+formatJSON, func(t *testing.T) {
			var doc struct{ Broken, Fixed []struct{ To string } }
			decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &doc)

			assert.Contains(t, doc.Broken, struct{ To string }{side.to})
			assert.Empty(t, doc.Fixed)
		})
		t.Run(side.name+" "+formatMarkdown, func(t *testing.T) {
			got := assertDiff(t, exitFound, "", before, after, "-o", "markdown")

			assert.Contains(t, got, "### Broken by this change")
			assert.Contains(t, got, "${APP}-cfg")
			assert.NotContains(t, got, "Fixes ")
		})
	}
	// Nothing was ever there, with or without a namespace.
	t.Run("never there and no namespace", func(t *testing.T) {
		before := writeTestInput(t, bare.Replace(consumers))
		more := writeTestInput(t, bare.Replace(consumers)+configMapNamed("other"))

		assert.Empty(t, referenceLines(assertDiff(t, exitFound, "", before, more)))
	})
}

// What the change no longer makes was there, so diff reports it.
func TestDiffCommand_PlaceholderMakerRemoved(t *testing.T) {
	const (
		consumer = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: c
          image: app:1
          envFrom: [{secretRef: {name: "${APP}-tls"}}]
          env: [{name: A, valueFrom: {secretKeyRef: {name: "${A}", key: "${A}"}}}]
`
		declared = `---
apiVersion: v1
kind: Secret
metadata: {name: "${APP}-tls", namespace: shop}
`
		keyless = `---
apiVersion: v1
kind: Secret
metadata: {name: "${A}", namespace: shop}
data: {other: eA==}
`
		keyed = `---
apiVersion: v1
kind: Secret
metadata: {name: "${A}", namespace: shop}
data: {"${A}": eA==}
`
		sealedKeys = `---
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata: {name: "${A}", namespace: shop}
`
		externalSecret = `---
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata: {name: tls, namespace: shop}
spec: {target: {name: "${APP}-tls"}}
`
		certificate = `---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: tls, namespace: shop}
spec: {secretName: "${APP}-tls"}
`
		sealedSecret = `---
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata: {name: "${APP}-tls", namespace: shop}
`
		whole = "shop/Deployment/api -> shop/Secret/${APP}-tls (envFrom): not in input"
		key   = `shop/Deployment/api -> shop/Secret/${A} (env): key "${A}" not in input`
	)

	for _, tt := range []struct {
		name          string
		before, after string
		want, named   string
	}{
		{"an ExternalSecret goes", consumer + keyed + externalSecret, consumer + keyed, whole, "${APP}-tls"},
		{"a Certificate goes", consumer + keyed + certificate, consumer + keyed, whole, "${APP}-tls"},
		{"a SealedSecret goes", consumer + keyed + sealedSecret, consumer + keyed, whole, "${APP}-tls"},
		{"the maker of a key goes", consumer + declared + keyless + sealedKeys, consumer + declared + keyless, key, `"${A}"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			t.Run(formatText, func(t *testing.T) {
				got := referenceLines(assertDiff(t, exitFound, "", before, after))

				assert.Equal(t, "! broken reference "+tt.want+"\n", got)
			})
			t.Run(formatJSON, func(t *testing.T) {
				var doc struct{ Broken, Fixed []struct{ From string } }
				decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &doc)

				require.Len(t, doc.Broken, 1)
				assert.Equal(t, "shop/Deployment/api", doc.Broken[0].From)
				assert.Empty(t, doc.Fixed)
			})
			t.Run(formatMarkdown, func(t *testing.T) {
				got := assertDiff(t, exitFound, "", before, after, "-o", "markdown")

				assert.Contains(t, got, "### Broken by this change")
				assert.Contains(t, got, tt.named)
				assert.NotContains(t, got, "Fixes ")
			})
		})
	}

	for _, tt := range []struct{ name, before, after string }{
		{"declared, then made", consumer + keyed + declared, consumer + keyed + externalSecret},
		{"made, then declared", consumer + keyed + externalSecret, consumer + keyed + declared},
		{"a key declared, then made", consumer + declared + keyed, consumer + declared + sealedKeys},
		{"a key made, then declared", consumer + declared + sealedKeys, consumer + declared + keyed},
		{"the makers stay", consumer + keyless + sealedKeys + externalSecret,
			consumer + keyless + sealedKeys + externalSecret + configMapNamed("other")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := writeTestInput(t, tt.before), writeTestInput(t, tt.after)

			assert.Empty(t, referenceLines(assertDiff(t, exitFound, "", before, after)))

			var doc struct{ Broken, Fixed []struct{ From string } }
			decode(t, assertDiff(t, exitFound, "", before, after, "-o", "json"), &doc)
			assert.Empty(t, doc.Broken)
			assert.Empty(t, doc.Fixed)

			markdown := assertDiff(t, exitFound, "", before, after, "-o", "markdown")
			assert.NotContains(t, markdown, "### Broken by this change")
			assert.NotContains(t, markdown, "Fixes ")
		})
	}
}

// A "${...}" in a number field is a number, which a probe or Service may ask for
// without any declaration.
func TestDiffCommand_PlaceholderNumberPort(t *testing.T) {
	const (
		deployment = `apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    metadata: {labels: {app: web}}
    spec:
      containers:
        - name: c
          image: app:1
          ports: [{containerPort: "${PORT}", name: "${NAME}"}]
`
		asks = `          livenessProbe: {httpGet: {port: "${PORT}"}}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: web}, ports: [{port: 80, targetPort: "${PORT}"}]}
`
		named = `          readinessProbe: {httpGet: {port: "${NAME}"}}
`
		line = `shop/Deployment/api (readinessProbe): port "${NAME}" not in its container`
	)
	// What each format writes when nothing is broken, and when the name is.
	none := map[string]string{formatText: "! broken", formatJSON: `"port": "${PORT}"`, formatMarkdown: "Broken by"}
	broken := map[string]string{
		formatText: "! broken reference " + line, formatJSON: `"port": "${NAME}"`, formatMarkdown: "Broken by",
	}
	before := writeTestInput(t, deployment)

	for _, format := range diffFormats {
		t.Run(format, func(t *testing.T) {
			_, stdout, stderr := run(t, deployment+asks, "diff", "-o", format, before, "-")
			assert.Empty(t, stderr)
			assert.NotContains(t, stdout, none[format])

			renamed := strings.Replace(deployment, `, name: "${NAME}"`, "", 1)
			code, stdout, stderr := run(t, renamed+named, "diff", "-o", format,
				writeTestInput(t, deployment+named), "-")
			assert.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, broken[format])
		})
	}
}

func TestCheckCommand_PlaceholderMaybeSelected(t *testing.T) {
	const manifests = `apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: m, namespace: shop}
spec: {selector: {matchLabels: {app: "${APP}"}}, endpoints: [{port: metrics}]}
---
apiVersion: v1
kind: Service
metadata: {name: b, namespace: shop, labels: {app: "${APP}"}}
spec: {ports: [{name: other, port: 80}]}
---
apiVersion: v1
kind: Service
metadata: {name: c, namespace: shop, labels: {app: web}}
spec: {ports: [{name: metrics, port: 80}]}
`
	code, stdout, stderr := run(t, manifests, "check")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "1 skipped (1 placeholder)")

	code, stdout, stderr = run(t, strings.Replace(manifests, "name: metrics, port", "name: http, port", 1), "check")
	assert.Equal(t, exitFound, code, stderr)
	assert.Contains(t, stdout, "port metrics not in input")

	fixed := strings.Replace(manifests, "name: other, port", "name: metrics, port", 1)
	_, stdout, stderr = run(t, fixed, "diff", writeTestInput(t, manifests), "-")
	assert.Empty(t, stderr)
	assert.NotContains(t, stdout, "fixed reference")
}

func TestCheckCommand_PlaceholderServiceNumber(t *testing.T) {
	const manifests = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: in, namespace: shop}
spec: {rules: [{http: {paths: [{backend: {service: {name: web, port: {number: 80}}}}]}}]}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {ports: [{port: "${P}"}]}
`
	named := strings.Replace(manifests, "number: 80", "name: http", 1)

	for _, format := range []string{formatText, formatGitHub, formatJSON} {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, manifests, "check", "-o", format)
			assert.Equal(t, exitOK, code, stderr)
			assert.NotContains(t, stdout, "port 80 not in input")

			code, stdout, stderr = run(t, named, "check", "-o", format)
			assert.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, map[string]string{
				formatText: "port http not in input", formatGitHub: "port http not in input",
				formatJSON: `"port": "http"`,
			}[format])
		})
	}

	_, stdout, _ := run(t, manifests, "check")
	assert.Contains(t, stdout, "1 skipped (1 placeholder)")
}

func TestDiffCommand_PlaceholderServiceNumber(t *testing.T) {
	const manifests = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: in, namespace: shop}
spec: {rules: [{http: {paths: [{backend: {service: {name: web, port: {number: 80}}}}]}}]}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {ports: [{port: 81}]}
`
	before := writeTestInput(t, manifests)
	later := strings.Replace(manifests, "port: 81", `port: "${P}"`, 1)
	mended := strings.Replace(manifests, "port: 81", "port: 80", 1)

	for _, format := range diffFormats {
		t.Run(format, func(t *testing.T) {
			_, stdout, stderr := run(t, later, "diff", "-o", format, before, "-")
			assert.Empty(t, stderr)
			assert.NotContains(t, stdout, map[string]string{
				formatText: "reference", formatJSON: `"port": "80"`, formatMarkdown: "broken reference",
			}[format])

			_, stdout, stderr = run(t, mended, "diff", "-o", format, before, "-")
			assert.Empty(t, stderr)
			assert.Contains(t, stdout, map[string]string{
				formatText: "port 80 not in input", formatJSON: `"port": "80"`, formatMarkdown: "Fixes 1 broken reference",
			}[format])
		})
	}
}

// A finding that filling in may remove is skipped, and the same input without
// the "${...}" reports it.
func TestCheckCommand_PlaceholderMonitorUnsure(t *testing.T) {
	const (
		neverBlamed = `apiVersion: monitoring.coreos.com/v1
kind: PodMonitor
metadata: {name: m, namespace: shop}
spec:
  selector: {matchExpressions: [{key: tier, operator: NotIn, values: [batch]}]}
  podMetricsEndpoints: [{port: metrics}]
---
apiVersion: v1
kind: Pod
metadata: {name: smoke, namespace: shop, labels: {tier: test}}
spec: {containers: [{name: c, image: "a:1"}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: worker, namespace: shop}
spec:
  template:
    metadata: {labels: {tier: "${TIER}"}}
    spec: {containers: [{name: c, image: "a:1", ports: [{name: http, containerPort: 80}]}]}
`
		namespace = `apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata: {name: m, namespace: mon}
spec:
  selector: {matchLabels: {app: web}}
  namespaceSelector: {matchNames: [shop, "${NS}"]}
  endpoints: [{port: metrics}]
---
apiVersion: v1
kind: Service
metadata: {name: a, namespace: shop, labels: {app: web}}
spec: {ports: [{name: other, port: 80}]}
---
apiVersion: v1
kind: Service
metadata: {name: b, namespace: prod, labels: {app: web}}
spec: {ports: [{name: metrics, port: 80}]}
`
	)
	for name, tt := range map[string]struct{ manifests, later, plain string }{
		"a source that is never blamed": {neverBlamed, `"${TIER}"`, "web"},
		"a filled in namespace":         {namespace, `, "${NS}"`, ""},
	} {
		for _, format := range []string{formatText, formatGitHub, formatJSON} {
			t.Run(name+" "+format, func(t *testing.T) {
				code, stdout, stderr := run(t, tt.manifests, "check", "-o", format)
				assert.Equal(t, exitOK, code, stderr)
				assert.Contains(t, stdout, "placeholder")

				code, stdout, stderr = run(t, strings.Replace(tt.manifests, tt.later, tt.plain, 1), "check", "-o", format)
				assert.Equal(t, exitFound, code, stderr)
				assert.NotContains(t, stdout, "placeholder")
				assert.Contains(t, stdout, "metrics")
			})
		}
	}
}

func TestDiffCommand_PlaceholderServiceNumbersDiffer(t *testing.T) {
	const manifests = `apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: web}, ports: [{port: "${A}", targetPort: http}, {port: "${B}", targetPort: dns, protocol: UDP}]}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec: {selector: {app: web}, ports: [{port: "${A}", targetPort: dns}]}
---
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: shop, labels: {app: web}}
spec:
  containers:
    - name: c
      ports: [{name: http, containerPort: 80}, {name: dns, containerPort: 53, protocol: TCP}]
`
	before := writeTestInput(t, manifests)
	moved := strings.Replace(manifests, "protocol: TCP", "protocol: UDP", 1)

	for _, format := range diffFormats {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, moved, "diff", "-o", format, before, "-")
			assert.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, map[string]string{
				formatText: "TCP port dns not in input", formatJSON: `"protocol": "TCP"`,
				formatMarkdown: "TCP port dns not in input",
			}[format])

			code, stdout, stderr = run(t, manifests, "diff", "-o", format, before, "-")
			assert.Equal(t, exitOK, code, stderr)
			assert.NotContains(t, stdout, "not in input")
		})
	}
}
