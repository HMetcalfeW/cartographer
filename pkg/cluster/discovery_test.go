package cluster

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
)

const (
	certManager = "cert-manager.io"
	acme        = "acme.cert-manager.io"
	argo        = "argoproj.io"
	gatewayAPI  = "gateway.networking.k8s.io"
	knativeNet  = "networking.internal.knative.dev"
	knative     = "serving.knative.dev"

	// aggregated is written out so that a change to what is asked for shows.
	aggregated = "application/json;g=apidiscovery.k8s.io;v=v2;as=APIGroupDiscoveryList," +
		"application/json;g=apidiscovery.k8s.io;v=v2beta1;as=APIGroupDiscoveryList,application/json"

	// coreDiscovery and groupDiscovery are the answers to /api and /apis, as a
	// server with cert-manager, Argo Rollouts, Knative and the Gateway API
	// writes them, cut to what the tests ask about. The groups are not sorted.
	coreDiscovery = `{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","metadata":{},"items":[
{"metadata":{"creationTimestamp":null},"versions":[{"version":"v1","freshness":"Current","resources":[
{"resource":"bindings","responseKind":{"group":"","version":"","kind":"Binding"},"scope":"Namespaced",
 "singularResource":"binding","verbs":["create"]},
{"resource":"events","responseKind":{"group":"","version":"","kind":"Event"},"scope":"Namespaced",
 "singularResource":"event","verbs":["get","list","watch"]},
{"resource":"namespaces","responseKind":{"group":"","version":"","kind":"Namespace"},"scope":"Cluster",
 "singularResource":"namespace","verbs":["get","list"],"subresources":[{"subresource":"finalize",
 "responseKind":{"group":"","version":"","kind":"Namespace"},"verbs":["update"]}]},
{"resource":"secrets","responseKind":{"group":"","version":"","kind":"Secret"},"scope":"Namespaced",
 "singularResource":"secret","verbs":["get","list"]},
{"resource":"services","responseKind":{"group":"","version":"","kind":"Service"},"scope":"Namespaced",
 "singularResource":"service","verbs":["get","list"]}
]}]}]}`

	groupDiscovery = `{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","metadata":{},"items":[
{"metadata":{"name":"apps"},"versions":[{"version":"v1","resources":[
{"resource":"deployments","responseKind":{"group":"apps","version":"v1","kind":"Deployment"},"scope":"Namespaced",
 "verbs":["get","list"]}]}]},
{"metadata":{"name":"cert-manager.io"},"versions":[
{"version":"v1","resources":[
{"resource":"issuers","responseKind":{"group":"cert-manager.io","version":"v1","kind":"Issuer"},
 "scope":"Namespaced","singularResource":"issuer","verbs":["delete","get","list","watch"]},
{"resource":"clusterissuers","responseKind":{"group":"cert-manager.io","version":"v1","kind":"ClusterIssuer"},
 "scope":"Cluster","singularResource":"clusterissuer","verbs":["get","list"]},
{"resource":"certificates","responseKind":{"group":"cert-manager.io","version":"v1","kind":"Certificate"},
 "scope":"Namespaced","singularResource":"certificate","verbs":["get","list"],"shortNames":["cert"],
 "subresources":[{"subresource":"status",
 "responseKind":{"group":"cert-manager.io","version":"v1","kind":"Certificate"},"verbs":["get"]}]}]},
{"version":"v1alpha2","resources":[
{"resource":"certificates","responseKind":{"group":"cert-manager.io","version":"v1alpha2","kind":"Certificate"},
 "scope":"Namespaced","verbs":["get","list"]},
{"resource":"certificaterequests",
 "responseKind":{"group":"cert-manager.io","version":"v1alpha2","kind":"CertificateRequest"},
 "scope":"Namespaced","verbs":["get","list"]}]}]},
{"metadata":{"name":"acme.cert-manager.io"},"versions":[
{"version":"v1","resources":[
{"resource":"orders","responseKind":{"group":"acme.cert-manager.io","version":"v1","kind":"Order"},
 "scope":"Namespaced","verbs":["get"]}]},
{"version":"v1beta1","resources":[
{"resource":"orders","responseKind":{"group":"acme.cert-manager.io","version":"v1beta1","kind":"Order"},
 "scope":"Namespaced","verbs":["get","list"]}]}]},
{"metadata":{"name":"argoproj.io"},"versions":[{"version":"v1alpha1","resources":[
{"resource":"rollouts","responseKind":{"group":"argoproj.io","version":"v1alpha1","kind":"Rollout"},
 "scope":"Namespaced","singularResource":"rollout","verbs":["get","list"],"subresources":[
 {"subresource":"scale","responseKind":{"group":"autoscaling","version":"v1","kind":"Scale"},
  "verbs":["get","list"]}]}]}]},
{"metadata":{"name":"gateway.networking.k8s.io"},"versions":[{"version":"v1","resources":[
{"resource":"gateways","responseKind":{"group":"gateway.networking.k8s.io","version":"v1","kind":"Gateway"},
 "scope":"Namespaced","verbs":["get","list"]}]}]},
{"metadata":{"name":"authentication.k8s.io"},"versions":[{"version":"v1","resources":[
{"resource":"tokenreviews","responseKind":{"group":"authentication.k8s.io","version":"v1","kind":"TokenReview"},
 "scope":"Cluster","verbs":["create"]}]}]},
{"metadata":{"name":"networking.internal.knative.dev"},"versions":[{"version":"v1alpha1","resources":[
{"resource":"certificates",
 "responseKind":{"group":"networking.internal.knative.dev","version":"v1alpha1","kind":"Certificate"},
 "scope":"Namespaced","verbs":["get","list"]}]}]},
{"metadata":{"name":"serving.knative.dev"},"versions":[{"version":"v1","resources":[
{"resource":"services","responseKind":{"group":"serving.knative.dev","version":"v1","kind":"Service"},
 "scope":"Namespaced","verbs":["get","list"]}]}]}
]}`
)

