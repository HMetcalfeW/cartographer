package dependency_test

import (
	"encoding/json"
	"html"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	webCertificate = `
apiVersion: cert-manager.io/v1
kind: Certificate
metadata: {name: web}
spec: {secretName: web-tls}
`
	webTLSIngressWithIssuer = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, annotations: {cert-manager.io/issuer: ca}}
spec:
  tls:
    - {hosts: [web.example.com], secretName: web-tls}
`
	webTLSIngress = `
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web}
spec:
  tls:
    - {hosts: [web.example.com], secretName: web-tls}
`
)

// madeBy is an object of apiVersion and kind with the name web, the annotations
// and the spec.
func madeBy(apiVersion, kind, annotations, spec string) string {
	return "apiVersion: " + apiVersion + "\nkind: " + kind +
		"\nmetadata: {name: web, annotations: {" + annotations + "}}\nspec: " + spec + "\n"
}

// createdIDs returns the IDs of the nodes of g that are marked as created.
func createdIDs(g *dependency.Graph) []string {
	var ids []string
	for _, n := range g.Nodes {
		if n.Created {
			ids = append(ids, n.ID())
		}
	}
	return ids
}

func TestBuild_Creates_Certificate(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{
			name:  "secretName",
			input: webCertificate,
			want:  []string{"default/Certificate.cert-manager.io/web -creates-> default/Secret/web-tls"},
		},
		{name: "empty secretName", input: madeBy("cert-manager.io/v1", "Certificate", "", `{secretName: ""}`)},
		{name: "no secretName", input: madeBy("cert-manager.io/v1", "Certificate", "", "{}")},
		{name: "secretName of another type", input: madeBy("cert-manager.io/v1", "Certificate", "", "{secretName: 1}")},
		{name: "another group", input: madeBy("certs.example.com/v1", "Certificate", "", "{secretName: web-tls}")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.input, dependency.Options{})

			assert.Equal(t, tt.want, edgeList(g))
		})
	}
}

func TestBuild_Creates_ExternalSecret(t *testing.T) {
	const from = "default/ExternalSecret.external-secrets.io/web -creates-> default/Secret/"
	tests := []struct {
		name string
		spec string
		want []string
	}{
		{"target name", "{target: {name: db}}", []string{from + "db"}},
		{"own name without a target", "{}", []string{from + "web"}},
		{"own name with a target without one", "{target: {creationPolicy: Owner}}", []string{from + "web"}},
		{"Orphan", "{target: {creationPolicy: Orphan, name: db}}", []string{from + "db"}},
		{"a template", "{target: {name: db, template: {data: {a: b}}}}", []string{from + "db"}},
		{"Merge", "{target: {creationPolicy: Merge, name: db}}", nil},
		{"None", "{target: {creationPolicy: None, name: db}}", nil},
		{"a manifest", "{target: {name: db, manifest: {apiVersion: v1, kind: ConfigMap}}}", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, madeBy("external-secrets.io/v1", "ExternalSecret", "", tt.spec), dependency.Options{})

			assert.Equal(t, tt.want, edgeList(g))
		})
	}

	t.Run("another group", func(t *testing.T) {
		g := buildYAML(t, madeBy("example.com/v1", "ExternalSecret", "", "{}"), dependency.Options{})

		assert.Empty(t, edgeList(g))
	})
}

func TestBuild_Creates_Ingress(t *testing.T) {
	const (
		clusterIssuer = "cert-manager.io/cluster-issuer: ca"
		issuer        = "cert-manager.io/issuer: ca"
		tls           = "{tls: [{hosts: [a.example.com], secretName: web-tls}]}"
		creates       = "default/Ingress/web -creates-> default/Secret/web-tls"
		reads         = "default/Ingress/web -tlsSecret-> default/Secret/web-tls"
		acme          = `kubernetes.io/tls-acme: "true"`
	)
	tests := []struct {
		name                          string
		apiVersion, annotations, spec string
		want                          []string
	}{
		{"cluster issuer", "networking.k8s.io/v1", clusterIssuer, tls, []string{creates, reads}},
		{"issuer", "networking.k8s.io/v1", issuer, tls, []string{creates, reads}},
		{"extensions", "extensions/v1beta1", issuer, tls, []string{creates, reads}},
		{
			"beside an annotation that is not a string", "networking.k8s.io/v1",
			issuer + ", replicas: 1", tls, []string{creates, reads},
		},
		{"no annotation", "networking.k8s.io/v1", "", tls, []string{reads}},
		{"empty annotation", "networking.k8s.io/v1", `cert-manager.io/issuer: ""`, tls, []string{reads}},
		// cert-manager rejects an object that names two issuers.
		{"both annotations", "networking.k8s.io/v1", issuer + ", " + clusterIssuer, tls, []string{reads}},
		{
			"both annotations, the cluster issuer empty", "networking.k8s.io/v1",
			issuer + `, cert-manager.io/cluster-issuer: ""`, tls, []string{reads},
		},
		{
			"both annotations, the issuer empty", "networking.k8s.io/v1",
			clusterIssuer + `, cert-manager.io/issuer: ""`, tls, []string{reads},
		},
		{"empty cluster issuer", "networking.k8s.io/v1", `cert-manager.io/cluster-issuer: ""`, tls, []string{reads}},
		{
			"cluster issuer with a kind", "networking.k8s.io/v1",
			clusterIssuer + ", cert-manager.io/issuer-kind: ClusterIssuer", tls, []string{reads},
		},
		{
			"cluster issuer with an empty group", "networking.k8s.io/v1",
			clusterIssuer + `, cert-manager.io/issuer-group: ""`, tls, []string{reads},
		},
		{
			"issuer with a kind and a group", "networking.k8s.io/v1",
			issuer + ", cert-manager.io/issuer-kind: Vault, cert-manager.io/issuer-group: example.com", tls,
			[]string{creates, reads},
		},
		{"tls-acme", "networking.k8s.io/v1", acme, tls, []string{creates, reads}},
		{"tls-acme, extensions", "extensions/v1beta1", acme, tls, []string{creates, reads}},
		{"tls-acme beside an issuer", "networking.k8s.io/v1", acme + ", " + issuer, tls, []string{creates, reads}},
		{"tls-acme false", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "false"`, tls, []string{reads}},
		{"tls-acme True", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "True"`, tls, []string{creates, reads}},
		{"tls-acme TRUE", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "TRUE"`, tls, []string{creates, reads}},
		{"tls-acme t", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "t"`, tls, []string{creates, reads}},
		{"tls-acme 1", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "1"`, tls, []string{creates, reads}},
		{"tls-acme 0", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "0"`, tls, []string{reads}},
		{"tls-acme yes", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "yes"`, tls, []string{reads}},
		{"tls-acme in mixed case", "networking.k8s.io/v1", `kubernetes.io/tls-acme: "tRue"`, tls, []string{reads}},
		{"tls-acme not a string", "networking.k8s.io/v1", "kubernetes.io/tls-acme: true", tls, []string{reads}},
		{"tls-acme without hosts", "networking.k8s.io/v1", acme, "{tls: [{secretName: web-tls}]}", []string{reads}},
		// cert-manager rejects these for what the issuer annotations say.
		{
			"tls-acme beside both annotations", "networking.k8s.io/v1",
			acme + ", " + issuer + ", " + clusterIssuer, tls, []string{reads},
		},
		{
			"tls-acme beside an empty issuer", "networking.k8s.io/v1",
			acme + `, cert-manager.io/issuer: ""`, tls, []string{reads},
		},
		{
			"tls-acme beside an empty cluster issuer", "networking.k8s.io/v1",
			acme + `, cert-manager.io/cluster-issuer: ""`, tls, []string{reads},
		},
		{"no hosts", "networking.k8s.io/v1", issuer, "{tls: [{secretName: web-tls}]}", []string{reads}},
		{"empty hosts", "networking.k8s.io/v1", issuer, "{tls: [{hosts: [], secretName: web-tls}]}", []string{reads}},
		{
			"another group", "networking.internal.knative.dev/v1alpha1", issuer, tls,
			[]string{"default/Ingress.networking.internal.knative.dev/web -tlsSecret-> default/Secret/web-tls"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, madeBy(tt.apiVersion, "Ingress", tt.annotations, tt.spec), dependency.Options{})

			assert.Equal(t, tt.want, edgeList(g))
		})
	}
}

