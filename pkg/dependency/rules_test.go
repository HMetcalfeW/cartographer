package dependency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func TestBuild_PodSpecByKind(t *testing.T) {
	const spec = "{volumes: [{secret: {secretName: s}}]}"
	template := "spec: {template: {spec: " + spec + "}}"
	tests := []struct {
		kind, body string
		want       bool
	}{
		{"Pod", "spec: " + spec, true},
		{"Deployment", template, true},
		{"DaemonSet", template, true},
		{"StatefulSet", template, true},
		{"ReplicaSet", template, true},
		{"Job", template, true},
		{"CronJob", "spec: {jobTemplate: " + "{" + template + "}}", true},
		{"FooBar", template, false},
		{"ConfigMap", "spec: " + spec, false},
		{"CronJob", template, false},
		{"Deployment", "spec: {template: not-a-map}", false},
		{"Deployment", "spec: {template: {spec: not-a-map}}", false},
		{"Deployment", "spec: not-a-map", false},
	}
	for _, tt := range tests {
		t.Run(tt.kind+" "+tt.body, func(t *testing.T) {
			g := buildYAML(t, object("v1", tt.kind, "x", "", tt.body), dependency.Options{})
			var want []string
			if tt.want {
				want = []string{"default/" + tt.kind + "/x -volume-> default/Secret/s"}
			}
			assert.Equal(t, want, edgeList(g))
		})
	}
}

// Every pod spec field, marked optional or not. "?" marks an optional reason.
func TestBuild_PodSpecReferences(t *testing.T) {
	g := buildYAML(t, deployment("", `{
  serviceAccountName: sa,
  imagePullSecrets: [{name: pull, optional: true}],
  volumes: [
    {secret: {secretName: vol-s, optional: true}},
    {configMap: {name: vol-c, optional: true}},
    {persistentVolumeClaim: {claimName: data, optional: true}},
    {secret: not-a-map},
    just-a-string,
    {secret: {secretName: ""}},
    {configMap: {name: 7}}],
  containers: [{
    env: [
      {valueFrom: {secretKeyRef: {name: key-s, optional: true}}},
      {valueFrom: {configMapKeyRef: {name: key-c, optional: false}}},
      {valueFrom: {configMapKeyRef: {name: key-c-opt, optional: true}}},
      {value: plain}],
    envFrom: [{secretRef: {name: from-s}}, {configMapRef: {name: from-c, optional: true}}]}],
  initContainers: [{envFrom: [{secretRef: {name: init-s, optional: true}}]}],
  ephemeralContainers: [{envFrom: [{configMapRef: {name: debug-c}}]}]
}`), dependency.Options{})

	const from = "default/Deployment/web -"
	assert.Equal(t, []string{
		from + "envFrom-> default/ConfigMap/debug-c",
		from + "envFrom?-> default/ConfigMap/from-c",
		from + "env-> default/ConfigMap/key-c",
		from + "env?-> default/ConfigMap/key-c-opt",
		from + "volume?-> default/ConfigMap/vol-c",
		from + "volume-> default/PersistentVolumeClaim/data",
		from + "envFrom-> default/Secret/from-s",
		from + "envFrom?-> default/Secret/init-s",
		from + "env?-> default/Secret/key-s",
		from + "imagePullSecret-> default/Secret/pull",
		from + "volume?-> default/Secret/vol-s",
		from + "serviceAccount-> default/ServiceAccount/sa",
	}, edgeList(g))
}

// A reference found twice is one reason, optional only if both uses are.
func TestBuild_RepeatedReference(t *testing.T) {
	volume := func(optional string) string {
		return "{secret: {secretName: s, optional: " + optional + "}}"
	}
	tests := []struct {
		first, second, reason string
	}{
		{"false", "false", "volume"},
		{"true", "true", "volume?"},
		{"true", "false", "volume"},
		{"false", "true", "volume"},
	}
	for _, tt := range tests {
		t.Run(tt.first+" then "+tt.second, func(t *testing.T) {
			spec := "{volumes: [" + volume(tt.first) + ", " + volume(tt.second) + "]}"
			g := buildYAML(t, deployment("", spec), dependency.Options{})
			assert.Equal(t, []string{"default/Deployment/web -" + tt.reason + "-> default/Secret/s"}, edgeList(g))
		})
	}
}

