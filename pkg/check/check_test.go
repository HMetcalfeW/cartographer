package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

const (
	apiDeployment = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          envFrom:
            - secretRef: {name: api-creds}
`
	apiSecret = `
apiVersion: v1
kind: Secret
metadata: {name: api-creds, namespace: shop}
`
	optionalDeployment = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          envFrom:
            - secretRef: {name: api-creds, optional: true}
`
	apiHPA = `
apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata: {name: api, namespace: shop}
spec:
  scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: api}
`
	subjectBinding = `
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: reader, namespace: shop}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: read, namespace: shop}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: reader}
subjects:
  - {kind: ServiceAccount, name: scraper, namespace: monitoring}
`
	scraperAccount = `
apiVersion: v1
kind: ServiceAccount
metadata: {name: scraper, namespace: monitoring}
`
	monitoringConfig = `
apiVersion: v1
kind: ConfigMap
metadata: {name: other, namespace: monitoring}
`
	clusterBinding = `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: bind}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: acme-reader}
`
	reservedVolume = `
apiVersion: v1
kind: PersistentVolume
metadata: {name: data}
spec:
  claimRef: {namespace: shop, name: data-db-0}
`
	unclaimedVolume = `
apiVersion: v1
kind: PersistentVolume
metadata: {name: other}
`
	boundClaim = `
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: logs, namespace: shop}
spec: {volumeName: absent}
`
	otherClusterRole = `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: unrelated}
`
)

var (
	missingSecret = check.Finding{From: "shop/Deployment/api", To: "shop/Secret/api-creds", Reason: "envFrom"}
	missingRole   = check.Finding{From: "ClusterRoleBinding/bind", To: "ClusterRole/acme-reader", Reason: "roleRef"}
	missingUser   = check.Finding{From: "shop/RoleBinding/read", To: "monitoring/ServiceAccount/scraper", Reason: "subject"}
	missingClaim  = check.Finding{From: "PersistentVolume/data", To: "shop/PersistentVolumeClaim/data-db-0", Reason: "claimRef"}
	missingVolume = check.Finding{From: "shop/PersistentVolumeClaim/logs", To: "PersistentVolume/absent", Reason: "volumeName"}
)

func docs(manifests ...string) string { return strings.Join(manifests, "\n---\n") }

func build(t *testing.T, manifests ...string) *dependency.Graph {
	t.Helper()
	objs, _, err := parser.ParseYAML([]byte(docs(manifests...)))
	require.NoError(t, err)
	return dependency.Build(objs, dependency.Options{})
}

func patterns(t *testing.T, entries ...string) []dependency.Pattern {
	t.Helper()
	parsed := make([]dependency.Pattern, len(entries))
	for i, entry := range entries {
		p, err := dependency.ParsePattern(entry)
		require.NoError(t, err)
		parsed[i] = p
	}
	return parsed
}

func only(ids ...string) func(dependency.Ref) bool {
	return func(r dependency.Ref) bool {
		for _, id := range ids {
			if r.ID() == id {
				return true
			}
		}
		return false
	}
}

func unreadKind(kind string) func(schema.GroupKind) bool {
	return func(gk schema.GroupKind) bool { return gk.Kind != kind }
}

func assertFindings(t *testing.T, report check.Report, want ...check.Finding) {
	t.Helper()
	assert.Equal(t, append([]check.Finding{}, want...), report.Findings)
}

func assertSkips(t *testing.T, report check.Report, want ...check.Skip) {
	t.Helper()
	assert.Equal(t, append([]check.Skip{}, want...), report.Skipped)
}

// assertOutcome expects the one candidate f: a finding when why is "", else a skip.
func assertOutcome(t *testing.T, report check.Report, f check.Finding, why string) {
	t.Helper()
	if why == "" {
		assertFindings(t, report, f)
		assertSkips(t, report)
		return
	}
	assertFindings(t, report)
	assertSkips(t, report, check.Skip{Finding: f, Why: why})
}

