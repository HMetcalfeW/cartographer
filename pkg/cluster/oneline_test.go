package cluster

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// fakeNumber stands for a secret that was written as a number.
	fakeNumber = "918273645"

	// oneServer is a kubeconfig without its user's and its cluster's last lines.
	oneServer = `apiVersion: v1
kind: Config
contexts:
- name: test
  context:
    cluster: prod
    user: admin
current-context: test
clusters:
- name: prod
  cluster:
    server: https://127.0.0.1:1
`
)

func TestConnect_LoadErrorDoesNotQuoteANumber(t *testing.T) {
	const user = oneServer + "users:\n- name: admin\n  user:\n    "
	field := func(number, name string) string {
		return "json: cannot unmarshal " + number + " into Go struct field " + name
	}

	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "in a list under client-key-data",
			content: user + "client-key-data: [1, " + fakeNumber + "]\n",
			want:    field("number", "AuthInfo.users.user.client-key-data of type uint8"),
		},
		{
			name:    "a negative one",
			content: user + "client-certificate-data: [-" + fakeNumber + "]\n",
			want:    field("number", "AuthInfo.users.user.client-certificate-data of type uint8"),
		},
		{
			name:    "a fraction under certificate-authority-data",
			content: oneServer + "    certificate-authority-data: [0." + fakeNumber + "]\n",
			want:    field("number", "Cluster.clusters.cluster.certificate-authority-data of type uint8"),
		},
		{
			name:    "a number where a list is wanted is not quoted by client-go",
			content: "users: " + fakeNumber + "\n",
			want:    field("number", "Config.users of type []v1.NamedAuthInfo"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFile(t, tc.content)

			_, err := Connect(path, "")

			require.EqualError(t, err, `failed to build kubeconfig: error loading config file "`+path+`": `+tc.want)
			for _, message := range messages(err) {
				assert.NotContains(t, message, fakeNumber)
			}
		})
	}
}

// Paths that are not the kubeconfig's own reach client-go's messages too.
func TestConnect_ErrorPathsStayOnOneLine(t *testing.T) {
	const user = oneServer + "users:\n- name: admin\n  user:\n    "
	tests := []struct {
		name string
		// dir is where the kubeconfig is, under a temporary directory.
		dir     string
		content string
		want    string
	}{
		{
			name: "a certificate beside a kubeconfig in a directory with a line break",
			dir:  "a\nb", content: oneServer + "    certificate-authority: ca.crt\n",
			want: `a\nb/ca.crt`,
		},
		{
			name:    "a certificate path in the kubeconfig",
			content: oneServer + `    certificate-authority: "/absent/a\nb"` + "\n",
			want:    `unable to read certificate-authority /absent/a\nb for prod`,
		},
		{
			name:    "a token file",
			content: user + `tokenFile: "/absent/a\n::error::x"` + "\n",
			want:    `open /absent/a\n::error::x: no such file or directory`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), tc.dir)
			require.NoError(t, os.MkdirAll(dir, 0o700))
			path := filepath.Join(dir, "kubeconfig")
			require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o600))

			_, err := Connect(path, "")

			require.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), "\n")
		})
	}
}

// namedCertificate is a self-signed certificate for one DNS name.
func namedCertificate(t *testing.T, name string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     []string{name},
		IsCA:         true,
		KeyUsage:     x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},

		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestFetch_UnreachableErrorIsOneLine(t *testing.T) {
	t.Run("a name in the server's certificate", func(t *testing.T) {
		certificate := namedCertificate(t, "a\n::error::x")
		server := httptest.NewUnstartedServer(http.NotFoundHandler())
		server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.StartTLS()
		t.Cleanup(server.Close)
		ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Certificate[0]})
		conn := connectTo(t, server.URL,
			"certificate-authority-data: "+base64.StdEncoding.EncodeToString(ca), "tls-server-name: localhost")

		_, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

		u, parseErr := url.Parse(server.URL)
		require.NoError(t, parseErr)
		require.EqualError(t, err, "cannot reach API server "+u.Host+": tls: failed to verify certificate: "+
			`x509: certificate is valid for a\n::error::x, not localhost`)
	})

	t.Run("the path of a credential plugin", func(t *testing.T) {
		path := writeFile(t, oneServer+"users:\n- name: admin\n  user:\n    exec:\n"+
			"      apiVersion: client.authentication.k8s.io/v1\n"+
			"      interactiveMode: Never\n"+
			`      command: "/absent/a\nb"`+"\n")
		conn, err := Connect(path, "")
		require.NoError(t, err)

		_, err = Fetch(context.Background(), conn, Options{Namespace: "default"})

		require.ErrorContains(t, err, `fork/exec /absent/a\nb: no such file or directory`)
		assert.NotContains(t, err.Error(), "\n")
	})
}