var (
	// namespaceLists and clusterLists are what a fetch without Kinds asks for,
	// written out in table order.
	namespaceLists = []string{
		"/apis/apps/v1/namespaces/default/deployments",
		"/apis/apps/v1/namespaces/default/daemonsets",
		"/apis/apps/v1/namespaces/default/statefulsets",
		"/apis/apps/v1/namespaces/default/replicasets",
		"/apis/batch/v1/namespaces/default/jobs",
		"/apis/batch/v1/namespaces/default/cronjobs",
		"/api/v1/namespaces/default/pods",
		"/api/v1/namespaces/default/services",
		"/apis/networking.k8s.io/v1/namespaces/default/ingresses",
		"/apis/networking.k8s.io/v1/namespaces/default/networkpolicies",
		"/api/v1/namespaces/default/configmaps",
		"/api/v1/namespaces/default/secrets",
		"/api/v1/namespaces/default/persistentvolumeclaims",
		"/apis/rbac.authorization.k8s.io/v1/namespaces/default/roles",
		"/apis/rbac.authorization.k8s.io/v1/namespaces/default/rolebindings",
		"/apis/rbac.authorization.k8s.io/v1/clusterrolebindings",
		"/api/v1/namespaces/default/serviceaccounts",
		"/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers",
		"/apis/policy/v1/namespaces/default/poddisruptionbudgets",
		"/apis/resource.k8s.io/v1/namespaces/default/resourceclaims",
		"/apis/resource.k8s.io/v1/namespaces/default/resourceclaimtemplates",
	}
	clusterLists = []string{
		"/apis/apps/v1/deployments",
		"/apis/apps/v1/daemonsets",
		"/apis/apps/v1/statefulsets",
		"/apis/apps/v1/replicasets",
		"/apis/batch/v1/jobs",
		"/apis/batch/v1/cronjobs",
		"/api/v1/pods",
		"/api/v1/services",
		"/apis/networking.k8s.io/v1/ingresses",
		"/apis/networking.k8s.io/v1/networkpolicies",
		"/api/v1/configmaps",
		"/api/v1/secrets",
		"/api/v1/persistentvolumeclaims",
		"/api/v1/persistentvolumes",
		"/apis/storage.k8s.io/v1/storageclasses",
		"/apis/networking.k8s.io/v1/ingressclasses",
		"/apis/scheduling.k8s.io/v1/priorityclasses",
		"/apis/storage.k8s.io/v1/volumeattributesclasses",
		"/apis/rbac.authorization.k8s.io/v1/roles",
		"/apis/rbac.authorization.k8s.io/v1/clusterroles",
		"/apis/rbac.authorization.k8s.io/v1/rolebindings",
		"/apis/rbac.authorization.k8s.io/v1/clusterrolebindings",
		"/api/v1/serviceaccounts",
		"/apis/autoscaling/v2/horizontalpodautoscalers",
		"/apis/policy/v1/poddisruptionbudgets",
		"/apis/resource.k8s.io/v1/resourceclaims",
		"/apis/resource.k8s.io/v1/resourceclaimtemplates",
	}
)

