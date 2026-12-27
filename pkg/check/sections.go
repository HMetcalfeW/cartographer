package check

import (
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const reasonParentRef = "parentRef"

var (
	// listenerKinds are the parents of a route that have listeners.
	listenerKinds = []schema.GroupKind{
		{Group: gatewayGroup, Kind: "Gateway"},
		{Group: gatewayGroup, Kind: "ListenerSet"},
	}

	routeKinds = []schema.GroupKind{
		{Group: gatewayGroup, Kind: "HTTPRoute"},
		{Group: gatewayGroup, Kind: "GRPCRoute"},
		{Group: gatewayGroup, Kind: "TLSRoute"},
		{Group: gatewayGroup, Kind: "TCPRoute"},
		{Group: gatewayGroup, Kind: "UDPRoute"},
	}
)

// missingSections returns the listener names that a route asks a Gateway or a
// ListenerSet for and it does not have.
func (c *checker) missingSections(g *dependency.Graph) []partCandidate {
	var found []partCandidate
	for _, e := range g.Edges {
		if !slices.Contains(listenerKinds, e.To.GroupKind) || !slices.Contains(routeKinds, e.From.GroupKind) {
			continue
		}
		for _, ref := range g.References(e.From, e.To, reasonParentRef) {
			section, _ := ref["sectionName"].(string)
			if section == "" || !inNamespace(e, ref["namespace"]) {
				continue
			}
			f := Finding{From: e.From.ID(), To: e.To.ID(), Reason: reasonParentRef, Section: section}
			if !lacksListener(g.Objects(e.To), section, c.matches) {
				c.meet(f, e.To)
				continue
			}
			found = append(found, partCandidate{from: e.From, to: e.To, finding: f})
		}
	}
	return found
}

// lacksListener reports whether a Gateway or ListenerSet surely has no listener
// name. Any of its declarations may have it: several files often declare one of
// one name. Without any listener it was not read whole, as a patch is not.
func lacksListener(
	objs []*unstructured.Unstructured, name string, matches func(declared, asked string) bool,
) bool {
	listeners := 0
	for _, obj := range objs {
		spec, _ := obj.Object["spec"].(map[string]any)
		list, ok := entries(spec["listeners"])
		if !ok {
			return false
		}
		for _, l := range list {
			has, isString := l["name"].(string)
			if !isString || matches(has, name) {
				return false
			}
			listeners++
		}
	}
	return listeners > 0
}
