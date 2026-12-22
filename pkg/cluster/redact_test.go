package cluster

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const (
	fakeUser = "fake-user"
	fakePass = "hunter2"
	fakeTail = "placeholder"
	fakeHost = "host.invalid"
	validURL = "https://127.0.0.1:1"
)

// urlKubeconfig writes a kubeconfig whose one cluster, "prod", has the given
// server and proxy-url. Empty values are left out.
func urlKubeconfig(t *testing.T, server, proxy string, extra ...string) string {
	t.Helper()
	var fields []string
	if server != "" {
		fields = append(fields, "server: "+strconv.Quote(server))
	}
	if proxy != "" {
		fields = append(fields, "proxy-url: "+strconv.Quote(proxy))
	}
	fields = append(fields, extra...)
	return writeFile(t, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: prod
  cluster:
    %s
contexts:
- name: test
  context:
    cluster: prod
current-context: test
`, strings.Join(fields, "\n    ")))
}

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	t.Setenv("KUBECONFIG", path)
	return path
}

// clientGoError is what client-go alone makes of a kubeconfig.
func clientGoError(path string) error {
	config, err := newClientConfig(path, "").ClientConfig()
	if err != nil {
		return err
	}
	_, err = dynamic.NewForConfig(config)
	return err
}

func TestConnect_MalformedURLIsNotRepeated(t *testing.T) {
	credentials := fakeUser + ":" + fakePass
	forms := map[string]string{
		"slash in password":       "https://" + credentials + "/" + fakeTail + "@" + fakeHost,
		"slash, no scheme":        credentials + "/" + fakeTail + "@" + fakeHost,
		"bad escape in password":  "https://" + credentials + "%zz" + fakeTail + "@" + fakeHost,
		"space in password":       "https://" + credentials + " " + fakeTail + "@" + fakeHost,
		"space in host":           "https://" + credentials + "@host .invalid",
		"control character":       "https://" + credentials + "\n" + fakeTail + "@" + fakeHost,
		"unclosed IPv6 bracket":   "https://" + credentials + "@[::1",
		"port that is not number": "https://" + credentials + "@" + fakeHost + ":" + fakeTail,
	}
	proxyOnly := map[string]string{
		"unsupported scheme": "ftp://" + credentials + "@" + fakeHost,
		"no scheme":          credentials + "@" + fakeHost,
		"no scheme, slashes": "//" + credentials + "@" + fakeHost,
	}

	type testCase struct {
		name, server, proxy, want string
	}
	var tests []testCase
	const (
		wantServer = `kubeconfig cluster "prod": the server URL is not valid`
		wantProxy  = `kubeconfig cluster "prod": the proxy-url is not a valid http, https or socks5 URL`
	)
	for name, raw := range forms {
		tests = append(tests,
			testCase{name: "server with " + name, server: raw, want: wantServer},
			testCase{name: "proxy with " + name, server: validURL, proxy: raw, want: wantProxy},
		)
	}
	for name, raw := range proxyOnly {
		tests = append(tests, testCase{name: "proxy with " + name, server: validURL, proxy: raw, want: wantProxy})
	}
	tests = append(tests,
		testCase{name: "proxy without a server", proxy: forms["slash in password"], want: wantProxy},
		testCase{name: "both", server: forms["slash in password"], proxy: forms["space in host"], want: wantProxy},
	)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := urlKubeconfig(t, tc.server, tc.proxy)
			require.Error(t, clientGoError(path), "client-go accepts this, so Connect must too")

			conn, err := Connect(path, "")
			require.EqualError(t, err, tc.want)
			assert.Zero(t, conn)
			for _, secret := range []string{fakeUser, fakePass, fakeTail, "invalid@", ".invalid", "::1"} {
				assert.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func TestConnect_AcceptsWhatClientGoAccepts(t *testing.T) {
	servers := []string{
		"host.invalid",
		"host.invalid:6443",
		"10.0.0.1",
		"localhost:8080",
		"[::1]:6443",
		"::1",
		"https://[fd00::1]:6443",
		"https://[fe80::1%25en0]:6443",
		"http://host.invalid",
		"HTTPS://host.invalid",
		"https://host.invalid:",
		"https://host.invalid/k8s/clusters/c-1",
		"https://host.invalid/path?query=%zz",
		"https://host.invalid/path#fragment",
		"https://host.invalid/path#%zz",
		"https://host.invalid#%zz",
		"https://" + fakeUser + ":" + fakePass + "@host.invalid",
		fakeUser + ":" + fakePass + "@host.invalid",
		"ftp://host.invalid",
		"https://",
		"host.invalid/path",
		"host.invalid/",
		"host.invalid:port",
		"%",
	}
	proxies := []string{
		"http://proxy.invalid:3128",
		"https://" + fakeUser + ":" + fakePass + "@proxy.invalid",
		"HTTP://proxy.invalid",
		"socks5://127.0.0.1:1080",
		"socks5://" + fakeUser + ":" + fakePass + "@[::1]:1080",
		"http://proxy.invalid/path",
		"http:opaque",
		"proxy.invalid",
		"proxy.invalid:3128",
		"127.0.0.1:3128",
		"socks5h://proxy.invalid",
		"http://[::1",
		"http://proxy .invalid",
	}
	check := func(t *testing.T, path string) {
		t.Helper()
		want := clientGoError(path)

		conn, err := Connect(path, "")
		if want != nil {
			require.Error(t, err)
			return
		}
		require.NoError(t, err)
		assert.NotNil(t, conn.Client)
		assert.Equal(t, "test", conn.Context)
	}

	for _, server := range servers {
		t.Run("server "+server, func(t *testing.T) {
			check(t, urlKubeconfig(t, server, ""))
		})
		t.Run("server "+server+" with TLS implied", func(t *testing.T) {
			check(t, urlKubeconfig(t, server, "", "insecure-skip-tls-verify: true"))
		})
	}
	for _, proxy := range proxies {
		t.Run("proxy "+proxy, func(t *testing.T) {
			check(t, urlKubeconfig(t, validURL, proxy))
		})
	}
}

func TestConnect_URLCheckReadsTheSelectedCluster(t *testing.T) {
	bad := "https://" + fakeUser + ":" + fakePass + "/" + fakeTail + "@" + fakeHost
	kubeconfig := func(current string) string {
		return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: good
  cluster:
    server: %[1]s
- name: broken
  cluster:
    server: %[2]s
- name: ""
  cluster:
    server: %[2]s
contexts:
- name: ok
  context:
    cluster: good
- name: broken-context
  context:
    cluster: broken
current-context: %[3]s
`, validURL, bad, current)
	}

	tests := []struct {
		name    string
		current string
		context string
		wantErr string
	}{
		{name: "another cluster is malformed", current: "ok"},
		{name: "named context overrides a malformed current one", current: "broken-context", context: "ok"},
		{
			name: "named context is malformed", current: "ok", context: "broken-context",
			wantErr: `kubeconfig cluster "broken": the server URL is not valid`,
		},
		{
			name: "named context does not exist", current: "ok", context: "gone",
			wantErr: `failed to build kubeconfig: context "gone" does not exist`,
		},
		{
			// client-go then reads the cluster with the empty name.
			name: "current context does not exist", current: "gone",
			wantErr: "failed to build kubeconfig: ",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := Connect(writeFile(t, kubeconfig(tc.current)), tc.context)
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.NotNil(t, conn.Client)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
			assert.NotContains(t, err.Error(), fakePass)
		})
	}
}

