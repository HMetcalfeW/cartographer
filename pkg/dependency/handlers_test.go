package dependency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestIngressReferences verifies Ingress backend and TLS secret edges.
func TestIngressReferences(t *testing.T) {
	ing := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "networking.k8s.io/v1",
			"kind":       "Ingress",
			"metadata":   map[string]any{"name": "my-ing"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"path": "/api",
									"backend": map[string]any{
										"service": map[string]any{
											"name": "api-svc",
											"port": map[string]any{"number": float64(8080)},
										},
									},
								},
								map[string]any{
									"path": "/web",
									"backend": map[string]any{
										"service": map[string]any{
											"name": "web-svc",
											"port": map[string]any{"number": float64(80)},
										},
									},
								},
							},
						},
					},
				},
				"tls": []any{
					map[string]any{"secretName": "tls-cert"},
				},
			},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{ing})
	ingEdges := deps["Ingress/my-ing"]

	require.Len(t, ingEdges, 3, "expected 2 backend services + 1 TLS secret")
	var apiFound, webFound, tlsFound bool
	for _, e := range ingEdges {
		switch {
		case e.ChildID == "Service/api-svc" && e.Reason == "ingressBackend":
			apiFound = true
		case e.ChildID == "Service/web-svc" && e.Reason == "ingressBackend":
			webFound = true
		case e.ChildID == "Secret/tls-cert" && e.Reason == "tlsSecret":
			tlsFound = true
		}
	}
	assert.True(t, apiFound, "expected ingressBackend to api-svc")
	assert.True(t, webFound, "expected ingressBackend to web-svc")
	assert.True(t, tlsFound, "expected tlsSecret to tls-cert")
}

// TestIngressOlderBackendStyle verifies the older .backend.serviceName format.
func TestIngressOlderBackendStyle(t *testing.T) {
	ing := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "extensions/v1beta1",
			"kind":       "Ingress",
			"metadata":   map[string]any{"name": "legacy-ing"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"http": map[string]any{
							"paths": []any{
								map[string]any{
									"path": "/",
									"backend": map[string]any{
										"serviceName": "legacy-svc",
									},
								},
							},
						},
					},
				},
			},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{ing})
	ingEdges := deps["Ingress/legacy-ing"]

	require.Len(t, ingEdges, 1)
	assert.Equal(t, "Service/legacy-svc", ingEdges[0].ChildID)
	assert.Equal(t, "ingressBackend", ingEdges[0].Reason)
}

// TestHPAReferences verifies HPA scaleTargetRef edges.
func TestHPAReferences(t *testing.T) {
	hpa := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "autoscaling/v2",
			"kind":       "HorizontalPodAutoscaler",
			"metadata":   map[string]any{"name": "web-hpa"},
			"spec": map[string]any{
				"scaleTargetRef": map[string]any{
					"apiVersion": "apps/v1",
					"kind":       "Deployment",
					"name":       "web-deploy",
				},
			},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{hpa})
	hpaEdges := deps["HorizontalPodAutoscaler/web-hpa"]

	require.Len(t, hpaEdges, 1)
	assert.Equal(t, "Deployment/web-deploy", hpaEdges[0].ChildID)
	assert.Equal(t, "scaleTargetRef", hpaEdges[0].Reason)
}

// TestHPAMissingScaleTarget verifies HPA with no scaleTargetRef produces no edges.
func TestHPAMissingScaleTarget(t *testing.T) {
	hpa := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "autoscaling/v2",
			"kind":       "HorizontalPodAutoscaler",
			"metadata":   map[string]any{"name": "empty-hpa"},
			"spec":       map[string]any{},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{hpa})
	assert.Empty(t, deps["HorizontalPodAutoscaler/empty-hpa"])
}

