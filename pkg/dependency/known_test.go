package dependency_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// knownRow is an object for one known rule: a source kind, a path of it and one
// kind that the path may refer to.
type knownRow struct {
	source, path, target string
	spec                 string
	// want is the link from the object, as "reason-> ID".
	want string
}

var knownRows = []knownRow{
	{"Certificate.cert-manager.io", "spec/issuerRef/name", "Issuer.cert-manager.io",
		"{issuerRef: {name: x}}", "issuerRef-> shop/Issuer.cert-manager.io/x"},
	{"Certificate.cert-manager.io", "spec/issuerRef/name", "ClusterIssuer.cert-manager.io",
		"{issuerRef: {name: x, kind: ClusterIssuer}}", "issuerRef-> ClusterIssuer.cert-manager.io/x"},
	{"Issuer.cert-manager.io", "spec/ca/secretName", "Secret",
		"{ca: {secretName: x}}", "secretName-> shop/Secret/x"},
	{"ExternalSecret.external-secrets.io", "spec/secretStoreRef/name", "SecretStore.external-secrets.io",
		"{secretStoreRef: {name: x}, target: {creationPolicy: None}}",
		"secretStoreRef-> shop/SecretStore.external-secrets.io/x"},
	{"ExternalSecret.external-secrets.io", "spec/secretStoreRef/name", "ClusterSecretStore.external-secrets.io",
		"{secretStoreRef: {name: x, kind: ClusterSecretStore}, target: {creationPolicy: None}}",
		"secretStoreRef-> ClusterSecretStore.external-secrets.io/x"},
	{"PushSecret.external-secrets.io", "spec/secretStoreRefs/name", "SecretStore.external-secrets.io",
		"{secretStoreRefs: [{name: x}]}", "secretStoreRefs-> shop/SecretStore.external-secrets.io/x"},
	{"PushSecret.external-secrets.io", "spec/secretStoreRefs/name", "ClusterSecretStore.external-secrets.io",
		"{secretStoreRefs: [{name: x, kind: ClusterSecretStore}]}",
		"secretStoreRefs-> ClusterSecretStore.external-secrets.io/x"},
	{"Kustomization.kustomize.toolkit.fluxcd.io", "spec/sourceRef/name", "GitRepository.source.toolkit.fluxcd.io",
		"{sourceRef: {name: x}}", "sourceRef-> shop/GitRepository.source.toolkit.fluxcd.io/x"},
	{"Kustomization.kustomize.toolkit.fluxcd.io", "spec/sourceRef/name", "OCIRepository.source.toolkit.fluxcd.io",
		"{sourceRef: {name: x, kind: OCIRepository}}", "sourceRef-> shop/OCIRepository.source.toolkit.fluxcd.io/x"},
	{"Kustomization.kustomize.toolkit.fluxcd.io", "spec/sourceRef/name", "Bucket.source.toolkit.fluxcd.io",
		"{sourceRef: {name: x, kind: Bucket}}", "sourceRef-> shop/Bucket.source.toolkit.fluxcd.io/x"},
	{"Kustomization.kustomize.toolkit.fluxcd.io", "spec/dependsOn/name", "Kustomization.kustomize.toolkit.fluxcd.io",
		"{dependsOn: [{name: x}]}", "dependsOn-> shop/Kustomization.kustomize.toolkit.fluxcd.io/x"},
	{"Kustomization.kustomize.toolkit.fluxcd.io", "spec/postBuild/substituteFrom/name", "Secret",
		"{postBuild: {substituteFrom: [{name: x}]}}", "substituteFrom-> shop/Secret/x"},
	{"Kustomization.kustomize.toolkit.fluxcd.io", "spec/postBuild/substituteFrom/name", "ConfigMap",
		"{postBuild: {substituteFrom: [{name: x, kind: ConfigMap}]}}", "substituteFrom-> shop/ConfigMap/x"},
	{"HelmRelease.helm.toolkit.fluxcd.io", "spec/chartRef/name", "OCIRepository.source.toolkit.fluxcd.io",
		"{chartRef: {name: x}}", "chartRef-> shop/OCIRepository.source.toolkit.fluxcd.io/x"},
	{"HelmRelease.helm.toolkit.fluxcd.io", "spec/chartRef/name", "HelmChart.source.toolkit.fluxcd.io",
		"{chartRef: {name: x, kind: HelmChart}}", "chartRef-> shop/HelmChart.source.toolkit.fluxcd.io/x"},
	{"HelmRelease.helm.toolkit.fluxcd.io", "spec/chart/spec/sourceRef/name", "HelmRepository.source.toolkit.fluxcd.io",
		"{chart: {spec: {chart: c, sourceRef: {name: x}}}}",
		"sourceRef-> shop/HelmRepository.source.toolkit.fluxcd.io/x"},
	{"HelmRelease.helm.toolkit.fluxcd.io", "spec/chart/spec/sourceRef/name", "GitRepository.source.toolkit.fluxcd.io",
		"{chart: {spec: {chart: c, sourceRef: {name: x, kind: GitRepository}}}}",
		"sourceRef-> shop/GitRepository.source.toolkit.fluxcd.io/x"},
	{"HelmRelease.helm.toolkit.fluxcd.io", "spec/chart/spec/sourceRef/name", "Bucket.source.toolkit.fluxcd.io",
		"{chart: {spec: {chart: c, sourceRef: {name: x, kind: Bucket}}}}",
		"sourceRef-> shop/Bucket.source.toolkit.fluxcd.io/x"},
	{"HelmRelease.helm.toolkit.fluxcd.io", "spec/dependsOn/name", "HelmRelease.helm.toolkit.fluxcd.io",
		"{dependsOn: [{name: x}]}", "dependsOn-> shop/HelmRelease.helm.toolkit.fluxcd.io/x"},
	{"Alert.notification.toolkit.fluxcd.io", "spec/providerRef/name", "Provider.notification.toolkit.fluxcd.io",
		"{providerRef: {name: x}}", "providerRef-> shop/Provider.notification.toolkit.fluxcd.io/x"},
	{"GitRepository.source.toolkit.fluxcd.io", "spec/secretRef/name", "Secret",
		"{secretRef: {name: x}}", "secretRef-> shop/Secret/x"},
	{"OCIRepository.source.toolkit.fluxcd.io", "spec/secretRef/name", "Secret",
		"{secretRef: {name: x}}", "secretRef-> shop/Secret/x"},
	{"HelmRepository.source.toolkit.fluxcd.io", "spec/secretRef/name", "Secret",
		"{secretRef: {name: x}}", "secretRef-> shop/Secret/x"},
	{"Bucket.source.toolkit.fluxcd.io", "spec/secretRef/name", "Secret",
		"{secretRef: {name: x}}", "secretRef-> shop/Secret/x"},
	{"Provider.notification.toolkit.fluxcd.io", "spec/secretRef/name", "Secret",
		"{secretRef: {name: x}}", "secretRef-> shop/Secret/x"},
	{"Receiver.notification.toolkit.fluxcd.io", "spec/secretRef/name", "Secret",
		"{secretRef: {name: x}}", "secretRef-> shop/Secret/x"},
	{"Prometheus.monitoring.coreos.com", "spec/serviceAccountName", "ServiceAccount",
		"{serviceAccountName: x}", "serviceAccountName-> shop/ServiceAccount/x"},
	{"Alertmanager.monitoring.coreos.com", "spec/serviceAccountName", "ServiceAccount",
		"{serviceAccountName: x}", "serviceAccountName-> shop/ServiceAccount/x"},
	{"ServiceMonitor.monitoring.coreos.com", "spec/endpoints/authorization/credentials/name", "Secret",
		"{endpoints: [{authorization: {credentials: {name: x, key: token}}}]}", "credentials-> shop/Secret/x"},
	{"ServiceMonitor.monitoring.coreos.com", "spec/endpoints/tlsConfig/ca/secret/name", "Secret",
		"{endpoints: [{tlsConfig: {ca: {secret: {name: x, key: ca.crt}}}}]}", "secret-> shop/Secret/x"},
	{"ServiceMonitor.monitoring.coreos.com", "spec/endpoints/tlsConfig/cert/secret/name", "Secret",
		"{endpoints: [{tlsConfig: {cert: {secret: {name: x, key: tls.crt}}}}]}", "secret-> shop/Secret/x"},
	{"ServiceMonitor.monitoring.coreos.com", "spec/endpoints/tlsConfig/keySecret/name", "Secret",
		"{endpoints: [{tlsConfig: {keySecret: {name: x, key: tls.key}}}]}", "keySecret-> shop/Secret/x"},
}

