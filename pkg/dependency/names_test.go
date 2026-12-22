package dependency_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func TestPrintableText(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"an ID", "shop/ClusterRole/system:node-*", "shop/ClusterRole/system:node-*"},
		{"other scripts", "größe 東京", "größe 東京"},
		{"line breaks", "a\nb\r\tc", `a\nb\r\tc`},
		{"ANSI sequence", "\x1b[31mred", `\x1b[31mred`},
		{"C1 control", "\u009b2K", `\u009b2K`},
		{"text direction", "a\u202eb", `a\u202eb`},
		{"not UTF-8", "a\xffb", `a\xffb`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, dependency.PrintableText(tt.in))
		})
	}
}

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
