package dependency

import (
	"fmt"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
)

// selectorTarget is a selectable pod source: a Pod, or a controller's pod
// template, together with the labels its pods will carry.
type selectorTarget struct {
	ref Ref
	// unwritten is true when the input gave the object no namespace.
	unwritten bool
	labels    labels.Set
}

const (
	// YAML reads an unquoted number or boolean as one, and a label must be a string.
	quoteAdvice = "; quote numbers and booleans"
)

// isBuiltIn reports whether obj belongs to a Kubernetes API group.
func isBuiltIn(obj *unstructured.Unstructured) bool {
	return BuiltInGroup(obj.GroupVersionKind().Group)
}

// addTarget records obj if selectors can select its pods. Pod sources with no
// labels are targets too, because empty selectors and DoesNotExist/NotIn
// requirements select them.
func (b *builder) addTarget(ref Ref, obj *unstructured.Unstructured) {
	specPath, ok := podSpecPaths[obj.GetKind()]
	if !ok {
		return
	}
	// The pod's metadata sits next to its spec.
	templatePath := specPath[:len(specPath)-1]
	// Outside the built-in groups a workload kind name alone does not mean the
	// object runs pods. A Pod is its own template, so it always has one.
	if !isBuiltIn(obj) {
		raw, _, _ := unstructured.NestedFieldNoCopy(obj.Object, templatePath...)
		if _, ok := raw.(map[string]any); !ok {
			return
		}
	}

	labelPath := append(slices.Clone(templatePath), "metadata", "labels")
	// An empty "labels:" key is null, which means no labels.
	podLabels, _, err := unstructured.NestedNullCoercingStringMap(obj.Object, labelPath...)
	if err != nil {
		log.WithFields(log.Fields{
			"func": "addTarget",
			"id":   ref.ID(),
		}).WithError(shapeError(obj.Object, labelPath...)).Warn("Ignoring pod labels that are not a string map")
		return
	}
	b.targets = append(b.targets, selectorTarget{
		ref:       ref,
		unwritten: ref.Namespace != "" && obj.GetNamespace() == "",
		labels:    labels.Set(podLabels),
	})
}

// addSelectorEdges links a Service, NetworkPolicy or PodDisruptionBudget to the
// pod sources it selects. A custom resource of the same kind has its own
// selector semantics, so it gets no selector edges.
func (b *builder) addSelectorEdges(src source, obj *unstructured.Unstructured) {
	if !isBuiltIn(obj) {
		return
	}
	var (
		selector labels.Selector
		reason   string
		err      error
	)
	switch obj.GetKind() {
	case "Service":
		selector, err = serviceSelector(obj)
		reason = "selector"
	case "NetworkPolicy":
		// networking/v1 defaults an absent podSelector to {} (all pods).
		selector, err = labelSelector(obj, labels.Everything(), "spec", "podSelector")
		reason = "podSelector"
	case "PodDisruptionBudget":
		selector, err = pdbSelector(obj)
		reason = "pdbSelector"
	default:
		return
	}
	if err != nil {
		log.WithFields(log.Fields{
			"func": "addSelectorEdges",
			"id":   src.ref.ID(),
		}).WithError(err).Warn("Ignoring invalid selector")
		return
	}
	b.linkSelected(src, selector, reason)
}

// linkSelected links src to the targets in its namespace that selector matches.
// An omitted namespace on either side matches any: rendered charts often set it
// on only some objects, and a lost edge is worse than an uncertain one.
func (b *builder) linkSelected(src source, selector labels.Selector, reason string) {
	for _, t := range b.targets {
		sameNamespace := src.namespace == "" || t.unwritten || t.ref.Namespace == src.ref.Namespace
		if sameNamespace && selector.Matches(t.labels) {
			b.link(src.ref, t.ref, Reason{Name: reason})
		}
	}
}

// serviceSelector selects nothing for a Service without a selector, and for an
// ExternalName Service, whose selector Kubernetes ignores.
func serviceSelector(svc *unstructured.Unstructured) (labels.Selector, error) {
	if svcType, _, _ := unstructured.NestedString(svc.Object, "spec", "type"); svcType == "ExternalName" {
		return labels.Nothing(), nil
	}
	path := []string{"spec", "selector"}
	raw, _, err := unstructured.NestedFieldNoCopy(svc.Object, path...)
	if err != nil {
		return nil, shapeError(svc.Object, path...)
	}
	if raw == nil {
		return labels.Nothing(), nil
	}
	set, _, err := unstructured.NestedStringMap(svc.Object, path...)
	if err != nil {
		return nil, shapeError(svc.Object, path...)
	}
	if len(set) == 0 {
		return labels.Nothing(), nil
	}
	return labels.ValidatedSelectorFromSet(set)
}

// pdbSelector follows the API versions: a nil selector matches no pods, and an
// empty one matches none in policy/v1beta1 but all in policy/v1.
func pdbSelector(pdb *unstructured.Unstructured) (labels.Selector, error) {
	raw, _, _ := unstructured.NestedFieldNoCopy(pdb.Object, "spec", "selector")
	if m, ok := raw.(map[string]any); ok && len(m) == 0 && pdb.GetAPIVersion() == "policy/v1beta1" {
		return labels.Nothing(), nil
	}
	return labelSelector(pdb, labels.Nothing(), "spec", "selector")
}

// labelSelector decodes the metav1.LabelSelector at path. absent is used when
// the field is missing or null.
func labelSelector(obj *unstructured.Unstructured, absent labels.Selector, path ...string) (labels.Selector, error) {
	raw, _, err := unstructured.NestedFieldNoCopy(obj.Object, path...)
	if err != nil {
		return nil, shapeError(obj.Object, path...)
	}
	if raw == nil {
		return absent, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, shapeError(obj.Object, path...)
	}
	var ls metav1.LabelSelector
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, &ls); err != nil {
		return nil, fmt.Errorf(".%s has a field of the wrong type%s", strings.Join(path, "."), quoteAdvice)
	}
	return metav1.LabelSelectorAsSelector(&ls)
}