// customObject writes an object of kind, written as "Kind.group", in namespace
// shop.
func customObject(kind, name, spec string) string {
	gk := schema.ParseGroupKind(kind)
	return "apiVersion: " + gk.Group + "/v1\nkind: " + gk.Kind +
		"\nmetadata: {name: " + name + ", namespace: shop}\nspec: " + spec + "\n"
}

func knownEdges(t *testing.T, manifest string) []string {
	t.Helper()
	return edgeList(buildYAML(t, manifest, dependency.Options{}))
}

func TestKnown_EveryRule(t *testing.T) {
	for _, row := range knownRows {
		t.Run(row.source+" "+row.path+" "+row.target, func(t *testing.T) {
			assert.Equal(t, []string{"shop/" + row.source + "/w -" + row.want},
				knownEdges(t, customObject(row.source, "w", row.spec)))
		})
	}
}

// A rule of the file without an object above, or the reverse, is a failure.
func TestKnown_FileLoadsAndEveryRuleHasAnObject(t *testing.T) {
	data, err := os.ReadFile("known.yaml")
	require.NoError(t, err)
	_, err = dependency.LoadRules(strings.NewReader(string(data)))
	require.NoError(t, err)

	var file struct {
		NameReference []struct {
			Kind, Group string
			FieldSpecs  []struct{ Kind, Group, Path string }
		}
	}
	require.NoError(t, yaml.UnmarshalStrict(data, &file))
	var inFile, inRows []string
	for _, entry := range file.NameReference {
		target := schema.GroupKind{Group: entry.Group, Kind: entry.Kind}
		for _, spec := range entry.FieldSpecs {
			require.NotEmpty(t, spec.Group, "a source without a group would be that kind of any group")
			source := schema.GroupKind{Group: spec.Group, Kind: spec.Kind}
			inFile = append(inFile, source.String()+" "+spec.Path+" "+target.String())
		}
	}
	for _, row := range knownRows {
		inRows = append(inRows, row.source+" "+row.path+" "+row.target)
	}
	assert.ElementsMatch(t, inRows, inFile)
}

