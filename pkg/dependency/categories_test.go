package dependency

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
		{"Unknown kind is other", "CustomResource", "other"},
		{"No kind is other", "", "other"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, categoryOf(tt.kind).key)
		})
	}
}
