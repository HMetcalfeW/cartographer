package dependency

import (
	log "github.com/sirupsen/logrus"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
)

// selectorTarget is a selectable pod source: a Pod, or a controller's pod
// template, together with the labels its pods will carry.
type selectorTarget struct {
	id        string
	namespace string
	labels    labels.Set
}

var (
	networkPolicySelectorPath = []string{"spec", "podSelector"}
	pdbSelectorPath           = []string{"spec", "selector"}

	podLabelPath      = []string{"metadata", "labels"}
	templateLabelPath = []string{"spec", "template", "metadata", "labels"}
	cronJobLabelPath  = []string{"spec", "jobTemplate", "spec", "template", "metadata", "labels"}
)

// podLabelPathFor returns where the labels of the pods created by obj live, or
// nil if obj is not a selection target.
func podLabelPathFor(obj *unstructured.Unstructured) []string {
	switch obj.GetKind() {
	case "Pod":
		return podLabelPath
	case "CronJob":
		return cronJobLabelPath
	case "Deployment", "DaemonSet", "StatefulSet", "ReplicaSet", "Job":
		return templateLabelPath
	default:
		return nil
	}
}

// hasPodTemplate reports whether obj really carries the pod template that holds
// labelPath. Outside the built-in groups a workload kind name alone does not
// mean the object runs pods. A Pod is its own template, so it always has one,
// whatever its group.
func hasPodTemplate(obj *unstructured.Unstructured, labelPath []string) bool {
	if isBuiltIn(obj) {
		return true
	}
	templatePath := labelPath[:len(labelPath)-len(podLabelPath)]
	raw, _, _ := unstructured.NestedFieldNoCopy(obj.Object, templatePath...)
	_, ok := raw.(map[string]any)
	return ok
}

// buildSelectorTargets lists the selectable objects in input order, so that
// matching is deterministic. Pod sources with no labels stay targets, because
// empty selectors and DoesNotExist/NotIn requirements select them.
func buildSelectorTargets(objs []*unstructured.Unstructured) []selectorTarget {
	var targets []selectorTarget
	for _, obj := range objs {
		path := podLabelPathFor(obj)
		if path == nil || !hasPodTemplate(obj, path) {
			continue
		}
		// An empty "labels:" key is null, which means no labels.
		podLabels, _, err := unstructured.NestedNullCoercingStringMap(obj.Object, path...)
		if err != nil {
			log.WithFields(log.Fields{
				"func": "buildSelectorTargets",
				"kind": obj.GetKind(),
				"name": obj.GetName(),
			}).WithError(err).Warn("Ignoring pod labels that are not a string map")
			continue
		}
		targets = append(targets, selectorTarget{
			id:        ResourceID(obj),
			namespace: obj.GetNamespace(),
			labels:    labels.Set(podLabels),
		})
	}

	log.WithFields(log.Fields{
		"func":    "buildSelectorTargets",
		"targets": len(targets),
	}).Debug("Built selector targets")
	return targets
}

// matchTargets returns the IDs of the targets in namespace selected by sel, in
// input order. An omitted namespace on either side matches any: rendered charts
// often set it on only some objects, and a lost edge is worse than an uncertain
// one.
func matchTargets(targets []selectorTarget, namespace string, sel labels.Selector) []string {
	var ids []string
	for _, t := range targets {
		sameNamespace := namespace == "" || t.namespace == "" || t.namespace == namespace
		if sameNamespace && sel.Matches(t.labels) {
			ids = append(ids, t.id)
		}
	}
	return ids
}
