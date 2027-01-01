package dependency

import (
	"cmp"
	"fmt"
	"log/slog"
	"slices"
	"strings"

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
	// anyKind is set where the reference chooses the kind. target is then the
	// field's default kind and group, and zero where it has none.
	anyKind bool
	// fromFile is set for a rule in the format of a refs file, which known.yaml
	// uses too. A "kind" or group that walkNames hands on with the name must
	// agree with target.
	fromFile bool
	// unrecorded is set where the mapping that holds the name is kept from
	// References: the port of an old Ingress backend is not read.
	unrecorded bool
	// yieldsTo is a field next to the name which is read in its place when set.
	// Only a pod spec rule has one, and any declaration of the object may set it.
	yieldsTo string
}

const (
	admissionGroup = "admissionregistration.k8s.io"
	gatewayGroup   = "gateway.networking.k8s.io"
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
	gatewayKind          = schema.GroupKind{Group: gatewayGroup, Kind: "Gateway"}
	gatewayClassKind     = schema.GroupKind{Group: gatewayGroup, Kind: "GatewayClass"}
	listenerSetKind      = schema.GroupKind{Group: gatewayGroup, Kind: "ListenerSet"}

	resourceClaimKind         = schema.GroupKind{Group: "resource.k8s.io", Kind: "ResourceClaim"}
	resourceClaimTemplateKind = schema.GroupKind{Group: "resource.k8s.io", Kind: "ResourceClaimTemplate"}
	attributesClassKind       = schema.GroupKind{Group: "storage.k8s.io", Kind: "VolumeAttributesClass"}

	// homeGroups holds the group of each kind that routes and listeners usually
	// name. One written without a group means exactly this one in every row,
	// with a default or without, and one in another built-in group names nothing.
	homeGroups = map[string]string{
		"Gateway":     gatewayGroup,
		"ListenerSet": gatewayGroup,
		"Secret":      "",
		"Service":     "",
	}
)

