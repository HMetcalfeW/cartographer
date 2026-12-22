package cmd

import (
	"testing"
)

const (
	twoNamespacesYAML = `
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: denyone, namespace: one}
spec: {podSelector: {}}
---
apiVersion: v1
kind: Service
metadata: {name: svcone, namespace: one}
spec: {selector: {app: web}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: pdbone, namespace: one}
spec: {selector: {matchLabels: {app: web}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: webone, namespace: one}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: denytwo, namespace: two}
spec: {podSelector: {}}
---
apiVersion: v1
kind: Service
metadata: {name: svctwo, namespace: two}
spec: {selector: {app: web}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata: {name: pdbtwo, namespace: two}
spec: {selector: {matchLabels: {app: web}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: webtwo, namespace: two}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: webthree, namespace: three}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
`

	// lookalikesYAML mixes custom resources that reuse built-in kinds, an
	// ExternalName Service, null pod labels and a quoted RBAC name.
	lookalikesYAML = `
apiVersion: projectcalico.org/v3
kind: NetworkPolicy
metadata: {name: calico}
spec: {selector: "app == 'db'"}
---
apiVersion: serving.knative.dev/v1
kind: Service
metadata: {name: knative}
spec: {template: {spec: {containers: []}}}
---
apiVersion: apigateway.aws.upbound.io/v1beta1
kind: Deployment
metadata: {name: gateway}
spec: {forProvider: {region: us}}
---
apiVersion: v1
kind: Service
metadata: {name: external}
spec: {type: ExternalName, externalName: db.example.com, selector: {app: web}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {template: {metadata: {labels: {app: web}}, spec: {containers: []}}}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: deny}
spec: {podSelector: {}}
---
apiVersion: batch/v1
kind: Job
metadata: {name: migrate}
spec:
  template:
    metadata:
      labels:
    spec: {containers: []}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: 'team "a"'}
roleRef: {kind: ClusterRole, name: view, apiGroup: rbac.authorization.k8s.io}
`
)

// webthree has the labels the other namespaces select, but no selector of its
// own, so it is drawn only if a selector leaves its namespace.
func TestAnalyzeCommand_TwoNamespaces(t *testing.T) {
	assertEveryFormat(t, twoNamespacesYAML,
		resources{
			present: []string{
				"one/NetworkPolicy/denyone", "one/Service/svcone", "one/PodDisruptionBudget/pdbone",
				"one/Deployment/webone", "two/NetworkPolicy/denytwo", "two/Service/svctwo",
				"two/PodDisruptionBudget/pdbtwo", "two/Deployment/webtwo",
			},
			absent: []string{"webthree"},
		},
		resources{
			present: []string{
				"NetworkPolicy/denyone", "Service/svcone", "PodDisruptionBudget/pdbone", "Deployment/webone",
				"NetworkPolicy/denytwo", "Service/svctwo", "PodDisruptionBudget/pdbtwo", "Deployment/webtwo",
			},
			absent: []string{"webthree"},
		})
}

// The custom kinds and the ExternalName Service select nothing and are not
// selected.
func TestAnalyzeCommand_Lookalikes(t *testing.T) {
	absent := []string{"NetworkPolicy/calico", "Service/knative", "Deployment/gateway", "Service/external"}

	assertEveryFormat(t, lookalikesYAML,
		resources{
			present: []string{
				`ClusterRoleBinding/team "a"`, "ClusterRole/view", "default/NetworkPolicy/deny",
				"default/Deployment/web", "default/Job/migrate",
			},
			absent: absent,
		},
		resources{
			present: []string{
				`ClusterRoleBinding/team "a"`, "ClusterRole/view", "NetworkPolicy/deny", "Deployment/web",
				"Job/migrate",
			},
			absent: absent,
		})
}
