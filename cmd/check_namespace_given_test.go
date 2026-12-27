package cmd

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	// guessedEdges are what givenManifest("") links without -n, and givenEdges
	// what it links with -n prod.
	guessedEdges = []string{
		"default/Deployment/web -envFrom-> staging/Secret/creds",
		"default/RoleBinding/read -roleRef-> default/Role/reader",
		"default/RoleBinding/read -subject-> default/ServiceAccount/bot",
		"default/Service/front -selector-> prod/Deployment/mine",
		"default/Service/front -selector-> staging/Deployment/other",
	}
	givenEdges = []string{
		"prod/Deployment/web -envFrom-> prod/Secret/creds",
		"prod/RoleBinding/read -roleRef-> prod/Role/reader",
		"prod/RoleBinding/read -subject-> staging/ServiceAccount/bot",
		"prod/Service/front -selector-> prod/Deployment/mine",
	}
)

// givenManifest holds referrers that write own as their namespace, or none when
// own is empty: a pod that reads a Secret written in staging, a RoleBinding whose
// subject says staging, and a Service that pods of prod and of staging match.
func givenManifest(own string) string {
	if own != "" {
		own = ", namespace: " + own
	}
	return strings.ReplaceAll(`apiVersion: apps/v1
kind: Deployment
metadata: {name: web%NS%}
spec:
  template:
    spec:
      containers: [{name: c, image: "web:1", envFrom: [{secretRef: {name: creds}}]}]
---
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: staging}
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: bot%NS%}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: reader%NS%}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: read%NS%}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: reader}
subjects: [{kind: ServiceAccount, name: bot, namespace: staging}]
---
apiVersion: v1
kind: Service
metadata: {name: front%NS%}
spec: {selector: {app: front}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: mine, namespace: prod}
spec:
  template:
    metadata: {labels: {app: front}}
    spec: {containers: [{name: c, image: "front:1"}]}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: other, namespace: staging}
spec:
  template:
    metadata: {labels: {app: front}}
    spec: {containers: [{name: c, image: "front:1"}]}
`, "%NS%", own)
}

// namedFile writes content to app.yaml in a new folder, so that two inputs can
// have one title.
func namedFile(t *testing.T, content string) string {
	t.Helper()
	return filepath.Join(writeDir(t, map[string]string{"app.yaml": content}), "app.yaml")
}

func jsonEdges(t *testing.T, data []byte) []string {
	t.Helper()
	var doc struct {
		Edges []struct{ From, To, Reason string } `json:"edges"`
	}
	require.NoError(t, json.Unmarshal(data, &doc), "%s", data)
	var edges []string
	for _, e := range doc.Edges {
		edges = append(edges, e.From+" -"+e.Reason+"-> "+e.To)
	}
	return edges
}

// With -n, a manifest reads as one that wrote the namespace on every object that
// omits it. Without -n it does not, because the guess stays.
func TestAnalyzeCommand_NamespaceGiven_EveryFormat(t *testing.T) {
	unwritten, written := namedFile(t, givenManifest("")), namedFile(t, givenManifest("prod"))

	for _, format := range append([]string{"tree"}, allFormats...) {
		t.Run(format, func(t *testing.T) {
			needGraphviz(t, format)
			draw := func(args ...string) []byte {
				out := filepath.Join(t.TempDir(), "graph")
				return writtenBy(t, out, append(args, "-o", format)...)
			}

			want := draw(written)

			assert.Equal(t, string(want), string(draw(unwritten, "-n", "prod")))
			assert.NotEqual(t, string(want), string(draw(unwritten)), "without -n")
		})
	}
}

