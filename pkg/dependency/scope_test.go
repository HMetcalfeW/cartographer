package dependency

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/parser"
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

// The kinds that Options.ClusterScoped names have no namespace, as those that a
// CustomResourceDefinition names have none.
func TestBuild_ClusterScoped(t *testing.T) {
	const (
		certificates = `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web, namespace: shop}
spec: {issuerRef: {name: public, kind: ClusterIssuer}}
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: api, namespace: pay}
spec: {issuerRef: {name: public, kind: ClusterIssuer}}
`
		issuer = `---
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata: {name: public}
`
		// vault is a kind that only its CRD says is cluster-scoped.
		vault = `---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: vaults.example.com}
spec: {group: example.com, scope: Cluster, names: {kind: Vault}}
---
apiVersion: example.com/v1
kind: Vault
metadata: {name: main, namespace: shop}
`
		refs = `
nameReference:
  - kind: ClusterIssuer
    group: cert-manager.io
    fieldSpecs:
      - {kind: Certificate, group: cert-manager.io, path: spec/issuerRef/name}
`
	)
	clusterIssuer := schema.GroupKind{Group: "cert-manager.io", Kind: "ClusterIssuer"}
	shared := []string{"ClusterIssuer.cert-manager.io/public"}
	perNamespace := []string{
		"pay/ClusterIssuer.cert-manager.io/public", "shop/ClusterIssuer.cert-manager.io/public",
	}

	twice := []string{shared[0], shared[0]} // one link from each namespace
	tests := []struct {
		name     string
		manifest string
		kinds    []schema.GroupKind
		others   []string // the nodes that are not a Certificate
		targets  []string
	}{
		{
			name: "one node for two namespaces", manifest: certificates,
			kinds: []schema.GroupKind{clusterIssuer}, others: shared, targets: twice,
		},
		{
			name: "the object that was read", manifest: certificates + issuer,
			kinds: []schema.GroupKind{clusterIssuer}, others: shared, targets: twice,
		},
		{
			name: "besides what a CRD names", manifest: certificates + vault,
			kinds: []schema.GroupKind{clusterIssuer},
			others: []string{
				shared[0], "CustomResourceDefinition/vaults.example.com", "Vault.example.com/main",
			},
			targets: twice,
		},
		{name: "no list", manifest: certificates, others: perNamespace, targets: perNamespace},
		{
			name: "an empty list", manifest: certificates, kinds: []schema.GroupKind{},
			others: perNamespace, targets: perNamespace,
		},
		{
			name: "another kind", manifest: certificates,
			kinds:  []schema.GroupKind{{Group: "cert-manager.io", Kind: "Issuer"}},
			others: perNamespace, targets: perNamespace,
		},
		{
			name: "the kind of another group", manifest: certificates,
			kinds:  []schema.GroupKind{{Group: "other.io", Kind: "ClusterIssuer"}},
			others: perNamespace, targets: perNamespace,
		},
		{
			name: "the kind without a group", manifest: certificates,
			kinds:  []schema.GroupKind{{Kind: "ClusterIssuer"}},
			others: perNamespace, targets: perNamespace,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules, err := LoadRules(strings.NewReader(refs))
			require.NoError(t, err)
			objs, _, err := parser.ParseYAML([]byte(tt.manifest))
			require.NoError(t, err)

			g := Build(objs, Options{Rules: rules, ClusterScoped: tt.kinds})

			var others, targets []string
			for _, n := range g.Nodes {
				if n.Kind != "Certificate" {
					others = append(others, n.ID())
				}
			}
			for _, e := range g.Edges {
				targets = append(targets, e.To.ID())
			}
			assert.ElementsMatch(t, tt.others, others)
			assert.ElementsMatch(t, tt.targets, targets)
		})
	}
}
