package cmd

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// sameNamesYAML is one release installed in two namespaces.
	sameNamesYAML = `
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: one}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: one}
spec:
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: web, envFrom: [{secretRef: {name: creds}}]}]}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: one}
spec: {selector: {app: web}}
---
apiVersion: v1
kind: Secret
metadata: {name: creds, namespace: two}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: two}
spec:
  template:
    metadata: {labels: {app: web}}
    spec: {containers: [{name: web, envFrom: [{secretRef: {name: creds}}]}]}
---
apiVersion: v1
kind: Service
metadata: {name: web, namespace: two}
spec: {selector: {app: web}}
`

	// partlyNamespacedYAML is a chart that writes the namespace on only some
	// objects.
	partlyNamespacedYAML = `
apiVersion: v1
kind: Service
metadata: {name: web}
spec: {selector: {app: web}}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  tls: [{secretName: tls}]
  rules: [{http: {paths: [{backend: {service: {name: web}}}]}}]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: prod}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: v1
kind: Secret
metadata: {name: tls, namespace: prod}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: view, namespace: prod}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
`

	twoGeneratedYAML = generateNameYAML + "---" + generateNameYAML

	oneNamespaceYAML = `
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: view, namespace: prod}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: view}
subjects: [{kind: ServiceAccount, name: bot, namespace: prod}]
`
)

func TestAnalyzeCommand_SameNamesInTwoNamespaces(t *testing.T) {
	assertEveryFormat(t, sameNamesYAML,
		resources{present: []string{
			"one/Secret/creds", "one/Deployment/web", "one/Service/web",
			"two/Secret/creds", "two/Deployment/web", "two/Service/web",
		}},
		resources{present: []string{"Secret/creds", "Deployment/web", "Service/web"}})

	t.Run("PNG draws both", func(t *testing.T) {
		one, _, _ := strings.Cut(sameNamesYAML, "---\napiVersion: v1\nkind: Secret\nmetadata: {name: creds, namespace: two}")
		height := func(yaml string) int {
			img, err := png.Decode(bytes.NewReader(analyze(t, yaml, "png", false)))
			require.NoError(t, err)
			return img.Bounds().Dy()
		}
		assert.Greater(t, height(sameNamesYAML), height(one))
	})
}

// ClusterRole/view is only referred to, and has no namespace.
func TestAnalyzeCommand_PartlyNamespaced(t *testing.T) {
	assertEveryFormat(t, partlyNamespacedYAML,
		resources{
			present: []string{
				"default/Ingress/web", "default/Service/web", "prod/Deployment/web", "prod/Secret/tls",
				"prod/RoleBinding/view", "ClusterRole/view",
			},
			absent: []string{"default/ClusterRole/view", "prod/ClusterRole/view", "default/Secret/tls"},
		},
		resources{present: []string{
			"Ingress/web", "Service/web", "Deployment/web", "Secret/tls", "RoleBinding/view", "ClusterRole/view",
		}})
}

func TestAnalyzeCommand_SharedGenerateName(t *testing.T) {
	assertEveryFormat(t, twoGeneratedYAML,
		resources{present: []string{"default/Job/mig-*", "default/Job/mig-*(2)", "default/Secret/migcreds"}},
		resources{present: []string{"Job/mig-*", "Job/mig-*(2)", "Secret/migcreds"}})
}

// One namespace, even next to a cluster-scoped node.
func TestAnalyzeCommand_OneNamespaceLabels(t *testing.T) {
	assertEveryFormat(t, oneNamespaceYAML,
		resources{present: []string{"prod/RoleBinding/view", "ClusterRole/view", "prod/ServiceAccount/bot"}},
		resources{present: []string{"RoleBinding/view", "ClusterRole/view", "ServiceAccount/bot"}})
}

// An excluded kind does not come back as the target of a reference.
func TestAnalyzeCommand_ExcludedKindIsNotReferenced(t *testing.T) {
	assertEveryFormat(t, multiResourceYAML,
		resources{
			present: []string{"default/Service/web-svc", "default/Deployment/web"},
			absent:  []string{"Secret/db-creds"},
		},
		resources{
			present: []string{"Service/web-svc", "Deployment/web"},
			absent:  []string{"Secret/db-creds"},
		},
		"--config", writeTestInput(t, "exclude:\n  kinds: [secret]\n"))
}

func TestAnalyzeCommand_ExcludeNames_ShownNamespace(t *testing.T) {
	// multiResourceYAML writes no namespace; its IDs show "default".
	t.Run("matches", func(t *testing.T) {
		assertEveryFormat(t, multiResourceYAML,
			resources{
				present: []string{"default/Deployment/web", "default/Secret/db-creds"},
				absent:  []string{"Service/web-svc"},
			},
			resources{
				present: []string{"Deployment/web", "Secret/db-creds"},
				absent:  []string{"Service/web-svc"},
			},
			"--config", writeTestInput(t, "exclude:\n  names: [default/Service/web-svc]\n"))
	})
	t.Run("another namespace does not match", func(t *testing.T) {
		assertEveryFormat(t, multiResourceYAML,
			resources{present: []string{
				"default/Deployment/web", "default/Secret/db-creds", "default/Service/web-svc",
			}},
			resources{present: []string{"Deployment/web", "Secret/db-creds", "Service/web-svc"}},
			"--config", writeTestInput(t, "exclude:\n  names: [prod/Service/web-svc]\n"))
	})
	t.Run("cluster-scoped objects have no namespace", func(t *testing.T) {
		config := writeTestInput(t, "exclude:\n  names: [default/ClusterRoleBinding/*]\n")

		out := analyze(t, excludeNamesYAML, "json", false, "--config", config, "--output-file", "")

		assertNamed(t, out, resources{present: []string{"ClusterRoleBinding/system:node"}})
	})
}

// With file input, --namespace is the namespace of the objects that name none.
func TestAnalyzeCommand_Namespace_FileInput(t *testing.T) {
	const manifest = `
apiVersion: v1
kind: Service
metadata: {name: web}
spec: {selector: {app: web}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: prod}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
`
	drawn := []string{"Service/web", "Deployment/web"}

	t.Run("sets the omitted namespace", func(t *testing.T) {
		assertEveryFormat(t, manifest,
			resources{present: []string{"prod/Service/web", "prod/Deployment/web"}, absent: []string{"default/"}},
			resources{present: drawn, absent: []string{"default/"}},
			"--namespace", "prod")
	})
	t.Run("without it the namespace is default", func(t *testing.T) {
		assertEveryFormat(t, manifest,
			resources{present: []string{"default/Service/web", "prod/Deployment/web"}},
			resources{present: drawn})
	})
}

func TestAnalyzeCommand_GraphLog(t *testing.T) {
	const emptyWarning = "No dependencies found; the graph is empty"
	tests := []struct {
		name  string
		yaml  string
		nodes int
		empty bool
	}{
		{"counts drawn nodes only", multiResourceYAML + "---" + loneConfigMapYAML, 3, false},
		{"says the graph is empty", loneConfigMapYAML, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			t.Cleanup(func() { log.StandardLogger().ReplaceHooks(log.LevelHooks{}) })

			analyze(t, tt.yaml, "json", false, "--verbose")

			var messages []string
			var nodes any
			for _, entry := range hook.AllEntries() {
				messages = append(messages, entry.Message)
				if entry.Message == "Built dependency graph" {
					nodes = entry.Data["nodes"]
				}
			}
			assert.Equal(t, tt.nodes, nodes)
			if tt.empty {
				assert.Contains(t, messages, emptyWarning)
				return
			}
			assert.NotContains(t, messages, emptyWarning)
		})
	}
}
