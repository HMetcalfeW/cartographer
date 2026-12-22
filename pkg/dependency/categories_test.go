package dependency

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestCategoryOf(t *testing.T) {
	tests := []struct {
		name     string
		kind     string
		expected string
	}{
		{"Deployment is workloads", "Deployment", "workloads"},
		{"Pod is workloads", "Pod", "workloads"},
		{"CronJob is workloads", "CronJob", "workloads"},
		{"Service is networking", "Service", "networking"},
		{"Ingress is networking", "Ingress", "networking"},
		{"NetworkPolicy is networking", "NetworkPolicy", "networking"},
		{"ConfigMap is config", "ConfigMap", "config"},
		{"Secret is config", "Secret", "config"},
		{"PVC is config", "PersistentVolumeClaim", "config"},
		{"Role is rbac", "Role", "rbac"},
		{"ClusterRole is rbac", "ClusterRole", "rbac"},
		{"RoleBinding is rbac", "RoleBinding", "rbac"},
		{"ClusterRoleBinding is rbac", "ClusterRoleBinding", "rbac"},
		{"ServiceAccount is rbac", "ServiceAccount", "rbac"},
		{"HPA is autoscaling", "HorizontalPodAutoscaler", "autoscaling"},
		{"PDB is autoscaling", "PodDisruptionBudget", "autoscaling"},
		{"IngressClass is networking", "IngressClass", "networking"},
		{"Gateway is networking", "Gateway", "networking"},
		{"GatewayClass is networking", "GatewayClass", "networking"},
		{"ListenerSet is networking", "ListenerSet", "networking"},
		{"HTTPRoute is networking", "HTTPRoute", "networking"},
		{"GRPCRoute is networking", "GRPCRoute", "networking"},
		{"TLSRoute is networking", "TLSRoute", "networking"},
		{"TCPRoute is networking", "TCPRoute", "networking"},
		{"UDPRoute is networking", "UDPRoute", "networking"},
		{"PersistentVolume is config", "PersistentVolume", "config"},
		{"StorageClass is config", "StorageClass", "config"},
		{"VPA is autoscaling", "VerticalPodAutoscaler", "autoscaling"},
		{"PriorityClass is autoscaling", "PriorityClass", "autoscaling"},
		{"Unknown kind is other", "CustomResource", "other"},
		{"No kind is other", "", "other"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, categoryOf(tt.kind).key)
		})
	}
}

func TestClassOf(t *testing.T) {
	tests := []struct {
		name    string
		reasons []string
		want    edgeClass
	}{
		{"selector", []string{"selector"}, selectorEdge},
		{"podSelector", []string{"podSelector"}, selectorEdge},
		{"pdbSelector", []string{"pdbSelector"}, selectorEdge},
		{"ownerRef", []string{"ownerRef"}, ownerEdge},
		{"a mounted volume is a reference", []string{"volume"}, referenceEdge},
		{"an unknown reason is a reference", []string{"somethingNew"}, referenceEdge},
		{"reference before selector", []string{"env", "selector"}, referenceEdge},
		{"reference after selector", []string{"selector", "volume"}, referenceEdge},
		{"reference before owner", []string{"env", "ownerRef"}, referenceEdge},
		{"reference after owner", []string{"ownerRef", "volume"}, referenceEdge},
		{"selector before owner", []string{"ownerRef", "selector"}, selectorEdge},
		{"selector after owner", []string{"podSelector", "ownerRef"}, selectorEdge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var e Edge
			for _, name := range tt.reasons {
				e.Reasons = append(e.Reasons, Reason{Name: name})
			}
			assert.Equal(t, tt.want, classOf(e))
		})
	}
}

func TestKindName(t *testing.T) {
	tests := []struct {
		group, kind, want string
	}{
		{"autoscaling", "HorizontalPodAutoscaler", "HPA"},
		{"policy", "PodDisruptionBudget", "PDB"},
		{"", "PersistentVolumeClaim", "PVC"},
		{"example.com", "HorizontalPodAutoscaler", "HorizontalPodAutoscaler"},
		{"example.com", "PodDisruptionBudget", "PodDisruptionBudget"},
		{"example.com", "PersistentVolumeClaim", "PersistentVolumeClaim"},
		{"apps", "Deployment", "Deployment"},
		{"cert-manager.io", "Certificate", "Certificate"},
	}

	for _, tt := range tests {
		t.Run(tt.kind+"."+tt.group, func(t *testing.T) {
			assert.Equal(t, tt.want, kindName(schema.GroupKind{Group: tt.group, Kind: tt.kind}))
		})
	}
}