type apiRequest struct {
	path, query, accept, authorization, userAgent string
}

// apiServer answers discovery with the documents above and every list with one
// object named by the path that was asked for, unless replies has the path.
type apiServer struct {
	replies map[string]http.HandlerFunc

	mu   sync.Mutex
	seen []apiRequest
}

func (s *apiServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.seen = append(s.seen, apiRequest{
		path:          r.URL.Path,
		query:         r.URL.RawQuery,
		accept:        r.Header.Get("Accept"),
		authorization: r.Header.Get("Authorization"),
		userAgent:     r.Header.Get("User-Agent"),
	})
	s.mu.Unlock()

	if reply, ok := s.replies[r.URL.Path]; ok {
		reply(w, r)
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/api"):
		writeRaw(coreDiscovery)(w, r)
	case strings.HasSuffix(r.URL.Path, "/apis"):
		writeRaw(groupDiscovery)(w, r)
	default:
		writeList(w, "", r.URL.Path)
	}
}

func (s *apiServer) requests() []apiRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

func (s *apiServer) paths() []string {
	var paths []string
	for _, r := range s.requests() {
		paths = append(paths, r.path)
	}
	return paths
}

// newAPIServer starts an apiServer and returns a Connection to it from Connect.
func newAPIServer(t *testing.T, replies map[string]http.HandlerFunc) (*apiServer, Connection) {
	t.Helper()
	api := &apiServer{replies: replies}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, connectTo(t, server.URL)
}

func connectTo(t *testing.T, serverURL string, extra ...string) Connection {
	t.Helper()
	conn, err := Connect(urlKubeconfig(t, serverURL, "", extra...), "")
	require.NoError(t, err)
	return conn
}

func writeRaw(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

func status(code int, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { writeStatus(w, code, message) }
}

func dropped(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, _ *http.Request) { dropConnection(t, w) }
}

func tableKinds(allNamespaces bool) []schema.GroupKind {
	var kinds []schema.GroupKind
	for _, rt := range supportedResources {
		if !rt.clusterScoped || allNamespaces || rt.namespaceSubjects {
			kinds = append(kinds, rt.groupKind())
		}
	}
	return kinds
}

// builtInObjects are the names that namespace mode reads from an apiServer. The
// binding it answers with has no subject in the namespace.
func builtInObjects() []string {
	return slices.DeleteFunc(slices.Clone(namespaceLists), func(path string) bool {
		return strings.HasSuffix(path, "/clusterrolebindings")
	})
}

func TestFetch_Kinds_NoneOutsideTheTableMakesTodaysRequests(t *testing.T) {
	const rbac = "rbac.authorization.k8s.io"
	kinds := []struct {
		name  string
		kinds []schema.GroupKind
	}{
		{name: "no kinds"},
		{name: "an empty list", kinds: []schema.GroupKind{}},
		{name: "a core kind", kinds: []schema.GroupKind{kind("", "Secret")}},
		{name: "a kind with its group", kinds: []schema.GroupKind{kind("apps", "Deployment")}},
		{name: "a kind without its group", kinds: []schema.GroupKind{kind("", "Deployment")}},
		// Knative serves a Service too; its group must be written to read it.
		{name: "a name that another group has", kinds: []schema.GroupKind{kind("", "Service")}},
		{name: "a kind that the mode does not list", kinds: []schema.GroupKind{
			kind(rbac, "ClusterRole"), kind("", "PersistentVolume"),
		}},
	}
	modes := []struct {
		name  string
		opts  Options
		lists []string
	}{
		{name: "one namespace", opts: Options{Namespace: "default"}, lists: namespaceLists},
		{name: "all namespaces", opts: Options{AllNamespaces: true}, lists: clusterLists},
	}
	for _, mode := range modes {
		for _, tc := range kinds {
			t.Run(mode.name+", "+tc.name, func(t *testing.T) {
				api, conn := newAPIServer(t, nil)
				opts := mode.opts
				opts.Kinds = tc.kinds

				result, err := Fetch(context.Background(), conn, opts)
				require.NoError(t, err)

				requests := api.requests()
				require.Len(t, requests, len(mode.lists))
				assert.Equal(t, mode.lists[0], requests[0].path, "the first type goes alone")
				assert.ElementsMatch(t, mode.lists, api.paths())
				for _, r := range requests {
					assert.Equal(t, "limit=500&timeout=1m0s", r.query, r.path)
					assert.Equal(t, "application/json", r.accept, r.path)
				}
				assert.Equal(t, tableKinds(opts.AllNamespaces), result.Listed)
				assert.Nil(t, result.ClusterScoped)
				assert.Nil(t, result.Discovery)
				assert.Nil(t, result.Skipped)
			})
		}
	}
}