// Field paths below are derived in part from Kustomize,
// api/internal/konfig/builtinpluginconsts/namereference.go.
// Copyright 2019 The Kubernetes Authors.
// SPDX-License-Identifier: Apache-2.0
var (
	// templateSpecPath is where a kind without a row in podSpecPaths keeps a pod
	// spec, if it has one.
	templateSpecPath = []string{"spec", "template", "spec"}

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

	podSpecRules = slices.Concat([]rule{
		{path: []string{"volumes", "secret", "secretName"}, target: secretKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "configMap", "name"}, target: configMapKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "persistentVolumeClaim", "claimName"}, target: pvcKind, reason: "volume"},
		{path: []string{"volumes", "projected", "sources", "secret", "name"}, target: secretKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "projected", "sources", "configMap", "name"}, target: configMapKind, reason: "volume", canBeOptional: true},
		{path: []string{"volumes", "csi", "nodePublishSecretRef", "name"}, target: secretKind, reason: "volume"},
		{path: []string{"volumes", "azureFile", "secretName"}, target: secretKind, reason: "volume"},
		{path: []string{"volumes", "ephemeral", "volumeClaimTemplate", "spec", "storageClassName"}, target: storageClassKind, reason: "storageClass"},
		{path: []string{"volumes", "ephemeral", "volumeClaimTemplate", "spec", "volumeAttributesClassName"}, target: attributesClassKind, reason: "volumeAttributesClass"},
		{path: []string{"resourceClaims", "resourceClaimName"}, target: resourceClaimKind, reason: "resourceClaim"},
		{path: []string{"resourceClaims", "resourceClaimTemplateName"}, target: resourceClaimTemplateKind, reason: "resourceClaimTemplate"},
		{path: []string{"serviceAccountName"}, target: serviceAccountKind, reason: "serviceAccount"},
		// The old name of serviceAccountName.
		{path: []string{"serviceAccount"}, target: serviceAccountKind, reason: "serviceAccount", yieldsTo: "serviceAccountName"},
		{path: []string{"imagePullSecrets", "name"}, target: secretKind, reason: "imagePullSecret"},
		{path: []string{"priorityClassName"}, target: priorityClassKind, reason: "priorityClass"},
		{path: []string{"runtimeClassName"}, target: runtimeClassKind, reason: "runtimeClass"},
	}, volumeSecretRefRules("iscsi", "cephfs", "rbd", "flexVolume", "cinder", "scaleIO", "storageos"),
		containerRules("containers", "initContainers", "ephemeralContainers"))

	ingressRules = []rule{
		{path: []string{"spec", "rules", "http", "paths", "backend", "service", "name"}, target: serviceKind, reason: "ingressBackend"},
		{path: []string{"spec", "rules", "http", "paths", "backend", "serviceName"}, target: serviceKind, reason: "ingressBackend", unrecorded: true},
		{path: []string{"spec", "tls", "secretName"}, target: secretKind, reason: "tlsSecret"},
	}

	webhookRules = []rule{
		{path: []string{"webhooks", "clientConfig", "service", "name"}, target: serviceKind, reason: "webhookService", withNamespace: true},
	}

	certificateRule = rule{path: []string{"spec", "listeners", "tls", "certificateRefs", "name"}, target: secretKind, reason: "certificateRef", withNamespace: true, anyKind: true}

	routeRules = []rule{
		{path: []string{"spec", "parentRefs", "name"}, target: gatewayKind, reason: "parentRef", withNamespace: true, anyKind: true},
		{path: []string{"spec", "rules", "backendRefs", "name"}, target: serviceKind, reason: "backendRef", withNamespace: true, anyKind: true},
	}

	// httpRouteRules are for the routes that have filters, on a rule or on one
	// of its backendRefs.
	httpRouteRules = slices.Concat(routeRules,
		mirrorRules("spec", "rules"), mirrorRules("spec", "rules", "backendRefs"))

	// kindRules is keyed by group and kind, so that a custom kind which reuses
	// one of these names gets no edges. The paths start at the object.
	kindRules = map[schema.GroupKind][]rule{
		statefulSetKind: {
			{path: []string{"spec", "serviceName"}, target: serviceKind, reason: "serviceName"},
			{path: []string{"spec", "volumeClaimTemplates", "spec", "storageClassName"}, target: storageClassKind, reason: "storageClass"},
			{path: []string{"spec", "volumeClaimTemplates", "spec", "volumeAttributesClassName"}, target: attributesClassKind, reason: "volumeAttributesClass"},
		},
		pvcKind: {
			{path: []string{"spec", "volumeName"}, target: pvKind, reason: "volumeName"},
			{path: []string{"spec", "storageClassName"}, target: storageClassKind, reason: "storageClass"},
			{path: []string{"spec", "volumeAttributesClassName"}, target: attributesClassKind, reason: "volumeAttributesClass"},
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
			{path: []string{"spec", "backend", "serviceName"}, target: serviceKind, reason: "ingressBackend", unrecorded: true},
			{path: []string{"spec", "rules", "http", "paths", "backend", "resource", "name"}, reason: "ingressBackend", anyKind: true},
			{path: []string{"spec", "defaultBackend", "resource", "name"}, reason: "ingressBackend", anyKind: true},
			{path: []string{"spec", "backend", "resource", "name"}, reason: "ingressBackend", anyKind: true},
		},
		ingressClassKind: {
			{path: []string{"spec", "parameters", "name"}, reason: "parameters", withNamespace: true, anyKind: true},
		},
		gatewayKind: {
			{path: []string{"spec", "gatewayClassName"}, target: gatewayClassKind, reason: "gatewayClass"},
			{path: []string{"spec", "infrastructure", "parametersRef", "name"}, reason: "parametersRef", anyKind: true},
			certificateRule,
		},
		gatewayClassKind: {
			{path: []string{"spec", "parametersRef", "name"}, reason: "parametersRef", withNamespace: true, anyKind: true},
		},
		listenerSetKind: {
			{path: []string{"spec", "parentRef", "name"}, target: gatewayKind, reason: "parentRef", withNamespace: true, anyKind: true},
			certificateRule,
		},
		{Group: gatewayGroup, Kind: "HTTPRoute"}: httpRouteRules,
		{Group: gatewayGroup, Kind: "GRPCRoute"}: httpRouteRules,
		{Group: gatewayGroup, Kind: "TLSRoute"}:  routeRules,
		{Group: gatewayGroup, Kind: "TCPRoute"}:  routeRules,
		{Group: gatewayGroup, Kind: "UDPRoute"}:  routeRules,
		{Group: "autoscaling", Kind: "HorizontalPodAutoscaler"}: {
			{path: []string{"spec", "metrics", "object", "describedObject", "name"}, reason: "describedObject", anyKind: true},
		},
		{Group: "autoscaling.k8s.io", Kind: "VerticalPodAutoscaler"}: {
			{path: []string{"spec", "targetRef", "name"}, reason: "targetRef", anyKind: true},
		},
		{Group: "extensions", Kind: "Ingress"}: {
			{path: []string{"spec", "backend", "serviceName"}, target: serviceKind, reason: "ingressBackend", unrecorded: true},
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

// volumeSecretRefRules covers the volume sources of a pod whose "secretRef"
// names a Secret of the pod's namespace.
func volumeSecretRefRules(sources ...string) []rule {
	rules := make([]rule, 0, len(sources))
	for _, source := range sources {
		rules = append(rules, rule{path: []string{"volumes", source, "secretRef", "name"}, target: secretKind, reason: "volume"})
	}
	return rules
}

// mirrorRules covers the request mirror filters of what is at path.
func mirrorRules(path ...string) []rule {
	backend := slices.Concat(path, []string{"filters", "requestMirror", "backendRef", "name"})
	return []rule{{path: backend, target: serviceKind, reason: "backendRef", withNamespace: true, anyKind: true}}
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
	b.addCreated(src, obj)

	spec, err := PodSpec(obj)
	if err != nil {
		slog.Warn("Error retrieving podSpec", "id", src.ref.ID(), "error", err)
		return
	}
	b.applyRules(src, spec, podSpecRules)
}

// podSpecPath returns where obj keeps a pod spec, and false if it has none.
func podSpecPath(obj *unstructured.Unstructured) ([]string, bool) {
	if path, ok := podSpecPaths[obj.GetKind()]; ok {
		return path, true
	}
	// Only containers tell a pod template from another "template", such as that
	// of a Karpenter NodePool.
	raw, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "template", "spec", "containers")
	containers, _ := raw.([]any)
	return templateSpecPath, len(containers) > 0
}

// PodSpec returns what obj holds where it keeps a pod spec, and nil if there is
// nothing there or it has none. The error quotes no value.
func PodSpec(obj *unstructured.Unstructured) (any, error) {
	if obj == nil {
		return nil, nil
	}
	path, ok := podSpecPath(obj)
	if !ok {
		return nil, nil
	}
	spec, _, err := unstructured.NestedFieldNoCopy(obj.Object, path...)
	if err != nil {
		return nil, shapeError(obj.Object, path...)
	}
	return spec, nil
}

func (b *builder) applyRules(src source, root any, rules []rule) {
	for _, r := range rules {
		walk(root, r.path, func(holder map[string]any, name string) {
			if ref, ok := r.reference(src, holder, name); ok {
				b.linkReference(src, r, holder, ref)
			}
		})
	}
}

// linkReference records that src depends on ref, which r found in holder.
func (b *builder) linkReference(src source, r rule, holder map[string]any, ref reference) {
	if r.yieldsTo != "" && b.podSpecSets(src.ref, holder, r.yieldsTo) {
		return
	}
	to := b.resolve(ref)
	optional, _ := holder["optional"].(bool)
	optional = optional && r.canBeOptional
	if r.target == storageClassKind && !r.fromFile {
		optional = b.needsNoClass(src, holder, ref.name)
	}
	// A file that repeats a built-in rule would list a missing object twice. It
	// adds only that a target is needed where the built-in rules say optional.
	required, linked := b.builtIn[idPair{src.ref.ID(), to.ID()}]
	if r.fromFile && linked && (required || optional) {
		return
	}
	b.link(src.ref, to, Reason{Name: r.reason, Optional: optional})
	// Without a default kind, as at a resource backend, no port or section is named.
	if !r.fromFile && !r.unrecorded && r.target != (schema.GroupKind{}) {
		b.mentions = append(b.mentions, mention{reasonLink{src.ref, to, r.reason}, holder})
	}
}

// podSpecSets reports whether holder, or the pod spec of any declaration of the
// object ref, writes the string field.
func (b *builder) podSpecSets(ref Ref, holder map[string]any, field string) bool {
	if value, _ := holder[field].(string); value != "" {
		return true
	}
	return b.anyWrites(ref, field, func(obj *unstructured.Unstructured) any {
		// addReferences reports the error of a declaration that has one.
		spec, _ := PodSpec(obj)
		return spec
	})
}

// anyWrites reports whether a declaration of the object ref writes a string at
// field of the mapping that in returns. The answer is kept, because reading every
// declaration for each reference of an object would make Build quadratic.
func (b *builder) anyWrites(ref Ref, field string, in func(*unstructured.Unstructured) any) bool {
	key := refField{ref, field}
	written, known := b.written[key]
	if !known {
		written = slices.ContainsFunc(b.byRef[ref], func(obj *unstructured.Unstructured) bool {
			fields, _ := in(obj).(map[string]any)
			value, _ := fields[field].(string)
			return value != ""
		})
		b.written[key] = written
	}
	return written
}

// needsNoClass reports whether the storage class in holder works without a
// StorageClass object, which Kubernetes needs only to provision a volume: on a
// volume, on a claim of a named volume, or on one that a declared volume has
// the class of. A patch may name the volume of a claim.
func (b *builder) needsNoClass(src source, holder map[string]any, class string) bool {
	if src.ref.GroupKind == pvKind {
		return true
	}
	if volume, _ := holder["volumeName"].(string); volume != "" || b.volumeClasses[class] {
		return true
	}
	spec := func(obj *unstructured.Unstructured) any { return obj.Object["spec"] }
	return src.ref.GroupKind == pvcKind && b.anyWrites(src.ref, "volumeName", spec)
}

// reference returns what the name in holder means under r, and false if it
// means nothing.
func (r rule) reference(src source, holder map[string]any, name string) (reference, bool) {
	ref := reference{gk: r.target, namespace: src.namespace, name: name, referrer: src.ref}
	if r.typed && !refersTo(holder, r.target) {
		return ref, false
	}
	if r.anyKind {
		var ok bool
		if ref.gk, ref.looseGroup, ok = referredKind(holder, r.target); !ok {
			return ref, false
		}
	}
	if r.fromFile {
		var ok bool
		if ref.gk, ref.looseGroup, ok = agreedKind(holder, r.target); !ok {
			return ref, false
		}
	}
	if !r.withNamespace {
		return ref, true
	}
	written, _ := holder["namespace"].(string)
	ref.namespace = cmp.Or(written, ref.namespace)
	// A source without a namespace of its own means a cluster-scoped target
	// when its reference writes none, unless "scope" says one is needed.
	if r.anyKind && written == "" && src.ref.Namespace == "" {
		ref.clusterWide = true
		return ref, holder["scope"] != "Namespace"
	}
	return ref, true
}

// referredKind returns the kind that a reference says it refers to, with what
// it leaves out taken from homeGroups or fallback. loose is true when the group
// is told by neither the reference, homeGroups nor fallback. ok is false when no
// kind is known or what is written cannot be right.
func referredKind(ref map[string]any, fallback schema.GroupKind) (gk schema.GroupKind, loose, ok bool) {
	gk = fallback
	switch kind := ref["kind"].(type) {
	case nil:
	case string:
		gk.Kind = cmp.Or(kind, gk.Kind)
	default:
		return gk, false, false
	}
	group, written, ok := writtenGroup(ref)
	if !ok || gk.Kind == "" {
		return gk, false, false
	}
	home, known := homeGroups[gk.Kind]
	if !written {
		if known {
			gk.Group = home
		}
		return gk, fallback.Kind == "" && !known, true
	}
	gk.Group = group
	// An ID leaves out a built-in group, so this would be drawn as the real one.
	return gk, false, !known || group == home || !BuiltInGroup(group)
}

// writtenGroup returns the API group that a reference writes. An empty "group"
// or "apiGroup" is written, and means the core group. ok is false for a value
// that is not a string.
func writtenGroup(ref map[string]any) (group string, written, ok bool) {
	for _, field := range []string{"group", "apiGroup"} {
		if value := ref[field]; value != nil {
			group, ok = value.(string)
			return group, true, ok
		}
	}
	switch version := ref["apiVersion"].(type) {
	case nil:
		return "", false, true
	case string:
		return schema.FromAPIVersionAndKind(version, "").Group, version != "", true
	default:
		return "", false, false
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
	walkValues(v, path, func(holder map[string]any, value any) {
		if s, _ := value.(string); s != "" {
			visit(holder, s)
		}
	})
}

// walkNames is walk where the value at path may also be a mapping with a "name",
// which then holds the name, or a list of either. Such a mapping is handed to
// visit whole, and with a string only the siblings of its field.
func walkNames(v any, path []string, visit func(holder map[string]any, name string)) {
	var named func(holder map[string]any, value any)
	named = func(holder map[string]any, value any) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				named(holder, item)
			}
		case map[string]any:
			walk(value, []string{"name"}, visit)
		case string:
			if value != "" {
				visit(holder, value)
			}
		}
	}
	walkValues(v, path, func(holder map[string]any, value any) { named(siblings(holder, path), value) })
}

