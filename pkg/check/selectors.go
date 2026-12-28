package check

import (
	"maps"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	reasonEmptySelector = "emptySelector"
	// appDomain is the one reserved label prefix that people write themselves.
	appDomain = "app.kubernetes.io"
	// Under appsDomain Kubernetes sets podIndex only, so another name there is a
	// typo of one that people write.
	appsDomain = "apps.kubernetes.io"
	podIndex   = "pod-index"
)

var (
	// runtimeKeys are the labels without a prefix that controllers set on the
	// pods they make.
	runtimeKeys = []string{
		"job-name",
		"controller-uid",
		"pod-template-hash",
		"controller-revision-hash",
		"pod-template-generation",
	}
)

// podSource holds the labels of one declaration of an object that runs pods.
type podSource struct {
	namespace string
	// unwritten is true when the declaration may be in another namespace.
	unwritten bool
	labels    labels.Set
	// later is set when a value of labels has a "${...}".
	later bool
}

// selecting is an object together with a reason by which it links to pods.
type selecting struct {
	from   dependency.Ref
	reason string
}

// checkSelectors adds to report the selectors that match no pods in the input.
// It marks each in matched, so that its baseline entry is not reported as out of
// date.
func (c *checker) checkSelectors(g *dependency.Graph, report *Report, matched map[Finding]bool) {
	// A link that the graph guesses in another namespace counts too: the object
	// may well select those pods, and only what is certain is reported.
	linked := make(map[selecting]bool)
	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			if isSelector(r) {
				linked[selecting{e.From, r.Name}] = true
			}
		}
	}
	// unreadable holds the namespaces where some pods may have any label, and
	// anywhere says that one of them may be in any namespace.
	podNamespaces, unreadable, anywhere := make(map[string]bool), make(map[string]bool), false
	var pods []podSource
	for _, n := range g.Nodes {
		for _, obj := range g.Objects(n.Ref) {
			// Build has already warned about labels that cannot be read.
			if podLabels, ok, err := dependency.PodLabels(obj); ok {
				podNamespaces[n.Namespace] = true
				pods = append(pods, podSource{
					namespace: n.Namespace, unwritten: c.mayBeElsewhere(n.Ref, obj), labels: podLabels,
					later: slices.ContainsFunc(slices.Collect(maps.Values(podLabels)), isPlaceholder),
				})
				if err != nil {
					unreadable[n.Namespace] = true
					anywhere = anywhere || c.mayBeElsewhere(n.Ref, obj)
				}
			}
		}
	}
	for _, n := range g.Nodes {
		// linkSelected would compare these selectors with pods whose labels cannot
		// be read, which they may therefore match.
		unwritten := slices.ContainsFunc(g.Objects(n.Ref), func(obj *unstructured.Unstructured) bool {
			return c.mayBeElsewhere(n.Ref, obj)
		})
		silenced := anywhere || unreadable[n.Namespace] || len(unreadable) > 0 && unwritten
		ignored := c.mayIgnoreSelector(g, n.Ref)
		for _, selector := range unmatchedSelectors(g, n.Ref, linked) {
			f := Finding{From: n.ID(), To: selector.String(), Reason: reasonEmptySelector}
			matched[f] = true
			if !silenced {
				later := ignored || c.mayChoose(selector, n.Namespace, unwritten, pods)
				report.add(f, c.selectorEscape(n.Ref, f, later, podNamespaces))
			}
		}
	}
}

// mayBeElsewhere reports whether obj, which is r, may be in another namespace
// than r's: its kind has one, and neither the input nor the user said which.
func (c *checker) mayBeElsewhere(r dependency.Ref, obj *unstructured.Unstructured) bool {
	return !c.opts.NamespaceGiven && r.Namespace != "" && obj.GetNamespace() == ""
}

// mayIgnoreSelector reports whether filling in a "${...}" may make r an
// ExternalName Service, whose selector Kubernetes ignores.
func (c *checker) mayIgnoreSelector(g *dependency.Graph, r dependency.Ref) bool {
	if r.GroupKind != serviceKind || c.opts.AsWritten || !c.namesFilledLater() {
		return false
	}
	return slices.ContainsFunc(g.Objects(r), func(obj *unstructured.Unstructured) bool {
		kind, _, _ := unstructured.NestedString(obj.Object, "spec", "type")
		return dependency.CouldBecome(kind, "ExternalName")
	})
}

// mayChoose reports whether selector, of an object in namespace that no link
// leaves, may choose one of pods once every "${...}" is filled in. It looks where
// the graph does.
func (c *checker) mayChoose(selector labels.Selector, namespace string, unwritten bool, pods []podSource) bool {
	if c.opts.AsWritten || !c.namesFilledLater() {
		return false
	}
	// The text of a selector is what the input wrote. Where neither it nor the
	// labels have a "${...}", the graph has matched them already.
	later := isPlaceholder(selector.String())
	return slices.ContainsFunc(pods, func(p podSource) bool {
		if !later && !p.later {
			return false
		}
		may, surely := dependency.MatchFilled(selector, p.labels, dependency.MayBeSame)
		// The graph did not link one that matches however it is filled in.
		return may && !surely && (unwritten || p.unwritten || p.namespace == namespace)
	})
}

// unmatchedSelectors returns the selectors of from, sorted by their text and each
// once, when from has no link to a pod. An empty text selects everything or
// nothing, so it has no typo to find. No pod template has a label that is set on
// running pods, so a selector that asks about one cannot be judged.
func unmatchedSelectors(g *dependency.Graph, from dependency.Ref, linked map[selecting]bool) []labels.Selector {
	var found []labels.Selector
	for _, obj := range g.Objects(from) {
		// Build has already warned about a selector that cannot be read.
		selector, reason, err := g.PodSelector(obj)
		if err != nil || reason == "" || linked[selecting{from, reason}] {
			continue
		}
		if requirements, _ := selector.Requirements(); slices.ContainsFunc(requirements, onRuntimeLabel) {
			continue
		}
		if selector.String() != "" {
			found = append(found, selector)
		}
	}
	text := func(a, b labels.Selector) int { return strings.Compare(a.String(), b.String()) }
	slices.SortFunc(found, text)
	return slices.CompactFunc(found, func(a, b labels.Selector) bool { return text(a, b) == 0 })
}

// onRuntimeLabel reports whether r is about a label that Kubernetes or a
// controller sets on running pods.
func onRuntimeLabel(r labels.Requirement) bool {
	prefix, name, prefixed := strings.Cut(r.Key(), "/")
	switch {
	case !prefixed:
		return slices.Contains(runtimeKeys, r.Key())
	case prefix == appDomain:
		return false
	case prefix == appsDomain:
		return name == podIndex
	}
	// The dot before each makes the domain itself match as its subdomains do.
	dotted := "." + prefix
	return strings.HasSuffix(dotted, ".kubernetes.io") || strings.HasSuffix(dotted, ".k8s.io")
}

// selectorEscape is escape for a selector, which names no object.
func (c *checker) selectorEscape(from dependency.Ref, f Finding, later bool, podNamespaces map[string]bool) string {
	switch {
	case c.excluded(from):
		return whyExcluded
	case later:
		return whyPlaceholder
	case !c.readsPodSources():
		return whyUnread
	case !c.opts.Complete && !podNamespaces[from.Namespace]:
		return whyExternal
	case c.baseline[f]:
		return whyBaselined
	}
	return ""
}
