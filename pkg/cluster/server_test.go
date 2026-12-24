package cluster

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
)

// handlerWait bounds how long a test handler blocks, so a broken client fails
// the test instead of hanging it.
const handlerWait = 3 * time.Second

// serverClient returns a client built by Connect for a kubeconfig that points
// at serverURL, which must be a loopback test server.
func serverClient(t *testing.T, serverURL string) dynamic.Interface {
	t.Helper()
	return kubeconfigClient(t, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: %s
contexts:
- name: test
  context:
    cluster: test-cluster
current-context: test
`, serverURL))
}

func kubeconfigClient(t *testing.T, kubeconfig string) dynamic.Interface {
	t.Helper()
	file := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(file, []byte(kubeconfig), 0o600))
	t.Setenv("KUBECONFIG", file)

	conn, err := Connect(file, "")
	require.NoError(t, err)
	return conn.Client
}

// newServer starts an API server stub and returns its host and a client for it.
func newServer(t *testing.T, handler http.HandlerFunc) (string, dynamic.Interface) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", u.Hostname())
	return u.Host, serverClient(t, server.URL)
}

func writeJSON(w http.ResponseWriter, code int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func writeList(w http.ResponseWriter, continueToken string, names ...string) {
	items := make([]any, len(names))
	for i, name := range names {
		items[i] = makeObj("v1", "Object", "default", name).Object
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apiVersion": "v1",
		"kind":       "List",
		"metadata":   map[string]any{"continue": continueToken},
		"items":      items,
	})
}

func writeStatus(w http.ResponseWriter, code int, reason string) {
	writeJSON(w, code, map[string]any{
		"apiVersion": "v1",
		"kind":       "Status",
		"status":     "Failure",
		"message":    reason,
		"reason":     reason,
		"code":       code,
	})
}

func orderedNames(objs []*unstructured.Unstructured) []string {
	names := make([]string, len(objs))
	for i, obj := range objs {
		names[i] = obj.GetName()
	}
	return names
}

// tableResources is what namespace mode lists, in table order.
func tableResources() []string {
	var out []string
	for _, rt := range supportedResources {
		if !rt.clusterScoped || rt.namespaceSubjects {
			out = append(out, rt.gvr.Resource)
		}
	}
	return out
}

func TestFetch_ListsFirstTypeAloneThenTheRestConcurrently(t *testing.T) {
	resources := tableResources()
	want := int32(len(resources))
	var (
		arrived  atomic.Int32
		overlap  atomic.Bool
		timedOut atomic.Bool
		release  = make(chan struct{})
		once     sync.Once
	)
	open := func() { once.Do(func() { close(release) }) }
	_, client := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := arrived.Add(1)
		if path.Base(r.URL.Path) == resources[0] {
			// Give any list wrongly started alongside the first time to arrive.
			time.Sleep(100 * time.Millisecond)
			overlap.Store(arrived.Load() != 1)
			writeList(w, "")
			return
		}
		if n == want {
			open()
		}
		select {
		case <-release:
		case <-time.After(handlerWait):
			timedOut.Store(true)
			open()
		}
		writeList(w, "")
	})

	_, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.False(t, overlap.Load(), "nothing else starts before the first list answers")
	assert.False(t, timedOut.Load(), "the other %d lists must be in flight at once", want-1)
}

func TestFetch_ResultsFollowTableOrder(t *testing.T) {
	resources := tableResources()
	// ClusterRoleBindings without a matching subject are dropped in namespace mode.
	var want []string
	for _, r := range resources {
		if r != "clusterrolebindings" {
			want = append(want, r)
		}
	}

	var others sync.WaitGroup
	others.Add(len(resources) - 2)
	_, client := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		resource := path.Base(r.URL.Path)
		if resource != resources[1] {
			writeList(w, "", resource)
			if resource != resources[0] {
				others.Done()
			}
			return
		}
		done := make(chan struct{})
		go func() {
			others.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(handlerWait):
		}
		writeList(w, "", resource)
	})

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.Equal(t, want, orderedNames(result), "the second type answers last but stays second")
}

// dropConnection answers with bytes that are not HTTP and closes, a transport
// failure that client-go does not retry.
func dropConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if !assert.NoError(t, err) { //nolint:testifylint // require must not be called from a handler
		return
	}
	_, _ = conn.Write([]byte("garbage\r\n\r\n"))
	assert.NoError(t, conn.Close())
}

func TestFetch_DroppedConnectionSkipsOneType(t *testing.T) {
	tests := []struct {
		dropped string
		kind    schema.GroupKind
		listed  string
	}{
		{dropped: "secrets", kind: kind("", "Secret"), listed: "deployments"},
		{dropped: "deployments", kind: kind("apps", "Deployment"), listed: "secrets"},
	}
	for _, tc := range tests {
		t.Run(tc.dropped, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelInfo)
			_, client := newServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch path.Base(r.URL.Path) {
				case tc.dropped:
					dropConnection(t, w)
				case tc.listed:
					writeList(w, "", "web")
				default:
					writeList(w, "")
				}
			})

			result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
			require.NoError(t, err)
			assert.Equal(t, []string{"web"}, orderedNames(result.Objects))
			require.Len(t, result.Skipped, 1)
			skipped := result.Skipped[0]
			assert.Equal(t, tc.kind, skipped.Kind)
			assert.Equal(t, "unreachable", skipped.Reason)
			require.Error(t, skipped.Err)
			assert.NotContains(t, skipped.Err.Error(), "http://", "the request URL is left out")
			assert.Empty(t, logs.At(slog.LevelWarn))
		})
	}
}

func TestFetch_ContinueTokenOnPageTwo(t *testing.T) {
	tests := []struct {
		name         string
		reason       string
		want         []string
		wantRequests []string
		wantSkipped  []string
	}{
		{
			name:         "expired token falls back to a full list",
			reason:       "Expired",
			want:         []string{"first", "second"},
			wantRequests: []string{"limit=500", "continue=page-2&limit=500", ""},
		},
		{
			name:         "any other 410 skips the type",
			reason:       "Gone",
			want:         []string{},
			wantRequests: []string{"limit=500", "continue=page-2&limit=500"},
			wantSkipped:  []string{"Deployment 410"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu       sync.Mutex
				requests []string
			)
			_, client := newServer(t, func(w http.ResponseWriter, r *http.Request) {
				if path.Base(r.URL.Path) != "deployments" {
					writeList(w, "")
					return
				}
				query := r.URL.Query()
				query.Del("timeout")
				mu.Lock()
				requests = append(requests, query.Encode())
				mu.Unlock()
				switch {
				case r.URL.Query().Get("continue") != "":
					writeStatus(w, http.StatusGone, tc.reason)
				case r.URL.Query().Get("limit") != "":
					writeList(w, "page-2", "first")
				default:
					writeList(w, "", "first", "second")
				}
			})

			result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
			require.NoError(t, err)
			assert.Equal(t, tc.want, orderedNames(result.Objects))
			var skipped []string
			for _, s := range result.Skipped {
				skipped = append(skipped, s.Kind.Kind+" "+s.Reason)
				require.Error(t, s.Err)
			}
			assert.Equal(t, tc.wantSkipped, skipped)

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.wantRequests, requests)
		})
	}
}

func TestFetch_UnauthorizedEverywhere(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelInfo)
	_, client := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusUnauthorized, "Unauthorized")
	})

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.Error(t, err)
	assert.Nil(t, result)
	assert.True(t, apierrors.IsUnauthorized(err))
	assert.Contains(t, err.Error(), "failed to list any resource type (19 failed): failed to list deployments")
	assert.Empty(t, logs.At(slog.LevelWarn))
}

// countingClient counts the types a run tries to list.
type countingClient struct {
	dynamic.Interface
	lists atomic.Int32
}

func (c *countingClient) Resource(gvr schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	c.lists.Add(1)
	return c.Interface.Resource(gvr)
}

func TestFetch_UnreachableServer(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelInfo)
	server := httptest.NewServer(http.NotFoundHandler())
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := &countingClient{Interface: serverClient(t, server.URL)}
	server.Close()

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Equal(t, int32(1), client.lists.Load(), "a server that cannot be dialled is tried once")
	assert.Contains(t, err.Error(), "cannot reach API server "+u.Host+": ")
	assert.NotContains(t, err.Error(), "/api")
	assert.Empty(t, logs.At(slog.LevelWarn))
}

func TestFetch_CancelWhileListing(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelInfo)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	_, client := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(handlerWait):
		}
		writeList(w, "")
	})

	result, err := fetchObjects(ctx, client, Options{Namespace: "default"})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, result)
	assert.Empty(t, logs.At(slog.LevelWarn))
}

// execPluginClient returns a client whose credentials come from a real exec
// plugin that records each run and exits with exitCode, and a count of its runs.
// client-go only uses plugins over TLS.
func execPluginClient(t *testing.T, server *httptest.Server, exitCode int) (dynamic.Interface, func() int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the credential plugin is a shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "plugin.sh")
	runs := filepath.Join(dir, "runs")
	require.NoError(t, os.WriteFile(script, []byte(`echo run >> "$1"
echo '{"apiVersion":"client.authentication.k8s.io/v1","kind":"ExecCredential","status":{"token":"not-a-real-token"}}'
exit "$2"
`), 0o600))
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})

	client := kubeconfigClient(t, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: %s
    certificate-authority-data: %s
users:
- name: test-user
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      interactiveMode: Never
      command: /bin/sh
      args: [%q, %q, "%d"]
contexts:
- name: test
  context:
    cluster: test-cluster
    user: test-user
current-context: test
`, server.URL, base64.StdEncoding.EncodeToString(ca), script, runs, exitCode))

	return client, func() int {
		data, err := os.ReadFile(runs)
		require.NoError(t, err)
		return strings.Count(string(data), "\n")
	}
}