// cert-manager rejects an Ingress whole when two entries of tls have the same
// secretName, with hosts or not.
func TestBuild_Creates_IngressSecretNames(t *testing.T) {
	const a = "{hosts: [a.example.com], secretName: a}"
	const c = "{hosts: [c.example.com], secretName: c}"

	tests := []struct {
		name, tls string
		want      []string
	}{
		{"each its own", a + ", " + c, []string{"default/Secret/a", "default/Secret/c"}},
		{"one twice", a + ", {hosts: [b.example.com], secretName: a}", nil},
		{"one twice beside another", a + ", " + c + ", " + a, nil},
		{"once with hosts and once without", c + ", " + a + ", {secretName: a}", nil},
		{"one entry without a name", a + ", {hosts: [b.example.com]}", []string{"default/Secret/a"}},
		{"two entries without a name", a + ", {hosts: [b.example.com]}, {hosts: [c.example.com]}", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, madeBy("networking.k8s.io/v1", "Ingress", "cert-manager.io/issuer: ca",
				"{tls: ["+tt.tls+"]}"), dependency.Options{})

			assert.Equal(t, tt.want, createdIDs(g))
		})
	}
}

// Each entry of tls stands for itself.
func TestBuild_Creates_IngressEntryWithoutHosts(t *testing.T) {
	g := buildYAML(t, madeBy("networking.k8s.io/v1", "Ingress", "cert-manager.io/issuer: ca",
		"{tls: [{hosts: [a.example.com], secretName: a}, {secretName: b}]}"), dependency.Options{})

	assert.Equal(t, []string{"default/Secret/a"}, createdIDs(g))
}

