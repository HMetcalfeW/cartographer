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