func TestKnown_IssuerRef(t *testing.T) {
	const (
		certificate = "Certificate.cert-manager.io"
		from        = "shop/Certificate.cert-manager.io/web -issuerRef-> "
		issuer      = "shop/Issuer.cert-manager.io/a"
		cluster     = "ClusterIssuer.cert-manager.io/a"
	)
	tests := []struct {
		name, source, spec string
		want               []string
	}{
		{name: "no kind", spec: "{issuerRef: {name: a}}", want: []string{from + issuer}},
		{name: "kind Issuer", spec: "{issuerRef: {name: a, kind: Issuer}}", want: []string{from + issuer}},
		{name: "kind ClusterIssuer", spec: "{issuerRef: {name: a, kind: ClusterIssuer}}", want: []string{from + cluster}},
		{name: "an empty group", spec: `{issuerRef: {name: a, group: ""}}`, want: []string{from + issuer}},
		{name: "the group", spec: "{issuerRef: {name: a, group: cert-manager.io}}", want: []string{from + issuer}},
		{name: "an external issuer kind", spec: "{issuerRef: {name: a, kind: AWSPCAIssuer}}"},
		{name: "an external issuer group", spec: "{issuerRef: {name: a, kind: Issuer, group: awspca.cert-manager.io}}"},
		{name: "no issuerRef", spec: "{dnsNames: [web.example.com]}"},
		{name: "a Certificate of another group", source: "Certificate.example.com", spec: "{issuerRef: {name: a}}"},
		{name: "a ClusterIssuer's CA Secret", source: "ClusterIssuer.cert-manager.io", spec: "{ca: {secretName: a}}"},
		{name: "an Issuer of another group", source: "Issuer.example.com", spec: "{ca: {secretName: a}}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := tt.source
			if source == "" {
				source = certificate
			}

			assert.Equal(t, tt.want, knownEdges(t, customObject(source, "web", tt.spec)))
		})
	}
}

