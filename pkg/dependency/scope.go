package dependency

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const rbacGroup = "rbac.authorization.k8s.io"

var (
	// clusterScoped lists the built-in kinds that have no namespace and are
	// stored as objects.
	clusterScoped = map[schema.GroupKind]bool{
		{Kind: "Namespace"}:        true,
		{Kind: "Node"}:             true,
		{Kind: "PersistentVolume"}: true,
		{Group: "admissionregistration.k8s.io", Kind: "MutatingAdmissionPolicy"}:          true,
		{Group: "admissionregistration.k8s.io", Kind: "MutatingAdmissionPolicyBinding"}:   true,
		{Group: "admissionregistration.k8s.io", Kind: "MutatingWebhookConfiguration"}:     true,
		{Group: "admissionregistration.k8s.io", Kind: "ValidatingAdmissionPolicy"}:        true,
		{Group: "admissionregistration.k8s.io", Kind: "ValidatingAdmissionPolicyBinding"}: true,
		{Group: "admissionregistration.k8s.io", Kind: "ValidatingWebhookConfiguration"}:   true,
		{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}:                 true,
		{Group: "apiregistration.k8s.io", Kind: "APIService"}:                             true,
		{Group: "certificates.k8s.io", Kind: "CertificateSigningRequest"}:                 true,
		{Group: "certificates.k8s.io", Kind: "ClusterTrustBundle"}:                        true,
		{Group: "flowcontrol.apiserver.k8s.io", Kind: "FlowSchema"}:                       true,
		{Group: "flowcontrol.apiserver.k8s.io", Kind: "PriorityLevelConfiguration"}:       true,
		{Group: "gateway.networking.k8s.io", Kind: "GatewayClass"}:                        true,
		{Group: "internal.apiserver.k8s.io", Kind: "StorageVersion"}:                      true,
		{Group: "networking.k8s.io", Kind: "IPAddress"}:                                   true,
		{Group: "networking.k8s.io", Kind: "IngressClass"}:                                true,
		{Group: "networking.k8s.io", Kind: "ServiceCIDR"}:                                 true,
		{Group: "node.k8s.io", Kind: "RuntimeClass"}:                                      true,
		{Group: rbacGroup, Kind: "ClusterRole"}:                                           true,
		{Group: rbacGroup, Kind: "ClusterRoleBinding"}:                                    true,
		{Group: "resource.k8s.io", Kind: "DeviceClass"}:                                   true,
		{Group: "resource.k8s.io", Kind: "DeviceTaintRule"}:                               true,
		{Group: "resource.k8s.io", Kind: "ResourcePoolStatusRequest"}:                     true,
		{Group: "resource.k8s.io", Kind: "ResourceSlice"}:                                 true,
		{Group: "scheduling.k8s.io", Kind: "PriorityClass"}:                               true,
		{Group: "storage.k8s.io", Kind: "CSIDriver"}:                                      true,
		{Group: "storage.k8s.io", Kind: "CSINode"}:                                        true,
		{Group: "storage.k8s.io", Kind: "StorageClass"}:                                   true,
		{Group: "storage.k8s.io", Kind: "VolumeAttachment"}:                               true,
		{Group: "storage.k8s.io", Kind: "VolumeAttributesClass"}:                          true,
		{Group: "storagemigration.k8s.io", Kind: "StorageVersionMigration"}:               true,
	}

	// clusterGroups maps the kind of each clusterScoped type to its API group.
	clusterGroups = groupsByKind(clusterScoped)

	crdKind = schema.GroupKind{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}
)

// clusterScopedByCRD returns the kinds that a CustomResourceDefinition in one of
// the lists says have no namespace, and the two such kinds that known rules
// refer to.
func clusterScopedByCRD(lists ...[]*unstructured.Unstructured) map[schema.GroupKind]bool {
	// Their CRDs are seldom part of the input.
	kinds := map[schema.GroupKind]bool{
		{Group: "cert-manager.io", Kind: "ClusterIssuer"}:          true,
		{Group: "external-secrets.io", Kind: "ClusterSecretStore"}: true,
	}
	for _, objs := range lists {
		for _, obj := range objs {
			if obj.GroupVersionKind().GroupKind() != crdKind || text(obj.Object, "spec", "scope") != "Cluster" {
				continue
			}
			gk := schema.GroupKind{
				Group: text(obj.Object, "spec", "group"),
				Kind:  text(obj.Object, "spec", "names", "kind"),
			}
			// Without a group this would name a core kind.
			if gk.Group != "" && gk.Kind != "" {
				kinds[gk] = true
			}
		}
	}
	return kinds
}

func groupsByKind(kinds map[schema.GroupKind]bool) map[string]string {
	groups := make(map[string]string, len(kinds))
	for gk := range kinds {
		groups[gk.Kind] = gk.Group
	}
	return groups
}