func TestFetch_Kinds_FoundAndListed(t *testing.T) {
	const (
		certificates = "/apis/cert-manager.io/v1/namespaces/default/certificates"
		knativeCerts = "/apis/networking.internal.knative.dev/v1alpha1/namespaces/default/certificates"
	)
	tests := []struct {
		name          string
		all           bool
		kinds         []schema.GroupKind
		lists         []string
		listed        []schema.GroupKind
		clusterScoped []schema.GroupKind
	}{
		{
			name:   "with a group, in the preferred version",
			kinds:  []schema.GroupKind{kind(certManager, "Certificate")},
			lists:  []string{certificates},
			listed: []schema.GroupKind{kind(certManager, "Certificate")},
		},
		{
			name:   "without a group, in one group",
			kinds:  []schema.GroupKind{kind("", "Rollout")},
			lists:  []string{"/apis/argoproj.io/v1alpha1/namespaces/default/rollouts"},
			listed: []schema.GroupKind{kind(argo, "Rollout")},
		},
		{
			name:   "without a group, in two groups",
			kinds:  []schema.GroupKind{kind("", "Certificate")},
			lists:  []string{certificates, knativeCerts},
			listed: []schema.GroupKind{kind(certManager, "Certificate"), kind(knativeNet, "Certificate")},
		},
		{
			name: "named with a group, without one and twice",
			kinds: []schema.GroupKind{
				kind(certManager, "Certificate"), kind("", "Certificate"), kind(certManager, "Certificate"),
			},
			lists:  []string{certificates, knativeCerts},
			listed: []schema.GroupKind{kind(certManager, "Certificate"), kind(knativeNet, "Certificate")},
		},
		{
			name:   "only in the second version",
			kinds:  []schema.GroupKind{kind(certManager, "CertificateRequest")},
			lists:  []string{"/apis/cert-manager.io/v1alpha2/namespaces/default/certificaterequests"},
			listed: []schema.GroupKind{kind(certManager, "CertificateRequest")},
		},
		{
			name:   "listed only by the second version",
			kinds:  []schema.GroupKind{kind("", "Order")},
			lists:  []string{"/apis/acme.cert-manager.io/v1beta1/namespaces/default/orders"},
			listed: []schema.GroupKind{kind(acme, "Order")},
		},
		{
			name:   "the resource name of the server",
			kinds:  []schema.GroupKind{kind(gatewayAPI, "Gateway")},
			lists:  []string{"/apis/gateway.networking.k8s.io/v1/namespaces/default/gateways"},
			listed: []schema.GroupKind{kind(gatewayAPI, "Gateway")},
		},
		{
			name:   "a built-in name in another group",
			kinds:  []schema.GroupKind{kind(knative, "Service")},
			lists:  []string{"/apis/serving.knative.dev/v1/namespaces/default/services"},
			listed: []schema.GroupKind{kind(knative, "Service")},
		},
		{
			name:   "a core kind outside the table",
			kinds:  []schema.GroupKind{kind("", "Event")},
			lists:  []string{"/api/v1/namespaces/default/events"},
			listed: []schema.GroupKind{kind("", "Event")},
		},
		{
			name:   "namespaced, in all namespaces",
			all:    true,
			kinds:  []schema.GroupKind{kind(certManager, "Issuer")},
			lists:  []string{"/apis/cert-manager.io/v1/issuers"},
			listed: []schema.GroupKind{kind(certManager, "Issuer")},
		},
		{
			name:  "cluster-scoped, in all namespaces",
			all:   true,
			kinds: []schema.GroupKind{kind("", "Namespace"), kind("", "ClusterIssuer")},
			lists: []string{"/api/v1/namespaces", "/apis/cert-manager.io/v1/clusterissuers"},
			listed: []schema.GroupKind{
				kind("", "Namespace"), kind(certManager, "ClusterIssuer"),
			},
			clusterScoped: []schema.GroupKind{
				kind("", "Namespace"), kind(certManager, "ClusterIssuer"),
			},
		},
		{
			name:  "cluster-scoped, in one namespace",
			kinds: []schema.GroupKind{kind("", "Namespace"), kind(certManager, "ClusterIssuer")},
			clusterScoped: []schema.GroupKind{
				kind("", "Namespace"), kind(certManager, "ClusterIssuer"),
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, nil)
			opts := Options{Namespace: "default", Kinds: tc.kinds}
			builtIn, objects := namespaceLists, builtInObjects()
			if tc.all {
				opts = Options{AllNamespaces: true, Kinds: tc.kinds}
				builtIn, objects = clusterLists, clusterLists
			}

			result, err := Fetch(context.Background(), conn, opts)
			require.NoError(t, err)

			want := slices.Concat(builtIn, []string{"/api", "/apis"}, tc.lists)
			assert.ElementsMatch(t, want, api.paths())
			assert.Equal(t, slices.Concat(objects, tc.lists), orderedNames(result.Objects))
			assert.Equal(t, slices.Concat(tableKinds(tc.all), tc.listed), result.Listed)
			assert.Equal(t, tc.clusterScoped, result.ClusterScoped)
			assert.Nil(t, result.Discovery)
			assert.Nil(t, result.Skipped)
		})
	}
}

