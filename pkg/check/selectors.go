package check

import (
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/labels"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	reasonEmptySelector = "emptySelector"
	// appDomain is the one reserved label prefix that people write themselves.
	appDomain = "app.kubernetes.io"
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
			linked[selecting{e.From, r.Name}] = true
		}
	}
	// unreadable holds the namespaces where some pods may have any label.
	podNamespaces, unreadable := make(map[string]bool), make(map[string]bool)
	for _, n := range g.Nodes {
		for _, obj := range g.Objects(n.Ref) {
			// Build has already warned about labels that cannot be read.
			if _, ok, err := dependency.PodLabels(obj); ok {
				podNamespaces[n.Namespace] = true
				unreadable[n.Namespace] = unreadable[n.Namespace] || err != nil
			}
		}
	}
	for _, n := range g.Nodes {
		if unreadable[n.Namespace] {
			continue
		}
		for _, selector := range unmatchedSelectors(g, n.Ref, linked) {
			f := Finding{From: n.ID(), To: selector, Reason: reasonEmptySelector}
			matched[f] = true
			report.add(f, c.selectorEscape(n.Ref, f, podNamespaces))
		}
	}
}

// unmatchedSelectors returns the selectors of from as text, sorted and each
// once, when from has no link to a pod. An empty text selects everything or
// nothing, so it has no typo to find. No pod template has a label that is set on
// running pods, so a selector that asks about one cannot be judged.
func unmatchedSelectors(g *dependency.Graph, from dependency.Ref, linked map[selecting]bool) []string {
	var found []string
	for _, obj := range g.Objects(from) {
		// Build has already warned about a selector that cannot be read.
		selector, reason, err := dependency.PodSelector(obj)
		if err != nil || reason == "" || linked[selecting{from, reason}] {
			continue
		}
		if requirements, _ := selector.Requirements(); slices.ContainsFunc(requirements, onRuntimeLabel) {
			continue
		}
		if text := selector.String(); text != "" {
			found = append(found, text)
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// onRuntimeLabel reports whether r is about a label that Kubernetes or a
// controller sets on running pods.
func onRuntimeLabel(r labels.Requirement) bool {
	prefix, _, prefixed := strings.Cut(r.Key(), "/")
	if !prefixed {
		return slices.Contains(runtimeKeys, r.Key())
	}
	if prefix == appDomain {
		return false
	}
	// The dot before each makes the domain itself match as its subdomains do.
	dotted := "." + prefix
	return strings.HasSuffix(dotted, ".kubernetes.io") || strings.HasSuffix(dotted, ".k8s.io")
}

// selectorEscape is escape for a selector, which names no object.
func (c *checker) selectorEscape(from dependency.Ref, f Finding, podNamespaces map[string]bool) string {
	switch {
	case c.excluded(from):
		return whyExcluded
	case !c.readsPodSources():
		return whyUnread
	case !c.opts.Complete && !podNamespaces[from.Namespace]:
		return whyExternal
	case c.baseline[f]:
		return whyBaselined
	}
	return ""
}
