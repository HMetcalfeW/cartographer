package dependency_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// assertRow checks that manifest links only want, to a missing object, and to the
// declared one once target is in the input. miss must link nothing.
func assertRow(t *testing.T, manifest, want, target, missing, miss string) {
	t.Helper()
	without := buildYAML(t, manifest, dependency.Options{})
	assert.Equal(t, []string{want}, edgeList(without))
	assert.Equal(t, []string{missing}, nodeIDs(without, false))

	with := buildYAML(t, manifest+target, dependency.Options{})
	assert.Equal(t, []string{want}, edgeList(with))
	assert.Empty(t, nodeIDs(with, false), "the declared target")

	assert.Empty(t, buildYAML(t, miss, dependency.Options{}).Edges, "near miss")
}

func TestRuleRows_PodSpec(t *testing.T) {
	const from = "default/Deployment/web -"
	volume := func(source string) string { return deployment("", "{volumes: [{name: v, "+source+"}]}") }
	claims := func(claim string) string { return deployment("", "{resourceClaims: [{name: gpu, "+claim+"}]}") }
	secret := object("v1", "Secret", "x", "")
	class := object("storage.k8s.io/v1", "VolumeAttributesClass", "x", "")

	type row struct{ name, manifest, want, target, missing, miss string }
	tests := []row{
		{"azureFile", volume("azureFile: {secretName: x, shareName: s}"),
			from + "volume-> default/Secret/x", secret, "default/Secret/x",
			volume("azureFile: {secretRef: {name: x}}")},
		{"resourceClaimName", claims("resourceClaimName: x"),
			from + "resourceClaim-> default/ResourceClaim/x",
			object("resource.k8s.io/v1", "ResourceClaim", "x", ""), "default/ResourceClaim/x",
			deployment("", "{containers: [{resourceClaimName: x}]}")},
		{"resourceClaimTemplateName", claims("resourceClaimTemplateName: x"),
			from + "resourceClaimTemplate-> default/ResourceClaimTemplate/x",
			object("resource.k8s.io/v1", "ResourceClaimTemplate", "x", ""), "default/ResourceClaimTemplate/x",
			claims("source: {resourceClaimTemplateName: x}")},
		{"ephemeral volumeAttributesClassName",
			volume("ephemeral: {volumeClaimTemplate: {spec: {volumeAttributesClassName: x}}}"),
			from + "volumeAttributesClass-> VolumeAttributesClass/x", class, "VolumeAttributesClass/x",
			volume("ephemeral: {volumeClaimTemplate: {volumeAttributesClassName: x}}")},
	}
	for _, source := range []string{"iscsi", "cephfs", "rbd", "flexVolume", "cinder", "scaleIO", "storageos"} {
		tests = append(tests, row{source + " secretRef", volume(source + ": {secretRef: {name: x}}"),
			from + "volume-> default/Secret/x", secret, "default/Secret/x",
			volume(source + ": {secretName: x}")})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertRow(t, tt.manifest, tt.want, tt.target, tt.missing, tt.miss)
		})
	}
}

func TestRuleRows_AttributesClass(t *testing.T) {
	claim := func(spec string) string { return object("v1", "PersistentVolumeClaim", "c", "", "spec: "+spec) }
	set := func(spec string) string { return object("apps/v1", "StatefulSet", "s", "", "spec: "+spec) }
	class := object("storage.k8s.io/v1", "VolumeAttributesClass", "x", "")

	tests := []struct{ name, manifest, want, miss string }{
		{"claim", claim("{volumeAttributesClassName: x}"),
			"default/PersistentVolumeClaim/c -volumeAttributesClass-> VolumeAttributesClass/x",
			claim("{selector: {volumeAttributesClassName: x}}")},
		{"claim template", set("{volumeClaimTemplates: [{spec: {volumeAttributesClassName: x}}]}"),
			"default/StatefulSet/s -volumeAttributesClass-> VolumeAttributesClass/x",
			set("{volumeClaimTemplates: [{volumeAttributesClassName: x}]}")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertRow(t, tt.manifest, tt.want, class, "VolumeAttributesClass/x", tt.miss)
		})
	}
}

// Kubernetes copies the old spec.serviceAccount from and to serviceAccountName,
// which wins where both are written.
func TestRuleRows_ServiceAccount(t *testing.T) {
	const from = "default/Deployment/web -serviceAccount-> default/ServiceAccount/"
	tests := []struct {
		name, spec string
		want       []string
	}{
		{"the old field alone", "{serviceAccount: old}", []string{from + "old"}},
		{"beside an empty name", `{serviceAccountName: "", serviceAccount: old}`, []string{from + "old"}},
		{"beside the same name", "{serviceAccountName: a, serviceAccount: a}", []string{from + "a"}},
		{"beside another name", "{serviceAccountName: a, serviceAccount: old}", []string{from + "a"}},
		{"empty", `{serviceAccount: ""}`, nil},
		{"not a string", "{serviceAccount: 7}", nil},
		{"not in the pod spec", "{containers: [{serviceAccount: old}]}", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, deployment("", tt.spec), dependency.Options{})
			assert.Equal(t, tt.want, edgeList(g))
			for _, e := range g.Edges {
				assert.Len(t, e.Reasons, 1)
			}
		})
	}
}