func TestFetch_Kinds_ReadOverTwoPagesInOrder(t *testing.T) {
	const certificates = "/apis/cert-manager.io/v1/namespaces/default/certificates"
	_, conn := newAPIServer(t, map[string]http.HandlerFunc{
		certificates: func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("continue") == "" {
				writeList(w, "page-2", "first")
				return
			}
			writeList(w, "", "second")
		},
		// The first of the found kinds answers last and stays first.
		"/apis/argoproj.io/v1alpha1/namespaces/default/rollouts": func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(100 * time.Millisecond)
			writeList(w, "", "rollout")
		},
		"/apis/cert-manager.io/v1/namespaces/default/issuers": func(w http.ResponseWriter, _ *http.Request) {
			writeList(w, "", "issuer")
		},
	})

	result, err := Fetch(context.Background(), conn, Options{Namespace: "default", Kinds: []schema.GroupKind{
		kind("", "Issuer"), kind("", "Rollout"), kind(certManager, "Certificate"),
	}})
	require.NoError(t, err)

	assert.Equal(t, slices.Concat(builtInObjects(), []string{"rollout", "first", "second", "issuer"}),
		orderedNames(result.Objects))
	assert.Equal(t, slices.Concat(tableKinds(false), []schema.GroupKind{
		kind(argo, "Rollout"), kind(certManager, "Certificate"), kind(certManager, "Issuer"),
	}), result.Listed)
}

func TestFetch_Kinds_TwoDiscoveryRequests(t *testing.T) {
	twenty := []schema.GroupKind{
		kind("", "Certificate"), kind("", "Issuer"), kind("", "ClusterIssuer"), kind("", "Rollout"),
		kind("", "Order"), kind("", "Gateway"), kind("", "Namespace"), kind("", "Event"),
	}
	for i := len(twenty); i < 20; i++ {
		twenty = append(twenty, kind("", fmt.Sprintf("Kind%d", i)))
	}
	tests := []struct {
		name  string
		kinds []schema.GroupKind
	}{
		{name: "for one kind", kinds: twenty[:1]},
		{name: "for twenty kinds", kinds: twenty},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, nil)

			_, err := Fetch(context.Background(), conn, Options{AllNamespaces: true, Kinds: tc.kinds})
			require.NoError(t, err)

			requests := api.requests()
			require.Greater(t, len(requests), 3)
			assert.Equal(t, clusterLists[0], requests[0].path, "discovery waits for the first list")
			for i, path := range []string{"/api", "/apis"} {
				assert.Equal(t, path, requests[i+1].path)
				assert.Equal(t, aggregated, requests[i+1].accept)
				assert.Equal(t, "timeout=1m0s", requests[i+1].query)
			}
			for _, r := range requests[3:] {
				assert.NotContains(t, []string{"/api", "/apis"}, r.path)
			}
		})
	}
}

func TestFetch_Kinds_NotServed(t *testing.T) {
	tests := []struct {
		name string
		kind schema.GroupKind
	}{
		{name: "a kind that no document has", kind: kind("", "Widget")},
		{name: "a group that no document has", kind: kind("example.com", "Certificate")},
		{name: "another group than the kind's", kind: kind(argo, "Certificate")},
		{name: "a glob is a name", kind: kind("", "*")},
		{name: "a resource without list", kind: kind("", "TokenReview")},
		{name: "a core resource without list", kind: kind("", "Binding")},
		{name: "a kind that only a subresource returns", kind: kind("", "Scale")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, nil)

			result, err := Fetch(context.Background(), conn,
				Options{Namespace: "default", Kinds: []schema.GroupKind{tc.kind}})
			require.NoError(t, err)

			assert.ElementsMatch(t, slices.Concat(namespaceLists, []string{"/api", "/apis"}), api.paths())
			assert.Equal(t, tableKinds(false), result.Listed)
			assert.Nil(t, result.ClusterScoped)
			assert.Nil(t, result.Skipped)
			assert.Nil(t, result.Discovery)
		})
	}
}