func TestAnalyzeCommand_NamespaceGiven_Links(t *testing.T) {
	manifest := givenManifest("")

	t.Run("json with -n", func(t *testing.T) {
		out := analyze(t, manifest, "json", false, "-n", "prod")

		assert.ElementsMatch(t, givenEdges, jsonEdges(t, out))
	})

	t.Run("json without -n", func(t *testing.T) {
		out := analyze(t, manifest, "json", false)

		assert.ElementsMatch(t, guessedEdges, jsonEdges(t, out))
	})

	for _, format := range []string{"dot", "mermaid", "svg"} {
		t.Run(format, func(t *testing.T) {
			given := analyze(t, manifest, format, false, "-n", "prod")
			guessed := analyze(t, manifest, format, false)

			// What nothing links is not drawn.
			assertNamed(t, given, resources{
				present: []string{"Deployment/mine", "Secret/creds", "ServiceAccount/bot"},
				absent:  []string{"Deployment/other"},
			})
			assertNamed(t, guessed, resources{present: []string{"Deployment/mine", "Deployment/other"}})
		})
	}

	t.Run("tree", func(t *testing.T) {
		code, stdout, stderr := run(t, manifest, "analyze", "-n", "prod")

		require.Equal(t, exitOK, code, stderr)
		assert.Contains(t, stdout, "prod/Secret/creds")
		assert.Contains(t, stdout, "staging/ServiceAccount/bot")
		assert.NotContains(t, stdout, "staging/Secret/creds")
		assert.NotContains(t, stdout, "Deployment/other")
	})
}

func TestCheckCommand_NamespaceGiven(t *testing.T) {
	const (
		secretGone  = "prod/Deployment/web -> prod/Secret/creds (envFrom)"
		subjectGone = "prod/RoleBinding/read -> staging/ServiceAccount/bot (subject)"
	)
	lines := map[string]func(finding string) string{
		formatText: func(f string) string { return "ERROR " + f + ": not in input\n" },
		formatGitHub: func(f string) string {
			return "title=cartographer::" + f + ": not in input"
		},
	}

	for _, format := range reportFormats {
		t.Run(format, func(t *testing.T) {
			code, stdout, stderr := run(t, givenManifest(""), "check", "-n", "prod", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			assert.Empty(t, stderr)
			if format == formatJSON {
				assertJSONReport(t, []byte(stdout), wantReport{found: []string{secretGone, subjectGone}})
				return
			}
			assert.Contains(t, stdout, lines[format](secretGone))
			assert.Contains(t, stdout, lines[format](subjectGone))
		})

		t.Run(format+" without -n", func(t *testing.T) {
			code, stdout, stderr := run(t, givenManifest(""), "check", "-o", format)

			assert.Equal(t, exitOK, code, stderr)
			assert.Empty(t, stderr)
			assert.NotContains(t, stdout, "Secret/creds")
			assert.NotContains(t, stdout, "ServiceAccount/bot")
		})
	}
}

func TestCheckCommand_NamespaceGiven_Cases(t *testing.T) {
	mount := "apiVersion: v1\nkind: Pod\nmetadata: {name: once}\n" +
		"spec: {volumes: [{name: v, secret: {secretName: creds}}]}\n---\n" +
		"apiVersion: v1\nkind: Secret\nmetadata: {name: creds, namespace: staging}\n"
	// Nothing but the subject says staging.
	subject := "apiVersion: v1\nkind: ServiceAccount\nmetadata: {name: bot}\n---\n" +
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata: {name: reader}\n---\n" +
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata: {name: read}\n" +
		"roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: reader}\n" +
		"subjects: [{kind: ServiceAccount, name: bot, namespace: staging}]\n"

	t.Run("the default namespace given by name", func(t *testing.T) {
		assertCheck(t, mount, wantReport{
			found:   []string{"default/Pod/once -> default/Secret/creds (volume)"},
			summary: "1 broken reference",
			line:    1,
		}, "-n", "default")
	})

	t.Run("a target that writes the given namespace", func(t *testing.T) {
		assertCheck(t, strings.Replace(mount, "staging", "prod", 1), wantReport{}, "-n", "prod")
	})

	// As for any reference into a namespace that the input has nothing of.
	t.Run("a subject in a namespace that the input lacks is external", func(t *testing.T) {
		assertCheck(t, subject, wantReport{
			skipped: []string{"prod/RoleBinding/read -> staging/ServiceAccount/bot (subject) external"},
			summary: "0 broken references; 1 skipped (1 external)",
		}, "-n", "prod")
	})
}

var (
	// customUnwritten is of a custom kind that has no CRD here and writes no
	// namespace, so only -n says that it has one.
	customUnwritten = "apiVersion: cert-manager.io/v1\nkind: Certificate\nmetadata: {name: web}\n"
	// bindsIntoProd is all in staging, but for its subject.
	bindsIntoProd = "apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\n" +
		"metadata: {name: reader, namespace: staging}\n---\n" +
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\n" +
		"metadata: {name: read, namespace: staging}\n" +
		"roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: reader}\n" +
		"subjects: [{kind: ServiceAccount, name: typo, namespace: prod}]\n"
)

const subjectTypo = "staging/RoleBinding/read -> prod/ServiceAccount/typo (subject)"

func TestCheckCommand_NamespaceGiven_CustomKind(t *testing.T) {
	external := wantReport{
		skipped: []string{subjectTypo + " external"},
		summary: "0 broken references; 1 skipped (1 external)",
	}
	clusterIssuer := "apiVersion: cert-manager.io/v1\nkind: ClusterIssuer\nmetadata: {name: ca}\n"
	clusterCRD := "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n" +
		"metadata: {name: certificates.cert-manager.io}\n" +
		"spec: {group: cert-manager.io, scope: Cluster, names: {kind: Certificate}}\n"

	tests := []struct {
		name, other string
		args        []string
		want        wantReport
	}{
		{"puts the given namespace in the input", customUnwritten, []string{"-n", "prod"},
			wantReport{found: []string{subjectTypo}, summary: "1 broken reference", line: 5}},
		{"says nothing of a namespace without -n", customUnwritten, nil, external},
		{"is not in a namespace other than the given one", customUnwritten, []string{"-n", "dev"}, external},
		{"a known cluster-scoped kind brings none", clusterIssuer, []string{"-n", "prod"}, external},
		{"a kind that its CRD says is cluster-scoped brings none", clusterCRD + "---\n" + customUnwritten,
			[]string{"-n", "prod"}, external},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCheckEveryFormat(t, bindsIntoProd+"---\n"+tt.other, tt.want, tt.args...)
		})
	}
}