func TestFetch_CredentialPlugin(t *testing.T) {
	tests := []struct {
		name         string
		exitCode     int
		wantRequests int32
	}{
		{name: "a failing plugin runs once", exitCode: 1, wantRequests: 0},
		{name: "a working plugin runs once", exitCode: 0, wantRequests: 19},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelInfo)
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				writeList(w, "")
			}))
			t.Cleanup(server.Close)
			client, runs := execPluginClient(t, server, tc.exitCode)

			_, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})

			assert.Equal(t, 1, runs())
			assert.Equal(t, tc.wantRequests, requests.Load())
			assert.Empty(t, logs.At(slog.LevelWarn))
			if tc.exitCode == 0 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			u, parseErr := url.Parse(server.URL)
			require.NoError(t, parseErr)
			assert.Contains(t, err.Error(), "cannot reach API server "+u.Host+": getting credentials: ")
		})
	}
}

func TestFetch_UnreachableProxy(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelInfo)
	proxy := httptest.NewServer(http.NotFoundHandler())
	proxyURL := proxy.URL
	proxy.Close()
	// Go takes no proxy for loopback addresses from the environment, but always
	// uses the kubeconfig's proxy-url.
	client := &countingClient{Interface: kubeconfigClient(t, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:1
    proxy-url: %s
contexts:
- name: test
  context:
    cluster: test-cluster
current-context: test
`, proxyURL))}

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Equal(t, int32(1), client.lists.Load(), "a proxy that cannot be dialled is tried once")
	assert.Contains(t, err.Error(), "cannot reach API server 127.0.0.1:1: proxyconnect tcp: ")
	assert.Empty(t, logs.At(slog.LevelWarn))
}