func TestRun_Candidates(t *testing.T) {
	missingTarget := check.Finding{From: "shop/HorizontalPodAutoscaler/api", To: "shop/Deployment/api", Reason: "scaleTargetRef"}
	owned := `
apiVersion: v1
kind: Pod
metadata:
  name: api-1
  namespace: shop
  ownerReferences:
    - {apiVersion: apps/v1, kind: ReplicaSet, name: gone, uid: "1"}
spec:
  containers: [{name: api}]
`
	ownedMissingSecret := strings.Replace(owned, "[{name: api}]", "[{name: api, envFrom: [{secretRef: {name: api-creds}}]}]", 1)
	service := `
apiVersion: v1
kind: Service
metadata: {name: web, namespace: shop}
spec:
  selector: {app: nothing}
`
	ingress := `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec:
  defaultBackend: {}
  rules:
    - http:
        paths:
          - backend: {service: {name: web}}
`

	tests := []struct {
		name      string
		manifests []string
		want      []check.Finding
	}{
		{"a Deployment names a missing Secret", []string{apiDeployment}, []check.Finding{missingSecret}},
		{"a Deployment names a Secret in the input", []string{apiDeployment, apiSecret}, nil},
		{"an HPA targets a missing Deployment", []string{apiHPA}, []check.Finding{missingTarget}},
		{"an HPA targets a Deployment in the input", []string{apiHPA, apiDeployment, apiSecret}, nil},
		{"a subject is missing", []string{subjectBinding, monitoringConfig}, []check.Finding{missingUser}},
		{"a subject is in the input", []string{subjectBinding, scraperAccount}, nil},
		{"an owner is missing", []string{owned}, nil},
		{"an owned object names a missing Secret", []string{ownedMissingSecret}, []check.Finding{
			{From: "shop/Pod/api-1", To: "shop/Secret/api-creds", Reason: "envFrom"},
		}},
		{"a selector matches nothing", []string{service}, nil},
		{"a Service named by an Ingress is missing", []string{ingress}, []check.Finding{
			{From: "shop/Ingress/web", To: "shop/Service/web", Reason: "ingressBackend"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), check.Options{})

			assertFindings(t, report, tt.want...)
			assertSkips(t, report)
		})
	}
}

func TestRun_ExcludedObjectInTheInputIsNotACandidate(t *testing.T) {
	g := build(t, apiDeployment, apiSecret)

	report := check.Run(g, check.Options{Excluded: only("shop/Secret/api-creds")})

	assertFindings(t, report)
	assertSkips(t, report)
}