// Two reasons for one pair are one edge with sorted reasons.
func TestBuild_ReasonsShareAnEdge(t *testing.T) {
	g := buildYAML(t, object("v1", "Pod", "p", "",
		"spec: {serviceAccountName: x}")+
		object("policy/v1", "PodDisruptionBudget", "b", "", "spec: {selector: {}}"), dependency.Options{})
	owned := buildYAML(t, "apiVersion: v1\nkind: Pod\nmetadata:\n  name: p\n"+
		"  ownerReferences: [{apiVersion: policy/v1, kind: PodDisruptionBudget, name: b}]\n---\n"+
		object("policy/v1", "PodDisruptionBudget", "b", "", "spec: {selector: {}}"), dependency.Options{})

	assert.Len(t, g.Edges, 2)
	if assert.Len(t, owned.Edges, 1) {
		assert.Equal(t, []dependency.Reason{{Name: "ownerRef"}, {Name: "pdbSelector"}}, owned.Edges[0].Reasons)
	}
}

func TestBuild_IncompleteOwnerReference(t *testing.T) {
	g := buildYAML(t, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: c\n"+
		"  ownerReferences: [{apiVersion: v1, kind: Pod}, {apiVersion: v1, name: p}]\n", dependency.Options{})

	assert.Empty(t, g.Edges)
}

// The reasons are found in the order volume, env, envFrom.
func TestBuild_ReasonsAreSorted(t *testing.T) {
	g := buildYAML(t, deployment("", `{
  volumes: [{secret: {secretName: s}}],
  containers: [{
    env: [{valueFrom: {secretKeyRef: {name: s}}}],
    envFrom: [{secretRef: {name: s}}]}]
}`), dependency.Options{})

	require.Len(t, g.Edges, 1)
	assert.Equal(t, []dependency.Reason{{Name: "env"}, {Name: "envFrom"}, {Name: "volume"}}, g.Edges[0].Reasons)
}

// Each row of the pod spec rules, numbered as in the reference rule table, with
// a near miss that must give no edge.
func TestRules_PodSpecRows(t *testing.T) {
	const from = "default/Deployment/web -"
	projected := func(source string) string { return "{volumes: [{projected: {sources: [" + source + "]}}]}" }
	ephemeral := func(spec string) string {
		return "{volumes: [{ephemeral: {volumeClaimTemplate: {spec: " + spec + "}}}]}"
	}
	tests := []struct {
		row, spec, want, miss string
	}{
		{"1 secret volume", "{volumes: [{secret: {secretName: x}}]}",
			"volume-> default/Secret/x", "{volumes: [{secret: {name: x}}]}"},
		{"2 configMap volume", "{volumes: [{configMap: {name: x}}]}",
			"volume-> default/ConfigMap/x", "{volumes: [{configMap: {configMapName: x}}]}"},
		{"3 claim volume", "{volumes: [{persistentVolumeClaim: {claimName: x}}]}",
			"volume-> default/PersistentVolumeClaim/x", "{volumes: [{persistentVolumeClaim: {name: x}}]}"},
		{"4 serviceAccountName", "{serviceAccountName: x}",
			"serviceAccount-> default/ServiceAccount/x", "{containers: [{serviceAccountName: x}]}"},
		{"5 imagePullSecrets", "{imagePullSecrets: [{name: x}]}",
			"imagePullSecret-> default/Secret/x", "{imagePullSecrets: [x]}"},
		{"6 secretKeyRef", "{containers: [{env: [{valueFrom: {secretKeyRef: {name: x}}}]}]}",
			"env-> default/Secret/x", "{containers: [{env: [{secretKeyRef: {name: x}}]}]}"},
		{"7 configMapKeyRef", "{containers: [{env: [{valueFrom: {configMapKeyRef: {name: x}}}]}]}",
			"env-> default/ConfigMap/x", "{containers: [{env: [{configMapKeyRef: {name: x}}]}]}"},
		{"8 envFrom secretRef", "{containers: [{envFrom: [{secretRef: {name: x}}]}]}",
			"envFrom-> default/Secret/x", "{envFrom: [{secretRef: {name: x}}]}"},
		{"9 envFrom configMapRef", "{containers: [{envFrom: [{configMapRef: {name: x}}]}]}",
			"envFrom-> default/ConfigMap/x", "{envFrom: [{configMapRef: {name: x}}]}"},
		{"10 projected secret", projected("{secret: {name: x}}"),
			"volume-> default/Secret/x", projected("{secret: {secretName: x}}")},
		{"11 projected configMap", projected("{configMap: {name: x}}"),
			"volume-> default/ConfigMap/x", "{volumes: [{projected: {configMap: {name: x}}}]}"},
		{"12 csi nodePublishSecretRef", "{volumes: [{csi: {driver: d, nodePublishSecretRef: {name: x}}}]}",
			"volume-> default/Secret/x", "{volumes: [{csi: {driver: d, volumeAttributes: {name: x}}}]}"},
		{"13 ephemeral storageClassName", ephemeral("{storageClassName: x}"),
			"storageClass-> StorageClass/x", ephemeral("{volumeName: x}")},
		{"14 priorityClassName", "{priorityClassName: x}",
			"priorityClass-> PriorityClass/x", "{containers: [{priorityClassName: x}]}"},
		{"15 runtimeClassName", "{runtimeClassName: x}",
			"runtimeClass-> RuntimeClass/x", "{overhead: {runtimeClassName: x}}"},
	}
	for _, tt := range tests {
		t.Run(tt.row, func(t *testing.T) {
			g := buildYAML(t, deployment("", tt.spec), dependency.Options{})
			assert.Equal(t, []string{from + tt.want}, edgeList(g))
			assert.Empty(t, buildYAML(t, deployment("", tt.miss), dependency.Options{}).Edges, "near miss")
		})
	}
}