// siblings returns what next to the field at path describes its target. A "kind"
// or group beside a field such as "secretName" describes something else, and the
// top of an object describes the object itself.
func siblings(holder map[string]any, path []string) map[string]any {
	switch {
	case len(path) == 1:
		return nil
	case path[len(path)-1] == "name":
		return holder
	}
	return map[string]any{"namespace": holder["namespace"], "optional": holder["optional"]}
}

// walkValues calls visit with what is at path and the map holding it.
func walkValues(v any, path []string, visit func(holder map[string]any, value any)) {
	switch v := v.(type) {
	case []any:
		for _, item := range v {
			walkValues(item, path, visit)
		}
	case map[string]any:
		if len(path) > 1 {
			walkValues(v[path[0]], path[1:], visit)
			return
		}
		visit(v, v[path[0]])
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
		b.link(from, src.ref, Reason{Name: "ownerRef", Class: OwnerLink})
	}
}

// shapeError stands in for the error of an unstructured accessor, which prints
// what it found, and that may be a password. path leads to a mapping. If every
// step of it is one, the fault is a value in the last.
func shapeError(obj map[string]any, path ...string) error {
	var value any = obj
	for i := 0; ; i++ {
		m, ok := value.(map[string]any)
		if !ok {
			shape := "a single value"
			if _, ok := value.([]any); ok {
				shape = "a list"
			}
			return fmt.Errorf(".%s is %s, expected a mapping", strings.Join(path[:i], "."), shape)
		}
		if i == len(path) {
			return fmt.Errorf(".%s is a mapping with a value that is not a string%s", strings.Join(path, "."), quoteAdvice)
		}
		value = m[path[i]]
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