func TestFetch_Kinds_ListFails(t *testing.T) {
	const gateways = "/apis/gateway.networking.k8s.io/v1/namespaces/default/gateways"
	skipped := Skipped{
		Kind:     kind(gatewayAPI, "Gateway"),
		Resource: schema.GroupResource{Group: gatewayAPI, Resource: "gateways"},
	}
	tests := []struct {
		name    string
		reply   func(t *testing.T) http.HandlerFunc
		reason  string
		wantErr bool
	}{
		{
			name:   "forbidden",
			reply:  func(*testing.T) http.HandlerFunc { return status(http.StatusForbidden, "Forbidden") },
			reason: "forbidden",
		},
		{
			name:    "unavailable",
			reply:   func(*testing.T) http.HandlerFunc { return status(http.StatusServiceUnavailable, "down") },
			reason:  "503",
			wantErr: true,
		},
		{name: "dropped connection", reply: dropped, reason: "unreachable", wantErr: true},
		{
			name:    "not found, though discovery lists it",
			reply:   func(*testing.T) http.HandlerFunc { return status(http.StatusNotFound, "NotFound") },
			reason:  "404",
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelInfo)
			_, conn := newAPIServer(t, map[string]http.HandlerFunc{gateways: tc.reply(t)})

			result, err := Fetch(context.Background(), conn,
				Options{Namespace: "default", Kinds: []schema.GroupKind{kind("", "Gateway")}})
			require.NoError(t, err)

			assert.Equal(t, builtInObjects(), orderedNames(result.Objects))
			assert.Equal(t, tableKinds(false), result.Listed)
			assert.Nil(t, result.Discovery)
			assert.Empty(t, logs.At(slog.LevelWarn))
			require.Len(t, result.Skipped, 1)
			got := result.Skipped[0]
			if tc.wantErr {
				require.Error(t, got.Err)
				assert.NotContains(t, got.Err.Error(), "http://", "the request URL is left out")
			} else {
				require.NoError(t, got.Err)
			}
			want := skipped
			want.Reason, want.Err = tc.reason, got.Err
			assert.Equal(t, want, got)
		})
	}
}