func TestBuild_Creates_Listeners(t *testing.T) {
	const annotation = "cert-manager.io/cluster-issuer: ca"
	listener := func(protocol, hostname, mode, ref string) string {
		return "{listeners: [{name: l, protocol: " + protocol + ", hostname: " + hostname +
			", tls: {mode: " + mode + ", certificateRefs: [" + ref + "]}}]}"
	}
	https := func(ref string) string { return listener("HTTPS", "a.example.com", "Terminate", ref) }
	ignore := func(names string) string { return `, cert-manager.io/ignore-tls-listeners: "` + names + `"` }

	tests := []struct {
		name        string
		annotations string
		spec        string
		creates     bool
	}{
		{"HTTPS", annotation, https("{name: web-tls}"), true},
		{"issuer annotation", "cert-manager.io/issuer: ca", https("{name: web-tls}"), true},
		{"TLS without a mode", annotation, listener("TLS", "a.example.com", `""`, "{name: web-tls}"), true},
		{"kind and group written", annotation, https(`{group: "", kind: Secret, name: web-tls}`), true},
		{"its own namespace written", annotation, https("{name: web-tls, namespace: default}"), true},
		{"no annotation", "", https("{name: web-tls}"), false},
		{"tls-acme, which is for an Ingress", `kubernetes.io/tls-acme: "true"`, https("{name: web-tls}"), false},
		{"empty annotation", `cert-manager.io/cluster-issuer: ""`, https("{name: web-tls}"), false},
		{"another kind", annotation, https("{kind: ConfigMap, name: web-tls}"), false},
		{"a Secret of another group", annotation, https("{group: example.com, name: web-tls}"), false},
		{"Passthrough", annotation, listener("TLS", "a.example.com", "Passthrough", "{name: web-tls}"), false},
		{"no hostname", annotation, listener("HTTPS", `""`, "Terminate", "{name: web-tls}"), false},
		{"HTTP", annotation, listener("HTTP", "a.example.com", "Terminate", "{name: web-tls}"), false},
		{"another namespace", annotation, https("{name: web-tls, namespace: certs}"), false},
		{"both annotations", annotation + ", cert-manager.io/issuer: ca", https("{name: web-tls}"), false},
		{"both annotations, one empty", annotation + `, cert-manager.io/issuer: ""`, https("{name: web-tls}"), false},
		{"cluster issuer with a kind", annotation + ", cert-manager.io/issuer-kind: ClusterIssuer",
			https("{name: web-tls}"), false},
		{"listener ignored", annotation + ignore("l"), https("{name: web-tls}"), false},
		{"listener ignored in a list", annotation + ignore("m, l"), https("{name: web-tls}"), false},
		{"other listeners ignored", annotation + ignore("m,ll"), https("{name: web-tls}"), true},
		{"no listener ignored", annotation + ignore(""), https("{name: web-tls}"), true},
		// An empty annotation names no listener, not even one without a name.
		{"listener without a name", annotation, strings.Replace(https("{name: web-tls}"), "name: l, ", "", 1), true},
	}
	for _, kind := range []string{"Gateway", "ListenerSet"} {
		for _, tt := range tests {
			t.Run(kind+" "+tt.name, func(t *testing.T) {
				g := buildYAML(t, madeBy("gateway.networking.k8s.io/v1", kind, tt.annotations, tt.spec),
					dependency.Options{})

				edges := edgeList(g)
				// The certificateRef link is there either way.
				require.Len(t, g.Edges, 1, edges)
				if !tt.creates {
					assert.Len(t, g.Edges[0].Reasons, 1, edges)
					assert.Empty(t, createdIDs(g))
					return
				}
				assert.Len(t, g.Edges[0].Reasons, 2, edges)
				assert.Equal(t, []string{"default/Secret/web-tls"}, createdIDs(g))
			})
		}
	}

	t.Run("a Gateway of another group", func(t *testing.T) {
		g := buildYAML(t, madeBy("networking.istio.io/v1", "Gateway", annotation, https("{name: web-tls}")),
			dependency.Options{})

		assert.Empty(t, edgeList(g))
	})
}

