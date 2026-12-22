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

// Rows 16 to 25a of the reference rule table. Each has a near miss that must
// give no edge.
func TestRules_ObjectRows(t *testing.T) {
	const (
		sts   = "default/StatefulSet/s -"
		claim = "default/PersistentVolumeClaim/c -"
		pv    = "PersistentVolume/v -"
		sa    = "default/ServiceAccount/a -"
	)
	statefulSet := func(spec string) string { return object("apps/v1", "StatefulSet", "s", "", "spec: "+spec) }
	pvc := func(spec string) string { return object("v1", "PersistentVolumeClaim", "c", "", "spec: "+spec) }
	volume := func(spec string) string { return object("v1", "PersistentVolume", "v", "", "spec: "+spec) }
	csi := func(field string) string { return volume("{csi: {" + field + ": {name: x, namespace: vault}}}") }
	account := func(body string) string { return object("v1", "ServiceAccount", "a", "", body) }

	type row struct{ name, manifest, want, miss string }
	tests := []row{
		{"16 serviceName", statefulSet("{serviceName: x}"),
			sts + "serviceName-> default/Service/x", statefulSet("{service: x}")},
		{"17 claim template storageClassName",
			statefulSet("{volumeClaimTemplates: [{spec: {storageClassName: x}}]}"),
			sts + "storageClass-> StorageClass/x", statefulSet("{volumeClaimTemplates: [{storageClassName: x}]}")},
		{"18 claim volumeName", pvc("{volumeName: x}"),
			claim + "volumeName-> PersistentVolume/x", pvc("{volume: x}")},
		{"19 claim storageClassName", pvc("{storageClassName: x}"),
			claim + "storageClass-> StorageClass/x", pvc("{selector: {storageClassName: x}}")},
		{"20 volume storageClassName", volume("{storageClassName: x}"),
			pv + "storageClass-> StorageClass/x", volume("{csi: {storageClassName: x}}")},
		{"21 claimRef", volume("{claimRef: {name: x, namespace: shop}}"),
			pv + "claimRef-> shop/PersistentVolumeClaim/x", volume("{claimRef: {claimName: x, namespace: shop}}")},
		{"23 ServiceAccount imagePullSecrets", account("imagePullSecrets: [{name: x}]"),
			sa + "imagePullSecret-> default/Secret/x", account("spec: {imagePullSecrets: [{name: x}]}")},
		{"24 ServiceAccount secrets", account("secrets: [{name: x}]"),
			sa + "secret-> default/Secret/x", account("secrets: [x]")},
		{"25 dataSource", pvc("{dataSource: {kind: PersistentVolumeClaim, name: x}}"),
			claim + "dataSource-> default/PersistentVolumeClaim/x", pvc("{dataSource: {name: x}}")},
		{"25a dataSourceRef", pvc("{dataSourceRef: {kind: PersistentVolumeClaim, name: x, namespace: golden}}"),
			claim + "dataSource-> golden/PersistentVolumeClaim/x", pvc("{dataSourceRef: {name: x, namespace: golden}}")},
	}
	for _, field := range []string{
		"nodePublishSecretRef", "nodeStageSecretRef", "controllerPublishSecretRef",
		"controllerExpandSecretRef", "nodeExpandSecretRef",
	} {
		tests = append(tests, row{"22 csi " + field, csi(field), pv + "csiSecret-> vault/Secret/x",
			volume("{" + field + ": {name: x, namespace: vault}}")})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{})
			assert.Equal(t, []string{tt.want}, edgeList(g))
			assert.Empty(t, buildYAML(t, tt.miss, dependency.Options{}).Edges, "near miss")
		})
	}
}

// An object with every field of rows 16 to 25a, under an API group that is not
// the row's.
func TestRules_OtherGroup(t *testing.T) {
	const spec = `spec: {serviceName: x, volumeName: x, storageClassName: x,
  volumeClaimTemplates: [{spec: {storageClassName: x}}],
  claimRef: {name: x}, csi: {nodeStageSecretRef: {name: x}},
  dataSource: {kind: PersistentVolumeClaim, name: x},
  dataSourceRef: {kind: PersistentVolumeClaim, name: x}}`
	const body = spec + "\nsecrets: [{name: x}]\nimagePullSecrets: [{name: x}]"
	tests := []struct{ apiVersion, kind string }{
		{"apps.kruise.io/v1beta1", "StatefulSet"},
		{"v1", "StatefulSet"},
		{"example.com/v1", "PersistentVolumeClaim"},
		{"example.com/v1", "PersistentVolume"},
		{"example.com/v1", "ServiceAccount"},
		{"apps/v1", "PersistentVolume"},
	}
	for _, tt := range tests {
		t.Run(tt.apiVersion+" "+tt.kind, func(t *testing.T) {
			g := buildYAML(t, object(tt.apiVersion, tt.kind, "o", "", body), dependency.Options{})
			assert.Empty(t, g.Edges)
			assert.Empty(t, nodeIDs(g, false))
		})
	}
}