func TestConnect_OtherErrorsAreUnchanged(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent-ca.crt")
	tests := []struct {
		name  string
		path  func(t *testing.T) string
		wants []string
	}{
		{
			name: "missing certificate file",
			path: func(t *testing.T) string {
				t.Helper()
				return urlKubeconfig(t, validURL, "", "certificate-authority: "+missing)
			},
			wants: []string{"failed to build kubeconfig: ", "unable to read certificate-authority", missing},
		},
		{
			name: "no server",
			path: func(t *testing.T) string {
				t.Helper()
				return urlKubeconfig(t, "", "http://proxy.invalid")
			},
			wants: []string{"failed to build kubeconfig: ", `no server found for cluster "prod"`},
		},
		{
			name: "missing kubeconfig",
			path: func(t *testing.T) string {
				t.Helper()
				return filepath.Join(t.TempDir(), "absent")
			},
			wants: []string{"failed to build kubeconfig: ", "absent"},
		},
		{
			name: "empty kubeconfig",
			path: func(t *testing.T) string {
				t.Helper()
				return writeFile(t, "")
			},
			wants: []string{"failed to build kubeconfig: ", "no configuration has been provided"},
		},
		{
			name: "bad YAML",
			path: func(t *testing.T) string {
				t.Helper()
				return writeFile(t, "clusters: [not: valid")
			},
			wants: []string{"failed to build kubeconfig: ", "yaml"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := tc.path(t)
			want := clientGoError(path)
			require.Error(t, want)

			_, err := Connect(path, "")
			require.EqualError(t, err, "failed to build kubeconfig: "+want.Error())
			for _, part := range tc.wants {
				assert.Contains(t, err.Error(), part)
			}
		})
	}
}

// Connect reaches this case only inside a cluster, which a test cannot stand up.
func TestCheckServerURL_LeavesTheInClusterHostAlone(t *testing.T) {
	config := &rest.Config{Host: "https://host .invalid"}

	for name, cluster := range map[string]*clientcmdapi.Cluster{"no cluster": nil, "no server": {}} {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, checkServerURL("prod", cluster, config))
		})
	}
	t.Run("the kubeconfig names a server", func(t *testing.T) {
		err := checkServerURL("prod", &clientcmdapi.Cluster{Server: config.Host}, config)
		assert.EqualError(t, err, `kubeconfig cluster "prod": the server URL is not valid`)
	})
}