func TestBuild_Creates_NodeIsCreated(t *testing.T) {
	const declared = "apiVersion: v1\nkind: Secret\nmetadata: {name: web-tls}\n"
	const mount = "{volumes: [{name: v, secret: {secretName: web-tls}}]}"
	reader := deployment("", mount)

	t.Run("made and not declared", func(t *testing.T) {
		g := buildYAML(t, manifests(webCertificate, webTLSIngress), dependency.Options{})

		assert.Equal(t, []string{"default/Secret/web-tls"}, createdIDs(g))
		assert.Contains(t, nodeIDs(g, false), "default/Secret/web-tls")
	})

	t.Run("made and declared", func(t *testing.T) {
		g := buildYAML(t, manifests(webCertificate, declared), dependency.Options{})

		assert.Empty(t, createdIDs(g))
		assert.Contains(t, nodeIDs(g, true), "default/Secret/web-tls")
		assert.Equal(t, []string{"default/Certificate.cert-manager.io/web -creates-> default/Secret/web-tls"},
			edgeList(g))
	})

	t.Run("not made", func(t *testing.T) {
		g := buildYAML(t, reader, dependency.Options{})

		assert.Empty(t, createdIDs(g))
	})

	t.Run("in another namespace than its reader", func(t *testing.T) {
		g := buildYAML(t, manifests(
			strings.Replace(webCertificate, "{name: web}", "{name: web, namespace: a}", 1),
			deployment("b", mount),
		), dependency.Options{})

		assert.Equal(t, []string{"a/Secret/web-tls"}, createdIDs(g))
		assert.Contains(t, nodeIDs(g, false), "b/Secret/web-tls")
	})
}

