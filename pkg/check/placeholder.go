package check

import (
	"cmp"
	"path"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

var (
	// portNumberFields holds, by kind, where an object has a port that only a
	// number fits.
	portNumberFields = map[schema.GroupKind][][]string{
		serviceKind: {{"spec", "ports", "port"}, {"spec", "ports", "nodePort"}},
		{Group: "networking.k8s.io", Kind: "Ingress"}: {
			{"spec", "defaultBackend", "service", "port", "number"},
			{"spec", "rules", "http", "paths", "backend", "service", "port", "number"},
		},
		{Group: "networking.k8s.io", Kind: "NetworkPolicy"}: {
			{"spec", "ingress", "ports", "endPort"}, {"spec", "egress", "ports", "endPort"},
		},
		{Group: "admissionregistration.k8s.io", Kind: "ValidatingWebhookConfiguration"}: {
			{"webhooks", "clientConfig", "service", "port"},
		},
		{Group: "admissionregistration.k8s.io", Kind: "MutatingWebhookConfiguration"}: {
			{"webhooks", "clientConfig", "service", "port"},
		},
		{Group: "apiregistration.k8s.io", Kind: "APIService"}: {{"spec", "service", "port"}},
		crdKind:        {{"spec", "conversion", "webhook", "clientConfig", "service", "port"}},
		podMonitorKind: {{"spec", "podMetricsEndpoints", "portNumber"}},
	}
	// routeNumberFields and listenerNumberFields are those of routeKinds and
	// listenerKinds.
	routeNumberFields = [][]string{
		{"spec", "parentRefs", "port"},
		{"spec", "rules", "backendRefs", "port"},
		{"spec", "rules", "filters", "requestMirror", "backendRef", "port"},
	}
	listenerNumberFields = [][]string{{"spec", "listeners", "port"}}
	// containerNumberFields are those of a container.
	containerNumberFields = [][]string{
		{"ports", "containerPort"},
		{"ports", "hostPort"},
		{"livenessProbe", "grpc", "port"},
		{"readinessProbe", "grpc", "port"},
		{"startupProbe", "grpc", "port"},
	}
)

// writtenNumbers returns each "${...}" that g writes where only a number fits,
// and so is filled in with one.
func (c *checker) writtenNumbers(g *dependency.Graph) map[string]bool {
	numbers := make(map[string]bool)
	note := func(v any, fields [][]string) {
		for _, field := range fields {
			last := len(field) - 1
			for _, holder := range mappingsAt(v, field[:last]) {
				if s, _ := holder[field[last]].(string); c.filledLater(s) {
					for _, span := range dependency.PlaceholderSpans(s) {
						numbers[s[span[0]:span[1]]] = true
					}
				}
			}
		}
	}
	for _, n := range g.Nodes {
		fields := portNumberFields[n.GroupKind]
		switch {
		case slices.Contains(routeKinds, n.GroupKind):
			fields = routeNumberFields
		case slices.Contains(listenerKinds, n.GroupKind):
			fields = listenerNumberFields
		}
		for _, obj := range g.Objects(n.Ref) {
			note(obj.Object, fields)
			for _, container := range containersOf(podSpec(obj), "containers", "initContainers") {
				note(container, containerNumberFields)
			}
		}
	}
	return numbers
}

// onlyNumber reports whether name, which has a "${...}", can only be a number
// once filled in: each "${...}" of it is one of numbers, and the rest is digits.
func onlyNumber(name string, numbers map[string]bool) bool {
	var rest strings.Builder
	at := 0
	for _, span := range dependency.PlaceholderSpans(name) {
		if !numbers[name[span[0]:span[1]]] {
			return false
		}
		rest.WriteString(name[at:span[0]])
		at = span[1]
	}
	rest.WriteString(name[at:])
	return at > 0 && strings.Trim(rest.String(), "0123456789") == ""
}

// cleanPath is path.Clean, which leaves each "${...}" that is filled in later as
// it is written.
func (c *checker) cleanPath(p string) string {
	if !c.filledLater(p) {
		return path.Clean(p)
	}
	var masked strings.Builder
	var words []string
	at := 0
	for i, span := range dependency.PlaceholderSpans(p) {
		// Nothing in this is a separator or a dot.
		word := "\x00" + strconv.Itoa(i) + "\x00"
		words = append(words, word, p[span[0]:span[1]])
		masked.WriteString(p[at:span[0]] + word)
		at = span[1]
	}
	masked.WriteString(p[at:])
	return strings.NewReplacer(words...).Replace(path.Clean(masked.String()))
}

// partValue is the name of the key, port or listener that f is about, or "".
func (f Finding) partValue() string { return cmp.Or(f.Key, f.Port, f.Section) }

// noteLater records that f asks for name, when that is filled in later. A name
// that is asked for counts as written too: the string that holds it may read
// otherwise, as a subPath does before it is cleaned.
func (c *checker) noteLater(report *Report, f Finding, name string) {
	if c.filledLater(name) {
		report.laterAsked[f] = name
		report.laterWritten[name] = true
	}
}

// writtenLater returns each name of a node of g, and each string and map key of
// its objects, that is filled in later. noteLater adds those that are asked for.
func (c *checker) writtenLater(g *dependency.Graph) map[string]bool {
	written := make(map[string]bool)
	note := func(s string) {
		if c.filledLater(s) {
			written[s] = true
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			note(v)
		case map[string]any:
			for key, value := range v {
				note(key)
				walk(value)
			}
		case []any:
			for _, value := range v {
				walk(value)
			}
		}
	}
	for _, n := range g.Nodes {
		note(n.Name)
		for _, obj := range g.Objects(n.Ref) {
			walk(obj.Object)
		}
	}
	return written
}

// maybeSelected returns what a selector of from may choose besides what it
// links, once every "${...}" is filled in.
func (c *checker) maybeSelected(g *dependency.Graph, from dependency.Ref) []dependency.Ref {
	if !c.namesFilledLater() {
		return nil
	}
	return g.MaySelect(from)
}

// claimStems returns, for each template of each StatefulSet of g, the ID that
// the claims made from it have before their ordinals.
func claimStems(g *dependency.Graph) map[string]bool {
	stems := make(map[string]bool)
	for _, n := range g.Nodes {
		if n.GroupKind != statefulSetKind {
			continue
		}
		for _, obj := range g.Objects(n.Ref) {
			for _, template := range mappingsAt(obj.Object, []string{"spec", "volumeClaimTemplates"}) {
				name, _, _ := unstructured.NestedString(template, "metadata", "name")
				claim := dependency.Ref{GroupKind: claimKind, Namespace: n.Namespace, Name: name + "-" + n.Name}
				stems[claim.ID()] = true
			}
		}
	}
	return stems
}

// writes reports whether the input of r writes name, which f asks for, or makes
// the claim of that name.
func (r Report) writes(f Finding, name string) bool {
	// Kubernetes writes an ordinal without a sign or a leading zero.
	stem, ordinal, _ := strings.CutLast(f.To, "-")
	n, err := strconv.Atoi(ordinal)
	return r.laterWritten[name] || r.claimStems[stem] && err == nil && strconv.Itoa(n) == ordinal
}

// maskPlaceholders returns s with each "${...}" written over, byte for byte, so
// that nothing inside one is taken for a separator.
func maskPlaceholders(s string) string {
	masked := []byte(s)
	for _, span := range dependency.PlaceholderSpans(s) {
		for i := span[0]; i < span[1]; i++ {
			masked[i] = '_'
		}
	}
	return string(masked)
}
