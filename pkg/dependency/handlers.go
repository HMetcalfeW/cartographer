package dependency

import (
	"fmt"

	log "github.com/sirupsen/logrus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
)

// gatherSelectorEdges resolves the label selector of a Service, NetworkPolicy
// or PodDisruptionBudget. A custom resource of the same kind has its own
// selector semantics, so it gets no selector edges.
func gatherSelectorEdges(
	obj *unstructured.Unstructured,
	targets []selectorTarget,
	deps map[string][]Edge,
) {
	if !isBuiltIn(obj) {
		return
	}
	switch obj.GetKind() {
	case "Service":
		handleServiceLabelSelector(obj, targets, deps)
	case "NetworkPolicy":
		handleSelector(obj, targets, deps, networkPolicySelectorPath, "podSelector")
	case "PodDisruptionBudget":
		handleSelector(obj, targets, deps, pdbSelectorPath, "pdbSelector")
	}
}

// handleServiceLabelSelector records each pod source selected by the Service's
// .spec.selector as a child with Reason="selector". A Service without a
// selector selects nothing, and neither does an ExternalName Service, whose
// selector Kubernetes ignores.
func handleServiceLabelSelector(
	svc *unstructured.Unstructured,
	targets []selectorTarget,
	deps map[string][]Edge,
) {
	localLogger := log.WithFields(log.Fields{
		"func": "handleServiceLabelSelector",
		"kind": svc.GetKind(),
		"name": svc.GetName(),
	})
	if svcType, _, _ := unstructured.NestedString(svc.Object, "spec", "type"); svcType == "ExternalName" {
		return
	}
	raw, found, err := unstructured.NestedFieldNoCopy(svc.Object, "spec", "selector")
	if err != nil {
		localLogger.WithError(err).Warn("Could not retrieve .spec.selector from Service")
		return
	}
	if !found || raw == nil {
		return
	}
	selMap, ok := raw.(map[string]any)
	if !ok {
		localLogger.Warn("Ignoring Service selector that is not a map")
		return
	}
	if len(selMap) == 0 {
		return
	}

	set := make(labels.Set, len(selMap))
	for k, v := range selMap {
		s, isStr := v.(string)
		if !isStr {
			localLogger.WithField("key", k).Warn("Ignoring Service selector with a non-string value")
			return
		}
		set[k] = s
	}
	sel, err := labels.ValidatedSelectorFromSet(set)
	if err != nil {
		localLogger.WithError(err).Warn("Ignoring invalid Service selector")
		return
	}

	addSelectorEdges(svc, targets, sel, deps, "selector")
}

// handleSelector resolves a metav1.LabelSelector at fieldPath (NetworkPolicy
// .spec.podSelector, PDB .spec.selector) and records each selected pod source
// as a child with the given reason. Absent and empty selectors follow the
// Kubernetes semantics of each kind.
func handleSelector(
	obj *unstructured.Unstructured,
	targets []selectorTarget,
	deps map[string][]Edge,
	fieldPath []string,
	reason string,
) {
	localLogger := log.WithFields(log.Fields{
		"func": "handleSelector",
		"kind": obj.GetKind(),
		"name": obj.GetName(),
	})
	raw, found, err := unstructured.NestedFieldNoCopy(obj.Object, fieldPath...)
	if err != nil {
		localLogger.WithError(err).Warn("Could not retrieve selector")
		return
	}
	if !found || raw == nil {
		// networking/v1 defaults an absent podSelector to {} (all pods); a nil
		// PDB selector matches no pods.
		if obj.GetKind() != "NetworkPolicy" {
			return
		}
		raw = map[string]any{}
	}
	selMap, ok := raw.(map[string]any)
	if !ok {
		localLogger.Warn("Ignoring selector that is not a map")
		return
	}
	// policy/v1beta1 treats an empty PDB selector as matching no pods; policy/v1 matches all.
	if len(selMap) == 0 && obj.GetKind() == "PodDisruptionBudget" && obj.GetAPIVersion() == "policy/v1beta1" {
		return
	}

	var ls metav1.LabelSelector
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(selMap, &ls); err != nil {
		localLogger.WithError(err).Warn("Ignoring selector that does not decode as a LabelSelector")
		return
	}
	sel, err := metav1.LabelSelectorAsSelector(&ls)
	if err != nil {
		localLogger.WithError(err).Warn("Ignoring invalid selector")
		return
	}

	addSelectorEdges(obj, targets, sel, deps, reason)
}

func addSelectorEdges(
	obj *unstructured.Unstructured,
	targets []selectorTarget,
	sel labels.Selector,
	deps map[string][]Edge,
	reason string,
) {
	id := ResourceID(obj)
	for _, tgtID := range matchTargets(targets, obj.GetNamespace(), sel) {
		deps[id] = append(deps[id], Edge{ChildID: tgtID, Reason: reason})
		log.WithFields(log.Fields{
			"func":     "addSelectorEdges",
			"parent":   id,
			"targetID": tgtID,
			"reason":   reason,
		}).Debug("Added selector dependency")
	}
}