// ClusterIssuer and ClusterSecretStore have no namespace, also without their
// CRDs.
func TestKnown_ClusterScope(t *testing.T) {
	object := func(apiVersion, kind, metadata string) string {
		return "apiVersion: " + apiVersion + "\nkind: " + kind + "\nmetadata: " + metadata + "\n"
	}
	tests := []struct {
		name, apiVersion, kind, metadata, want string
	}{
		{name: "ClusterIssuer", apiVersion: "cert-manager.io/v1", kind: "ClusterIssuer",
			metadata: "{name: a}", want: "ClusterIssuer.cert-manager.io/a"},
		{name: "ClusterSecretStore", apiVersion: "external-secrets.io/v1", kind: "ClusterSecretStore",
			metadata: "{name: a}", want: "ClusterSecretStore.external-secrets.io/a"},
		{name: "a written namespace is dropped", apiVersion: "cert-manager.io/v1", kind: "ClusterIssuer",
			metadata: "{name: a, namespace: ops}", want: "ClusterIssuer.cert-manager.io/a"},
		{name: "Issuer", apiVersion: "cert-manager.io/v1", kind: "Issuer",
			metadata: "{name: a}", want: "default/Issuer.cert-manager.io/a"},
		{name: "SecretStore", apiVersion: "external-secrets.io/v1", kind: "SecretStore",
			metadata: "{name: a}", want: "default/SecretStore.external-secrets.io/a"},
		{name: "ClusterIssuer of another group", apiVersion: "example.com/v1", kind: "ClusterIssuer",
			metadata: "{name: a}", want: "default/ClusterIssuer.example.com/a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, object(tt.apiVersion, tt.kind, tt.metadata), dependency.Options{})

			assert.Equal(t, []string{tt.want}, nodeIDs(g, true))
		})
	}

	t.Run("a declared store is the target", func(t *testing.T) {
		g := buildYAML(t, customObject("ExternalSecret.external-secrets.io", "db",
			"{secretStoreRef: {name: vault, kind: ClusterSecretStore}, target: {creationPolicy: None}}")+"---\n"+
			object("external-secrets.io/v1", "ClusterSecretStore", "{name: vault}"), dependency.Options{})

		assert.Equal(t, []string{"shop/ExternalSecret.external-secrets.io/db -secretStoreRef-> " +
			"ClusterSecretStore.external-secrets.io/vault"}, edgeList(g))
		assert.Empty(t, nodeIDs(g, false))
	})
}

func TestKnown_Flux(t *testing.T) {
	const (
		kustomization = "Kustomization.kustomize.toolkit.fluxcd.io"
		release       = "HelmRelease.helm.toolkit.fluxcd.io"
		from          = "shop/" + kustomization + "/apps "
	)
	tests := []struct {
		name, source, spec string
		want               []string
	}{
		{
			name: "sourceRef with a namespace", source: kustomization,
			spec: "{sourceRef: {kind: GitRepository, name: fleet, namespace: flux-system}}",
			want: []string{from + "-sourceRef-> flux-system/GitRepository.source.toolkit.fluxcd.io/fleet"},
		},
		{
			name: "dependsOn with and without a namespace", source: kustomization,
			spec: "{dependsOn: [{name: crds}, {name: infra, namespace: flux-system}]}",
			want: []string{
				from + "-dependsOn-> flux-system/" + kustomization + "/infra",
				from + "-dependsOn-> shop/" + kustomization + "/crds",
			},
		},
		{
			name: "substituteFrom that is optional", source: kustomization,
			spec: "{postBuild: {substituteFrom: [{kind: ConfigMap, name: vars, optional: true}, {kind: Secret, name: keys}]}}",
			want: []string{from + "-substituteFrom?-> shop/ConfigMap/vars", from + "-substituteFrom-> shop/Secret/keys"},
		},
		{
			name: "a source kind that no rule names", source: kustomization,
			spec: "{sourceRef: {kind: ExternalArtifact, name: fleet}}",
		},
		{
			name: "a chartRef kind that no rule names", source: release,
			spec: "{chartRef: {kind: HelmRepository, name: fleet}}",
		},
		{
			name: "fields that are not covered", source: release,
			spec: "{valuesFrom: [{kind: ConfigMap, name: values}]}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, knownEdges(t, customObject(tt.source, "apps", tt.spec)))
		})
	}
}

// The rules of --refs come before the known ones.
func TestKnown_RefsFileFirst(t *testing.T) {
	const (
		source = "kind: Certificate, group: cert-manager.io, path: spec/issuerRef/name"
		from   = "shop/Certificate.cert-manager.io/web -issuerRef-> shop/"
	)
	other := entry("kind: AWSPCAIssuer, group: awspca.cert-manager.io", source)
	certificate := func(ref string) string {
		return customObject("Certificate.cert-manager.io", "web", "{issuerRef: "+ref+"}")
	}
	tests := []struct {
		name, ref, config string
		want              []string
	}{
		{
			name: "the same rule gives one link with one reason", ref: "{name: a}",
			config: entry("kind: Issuer, group: cert-manager.io", source),
			want:   []string{from + "Issuer.cert-manager.io/a"},
		},
		{
			name: "another target kind for the path wins", ref: "{name: a}", config: other,
			want: []string{from + "AWSPCAIssuer.awspca.cert-manager.io/a"},
		},
		{
			name: "a written kind that the file does not give", ref: "{name: a, kind: Issuer}", config: other,
			want: []string{from + "Issuer.cert-manager.io/a"},
		},
		{
			name: "a source without a group", ref: "{name: a}",
			config: entry("kind: Vault", "kind: Certificate, path: spec/issuerRef/name"),
			want:   []string{from + "Vault/a"},
		},
		{
			name: "the path written without name", ref: "{name: a}",
			config: entry("kind: Vault", "kind: Certificate, path: spec/issuerRef"),
			want:   []string{from + "Vault/a"},
		},
		{
			name: "a rule for another path leaves the known one", ref: "{name: a}",
			config: entry("kind: Secret", "kind: Certificate, path: spec/secretName"),
			want:   []string{from + "Issuer.cert-manager.io/a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, refsEdges(t, certificate(tt.ref), tt.config))
		})
	}
}