// Another group's StatefulSet keeps the pod spec edges it had.
func TestRules_OtherGroupKeepsPodSpec(t *testing.T) {
	g := buildYAML(t, object("apps.kruise.io/v1beta1", "StatefulSet", "s", "",
		"spec: {serviceName: x, template: {spec: {serviceAccountName: a}}}"), dependency.Options{})

	assert.Equal(t, []string{"default/StatefulSet.apps.kruise.io/s -serviceAccount-> default/ServiceAccount/a"},
		edgeList(g))
}

// A data source is a claim only when its kind and apiGroup say so.
func TestRules_DataSourceType(t *testing.T) {
	tests := []struct {
		name, reference string
		want            bool
	}{
		{"no apiGroup", "{kind: PersistentVolumeClaim, name: x}", true},
		{"empty apiGroup", `{apiGroup: "", kind: PersistentVolumeClaim, name: x}`, true},
		{"null apiGroup", "{apiGroup: null, kind: PersistentVolumeClaim, name: x}", true},
		{"wrong apiGroup", "{apiGroup: example.com, kind: PersistentVolumeClaim, name: x}", false},
		{"snapshot", "{apiGroup: snapshot.storage.k8s.io, kind: VolumeSnapshot, name: x}", false},
		{"snapshot without apiGroup", "{kind: VolumeSnapshot, name: x}", false},
		{"no kind", "{name: x}", false},
		{"no name", "{kind: PersistentVolumeClaim}", false},
	}
	for _, field := range []string{"dataSource", "dataSourceRef"} {
		for _, tt := range tests {
			t.Run(field+" "+tt.name, func(t *testing.T) {
				g := buildYAML(t, object("v1", "PersistentVolumeClaim", "c", "",
					"spec: {"+field+": "+tt.reference+"}"), dependency.Options{})
				var want []string
				if tt.want {
					want = []string{"default/PersistentVolumeClaim/c -dataSource-> default/PersistentVolumeClaim/x"}
				}
				assert.Equal(t, want, edgeList(g))
				if !tt.want {
					assert.Empty(t, nodeIDs(g, false))
				}
			})
		}
	}
}

// The API server copies dataSource to dataSourceRef.
func TestRules_DataSourceBothFields(t *testing.T) {
	const source = "{kind: PersistentVolumeClaim, name: x}"
	g := buildYAML(t, object("v1", "PersistentVolumeClaim", "c", "",
		"spec: {dataSource: "+source+", dataSourceRef: "+source+"}"), dependency.Options{})

	require.Len(t, g.Edges, 1)
	assert.Equal(t, []dependency.Reason{{Name: "dataSource"}}, g.Edges[0].Reasons)
}

// A reference found twice is drawn once.
func TestRules_Duplicates(t *testing.T) {
	g := buildYAML(t, object("v1", "ServiceAccount", "a", "",
		"secrets: [{name: x}, {name: x}]\nimagePullSecrets: [{name: x}, {name: x}]")+
		object("v1", "PersistentVolume", "v", "",
			"spec: {csi: {nodePublishSecretRef: {name: z, namespace: vault}, "+
				"nodeStageSecretRef: {name: z, namespace: vault}}}")+
		object("apps/v1", "StatefulSet", "s", "",
			"spec: {volumeClaimTemplates: [{spec: {storageClassName: f}}, {spec: {storageClassName: f}}]}"),
		dependency.Options{})

	assert.Equal(t, []string{
		"PersistentVolume/v -csiSecret-> vault/Secret/z",
		"default/ServiceAccount/a -imagePullSecret-> default/Secret/x",
		"default/ServiceAccount/a -secret-> default/Secret/x",
		"default/StatefulSet/s -storageClass-> StorageClass/f",
	}, edgeList(g))
	assert.Len(t, g.Edges, 3)
}

