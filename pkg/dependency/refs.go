package dependency

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

// Rule is one field that a refs file says holds the name of an object.
type Rule struct {
	// source is the kind that has the field. Without a group it is that kind in
	// any group.
	source schema.GroupKind
	field  rule
}

func (r Rule) appliesTo(gk schema.GroupKind) bool {
	return r.source.Kind == gk.Kind && (r.source.Group == "" || r.source.Group == gk.Group)
}

// refsFile is what is read of a Kustomize configuration.
type refsFile struct {
	// A pointer tells a file without the list from one with an empty list.
	NameReference *[]nameReference `json:"nameReference"`
}

type nameReference struct {
	Kind       string      `json:"kind"`
	Group      string      `json:"group"`
	FieldSpecs []fieldSpec `json:"fieldSpecs"`
}

type fieldSpec struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Group string `json:"group"`
}

// LoadRules reads the nameReference list of a Kustomize configuration and
// returns one Rule for each field spec, in file order. Other keys are ignored.
// It reads the first YAML document only.
func LoadRules(r io.Reader) ([]Rule, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var file refsFile
	if err := yaml.Unmarshal(data, &file); err != nil {
		return nil, decodeError(err)
	}
	if file.NameReference == nil {
		return nil, errors.New("no nameReference list")
	}

	var rules []Rule
	for i, entry := range *file.NameReference {
		switch {
		case entry.Kind == "":
			return nil, fmt.Errorf("nameReference[%d]: no kind", i)
		case len(entry.FieldSpecs) == 0:
			return nil, fmt.Errorf("nameReference[%d] (kind %q): no fieldSpecs", i, entry.Kind)
		}
		for j, spec := range entry.FieldSpecs {
			loaded, err := newRule(schema.GroupKind{Group: entry.Group, Kind: entry.Kind}, spec)
			if err != nil {
				return nil, fmt.Errorf("nameReference[%d] (kind %q): fieldSpecs[%d]: %w", i, entry.Kind, j, err)
			}
			rules = append(rules, loaded)
		}
	}
	return rules, nil
}

// decodeError words a YAML error. Its text may quote the file, and for a value
// of the wrong type it names Go types.
func decodeError(err error) error {
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) {
		return fmt.Errorf("%s has a value of the wrong type (%s)",
			cmp.Or(mismatch.Field, "the document"), PrintableText(mismatch.Value))
	}
	return fmt.Errorf("invalid YAML: %s", PrintableText(err.Error()))
}

func newRule(target schema.GroupKind, spec fieldSpec) (Rule, error) {
	switch {
	case spec.Path == "":
		return Rule{}, errors.New("no path")
	case spec.Kind == "":
		return Rule{}, errors.New("no kind")
	}
	path := fieldPath(spec.Path)
	if slices.Contains(path, "") {
		return Rule{}, fmt.Errorf("path %q has an empty segment", spec.Path)
	}

	reason := path[len(path)-1]
	if reason == "name" && len(path) > 1 {
		reason = path[len(path)-2]
	}
	return Rule{
		source: schema.GroupKind{Group: spec.Group, Kind: spec.Kind},
		field: rule{
			path: path, target: target, reason: reason,
			canBeOptional: true, withNamespace: true, fromFile: true,
		},
	}, nil
}

// fieldPath splits a Kustomize field path at each "/". "\/" is a slash within a
// segment, and the "[]" that marks a list is dropped.
func fieldPath(path string) []string {
	parts := strings.Split(path, "/")
	segments := make([]string, 0, len(parts))
	for i := 0; i < len(parts); i++ {
		segment := parts[i]
		for strings.HasSuffix(segment, `\`) && i+1 < len(parts) {
			i++
			segment = strings.TrimSuffix(segment, `\`) + "/" + parts[i]
		}
		segments = append(segments, strings.TrimSuffix(segment, "[]"))
	}
	return segments
}

// SourcesOutside returns the source kinds of the rules that apply to none of
// kinds, each once and sorted.
func SourcesOutside(rules []Rule, kinds []schema.GroupKind) []string {
	var outside []string
	for _, r := range rules {
		if !slices.ContainsFunc(kinds, r.appliesTo) {
			outside = append(outside, r.source.String())
		}
	}
	slices.Sort(outside)
	return slices.Compact(outside)
}

// addFileReferences links src to everything that the rules of refs files find in
// obj. A name means what the first rule for its path that agrees with what is
// written next to it says.
func (b *builder) addFileReferences(src source, obj *unstructured.Unstructured) {
	for _, rules := range b.rulesByPath(obj.GroupVersionKind().GroupKind()) {
		walkNames(obj.Object, rules[0].path, func(holder map[string]any, name string) {
			for _, r := range rules {
				if ref, ok := r.reference(src, holder, name); ok {
					b.linkReference(src, r, holder, ref)
					return
				}
			}
		})
	}
}

// rulesByPath groups the rules for gk by their path, each group in file order.
func (b *builder) rulesByPath(gk schema.GroupKind) [][]rule {
	var groups [][]rule
	for _, r := range b.rules {
		if !r.appliesTo(gk) {
			continue
		}
		i := slices.IndexFunc(groups, func(g []rule) bool { return slices.Equal(g[0].path, r.field.path) })
		if i < 0 {
			i, groups = len(groups), append(groups, nil)
		}
		groups[i] = append(groups[i], r.field)
	}
	return groups
}

// agreedKind is referredKind for a rule of a refs file, which fixes the kind:
// what is written next to the name must agree with target. loose is true when
// neither gives a group, and ok is false when they disagree.
func agreedKind(ref map[string]any, target schema.GroupKind) (gk schema.GroupKind, loose, ok bool) {
	if kind := ref["kind"]; kind != nil && kind != "" && kind != target.Kind {
		return target, false, false
	}
	group, written, ok := writtenGroup(ref)
	switch {
	case !ok:
		return target, false, false
	case !written:
		return target, target.Group == "", true
	case target.Group == "":
		target.Group = group
		return target, false, true
	}
	return target, false, group == target.Group
}