func TestRun_Escapes(t *testing.T) {
	requiredToo := strings.Replace(optionalDeployment, "optional: true}",
		"optional: true}\n            - secretRef: {name: api-creds}", 1)
	baseline := []check.Finding{missingSecret}
	otherReason := []check.Finding{{From: missingSecret.From, To: missingSecret.To, Reason: "env"}}
	annotated := func(entry string) string {
		return strings.Replace(apiDeployment, "namespace: shop}",
			`namespace: shop, annotations: {cartographer/ignore-missing: "`+entry+`"}}`, 1)
	}

	tests := []struct {
		name      string
		manifests []string
		opts      check.Options
		finding   check.Finding
		why       string
	}{
		{"excluded source", []string{apiDeployment}, check.Options{Excluded: only(missingSecret.From)}, missingSecret, "excluded"},
		{"excluded target", []string{apiDeployment}, check.Options{Excluded: only(missingSecret.To)}, missingSecret, "excluded"},
		{"another object excluded", []string{apiDeployment}, check.Options{Excluded: only("shop/Secret/other")}, missingSecret, ""},

		{"optional", []string{optionalDeployment}, check.Options{}, missingSecret, "optional"},
		{"optional in one use only", []string{requiredToo}, check.Options{}, missingSecret, ""},

		{"claimRef in a namespace of the input", []string{reservedVolume, apiSecret}, check.Options{}, missingClaim, "optional"},
		{"claimRef before unread and external", []string{reservedVolume}, check.Options{Read: unreadKind("PersistentVolumeClaim")}, missingClaim, "optional"},
		{"excluded before claimRef", []string{reservedVolume}, check.Options{Excluded: only(missingClaim.From)}, missingClaim, "excluded"},
		{"volumeName is required", []string{boundClaim, unclaimedVolume}, check.Options{}, missingVolume, ""},

		{"kind not read", []string{apiDeployment}, check.Options{Read: unreadKind("Secret")}, missingSecret, "unread"},
		{"kind read", []string{apiDeployment}, check.Options{Read: unreadKind("ConfigMap")}, missingSecret, ""},

		{"no object of a cluster kind", []string{clusterBinding}, check.Options{}, missingRole, "external"},
		{"an object of the cluster kind", []string{clusterBinding, otherClusterRole}, check.Options{}, missingRole, ""},
		{"nothing in the namespace", []string{subjectBinding}, check.Options{}, missingUser, "external"},
		{"something in the namespace", []string{subjectBinding, monitoringConfig}, check.Options{}, missingUser, ""},

		{"assumed by name", []string{apiDeployment}, check.Options{AssumeExists: patterns(t, "Secret/api-*")}, missingSecret, "assumed"},
		{"assumed in its namespace", []string{apiDeployment}, check.Options{AssumeExists: patterns(t, "other/Secret/*", "shop/secret/*")}, missingSecret, "assumed"},
		{"assumption for another kind", []string{apiDeployment}, check.Options{AssumeExists: patterns(t, "ConfigMap/api-*")}, missingSecret, ""},

		{"annotation matches", []string{annotated("Secret/api-*: made by an operator")}, check.Options{}, missingSecret, "annotated"},
		{"annotation for another target", []string{annotated("Secret/other: made by an operator")}, check.Options{}, missingSecret, ""},

		{"in the baseline", []string{apiDeployment}, check.Options{Baseline: baseline}, missingSecret, "baselined"},
		{"baseline has another reason", []string{apiDeployment}, check.Options{Baseline: otherReason}, missingSecret, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifests...), tt.opts)

			assertOutcome(t, report, tt.finding, tt.why)
		})
	}
}

// A complete input has no external targets, and the other escapes still apply.
func TestRun_Complete(t *testing.T) {
	annotated := strings.Replace(clusterBinding, "name: bind}",
		`name: bind, annotations: {cartographer/ignore-missing: "*: known"}}`, 1)

	tests := []struct {
		name     string
		manifest string
		opts     check.Options
		finding  check.Finding
		why      string
	}{
		{"no object of a cluster kind", clusterBinding, check.Options{}, missingRole, ""},
		{"nothing in the namespace", subjectBinding, check.Options{}, missingUser, ""},
		{"excluded", clusterBinding, check.Options{Excluded: only(missingRole.From)}, missingRole, "excluded"},
		{"optional", reservedVolume, check.Options{}, missingClaim, "optional"},
		{"unread", clusterBinding, check.Options{Read: unreadKind("ClusterRole")}, missingRole, "unread"},
		{"assumed", clusterBinding, check.Options{AssumeExists: patterns(t, "ClusterRole/acme-*")}, missingRole, "assumed"},
		{"annotated", annotated, check.Options{}, missingRole, "annotated"},
		{"baselined", clusterBinding, check.Options{Baseline: []check.Finding{missingRole}}, missingRole, "baselined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := tt.opts
			opts.Complete = true

			report := check.Run(build(t, tt.manifest), opts)

			assertOutcome(t, report, tt.finding, tt.why)
		})
	}
}