// Only the rows with a namespace next to the name follow one.
func TestRules_StrayNamespaceOnObjectRows(t *testing.T) {
	const claim = "{kind: PersistentVolumeClaim, name: x, namespace: vault}"
	tests := []struct {
		name, manifest, want string
	}{
		{"ServiceAccount secrets", object("v1", "ServiceAccount", "a", "prod",
			"secrets: [{name: x, namespace: vault, kind: Vault}]"),
			"prod/ServiceAccount/a -secret-> prod/Secret/x"},
		{"ServiceAccount imagePullSecrets", object("v1", "ServiceAccount", "a", "prod",
			"imagePullSecrets: [{name: x, namespace: vault}]"),
			"prod/ServiceAccount/a -imagePullSecret-> prod/Secret/x"},
		{"dataSource", object("v1", "PersistentVolumeClaim", "c", "prod", "spec: {dataSource: "+claim+"}"),
			"prod/PersistentVolumeClaim/c -dataSource-> prod/PersistentVolumeClaim/x"},
		{"dataSourceRef follows it", object("v1", "PersistentVolumeClaim", "c", "prod", "spec: {dataSourceRef: "+claim+"}"),
			"prod/PersistentVolumeClaim/c -dataSource-> vault/PersistentVolumeClaim/x"},
		{"dataSourceRef without one", object("v1", "PersistentVolumeClaim", "c", "prod",
			"spec: {dataSourceRef: {kind: PersistentVolumeClaim, name: x}}"),
			"prod/PersistentVolumeClaim/c -dataSource-> prod/PersistentVolumeClaim/x"},
		{"serviceName", object("apps/v1", "StatefulSet", "s", "prod", "spec: {serviceName: x, namespace: vault}"),
			"prod/StatefulSet/s -serviceName-> prod/Service/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{})
			assert.Equal(t, []string{tt.want}, edgeList(g))
		})
	}
}

// None of these fields has an "optional" next to the name in the API.
func TestRules_StrayOptionalOnObjectRows(t *testing.T) {
	g := buildYAML(t, object("apps/v1", "StatefulSet", "s", "",
		"spec: {optional: true, serviceName: x, volumeClaimTemplates: [{spec: {optional: true, storageClassName: s1}}]}")+
		object("v1", "PersistentVolumeClaim", "c", "",
			"spec: {optional: true, volumeName: x, storageClassName: s2, "+
				"dataSource: {optional: true, kind: PersistentVolumeClaim, name: d1}, "+
				"dataSourceRef: {optional: true, kind: PersistentVolumeClaim, name: d2}}")+
		object("v1", "PersistentVolume", "v", "",
			"spec: {optional: true, storageClassName: s3, claimRef: {optional: true, name: x, namespace: shop}, "+
				"csi: {nodeStageSecretRef: {optional: true, name: x, namespace: shop}}}")+
		object("v1", "ServiceAccount", "a", "",
			"secrets: [{optional: true, name: x}]\nimagePullSecrets: [{optional: true, name: pull}]"),
		dependency.Options{})

	assert.Equal(t, []string{
		"PersistentVolume/v -storageClass-> StorageClass/s3",
		"PersistentVolume/v -claimRef-> shop/PersistentVolumeClaim/x",
		"PersistentVolume/v -csiSecret-> shop/Secret/x",
		"default/PersistentVolumeClaim/c -volumeName-> PersistentVolume/x",
		"default/PersistentVolumeClaim/c -storageClass-> StorageClass/s2",
		"default/PersistentVolumeClaim/c -dataSource-> default/PersistentVolumeClaim/d1",
		"default/PersistentVolumeClaim/c -dataSource-> default/PersistentVolumeClaim/d2",
		"default/ServiceAccount/a -imagePullSecret-> default/Secret/pull",
		"default/ServiceAccount/a -secret-> default/Secret/x",
		"default/StatefulSet/s -storageClass-> StorageClass/s1",
		"default/StatefulSet/s -serviceName-> default/Service/x",
	}, edgeList(g))
}

