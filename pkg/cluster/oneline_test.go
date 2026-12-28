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
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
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
	certificates := []struct {
		name string
		// dnsName is the one in the server's certificate.
		dnsName string
		// otherCA has the kubeconfig trust another certificate than the server's.
		otherCA bool
		want    string
	}{
		{name: "a name in the server's certificate", dnsName: "a\n::error::x", want: `a\n::error::x`},
		{
			name:    "a name that holds the marker of the install advice",
			dnsName: "a" + installAdvice + "\nError: forged line",
			otherCA: true,
			want: `a\n\nIt looks like you are trying to use a client-go credential plugin` +
				`\nError: forged line`,
		},
	}
	for _, tc := range certificates {
		t.Run(tc.name, func(t *testing.T) {
			certificate := namedCertificate(t, tc.dnsName)
			server := httptest.NewUnstartedServer(http.NotFoundHandler())
			server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			server.StartTLS()
			t.Cleanup(server.Close)
			trusted := certificate
			if tc.otherCA {
				trusted = namedCertificate(t, "other")
			}
			ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: trusted.Certificate[0]})
			conn := connectTo(t, server.URL,
				"certificate-authority-data: "+base64.StdEncoding.EncodeToString(ca), "tls-server-name: localhost")

			_, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

			u, parseErr := url.Parse(server.URL)
			require.NoError(t, parseErr)
			require.EqualError(t, err, "cannot reach API server "+u.Host+": tls: failed to verify certificate: "+
				"x509: certificate is valid for "+tc.want+", not localhost")
		})
	}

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

// A server can show another certificate once a list has succeeded, and so put its
// names into the cause of what is skipped.
func TestFetch_SkippedCauseIsOneLine(t *testing.T) {
	const dnsName = "a" + installAdvice + "\nError: forged line"
	const want = "tls: failed to verify certificate: x509: certificate is valid for " +
		`a\n\nIt looks like you are trying to use a client-go credential plugin\nError: forged line, not localhost`
	trusted := namedCertificate(t, "localhost")
	other := namedCertificate(t, dnsName)
	var handshakes atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeList(w, "")
	}))
	server.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			if handshakes.Add(1) == 1 {
				return &trusted, nil
			}
			return &other, nil
		},
	}
	// Every request then makes a handshake of its own.
	server.Config.SetKeepAlivesEnabled(false)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: trusted.Certificate[0]})
	conn := connectTo(t, server.URL,
		"certificate-authority-data: "+base64.StdEncoding.EncodeToString(ca), "tls-server-name: localhost")

	result, err := Fetch(context.Background(), conn, Options{
		Namespace: "default", Kinds: []schema.GroupKind{kind(certManager, "Certificate")},
	})

	require.NoError(t, err)
	require.NotNil(t, result.Discovery)
	require.EqualError(t, result.Discovery.Err, want)
	require.Len(t, result.Skipped, len(namespaceLists)-1)
	for _, s := range result.Skipped {
		require.EqualError(t, s.Err, want)
	}
}

// The host in the error of a request is the server's after a redirect.
func TestFetch_RedirectedHostIsOneLine(t *testing.T) {
	// A proxy, so that no name is looked up.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "cluster.invalid" {
			dropConnection(t, w)
			return
		}
		http.Redirect(w, r, "http://a%E2%80%A8error.invalid/", http.StatusFound)
	}))
	t.Cleanup(proxy.Close)
	conn := connectTo(t, "http://cluster.invalid", "proxy-url: "+proxy.URL)

	_, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

	require.ErrorContains(t, err, `cannot reach API server a\u2028error.invalid: `)
	assert.NotContains(t, err.Error(), "\u2028")
}

// The names of resources that the table does not have are the server's.
func TestFetch_ResourceNameIsOneLine(t *testing.T) {
	const widgets = `x\nError: forged line`
	replies := map[string]http.HandlerFunc{
		"/apis": serving("example.com", "v1", widgets, "Widget"),
		"/apis/example.com/v1/namespaces/default/x\nError: forged line": status(http.StatusInternalServerError, "boom"),
	}
	for _, path := range namespaceLists {
		replies[path] = dropped(t)
	}
	_, conn := newAPIServer(t, replies)

	_, err := Fetch(context.Background(), conn, Options{
		Namespace: "default", Kinds: []schema.GroupKind{kind("example.com", "Widget")},
	})

	require.EqualError(t, err,
		"failed to list any resource type (22 failed): failed to list "+widgets+": boom")
}

// client-go lays out what it says of a credential plugin that is not installed,
// the kubeconfig's installHint included, over several lines.
func TestFetch_CredentialPluginNotInstalled(t *testing.T) {
	const advice = "\n\nIt looks like you are trying to use a client-go credential plugin that is not installed.\n\n" +
		"To learn more about this feature, consult the documentation available at:\n" +
		"      https://kubernetes.io/docs/reference/access-authn-authz/authentication/#client-go-credential-plugins"

	tests := []struct {
		name string
		// command and hint are YAML double-quoted scalars without their quotes.
		command string
		hint    string
		want    string
	}{
		{
			name:    "the advice and the hint keep their lines",
			command: "cartographer-absent-plugin",
			hint:    `Install it with:\n  brew install example-plugin\n\tor ask your administrator`,
			want: "cartographer-absent-plugin not found" + advice +
				"\n\nInstall it with:\n  brew install example-plugin\n\tor ask your administrator",
		},
		{
			name:    "what the hint holds is escaped on each line",
			command: "cartographer-absent-plugin",
			hint:    `a\n::error::x\n\t::warning::y\nb\r##[add-mask]c\Ld`,
			want: "cartographer-absent-plugin not found" + advice +
				"\n\na\n" + `\x3a:error::x` + "\n\t" + `\x3a:warning::y` + "\n" + `b\r##\x5badd-mask]c\u2028d`,
		},
		{
			name:    "a line break in the command stays on its line",
			command: `cartographer-absent\n::error::x`,
			want:    `cartographer-absent\n::error::x not found` + advice,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// client-go gives the advice only so often to one configuration, which
			// an argument of its own makes of each run.
			path := writeFile(t, oneServer+"users:\n- name: admin\n  user:\n    exec:\n"+
				"      apiVersion: client.authentication.k8s.io/v1\n"+
				"      interactiveMode: Never\n"+
				"      args: ["+strconv.Quote(t.TempDir())+"]\n"+
				`      command: "`+tc.command+`"`+"\n"+
				`      installHint: "`+tc.hint+`"`+"\n")
			conn, err := Connect(path, "")
			require.NoError(t, err)

			_, err = Fetch(context.Background(), conn, Options{Namespace: "default"})

			require.EqualError(t, err,
				"cannot reach API server 127.0.0.1:1: getting credentials: exec: executable "+tc.want)
		})
	}
}