func TestBuild_Creates_InDerivedGraphs(t *testing.T) {
	g := buildYAML(t, manifests(webCertificate, webTLSIngress), dependency.Options{})
	ingress := dependency.Ref{Namespace: "default", Name: "web"}
	ingress.Group, ingress.Kind = "networking.k8s.io", "Ingress"

	derived := map[string]*dependency.Graph{
		"neighborhood": g.Neighborhood([]dependency.Ref{ingress}, 1),
		"without the maker": g.Without(func(n dependency.Node) bool {
			return n.Kind == "Certificate"
		}),
	}
	for name, sub := range derived {
		t.Run(name, func(t *testing.T) {
			assert.NotContains(t, strings.Join(edgeList(sub), "\n"), "creates>")
			assert.Equal(t, []string{"default/Secret/web-tls"}, createdIDs(sub))
			assert.Contains(t, dependency.GenerateTree(sub, dependency.TreeOptions{}),
				"Secret/web-tls (created)")
		})
	}
}

// A field that holds the name of the Secret is a link already, so a rule of a
// refs file for it adds nothing.
func TestBuild_Creates_RefsRuleForSecretName(t *testing.T) {
	rules := loadRules(t, `
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Certificate, group: cert-manager.io, path: spec/secretName}
`)

	g := buildYAML(t, webCertificate, dependency.Options{Rules: rules})

	// What the maker is said to need is a link of its own.
	assert.Equal(t, []string{
		"default/Certificate.cert-manager.io/web -creates-> default/Secret/web-tls",
		"default/Certificate.cert-manager.io/web -secretName-> default/Secret/web-tls",
	}, edgeList(g))
	assert.Equal(t, []string{"default/Secret/web-tls"}, createdIDs(g))
}

// Both links are named "creates", and the one that the rule gives wins.
func TestBuild_Creates_RefsRuleOfTheSameName(t *testing.T) {
	rules := loadRules(t, `
nameReference:
  - kind: Secret
    fieldSpecs:
      - {kind: Certificate, group: cert-manager.io, path: spec/creates}
`)

	g := buildYAML(t, madeBy("cert-manager.io/v1", "Certificate", "", "{secretName: web-tls, creates: web-tls}"),
		dependency.Options{Rules: rules})

	require.Len(t, g.Edges, 1)
	assert.Equal(t, []dependency.Reason{{Name: "creates"}}, g.Edges[0].Reasons)
	assert.Equal(t, []string{"default/Secret/web-tls"}, createdIDs(g))
}

// A maker makes the Secret in its own namespace, also when it wrote none and a
// Secret of that name is declared in another.
func TestBuild_Creates_OwnNamespace(t *testing.T) {
	const annotations = "cert-manager.io/issuer: ca"
	secret := "apiVersion: v1\nkind: Secret\nmetadata: {name: web-tls, namespace: a}\n"

	tests := []struct {
		name, maker, want string
	}{
		{"Certificate", webCertificate, "default/Certificate.cert-manager.io/web"},
		{"ExternalSecret", madeBy("external-secrets.io/v1", "ExternalSecret", "",
			"{target: {name: web-tls}}"), "default/ExternalSecret.external-secrets.io/web"},
		{"Ingress", webTLSIngressWithIssuer, "default/Ingress/web"},
		{"SealedSecret", strings.Replace(madeBy("bitnami.com/v1alpha1", "SealedSecret", "", "{}"),
			"name: web,", "name: web-tls,", 1), "default/SealedSecret.bitnami.com/web-tls"},
		{"Gateway", madeBy("gateway.networking.k8s.io/v1", "Gateway", annotations,
			"{listeners: [{name: l, protocol: HTTPS, hostname: a.example.com, "+
				"tls: {certificateRefs: [{name: web-tls}]}}]}"), "default/Gateway/web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, manifests(tt.maker, secret), dependency.Options{})

			assert.Contains(t, edgeList(g), tt.want+" -creates-> default/Secret/web-tls")
			assert.Equal(t, []string{"default/Secret/web-tls"}, createdIDs(g))
		})
	}
}