// Only the fields that have "optional" next to the name can be optional.
func TestRules_Optional(t *testing.T) {
	const from = "default/Deployment/web -"
	projected := func(kind, optional string) string {
		return "{projected: {sources: [{" + kind + ": {name: x, optional: " + optional + "}}]}}"
	}
	const requiredEnv = "containers: [{env: [{valueFrom: {secretKeyRef: {name: x}}}]}]"
	tests := []struct {
		name, spec string
		want       []string
	}{
		{"optional projected secret", "{volumes: [" + projected("secret", "true") + "]}",
			[]string{from + "volume?-> default/Secret/x"}},
		{"optional projected configMap", "{volumes: [" + projected("configMap", "true") + "]}",
			[]string{from + "volume?-> default/ConfigMap/x"}},
		{"required projected secret", "{volumes: [" + projected("secret", "false") + "]}",
			[]string{from + "volume-> default/Secret/x"}},
		{"optional and required volume", "{volumes: [" + projected("secret", "true") +
			", {secret: {secretName: x}}]}", []string{from + "volume-> default/Secret/x"}},
		{"optional volume and required env", "{volumes: [" + projected("secret", "true") + "], " + requiredEnv + "}",
			[]string{from + "env-> default/Secret/x", from + "volume?-> default/Secret/x"}},
		{"csi has no optional", "{volumes: [{csi: {nodePublishSecretRef: {name: x, optional: true}}}]}",
			[]string{from + "volume-> default/Secret/x"}},
		{"priorityClassName ignores a neighbour", "{priorityClassName: x, optional: true}",
			[]string{from + "priorityClass-> PriorityClass/x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, deployment("", tt.spec), dependency.Options{})
			assert.Equal(t, tt.want, edgeList(g))
		})
	}
}

