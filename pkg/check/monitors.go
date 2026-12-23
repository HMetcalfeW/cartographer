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
	included := func(r dependency.Ref) bool { return !c.excluded(r) }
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
		blame, unread := blameServices(g, linked), c.readTooFew(n.Namespace, objs)
		if n.GroupKind == podMonitorKind {
			blame, unread = blameSources(g, linked, owners), unread || !c.readsPodSources()
		}
		for _, name := range scrapedPorts(objs, field) {
			at := blame(name)
			if len(at) == 0 {
				continue
			}
			// Excluded only when all at fault are, as for a targetPort, which has
			// a finding for each.
			to := at[max(0, slices.IndexFunc(at, included))]
			f := Finding{From: n.ID(), To: to.ID(), Reason: reasonSelector, Port: name}
			found = append(found, partCandidate{from: n.Ref, to: to, finding: f, unread: unread})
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
		namespaces, every := meantBy(own, monitor)
		outside := func(r dependency.Ref) bool { return !slices.Contains(namespaces, r.Namespace) }
		if !every && slices.ContainsFunc(linked, outside) {
			return false
		}
	}
	return true
}

// meantBy returns the namespaces that the monitor in namespace own looks in.
// every is set when it looks in all of them.
func meantBy(own string, monitor *unstructured.Unstructured) (namespaces []string, every bool) {
	spec, _ := monitor.Object["spec"].(map[string]any)
	selector, _ := spec["namespaceSelector"].(map[string]any)
	if selector["any"] == true {
		return nil, true
	}
	names, _ := selector["matchNames"].([]any)
	if len(names) == 0 {
		return []string{own}, false
	}
	for _, name := range names {
		s, _ := name.(string)
		namespaces = append(namespaces, s)
	}
	return namespaces, false
}

// readTooFew reports whether a monitor looks further than the run read. A read of
// a cluster that is not complete is of one namespace, that of the monitor.
func (c *checker) readTooFew(own string, monitors []*unstructured.Unstructured) bool {
	other := func(namespace string) bool { return namespace != own }
	return c.opts.Read != nil && !c.opts.Complete &&
		slices.ContainsFunc(monitors, func(monitor *unstructured.Unstructured) bool {
			namespaces, every := meantBy(own, monitor)
			return every || slices.ContainsFunc(namespaces, other)
		})
}

// blameServices returns what to blame for a port name: every Service of linked
// when none has it, and nothing when one has it or cannot be read.
func blameServices(g *dependency.Graph, linked []dependency.Ref) func(string) []dependency.Ref {
	var has []port
	for _, ref := range linked {
		s, ok := readService(g.Objects(ref))
		if !ok || slices.ContainsFunc(s.listens, func(p port) bool { return isPlaceholder(p.value) }) {
			return blameNothing
		}
		has = append(has, s.listens...)
	}
	return func(name string) []dependency.Ref {
		if slices.Contains(has, port{value: name, named: true}) {
			return nil
		}
		return linked
	}
}

// blameSources is blameServices for the container ports of pod sources, and
// blames those that a targetPort would.
func blameSources(
	g *dependency.Graph, linked []dependency.Ref, owners map[dependency.Ref][]dependency.Ref,
) func(string) []dependency.Ref {
	pods, ok := readSources(g, linked, owners)
	if !ok || slices.ContainsFunc(pods, func(p podPorts) bool { return slices.ContainsFunc(p.names, isPlaceholder) }) {
		return blameNothing
	}
	return func(name string) []dependency.Ref { return sourcesWithout(linked, pods, name) }
}

func blameNothing(string) []dependency.Ref { return nil }