func TestFetch_Kinds_DiscoveryFails(t *testing.T) {
	const unsupported = "no aggregated discovery, which needs Kubernetes 1.27 or newer"
	answer := func(body string) func(*testing.T) http.HandlerFunc {
		return func(*testing.T) http.HandlerFunc { return writeRaw(body) }
	}
	refuse := func(code int, message string) func(*testing.T) http.HandlerFunc {
		return func(*testing.T) http.HandlerFunc { return status(code, message) }
	}
	unavailable := func(fields string) func(*testing.T) http.HandlerFunc {
		return func(*testing.T) http.HandlerFunc {
			return reply(http.StatusServiceUnavailable, "application/json",
				`{"kind":"Status","apiVersion":"v1","status":"Failure",`+fields+`}`)
		}
	}
	tests := []struct {
		name   string
		reply  func(t *testing.T) http.HandlerFunc
		reason string
		err    string // empty for a nil Err
	}{
		{name: "forbidden", reply: refuse(http.StatusForbidden, "Refused"), reason: "forbidden"},
		{
			name: "unavailable", reply: refuse(http.StatusServiceUnavailable, "Refused"), reason: "503",
			err: "Refused",
		},
		{
			name: "not found", reply: refuse(http.StatusNotFound, "Refused"), reason: "404",
			err: "Refused",
		},
		{
			name: "a Status without a code", reply: unavailable(`"message":"etcd down"`),
			reason: "503", err: "etcd down",
		},
		{
			name: "a Status without a code or a message", reply: unavailable(`"message":""`),
			reason: "503", err: "503 Service Unavailable",
		},
		{
			name: "a Status with an empty message", reply: refuse(http.StatusBadGateway, ""),
			reason: "502", err: "502 Bad Gateway",
		},
		{name: "dropped connection", reply: dropped, reason: "unreachable", err: "malformed HTTP"},
		{
			name:   "an APIGroupList",
			reply:  answer(`{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"apps"}]}`),
			reason: "unsupported", err: unsupported,
		},
		{
			name:   "APIVersions",
			reply:  answer(`{"kind":"APIVersions","versions":["v1"]}`),
			reason: "unsupported", err: unsupported,
		},
		{
			name: "broken JSON", reply: answer(`{"kind":"APIGroupDiscoveryList","items":[`),
			reason: "unreadable", err: "the answer cannot be decoded",
		},
	}
	// Namespace is served by /api and Certificate by /apis, so that neither is
	// read from the document that was answered.
	kinds := []schema.GroupKind{kind("", "Namespace"), kind(certManager, "Certificate")}
	for _, path := range []string{"/api", "/apis"} {
		for _, tc := range tests {
			t.Run(tc.name+" on "+path, func(t *testing.T) {
				logs := logtest.Capture(t, slog.LevelInfo)
				api, conn := newAPIServer(t, map[string]http.HandlerFunc{path: tc.reply(t)})

				result, err := Fetch(context.Background(), conn, Options{AllNamespaces: true, Kinds: kinds})
				require.NoError(t, err)

				asked := slices.DeleteFunc(api.paths(), func(p string) bool {
					return p == "/api" || p == "/apis"
				})
				assert.ElementsMatch(t, clusterLists, asked, "no custom kind is asked for")
				assert.Equal(t, clusterLists, orderedNames(result.Objects))
				assert.Equal(t, tableKinds(true), result.Listed)
				assert.Nil(t, result.ClusterScoped)
				assert.Nil(t, result.Skipped)
				assert.Empty(t, logs.At(slog.LevelWarn), "the caller reports it")

				require.NotNil(t, result.Discovery)
				assert.Equal(t, kinds, result.NotLookedUp)
				assert.Zero(t, result.Discovery.Kind)
				assert.Zero(t, result.Discovery.Resource)
				assert.Equal(t, tc.reason, result.Discovery.Reason)
				if tc.err == "" {
					assert.NoError(t, result.Discovery.Err)
					return
				}
				require.ErrorContains(t, result.Discovery.Err, tc.err)
				assert.NotContains(t, result.Discovery.Err.Error(), "http://")
			})
		}
	}
}

func TestFetch_Kinds_NoMessageNamesTheUser(t *testing.T) {
	const (
		gateways = "/apis/gateway.networking.k8s.io/v1/namespaces/default/gateways"
		refusal  = `User "someone" cannot get path`
	)
	text := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, refusal, code) }
	}
	tests := []struct {
		name  string
		path  string
		reply http.HandlerFunc
	}{
		{name: "discovery forbidden", path: "/apis", reply: status(http.StatusForbidden, refusal)},
		{name: "discovery forbidden in plain text", path: "/api", reply: text(http.StatusForbidden)},
		{
			name: "discovery forbidden without a code", path: "/apis",
			reply: reply(http.StatusForbidden, "application/json",
				`{"kind":"Status","apiVersion":"v1","status":"Failure","message":`+strconv.Quote(refusal)+`}`),
		},
		{name: "discovery unauthorized in plain text", path: "/api", reply: text(http.StatusUnauthorized)},
		{name: "discovery unavailable in plain text", path: "/apis", reply: text(http.StatusServiceUnavailable)},
		{name: "discovery dropped", path: "/api", reply: dropped(t)},
		{name: "list forbidden", path: gateways, reply: status(http.StatusForbidden, refusal)},
		{name: "list dropped", path: gateways, reply: dropped(t)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelDebug)
			server := httptest.NewServer(&apiServer{replies: map[string]http.HandlerFunc{tc.path: tc.reply}})
			t.Cleanup(server.Close)
			u, err := url.Parse(server.URL)
			require.NoError(t, err)
			u.User = url.UserPassword("alice", fakePass)

			result, err := Fetch(context.Background(), connectTo(t, u.String()),
				Options{Namespace: "default", Kinds: []schema.GroupKind{kind("", "Gateway")}})
			require.NoError(t, err)

			failed := result.Skipped
			if result.Discovery != nil {
				failed = append(failed, *result.Discovery)
			}
			require.Len(t, failed, 1)
			messages := []string{failed[0].Reason + " " + fmt.Sprint(failed[0].Err)}
			for _, record := range logs.Records() {
				messages = append(messages, record.String())
			}
			for _, message := range messages {
				for _, secret := range []string{"alice", "someone", fakePass} {
					assert.NotContains(t, message, secret)
				}
			}
		})
	}
}

