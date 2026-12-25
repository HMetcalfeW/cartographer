package dependency

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAddReason(t *testing.T) {
	var (
		reference = Reason{Name: "n"}
		selector  = Reason{Name: "n", Class: SelectorLink}
		owner     = Reason{Name: "n", Class: OwnerLink}
		optional  = Reason{Name: "n", Optional: true}
		made      = Reason{Name: "n", Creates: true}
	)
	tests := []struct {
		name          string
		first, second Reason
		want          Reason
	}{
		{"selector then reference", selector, reference, selector},
		{"reference then selector", reference, selector, selector},
		{"owner then reference", owner, reference, owner},
		{"reference then owner", reference, owner, owner},
		{"two references", reference, reference, reference},
		{"two optional references", optional, optional, optional},
		{"an optional and a required reference", optional, reference, reference},
		{"two links of a maker", made, made, made},
		{"a maker and a reference", made, reference, reference},
		{"an optional reference and a selector", optional, selector, selector},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, []Reason{tt.want}, addReason([]Reason{tt.first}, tt.second))
		})
	}

	t.Run("reasons of two names keep their classes", func(t *testing.T) {
		other := Reason{Name: "other"}

		assert.Equal(t, []Reason{selector, other}, addReason([]Reason{selector}, other))
	})
}
