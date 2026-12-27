package check

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// A loop would leave the images of its objects to each other, and report none.
func TestMakers_NeverLoop(t *testing.T) {
	var follow func(t *testing.T, chain []schema.GroupKind)
	follow = func(t *testing.T, chain []schema.GroupKind) {
		t.Helper()
		for _, maker := range makers[chain[len(chain)-1]] {
			require.NotContains(t, chain, maker, "%v", chain)
			follow(t, append(slices.Clone(chain), maker))
		}
	}
	for gk := range makers {
		t.Run(gk.String(), func(t *testing.T) { follow(t, []schema.GroupKind{gk}) })
		require.Contains(t, workloadGroups, gk.Group)
	}
	// A custom maker makes built-in kinds only, so no loop goes through one.
	for _, gk := range customMade {
		require.Contains(t, workloadGroups, gk.Group)
	}
}