func TestDiffCommand_NamespaceGiven_CustomKind(t *testing.T) {
	without := writeTestInput(t, customUnwritten)
	with := writeTestInput(t, customUnwritten+"---\n"+bindsIntoProd)
	lines := map[string]struct{ broken, fixed string }{
		formatText: {"! broken reference " + subjectTypo, "* fixed reference " + subjectTypo},
		formatJSON: {
			`"broken":[{"from":"staging/RoleBinding/read","to":"prod/ServiceAccount/typo"`,
			`"fixed":[{"from":"staging/RoleBinding/read","to":"prod/ServiceAccount/typo"`,
		},
		formatMarkdown: {"### Broken by this change", "Fixes 1 broken reference"},
	}
	// Without spaces, which differ between the formats and their alignment.
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }

	for _, format := range diffFormats {
		t.Run(format+" broken in NEW", func(t *testing.T) {
			out := assertDiff(t, exitFound, "", without, with, "-n", "prod", "-o", format)

			assert.Contains(t, squash(out), squash(lines[format].broken))
			assert.Contains(t, out, "prod/ServiceAccount/typo")
			assert.NotContains(t, squash(out), squash(lines[format].fixed))
		})

		t.Run(format+" fixed from OLD", func(t *testing.T) {
			out := assertDiff(t, exitFound, "", with, without, "-n", "prod", "-o", format)

			assert.Contains(t, squash(out), squash(lines[format].fixed))
			assert.NotContains(t, squash(out), squash(lines[format].broken))
		})

		t.Run(format+" without -n", func(t *testing.T) {
			for _, args := range [][]string{{without, with}, {with, without}} {
				out := assertDiff(t, exitFound, "", args[0], args[1], "-o", format)

				assert.NotContains(t, squash(out), squash(lines[format].broken))
				assert.NotContains(t, squash(out), squash(lines[format].fixed))
			}
		})
	}
}

