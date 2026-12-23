package dependency

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	instanceLabel = "app.kubernetes.io/instance"
)

var (
	// abbreviations are keyed by group too, so that a custom kind which reuses
	// one of these names is written in full.
	abbreviations = map[schema.GroupKind]string{
		{Group: "autoscaling", Kind: "HorizontalPodAutoscaler"}: "HPA",
		{Group: "policy", Kind: "PodDisruptionBudget"}:          "PDB",
		{Kind: "PersistentVolumeClaim"}:                         "PVC",
	}
)

// displayNames returns how the tree writes each node. A namespace that all the
// namespaced nodes share says nothing, so it is left out then.
func displayNames(nodes []Node) map[Ref]string {
	one := len(namespacesOf(nodes)) == 1
	names := make(map[Ref]string, len(nodes))
	for _, n := range nodes {
		shown := n.Ref
		if one {
			shown.Namespace = ""
		}
		names[n.Ref] = shown.ID()
	}
	return names
}

// DisplayNames returns what the tree calls each node of g, before control
// characters are escaped.
func (g *Graph) DisplayNames() map[Ref]string { return displayNames(g.Nodes) }

func namespacesOf(nodes []Node) map[string]bool {
	namespaces := make(map[string]bool)
	for _, n := range nodes {
		if n.Namespace != "" {
			namespaces[n.Namespace] = true
		}
	}
	return namespaces
}

// kindName is the short name a kind goes by in a diagram.
func kindName(gk schema.GroupKind) string { return cmp.Or(abbreviations[gk], gk.Kind) }

// kindLabels maps each drawn kind to the first line of its diagram label. A
// custom kind is written with its group, as its ID does, when another drawn kind
// goes by the same name, or two resources could look the same.
func kindLabels(nodes []Node) map[schema.GroupKind]string {
	sharing := make(map[string]map[schema.GroupKind]bool)
	for _, n := range nodes {
		// An abbreviation is a name too, which a custom kind may have.
		for _, name := range []string{n.Kind, kindName(n.GroupKind)} {
			if sharing[name] == nil {
				sharing[name] = make(map[schema.GroupKind]bool)
			}
			sharing[name][n.GroupKind] = true
		}
	}

	labels := make(map[schema.GroupKind]string)
	for _, n := range nodes {
		labels[n.GroupKind] = kindName(n.GroupKind)
		// A built-in kind is never written with its group, so two that IDs
		// write alike, as in extensions and networking.k8s.io, stay alike.
		if !BuiltInGroup(n.Group) && len(sharing[n.Kind]) > 1 {
			labels[n.GroupKind] = n.Kind + "." + n.Group
		}
	}
	return labels
}

// reasonList is the names of reasons as one text.
func reasonList(reasons []Reason) string {
	names := make([]string, len(reasons))
	for i, r := range reasons {
		names[i] = r.Name
	}
	return strings.Join(names, ", ")
}

// groupKey keeps a namespace group apart from an instance group of the same
// name.
type groupKey struct {
	instance bool
	name     string
}

// nodeGroup is one box of a diagram. The root is the diagram itself, and holds
// what is outside every box.
type nodeGroup struct {
	title string
	nodes []Node
	inner map[groupKey]*nodeGroup
}

// groupNodes arranges the drawn nodes by namespace, and by instance within it.
// Either level is left out when it would not tell any two nodes apart.
func groupNodes(g *Graph, nodes []Node) *nodeGroup {
	byNamespace := len(namespacesOf(nodes)) > 1
	instances := instancesOf(g, nodes)
	byInstance := len(slices.Compact(slices.Sorted(maps.Values(instances)))) > 1

	root := &nodeGroup{}
	for _, n := range nodes {
		in := root
		if byNamespace && n.Namespace != "" {
			in = in.child(groupKey{name: n.Namespace}, "namespace "+n.Namespace)
		}
		if value, ok := instances[n.Ref]; ok && byInstance {
			in = in.child(groupKey{instance: true, name: value}, value)
		}
		in.nodes = append(in.nodes, n)
	}
	return root
}

// instancesOf maps each declared node that carries the instance label to its
// value. An empty value would title a box with nothing, so it counts as none.
func instancesOf(g *Graph, nodes []Node) map[Ref]string {
	instances := make(map[Ref]string)
	for _, n := range nodes {
		obj := g.Object(n.Ref)
		if obj == nil {
			continue
		}
		if value := obj.GetLabels()[instanceLabel]; value != "" {
			instances[n.Ref] = value
		}
	}
	return instances
}

func (g *nodeGroup) child(key groupKey, title string) *nodeGroup {
	if g.inner == nil {
		g.inner = make(map[groupKey]*nodeGroup)
	}
	if g.inner[key] == nil {
		g.inner[key] = &nodeGroup{title: title}
	}
	return g.inner[key]
}

// children returns the boxes inside g: namespaces before instances, each by
// name, so that the output does not change from run to run.
func (g *nodeGroup) children() []*nodeGroup {
	keys := slices.SortedFunc(maps.Keys(g.inner), func(a, b groupKey) int {
		if a.instance != b.instance {
			if a.instance {
				return 1
			}
			return -1
		}
		return strings.Compare(a.name, b.name)
	})
	groups := make([]*nodeGroup, len(keys))
	for i, key := range keys {
		groups[i] = g.inner[key]
	}
	return groups
}

// PrintableText writes every rune that strconv.IsPrint rejects, and every byte
// that is not UTF-8, as its Go escape, so that a manifest cannot send control
// sequences to the terminal. It also writes the "[" of "##[", and the first ":"
// of text that starts with "::", as an escape: the GitHub runner reads the first
// anywhere in a line, and the second after spaces, as a command.
func PrintableText(s string) string {
	var sb strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&sb, `\x%02x`, s[0])
		case strconv.IsPrint(r):
			sb.WriteString(s[:size])
		default:
			quoted := strconv.QuoteRune(r)
			sb.WriteString(quoted[1 : len(quoted)-1])
		}
		s = s[size:]
	}
	text := strings.ReplaceAll(sb.String(), "##[", `##\x5b`)
	if rest := strings.TrimLeft(text, " "); strings.HasPrefix(rest, "::") {
		text = text[:len(text)-len(rest)] + `\x3a` + rest[1:]
	}
	return text
}
