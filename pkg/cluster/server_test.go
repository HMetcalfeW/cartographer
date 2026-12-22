package cluster

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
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

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

// handlerWait bounds how long a test handler blocks, so a broken client fails
// the test instead of hanging it.
const handlerWait = 3 * time.Second

// serverClient returns a client built by NewClient for a kubeconfig that points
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

	client, err := NewClient(file, "")
	require.NoError(t, err)
	return client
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

func TestFetchResources_ListsFirstTypeAloneThenTheRestConcurrently(t *testing.T) {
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

	_, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.False(t, overlap.Load(), "nothing else starts before the first list answers")
	assert.False(t, timedOut.Load(), "the other %d lists must be in flight at once", want-1)
}

func TestFetchResources_ResultsFollowTableOrder(t *testing.T) {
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

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.Equal(t, want, orderedNames(result), "the second type answers last but stays second")
}

// dropConnection answers with bytes that are not HTTP and closes, a transport
// failure that client-go does not retry.
func dropConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if !assert.NoError(t, err) {
		return
	}
	_, _ = conn.Write([]byte("garbage\r\n\r\n"))
	assert.NoError(t, conn.Close())
}

func TestFetchResources_DroppedConnectionSkipsOneType(t *testing.T) {
	tests := []struct {
		dropped string
		gvr     string
		listed  string
	}{
		{dropped: "secrets", gvr: "/v1, Resource=secrets", listed: "deployments"},
		{dropped: "deployments", gvr: "apps/v1, Resource=deployments", listed: "secrets"},
	}
	for _, tc := range tests {
		t.Run(tc.dropped, func(t *testing.T) {
			hook := captureLogs(t, log.InfoLevel)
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

			result, err := FetchResources(context.Background(), client, "default", false)
			require.NoError(t, err)
			assert.Equal(t, []string{"web"}, orderedNames(result))

			warns := entriesAt(hook, log.WarnLevel)
			require.Len(t, warns, 2)
			assert.Equal(t, "Failed to list resource type", warns[0].Message)
			assert.Equal(t, tc.gvr, warns[0].Data["gvr"])
			cause, ok := warns[0].Data["error"].(error)
			require.True(t, ok)
			assert.NotContains(t, cause.Error(), "http://", "the request URL is not logged")
			assert.Equal(t,
				"Graph is incomplete, skipped resource types: ["+tc.dropped+" (unreachable)]", warns[1].Message)
		})
	}
}

func TestFetchResources_ContinueTokenOnPageTwo(t *testing.T) {
	tests := []struct {
		name         string
		reason       string
		want         []string
		wantRequests []string
		wantWarns    int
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
			wantWarns:    2,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hook := captureLogs(t, log.InfoLevel)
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

			result, err := FetchResources(context.Background(), client, "default", false)
			require.NoError(t, err)
			assert.Equal(t, tc.want, orderedNames(result))

			mu.Lock()
			defer mu.Unlock()
			assert.Equal(t, tc.wantRequests, requests)

			warns := entriesAt(hook, log.WarnLevel)
			require.Len(t, warns, tc.wantWarns)
			if tc.wantWarns > 0 {
				assert.Contains(t, warns[1].Message, "deployments (410)")
			}
		})
	}
}

func TestFetchResources_UnauthorizedEverywhere(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
	_, client := newServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, http.StatusUnauthorized, "Unauthorized")
	})

	result, err := FetchResources(context.Background(), client, "default", false)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.True(t, apierrors.IsUnauthorized(err))
	assert.Contains(t, err.Error(), "failed to list any resource type (19 failed): failed to list deployments")
	assert.Empty(t, entriesAt(hook, log.WarnLevel))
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

func TestFetchResources_UnreachableServer(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
	server := httptest.NewServer(http.NotFoundHandler())
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := &countingClient{Interface: serverClient(t, server.URL)}
	server.Close()

	result, err := FetchResources(context.Background(), client, "default", false)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Equal(t, int32(1), client.lists.Load(), "a server that cannot be dialled is tried once")
	assert.Contains(t, err.Error(), "cannot reach API server "+u.Host+": ")
	assert.NotContains(t, err.Error(), "/api")
	assert.Empty(t, entriesAt(hook, log.WarnLevel))
}

func TestFetchResources_CancelWhileListing(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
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

	result, err := FetchResources(ctx, client, "default", false)
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, result)
	assert.Empty(t, entriesAt(hook, log.WarnLevel))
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

func TestFetchResources_CredentialPlugin(t *testing.T) {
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
			hook := captureLogs(t, log.InfoLevel)
			var requests atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				writeList(w, "")
			}))
			t.Cleanup(server.Close)
			client, runs := execPluginClient(t, server, tc.exitCode)

			_, err := FetchResources(context.Background(), client, "default", false)

			assert.Equal(t, 1, runs())
			assert.Equal(t, tc.wantRequests, requests.Load())
			assert.Empty(t, entriesAt(hook, log.WarnLevel))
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

func TestFetchResources_UnreachableProxy(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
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

	result, err := FetchResources(context.Background(), client, "default", false)
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Equal(t, int32(1), client.lists.Load(), "a proxy that cannot be dialled is tried once")
	assert.Contains(t, err.Error(), "cannot reach API server 127.0.0.1:1: proxyconnect tcp: ")
	assert.Empty(t, entriesAt(hook, log.WarnLevel))
}