// Both inputs are read with the CRDs of either, and -n then places what they say
// is namespaced, or what none says anything of.
func TestDiffCommand_NamespaceGiven_CRDOfOneInput(t *testing.T) {
	crd := func(kind, scope string) string {
		return "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n" +
			"metadata: {name: " + strings.ToLower(kind) + "s.cert-manager.io}\n" +
			"spec: {group: cert-manager.io, scope: " + scope + ", names: {kind: " + kind + "}}\n"
	}
	// Only the input with the CRD has this, so that the diff names its namespace.
	const beside = "---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: beside-crd}\n"
	reference := diffEntry{"staging/RoleBinding/read", "prod/ServiceAccount/typo", "subject"}

	// The Certificate is all that either input may have in prod for the binding.
	tests := []struct {
		name, kind, scope string
		inProd            bool
	}{
		{name: "a cluster-scoped kind", kind: "Certificate", scope: "Cluster"},
		{name: "a namespaced kind", kind: "Certificate", scope: "Namespaced", inProd: true},
		{name: "the CRD of another kind", kind: "Issuer", scope: "Cluster", inProd: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withCRD := writeTestInput(t, crd(tt.kind, tt.scope)+"---\n"+customUnwritten+beside)
			without := writeTestInput(t, customUnwritten+"---\n"+bindsIntoProd)
			// Neither input lists the Certificate as added or removed, so it has
			// one ID in both.
			ofCRD := []string{"CustomResourceDefinition/" + strings.ToLower(tt.kind) + "s.cert-manager.io",
				"prod/ConfigMap/beside-crd"}
			ofBinding := []string{"staging/Role/reader", "staging/RoleBinding/read"}
			var found []diffEntry
			if tt.inProd {
				found = []diffEntry{reference}
			}

			sides := []struct {
				name, old, new string
				removed, added []string
				broken, fixed  []diffEntry
			}{
				{"the CRD in OLD", withCRD, without, ofCRD, ofBinding, found, nil},
				{"the CRD in NEW", without, withCRD, ofBinding, ofCRD, nil, found},
			}
			for _, side := range sides {
				diff := func(t *testing.T, format string) string {
					t.Helper()
					return assertDiff(t, exitFound, "", side.old, side.new, "-n", "prod", "-o", format)
				}

				t.Run(side.name+"/json", func(t *testing.T) {
					var doc struct {
						Resources     struct{ Added, Removed, Changed []string }
						Broken, Fixed []diffEntry
					}
					decode(t, diff(t, formatJSON), &doc)

					assert.ElementsMatch(t, side.added, doc.Resources.Added)
					assert.ElementsMatch(t, side.removed, doc.Resources.Removed)
					assert.Empty(t, doc.Resources.Changed)
					assert.ElementsMatch(t, side.broken, doc.Broken)
					assert.ElementsMatch(t, side.fixed, doc.Fixed)
				})

				t.Run(side.name+"/text", func(t *testing.T) {
					out := diff(t, formatText)

					for _, id := range side.added {
						assert.Contains(t, out, "+ resource "+id+"\n")
					}
					for _, id := range side.removed {
						assert.Contains(t, out, "- resource "+id+"\n")
					}
					assert.NotContains(t, out, "Certificate.cert-manager.io/web")
					assert.Equal(t, len(side.broken) > 0, strings.Contains(out, "! broken reference "+subjectTypo), out)
					assert.Equal(t, len(side.fixed) > 0, strings.Contains(out, "* fixed reference "+subjectTypo), out)
				})

				t.Run(side.name+"/markdown", func(t *testing.T) {
					out := diff(t, formatMarkdown)

					for _, id := range side.added {
						assert.Contains(t, out, "| + resource | `"+id+"` |")
					}
					for _, id := range side.removed {
						assert.Contains(t, out, "| - resource | `"+id+"` |")
					}
					assert.NotContains(t, out, "Certificate.cert-manager.io/web")
					assert.Equal(t, len(side.broken) > 0, strings.Contains(out, "### Broken by this change"), out)
					assert.Equal(t, len(side.fixed) > 0, strings.Contains(out, "Fixes 1 broken reference"), out)
				})
			}
		})
	}
}