// TestNetworkPolicyMissingSpecSelectsAllPods verifies NP with no .spec selects
// every pod source, because an absent podSelector is defaulted to {}.
func TestNetworkPolicyMissingSpecSelectsAllPods(t *testing.T) {
	np := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "networking.k8s.io/v1",
			"kind":       "NetworkPolicy",
			"metadata":   map[string]any{"name": "no-spec"},
		},
	}
	deploy := workload("Deployment", "web", map[string]any{"app": "web"})
	deps := dependencies([]*unstructured.Unstructured{np, deploy})
	assert.Equal(t, []dep{{ChildID: "Deployment/web", Reason: "podSelector"}},
		deps["NetworkPolicy/no-spec"])
}

// TestPDBMissingSpec verifies PDB with no .spec produces no edges.
func TestPDBMissingSpec(t *testing.T) {
	pdb := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "policy/v1",
			"kind":       "PodDisruptionBudget",
			"metadata":   map[string]any{"name": "no-spec"},
		},
	}
	deploy := workload("Deployment", "web", map[string]any{"app": "web"})
	deps := dependencies([]*unstructured.Unstructured{pdb, deploy})
	assert.Empty(t, deps["PodDisruptionBudget/no-spec"])
}

// TestHPAMissingKindOrName verifies HPA with incomplete scaleTargetRef produces no edges.
func TestHPAMissingKindOrName(t *testing.T) {
	// Has kind but no name
	hpaNoName := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "autoscaling/v2",
			"kind":       "HorizontalPodAutoscaler",
			"metadata":   map[string]any{"name": "hpa-no-name"},
			"spec": map[string]any{
				"scaleTargetRef": map[string]any{
					"kind": "Deployment",
				},
			},
		},
	}
	deps := dependencies([]*unstructured.Unstructured{hpaNoName})
	assert.Empty(t, deps["HorizontalPodAutoscaler/hpa-no-name"])

	// Has name but no kind
	hpaNoKind := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "autoscaling/v2",
			"kind":       "HorizontalPodAutoscaler",
			"metadata":   map[string]any{"name": "hpa-no-kind"},
			"spec": map[string]any{
				"scaleTargetRef": map[string]any{
					"name": "my-deploy",
				},
			},
		},
	}
	deps = dependencies([]*unstructured.Unstructured{hpaNoKind})
	assert.Empty(t, deps["HorizontalPodAutoscaler/hpa-no-kind"])
}

// TestIngressMissingRulesAndTLS verifies Ingress with no rules or TLS produces no edges.
func TestIngressMissingRulesAndTLS(t *testing.T) {
	ing := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "networking.k8s.io/v1",
			"kind":       "Ingress",
			"metadata":   map[string]any{"name": "empty-ing"},
			"spec":       map[string]any{},
		},
	}
	deps := dependencies([]*unstructured.Unstructured{ing})
	assert.Empty(t, deps["Ingress/empty-ing"])
}

// TestIngressRuleWithoutHTTP verifies that a rule without an http block is skipped.
func TestIngressRuleWithoutHTTP(t *testing.T) {
	ing := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "networking.k8s.io/v1",
			"kind":       "Ingress",
			"metadata":   map[string]any{"name": "no-http-ing"},
			"spec": map[string]any{
				"rules": []any{
					map[string]any{
						"host": "example.com",
						// no http block
					},
				},
			},
		},
	}
	deps := dependencies([]*unstructured.Unstructured{ing})
	assert.Empty(t, deps["Ingress/no-http-ing"])
}

// TestRoleBindingToRoleAndServiceAccount verifies RoleBinding creates edges
// to the referenced Role and ServiceAccount subjects.
func TestRoleBindingToRoleAndServiceAccount(t *testing.T) {
	rb := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "RoleBinding",
			"metadata":   map[string]any{"name": "app-binding"},
			"roleRef": map[string]any{
				"apiGroup": "rbac.authorization.k8s.io",
				"kind":     "Role",
				"name":     "app-role",
			},
			"subjects": []any{
				map[string]any{
					"kind":      "ServiceAccount",
					"name":      "app-sa",
					"namespace": "default",
				},
			},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{rb})
	edges := deps["RoleBinding/app-binding"]

	require.Len(t, edges, 2)
	edgeSet := map[string]string{}
	for _, e := range edges {
		edgeSet[e.ChildID] = e.Reason
	}
	assert.Equal(t, "roleRef", edgeSet["Role/app-role"])
	assert.Equal(t, "subject", edgeSet["ServiceAccount/app-sa"])
}