// A --refs file with only the ClusterIssuer row of the known rules comes first,
// so it decides the kind of a reference that has none.
func TestKnown_RefsFileSetsTheDefaultKind(t *testing.T) {
	const from = "shop/Certificate.cert-manager.io/web -issuerRef-> "
	config := entry("kind: ClusterIssuer, group: cert-manager.io",
		"kind: Certificate, group: cert-manager.io, path: spec/issuerRef/name")
	tests := []struct {
		name, ref, want string
	}{
		{name: "no kind", ref: "{name: ca}", want: "ClusterIssuer.cert-manager.io/ca"},
		{name: "a written kind stays", ref: "{name: ca, kind: Issuer}", want: "shop/Issuer.cert-manager.io/ca"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			certificate := customObject("Certificate.cert-manager.io", "web", "{issuerRef: "+tt.ref+"}")

			assert.Equal(t, []string{from + tt.want}, refsEdges(t, certificate, config))
		})
	}
}

// Known rules are not those of Options.Rules, from which a cluster read learns
// which kinds to ask for and which it did not.
func TestKnown_NotAmongTheRulesOfTheRun(t *testing.T) {
	var opts dependency.Options
	buildYAML(t, customObject("Certificate.cert-manager.io", "web", "{issuerRef: {name: a}}"), opts)

	assert.Empty(t, dependency.RuleKinds(opts.Rules))
	assert.Empty(t, dependency.SourcesOutside(opts.Rules, nil))
}

// The objects as the charts and repositories of these operators write them.
func TestKnown_RealWorld(t *testing.T) {
	const manifest = `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: podinfo-tls, namespace: apps, labels: {app.kubernetes.io/name: podinfo}}
spec:
  secretName: podinfo-tls
  dnsNames: [podinfo.example.com]
  issuerRef: {group: cert-manager.io, kind: ClusterIssuer, name: letsencrypt}
---
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata: {name: letsencrypt}
spec: {acme: {privateKeySecretRef: {name: letsencrypt-key}}}
---
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata: {name: db, namespace: apps}
spec:
  secretStoreRef: {kind: ClusterSecretStore, name: aws}
  target: {name: db}
  data: [{secretKey: password, remoteRef: {key: db, property: password}}]
---
apiVersion: helm.toolkit.fluxcd.io/v2
kind: HelmRelease
metadata: {name: podinfo, namespace: apps}
spec:
  interval: 10m
  chart:
    spec: {chart: podinfo, sourceRef: {kind: HelmRepository, name: podinfo, namespace: flux-system}}
---
apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata: {name: podinfo, namespace: flux-system}
spec: {url: "https://example.com/charts", secretRef: {name: charts-auth}}
---
apiVersion: monitoring.coreos.com/v1
kind: Prometheus
metadata: {name: k8s, namespace: monitoring}
spec: {serviceAccountName: prometheus-k8s, secrets: [etcd]}
`
	g := buildYAML(t, manifest, dependency.Options{})

	assert.ElementsMatch(t, []string{
		"apps/Certificate.cert-manager.io/podinfo-tls -issuerRef-> ClusterIssuer.cert-manager.io/letsencrypt",
		"apps/Certificate.cert-manager.io/podinfo-tls -creates-> apps/Secret/podinfo-tls",
		"apps/ExternalSecret.external-secrets.io/db -secretStoreRef-> ClusterSecretStore.external-secrets.io/aws",
		"apps/ExternalSecret.external-secrets.io/db -creates-> apps/Secret/db",
		"apps/HelmRelease.helm.toolkit.fluxcd.io/podinfo -sourceRef-> " +
			"flux-system/HelmRepository.source.toolkit.fluxcd.io/podinfo",
		"flux-system/HelmRepository.source.toolkit.fluxcd.io/podinfo -secretRef-> flux-system/Secret/charts-auth",
		"monitoring/Prometheus.monitoring.coreos.com/k8s -serviceAccountName-> monitoring/ServiceAccount/prometheus-k8s",
	}, edgeList(g))
	assertInEveryFormat(t, g, "podinfo-tls", "letsencrypt", "aws", "charts-auth", "prometheus-k8s")
}
