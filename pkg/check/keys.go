package check

import (
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	reasonEnv       = "env"
	reasonVolume    = "volume"
	tokenSecretType = "kubernetes.io/service-account-token"
)

var (
	configMapKind = schema.GroupKind{Kind: "ConfigMap"}
	secretKind    = schema.GroupKind{Kind: "Secret"}

	// keyFields holds where each kind that pods read keys from has them. Only
	// the names are read, never what they hold.
	keyFields = map[schema.GroupKind][]string{
		configMapKind: {"data", "binaryData"},
		secretKind:    {"data", "stringData"},
	}

	// tokenKeys are what the cluster writes into a service account token Secret.
	tokenKeys = []string{"token", "ca.crt", "namespace"}
)

// keyRead is one key that a pod spec reads from the ConfigMap or Secret name.
type keyRead struct {
	kind              schema.GroupKind
	name, key, reason string
}

// keyVolume is a ConfigMap or Secret that a volume shows as files.
type keyVolume struct {
	kind     schema.GroupKind
	name     string
	optional bool
	items    []map[string]any
}

// missingKeys returns the keys that are read from a declared ConfigMap or
// Secret which does not have them.
func (c *checker) missingKeys(g *dependency.Graph) []partCandidate {
	var found []partCandidate
	for _, n := range g.Nodes {
		for _, obj := range g.Objects(n.Ref) {
			for _, r := range requiredKeys(obj, c.cleanPath) {
				for _, to := range c.targets[targetLink{r.kind, namedLink{n.Ref, r.reason, r.name}}] {
					// A pod reads from its own namespace only, but the graph may
					// guess that a name is meant in another.
					if to.Namespace != n.Namespace || !c.declared[to] {
						continue
					}
					missing, assumed := lacksKey(to, g.Objects(to), r.key, c.matches)
					if !missing {
						continue
					}
					f := Finding{From: n.ID(), To: to.ID(), Reason: r.reason, Key: r.key}
					found = append(found, partCandidate{from: n.Ref, to: to, finding: f, assumed: assumed})
				}
			}
		}
	}
	return found
}

// lacksKey reports whether key is missing from objs, the declarations of to,
// and if so whether something else is assumed to fill it in. matches says
// whether a declared key may be key.
func lacksKey(
	to dependency.Ref, objs []*unstructured.Unstructured, key string, matches func(declared, asked string) bool,
) (missing, assumed bool) {
	empty, token := true, false
	for _, obj := range objs {
		token = token || to.GroupKind == secretKind && obj.Object["type"] == tokenSecretType
		for _, field := range keyFields[to.GroupKind] {
			if obj.Object[field] == nil {
				continue
			}
			keys, ok := obj.Object[field].(map[string]any)
			// Which keys it has cannot be told.
			if !ok {
				return false, false
			}
			has := func(declared string) bool { return matches(declared, key) }
			if slices.ContainsFunc(slices.Collect(maps.Keys(keys)), has) {
				return false, false
			}
			empty = empty && len(keys) == 0
		}
	}
	// An object without any key is a placeholder that something fills later.
	return true, empty || token && slices.Contains(tokenKeys, key)
}

// requiredKeys returns the keys that the pod spec of obj reads and is not
// allowed to do without. clean is how a subPath is cleaned.
func requiredKeys(obj *unstructured.Unstructured, clean func(string) string) []keyRead {
	fields := podSpec(obj)
	volumes := mappings(fields["volumes"])

	reads := slices.Concat(envKeys(fields), itemKeys(volumes), subPathKeys(fields, volumes, clean))
	return slices.DeleteFunc(reads, func(r keyRead) bool { return r.key == "" })
}

func envKeys(spec map[string]any) []keyRead {
	var reads []keyRead
	for _, container := range containersOf(spec, "containers", "initContainers", "ephemeralContainers") {
		for _, env := range mappings(container["env"]) {
			from, _ := env["valueFrom"].(map[string]any)
			reads = append(reads,
				envKey(from["configMapKeyRef"], configMapKind),
				envKey(from["secretKeyRef"], secretKind))
		}
	}
	return reads
}

// envKey reads a key reference. It is empty for an optional one.
func envKey(v any, kind schema.GroupKind) keyRead {
	ref, _ := v.(map[string]any)
	if ref["optional"] == true {
		return keyRead{}
	}
	name, _ := ref["name"].(string)
	key, _ := ref["key"].(string)
	return keyRead{kind: kind, name: name, key: key, reason: reasonEnv}
}

// itemKeys returns the keys that the "items" of volumes list.
func itemKeys(volumes []map[string]any) []keyRead {
	var reads []keyRead
	for _, volume := range volumes {
		shown := keyVolumes(volume, "secretName")
		projected, _ := volume["projected"].(map[string]any)
		for _, source := range mappings(projected["sources"]) {
			shown = append(shown, keyVolumes(source, "name")...)
		}
		for _, v := range shown {
			if v.optional {
				continue
			}
			for _, item := range v.items {
				key, _ := item["key"].(string)
				reads = append(reads, keyRead{kind: v.kind, name: v.name, key: key, reason: reasonVolume})
			}
		}
	}
	return reads
}

// keyVolumes returns the ConfigMap and Secret of holder, a volume or a source
// of a projected one. The two name a Secret in different fields.
func keyVolumes(holder map[string]any, secretName string) []keyVolume {
	var found []keyVolume
	add := func(field, nameField string, kind schema.GroupKind) {
		source, ok := holder[field].(map[string]any)
		if !ok {
			return
		}
		name, _ := source[nameField].(string)
		found = append(found, keyVolume{kind, name, source["optional"] == true, mappings(source["items"])})
	}
	add("configMap", "name", configMapKind)
	add("secret", secretName, secretKind)
	return found
}

// subPathKeys returns the keys that a mount takes by subPath from a volume that
// shows every key under its own name.
func subPathKeys(spec map[string]any, volumes []map[string]any, clean func(string) string) []keyRead {
	whole := make(map[string]keyVolume)
	for _, volume := range volumes {
		name, _ := volume["name"].(string)
		for _, v := range keyVolumes(volume, "secretName") {
			if !v.optional && len(v.items) == 0 {
				whole[name] = v
			}
		}
	}

	var reads []keyRead
	for _, container := range containersOf(spec, "containers", "initContainers") {
		for _, mount := range mappings(container["volumeMounts"]) {
			name, _ := mount["name"].(string)
			v, ok := whole[name]
			expr, _ := mount["subPathExpr"].(string)
			subPath, _ := mount["subPath"].(string)
			// Clean makes "." of an absent one. No key starts with "..": such a
			// path goes through the kubelet's own links.
			if key := clean(subPath); ok && expr == "" && key != "." && !strings.HasPrefix(key, "..") {
				reads = append(reads, keyRead{kind: v.kind, name: v.name, key: key, reason: reasonVolume})
			}
		}
	}
	return reads
}

// podSpec returns the pod spec of obj, and nil if it has none that is a
// mapping. Build has already warned about one that cannot be reached.
func podSpec(obj *unstructured.Unstructured) map[string]any {
	spec, _ := dependency.PodSpec(obj)
	fields, _ := spec.(map[string]any)
	return fields
}

// containersOf returns the containers that spec holds in lists.
func containersOf(spec map[string]any, lists ...string) []map[string]any {
	var found []map[string]any
	for _, list := range lists {
		found = append(found, mappings(spec[list])...)
	}
	return found
}

// mappings returns the mappings in v, if it is a list.
func mappings(v any) []map[string]any {
	list, _ := v.([]any)
	var found []map[string]any
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			found = append(found, m)
		}
	}
	return found
}