func TestRun_BuiltInPatterns(t *testing.T) {
	priorityClass := func(name string) string {
		return `
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: shop}
spec:
  priorityClassName: ` + name + `
---
apiVersion: scheduling.k8s.io/v1
kind: PriorityClass
metadata: {name: unrelated}
`
	}
	clusterRole := func(name string) string {
		return docs(strings.Replace(clusterBinding, "acme-reader", `"`+name+`"`, 1), otherClusterRole)
	}
	accountIn := func(namespace, name string) string {
		return `
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: ` + namespace + `}
spec:
  serviceAccountName: ` + name
	}
	account := func(name string) string { return accountIn("shop", name) }
	configVolume := func(namespace, name string) string {
		return `
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: ` + namespace + `}
spec:
  volumes: [{name: c, configMap: {name: ` + name + `}}]
`
	}
	backend := func(namespace, name string) string {
		return `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: api, namespace: ` + namespace + `}
spec:
  defaultBackend: {service: {name: ` + name + `, port: {number: 443}}}
`
	}
	authReader := func(namespace string) string {
		return `
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: auth, namespace: ` + namespace + `}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: extension-apiserver-authentication-reader}
`
	}

	tests := []struct {
		name     string
		manifest string
		assumed  bool
	}{
		{"default ServiceAccount", account("default"), true},
		{"other ServiceAccount", account("defaults"), false},
		{"kube-dns in kube-system", accountIn("kube-system", "kube-dns"), true},
		{"kube-dns elsewhere", account("kube-dns"), false},
		{"kube-controller-manager in kube-system", accountIn("kube-system", "kube-controller-manager"), true},
		{"kube-controller-manager elsewhere", account("kube-controller-manager"), false},
		{"leader-election-controller in kube-system", accountIn("kube-system", "leader-election-controller"), true},
		{"leader-election-controller elsewhere", account("leader-election-controller"), false},
		{"kube-scheduler in kube-system", accountIn("kube-system", "kube-scheduler"), true},
		{"kube-scheduler elsewhere", account("kube-scheduler"), false},
		{"root CA", configVolume("shop", "kube-root-ca.crt"), true},
		{"other ConfigMap", configVolume("shop", "kube-root-ca"), false},
		{"cluster-admin", clusterRole("cluster-admin"), true},
		{"admin", clusterRole("admin"), true},
		{"edit", clusterRole("edit"), true},
		{"view", clusterRole("view"), true},
		{"system role", clusterRole("system:auth-delegator"), true},
		{"other ClusterRole", clusterRole("viewer"), false},
		{"system-cluster-critical", priorityClass("system-cluster-critical"), true},
		{"system-node-critical", priorityClass("system-node-critical"), true},
		{"other PriorityClass", priorityClass("system-critical"), false},
		{"auth reader in kube-system", authReader("kube-system"), true},
		{"auth reader elsewhere", authReader("shop"), false},
		{"auth ConfigMap in kube-system", configVolume("kube-system", "extension-apiserver-authentication"), true},
		{"auth ConfigMap elsewhere", configVolume("shop", "extension-apiserver-authentication"), false},
		{"kubernetes Service in default", backend("default", "kubernetes"), true},
		{"kubernetes Service elsewhere", backend("shop", "kubernetes"), false},
		{"other Service in default", backend("default", "kubernetes-api"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, tt.manifest), check.Options{})

			if tt.assumed {
				assertFindings(t, report)
				require.Len(t, report.Skipped, 1)
				assert.Equal(t, "assumed", report.Skipped[0].Why)
				return
			}
			assert.Len(t, report.Findings, 1)
			assert.Empty(t, report.Skipped)
		})
	}
}

