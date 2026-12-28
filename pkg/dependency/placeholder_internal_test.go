package dependency

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/labels"
)

// countedSelector counts how often its requirements are read, as MatchFilled
// reads them.
type countedSelector struct {
	labels.Selector
	read *int
}

func (s countedSelector) Requirements() (labels.Requirements, bool) {
	*s.read++
	return s.Selector.Requirements()
}

// Where neither the selector nor the target has a "${...}", nothing is matched
// but what is written.
func TestPodQuery_PlainIsMatchedOnce(t *testing.T) {
	web := labels.Set{"app": "web"}
	pod := selectorTarget{labels: web}
	statefulSet := selectorTarget{labels: web, statefulSet: "web"}

	for _, tt := range []struct {
		name, selector string
		target         selectorTarget
		matched        bool
	}{
		{"a pod that matches", "app=web", pod, true},
		{"a pod that does not", "app=db", pod, false},
		{"a pod of a StatefulSet that matches", "apps.kubernetes.io/pod-index=1", statefulSet, true},
		{"a pod of a StatefulSet that does not", "statefulset.kubernetes.io/pod-name=db-1", statefulSet, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			selector, err := labels.Parse(tt.selector)
			require.NoError(t, err)
			b := builder{}
			b.record(tt.target)
			read := 0
			query := newPodQuery(countedSelector{Selector: selector, read: &read})
			read = 0

			matched, surely := query.matches(b.targets[0])
			may := query.mayMatch(b.targets[0])

			assert.Equal(t, tt.matched, matched)
			assert.Equal(t, tt.matched, surely)
			assert.False(t, may && !matched)
			assert.Zero(t, read)
		})
	}
}
