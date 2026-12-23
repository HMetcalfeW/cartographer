package check

import (
	"cmp"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const reasonParentRef = "parentRef"

var (
	gatewayKind = schema.GroupKind{Group: gatewayGroup, Kind: "Gateway"}

	routeKinds = []schema.GroupKind{
		{Group: gatewayGroup, Kind: "HTTPRoute"},
		{Group: gatewayGroup, Kind: "GRPCRoute"},
		{Group: gatewayGroup, Kind: "TLSRoute"},
		{Group: gatewayGroup, Kind: "TCPRoute"},
		{Group: gatewayGroup, Kind: "UDPRoute"},
	}
)

// sectionRef is a parentRef of a route that names one listener of a Gateway.
type sectionRef struct{ namespace, gateway, section string }

// missingSections returns the listener names that a route asks a Gateway for
// and the Gateway does not have.
func missingSections(g *dependency.Graph) []partCandidate {
	gateways := linkedTargets(g, gatewayKind)
	var found []partCandidate
	for _, n := range g.Nodes {
		if !slices.Contains(routeKinds, n.GroupKind) {
			continue
		}
		for _, r := range sectionRefs(n.Ref, g.Objects(n.Ref)) {
			targets := gateways[namedLink{n.Ref, reasonParentRef, r.gateway}]
			// The graph also guesses a Gateway in another namespace.
			i := slices.IndexFunc(targets, func(to dependency.Ref) bool { return to.Namespace == r.namespace })
			if i < 0 || !lacksListener(g.Objects(targets[i]), r.section) {
				continue
			}
			f := Finding{From: n.ID(), To: targets[i].ID(), Reason: reasonParentRef, Section: r.section}
			found = append(found, partCandidate{from: n.Ref, to: targets[i], finding: f})
		}
	}
	return found
}

// sectionRefs returns the parentRefs of the route from that name a Gateway and
// one of its listeners.
func sectionRefs(from dependency.Ref, objs []*unstructured.Unstructured) []sectionRef {
	var found []sectionRef
	for _, obj := range objs {
		for _, ref := range mappingsAt(obj.Object, []string{"spec", "parentRefs"}) {
			kind, group := ref["kind"], ref["group"]
			if kind != nil && kind != "" && kind != gatewayKind.Kind || group != nil && group != gatewayGroup {
				continue
			}
			written, isString := ref["namespace"].(string)
			if !isString && ref["namespace"] != nil {
				continue
			}
			name, _ := ref["name"].(string)
			section, _ := ref["sectionName"].(string)
			if section == "" || isPlaceholder(section) {
				continue
			}
			found = append(found, sectionRef{cmp.Or(written, from.Namespace), name, section})
		}
	}
	return found
}

// lacksListener reports whether a Gateway surely has no listener name. Any of
// its declarations may have it: several files often declare a Gateway of one
// name. Without any listener it was not read whole, as a patch is not.
func lacksListener(objs []*unstructured.Unstructured, name string) bool {
	listeners := 0
	for _, obj := range objs {
		spec, _ := obj.Object["spec"].(map[string]any)
		list, ok := entries(spec["listeners"])
		if !ok {
			return false
		}
		for _, l := range list {
			has, isString := l["name"].(string)
			if !isString || has == name || isPlaceholder(has) {
				return false
			}
			listeners++
		}
	}
	return listeners > 0
}
