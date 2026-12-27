package dependency

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A Graph merges the Refs that share an ID, so only resolve shows which of them
// it chose.
func TestResolve_MatchesInOtherNamespaces(t *testing.T) {
	deployment := func(group, namespace string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": group + "/v1",
			"kind":       "Deployment",
			"metadata":   map[string]any{"name": "web", "namespace": namespace},
		}}
	}
	ref := func(group, namespace string) Ref {
		return Ref{Group: group, Kind: "Deployment", Namespace: namespace, Name: "web"}
	}
	// More than the length up to which the slices package sorts by insertion.
	var manyGroups []*unstructured.Unstructured
	for i := 20; i > 0; i-- {
		manyGroups = append(manyGroups, deployment(fmt.Sprintf("g%02d", i), "prod"))
	}
	none := ref("apps", "default")

	tests := []struct {
		name     string
		declared []*unstructured.Unstructured
		loose    bool
		want     Ref
	}{
		{
			name: "no match",
			want: none,
		},
		{
			name:     "one match",
			declared: []*unstructured.Unstructured{deployment("apps", "prod")},
			want:     ref("apps", "prod"),
		},
		{
			name: "one object under two groups is the first declared",
			declared: []*unstructured.Unstructured{
				deployment("extensions", "prod"), deployment("apps", "prod"),
			},
			want: ref("extensions", "prod"),
		},
		{
			name: "and the other way round",
			declared: []*unstructured.Unstructured{
				deployment("apps", "prod"), deployment("extensions", "prod"),
			},
			want: ref("apps", "prod"),
		},
		{
			name:     "one object under many groups is the first declared",
			declared: manyGroups,
			want:     ref("g20", "prod"),
		},
		{
			name: "what does not fit is not a second object",
			declared: []*unstructured.Unstructured{
				deployment("example.com", "dev"), deployment("apps", "prod"), deployment("example.com", "qa"),
			},
			want: ref("apps", "prod"),
		},
		{
			name: "two objects",
			declared: []*unstructured.Unstructured{
				deployment("apps", "dev"), deployment("apps", "prod"),
			},
			want: none,
		},
		{
			name: "a second object after two declarations of the first",
			declared: []*unstructured.Unstructured{
				deployment("apps", "prod"), deployment("extensions", "prod"), deployment("apps", "dev"),
			},
			want: none,
		},
		{
			name: "two objects do not make a loose reference take another group",
			declared: []*unstructured.Unstructured{
				deployment("apps", "dev"), deployment("apps", "prod"), deployment("example.com", "default"),
			},
			loose: true,
			want:  none,
		},
		{
			name:     "no match lets a loose reference take another group",
			declared: []*unstructured.Unstructured{deployment("example.com", "prod")},
			loose:    true,
			want:     ref("example.com", "prod"),
		},
		{
			name:     "no match keeps a strict reference to its group",
			declared: []*unstructured.Unstructured{deployment("example.com", "prod")},
			want:     none,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBuilder(Options{})
			for _, obj := range tt.declared {
				b.declare(obj)
			}

			got := b.resolve(reference{gk: none.GroupKind, name: none.Name, looseGroup: tt.loose})

			assert.Equal(t, tt.want, got)
		})
	}
}
