package dependency

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/HMetcalfeW/cartographer/internal/printable"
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
// The input may hold only one YAML document that is not empty.
func LoadRules(r io.Reader) ([]Rule, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	data, later, err := onlyDocument(data)
	if err != nil {
		return nil, decodeError(err)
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
	// Returned last, so that a fault in the list is reported first.
	if later != nil {
		return nil, later
	}
	return rules, nil
}

// onlyDocument returns what yaml.Unmarshal, which reads one document, is to
// read: data, unless empty documents come first, and then the one after them
// written out again. err is a fault that Unmarshal would not reach and that
// comes ahead of the list. later is the first of what Unmarshal would accept or
// skip without a word: a fault such as a key written twice, or a second document.
func onlyDocument(data []byte) (document []byte, later, err error) {
	document = data
	decoder := yamlv3.NewDecoder(bytes.NewReader(data))
	for n, found := 1, false; ; n++ {
		var node yamlv3.Node
		switch err := decoder.Decode(&node); {
		case errors.Is(err, io.EOF):
			return document, nil, nil
		case err != nil && !found && n > 1:
			return nil, nil, err
		case err != nil:
			return document, printableError(err), nil
		}

		var value any
		invalid := node.Decode(&value)
		if invalid == nil && value == nil {
			continue
		}
		if invalid == nil && found {
			invalid = errors.New("it holds more than one YAML document")
		}
		if !found && n > 1 {
			if document, err = yamlv3.Marshal(&node); err != nil {
				return nil, nil, err
			}
		}
		if invalid != nil {
			return document, printableError(invalid), nil
		}
		found = true
	}
}

// printableError is err with a text that is safe to show. A TypeError keeps its
// text, which is laid out in lines and holds the quoted keys already escaped.
func printableError(err error) error {
	if _, ok := errors.AsType[*yamlv3.TypeError](err); ok {
		return err
	}
	return errors.New(printable.Text(err.Error()))
}

// decodeError words a YAML error. Its text may quote the file, and for a value
// of the wrong type it names Go types.
func decodeError(err error) error {
	if mismatch, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return fmt.Errorf("%s has a value of the wrong type (%s)",
			cmp.Or(mismatch.Field, "the document"), printable.Text(mismatch.Value))
	}
	return fmt.Errorf("invalid YAML: %s", printable.Text(err.Error()))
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

// RuleKinds returns the kinds that rules name, as the kind that has a field or
// the one that it refers to, each once and sorted by group and kind.
func RuleKinds(rules []Rule) []schema.GroupKind {
	var kinds []schema.GroupKind
	for _, r := range rules {
		kinds = append(kinds, r.source, r.field.target)
	}
	slices.SortFunc(kinds, func(a, b schema.GroupKind) int {
		return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(a.Kind, b.Kind))
	})
	return slices.Compact(kinds)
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

// pathRules are the rules that read the names at one field.
type pathRules struct {
	path  []string
	rules []rule // in file order
}

// addFileReferences links src to everything that the rules of refs files and the
// known rules find in obj. A name means what the first rule for its path that
// agrees with what is written next to it says.
func (b *builder) addFileReferences(src source, obj *unstructured.Unstructured) {
	// Where X itself ends in "name", as in "a/name", the paths X and "X/name"
	// are walked apart but can read one string. The mappings whose "name" has
	// made a link are kept here, so that it makes no second one.
	claimed := make(map[string]bool)
	for _, group := range b.rulesByPath(obj.GroupVersionKind().GroupKind()) {
		walkNames(obj.Object, group.path, func(holder map[string]any, name string) {
			var at string
			if holder["name"] == name {
				if at = fmt.Sprintf("%p", holder); claimed[at] {
					return
				}
			}
			// Only a mapping has a "name", so without one the string is at the
			// walked path itself, where a rule written as "X/name" reads nothing.
			_, inMapping := holder["name"]
			for _, r := range group.rules {
				if !inMapping && len(r.path) > len(group.path) {
					continue
				}
				if ref, ok := r.reference(src, holder, name); ok {
					b.linkReference(src, r, holder, ref)
					if at != "" {
						claimed[at] = true
					}
					return
				}
			}
		})
	}
}

// rulesByPath groups the rules for gk by their path. "X" and "X/name" are one
// path, because both reach the name in X, and then "X" is the one to walk: it
// finds a string there as well as a mapping. The rules of refs files come before
// the known ones, so that a file can correct one of those.
func (b *builder) rulesByPath(gk schema.GroupKind) []pathRules {
	if groups, ok := b.grouped[gk]; ok {
		return groups
	}
	var groups []pathRules
	index := make(map[string]int)
	for _, r := range slices.Concat(b.rules, knownRules()) {
		if !r.appliesTo(gk) {
			continue
		}
		path := r.field.path
		if len(path) > 1 && path[len(path)-1] == "name" {
			path = path[:len(path)-1]
		}
		// Quoted, because a segment may hold a slash.
		key := fmt.Sprintf("%q", path)
		i, ok := index[key]
		if !ok {
			i, groups = len(groups), append(groups, pathRules{path: r.field.path})
			index[key] = i
		}
		if len(r.field.path) < len(groups[i].path) {
			groups[i].path = r.field.path
		}
		groups[i].rules = append(groups[i].rules, r.field)
	}
	b.grouped[gk] = groups
	return groups
}

// agreedKind is referredKind for a rule of a refs file, which fixes the kind:
// what is written next to the name must agree with target. loose is true when
// neither gives a group, and ok is false when they disagree.
func agreedKind(ref map[string]any, target schema.GroupKind) (gk schema.GroupKind, loose, ok bool) {
	if kind := ref["kind"]; kind != nil && kind != "" && kind != target.Kind {
		return target, false, false
	}
	// cert-manager and others fill in an empty "group", so next to a target in a
	// named group it counts as not written.
	if target.Group != "" && ref["group"] == "" {
		ref = maps.Clone(ref)
		delete(ref, "group")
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
