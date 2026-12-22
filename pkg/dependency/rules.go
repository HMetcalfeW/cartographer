package dependency

import (
	"cmp"

	log "github.com/sirupsen/logrus"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// rule says that the string at path names an object of the target kind in the
// namespace of the referring object, unless a flag below says otherwise. Lists
// on the path are walked element by element.
type rule struct {
	path   []string
	target schema.GroupKind
	reason string
	// canBeOptional is set where the API has an "optional" field next to the name.
	canBeOptional bool
	// withNamespace is set where a "namespace" next to the name is the target's.
	withNamespace bool
	// typed is set where the reference says what it refers to: the "kind" and
	// "apiGroup" next to the name must be the target's.
	typed bool
}

const (
	admissionGroup = "admissionregistration.k8s.io"
)

var (
	configMapKind        = schema.GroupKind{Kind: "ConfigMap"}
	pvKind               = schema.GroupKind{Kind: "PersistentVolume"}
	pvcKind              = schema.GroupKind{Kind: "PersistentVolumeClaim"}
	secretKind           = schema.GroupKind{Kind: "Secret"}
	serviceKind          = schema.GroupKind{Kind: "Service"}
	serviceAccountKind   = schema.GroupKind{Kind: "ServiceAccount"}
	statefulSetKind      = schema.GroupKind{Group: "apps", Kind: "StatefulSet"}
	priorityClassKind    = schema.GroupKind{Group: "scheduling.k8s.io", Kind: "PriorityClass"}
	runtimeClassKind     = schema.GroupKind{Group: "node.k8s.io", Kind: "RuntimeClass"}
	storageClassKind     = schema.GroupKind{Group: "storage.k8s.io", Kind: "StorageClass"}
	ingressClassKind     = schema.GroupKind{Group: "networking.k8s.io", Kind: "IngressClass"}
	mutatingPolicyKind   = schema.GroupKind{Group: admissionGroup, Kind: "MutatingAdmissionPolicy"}
	validatingPolicyKind = schema.GroupKind{Group: admissionGroup, Kind: "ValidatingAdmissionPolicy"}
)

// Field paths below are derived in part from Kustomize,
// api/internal/konfig/builtinpluginconsts/namereference.go.
// Copyright 2019 The Kubernetes Authors.
// SPDX-License-Identifier: Apache-2.0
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
		{path: []string{"volumes", "secret", "secretName"}, target: secretKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "configMap", "name"}, target: configMapKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "persistentVolumeClaim", "claimName"}, target: pvcKind, reason: "volume"},
		{path: []string{"volumes", "projected", "sources", "secret", "name"}, target: secretKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "projected", "sources", "configMap", "name"}, target: configMapKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "csi", "nodePublishSecretRef", "name"}, target: secretKind, reason: "volume"},
		{path: []string{"volumes", "ephemeral", "volumeClaimTemplate", "spec", "storageClassName"}, target: storageClassKind, reason: "storageClass"},
		{path: []string{"serviceAccountName"}, target: serviceAccountKind, reason: "serviceAccount"},
		{path: []string{"imagePullSecrets", "name"}, target: secretKind, reason: "imagePullSecret"},
		{path: []string{"priorityClassName"}, target: priorityClassKind, reason: "priorityClass"},
		{path: []string{"runtimeClassName"}, target: runtimeClassKind, reason: "runtimeClass"},
	}, containerRules("containers", "initContainers", "ephemeralContainers")...)

	ingressRules = []rule{
		{path: []string{"spec", "rules", "http", "paths", "backend", "service", "name"}, target: serviceKind, reason: "ingressBackend"},
		{path: []string{"spec", "rules", "http", "paths", "backend", "serviceName"}, target: serviceKind, reason: "ingressBackend"},
		{path: []string{"spec", "tls", "secretName"}, target: secretKind, reason: "tlsSecret"},
	}

	webhookRules = []rule{
		{path: []string{"webhooks", "clientConfig", "service", "name"}, target: serviceKind, reason: "webhookService", withNamespace: true},
	}

	// kindRules is keyed by group and kind, so that a custom kind which reuses
	// one of these names gets no edges. The paths start at the object.
	kindRules = map[schema.GroupKind][]rule{
		statefulSetKind: {
			{path: []string{"spec", "serviceName"}, target: serviceKind, reason: "serviceName"},
			{path: []string{"spec", "volumeClaimTemplates", "spec", "storageClassName"}, target: storageClassKind, reason: "storageClass"},
		},
		pvcKind: {
			{path: []string{"spec", "volumeName"}, target: pvKind, reason: "volumeName"},
			{path: []string{"spec", "storageClassName"}, target: storageClassKind, reason: "storageClass"},
			{path: []string{"spec", "dataSource", "name"}, target: pvcKind, reason: "dataSource", typed: true},
			{path: []string{"spec", "dataSourceRef", "name"}, target: pvcKind, reason: "dataSource", withNamespace: true, typed: true},
		},
		pvKind: append([]rule{
			{path: []string{"spec", "storageClassName"}, target: storageClassKind, reason: "storageClass"},
			{path: []string{"spec", "claimRef", "name"}, target: pvcKind, reason: "claimRef", withNamespace: true},
		}, csiSecretRules("nodePublishSecretRef", "nodeStageSecretRef", "controllerPublishSecretRef",
			"controllerExpandSecretRef", "nodeExpandSecretRef")...),
		serviceAccountKind: {
			{path: []string{"imagePullSecrets", "name"}, target: secretKind, reason: "imagePullSecret"},
			{path: []string{"secrets", "name"}, target: secretKind, reason: "secret"},
		},
		{Group: "networking.k8s.io", Kind: "Ingress"}: {
			{path: []string{"spec", "ingressClassName"}, target: ingressClassKind, reason: "ingressClass"},
			{path: []string{"spec", "defaultBackend", "service", "name"}, target: serviceKind, reason: "ingressBackend"},
			{path: []string{"spec", "backend", "serviceName"}, target: serviceKind, reason: "ingressBackend"},
		},
		{Group: "extensions", Kind: "Ingress"}: {
			{path: []string{"spec", "backend", "serviceName"}, target: serviceKind, reason: "ingressBackend"},
		},
		{Group: admissionGroup, Kind: "ValidatingWebhookConfiguration"}: webhookRules,
		{Group: admissionGroup, Kind: "MutatingWebhookConfiguration"}:   webhookRules,
		{Group: "apiregistration.k8s.io", Kind: "APIService"}: {
			{path: []string{"spec", "service", "name"}, target: serviceKind, reason: "apiService", withNamespace: true},
		},
		{Group: "apiextensions.k8s.io", Kind: "CustomResourceDefinition"}: {
			{path: []string{"spec", "conversion", "webhook", "clientConfig", "service", "name"}, target: serviceKind, reason: "conversionWebhook", withNamespace: true},
		},
		{Group: admissionGroup, Kind: "ValidatingAdmissionPolicyBinding"}: {
			{path: []string{"spec", "policyName"}, target: validatingPolicyKind, reason: "policy"},
		},
		{Group: admissionGroup, Kind: "MutatingAdmissionPolicyBinding"}: {
			{path: []string{"spec", "policyName"}, target: mutatingPolicyKind, reason: "policy"},
		},
	}
)