// TestClusterRoleBindingToClusterRoleAndMultipleSubjects verifies ClusterRoleBinding
// with multiple ServiceAccount subjects.
func TestClusterRoleBindingToClusterRoleAndMultipleSubjects(t *testing.T) {
	crb := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "ClusterRoleBinding",
			"metadata":   map[string]any{"name": "cluster-admin-binding"},
			"roleRef": map[string]any{
				"apiGroup": "rbac.authorization.k8s.io",
				"kind":     "ClusterRole",
				"name":     "cluster-admin",
			},
			"subjects": []any{
				map[string]any{
					"kind":      "ServiceAccount",
					"name":      "admin-sa",
					"namespace": "kube-system",
				},
				map[string]any{
					"kind":      "ServiceAccount",
					"name":      "monitoring-sa",
					"namespace": "monitoring",
				},
				map[string]any{
					"kind": "Group",
					"name": "system:masters",
				},
			},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{crb})
	edges := deps["ClusterRoleBinding/cluster-admin-binding"]

	// Should have roleRef + 2 ServiceAccounts (Group subject is skipped)
	require.Len(t, edges, 3)
	edgeSet := map[string]string{}
	for _, e := range edges {
		edgeSet[e.ChildID] = e.Reason
	}
	assert.Equal(t, "roleRef", edgeSet["ClusterRole/cluster-admin"])
	assert.Equal(t, "subject", edgeSet["kube-system/ServiceAccount/admin-sa"])
	assert.Equal(t, "subject", edgeSet["monitoring/ServiceAccount/monitoring-sa"])
}

// TestRoleBindingMissingRoleRef verifies RoleBinding with no roleRef still
// extracts subject edges.
func TestRoleBindingMissingRoleRef(t *testing.T) {
	rb := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "RoleBinding",
			"metadata":   map[string]any{"name": "no-roleref"},
			"subjects": []any{
				map[string]any{
					"kind": "ServiceAccount",
					"name": "some-sa",
				},
			},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{rb})
	edges := deps["RoleBinding/no-roleref"]

	require.Len(t, edges, 1)
	assert.Equal(t, "ServiceAccount/some-sa", edges[0].ChildID)
	assert.Equal(t, "subject", edges[0].Reason)
}

// TestRoleBindingMissingSubjects verifies RoleBinding with no subjects
// still extracts the roleRef edge.
func TestRoleBindingMissingSubjects(t *testing.T) {
	rb := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "RoleBinding",
			"metadata":   map[string]any{"name": "no-subjects"},
			"roleRef": map[string]any{
				"apiGroup": "rbac.authorization.k8s.io",
				"kind":     "Role",
				"name":     "app-role",
			},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{rb})
	edges := deps["RoleBinding/no-subjects"]

	require.Len(t, edges, 1)
	assert.Equal(t, "Role/app-role", edges[0].ChildID)
	assert.Equal(t, "roleRef", edges[0].Reason)
}

// TestRoleBindingEmpty verifies RoleBinding with neither roleRef nor subjects
// produces no edges.
func TestRoleBindingEmpty(t *testing.T) {
	rb := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "rbac.authorization.k8s.io/v1",
			"kind":       "RoleBinding",
			"metadata":   map[string]any{"name": "empty-rb"},
		},
	}

	deps := dependencies([]*unstructured.Unstructured{rb})
	assert.Empty(t, deps["RoleBinding/empty-rb"])
}