// A claimRef or CSI reference without a namespace, on a cluster-scoped source,
// resolves as any reference without a written namespace does.
func TestRules_ClaimRefNamespace(t *testing.T) {
	volume := func(claimRef string) string {
		return object("v1", "PersistentVolume", "v", "", "spec: {claimRef: "+claimRef+"}")
	}
	claim := func(namespace string) string { return object("v1", "PersistentVolumeClaim", "c", namespace) }
	tests := []struct {
		name, manifest, want string
	}{
		{"another namespace is not the written one", volume("{name: c, namespace: other}") + claim("default"),
			"other/PersistentVolumeClaim/c"},
		{"a claim that wrote none", volume("{name: c, namespace: other}") + claim(""),
			"default/PersistentVolumeClaim/c"},
		{"no namespace, one declared claim", volume("{name: c}") + claim("prod"),
			"prod/PersistentVolumeClaim/c"},
		{"no namespace, two declared claims", volume("{name: c}") + claim("prod") + claim("test"),
			"default/PersistentVolumeClaim/c"},
		{"empty namespace", volume(`{name: c, namespace: ""}`) + claim("prod"),
			"prod/PersistentVolumeClaim/c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{})
			assert.Equal(t, []string{"PersistentVolume/v -claimRef-> " + tt.want}, edgeList(g))
		})
	}
}

// An empty string names nothing.
func TestRules_ObjectRowsEmptyString(t *testing.T) {
	g := buildYAML(t, object("apps/v1", "StatefulSet", "s", "",
		`spec: {serviceName: "", volumeClaimTemplates: [{spec: {storageClassName: ""}}]}`)+
		object("v1", "PersistentVolumeClaim", "c", "",
			`spec: {volumeName: "", storageClassName: "", dataSource: {kind: PersistentVolumeClaim, name: ""}}`)+
		object("v1", "PersistentVolume", "v", "",
			`spec: {storageClassName: "", claimRef: {name: ""}, csi: {nodeStageSecretRef: {name: ""}}}`)+
		object("v1", "ServiceAccount", "a", "", `secrets: [{name: ""}]`+"\n"+`imagePullSecrets: [{name: ""}]`),
		dependency.Options{})

	assert.Empty(t, g.Edges)
	assert.Empty(t, nodeIDs(g, false))
}

// chainYAML is a bound StatefulSet volume: template, claim, volume and class.
func chainYAML() string {
	return object("apps/v1", "StatefulSet", "db", "shop", `spec: {serviceName: db-headless,
  volumeClaimTemplates: [{metadata: {name: data}, spec: {storageClassName: fast}}],
  template: {spec: {volumes: [{name: data, persistentVolumeClaim: {claimName: data-db-0}}]}}}`) +
		object("v1", "Service", "db-headless", "shop", "spec: {clusterIP: None}") +
		object("v1", "PersistentVolumeClaim", "data-db-0", "shop",
			"spec: {volumeName: vol-0001, storageClassName: fast}") +
		object("v1", "PersistentVolume", "vol-0001", "", `spec: {storageClassName: fast,
  claimRef: {namespace: shop, name: data-db-0},
  csi: {driver: disk.example.com, volumeHandle: h, nodeStageSecretRef: {namespace: storage, name: stage-key}}}`) +
		object("storage.k8s.io/v1", "StorageClass", "fast", "")
}

func TestRules_StorageChainEveryFormat(t *testing.T) {
	g := buildYAML(t, chainYAML(), dependency.Options{})

	assert.Equal(t, []string{
		"PersistentVolume/vol-0001 -storageClass-> StorageClass/fast",
		"PersistentVolume/vol-0001 -claimRef-> shop/PersistentVolumeClaim/data-db-0",
		"PersistentVolume/vol-0001 -csiSecret-> storage/Secret/stage-key",
		"shop/PersistentVolumeClaim/data-db-0 -volumeName-> PersistentVolume/vol-0001",
		"shop/PersistentVolumeClaim/data-db-0 -storageClass-> StorageClass/fast",
		"shop/StatefulSet/db -storageClass-> StorageClass/fast",
		"shop/StatefulSet/db -volume-> shop/PersistentVolumeClaim/data-db-0",
		"shop/StatefulSet/db -serviceName-> shop/Service/db-headless",
	}, edgeList(g))
	assertInEveryFormat(t, g, "StatefulSet/db", "Service/db-headless", "PersistentVolumeClaim/data-db-0",
		"PersistentVolume/vol-0001", "StorageClass/fast", "Secret/stage-key")
}

func TestRules_ExcludePersistentVolume(t *testing.T) {
	g := buildYAML(t, chainYAML(), dependency.Options{ExcludeKinds: []string{"PersistentVolume"}})

	assertInEveryFormat(t, g, "PersistentVolumeClaim/data-db-0", "StorageClass/fast")
	assertInNoFormat(t, g, "vol-0001", "stage-key")
}
