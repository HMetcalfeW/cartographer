package dependency_test

import (
	"errors"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

func patternRef(group, kind, namespace, name string) dependency.Ref {
	r := dependency.Ref{Namespace: namespace, Name: name}
	r.Group, r.Kind = group, kind
	return r
}

func TestPattern_Matches(t *testing.T) {
	var (
		secretDB    = patternRef("", "Secret", "shop", "db")
		deployment  = patternRef("apps", "Deployment", "shop", "web")
		certificate = patternRef("cert-manager.io", "Certificate", "shop", "web")
		otherCert   = patternRef("example.com", "Certificate", "shop", "web")
		clusterRole = patternRef("rbac.authorization.k8s.io", "ClusterRole", "", "view")
		generated   = patternRef("batch", "Job", "shop", "mig-*(2)")
	)
	tests := []struct {
		name    string
		pattern string
		ref     dependency.Ref
		want    bool
	}{
		{"name alone", "db", secretDB, true},
		{"name alone reaches a cluster-scoped ref", "view", clusterRole, true},
		{"name alone, another name", "web", secretDB, false},
		{"name is matched with case", "DB", secretDB, false},
		{"name is not a prefix", "d", secretDB, false},
		{"name glob", "d*", secretDB, true},
		{"name single character", "d?", secretDB, true},
		{"name class", "[cd]b", secretDB, true},
		{"name class that misses", "[^d]b", secretDB, false},
		{"escaped name", `mig-\*(2)`, generated, true},
		{"escaped name that misses", `mig-\*`, generated, false},

		{"kind and name", "Secret/db", secretDB, true},
		{"kind without case", "sECRET/db", secretDB, true},
		{"another kind", "ConfigMap/db", secretDB, false},
		{"kind glob", "Deploy*/web", deployment, true},
		{"kind glob that misses", "*Set/web", deployment, false},
		{"kind without a group matches any group", "Certificate/web", certificate, true},
		{"kind without a group matches another group", "Certificate/web", otherCert, true},
		{"kind and group", "Certificate.cert-manager.io/*", certificate, true},
		{"kind and group without case", "certificate.CERT-Manager.io/web", certificate, true},
		{"kind and another group", "Certificate.cert-manager.io/*", otherCert, false},
		{"kind and group glob", "Certificate.*/web", otherCert, true},
		{"built-in group", "Deployment.apps/web", deployment, true},
		{"core ref has no group", "Secret.*/db", secretDB, false},

		{"namespace, kind and name", "shop/Secret/db", secretDB, true},
		{"another namespace", "prod/Secret/db", secretDB, false},
		{"namespace is matched with case", "Shop/Secret/db", secretDB, false},
		{"namespace glob", "sh*/*/db", secretDB, true},
		{"namespaced pattern, cluster-scoped ref", "default/ClusterRole/view", clusterRole, false},
		{"only a lone star reaches no namespace", "**/ClusterRole/view", clusterRole, false},
		{"star namespace, cluster-scoped ref", "*/ClusterRole/view", clusterRole, true},
		{"star namespace, namespaced ref", "*/Secret/db", secretDB, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := dependency.ParsePattern(tt.pattern)
			require.NoError(t, err)
			assert.Equal(t, tt.want, p.Matches(tt.ref), "%q against %s", tt.pattern, tt.ref)
			assert.Equal(t, tt.pattern, p.String())
		})
	}
}

func TestPattern_Invalid(t *testing.T) {
	tests := []struct {
		name, pattern string
		badGlob       bool
	}{
		{"empty", "", false},
		{"four parts", "a/b/c/d", false},
		{"empty namespace", "/Secret/db", false},
		{"empty kind", "shop//db", false},
		{"empty name", "Secret/", false},
		{"open class in the name", "[", true},
		{"open class after a literal", "Secret/db[", true},
		{"open class in the kind", "[/db", true},
		{"open class in the namespace", "[a-/Secret/db", true},
		{"trailing escape", `db\`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := dependency.ParsePattern(tt.pattern)
			require.Error(t, err)
			assert.Equal(t, tt.badGlob, errors.Is(err, path.ErrBadPattern))
			assert.Contains(t, err.Error(), "invalid pattern")
			assert.Equal(t, dependency.Pattern{}, p)
		})
	}
}

// The zero Pattern comes back with every error, and must not match everything.
func TestPattern_Zero(t *testing.T) {
	assert.False(t, dependency.Pattern{}.Matches(patternRef("", "Secret", "shop", "db")))
	assert.False(t, dependency.Pattern{}.Matches(patternRef("", "Node", "", "n1")))
}