// A custom object that writes no namespace may be cluster-scoped unless its CRD
// is in the input, so it says nothing of the namespace "default".
func TestRun_ScopeOfCustomObjects(t *testing.T) {
	const prod = `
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
	custom := func(apiVersion, kind, metadata string) string {
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: {" + metadata + "}\n"
	}
	policy := custom("kyverno.io/v1", "ClusterPolicy", "name: labels")
	crd := func(scope string) string {
		return "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n" +
			"metadata: {name: clusterpolicies.kyverno.io}\n" +
			"spec: {group: kyverno.io, scope: " + scope + ", names: {kind: ClusterPolicy}}\n"
	}
	subject := check.Finding{From: "prod/RoleBinding/read", To: "default/ServiceAccount/x", Reason: "subject"}

	tests := []struct {
		name      string
		manifests []string
		why       string
	}{
		{name: "a custom object without its CRD", manifests: []string{policy}, why: "external"},
		{name: "a ClusterIssuer without its CRD", manifests: []string{custom("cert-manager.io/v1", "ClusterIssuer", "name: ca")}, why: "external"},
		{name: "its CRD says cluster-scoped", manifests: []string{policy, crd("Cluster")}, why: "external"},
		{name: "its CRD says namespaced", manifests: []string{policy, crd("Namespaced")}},
		{name: "a CRD of another kind", manifests: []string{policy,
			strings.Replace(crd("Namespaced"), "kind: ClusterPolicy}", "kind: Policy}", 1)}, why: "external"},
		{name: "a custom object that writes default", manifests: []string{custom("kyverno.io/v1", "ClusterPolicy", "name: labels, namespace: default")}},
		{name: "one of its two declarations writes default", manifests: []string{policy,
			custom("kyverno.io/v1", "ClusterPolicy", "name: labels, namespace: default")}},
		{name: "a built-in object without a namespace", manifests: []string{custom("v1", "ConfigMap", "name: c")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, append(tt.manifests, prod)...), check.Options{})

			assertOutcome(t, report, subject, tt.why)
		})
	}

	t.Run("a CRD of ScopeFrom", func(t *testing.T) {
		parse := func(manifest string) []*unstructured.Unstructured {
			objs, _, err := parser.ParseYAML([]byte(manifest))
			require.NoError(t, err)
			return objs
		}
		other := strings.Replace(crd("Namespaced"), "kind: ClusterPolicy}", "kind: Policy}", 1)
		lookalike := custom("example.com/v1", "Definition", "name: d") +
			"spec: {group: kyverno.io, names: {kind: ClusterPolicy}}\n"

		for _, tt := range []struct {
			name      string
			scopeFrom []*unstructured.Unstructured
			why       string
		}{
			{name: "of the kind", scopeFrom: parse(crd("Namespaced"))},
			{name: "of another kind", scopeFrom: parse(other), why: "external"},
			{name: "not a CRD", scopeFrom: parse(lookalike), why: "external"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				report := check.Run(build(t, policy, prod), check.Options{ScopeFrom: tt.scopeFrom})

				assertOutcome(t, report, subject, tt.why)
			})
		}
	})

	// The groups of these kinds end in ".k8s.io", as a built-in group does.
	t.Run("a custom kind of a Kubernetes project", func(t *testing.T) {
		for _, tt := range []struct {
			apiVersion, kind, why string
		}{
			{"snapshot.storage.k8s.io/v1", "VolumeSnapshotClass", "external"},
			{"snapshot.storage.k8s.io/v1", "VolumeSnapshotContent", "external"},
			{"groupsnapshot.storage.k8s.io/v1beta1", "VolumeGroupSnapshotClass", "external"},
			{"groupsnapshot.storage.k8s.io/v1beta1", "VolumeGroupSnapshotContent", "external"},
			{"policy.networking.k8s.io/v1alpha1", "AdminNetworkPolicy", "external"},
			{"policy.networking.k8s.io/v1alpha1", "BaselineAdminNetworkPolicy", "external"},
			{"policy.networking.k8s.io/v1alpha2", "ClusterNetworkPolicy", "external"},
			{"objectstorage.k8s.io/v1alpha1", "Bucket", "external"},
			{"objectstorage.k8s.io/v1alpha1", "BucketClass", "external"},
			{"objectstorage.k8s.io/v1alpha1", "BucketAccessClass", "external"},
			{"populator.storage.k8s.io/v1beta1", "VolumePopulator", "external"},
			{"metacontroller.k8s.io/v1alpha1", "CompositeController", "external"},
			{"metacontroller.k8s.io/v1alpha1", "DecoratorController", "external"},
			{"cbt.storage.k8s.io/v1alpha1", "SnapshotMetadataService", "external"},
			{"topology.node.k8s.io/v1alpha2", "NodeResourceTopology", "external"},
			{"windows.k8s.io/v1", "GMSACredentialSpec", "external"},
			{"migration.k8s.io/v1alpha1", "StorageVersionMigration", "external"},
			{"migration.k8s.io/v1alpha1", "StorageState", "external"},
			{"gateway.networking.k8s.io/v1", "GatewayClass", "external"},
			// Built in and cluster-scoped.
			{"storage.k8s.io/v1", "StorageClass", "external"},
			// Namespaced kinds, built in or not, still bring their namespace in.
			{"networking.k8s.io/v1", "Ingress", ""},
			{"gateway.networking.k8s.io/v1", "HTTPRoute", ""},
			{"snapshot.storage.k8s.io/v1", "VolumeSnapshot", ""},
			// A listed kind is listed for its group only.
			{"other.storage.k8s.io/v1", "VolumeSnapshotClass", ""},
			{"other.storage.k8s.io/v1", "Bucket", ""},
			{"other.k8s.io/v1", "CompositeController", ""},
			{"other.k8s.io/v1", "DecoratorController", ""},
			{"other.storage.k8s.io/v1", "SnapshotMetadataService", ""},
			{"other.node.k8s.io/v1", "NodeResourceTopology", ""},
			{"other.windows.k8s.io/v1", "GMSACredentialSpec", ""},
			{"other.k8s.io/v1", "StorageVersionMigration", ""},
			{"other.k8s.io/v1", "StorageState", ""},
			// Another kind of a listed group.
			{"metacontroller.k8s.io/v1alpha1", "ControllerRevision", ""},
			// A custom kind of any other group says nothing of a namespace, as
			// ever.
			{"source.toolkit.fluxcd.io/v1", "Bucket", "external"},
		} {
			t.Run(tt.kind+" "+tt.apiVersion, func(t *testing.T) {
				report := check.Run(build(t, custom(tt.apiVersion, tt.kind, "name: c"), prod), check.Options{})

				assertOutcome(t, report, subject, tt.why)
			})
		}

		const class = "name: fast"
		definition := "apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\n" +
			"metadata: {name: volumesnapshotclasses.snapshot.storage.k8s.io}\n" +
			"spec: {group: snapshot.storage.k8s.io, scope: Namespaced, names: {kind: VolumeSnapshotClass}}\n"
		for name, manifests := range map[string][]string{
			"its CRD says namespaced": {custom("snapshot.storage.k8s.io/v1", "VolumeSnapshotClass", class), definition},
			"it writes default": {custom("snapshot.storage.k8s.io/v1", "VolumeSnapshotClass",
				class+", namespace: default")},
		} {
			t.Run(name, func(t *testing.T) {
				report := check.Run(build(t, append(manifests, prod)...), check.Options{})

				assertOutcome(t, report, subject, "")
			})
		}
	})

	const scaled = `
apiVersion: keda.sh/v1alpha1
kind: ScaledObject
metadata: {name: api}
spec: {scaleTargetRef: {name: api}}
`
	missing := check.Finding{From: "default/ScaledObject.keda.sh/api", To: "default/Deployment/api", Reason: "scaleTargetRef"}

	t.Run("a custom object alone still reports what it names in its namespace", func(t *testing.T) {
		rules := []string{"{kind: Deployment, group: apps, fieldSpecs: [{kind: ScaledObject, path: spec/scaleTargetRef/name}]}"}

		assertOutcome(t, check.Run(buildRefs(t, rules, scaled), check.Options{}), missing, "")
	})

	t.Run("a cluster-scoped referrer has no namespace of its own", func(t *testing.T) {
		assertOutcome(t, check.Run(build(t, clusterBinding), check.Options{}), missingRole, "external")
	})
}

// Each step switches off the escape that took the candidate before. No candidate
// is both optional and external, so two candidates cover the order.
func TestRun_EscapeOrder(t *testing.T) {
	ignore := `, annotations: {cartographer/ignore-missing: "*: known"}}`
	tests := []struct {
		name      string
		manifest  string
		annotated string
		finding   check.Finding
		steps     []string
	}{
		{
			name:      "optional reference",
			manifest:  optionalDeployment,
			annotated: strings.Replace(optionalDeployment, "namespace: shop}", "namespace: shop"+ignore, 1),
			finding:   missingSecret,
			steps:     []string{"excluded", "optional", "unread", "assumed", "annotated", "baselined"},
		},
		{
			name:      "reference out of the input",
			manifest:  clusterBinding,
			annotated: strings.Replace(clusterBinding, "name: bind}", "name: bind"+ignore, 1),
			finding:   missingRole,
			steps:     []string{"excluded", "unread", "external", "assumed", "annotated", "baselined"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for i, want := range tt.steps {
				on := map[string]bool{}
				for _, why := range tt.steps[i:] {
					on[why] = true
				}
				manifests := []string{tt.manifest}
				if on["annotated"] {
					manifests = []string{tt.annotated}
				}
				// Declaring a ClusterRole is what stops the role being external.
				if !on["external"] {
					manifests = append(manifests, otherClusterRole)
				}
				opts := check.Options{Baseline: []check.Finding{tt.finding}}
				if on["excluded"] {
					opts.Excluded = only(tt.finding.From)
				}
				if on["unread"] {
					opts.Read = func(schema.GroupKind) bool { return false }
				}
				if on["assumed"] {
					opts.AssumeExists = patterns(t, "*")
				}
				if !on["optional"] {
					manifests[0] = strings.Replace(manifests[0], "optional: true", "optional: false", 1)
				}

				report := check.Run(build(t, manifests...), opts)

				assertOutcome(t, report, tt.finding, want)
				assert.Zero(t, report.Stale, "an entry an earlier escape took is not stale")
			}
		})
	}
}

func TestRun_EachReasonOfAnEdgeIsItsOwnCandidate(t *testing.T) {
	g := build(t, `
