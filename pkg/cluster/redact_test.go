package cluster

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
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

// messages returns the text of err and of everything that it wraps.
func messages(err error) []string {
	if err == nil {
		return nil
	}
	found := []string{fmt.Sprintf("%+v", err)}
	if aggregate, ok := errors.AsType[utilerrors.Aggregate](err); ok {
		for _, e := range aggregate.Errors() {
			found = append(found, messages(e)...)
		}
	}
	return append(found, messages(errors.Unwrap(err))...)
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

// These cases tell selectedCluster's rules apart from their near misses.
func TestConnect_URLCheckOfTheUnnamedCluster(t *testing.T) {
	bad := "https://" + fakeUser + ":" + fakePass + "/" + fakeTail + "@" + fakeHost
	kubeconfig := func(server, proxy, current string) string {
		return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: ""
  cluster:
    server: %q
    proxy-url: %q
current-context: %q
`, server, proxy, current)
	}

	tests := []struct {
		name       string
		kubeconfig string
		context    string
		want       string
	}{
		{
			name:       "the current context does not exist",
			kubeconfig: kubeconfig(validURL, bad, "gone"),
			want:       `kubeconfig cluster "": the proxy-url is not a valid http, https or socks5 URL`,
		},
		{
			name:       "there is no current context",
			kubeconfig: kubeconfig(bad, "", ""),
			want:       `kubeconfig cluster "": the server URL is not valid`,
		},
		{
			name:       "the named context does not exist",
			kubeconfig: kubeconfig(validURL, bad, ""),
			context:    "gone",
			want:       `failed to build kubeconfig: context "gone" does not exist`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Connect(writeFile(t, tc.kubeconfig), tc.context)
			require.EqualError(t, err, tc.want)
		})
	}
}

func TestConnect_LoadErrorDoesNotQuoteTheKubeconfig(t *testing.T) {
	credentialURL := "https://" + fakeUser + ":" + fakePass + "@" + fakeHost
	user := "users:\n- name: admin\n  user:\n    "
	duplicate := func(kind, name string) string {
		return "error converting *[]" + kind + ": duplicate name \"" + name + "\""
	}

	tests := []struct {
		name    string
		content string
		want    string
	}{
		{
			name: "two clusters of one name",
			content: fmt.Sprintf("clusters:\n- {name: prod, cluster: {server: %q}}\n"+
				"- {name: prod, cluster: {server: %q}}\n", credentialURL, validURL),
			want: duplicate("NamedCluster into *map[string]*api.Cluster", "prod"),
		},
		{
			name: "two users of one name",
			content: fmt.Sprintf("users:\n- {name: admin, user: {token: %s}}\n"+
				"- {name: admin, user: {username: %s, password: %s}}\n", fakePass, fakeUser, fakePass),
			want: duplicate("NamedAuthInfo into *map[string]*api.AuthInfo", "admin"),
		},
		{
			name: "two contexts of one name",
			content: fmt.Sprintf("contexts:\n- {name: dev, context: {user: %s}}\n"+
				"- {name: dev, context: {namespace: %s}}\n", fakeUser, fakePass),
			want: duplicate("NamedContext into *map[string]*api.Context", "dev"),
		},
		{
			// The list is printed as bytes, so only the exact text shows it is gone.
			name: "two extensions of one name",
			content: "preferences:\n  extensions:\n  - {name: ext, extension: {key: " + fakePass + "}}\n" +
				"  - {name: ext, extension: {key: " + fakePass + "}}\n",
			want: duplicate("NamedExtension into *map[string]runtime.Object", "ext"),
		},
		{
			name:    "apiVersion without a version, which quotes the file",
			content: "apiVersion: v1/\n" + user + "token: " + fakePass + "\n",
			want:    "Object 'apiVersion' is missing",
		},
		{
			name:    "a quoted file that holds another marker",
			content: "apiVersion: v1/\n# " + fakePass + " anchor '\" in list: \n",
			want:    "Object 'apiVersion' is missing",
		},
		{
			name:    "a map as a key",
			content: user + "? {token: " + fakePass + "}\n    : x\n",
			want:    "yaml: invalid map key",
		},
		{
			name:    "a null key",
			content: user + "~: " + fakePass + "\n",
			want:    "unsupported map key",
		},
		{
			name:    "a password that starts with *",
			content: user + "password: *" + fakePass + "\n",
			want:    "yaml: unknown anchor",
		},
		{
			name:    "a password that starts with a tag",
			content: user + "password: !!int " + fakePass + "\n",
			want:    "yaml: cannot decode",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFile(t, tc.content)
			want := `failed to build kubeconfig: error loading config file "` + path + `": ` + tc.want
			_, loadErr := newClientConfig(path, "").RawConfig()
			require.ErrorContains(t, loadErr, tc.want, "client-go no longer says this")

			_, connectErr := Connect(path, "")
			_, configErr := buildRESTConfig(newClientConfig(path, ""))

			for _, err := range []error{connectErr, configErr} {
				require.EqualError(t, err, want)
				for _, message := range messages(err) {
					assert.NotContains(t, message, fakeUser)
					assert.NotContains(t, message, fakePass)
				}
			}
		})
	}
}

func TestConnect_LoadErrorsOfSeveralFiles(t *testing.T) {
	dumped := writeFile(t, "users:\n- {name: admin, user: {token: "+fakePass+"}}\n- {name: admin, user: {}}\n")
	plain := writeFile(t, "users: "+fakePass+"\n")
	t.Setenv("KUBECONFIG", dumped+string(os.PathListSeparator)+plain)

	_, err := Connect("", "")

	require.ErrorContains(t, err, `"`+dumped+`": error converting`)
	require.ErrorContains(t, err, `duplicate name "admin", error loading config file "`+plain+`": `)
	require.ErrorContains(t, err, "json: cannot unmarshal string into Go struct field Config.users")
	for _, message := range messages(err) {
		assert.NotContains(t, message, fakePass)
	}
}

func TestConnect_LoadErrorShowsThePathOnOneLine(t *testing.T) {
	const (
		name  = "gone\n::error::x"
		shown = `gone\n::error::x`
	)

	tests := []struct {
		name    string
		content string
		want    func(path string) string
	}{
		{
			name: "no such file",
			want: func(path string) string { return "stat " + path + ": no such file or directory" },
		},
		{
			name:    "a file that does not load",
			content: "users:\n- {name: admin, user: {token: " + fakePass + "}}\n- {name: admin, user: {}}\n",
			want: func(path string) string {
				return `error loading config file "` + path + `": error converting *[]NamedAuthInfo into *map[string]*api.AuthInfo: duplicate name "admin"`
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, name)
			if tc.content != "" {
				require.NoError(t, os.WriteFile(path, []byte(tc.content), 0o600))
			}

			_, err := Connect(path, "")

			require.EqualError(t, err, "failed to build kubeconfig: "+tc.want(filepath.Join(dir, shown)))
			for _, message := range messages(err) {
				assert.NotContains(t, message, "\n")
				assert.NotContains(t, message, fakePass)
			}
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
			name: "a value of the wrong type",
			path: func(t *testing.T) string {
				t.Helper()
				return writeFile(t, "users: none\n")
			},
			wants: []string{"failed to build kubeconfig: ", "cannot unmarshal string into Go struct field Config.users"},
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
			assert.Equal(t, errors.Is(want, fs.ErrNotExist), errors.Is(err, fs.ErrNotExist))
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
