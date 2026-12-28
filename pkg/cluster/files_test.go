package cluster

import (
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Connect reports the files that it loaded, as a caller cannot load a pipe again
// to learn them.
func TestConnect_Files(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(server.Close)
	pair := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})

	dir := t.TempDir()
	for name, content := range map[string][]byte{
		"ca.crt":     certificate,
		"client.crt": certificate,
		"client.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}),
		"token":      []byte("made-up"),
		"other":      []byte("made-up"),
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), content, 0o600))
	}
	first := filepath.Join(dir, "first")
	require.NoError(t, os.WriteFile(first, fmt.Appendf(nil, `apiVersion: v1
kind: Config
current-context: files
clusters: [{name: c, cluster: {server: %q, certificate-authority: ca.crt}}, {name: bare, cluster: {server: %q}}]
users: [{name: u, user: {client-certificate: client.crt, client-key: client.key, tokenFile: token}},
  {name: other, user: {tokenFile: other}}, {name: bare, user: {}}]
contexts: [{name: files, context: {cluster: c, user: u}}, {name: other, context: {cluster: bare, user: other}},
  {name: bare, context: {cluster: bare, user: bare}}]
`, server.URL, server.URL), 0o600))
	absent := filepath.Join(dir, "absent")
	t.Setenv("KUBECONFIG", strings.Join([]string{first, "", absent}, string(filepath.ListSeparator)))
	in := func(names ...string) []string {
		var files []string
		for _, name := range names {
			files = append(files, filepath.Join(dir, name))
		}
		return files
	}

	tests := []struct {
		name, kubeconfig, context string
		want                      []string
	}{
		{name: "those of the current context",
			want: in("first", "absent", "ca.crt", "client.crt", "client.key", "token")},
		{name: "those of the context that was asked for", context: "other", want: in("first", "absent", "other")},
		{name: "a context that names none", context: "bare", want: in("first", "absent")},
		{name: "a given file replaces $KUBECONFIG", kubeconfig: first, context: "bare", want: in("first")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := Connect(tc.kubeconfig, tc.context)

			require.NoError(t, err)
			assert.Equal(t, tc.want, conn.Files)
		})
	}
}
