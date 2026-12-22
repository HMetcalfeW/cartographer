package dependency

import (
	"cmp"

	log "github.com/sirupsen/logrus"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// rule says that the string at path names an object of a core kind in the
// namespace of the referring object. Lists on the path are walked element by
// element.
type rule struct {
	path   []string
	kind   string
	reason string
	// canBeOptional is set where the API has an "optional" field next to the name.
	canBeOptional bool
}

var (
	// podSpecPaths is keyed by kind alone, because other API groups reuse the
	// workload kinds with a real pod template (OpenKruise StatefulSet).
	podSpecPaths = map[string][]string{
		"Pod":         {"spec"},
		"Deployment":  {"spec", "template", "spec"},
		"DaemonSet":   {"spec", "template", "spec"},
		"StatefulSet": {"spec", "template", "spec"},
		"ReplicaSet":  {"spec", "template", "spec"},
		"Job":         {"spec", "template", "spec"},
		"CronJob":     {"spec", "jobTemplate", "spec", "template", "spec"},
	}

	podSpecRules = append([]rule{
		{path: []string{"volumes", "secret", "secretName"}, kind: "Secret", reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "configMap", "name"}, kind: "ConfigMap", reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "persistentVolumeClaim", "claimName"}, kind: "PersistentVolumeClaim", reason: "volume"},
		{path: []string{"serviceAccountName"}, kind: "ServiceAccount", reason: "serviceAccount"},
		{path: []string{"imagePullSecrets", "name"}, kind: "Secret", reason: "imagePullSecret"},
	}, containerRules("containers", "initContainers", "ephemeralContainers")...)

	ingressRules = []rule{
		{path: []string{"spec", "rules", "http", "paths", "backend", "service", "name"}, kind: "Service", reason: "ingressBackend"},
		{path: []string{"spec", "rules", "http", "paths", "backend", "serviceName"}, kind: "Service", reason: "ingressBackend"},
		{path: []string{"spec", "tls", "secretName"}, kind: "Secret", reason: "tlsSecret"},
	}
)

func containerRules(lists ...string) []rule {
	var rules []rule
	for _, list := range lists {
		rules = append(rules,
			rule{path: []string{list, "env", "valueFrom", "secretKeyRef", "name"}, kind: "Secret", reason: "env", canBeOptional: true},
			rule{path: []string{list, "env", "valueFrom", "configMapKeyRef", "name"}, kind: "ConfigMap", reason: "env", canBeOptional: true},
			rule{path: []string{list, "envFrom", "secretRef", "name"}, kind: "Secret", reason: "envFrom", canBeOptional: true},
			rule{path: []string{list, "envFrom", "configMapRef", "name"}, kind: "ConfigMap", reason: "envFrom", canBeOptional: true},
		)
	}
	return rules
}

// addReferences links src to everything obj names in a field.
func (b *builder) addReferences(src source, obj *unstructured.Unstructured) {
	switch obj.GetKind() {
	case "Ingress":
		b.applyRules(src, obj.Object, ingressRules)
	case "HorizontalPodAutoscaler":
		b.addScaleTarget(src, obj)
	case "RoleBinding", "ClusterRoleBinding":
		b.addBinding(src, obj)
	}

	path, ok := podSpecPaths[obj.GetKind()]
	if !ok {
		return
	}
	spec, _, err := unstructured.NestedFieldNoCopy(obj.Object, path...)
	if err != nil {
		log.WithFields(log.Fields{
			"func": "addReferences",
			"id":   src.ref.ID(),
		}).WithError(err).Warn("Error retrieving podSpec")
		return
	}
	b.applyRules(src, spec, podSpecRules)
}

func (b *builder) applyRules(src source, root any, rules []rule) {
	for _, r := range rules {
		walk(root, r.path, func(holder map[string]any, name string) {
			optional, _ := holder["optional"].(bool)
			to := b.resolve(reference{gk: schema.GroupKind{Kind: r.kind}, namespace: src.namespace, name: name})
			b.link(src.ref, to, Reason{Name: r.reason, Optional: r.canBeOptional && optional})
		})
	}
}

// walk calls visit with every non-empty string at path and the map holding it.
func walk(v any, path []string, visit func(holder map[string]any, value string)) {
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			walk(item, path, visit)
		}
	case map[string]any:
		if len(path) > 1 {
			walk(v[path[0]], path[1:], visit)
			return
		}
		if s, _ := v[path[0]].(string); s != "" {
			visit(v, s)
		}
	}
}

// addOwners links each owner named in ownerReferences to the object.
func (b *builder) addOwners(src source, obj *unstructured.Unstructured) {
	for _, owner := range obj.GetOwnerReferences() {
		if owner.Kind == "" || owner.Name == "" {
			continue
		}
		from := b.resolve(reference{
			gk:         schema.FromAPIVersionAndKind(owner.APIVersion, owner.Kind).GroupKind(),
			namespace:  src.namespace,
			name:       owner.Name,
			looseGroup: true,
			referrer:   src.ref,
		})
		b.link(from, src.ref, Reason{Name: "ownerRef"})
	}
}

// text returns the string at path, or "" if there is none.
func text(obj map[string]any, path ...string) string {
	s, _, _ := unstructured.NestedString(obj, path...)
	return s
}

func (b *builder) addScaleTarget(src source, hpa *unstructured.Unstructured) {
	kind := text(hpa.Object, "spec", "scaleTargetRef", "kind")
	name := text(hpa.Object, "spec", "scaleTargetRef", "name")
	if kind == "" || name == "" {
		return
	}
	apiVersion := text(hpa.Object, "spec", "scaleTargetRef", "apiVersion")
	to := b.resolve(reference{
		gk:         schema.FromAPIVersionAndKind(apiVersion, kind).GroupKind(),
		namespace:  src.namespace,
		name:       name,
		looseGroup: true,
		referrer:   src.ref,
	})
	b.link(src.ref, to, Reason{Name: "scaleTargetRef"})
}

// addBinding links a RoleBinding or ClusterRoleBinding to its role and to its
// ServiceAccount subjects.
func (b *builder) addBinding(src source, binding *unstructured.Unstructured) {
	kind := text(binding.Object, "roleRef", "kind")
	name := text(binding.Object, "roleRef", "name")
	if kind != "" && name != "" {
		to := b.resolve(reference{
			gk:         schema.GroupKind{Group: rbacGroup, Kind: kind},
			namespace:  src.namespace,
			name:       name,
			looseGroup: true,
			referrer:   src.ref,
		})
		b.link(src.ref, to, Reason{Name: "roleRef"})
	}

	raw, _, _ := unstructured.NestedFieldNoCopy(binding.Object, "subjects")
	subjects, _ := raw.([]any)
	for _, s := range subjects {
		subject, _ := s.(map[string]any)
		name, _ := subject["name"].(string)
		if subject["kind"] != "ServiceAccount" || name == "" {
			continue
		}
		namespace, _ := subject["namespace"].(string)
		to := b.resolve(reference{
			gk:         schema.GroupKind{Kind: "ServiceAccount"},
			namespace:  cmp.Or(namespace, src.namespace),
			name:       name,
			looseGroup: true,
			referrer:   src.ref,
		})
		b.link(src.ref, to, Reason{Name: "subject"})
	}
}