// handleIngressReferences inspects an Ingress's .spec.rules[].http.paths[].backend
// (both newer and older styles) and .spec.tls[].secretName, creating edges with
// Reason="ingressBackend" or Reason="tlsSecret", respectively.
func handleIngressReferences(
	ingress *unstructured.Unstructured,
	deps map[string][]Edge,
) {
	localLogger := log.WithField("func", "handleIngressReferences")
	ingID := ResourceID(ingress)

	// 1. Ingress -> Services in .spec.rules[].http.paths[].backend
	rules, foundRules, errRules := unstructured.NestedSlice(ingress.Object, "spec", "rules")
	if errRules != nil {
		localLogger.WithError(errRules).Warn("Error retrieving .spec.rules from Ingress")
	}
	if foundRules {
		for _, rule := range rules {
			rMap, ok := rule.(map[string]interface{})
			if !ok {
				continue
			}
			httpVal, foundHTTP, _ := unstructured.NestedMap(rMap, "http")
			if !foundHTTP || httpVal == nil {
				continue
			}
			paths, foundPaths, _ := unstructured.NestedSlice(httpVal, "paths")
			if !foundPaths {
				continue
			}
			for _, p := range paths {
				pathMap, ok := p.(map[string]interface{})
				if !ok {
					continue
				}
				// Newer style: .backend.service.name
				backendSvc, foundB, _ := unstructured.NestedMap(pathMap, "backend", "service")
				if foundB && backendSvc != nil {
					if svcName, ok := backendSvc["name"].(string); ok && svcName != "" {
						deps[ingID] = append(deps[ingID], Edge{
							ChildID: "Service/" + svcName, Reason: "ingressBackend",
						})
					}
				}
				// Older style: .backend.serviceName
				if oldSvcName, oldFound, _ := unstructured.NestedString(pathMap, "backend", "serviceName"); oldFound && oldSvcName != "" {
					deps[ingID] = append(deps[ingID], Edge{
						ChildID: "Service/" + oldSvcName, Reason: "ingressBackend",
					})
				}
			}
		}
	}

	// 2. Ingress -> Secrets in .spec.tls[].secretName
	tlsSlice, foundTls, errTls := unstructured.NestedSlice(ingress.Object, "spec", "tls")
	if errTls != nil {
		localLogger.WithError(errTls).Warn("Error retrieving .spec.tls from Ingress")
	}
	if foundTls {
		for _, tVal := range tlsSlice {
			tMap, ok := tVal.(map[string]interface{})
			if !ok {
				continue
			}
			if secName, ok := tMap["secretName"].(string); ok && secName != "" {
				deps[ingID] = append(deps[ingID], Edge{
					ChildID: "Secret/" + secName, Reason: "tlsSecret",
				})
			}
		}
	}
}

// handleRoleBinding processes RoleBinding and ClusterRoleBinding objects.
// It creates edges to the referenced Role/ClusterRole (via .roleRef) with
// Reason="roleRef", and to each ServiceAccount subject with Reason="subject".
func handleRoleBinding(
	rb *unstructured.Unstructured,
	deps map[string][]Edge,
) {
	rbID := ResourceID(rb)

	// roleRef → Role or ClusterRole
	roleRef, found, _ := unstructured.NestedMap(rb.Object, "roleRef")
	if found && len(roleRef) > 0 {
		kind, _ := roleRef["kind"].(string)
		name, _ := roleRef["name"].(string)
		if kind != "" && name != "" {
			deps[rbID] = append(deps[rbID], Edge{
				ChildID: fmt.Sprintf("%s/%s", kind, name),
				Reason:  "roleRef",
			})
		}
	}

	// subjects[] → ServiceAccounts
	subjects, foundSubjects, _ := unstructured.NestedSlice(rb.Object, "subjects")
	if !foundSubjects {
		return
	}
	for _, s := range subjects {
		sMap, ok := s.(map[string]interface{})
		if !ok {
			continue
		}
		kind, _ := sMap["kind"].(string)
		name, _ := sMap["name"].(string)
		if kind == "ServiceAccount" && name != "" {
			deps[rbID] = append(deps[rbID], Edge{
				ChildID: fmt.Sprintf("ServiceAccount/%s", name),
				Reason:  "subject",
			})
		}
	}
}

// handleHPAReferences checks .spec.scaleTargetRef for HPA objects, creating an
// edge with Reason="scaleTargetRef".
func handleHPAReferences(
	hpa *unstructured.Unstructured,
	deps map[string][]Edge,
) {
	localLogger := log.WithField("func", "handleHPAReferences")
	hpaID := ResourceID(hpa)
	scaleTarget, found, err := unstructured.NestedMap(hpa.Object, "spec", "scaleTargetRef")
	if err != nil {
		localLogger.WithError(err).Warn("Could not retrieve .spec.scaleTargetRef from HPA")
		return
	}
	if !found || len(scaleTarget) == 0 {
		return
	}
	if kind, ok := scaleTarget["kind"].(string); ok && kind != "" {
		if name, ok := scaleTarget["name"].(string); ok && name != "" {
			targetID := fmt.Sprintf("%s/%s", kind, name)
			deps[hpaID] = append(deps[hpaID], Edge{ChildID: targetID, Reason: "scaleTargetRef"})
		}
	}
}