func TestBuild_Creates_SealedSecret(t *testing.T) {
	const creates = "shop/SealedSecret.bitnami.com/db -creates-> shop/Secret/db"
	sealed := func(apiVersion, spec string) string {
		return object(apiVersion, "SealedSecret", "db", "shop", "spec: "+spec)
	}

	tests := []struct {
		name, input string
		want        []string
	}{
		{"its own name and namespace", sealed("bitnami.com/v1alpha1", "{encryptedData: {a: b}}"), []string{creates}},
		// Unseal sets the name and namespace after it copies the template.
		{
			"a template that names another",
			sealed("bitnami.com/v1alpha1", "{template: {metadata: {name: other, namespace: prod}}}"),
			[]string{creates},
		},
		{"another group", sealed("example.com/v1", "{}"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.input, dependency.Options{})

			assert.Equal(t, tt.want, edgeList(g))
		})
	}
}

// statefulSet is a StatefulSet "pg" with the claim template "data".
func statefulSet(apiVersion, namespace string) string {
	return object(apiVersion, "StatefulSet", "pg", namespace,
		"spec: {volumeClaimTemplates: [{metadata: {name: data}}]}")
}

// claimant is a Pod "p" that mounts the claim name.
func claimant(namespace, name string) string {
	return object("v1", "Pod", "p", namespace,
		"spec: {volumes: [{name: v, persistentVolumeClaim: {claimName: \""+name+"\"}}]}")
}

func TestBuild_Creates_ClaimTemplate(t *testing.T) {
	const creates = "default/StatefulSet/pg -creates-> default/PersistentVolumeClaim/"
	reads := func(namespace, name string) string {
		return namespace + "/Pod/p -volume-> " + namespace + "/PersistentVolumeClaim/" + name
	}
	missing := func(set, name string) []string { return []string{reads("default", name), set} }
	made := func(name string) []string { return missing(creates+name, name) }
	notMade := func(name string) []string { return []string{reads("default", name)} }
	set := statefulSet("apps/v1", "")

	tests := []struct {
		name, input string
		want        []string
		created     []string
	}{
		{"the first", set + claimant("", "data-pg-0"), made("data-pg-0"), []string{"default/PersistentVolumeClaim/data-pg-0"}},
		{"a later one", set + claimant("", "data-pg-12"), made("data-pg-12"), []string{"default/PersistentVolumeClaim/data-pg-12"}},
		{"no ordinal", set + claimant("", "data-pg-x"), notMade("data-pg-x"), nil},
		{"an empty ordinal", set + claimant("", "data-pg-"), notMade("data-pg-"), nil},
		{"an ordinal with a leading zero", set + claimant("", "data-pg-01"), notMade("data-pg-01"), nil},
		{"an ordinal with a sign", set + claimant("", "data-pg-+1"), notMade("data-pg-+1"), nil},
		{"no dash", set + claimant("", "data"), notMade("data"), nil},
		{"another template", set + claimant("", "logs-pg-0"), notMade("logs-pg-0"), nil},
		{"another StatefulSet", set + claimant("", "data-my-0"), notMade("data-my-0"), nil},
		{
			"another namespace", statefulSet("apps/v1", "other") + claimant("", "data-pg-0"),
			notMade("data-pg-0"), nil,
		},
		{
			"a StatefulSet without that template", object("apps/v1", "StatefulSet", "pg", "", "spec: {}") +
				claimant("", "data-pg-0"), notMade("data-pg-0"), nil,
		},
		{
			"a custom StatefulSet", statefulSet("apps.kruise.io/v1beta1", "") + claimant("", "data-pg-0"),
			notMade("data-pg-0"), nil,
		},
		{"a claim that nothing refers to", set, nil, nil},
		{
			"a declared claim", set + claimant("", "data-pg-0") +
				object("v1", "PersistentVolumeClaim", "data-pg-0", ""),
			notMade("data-pg-0"), nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.input, dependency.Options{})

			assert.ElementsMatch(t, tt.want, edgeList(g))
			assert.Equal(t, tt.created, createdIDs(g))
		})
	}

	t.Run("outside the default namespace", func(t *testing.T) {
		g := buildYAML(t, statefulSet("apps/v1", "shop")+claimant("shop", "data-pg-0"), dependency.Options{})

		assert.ElementsMatch(t, []string{
			reads("shop", "data-pg-0"),
			"shop/StatefulSet/pg -creates-> shop/PersistentVolumeClaim/data-pg-0",
		}, edgeList(g))
		assert.Equal(t, []string{"shop/PersistentVolumeClaim/data-pg-0"}, createdIDs(g))
	})

	t.Run("a rule of a refs file refers to it", func(t *testing.T) {
		rules := loadRules(t, `
nameReference:
  - kind: PersistentVolumeClaim
    fieldSpecs:
      - {kind: Backup, group: example.com, path: spec/claim}
`)
		backup := object("example.com/v1", "Backup", "b", "", "spec: {claim: data-pg-0}")

		g := buildYAML(t, set+backup, dependency.Options{Rules: rules})

		assert.Contains(t, edgeList(g), creates+"data-pg-0")
		assert.Equal(t, []string{"default/PersistentVolumeClaim/data-pg-0"}, createdIDs(g))
	})

	t.Run("two StatefulSets name claims alike", func(t *testing.T) {
		other := object("apps/v1", "StatefulSet", "a-pg", "",
			"spec: {volumeClaimTemplates: [{metadata: {name: data}}]}")
		third := object("apps/v1", "StatefulSet", "pg", "",
			"spec: {volumeClaimTemplates: [{metadata: {name: data-a}}]}")

		g := buildYAML(t, other+third+claimant("", "data-a-pg-0"), dependency.Options{})

		assert.Contains(t, edgeList(g), "default/StatefulSet/a-pg -creates-> default/PersistentVolumeClaim/data-a-pg-0")
		assert.Contains(t, edgeList(g), creates+"data-a-pg-0")
	})

	t.Run("from a cluster", func(t *testing.T) {
		g := buildYAML(t, set+claimant("", "data-pg-0"), dependency.Options{FromCluster: true})

		assert.Contains(t, edgeList(g), creates+"data-pg-0")
		assert.Empty(t, createdIDs(g))
	})
}