// A patch is another declaration of the object, and its serviceAccountName wins
// over the old field of the base.
func TestRuleRows_ServiceAccountOfAPatchedObject(t *testing.T) {
	const from = "default/Deployment/web -serviceAccount-> default/ServiceAccount/"
	web := func(spec string) string { return deployment("", spec) + "---\n" }
	other := object("apps/v1", "Deployment", "other", "",
		"spec: {template: {spec: {serviceAccountName: new}}}") + "---\n"
	ofOther := "default/Deployment/other -serviceAccount-> default/ServiceAccount/new"

	tests := []struct {
		name, manifest string
		want           []string
	}{
		{"the patch after the base", web("{serviceAccount: old}") + web("{serviceAccountName: new}"),
			[]string{from + "new"}},
		{"the patch before the base", web("{serviceAccountName: new}") + web("{serviceAccount: old}"),
			[]string{from + "new"}},
		{"a patch with an empty name", web("{serviceAccount: old}") + web(`{serviceAccountName: ""}`),
			[]string{from + "old"}},
		{"a patch without the field", web("{serviceAccount: old}") + web("{priorityClassName: \"\"}"),
			[]string{from + "old"}},
		{"the name of another object", web("{serviceAccount: old}") + other,
			[]string{ofOther, from + "old"}},
		{"the name of this name in another namespace", web("{serviceAccount: old}") +
			object("apps/v1", "Deployment", "web", "shop", "spec: {template: {spec: {serviceAccountName: new}}}"),
			[]string{from + "old", "shop/Deployment/web -serviceAccount-> shop/ServiceAccount/new"}},
		{"the old field twice", web("{serviceAccount: a}") + web("{serviceAccount: b}"),
			[]string{from + "a", from + "b"}},
		{"a patch after two bases", web("{serviceAccount: a}") + web("{serviceAccount: b}") +
			web("{serviceAccountName: new}"), []string{from + "new"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.ElementsMatch(t, tt.want, edgeList(buildYAML(t, tt.manifest, dependency.Options{})))
		})
	}
}

// Kubernetes needs the StorageClass object only to provision a volume.
func TestRuleRows_OptionalStorageClass(t *testing.T) {
	claim := func(spec string) string { return object("v1", "PersistentVolumeClaim", "c", "", "spec: "+spec) }
	volume := func(spec string) string { return object("v1", "PersistentVolume", "v", "", "spec: "+spec) }
	set := func(spec string) string {
		return object("apps/v1", "StatefulSet", "s", "", "spec: {volumeClaimTemplates: [{spec: "+spec+"}]}")
	}
	ephemeral := deployment("", "{volumes: [{ephemeral: {volumeClaimTemplate: {spec: {storageClassName: x}}}}]}")
	const (
		ofClaim  = "default/PersistentVolumeClaim/c -storageClass"
		ofSet    = "default/StatefulSet/s -storageClass"
		ofVolume = "PersistentVolume/v -storageClass"
		ofPod    = "default/Deployment/web -storageClass"
		optional = "?-> StorageClass/x"
		required = "-> StorageClass/x"
	)
	static := volume("{storageClassName: x}")

	tests := []struct {
		name, manifest string
		want           []string
	}{
		{"a volume", static, []string{ofVolume + optional}},
		{"a bound claim", claim("{storageClassName: x, volumeName: v}"), []string{ofClaim + optional}},
		{"a claim of the volume's class", claim("{storageClassName: x}") + static,
			[]string{ofVolume + optional, ofClaim + optional}},
		{"a claim template of the volume's class", set("{storageClassName: x}") + static,
			[]string{ofVolume + optional, ofSet + optional}},
		{"an ephemeral claim of the volume's class", ephemeral + static,
			[]string{ofVolume + optional, ofPod + optional}},
		{"a claim that nothing explains", claim("{storageClassName: x}"), []string{ofClaim + required}},
		{"an empty volumeName", claim(`{storageClassName: x, volumeName: ""}`), []string{ofClaim + required}},
		{"a volumeName that a patch adds", claim("{storageClassName: x}") + "---\n" + claim("{volumeName: v}"),
			[]string{ofClaim + optional}},
		{"a volumeName of the base of a patch", claim("{volumeName: v}") + "---\n" + claim("{storageClassName: x}"),
			[]string{ofClaim + optional}},
		{"a patch with an empty volumeName", claim("{storageClassName: x}") + "---\n" + claim(`{volumeName: ""}`),
			[]string{ofClaim + required}},
		{"the volumeName of another claim", claim("{storageClassName: x}") + "---\n" +
			object("v1", "PersistentVolumeClaim", "d", "", "spec: {volumeName: v}"),
			[]string{ofClaim + required}},
		{"a volumeName that a second patch adds", claim("{storageClassName: x}") + "---\n" +
			claim("{storageClassName: x}") + "---\n" + claim("{volumeName: v}"), []string{ofClaim + optional}},
		{"the volumeName of this name in another namespace", claim("{storageClassName: x}") + "---\n" +
			object("v1", "PersistentVolumeClaim", "c", "shop", "spec: {volumeName: v}"),
			[]string{ofClaim + required}},
		{"a claim template that nothing explains", set("{storageClassName: x}"), []string{ofSet + required}},
		{"a volume of another class", claim("{storageClassName: x}") + volume("{storageClassName: other}"),
			[]string{"PersistentVolume/v -storageClass?-> StorageClass/other", ofClaim + required}},
		{"a custom PersistentVolume", claim("{storageClassName: x}") +
			object("example.com/v1", "PersistentVolume", "v", "", "spec: {storageClassName: x}"),
			[]string{ofClaim + required}},
		{"a required and an explained template",
			object("apps/v1", "StatefulSet", "s", "", "spec: {volumeClaimTemplates: ["+
				"{spec: {storageClassName: x, volumeName: v}}, {spec: {storageClassName: x}}]}"),
			[]string{ofSet + required}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{})
			got := slices.DeleteFunc(edgeList(g), func(edge string) bool {
				return !strings.Contains(edge, " -storageClass")
			})
			assert.ElementsMatch(t, tt.want, got)
		})
	}
}

