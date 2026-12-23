package check

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// A loop would leave the images of its objects to each other, and report none.
func TestMakers_NeverLoop(t *testing.T) {
	var follow func(t *testing.T, chain []string)
	follow = func(t *testing.T, chain []string) {
		t.Helper()
		for _, maker := range makers[chain[len(chain)-1]] {
			require.NotContains(t, chain, maker, "%v", chain)
			follow(t, append(slices.Clone(chain), maker))
		}
	}
	for kind := range makers {
		t.Run(kind, func(t *testing.T) { follow(t, []string{kind}) })
	}
	// Nothing is said to make a custom kind, so no loop goes through one.
	for _, gk := range customMade {
		require.Contains(t, workloadGroups, gk.Group)
	}
}
