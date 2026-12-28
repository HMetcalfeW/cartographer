package cluster

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	podsPath        = "/api/v1/namespaces/default/pods"
	deploymentsPath = "/apis/apps/v1/namespaces/default/deployments"
	daemonSetsPath  = "/apis/apps/v1/namespaces/default/daemonsets"
	ingressesPath   = "/apis/networking.k8s.io/v1/namespaces/default/ingresses"
	hpaPath         = "/apis/autoscaling/v2/namespaces/default/horizontalpodautoscalers"
	pdbPath         = "/apis/policy/v1/namespaces/default/poddisruptionbudgets"
)

func notFound() http.HandlerFunc {
	return status(http.StatusNotFound, "NotFound")
}

// serving is a discovery document with one group that serves one kind.
func serving(group, version, resource, kind string) http.HandlerFunc {
	return writeRaw(`{"kind":"APIGroupDiscoveryList","apiVersion":"apidiscovery.k8s.io/v2","items":[
{"metadata":{"name":"` + group + `"},"versions":[{"version":"` + version + `","resources":[
{"resource":"` + resource + `","responseKind":{"kind":"` + kind + `"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
}

func skippedReasons(skipped []Skipped) []string {
	var found []string
	for _, s := range skipped {
		found = append(found, s.Kind.Kind+" "+s.Reason)
	}
	return found
}

func discoveryRequests(api *apiServer) []string {
	var found []string
	for _, p := range api.paths() {
		if p == "/api" || p == "/apis" {
			found = append(found, p)
		}
	}
	return found
}

func TestFetch_NotFound(t *testing.T) {
	asked := []string{"/api", "/apis"}
	gateway := []schema.GroupKind{kind(gatewayAPI, "Gateway")}

	tests := []struct {
		name    string
		kinds   []schema.GroupKind
		replies map[string]http.HandlerFunc
		// skipped is empty where the 404 is quiet.
		skipped []string
		// discovery holds the requests for it that the run makes.
		discovery []string
		// failed is set when the run reports that Options.Kinds were not read.
		failed bool
	}{
		{
			name:    "a kind of the core group",
			replies: map[string]http.HandlerFunc{podsPath: notFound()},
			skipped: []string{"Pod 404"},
		},
		{
			name:      "a kind that discovery lists",
			replies:   map[string]http.HandlerFunc{deploymentsPath: notFound()},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name:      "a group that discovery does not list",
			replies:   map[string]http.HandlerFunc{ingressesPath: notFound()},
			discovery: asked,
		},
		{
			name:      "a kind that its group does not list",
			replies:   map[string]http.HandlerFunc{daemonSetsPath: notFound()},
			discovery: asked,
		},
		{
			name: "a kind of that name in another group",
			replies: map[string]http.HandlerFunc{
				ingressesPath: notFound(),
				"/apis":       serving("example.com", "v1", "ingresses", "Ingress"),
			},
			discovery: asked,
		},
		{
			name: "the group of the kind has only a stale version",
			replies: map[string]http.HandlerFunc{
				ingressesPath: notFound(),
				"/apis":       apiGroups([2]string{"networking.k8s.io", staleV1}),
			},
			skipped:   []string{"Ingress 404"},
			discovery: asked,
		},
		{
			name: "another version of the group is stale",
			replies: map[string]http.HandlerFunc{
				pdbPath: notFound(),
				"/apis": apiGroups([2]string{"policy", `{"version":"v1beta1","freshness":"Stale"}`}),
			},
			skipped:   []string{"PodDisruptionBudget 404"},
			discovery: asked,
		},
		{
			name: "a current version lacks the kind and another is stale",
			replies: map[string]http.HandlerFunc{
				ingressesPath: notFound(),
				"/apis": apiGroups([2]string{"networking.k8s.io",
					versionsOf("networkpolicies", "NetworkPolicy", `"list"`, "v1") +
						`,{"version":"v1beta1","freshness":"Stale"}`}),
			},
			skipped:   []string{"Ingress 404"},
			discovery: asked,
		},
		{
			name: "a current version lacks the kind and none is stale",
			replies: map[string]http.HandlerFunc{
				ingressesPath: notFound(),
				"/apis": apiGroups([2]string{"networking.k8s.io",
					versionsOf("networkpolicies", "NetworkPolicy", `"list"`, "v1", "v1beta1")}),
			},
			discovery: asked,
		},
		{
			name: "only another group is stale",
			replies: map[string]http.HandlerFunc{
				ingressesPath: notFound(),
				"/apis":       apiGroups([2]string{"metrics.k8s.io", staleV1}),
			},
			discovery: asked,
		},
		{
			name: "discovery fails",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/apis":         status(http.StatusServiceUnavailable, "down"),
			},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name: "discovery answers without items",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/apis":         writeRaw(`{"kind":"APIGroupDiscoveryList"}`),
			},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name: "discovery is not found",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/apis":         notFound(),
			},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name: "discovery is refused",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/apis":         status(http.StatusForbidden, "Refused"),
			},
			discovery: asked,
		},
		{
			name: "no aggregated discovery",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/api":          writeRaw(`{"kind":"APIVersions","versions":["v1"]}`),
			},
			discovery: []string{"/api"},
		},
		{
			name: "several 404s ask once",
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(), daemonSetsPath: notFound(), ingressesPath: notFound(),
			},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name:      "discovery was asked for Options.Kinds",
			kinds:     gateway,
			replies:   map[string]http.HandlerFunc{deploymentsPath: notFound(), ingressesPath: notFound()},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
		},
		{
			name:  "discovery for Options.Kinds failed",
			kinds: gateway,
			replies: map[string]http.HandlerFunc{
				deploymentsPath: notFound(),
				"/apis":         status(http.StatusServiceUnavailable, "down"),
			},
			skipped:   []string{"Deployment 404"},
			discovery: asked,
			failed:    true,
		},
		{
			name:  "a kind that discovery found",
			kinds: gateway,
			replies: map[string]http.HandlerFunc{
				"/apis/gateway.networking.k8s.io/v1/namespaces/default/gateways": notFound(),
			},
			skipped:   []string{"Gateway 404"},
			discovery: asked,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, tc.replies)

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default", Kinds: tc.kinds})

			require.NoError(t, err)
			assert.Equal(t, tc.skipped, skippedReasons(result.Skipped))
			for _, s := range result.Skipped {
				require.Error(t, s.Err)
				assert.NotContains(t, result.Listed, s.Kind)
			}
			assert.Equal(t, tc.discovery, discoveryRequests(api))
			assert.Equal(t, tc.failed, result.Discovery != nil)
			assert.Contains(t, result.Listed, kind("", "Service"), "the rest is read")
		})
	}
}

// A 404 after an answered page is a failure whatever discovery says: the server
// has the type, and what the first page held would be lost.
func TestFetch_NotFoundAfterAPage(t *testing.T) {
	tests := []struct {
		name string
		path string
		// next answers the request for the second page.
		next http.HandlerFunc
		want string
	}{
		{name: "a core kind", path: podsPath, next: notFound(), want: "Pod 404"},
		{name: "a kind that discovery does not list", path: ingressesPath, next: notFound(), want: "Ingress 404"},
		{
			name: "the full list after an expired token", path: ingressesPath,
			next: status(http.StatusGone, "Expired"), want: "Ingress 404",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, map[string]http.HandlerFunc{
				tc.path: func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.URL.Query().Get("continue") != "":
						tc.next(w, r)
					case r.URL.Query().Get("limit") != "":
						writeList(w, "page-2", "first")
					default:
						notFound()(w, r)
					}
				},
			})

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

			require.NoError(t, err)
			assert.Equal(t, []string{tc.want}, skippedReasons(result.Skipped))
			assert.NotContains(t, orderedNames(result.Objects), "first", "a type read in part is left out")
			assert.Len(t, result.Listed, len(namespaceLists)-1)
			assert.Empty(t, discoveryRequests(api), "nothing has to be asked")
		})
	}
}

// The server authorizes before it routes, so a user without a grant is refused
// also what the server does not have.
func TestFetch_Refused(t *testing.T) {
	const (
		claims    = "/apis/resource.k8s.io/v1/namespaces/default/resourceclaims"
		templates = "/apis/resource.k8s.io/v1/namespaces/default/resourceclaimtemplates"
		bindings  = "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings"
	)
	asked := []string{"/api", "/apis"}
	refused := func() http.HandlerFunc { return status(http.StatusForbidden, "Forbidden") }
	networking := func(version string) http.HandlerFunc {
		return apiGroups([2]string{"networking.k8s.io", version})
	}

	tests := []struct {
		name    string
		kinds   []schema.GroupKind
		replies map[string]http.HandlerFunc
		// unlisted are the kinds whose list is refused, and skipped is empty
		// where that is dropped.
		unlisted  []schema.GroupKind
		skipped   []string
		discovery []string
	}{
		{
			name:      "groups that discovery does not list",
			unlisted:  []schema.GroupKind{kind(resourceAPI, "ResourceClaim"), kind(resourceAPI, "ResourceClaimTemplate")},
			replies:   map[string]http.HandlerFunc{claims: refused(), templates: refused()},
			discovery: asked,
		},
		{
			name:      "a kind that its group does not list",
			unlisted:  []schema.GroupKind{kind("apps", "DaemonSet")},
			replies:   map[string]http.HandlerFunc{daemonSetsPath: refused()},
			discovery: asked,
		},
		{
			name:      "discovery was asked for Options.Kinds",
			unlisted:  []schema.GroupKind{kind("networking.k8s.io", "Ingress")},
			kinds:     []schema.GroupKind{kind(gatewayAPI, "Gateway")},
			replies:   map[string]http.HandlerFunc{ingressesPath: refused()},
			discovery: asked,
		},
		{
			name:     "another group is stale",
			unlisted: []schema.GroupKind{kind("networking.k8s.io", "Ingress")},
			replies: map[string]http.HandlerFunc{
				ingressesPath: refused(), "/apis": apiGroups([2]string{"metrics.k8s.io", staleV1}),
			},
			discovery: asked,
		},
		{
			name:      "a kind that discovery lists",
			unlisted:  []schema.GroupKind{kind("apps", "Deployment")},
			replies:   map[string]http.HandlerFunc{deploymentsPath: refused()},
			skipped:   []string{"Deployment forbidden"},
			discovery: asked,
		},
		{
			name:     "a kind that discovery lists at another version only",
			unlisted: []schema.GroupKind{kind(resourceAPI, "ResourceClaim")},
			replies: map[string]http.HandlerFunc{
				claims: refused(),
				"/apis": apiGroups([2]string{resourceAPI,
					versionsOf("resourceclaims", "ResourceClaim", `"list"`, "v1beta1")}),
			},
			skipped:   []string{"ResourceClaim forbidden"},
			discovery: asked,
		},
		{
			name:     "the group of the kind is stale",
			unlisted: []schema.GroupKind{kind("networking.k8s.io", "Ingress")},
			replies: map[string]http.HandlerFunc{
				ingressesPath: refused(), "/apis": networking(staleV1),
			},
			skipped:   []string{"Ingress forbidden"},
			discovery: asked,
		},
		{
			name:     "discovery fails",
			unlisted: []schema.GroupKind{kind("networking.k8s.io", "Ingress")},
			replies: map[string]http.HandlerFunc{
				ingressesPath: refused(), "/apis": status(http.StatusInternalServerError, "down"),
			},
			skipped:   []string{"Ingress forbidden"},
			discovery: asked,
		},
		{
			name:     "discovery is refused",
			unlisted: []schema.GroupKind{kind("networking.k8s.io", "Ingress")},
			replies: map[string]http.HandlerFunc{
				ingressesPath: refused(), "/apis": refused(),
			},
			skipped:   []string{"Ingress forbidden"},
			discovery: asked,
		},
		{
			name:     "no aggregated discovery",
			unlisted: []schema.GroupKind{kind("networking.k8s.io", "Ingress")},
			replies: map[string]http.HandlerFunc{
				ingressesPath: refused(), "/api": writeRaw(`{"kind":"APIVersions","versions":["v1"]}`),
			},
			skipped:   []string{"Ingress forbidden"},
			discovery: []string{"/api"},
		},
		{
			name:     "a kind of the core group",
			unlisted: []schema.GroupKind{kind("", "Pod")},
			replies:  map[string]http.HandlerFunc{podsPath: refused()},
			skipped:  []string{"Pod forbidden"},
		},
		{
			name:     "a kind that is refused after an answered page",
			unlisted: []schema.GroupKind{kind("networking.k8s.io", "Ingress")},
			replies: map[string]http.HandlerFunc{
				ingressesPath: func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Query().Get("continue") != "" {
						refused()(w, r)
						return
					}
					writeList(w, "page-2", "first")
				},
			},
			skipped: []string{"Ingress forbidden"},
		},
		{
			// It is quiet whatever discovery says, so it is not asked.
			name:     "cluster role bindings in one namespace",
			unlisted: []schema.GroupKind{kind("rbac.authorization.k8s.io", "ClusterRoleBinding")},
			replies:  map[string]http.HandlerFunc{bindings: refused()},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			api, conn := newAPIServer(t, tc.replies)

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default", Kinds: tc.kinds})

			require.NoError(t, err)
			assert.Equal(t, tc.skipped, skippedReasons(result.Skipped))
			assert.Equal(t, tc.discovery, discoveryRequests(api))
			for _, gk := range tc.unlisted {
				assert.NotContains(t, result.Listed, gk)
			}
			assert.Len(t, result.Listed, len(namespaceLists)+len(tc.kinds)-len(tc.unlisted))
			assert.Contains(t, result.Listed, kind("", "Service"), "the rest is read")
		})
	}
}

// Every path answers 404, as behind a server URL with a wrong path.
func TestFetch_EveryAnswerIsNotFound(t *testing.T) {
	replies := map[string]http.HandlerFunc{"/api": notFound(), "/apis": notFound()}
	for _, path := range namespaceLists {
		replies[path] = notFound()
	}
	_, conn := newAPIServer(t, replies)

	result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

	require.ErrorContains(t, err, "failed to list any resource type (21 failed): failed to list deployments")
	assert.Zero(t, result)
}

// The error of a 404 that a failed discovery cannot confirm names that failure,
// which is why the kind counts as unread.
func TestFetch_NotFound_ErrorNamesFailedDiscovery(t *testing.T) {
	const (
		claims = "/apis/resource.k8s.io/v1/namespaces/default/resourceclaims"
		why    = "NotFound; whether the server has it is unknown, as discovery failed "
	)
	tests := []struct {
		name      string
		discovery http.HandlerFunc
		want      string
	}{
		{name: "discovery fails", discovery: status(http.StatusInternalServerError, "down"), want: why + "(500): down"},
		{
			name:      "discovery cannot be decoded",
			discovery: writeRaw(`{"kind":"APIGroupDiscoveryList"}`),
			want:      why + "(unreadable): the answer cannot be decoded",
		},
		// A transport error quotes the request URL, which can hold a username.
		{
			name:      "discovery is cut off",
			discovery: dropped(t),
			want: why + "(unreachable): net/http: HTTP/1.x transport connection broken: " +
				`malformed HTTP response "garbage"`,
		},
		{
			name: "discovery answers and lists the kind",
			discovery: apiGroups([2]string{resourceAPI,
				versionsOf("resourceclaims", "ResourceClaim", `"list"`, "v1")}),
			want: "NotFound",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, conn := newAPIServer(t, map[string]http.HandlerFunc{claims: notFound(), "/apis": tc.discovery})

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})
			require.NoError(t, err)

			assert.Equal(t, []string{"ResourceClaim 404"}, skippedReasons(result.Skipped))
			require.Len(t, result.Skipped, 1)
			require.EqualError(t, result.Skipped[0].Err, tc.want)
		})
	}
}