// A declared volume explains the class of a claim, not one that a rule of a
// refs file reads.
func TestRuleRows_StorageClassOfARefsFile(t *testing.T) {
	config := entry("kind: StorageClass, group: storage.k8s.io", "kind: Widget, path: spec/storageClassName")
	volume := "---\n" + object("v1", "PersistentVolume", "v", "", "spec: {storageClassName: x}")
	const (
		ofVolume = "PersistentVolume/v -storageClass?-> StorageClass/x"
		ofWidget = "shop/Widget.example.com/w -storageClassName"
	)

	t.Run("required beside a volume of the class", func(t *testing.T) {
		assert.ElementsMatch(t, []string{ofVolume, ofWidget + "-> StorageClass/x"},
			refsEdges(t, widget("{storageClassName: x}")+volume, config))
	})

	t.Run("required beside a volumeName", func(t *testing.T) {
		assert.Equal(t, []string{ofWidget + "-> StorageClass/x"},
			refsEdges(t, widget("{storageClassName: x, volumeName: v}"), config))
	})

	t.Run("optional when the field says so", func(t *testing.T) {
		assert.Equal(t, []string{ofWidget + "?-> StorageClass/x"},
			refsEdges(t, widget("{storageClassName: x, optional: true}"), config))
	})
}

func TestRuleRows_Mirror(t *testing.T) {
	const mirror = "filters: [{type: RequestMirror, requestMirror: {backendRef: {name: x, port: 80}}}]"
	service := object("v1", "Service", "x", "")
	for _, kind := range []string{"HTTPRoute", "GRPCRoute"} {
		route := func(spec string) string { return gatewayObject(kind, "r", "", spec) }
		from := "default/" + kind + "/r -backendRef-> "
		for name, spec := range map[string]string{
			"on a rule":       "{rules: [{" + mirror + "}]}",
			"on a backendRef": "{rules: [{backendRefs: [{" + mirror + "}]}]}",
		} {
			t.Run(kind+" "+name, func(t *testing.T) {
				assertRow(t, route(spec), from+"default/Service/x", service, "default/Service/x",
					route("{rules: [{filters: [{requestMirror: {name: x}}]}]}"))
			})
		}
		t.Run(kind+" in another namespace", func(t *testing.T) {
			g := buildYAML(t, route("{rules: [{filters: [{requestMirror: {backendRef: {name: x, namespace: ops}}}]}]}"),
				dependency.Options{})
			assert.Equal(t, []string{from + "ops/Service/x"}, edgeList(g))
		})
	}
	// These routes have no filters.
	for _, kind := range []string{"TLSRoute", "TCPRoute", "UDPRoute"} {
		t.Run(kind, func(t *testing.T) {
			g := buildYAML(t, gatewayObject(kind, "r", "", "{rules: [{"+mirror+"}]}"), dependency.Options{})
			assert.Empty(t, g.Edges)
		})
	}
}

func TestRuleRows_EveryFormat(t *testing.T) {
	g := buildYAML(t, deployment("", `{
  serviceAccount: old-account,
  resourceClaims: [{resourceClaimName: claim-a}, {resourceClaimTemplateName: template-b}],
  volumes: [
    {azureFile: {secretName: azure-key}},
    {rbd: {secretRef: {name: rbd-key}}},
    {ephemeral: {volumeClaimTemplate: {spec: {volumeAttributesClassName: gold}}}}]
}`)+gatewayObject("HTTPRoute", "r", "",
		"{rules: [{filters: [{requestMirror: {backendRef: {name: mirror-svc}}}]}]}"),
		dependency.Options{})

	assertInEveryFormat(t, g, "ServiceAccount/old-account", "ResourceClaim/claim-a",
		"ResourceClaimTemplate/template-b", "Secret/azure-key", "Secret/rbd-key",
		"VolumeAttributesClass/gold", "Service/mirror-svc")
}