// The reference's ID has no namespace, and reaches a declared object whatever
// namespace it wrote. An object of another group is not the target.
func TestRules_ClusterScopedTargets(t *testing.T) {
	tests := []struct {
		apiVersion, kind, spec, reason string
	}{
		{"storage.k8s.io/v1", "StorageClass",
			"{volumes: [{ephemeral: {volumeClaimTemplate: {spec: {storageClassName: x}}}}]}", "storageClass"},
		{"scheduling.k8s.io/v1", "PriorityClass", "{priorityClassName: x}", "priorityClass"},
		{"node.k8s.io/v1", "RuntimeClass", "{runtimeClassName: x}", "runtimeClass"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			edge := []string{"prod/Deployment/web -" + tt.reason + "-> " + tt.kind + "/x"}

			g := buildYAML(t, deployment("prod", tt.spec)+
				object(tt.apiVersion, tt.kind, "x", "ignored"), dependency.Options{})
			assert.Equal(t, edge, edgeList(g))
			assert.Empty(t, nodeIDs(g, false))

			custom := buildYAML(t, deployment("prod", tt.spec)+
				object("example.com/v1", tt.kind, "x", "prod"), dependency.Options{})
			assert.Equal(t, edge, edgeList(custom))
			assert.Equal(t, []string{tt.kind + "/x"}, nodeIDs(custom, false))
		})
	}
}

// An empty string names nothing.
func TestRules_EmptyString(t *testing.T) {
	g := buildYAML(t, deployment("", `{
  priorityClassName: "",
  runtimeClassName: "",
  volumes: [
    {projected: {sources: [{secret: {name: ""}}, {configMap: {name: ""}}]}},
    {csi: {nodePublishSecretRef: {name: ""}}},
    {ephemeral: {volumeClaimTemplate: {spec: {storageClassName: ""}}}}]
}`), dependency.Options{})

	assert.Empty(t, g.Edges)
	assert.Equal(t, []string{"default/Deployment/web"}, nodeIDs(g, true))
	assert.Empty(t, nodeIDs(g, false))
}

// A token projection names no object.
func TestRules_ServiceAccountTokenProjection(t *testing.T) {
	g := buildYAML(t, deployment("", "{volumes: [{projected: {sources: "+
		"[{serviceAccountToken: {audience: vault, path: token}}]}}]}"), dependency.Options{})

	assert.Empty(t, g.Edges)
	assert.Empty(t, nodeIDs(g, false))
}

// These references have no namespace or kind field. Kubernetes ignores one that
// is written by mistake and looks in the same namespace.
func TestRules_StrayNamespaceAndKind(t *testing.T) {
	secrets := object("v1", "Secret", "x", "prod") + object("v1", "Secret", "x", "vault")
	tests := []struct {
		name, manifest, want string
	}{
		{"pod spec", deployment("prod", "{imagePullSecrets: [{name: x, namespace: vault, kind: Vault}]}"),
			"prod/Deployment/web -imagePullSecret-> prod/Secret/x"},
		{"ingress", object("networking.k8s.io/v1", "Ingress", "web", "prod",
			"spec: {tls: [{secretName: x, namespace: vault, kind: Vault}]}"),
			"prod/Ingress/web -tlsSecret-> prod/Secret/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest+secrets, dependency.Options{})
			assert.Equal(t, []string{tt.want}, edgeList(g))
			assert.Empty(t, nodeIDs(g, false))
		})
	}
}

func TestRules_PodSpecEveryFormat(t *testing.T) {
	g := buildYAML(t, deployment("", `{
  priorityClassName: high,
  runtimeClassName: sandbox,
  volumes: [
    {projected: {sources: [
      {secret: {name: projected-secret}},
      {configMap: {name: projected-config, optional: true}},
      {serviceAccountToken: {audience: token-audience, path: token-path}}]}},
    {csi: {driver: secrets.example.com, nodePublishSecretRef: {name: csi-secret}}},
    {ephemeral: {volumeClaimTemplate: {spec: {storageClassName: fast}}}}]
}`)+object("v1", "Secret", "projected-secret", "")+
		object("storage.k8s.io/v1", "StorageClass", "fast", ""), dependency.Options{})

	assertInEveryFormat(t, g, "Deployment/web", "Secret/projected-secret", "ConfigMap/projected-config",
		"Secret/csi-secret", "StorageClass/fast", "PriorityClass/high", "RuntimeClass/sandbox")
	assertInNoFormat(t, g, "token-audience", "token-path", "secrets.example.com")
}