func containerRules(lists ...string) []rule {
	var rules []rule
	for _, list := range lists {
		rules = append(rules,
			rule{path: []string{list, "env", "valueFrom", "secretKeyRef", "name"}, target: secretKind, reason: "env", canBeOptional: true},
			rule{path: []string{list, "env", "valueFrom", "configMapKeyRef", "name"}, target: configMapKind, reason: "env", canBeOptional: true},
			rule{path: []string{list, "envFrom", "secretRef", "name"}, target: secretKind, reason: "envFrom", canBeOptional: true},
			rule{path: []string{list, "envFrom", "configMapRef", "name"}, target: configMapKind, reason: "envFrom", canBeOptional: true},
		)
	}
	return rules
}

// csiSecretRules covers the Secret references of a PersistentVolume's CSI source.
func csiSecretRules(fields ...string) []rule {
	rules := make([]rule, 0, len(fields))
	for _, field := range fields {
		rules = append(rules, rule{path: []string{"spec", "csi", field, "name"}, target: secretKind, reason: "csiSecret", withNamespace: true})
	}
	return rules
}

// addReferences links src to everything obj names in a field.
func (b *builder) addReferences(src source, obj *unstructured.Unstructured) {
	b.applyRules(src, obj.Object, kindRules[obj.GroupVersionKind().GroupKind()])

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
			if r.typed && !refersTo(holder, r.target) {
				return
			}
			namespace := src.namespace
			if r.withNamespace {
				written, _ := holder["namespace"].(string)
				namespace = cmp.Or(written, namespace)
			}
			optional, _ := holder["optional"].(bool)
			to := b.resolve(reference{gk: r.target, namespace: namespace, name: name})
			b.link(src.ref, to, Reason{Name: r.reason, Optional: r.canBeOptional && optional})
		})
	}
}

// refersTo reports whether the "kind" and "apiGroup" of a typed reference are
// those of gk. An absent or empty apiGroup means the core group.
func refersTo(ref map[string]any, gk schema.GroupKind) bool {
	kind, _ := ref["kind"].(string)
	group, _ := ref["apiGroup"].(string)
	return schema.GroupKind{Group: group, Kind: kind} == gk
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
			gk:         serviceAccountKind,
			namespace:  cmp.Or(namespace, src.namespace),
			name:       name,
			looseGroup: true,
			referrer:   src.ref,
		})
		b.link(src.ref, to, Reason{Name: "subject"})
	}
}