func TestFetch_Kinds_NoDiscoveryWhenTheFirstListCannotBeDialled(t *testing.T) {
	api, conn := newAPIServer(t, nil)
	// The lists fail as they would against an address that cannot be dialled,
	// while discovery could still reach the server.
	client := newFakeClient()
	failList(client, "deployments", &url.Error{
		Op: "Get", URL: "https://api.example.test/", Err: &net.OpError{Op: "dial", Err: net.ErrClosed},
	})
	conn.Client = client

	_, err := Fetch(context.Background(), conn,
		Options{Namespace: "default", Kinds: []schema.GroupKind{kind("", "Gateway")}})

	require.ErrorContains(t, err, "cannot reach API server")
	assert.Empty(t, api.requests())
}

func TestFetch_Kinds_ContextEndsDuringDiscovery(t *testing.T) {
	for _, path := range []string{"/api", "/apis"} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			api, conn := newAPIServer(t, map[string]http.HandlerFunc{
				path: func(_ http.ResponseWriter, r *http.Request) {
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(handlerWait):
					}
				},
			})

			result, err := Fetch(ctx, conn,
				Options{Namespace: "default", Kinds: []schema.GroupKind{kind("", "Gateway")}})

			require.ErrorIs(t, err, context.Canceled)
			assert.Zero(t, result)
			assert.NotContains(t, api.paths(), namespaceLists[1], "nothing else is listed")
		})
	}
}

func TestFetch_Kinds_CountWhenNoneCanBeListed(t *testing.T) {
	const gateways = "/apis/gateway.networking.k8s.io/v1/namespaces/default/gateways"
	refused := func() map[string]http.HandlerFunc {
		replies := map[string]http.HandlerFunc{}
		for _, path := range namespaceLists {
			replies[path] = status(http.StatusUnauthorized, "Unauthorized")
		}
		return replies
	}
	opts := Options{Namespace: "default", Kinds: []schema.GroupKind{kind("", "Gateway")}}

	t.Run("the found kind fails too", func(t *testing.T) {
		replies := refused()
		replies[gateways] = status(http.StatusUnauthorized, "Unauthorized")
		_, conn := newAPIServer(t, replies)

		result, err := Fetch(context.Background(), conn, opts)

		require.ErrorContains(t, err, "failed to list any resource type (22 failed): failed to list deployments")
		assert.Zero(t, result)
	})
	t.Run("the found kind is listed", func(t *testing.T) {
		_, conn := newAPIServer(t, refused())

		result, err := Fetch(context.Background(), conn, opts)

		require.NoError(t, err)
		assert.Equal(t, []string{gateways}, orderedNames(result.Objects))
		assert.Equal(t, []schema.GroupKind{kind(gatewayAPI, "Gateway")}, result.Listed)
		assert.Len(t, result.Skipped, len(namespaceLists))
	})
}

func TestConnect_ClientErrorIsThatOfTheDynamicClient(t *testing.T) {
	// "Zm9v" is base64 that holds no certificate, which only building the
	// transport finds out.
	path := urlKubeconfig(t, validURL, "", "certificate-authority-data: Zm9v")
	want := clientGoError(path)
	require.Error(t, want)

	conn, err := Connect(path, "")

	require.EqualError(t, err, "failed to create dynamic client: "+want.Error())
	assert.Zero(t, conn)
}

func TestConnect_DiscoveryReachesTheServerAsListsDo(t *testing.T) {
	const prefix = "/k8s/clusters/c-1"
	api := &apiServer{}
	server := httptest.NewTLSServer(api)
	t.Cleanup(server.Close)
	conn, err := Connect(writeFile(t, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: %s
    insecure-skip-tls-verify: true
users:
- name: test-user
  user:
    token: not-a-real-token
contexts:
- name: test
  context:
    cluster: test-cluster
    user: test-user
current-context: test
`, server.URL+prefix)), "")
	require.NoError(t, err)

	result, err := Fetch(context.Background(), conn,
		Options{Namespace: "default", Kinds: []schema.GroupKind{kind("", "Gateway")}})
	require.NoError(t, err)
	assert.Nil(t, result.Discovery)
	assert.Contains(t, result.Listed, kind(gatewayAPI, "Gateway"))

	requests := api.requests()
	require.Greater(t, len(requests), 3)
	assert.Equal(t, prefix+"/api", requests[1].path)
	assert.Equal(t, prefix+"/apis", requests[2].path)
	require.NotEmpty(t, requests[0].userAgent)
	for _, r := range requests {
		assert.Equal(t, "Bearer not-a-real-token", r.authorization, r.path)
		assert.Equal(t, requests[0].userAgent, r.userAgent, r.path)
	}
}