// kubectl apply -n gives a cluster-scoped object no namespace, so -n does not
// say where one that writes none looks, while it does for a namespaced one.
func TestCheckCommand_NamespaceGiven_ClusterScopedReferrer(t *testing.T) {
	refs := writeTestInput(t, "nameReference:\n- kind: Secret\n  fieldSpecs:\n"+
		"  - {kind: ClusterIssuer, group: cert-manager.io, path: spec/ca/secretName}\n")
	cluster := "apiVersion: cert-manager.io/v1\nkind: ClusterIssuer\nmetadata: {name: ca}\n" +
		"spec: {ca: {secretName: key}}\n---\n" +
		"apiVersion: v1\nkind: Secret\nmetadata: {name: key, namespace: cert-manager}\n---\n" +
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata: {name: reader}\n---\n" +
		"apiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRoleBinding\nmetadata: {name: read}\n" +
		"roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: reader}\n" +
		"subjects: [{kind: ServiceAccount, name: bot}]\n---\n" +
		"apiVersion: v1\nkind: ServiceAccount\nmetadata: {name: bot, namespace: cert-manager}\n"
	// Issuer is namespaced, and a known rule reads its Secret.
	namespaced := "---\napiVersion: cert-manager.io/v1\nkind: Issuer\nmetadata: {name: ca}\n" +
		"spec: {ca: {secretName: key}}\n"

	t.Run("a cluster-scoped referrer links", func(t *testing.T) {
		assertCheck(t, cluster, wantReport{}, "-n", "prod", "--refs", refs)
	})

	t.Run("a namespaced one stays in the given namespace", func(t *testing.T) {
		assertCheck(t, cluster+namespaced, wantReport{
			found:   []string{"prod/Issuer.cert-manager.io/ca -> prod/Secret/key (secretName)"},
			summary: "1 broken reference",
			line:    24,
		}, "-n", "prod", "--refs", refs)
	})

	t.Run("the links are those without -n", func(t *testing.T) {
		out := analyze(t, cluster, "json", false, "-n", "prod", "--refs", refs)

		assert.ElementsMatch(t, []string{
			"ClusterIssuer.cert-manager.io/ca -secretName-> cert-manager/Secret/key",
			"ClusterRoleBinding/read -roleRef-> ClusterRole/reader",
			"ClusterRoleBinding/read -subject-> cert-manager/ServiceAccount/bot",
		}, jsonEdges(t, out))
	})
}

// A pod whose labels cannot be read may match a selector of its own namespace,
// which -n gives to one that writes none.
func TestCheckCommand_NamespaceGiven_Selectors(t *testing.T) {
	pod := func(metadata, labels string) string {
		return "apiVersion: v1\nkind: Pod\nmetadata: {" + metadata + ", labels: " + labels + "}\n" +
			"spec: {containers: [{name: c, image: \"web:1\"}]}\n---\n"
	}
	service := func(namespace string) string {
		return "apiVersion: v1\nkind: Service\nmetadata: {name: front" + namespace + "}\n" +
			"spec: {selector: {app: nothing}}\n---\n"
	}
	// The pods of staging have labels that can be read, and they do not match.
	readable := pod("name: other, namespace: staging", "{app: other}")
	unreadable := pod("name: web", "{replicas: 1}")
	const inStaging = ", namespace: staging"

	tests := []struct {
		name  string
		input string
		args  []string
		want  string // the Service that is warned about, none when empty
	}{
		{"an unreadable pod of the given namespace", service(inStaging) + unreadable + readable,
			[]string{"-n", "prod"}, "staging/Service/front"},
		{"the same without -n, where it may be in staging", service(inStaging) + unreadable + readable,
			nil, ""},
		{"an unreadable pod that -n puts in staging", service(inStaging) + unreadable + readable,
			[]string{"-n", "staging"}, ""},
		{"an unreadable pod that writes staging", service(inStaging) + readable +
			pod("name: web, namespace: staging", "{replicas: 1}"), []string{"-n", "prod"}, ""},
		{"a Service that -n puts elsewhere than the unreadable pod", service("") +
			pod("name: web, namespace: staging", "{replicas: 1}") + pod("name: other", "{app: other}"),
			[]string{"-n", "prod"}, "prod/Service/front"},
	}
	for _, format := range reportFormats {
		for _, tt := range tests {
			t.Run(format+"/"+tt.name, func(t *testing.T) {
				args := append([]string{"check", "--selectors", "-o", format}, tt.args...)

				code, stdout, _ := run(t, tt.input, args...)

				if tt.want == "" {
					assert.Equal(t, exitOK, code)
					assert.NotContains(t, stdout, "app=nothing")
					return
				}
				assert.Equal(t, exitFound, code)
				switch format {
				case formatText:
					assert.Contains(t, stdout, "WARN "+tt.want+" -> app=nothing: selects no pods in the input\n")
				case formatGitHub:
					assert.Contains(t, stdout,
						"title=cartographer::"+tt.want+" -> app=nothing: selects no pods in the input")
				case formatJSON:
					assert.Contains(t, stdout, `"from": "`+tt.want+`"`)
				}
			})
		}
	}
}

