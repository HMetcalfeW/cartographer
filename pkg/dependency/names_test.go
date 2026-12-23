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
		{"old runner command", "##[error]x", `##\x5berror]x`},
		{"old runner command inside text", "a ##[add-mask]b", `a ##\x5badd-mask]b`},
		{"more hashes", "###[[x", `###\x5b[x`},
		{"two old runner commands", "##[##[", `##\x5b##\x5b`},
		{"runner command", "::error::x", `\x3a:error::x`},
		{"runner command after spaces", "  ::error::x", `  \x3a:error::x`},
		{"more colons", ":::", `\x3a::`},
		{"both", "::x ##[y]", `\x3a:x ##\x5by]`},
		{"one hash", "#[x] # [y]", "#[x] # [y]"},
		{"hashes apart from the bracket", "## [x]", "## [x]"},
		{"colons inside text", "a::b ::", "a::b ::"},
		{"one colon", ":a", ":a"},
		{"a tab before colons", "\t::x", `\t::x`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, dependency.PrintableText(tt.in))
			// Text that is escaped twice, as in an error that quotes a name, stays.
			assert.Equal(t, tt.want, dependency.PrintableText(tt.want))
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
