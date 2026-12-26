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
		{"VolumeAttributesClass is config", "VolumeAttributesClass", "config"},
		{"ResourceClaim is other", "ResourceClaim", "other"},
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
		classes []LinkClass
		want    LinkClass
	}{
		{"a selector", []LinkClass{SelectorLink}, SelectorLink},
		{"an owner", []LinkClass{OwnerLink}, OwnerLink},
		{"a reference", []LinkClass{ReferenceLink}, ReferenceLink},
		{"reference before selector", []LinkClass{ReferenceLink, SelectorLink}, ReferenceLink},
		{"reference after selector", []LinkClass{SelectorLink, ReferenceLink}, ReferenceLink},
		{"reference before owner", []LinkClass{ReferenceLink, OwnerLink}, ReferenceLink},
		{"reference after owner", []LinkClass{OwnerLink, ReferenceLink}, ReferenceLink},
		{"selector before owner", []LinkClass{SelectorLink, OwnerLink}, SelectorLink},
		{"selector after owner", []LinkClass{OwnerLink, SelectorLink}, SelectorLink},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var e Edge
			for _, class := range tt.classes {
				e.Reasons = append(e.Reasons, Reason{Name: "r", Class: class})
			}
			assert.Equal(t, tt.want, classOf(e))
		})
	}

	t.Run("the name does not decide the class", func(t *testing.T) {
		for _, name := range []string{"selector", "podSelector", "pdbSelector", "ownerRef"} {
			assert.Equal(t, ReferenceLink, classOf(Edge{Reasons: []Reason{{Name: name}}}), name)
		}
	})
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
