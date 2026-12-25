package dependency_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func TestGraph_DisplayNames(t *testing.T) {
	const account = "apiVersion: v1\nkind: ServiceAccount\nmetadata: {name: app, namespace: shop}\n"

	t.Run("one namespace is left out", func(t *testing.T) {
		g := buildYAML(t, account, dependency.Options{})

		assert.Equal(t, map[dependency.Ref]string{g.Nodes[0].Ref: "ServiceAccount/app"}, g.DisplayNames())
	})

	t.Run("two are written", func(t *testing.T) {
		g := buildYAML(t, account+"---\n"+strings.Replace(account, "shop", "ops", 1), dependency.Options{})

		assert.Equal(t, map[dependency.Ref]string{
			g.Nodes[0].Ref: "ops/ServiceAccount/app",
			g.Nodes[1].Ref: "shop/ServiceAccount/app",
		}, g.DisplayNames())
	})
}
