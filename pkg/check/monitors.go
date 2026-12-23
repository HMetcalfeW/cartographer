package check

import (
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const monitoringGroup = "monitoring.coreos.com"

var (
	serviceMonitorKind = schema.GroupKind{Group: monitoringGroup, Kind: "ServiceMonitor"}
	podMonitorKind     = schema.GroupKind{Group: monitoringGroup, Kind: "PodMonitor"}

	// endpointFields holds where each kind of monitor lists what it scrapes.
	endpointFields = map[schema.GroupKind]string{
		serviceMonitorKind: "endpoints",
		podMonitorKind:     "podMetricsEndpoints",
	}
)

// missingMonitorPorts returns the port names that a ServiceMonitor or
// PodMonitor scrapes and nothing that it selects has. Broad selectors are
// normal, so one object with the name is enough.
func (c *checker) missingMonitorPorts(g *dependency.Graph) []partCandidate {
	selected, owners := selectedSources(g), ownersOf(g)
	var found []partCandidate
	for _, n := range g.Nodes {
		field, ok := endpointFields[n.GroupKind]
		if !ok {
			continue
		}
		objs, linked := g.Objects(n.Ref), selected[n.Ref]
		if len(linked) == 0 || !meansAll(n.Namespace, objs, linked) {
			continue
		}
		lacked, unread := lackedByServices, false
		if n.GroupKind == podMonitorKind {
			lacked, unread = lackedByPods(owners), !c.readsPodSources()
		}
		for _, name := range lacked(g, linked, scrapedPorts(objs, field)) {
			f := Finding{From: n.ID(), To: linked[0].ID(), Reason: reasonSelector, Port: name}
			found = append(found, partCandidate{from: n.Ref, to: linked[0], finding: f, unread: unread})
		}
	}
	return found
}

// scrapedPorts returns the port names of the endpoints in field. A targetPort or
// a portNumber is not checked.
func scrapedPorts(objs []*unstructured.Unstructured, field string) []string {
	var names []string
	for _, obj := range objs {
		for _, endpoint := range mappingsAt(obj.Object, []string{"spec", field}) {
			if name, _ := endpoint["port"].(string); name != "" && !isPlaceholder(name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// meansAll reports whether every linked object is in a namespace that the
// monitor in namespace own means. The graph also links what has no namespace
// written, or a monitor without one to what has, and either is a guess.
func meansAll(own string, monitors []*unstructured.Unstructured, linked []dependency.Ref) bool {
	for _, monitor := range monitors {
		namespaces := []string{own}
		spec, _ := monitor.Object["spec"].(map[string]any)
		selector, _ := spec["namespaceSelector"].(map[string]any)
		if selector["any"] == true {
			continue
		}
		if names, _ := selector["matchNames"].([]any); len(names) > 0 {
			namespaces = namespaces[:0]
			for _, name := range names {
				s, _ := name.(string)
				namespaces = append(namespaces, s)
			}
		}
		outside := func(r dependency.Ref) bool { return !slices.Contains(namespaces, r.Namespace) }
		if slices.ContainsFunc(linked, outside) {
			return false
		}
	}
	return true
}

// lackedByServices returns the names that no Service of linked has, and none
// when one of them cannot be read.
func lackedByServices(g *dependency.Graph, linked []dependency.Ref, names []string) []string {
	var has []port
	for _, ref := range linked {
		s, ok := readService(g.Objects(ref))
		if !ok || slices.ContainsFunc(s.listens, func(p port) bool { return isPlaceholder(p.value) }) {
			return nil
		}
		has = append(has, s.listens...)
	}
	return slices.DeleteFunc(names, func(name string) bool {
		return slices.Contains(has, port{value: name, named: true})
	})
}

// lackedByPods is lackedByServices for the container ports of pod sources.
func lackedByPods(
	owners map[dependency.Ref][]dependency.Ref,
) func(*dependency.Graph, []dependency.Ref, []string) []string {
	return func(g *dependency.Graph, linked []dependency.Ref, names []string) []string {
		pods, ok := readSources(g, linked, owners)
		if !ok || slices.ContainsFunc(pods, func(p podPorts) bool { return slices.ContainsFunc(p.names, isPlaceholder) }) {
			return nil
		}
		return slices.DeleteFunc(names, func(name string) bool {
			return len(sourcesWithout(linked, pods, name)) == 0
		})
	}
}