// What a cluster does not hold does not exist, whatever was meant to make it.
func TestBuild_Creates_FromCluster(t *testing.T) {
	g := buildYAML(t, manifests(webCertificate, webTLSIngress), dependency.Options{FromCluster: true})

	assert.Empty(t, createdIDs(g))
	assert.Equal(t, []string{
		"default/Certificate.cert-manager.io/web -creates-> default/Secret/web-tls",
		"default/Ingress/web -tlsSecret-> default/Secret/web-tls",
	}, edgeList(g))
	assert.Contains(t, textOutputs(t, g)["tree"], "Secret/web-tls (not in input)")
	assert.NotContains(t, textOutputs(t, g)["tree"], "(created)")
}

func TestGenerate_CreatesEveryFormat(t *testing.T) {
	g := buildYAML(t, webCertificate, dependency.Options{})
	outputs := textOutputs(t, g)

	assert.Contains(t, outputs["tree"], "Secret/web-tls (created)")
	assert.Regexp(t, `Secret/web-tls \(created\) +creates`, outputs["tree"])
	assert.Contains(t, outputs["DOT"], `[tooltip="creates"]`)
	assert.Regexp(t, `"default/Secret/web-tls" \[.*style="rounded,dashed"`, outputs["DOT"])
	// The flowchart labels no link, so the arrow is all there is of one.
	assert.Contains(t, dependency.GenerateMermaid(g), "n1 --> n2")
	assert.Contains(t, dependency.GenerateMermaid(g), "class n2 missing")

	var doc struct {
		Nodes []map[string]any
		Edges []dependency.JSONEdge
	}
	require.NoError(t, json.Unmarshal([]byte(dependency.GenerateJSON(g)), &doc))
	require.Len(t, doc.Edges, 1)
	assert.Equal(t, "creates", doc.Edges[0].Reason)
	require.Len(t, doc.Nodes, 2)
	for _, node := range doc.Nodes {
		assert.NotContains(t, node, "created")
		assert.NotContains(t, node, "Created")
	}

	if !graphvizInstalled() {
		return
	}
	svg, err := dependency.RenderImage(t.Context(), g, "svg")
	require.NoError(t, err)
	assert.Contains(t, html.UnescapeString(string(svg)), "creates")
}
