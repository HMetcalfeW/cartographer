package check

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/labels"
)

// countedSelector counts how often its requirements are read, as
// dependency.MatchFilled reads them.
type countedSelector struct {
	labels.Selector
	read *int
}

func (s countedSelector) Requirements() (labels.Requirements, bool) {
	*s.read++
	return s.Selector.Requirements()
}

// Where neither the selector nor a pod has a "${...}", the graph has matched
// them already.
func TestMayChoose_PlainIsNotMatchedAgain(t *testing.T) {
	selector := labels.SelectorFromSet(labels.Set{"app": "db"})
	pods := []podSource{{namespace: "shop", labels: labels.Set{"app": "web"}}}
	read := 0

	may := (&checker{}).mayChoose(countedSelector{Selector: selector, read: &read}, "shop", false, pods)

	assert.False(t, may)
	assert.Zero(t, read)
}
