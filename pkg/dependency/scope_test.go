package dependency

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestClusterScoped(t *testing.T) {
	tests := []struct{ group, kind string }{
		{"", "Namespace"},
		{"", "Node"},
		{"", "PersistentVolume"},
		{"admissionregistration.k8s.io", "MutatingAdmissionPolicy"},
		{"admissionregistration.k8s.io", "MutatingAdmissionPolicyBinding"},
		{"admissionregistration.k8s.io", "MutatingWebhookConfiguration"},
		{"admissionregistration.k8s.io", "ValidatingAdmissionPolicy"},
		{"admissionregistration.k8s.io", "ValidatingAdmissionPolicyBinding"},
		{"admissionregistration.k8s.io", "ValidatingWebhookConfiguration"},
		{"apiextensions.k8s.io", "CustomResourceDefinition"},
		{"apiregistration.k8s.io", "APIService"},
		{"certificates.k8s.io", "CertificateSigningRequest"},
		{"certificates.k8s.io", "ClusterTrustBundle"},
		{"flowcontrol.apiserver.k8s.io", "FlowSchema"},
		{"flowcontrol.apiserver.k8s.io", "PriorityLevelConfiguration"},
		{"gateway.networking.k8s.io", "GatewayClass"},
		{"internal.apiserver.k8s.io", "StorageVersion"},
		{"networking.k8s.io", "IPAddress"},
		{"networking.k8s.io", "IngressClass"},
		{"networking.k8s.io", "ServiceCIDR"},
		{"node.k8s.io", "RuntimeClass"},
		{"rbac.authorization.k8s.io", "ClusterRole"},
		{"rbac.authorization.k8s.io", "ClusterRoleBinding"},
		{"resource.k8s.io", "DeviceClass"},
		{"resource.k8s.io", "DeviceTaintRule"},
		{"resource.k8s.io", "ResourcePoolStatusRequest"},
		{"resource.k8s.io", "ResourceSlice"},
		{"scheduling.k8s.io", "PriorityClass"},
		{"storage.k8s.io", "CSIDriver"},
		{"storage.k8s.io", "CSINode"},
		{"storage.k8s.io", "StorageClass"},
		{"storage.k8s.io", "VolumeAttachment"},
		{"storage.k8s.io", "VolumeAttributesClass"},
		{"storagemigration.k8s.io", "StorageVersionMigration"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			gk := schema.GroupKind{Group: tt.group, Kind: tt.kind}
			assert.Equal(t, tt.kind+"/x", newRef(gk, "ns1", "x").ID())
			assert.Equal(t, tt.group, clusterGroups[tt.kind])
		})
	}
	assert.Len(t, clusterScoped, len(tests), "every entry is named above")
	assert.Len(t, clusterGroups, len(clusterScoped), "one group per kind")

	t.Run("namespaced kinds keep their namespace", func(t *testing.T) {
		for _, gk := range []schema.GroupKind{
			{Kind: "Secret"},
			{Group: rbacGroup, Kind: "Role"},
			{Group: "resource.k8s.io", Kind: "ResourceClaim"},
			{Group: "example.com", Kind: "ClusterRole"},
			{Kind: "StorageClass"},
		} {
			assert.Equal(t, "ns1", newRef(gk, "ns1", "x").Namespace, "%v", gk)
		}
	})
}
