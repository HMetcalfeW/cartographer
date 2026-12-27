package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	// scopeProd has a subject in "default", beside a custom object that writes
	// no namespace.
	scopeProd = `
apiVersion: kyverno.io/v1
kind: ClusterPolicy
metadata: {name: labels}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: reader, namespace: prod}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: read, namespace: prod}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: reader}
subjects:
  - {kind: ServiceAccount, name: x, namespace: default}
`
	scopePolicyCRD = `
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: clusterpolicies.kyverno.io}
spec: {group: kyverno.io, scope: Namespaced, names: {kind: ClusterPolicy}}
`
	scopeSubject = "prod/RoleBinding/read -> default/ServiceAccount/x (subject)"

	scopeSnapshotClass = `
apiVersion: snapshot.storage.k8s.io/v1
kind: VolumeSnapshotClass
metadata: {name: fast}
`

	scopeAPIServer = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: api, namespace: default}
spec:
  defaultBackend: {service: {name: kubernetes, port: {number: 443}}}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: api, namespace: shop}
spec:
  defaultBackend: {service: {name: kubernetes, port: {number: 443}}}
`
	scopeDefaultAPI = "default/Ingress/api -> default/Service/kubernetes (ingressBackend)"
	scopeShopAPI    = "shop/Ingress/api -> shop/Service/kubernetes (ingressBackend)"
)

func TestCheckCommand_ScopeExternal(t *testing.T) {
	t.Run("a custom object without its CRD", func(t *testing.T) {
		assertCheck(t, scopeProd, wantReport{
			skipped: []string{scopeSubject + " external"},
			summary: "0 broken references; 1 skipped (1 external)",
		})

		code, stdout, stderr := run(t, scopeProd, "check", "-o", "github")
		assert.Equal(t, exitOK, code, stderr)
		assert.Equal(t, "0 broken references; 1 skipped (1 external)\n", stdout)
	})

	t.Run("with its CRD", func(t *testing.T) {
		assertCheck(t, scopeProd+scopePolicyCRD, wantReport{
			found: []string{scopeSubject}, summary: "1 broken reference", line: 10,
		})

		code, stdout, stderr := run(t, scopeProd+scopePolicyCRD, "check", "-o", "github")
		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, "::error title=cartographer::"+scopeSubject+": not in input; at stdin:10\n"+
			"1 broken reference\n", stdout)
	})
}

// The group of a VolumeSnapshotClass ends in ".k8s.io", as a built-in one does.
func TestCheckCommand_ScopeClusterScopedCustomKind(t *testing.T) {
	// Without its policy, so that only the object of the case can bring in
	// "default".
	subjects := scopeProd[strings.Index(scopeProd, "---"):]

	t.Run("a cluster-scoped one", func(t *testing.T) {
		input := scopeSnapshotClass + subjects

		assertCheck(t, input, wantReport{
			skipped: []string{scopeSubject + " external"},
			summary: "0 broken references; 1 skipped (1 external)",
		})

		code, stdout, stderr := run(t, input, "check", "-o", "github")
		assert.Equal(t, exitOK, code, stderr)
		assert.Equal(t, "0 broken references; 1 skipped (1 external)\n", stdout)
	})

	for name, object := range map[string]string{
		"a namespaced one": strings.Replace(scopeSnapshotClass, "kind: VolumeSnapshotClass", "kind: VolumeSnapshot", 1),
		// A Bucket of objectstorage.k8s.io is cluster-scoped.
		"a listed kind of another group": strings.NewReplacer("snapshot.storage.k8s.io", "other.storage.k8s.io",
			"kind: VolumeSnapshotClass", "kind: Bucket").Replace(scopeSnapshotClass),
	} {
		t.Run(name, func(t *testing.T) {
			input := object + subjects

			assertCheck(t, input, wantReport{
				found: []string{scopeSubject}, summary: "1 broken reference", line: 10,
			})

			code, stdout, stderr := run(t, input, "check", "-o", "github")
			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, "::error title=cartographer::"+scopeSubject+": not in input; at stdin:10\n"+
				"1 broken reference\n", stdout)
		})
	}
}

func TestCheckCommand_ScopeClusterScopedProjectKinds(t *testing.T) {
	subjects := scopeProd[strings.Index(scopeProd, "---"):]

	for _, tt := range []struct {
		apiVersion, kind string
		clusterScoped    bool
	}{
		{"metacontroller.k8s.io/v1alpha1", "CompositeController", true},
		{"metacontroller.k8s.io/v1alpha1", "DecoratorController", true},
		{"cbt.storage.k8s.io/v1alpha1", "SnapshotMetadataService", true},
		{"topology.node.k8s.io/v1alpha2", "NodeResourceTopology", true},
		{"windows.k8s.io/v1", "GMSACredentialSpec", true},
		{"migration.k8s.io/v1alpha1", "StorageVersionMigration", true},
		{"migration.k8s.io/v1alpha1", "StorageState", true},
		{"metacontroller.k8s.io/v1alpha1", "ControllerRevision", false},
		{"other.node.k8s.io/v1", "NodeResourceTopology", false},
		{"other.windows.k8s.io/v1", "GMSACredentialSpec", false},
		{"other.k8s.io/v1", "StorageState", false},
	} {
		t.Run(tt.kind+" "+tt.apiVersion, func(t *testing.T) {
			input := "\napiVersion: " + tt.apiVersion + "\nkind: " + tt.kind + "\nmetadata: {name: c}\n" + subjects
			want := wantReport{found: []string{scopeSubject}, summary: "1 broken reference", line: 10}
			exit, github := exitFound, "::error title=cartographer::"+scopeSubject+": not in input; at stdin:10\n"+
				"1 broken reference\n"
			if tt.clusterScoped {
				want = wantReport{
					skipped: []string{scopeSubject + " external"},
					summary: "0 broken references; 1 skipped (1 external)",
				}
				exit, github = exitOK, want.summary+"\n"
			}

			assertCheck(t, input, want)

			code, stdout, stderr := run(t, input, "check", "-o", "github")
			assert.Equal(t, exit, code, stderr)
			assert.Equal(t, github, stdout)
		})
	}
}

func TestCheckCommand_BuiltInService(t *testing.T) {
	assertCheck(t, scopeAPIServer, wantReport{
		found:   []string{scopeShopAPI},
		skipped: []string{scopeDefaultAPI + " assumed"},
		summary: "1 broken reference; 1 skipped (1 assumed)",
		line:    8,
	})

	code, stdout, stderr := run(t, scopeAPIServer, "check", "-o", "github")
	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, "::error title=cartographer::"+scopeShopAPI+": not in input; at stdin:8\n"+
		"1 broken reference; 1 skipped (1 assumed)\n", stdout)
}

func TestCheckCommand_ClassOfRefsRules(t *testing.T) {
	const (
		gadget = "apiVersion: example.com/v1\nkind: Gadget\nmetadata: {name: g, namespace: shop}\n" +
			"spec: {unpinnedImage: a, emptySelector: {name: b}}\n"
		refs = "nameReference: [{kind: Secret, fieldSpecs: [{kind: Gadget, path: spec/unpinnedImage}, " +
			"{kind: Gadget, path: spec/emptySelector/name}]}]"
		a = "shop/Gadget.example.com/g -> shop/Secret/a (refs:unpinnedImage)"
		b = "shop/Gadget.example.com/g -> shop/Secret/b (refs:emptySelector)"
	)
	foundHere := wantReport{found: []string{a, b}, summary: "2 broken references", line: 1}
	file := writeRefs(t, refs)

	assertCheck(t, gadget, foundHere, "--refs", file)

	code, stdout, stderr := run(t, gadget, "check", "-o", "github", "--refs", file)
	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, "::error title=cartographer::"+a+": not in input; at stdin:1\n"+
		"::error title=cartographer::"+b+": not in input; at stdin:1\n"+
		"2 broken references\n", stdout)
}