func TestDiffCommand_NamespaceGiven(t *testing.T) {
	whole := strings.NewReplacer(
		"name: creds, namespace: staging", "name: creds, namespace: prod",
		"name: bot, namespace: staging", "name: bot",
	).Replace(givenManifest(""))
	before, after := writeTestInput(t, whole), writeTestInput(t, givenManifest(""))
	broken := map[string]string{
		formatText:     "! broken reference",
		formatJSON:     `"broken":[{`,
		formatMarkdown: "### Broken by this change",
	}

	for _, format := range diffFormats {
		t.Run(format, func(t *testing.T) {
			out := assertDiff(t, exitFound, "", before, after, "-n", "prod", "-o", format)

			assert.Contains(t, strings.Join(strings.Fields(out), ""), strings.ReplaceAll(broken[format], " ", ""))
			assert.Contains(t, out, "prod/Secret/creds")
			assert.Contains(t, out, "staging/ServiceAccount/bot")
		})

		t.Run(format+" without -n", func(t *testing.T) {
			out := assertDiff(t, exitFound, "", before, after, "-o", format)

			assert.NotContains(t, out, "! broken")
			assert.NotContains(t, out, "### Broken")
			if format == formatJSON {
				assert.Contains(t, strings.Join(strings.Fields(out), ""), `"broken":[]`)
			}
		})

		t.Run(format+" of one manifest with and without its namespaces", func(t *testing.T) {
			unwritten, written := writeTestInput(t, givenManifest("")), writeTestInput(t, givenManifest("prod"))

			out := assertDiff(t, exitOK, "", unwritten, written, "-n", "prod", "-o", format)

			assert.NotContains(t, out, "Secret/creds")
		})
	}
}

func TestWhyCommand_NamespaceGiven(t *testing.T) {
	file := writeTestInput(t, givenManifest(""))

	t.Run("the missing Secret of the given namespace is what is used", func(t *testing.T) {
		out := assertWhy(t, "", "prod/Secret/creds", "--file", file, "-n", "prod")

		assert.Contains(t, out, "Deployment/web")
	})

	t.Run("nothing uses the one written elsewhere", func(t *testing.T) {
		out := assertWhy(t, "", "staging/Secret/creds", "--file", file, "-n", "prod")

		assert.Equal(t, "nothing in the input depends on staging/Secret/creds\n", out)
	})

	t.Run("without -n it is used", func(t *testing.T) {
		out := assertWhy(t, "", "staging/Secret/creds", "--file", file)

		assert.Contains(t, out, "Deployment/web")
	})
}

// Only -n on file input says where an object that omits its namespace is.
func TestInputOptions_NamespaceGiven(t *testing.T) {
	file := writeTestInput(t, givenManifest(""))

	t.Run("a file with -n", func(t *testing.T) {
		assert.True(t, loadInput(t, config{}, "", file, "-n", "prod").namespaceGiven)
	})

	t.Run("a file without -n", func(t *testing.T) {
		assert.False(t, loadInput(t, config{}, "", file).namespaceGiven)
	})

	t.Run("a cluster, whose objects all write theirs", func(t *testing.T) {
		isolate(t)
		serveCluster(t, func(string) int { return 200 })

		assert.False(t, loadInput(t, config{}, "", "", "--cluster", "-n", "prod").namespaceGiven)
	})
}
