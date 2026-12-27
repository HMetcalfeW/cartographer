package dependency

import (
	"errors"
	"log/slog"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	monitoringGroup = "monitoring.coreos.com"
)

var (
	serviceMonitorKind = schema.GroupKind{Group: monitoringGroup, Kind: "ServiceMonitor"}
	podMonitorKind     = schema.GroupKind{Group: monitoringGroup, Kind: "PodMonitor"}
)

// addServiceTarget records a Service with its own labels, by which a
// ServiceMonitor selects it. Those of the pods behind it are another matter.
func (b *builder) addServiceTarget(ref Ref, obj *unstructured.Unstructured) {
	path := []string{"metadata", "labels"}
	set, _, err := unstructured.NestedNullCoercingStringMap(obj.Object, path...)
	if err != nil {
		slog.Warn("Ignoring Service labels that are not a string map",
			"id", ref.ID(), "error", shapeError(obj.Object, path...))
		return
	}
	standInLabels(set)
	b.targets = append(b.targets,
		selectorTarget{ref: ref, service: true, unwritten: unwritten(ref, obj), labels: set})
}

// MonitorSelector returns the selector of a ServiceMonitor or PodMonitor.
func MonitorSelector(monitor *unstructured.Unstructured) (labels.Selector, error) {
	return labelSelector(monitor, labels.Everything(), "spec", "selector")
}

// addMonitorEdges links a ServiceMonitor to the Services it selects, and a
// PodMonitor to the pod sources. PodSelector leaves monitors out, because check
// reports its selectors that match nothing, and a monitor that does so mostly
// selects what a cluster or an operator provides.
func (b *builder) addMonitorEdges(src source, obj *unstructured.Unstructured) {
	gk := obj.GroupVersionKind().GroupKind()
	if gk != serviceMonitorKind && gk != podMonitorKind {
		return
	}
	selector, err := MonitorSelector(obj)
	if err != nil {
		slog.Warn("Ignoring invalid selector", "id", src.ref.ID(), "error", err)
		return
	}
	namespaces, err := monitoredNamespaces(src, obj)
	if err != nil {
		slog.Warn("Ignoring invalid namespaceSelector", "id", src.ref.ID(), "error", err)
		return
	}
	b.linkSelected(src, namespaces, gk == serviceMonitorKind, selector, "selector")
}

// monitoredNamespaces returns the namespaces that the namespaceSelector of
// monitor names, else its own. None stands for every namespace.
func monitoredNamespaces(src source, monitor *unstructured.Unstructured) ([]string, error) {
	path := []string{"spec", "namespaceSelector"}
	raw, _, _ := unstructured.NestedFieldNoCopy(monitor.Object, path...)
	if raw == nil {
		return ownNamespace(src), nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, shapeError(monitor.Object, path...)
	}
	var selector struct {
		Any        bool     `json:"any"`
		MatchNames []string `json:"matchNames"`
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(m, &selector); err != nil {
		return nil, errors.New(".spec.namespaceSelector has a field of the wrong type")
	}
	switch {
	case selector.Any:
		return nil, nil
	case len(selector.MatchNames) > 0:
		return selector.MatchNames, nil
	}
	return ownNamespace(src), nil
}