apiVersion: v1
kind: Pod
metadata: {name: api, namespace: shop}
spec:
  containers:
    - name: api
      env:
        - {name: KEY, valueFrom: {secretKeyRef: {name: api-creds, key: k, optional: true}}}
      envFrom:
        - secretRef: {name: api-creds}
  volumes: [{name: s, secret: {secretName: api-creds}}]
`)
	require.Len(t, g.Edges, 1)
	finding := func(reason string) check.Finding {
		return check.Finding{From: "shop/Pod/api", To: "shop/Secret/api-creds", Reason: reason}
	}

	report := check.Run(g, check.Options{Baseline: []check.Finding{finding("volume")}})

	assertFindings(t, report, finding("envFrom"))
	assertSkips(t, report,
		check.Skip{Finding: finding("env"), Why: "optional"},
		check.Skip{Finding: finding("volume"), Why: "baselined"},
	)
}

func TestRun_Stale(t *testing.T) {
	gone := check.Finding{From: "shop/Deployment/gone", To: "shop/Secret/api-creds", Reason: "envFrom"}
	tests := []struct {
		name     string
		baseline []check.Finding
		want     int
	}{
		{"no baseline", nil, 0},
		{"entry that applies", []check.Finding{missingSecret}, 0},
		{"entry listed twice", []check.Finding{missingSecret, missingSecret}, 0},
		{"entry that does not", []check.Finding{missingSecret, gone}, 1},
		{"each such entry counts", []check.Finding{gone, gone}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := check.Run(build(t, apiDeployment), check.Options{Baseline: tt.baseline})

			assert.Equal(t, tt.want, report.Stale)
		})
	}
}

func TestRun_LeavesTheGraphUnchanged(t *testing.T) {
	manifests := []string{apiDeployment, subjectBinding, clusterBinding}
	g := build(t, manifests...)

	check.Run(g, check.Options{Baseline: []check.Finding{missingSecret}, AssumeExists: patterns(t, "ClusterRole/*")})

	assert.Equal(t, build(t, manifests...), g)
}

func TestRun_Graphs(t *testing.T) {
	t.Run("zero", func(t *testing.T) {
		report := check.Run(&dependency.Graph{}, check.Options{})

		assertFindings(t, report)
		assertSkips(t, report)
		assert.Empty(t, report.Warnings)
	})

	t.Run("empty input", func(t *testing.T) {
		report := check.Run(dependency.Build(nil, dependency.Options{}), check.Options{})

		assertFindings(t, report)
		assertSkips(t, report)
	})

	t.Run("declared nodes without objects", func(t *testing.T) {
		built := build(t, apiDeployment)

		report := check.Run(&dependency.Graph{Nodes: built.Nodes, Edges: built.Edges}, check.Options{})

		assertFindings(t, report, missingSecret)
	})

	t.Run("derived", func(t *testing.T) {
		g := build(t, apiDeployment, apiSecret)

		report := check.Run(g.Without(func(n dependency.Node) bool { return n.Kind == "Secret" }), check.Options{})

		assertFindings(t, report)
		assertSkips(t, report)
	})
}
