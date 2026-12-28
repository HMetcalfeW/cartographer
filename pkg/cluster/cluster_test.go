package cluster

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
)

const testKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: test-cluster
  cluster:
    server: https://127.0.0.1:1
users:
- name: test-user
  user:
    token: not-a-real-token
contexts:
- name: ctx-a
  context:
    cluster: test-cluster
    user: test-user
    namespace: team-a
- name: ctx-b
  context:
    cluster: test-cluster
    user: test-user
current-context: ctx-a
`

func listKinds() map[schema.GroupVersionResource]string {
	kinds := make(map[schema.GroupVersionResource]string, len(supportedResources))
	for _, rt := range supportedResources {
		kinds[rt.gvr] = rt.kind + "List"
	}
	return kinds
}

func newFakeClient(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds(), objs...)
}

func makeObj(apiVersion, kind, namespace, name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": apiVersion,
			"kind":       kind,
			"metadata": map[string]any{
				"name":      name,
				"namespace": namespace,
			},
		},
	}
}

func subject(kind, namespace, name string) map[string]any {
	s := map[string]any{"kind": kind, "name": name}
	if namespace != "" {
		s["namespace"] = namespace
	}
	return s
}

func makeCRB(name string, subjects ...map[string]any) *unstructured.Unstructured {
	obj := makeObj("rbac.authorization.k8s.io/v1", "ClusterRoleBinding", "", name)
	list := make([]any, len(subjects))
	for i, s := range subjects {
		list[i] = s
	}
	obj.Object["subjects"] = list
	obj.Object["roleRef"] = map[string]any{
		"apiGroup": "rbac.authorization.k8s.io",
		"kind":     "ClusterRole",
		"name":     "cluster-admin",
	}
	return obj
}

func failList(client *dynamicfake.FakeDynamicClient, resource string, err error) {
	client.PrependReactor("list", resource, func(_ k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, err
	})
}

func serviceUnavailable() error {
	return apierrors.NewServiceUnavailable("backend down")
}

func kindsOf(objs []*unstructured.Unstructured) map[string]bool {
	kinds := make(map[string]bool, len(objs))
	for _, obj := range objs {
		kinds[obj.GetKind()] = true
	}
	return kinds
}

func namesOf(objs []*unstructured.Unstructured) map[string]bool {
	names := make(map[string]bool, len(objs))
	for _, obj := range objs {
		names[obj.GetName()] = true
	}
	return names
}

// fetchObjects is Fetch for the tests that only look at the objects.
func fetchObjects(ctx context.Context, client dynamic.Interface, opts Options) ([]*unstructured.Unstructured, error) {
	result, err := Fetch(ctx, Connection{Client: client}, opts)
	return result.Objects, err
}

func kind(group, name string) schema.GroupKind {
	return schema.GroupKind{Group: group, Kind: name}
}

func writeKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(testKubeconfig), 0o600))
	t.Setenv("KUBECONFIG", path)
	return path
}

func TestSupportedResources_Table(t *testing.T) {
	assert.Len(t, supportedResources, 27)

	seen := make(map[schema.GroupVersionResource]bool)
	clusterScoped := make(map[schema.GroupVersionResource]schema.GroupKind)
	for _, rt := range supportedResources {
		assert.False(t, seen[rt.gvr], "duplicate GVR %s", rt.gvr)
		seen[rt.gvr] = true
		assert.NotEmpty(t, rt.kind, rt.gvr.String())
		assert.False(t, strings.HasSuffix(rt.kind, "List"), "%s holds a list kind", rt.gvr)
		if rt.clusterScoped {
			clusterScoped[rt.gvr] = rt.groupKind()
		}
	}
	gvr := func(group, resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Group: group, Version: "v1", Resource: resource}
	}
	const rbac = "rbac.authorization.k8s.io"
	assert.Equal(t, map[schema.GroupVersionResource]schema.GroupKind{
		gvr(rbac, "clusterroles"):                  kind(rbac, "ClusterRole"),
		gvr(rbac, "clusterrolebindings"):           kind(rbac, "ClusterRoleBinding"),
		gvr("", "persistentvolumes"):               kind("", "PersistentVolume"),
		gvr("storage.k8s.io", "storageclasses"):    kind("storage.k8s.io", "StorageClass"),
		gvr("networking.k8s.io", "ingressclasses"): kind("networking.k8s.io", "IngressClass"),
		gvr("scheduling.k8s.io", "priorityclasses"): kind(
			"scheduling.k8s.io", "PriorityClass",
		),
		gvr("storage.k8s.io", "volumeattributesclasses"): kind("storage.k8s.io", "VolumeAttributesClass"),
	}, clusterScoped)
}

func TestListsBuiltIn(t *testing.T) {
	tests := []struct {
		name string
		kind string
		want bool
	}{
		{name: "a core kind", kind: "Service", want: true},
		{name: "a kind of a group", kind: "Ingress", want: true},
		{name: "a custom kind", kind: "ClusterIssuer"},
		{name: "a built-in kind that is not listed", kind: "Node"},
		{name: "a resource name", kind: "services"},
		{name: "no kind", kind: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ListsBuiltIn(tt.kind))
		})
	}
}

func TestConnect(t *testing.T) {
	contexts := []struct {
		name          string
		explicit      bool
		context       string
		wantContext   string
		wantNamespace string
	}{
		{name: "explicit path and context", explicit: true, context: "ctx-b", wantContext: "ctx-b"},
		{name: "explicit path and current context", explicit: true, wantContext: "ctx-a", wantNamespace: "team-a"},
		{name: "path resolved from KUBECONFIG", wantContext: "ctx-a", wantNamespace: "team-a"},
		{name: "context without a path", context: "ctx-b", wantContext: "ctx-b"},
	}
	for _, tc := range contexts {
		t.Run(tc.name, func(t *testing.T) {
			path := writeKubeconfig(t)
			if !tc.explicit {
				path = ""
			}
			conn, err := Connect(path, tc.context)
			require.NoError(t, err)
			assert.NotNil(t, conn.Client)
			assert.Equal(t, tc.wantContext, conn.Context)
			assert.Equal(t, tc.wantNamespace, conn.Namespace)
		})
	}

	t.Run("nonexistent context", func(t *testing.T) {
		path := writeKubeconfig(t)
		conn, err := Connect(path, "no-such-context")
		require.Error(t, err)
		assert.Zero(t, conn)
		assert.Contains(t, err.Error(), "failed to build kubeconfig")
	})

	t.Run("nonexistent path", func(t *testing.T) {
		writeKubeconfig(t)
		missing := filepath.Join(t.TempDir(), "missing")
		conn, err := Connect(missing, "")
		require.Error(t, err)
		assert.Zero(t, conn)
		assert.Contains(t, err.Error(), "failed to build kubeconfig")
	})

	t.Run("invalid kubeconfig content", func(t *testing.T) {
		writeKubeconfig(t)
		bad := filepath.Join(t.TempDir(), "bad")
		require.NoError(t, os.WriteFile(bad, []byte("clusters: [not: valid"), 0o600))
		conn, err := Connect(bad, "")
		require.Error(t, err)
		assert.Zero(t, conn)
	})

	t.Run("logs nothing from the kubeconfig", func(t *testing.T) {
		logs := logtest.Capture(t, slog.LevelDebug)
		_, err := Connect(writeKubeconfig(t), "")
		require.NoError(t, err)
		assert.Empty(t, logs.Records())
	})
}

func TestConnect_Paths(t *testing.T) {
	// place writes the kubeconfig at rel under dir.
	place := func(t *testing.T, dir, rel string) {
		t.Helper()
		file := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte(testKubeconfig), 0o600))
	}

	tests := []struct {
		name   string
		path   string
		inHome string
		inWork string
	}{
		{name: "~/ is the home directory", path: "~/.config/kube", inHome: ".config/kube"},
		{name: "a relative path is under the working directory", path: "sub/kube", inWork: "sub/kube"},
		{name: "~user/ is taken literally", path: "~someone/kube", inWork: "~someone/kube"},
		{name: "~ later in the path is taken literally", path: "sub/~/kube", inWork: "sub/~/kube"},
		{name: "a leading ./ keeps ~ literal", path: "./~/kube", inWork: "~/kube"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			home, work := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "absent"))
			t.Chdir(work)
			if tc.inHome != "" {
				place(t, home, tc.inHome)
			}
			if tc.inWork != "" {
				place(t, work, tc.inWork)
			}

			conn, err := Connect(tc.path, "")
			require.NoError(t, err)
			assert.Equal(t, "ctx-a", conn.Context)
		})
	}

	t.Run("~/ does not look in the working directory", func(t *testing.T) {
		work := t.TempDir()
		t.Setenv("HOME", t.TempDir())
		t.Chdir(work)
		place(t, work, "~/kube")

		_, err := Connect("~/kube", "")
		require.ErrorContains(t, err, "failed to build kubeconfig")
	})

	for name, home := range map[string]string{"empty": "", "relative": "."} {
		t.Run("~/ with "+name+" HOME is an error", func(t *testing.T) {
			work := t.TempDir()
			t.Setenv("HOME", home)
			t.Chdir(work)
			place(t, work, "kube")

			conn, err := Connect("~/kube", "")
			require.ErrorContains(t, err, `failed to expand "~/kube"`)
			assert.Zero(t, conn)
		})
	}
}

func TestContextInUse(t *testing.T) {
	raw := func(current string) clientcmdapi.Config {
		return clientcmdapi.Config{
			CurrentContext: current,
			Clusters: map[string]*clientcmdapi.Cluster{
				"served":   {Server: "https://127.0.0.1:1"},
				"unserved": {},
			},
			Contexts: map[string]*clientcmdapi.Context{
				"good":     {Cluster: "served", Namespace: "prod"},
				"empty":    {Cluster: "unserved", Namespace: "prod"},
				"dangling": {Cluster: "gone", Namespace: "prod"},
			},
		}
	}

	tests := []struct {
		name          string
		raw           clientcmdapi.Config
		context       string
		wantContext   string
		wantNamespace string
	}{
		{name: "current context", raw: raw("good"), wantContext: "good", wantNamespace: "prod"},
		{name: "named context wins", raw: raw("empty"), context: "good", wantContext: "good", wantNamespace: "prod"},
		{name: "in a cluster there is no kubeconfig", raw: clientcmdapi.Config{}},
		{name: "no current context", raw: raw("")},
		{name: "current context does not exist", raw: raw("gone")},
		{name: "cluster names no server", raw: raw("empty")},
		{name: "cluster does not exist", raw: raw("dangling")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name, namespace := contextInUse(tc.raw, tc.context)
			assert.Equal(t, tc.wantContext, name)
			assert.Equal(t, tc.wantNamespace, namespace)
		})
	}
}

func TestBuildRESTConfig_Timeout(t *testing.T) {
	path := writeKubeconfig(t)

	config, err := buildRESTConfig(newClientConfig(path, ""))
	require.NoError(t, err)
	assert.Equal(t, defaultRequestTimeout, config.Timeout)
	assert.Equal(t, 60*time.Second, defaultRequestTimeout)
}

func TestBuildRESTConfig_NoClientRateLimit(t *testing.T) {
	path := writeKubeconfig(t)

	config, err := buildRESTConfig(newClientConfig(path, ""))
	require.NoError(t, err)
	assert.InDelta(t, -1, config.QPS, 0)
}

func TestApplyDefaultTimeout(t *testing.T) {
	tests := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{"unset gets default", 0, defaultRequestTimeout},
		{"existing value kept", 5 * time.Second, 5 * time.Second},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			config := &rest.Config{Timeout: tc.in}
			applyDefaultTimeout(config)
			assert.Equal(t, tc.want, config.Timeout)
		})
	}
}

func TestFetch_Basic(t *testing.T) {
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "default", "web"),
		makeObj("v1", "Service", "default", "web-svc"),
		makeObj("v1", "Secret", "default", "db-creds"),
	)

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.Len(t, result, 3)

	names := namesOf(result)
	assert.True(t, names["web"])
	assert.True(t, names["web-svc"])
	assert.True(t, names["db-creds"])
}

func TestFetch_AllNamespaces(t *testing.T) {
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "ns1", "app1"),
		makeObj("apps/v1", "Deployment", "ns2", "app2"),
		makeObj("v1", "Service", "ns1", "svc1"),
	)

	result, err := fetchObjects(context.Background(), client, Options{AllNamespaces: true})
	require.NoError(t, err)
	assert.Len(t, result, 3)
}

func TestFetch_NamespaceScoped(t *testing.T) {
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "ns1", "app1"),
		makeObj("apps/v1", "Deployment", "ns2", "app2"),
	)

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "ns1"})
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "app1", result[0].GetName())
}

func TestFetch_ClusterScopedInNamespaceMode(t *testing.T) {
	objs := []runtime.Object{
		makeObj("apps/v1", "Deployment", "default", "web"),
		makeObj("rbac.authorization.k8s.io/v1", "ClusterRole", "", "admin"),
		makeObj("rbac.authorization.k8s.io/v1", "ClusterRoleBinding", "", "admin-binding"),
	}
	client := newFakeClient(objs...)

	// Namespace mode: no ClusterRoles, and a binding with no ServiceAccount subject is dropped.
	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "Deployment", result[0].GetKind())

	// All-namespaces: includes cluster-scoped resources.
	resultAll, err := fetchObjects(context.Background(), client, Options{AllNamespaces: true})
	require.NoError(t, err)
	kinds := kindsOf(resultAll)
	assert.True(t, kinds["Deployment"])
	assert.True(t, kinds["ClusterRole"])
	assert.True(t, kinds["ClusterRoleBinding"])
}

func TestFetch_NamespaceModeClusterRoleBindings(t *testing.T) {
	const ns = "myns"
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", ns, "web"),
		makeObj("rbac.authorization.k8s.io/v1", "ClusterRole", "", "cluster-admin"),
		makeCRB("grants-sa-in-ns",
			subject("User", "", "alice"),
			subject("ServiceAccount", ns, "app-sa"),
		),
		makeCRB("only-other-namespace", subject("ServiceAccount", "other", "app-sa")),
		makeCRB("only-users-and-groups",
			subject("User", "", "alice"),
			subject("Group", "", "devs"),
		),
		makeCRB("user-named-like-namespace", subject("User", ns, "app-sa")),
		makeCRB("no-subjects"),
		makeCRB("grants-ns-group", subject("Group", "", "system:serviceaccounts:"+ns)),
		makeCRB("grants-other-ns-group", subject("Group", "", "system:serviceaccounts:other")),
		makeCRB("grants-all-serviceaccounts", subject("Group", "", "system:serviceaccounts")),
		makeCRB("grants-authenticated", subject("Group", "", "system:authenticated")),
	)

	t.Run("namespace mode keeps only bindings granting the namespace's ServiceAccounts", func(t *testing.T) {
		result, err := fetchObjects(context.Background(), client, Options{Namespace: ns})
		require.NoError(t, err)

		names := namesOf(result)
		assert.True(t, names["grants-sa-in-ns"])
		assert.False(t, names["only-other-namespace"])
		assert.False(t, names["only-users-and-groups"])
		assert.False(t, names["user-named-like-namespace"])
		assert.False(t, names["no-subjects"])
		assert.True(t, names["grants-ns-group"], "system:serviceaccounts:<namespace> covers the namespace")
		assert.False(t, names["grants-other-ns-group"])
		assert.False(t, names["grants-all-serviceaccounts"])
		assert.False(t, names["grants-authenticated"])
		assert.False(t, kindsOf(result)["ClusterRole"], "ClusterRoles are reached via roleRef, not listed")
		assert.Len(t, result, 3)
	})

	t.Run("all-namespaces mode keeps every binding", func(t *testing.T) {
		result, err := fetchObjects(context.Background(), client, Options{AllNamespaces: true})
		require.NoError(t, err)

		crbs := 0
		for _, obj := range result {
			if obj.GetKind() == "ClusterRoleBinding" {
				crbs++
			}
		}
		assert.Equal(t, 9, crbs)
		assert.True(t, kindsOf(result)["ClusterRole"])
	})
}

// hasEdge reports whether g has an edge between the two IDs for reason.
func hasEdge(g *dependency.Graph, from, to, reason string) bool {
	for _, e := range g.Edges {
		for _, r := range e.Reasons {
			if e.From.ID() == from && e.To.ID() == to && r.Name == reason {
				return true
			}
		}
	}
	return false
}

func TestFetch_NamespaceModeProducesCleanGraph(t *testing.T) {
	const ns = "myns"
	appLabels := map[string]any{"app": "web"}
	deploy := makeObj("apps/v1", "Deployment", ns, "web")
	require.NoError(t, unstructured.SetNestedField(deploy.Object, appLabels, "metadata", "labels"))
	require.NoError(t, unstructured.SetNestedField(deploy.Object, appLabels, "spec", "selector", "matchLabels"))
	require.NoError(t, unstructured.SetNestedField(deploy.Object, appLabels, "spec", "template", "metadata", "labels"))
	svc := makeObj("v1", "Service", ns, "web-svc")
	require.NoError(t, unstructured.SetNestedField(svc.Object, appLabels, "spec", "selector"))

	client := newFakeClient(
		deploy,
		svc,
		makeObj("rbac.authorization.k8s.io/v1", "RoleBinding", ns, "app-binding"),
		// System cluster-scoped resources that should not appear in namespace mode.
		makeObj("rbac.authorization.k8s.io/v1", "ClusterRole", "", "system:controller:deployment-controller"),
		makeObj("rbac.authorization.k8s.io/v1", "ClusterRole", "", "cluster-admin"),
		makeCRB("system:controller:deployment-controller", subject("ServiceAccount", "kube-system", "deployment-controller")),
		makeCRB("app-sa-admin", subject("ServiceAccount", ns, "app-sa")),
	)

	result, err := fetchObjects(context.Background(), client, Options{Namespace: ns})
	require.NoError(t, err)

	for _, obj := range result {
		assert.NotEqual(t, "ClusterRole", obj.GetKind(), "ClusterRole should not be listed in namespace mode")
	}
	assert.Len(t, result, 4, "3 namespaced resources plus the one ClusterRoleBinding for myns")
	names := namesOf(result)
	assert.True(t, names["web"])
	assert.True(t, names["web-svc"])
	assert.True(t, names["app-sa-admin"])
	assert.False(t, names["system:controller:deployment-controller"])

	g := dependency.Build(result, dependency.Options{})
	require.True(t, hasEdge(g, "myns/Service/web-svc", "myns/Deployment/web", "selector"),
		"expected Service/web-svc → Deployment/web selector edge")

	jsonOut := dependency.GenerateJSON(g)
	assert.Contains(t, jsonOut, "myns/Service/web-svc")
	assert.Contains(t, jsonOut, "myns/Deployment/web")
	assert.NotContains(t, jsonOut, "system:controller:deployment-controller")
}

func TestFetch_NotFoundIsSkippedQuietly(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelDebug)
	client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
	failList(client, "ingresses", apierrors.NewNotFound(
		schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}, "",
	))

	result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.True(t, kindsOf(result.Objects)["Deployment"])
	assert.Empty(t, result.Skipped, "a 404 that nothing contradicts is not worth a warning")
	assert.NotContains(t, result.Listed, kind("networking.k8s.io", "Ingress"))
	assert.Len(t, result.Listed, 20)

	assert.Empty(t, logs.At(slog.LevelWarn), "NotFound must not warn")
	assert.Equal(t, []logtest.Record{{
		Level:   slog.LevelDebug,
		Message: "Resource type not served",
		Attrs:   map[string]any{"gvr": "networking.k8s.io/v1, Resource=ingresses"},
	}}, slices.DeleteFunc(logs.At(slog.LevelDebug), func(r logtest.Record) bool {
		return r.Message != "Resource type not served"
	}))
	assert.Empty(t, logs.At(slog.LevelInfo), "progress is not logged")
}

func TestFetch_OneTypeFailing(t *testing.T) {
	hpa := schema.GroupResource{Group: "autoscaling", Resource: "horizontalpodautoscalers"}
	refused := errors.New("connection refused")
	tests := []struct {
		name   string
		err    error
		reason string
		// cause is Skipped.Err; nil for a refusal.
		cause error
	}{
		{name: "forbidden", err: apierrors.NewForbidden(hpa, "", errors.New("no")), reason: "forbidden"},
		{name: "service unavailable", err: serviceUnavailable(), reason: "503", cause: serviceUnavailable()},
		{
			name: "server timeout", err: apierrors.NewTimeoutError("slow", 1), reason: "504",
			cause: apierrors.NewTimeoutError("slow", 1),
		},
		{
			name: "too many requests", err: apierrors.NewTooManyRequests("slow down", 1), reason: "429",
			cause: apierrors.NewTooManyRequests("slow down", 1),
		},
		{name: "connection error", err: refused, reason: "unreachable", cause: refused},
		{
			name:   "client timeout",
			err:    &url.Error{Op: "Get", URL: "https://api.example.test/", Err: context.DeadlineExceeded},
			reason: "unreachable",
			cause:  context.DeadlineExceeded,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelInfo)
			client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
			failList(client, hpa.Resource, tc.err)

			result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
			require.NoError(t, err)
			assert.Equal(t, map[string]bool{"web": true}, namesOf(result.Objects))
			assert.Equal(t, []Skipped{{
				Kind: kind("autoscaling", "HorizontalPodAutoscaler"), Resource: hpa, Reason: tc.reason, Err: tc.cause,
			}}, result.Skipped)
			assert.NotContains(t, result.Listed, kind("autoscaling", "HorizontalPodAutoscaler"))
			assert.Len(t, result.Listed, 20)
			assert.Empty(t, logs.At(slog.LevelWarn), "the caller reports skips")
		})
	}
}

func TestFetch_SkippedErrOmitsRequestURL(t *testing.T) {
	cause := errors.New("EOF")
	logs := logtest.Capture(t, slog.LevelDebug)
	client := newFakeClient()
	failList(client, "secrets", &url.Error{
		Op: "Get", URL: "https://someone@api.example.test:6443/api/v1/secrets?limit=500", Err: cause,
	})

	result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
	require.NoError(t, err)

	require.Len(t, result.Skipped, 1)
	assert.Equal(t, cause, result.Skipped[0].Err)
	for _, record := range logs.Records() {
		assert.NotContains(t, record.String(), "someone")
	}
}

func TestFetch_Listed(t *testing.T) {
	const (
		apps = "apps"
		rbac = "rbac.authorization.k8s.io"
		net  = "networking.k8s.io"
	)
	namespaced := []schema.GroupKind{
		kind(apps, "Deployment"), kind(apps, "DaemonSet"), kind(apps, "StatefulSet"), kind(apps, "ReplicaSet"),
		kind("batch", "Job"), kind("batch", "CronJob"), kind("", "Pod"), kind("", "Service"),
		kind(net, "Ingress"), kind(net, "NetworkPolicy"),
		kind("", "ConfigMap"), kind("", "Secret"), kind("", "PersistentVolumeClaim"),
		kind(rbac, "Role"), kind(rbac, "RoleBinding"), kind(rbac, "ClusterRoleBinding"),
		kind("", "ServiceAccount"),
		kind("autoscaling", "HorizontalPodAutoscaler"), kind("policy", "PodDisruptionBudget"),
		kind("resource.k8s.io", "ResourceClaim"), kind("resource.k8s.io", "ResourceClaimTemplate"),
	}
	clusterOnly := []schema.GroupKind{
		kind("", "PersistentVolume"), kind("storage.k8s.io", "StorageClass"), kind(net, "IngressClass"),
		kind("scheduling.k8s.io", "PriorityClass"), kind(rbac, "ClusterRole"),
		kind("storage.k8s.io", "VolumeAttributesClass"),
	}

	t.Run("one namespace", func(t *testing.T) {
		result, err := Fetch(context.Background(), Connection{Client: newFakeClient()}, Options{Namespace: "default"})
		require.NoError(t, err)
		assert.ElementsMatch(t, namespaced, result.Listed)
		assert.Empty(t, result.Skipped)
	})

	t.Run("all namespaces", func(t *testing.T) {
		result, err := Fetch(context.Background(), Connection{Client: newFakeClient()}, Options{AllNamespaces: true})
		require.NoError(t, err)
		assert.ElementsMatch(t, append(clusterOnly, namespaced...), result.Listed)
		assert.Empty(t, result.Skipped)
	})
}

func TestFetch_NeitherNamespaceNorAllNamespaces(t *testing.T) {
	client := newFakeClient()

	result, err := Fetch(context.Background(), Connection{Client: client}, Options{})
	require.ErrorContains(t, err, "either a namespace or all namespaces")
	assert.Zero(t, result)
	assert.Empty(t, client.Actions(), "nothing is listed")
}

func TestFetch_ForbiddenSkipDoesNotCarryTheUsersName(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelDebug)
	client := newFakeClient()
	failList(client, "secrets", apierrors.NewForbidden(
		schema.GroupResource{Resource: "secrets"}, "", errors.New(`User "alice" cannot list resource "secrets"`),
	))

	result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.Equal(t, []Skipped{{
		Kind: kind("", "Secret"), Resource: schema.GroupResource{Resource: "secrets"}, Reason: "forbidden",
	}}, result.Skipped)
	for _, record := range logs.Records() {
		assert.NotContains(t, record.String(), "alice")
	}
}

func TestFetch_ClusterScopedStorageAndClassTypes(t *testing.T) {
	client := newFakeClient(
		makeObj("v1", "PersistentVolume", "", "pv"),
		makeObj("storage.k8s.io/v1", "StorageClass", "", "fast"),
		makeObj("networking.k8s.io/v1", "IngressClass", "", "nginx"),
		makeObj("scheduling.k8s.io/v1", "PriorityClass", "", "high"),
	)

	t.Run("listed with all namespaces", func(t *testing.T) {
		result, err := Fetch(context.Background(), Connection{Client: client}, Options{AllNamespaces: true})
		require.NoError(t, err)
		assert.Equal(t, map[string]bool{"pv": true, "fast": true, "nginx": true, "high": true}, namesOf(result.Objects))
	})

	t.Run("not listed with one namespace", func(t *testing.T) {
		result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
		require.NoError(t, err)
		assert.Empty(t, result.Objects)
		assert.Empty(t, result.Skipped)
	})
}

func TestFetch_NamespaceWithAllNamespaces(t *testing.T) {
	client := newFakeClient()

	result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "prod", AllNamespaces: true})
	require.ErrorContains(t, err, "mutually exclusive")
	assert.Zero(t, result)
	assert.Empty(t, client.Actions(), "nothing is listed")
}

func TestFetch_OnlyTransportErrors(t *testing.T) {
	refused := errors.New("dial tcp 127.0.0.1:6443: connect: connection refused")

	tests := []struct {
		name       string
		err        error
		wantMsg    string
		wantListed int
	}{
		{
			name: "dial failure stops after the first list",
			err: &url.Error{
				Op: "Get", URL: "https://api.example.test:6443/api/v1/pods",
				Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")},
			},
			wantMsg:    "cannot reach API server api.example.test:6443: dial tcp: connection refused",
			wantListed: 1,
		},
		{
			name:       "any other network operation continues",
			err:        &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset")},
			wantMsg:    "cannot reach API server: read tcp: connection reset",
			wantListed: 21,
		},
		{
			name: "url error reports the host only",
			err: &url.Error{
				Op: "Get", URL: "https://api.example.test:6443/api/v1/namespaces/default/pods?limit=500", Err: refused,
			},
			wantMsg:    "cannot reach API server api.example.test:6443: dial tcp 127.0.0.1:6443: connect: connection refused",
			wantListed: 21,
		},
		{
			name:       "plain error",
			err:        errors.New("connection reset"),
			wantMsg:    "cannot reach API server: connection reset",
			wantListed: 21,
		},
		{
			name:       "plain error with a line break",
			err:        errors.New("connection reset\n::error::x"),
			wantMsg:    `cannot reach API server: connection reset\n::error::x`,
			wantListed: 21,
		},
		{
			name:       "url error with unparseable URL",
			err:        &url.Error{Op: "Get", URL: "://bad", Err: refused},
			wantMsg:    "cannot reach API server: dial tcp 127.0.0.1:6443: connect: connection refused",
			wantListed: 21,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelInfo)
			client := newFakeClient()
			listed := 0
			client.PrependReactor("list", "*", func(_ k8stesting.Action) (bool, runtime.Object, error) {
				listed++
				return true, nil, tc.err
			})

			result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Equal(t, tc.wantMsg, err.Error())
			assert.NotContains(t, err.Error(), "/api/v1")
			assert.Equal(t, tc.wantListed, listed)
			assert.Empty(t, logs.At(slog.LevelWarn), "no per-type warnings for transport errors")
		})
	}
}

func TestFetch_AllTypesFailing(t *testing.T) {
	cause := apierrors.NewServiceUnavailable("api server down")

	t.Run("no successful list returns one short error naming the count and first cause", func(t *testing.T) {
		client := newFakeClient()
		failList(client, "*", cause)

		result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
		require.Error(t, err)
		assert.Nil(t, result)
		require.ErrorIs(t, err, cause)
		assert.True(t, apierrors.IsServiceUnavailable(err))
		assert.Contains(t, err.Error(), "failed to list any resource type (21 failed)")
		assert.Contains(t, err.Error(), "failed to list deployments")
		assert.NotContains(t, err.Error(), "daemonsets", "only the first cause is reported")
	})

	t.Run("all namespaces", func(t *testing.T) {
		client := newFakeClient()
		failList(client, "*", cause)

		result, err := Fetch(context.Background(), Connection{Client: client}, Options{AllNamespaces: true})
		require.ErrorContains(t, err, "failed to list any resource type (27 failed)")
		assert.Zero(t, result)
	})

	t.Run("a NotFound among the failures does not rescue the run", func(t *testing.T) {
		client := newFakeClient()
		failList(client, "*", cause)
		failList(client, "ingresses", apierrors.NewNotFound(schema.GroupResource{Resource: "ingresses"}, ""))

		result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
		require.Error(t, err)
		assert.Nil(t, result)
		assert.Contains(t, err.Error(), "(20 failed)")
	})

	t.Run("a single success is enough", func(t *testing.T) {
		client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
		failList(client, "secrets", cause)

		result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
		require.NoError(t, err)
		assert.Len(t, result, 1)
	})
}

func TestFetch_NothingServed(t *testing.T) {
	logs := logtest.Capture(t, slog.LevelInfo)
	client := newFakeClient()
	failList(client, "*", apierrors.NewNotFound(schema.GroupResource{Resource: "x"}, ""))

	result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
	require.ErrorContains(t, err, "failed to list any resource type (6 failed): failed to list pods")
	assert.True(t, apierrors.IsNotFound(err))
	assert.Zero(t, result)
	assert.Empty(t, logs.At(slog.LevelWarn))
}

func TestSkipped_Forbidden(t *testing.T) {
	secrets := schema.GroupResource{Resource: "secrets"}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "a refusal", err: apierrors.NewForbidden(secrets, "", errors.New("no")), want: true},
		{name: "not found", err: apierrors.NewNotFound(secrets, "")},
		{name: "not signed in", err: apierrors.NewUnauthorized("no")},
		{name: "unavailable", err: serviceUnavailable()},
		{name: "unreachable", err: errors.New("connection reset")},
		{name: "unreadable", err: errUndecodable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := newFakeClient()
			failList(client, "secrets", tc.err)

			result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})

			require.NoError(t, err)
			require.Len(t, result.Skipped, 1)
			assert.Equal(t, tc.want, result.Skipped[0].Forbidden())
		})
	}
}

func TestFetch_ClusterRoleBindingForbiddenInNamespaceMode(t *testing.T) {
	forbidden := apierrors.NewForbidden(
		schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "clusterrolebindings"}, "",
		fmt.Errorf("forbidden"),
	)
	bindings := kind("rbac.authorization.k8s.io", "ClusterRoleBinding")

	t.Run("namespace mode logs at Debug and is not a skipped type", func(t *testing.T) {
		logs := logtest.Capture(t, slog.LevelDebug)
		client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
		failList(client, "clusterrolebindings", forbidden)

		result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
		require.NoError(t, err)
		assert.True(t, kindsOf(result.Objects)["Deployment"])
		assert.Empty(t, result.Skipped, "expected for namespace-limited users")
		assert.NotContains(t, result.Listed, bindings)

		assert.Empty(t, logs.At(slog.LevelWarn))
		assert.Empty(t, logs.At(slog.LevelInfo))
		assert.Contains(t, logs.Messages(slog.LevelDebug),
			"Cannot list clusterrolebindings at cluster scope; "+
				"cluster-level grants to this namespace's ServiceAccounts are not shown")
	})

	// What the first page held would be dropped without a word.
	answeredPages := []struct {
		name string
		// next answers the request for the second page.
		next http.HandlerFunc
	}{
		{name: "namespace mode reports a refusal of the second page", next: status(http.StatusForbidden, "Forbidden")},
		{name: "namespace mode reports a refusal of the list after an expired token", next: status(http.StatusGone, "Expired")},
	}
	for _, tc := range answeredPages {
		t.Run(tc.name, func(t *testing.T) {
			_, conn := newAPIServer(t, map[string]http.HandlerFunc{
				"/apis/rbac.authorization.k8s.io/v1/clusterrolebindings": func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.URL.Query().Get("continue") != "":
						tc.next(w, r)
					case r.URL.Query().Get("limit") != "":
						writeList(w, "page-2", "first")
					default:
						status(http.StatusForbidden, "Forbidden")(w, r)
					}
				},
			})

			result, err := Fetch(context.Background(), conn, Options{Namespace: "default"})

			require.NoError(t, err)
			assert.Equal(t, []string{"ClusterRoleBinding forbidden"}, skippedReasons(result.Skipped))
			assert.NotContains(t, result.Listed, bindings)
		})
	}

	t.Run("it does not count as a failure for the unusable-cluster rule", func(t *testing.T) {
		client := newFakeClient()
		failList(client, "*", apierrors.NewNotFound(schema.GroupResource{Resource: "x"}, ""))
		failList(client, "clusterrolebindings", forbidden)

		result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
		require.ErrorContains(t, err, "(6 failed)", "the core kinds alone")
		assert.Zero(t, result)
	})

	t.Run("all-namespaces mode reports it", func(t *testing.T) {
		client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
		failList(client, "clusterrolebindings", forbidden)

		result, err := Fetch(context.Background(), Connection{Client: client}, Options{AllNamespaces: true})
		require.NoError(t, err)
		assert.Equal(t, []Skipped{{
			Kind: bindings, Reason: "forbidden",
			Resource: schema.GroupResource{Group: bindings.Group, Resource: "clusterrolebindings"},
		}}, result.Skipped)
		assert.NotContains(t, result.Listed, bindings)
	})
}

func TestFetch_OutcomeTable(t *testing.T) {
	notFound := apierrors.NewNotFound(schema.GroupResource{Resource: "x"}, "")
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "x"}, "", errors.New("forbidden"))
	transport := &url.Error{
		Op: "Get", URL: "https://api.example.test:6443/apis/apps/v1/deployments?limit=500", Err: errors.New("EOF"),
	}

	tests := []struct {
		name string
		// every is the error for each type that perType does not name; nil lists it.
		every       error
		perType     map[string]error
		wantErr     []string
		wantIs      error
		wantSkipped []Skipped
	}{
		{
			name:    "one listed type turns every failure into a skip, in table order",
			perType: map[string]error{"secrets": transport, "pods": serviceUnavailable(), "jobs": notFound},
			wantSkipped: []Skipped{
				{
					Kind: kind("", "Pod"), Resource: schema.GroupResource{Resource: "pods"},
					Reason: "503", Err: serviceUnavailable(),
				},
				{
					Kind: kind("", "Secret"), Resource: schema.GroupResource{Resource: "secrets"},
					Reason: "unreachable", Err: transport.Err,
				},
			},
		},
		{
			name:    "every type answers 404",
			every:   notFound,
			wantErr: []string{"failed to list any resource type (6 failed): failed to list pods"},
		},
		{
			name:    "status and transport failures with nothing listed",
			every:   transport,
			perType: map[string]error{"statefulsets": serviceUnavailable(), "secrets": forbidden, "jobs": notFound},
			wantErr: []string{
				"failed to list any resource type (20 failed): failed to list statefulsets: backend down",
			},
		},
		{
			name:    "only transport failures and not served",
			every:   transport,
			perType: map[string]error{"deployments": notFound},
			wantErr: []string{"cannot reach API server api.example.test:6443: EOF"},
			wantIs:  transport.Err,
		},
		{
			name:    "forbidden ClusterRoleBindings do not count as a status failure",
			every:   transport,
			perType: map[string]error{"clusterrolebindings": forbidden},
			wantErr: []string{"cannot reach API server api.example.test:6443: EOF"},
		},
		{
			name:    "forbidden ClusterRoleBindings are not in the failure count",
			every:   serviceUnavailable(),
			perType: map[string]error{"clusterrolebindings": forbidden},
			wantErr: []string{"(20 failed)"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := logtest.Capture(t, slog.LevelInfo)
			client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
			client.PrependReactor("list", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if err, ok := tc.perType[a.GetResource().Resource]; ok {
					return true, nil, err
				}
				return tc.every != nil, nil, tc.every
			})

			result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
			if tc.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Zero(t, result)
				for _, want := range tc.wantErr {
					assert.Contains(t, err.Error(), want)
				}
			}
			if tc.wantIs != nil {
				require.ErrorIs(t, err, tc.wantIs)
			}
			assert.Equal(t, tc.wantSkipped, result.Skipped)

			assert.Empty(t, logs.At(slog.LevelWarn))
		})
	}
}

func TestFetch_Pagination(t *testing.T) {
	client := newFakeClient()
	var seen []metav1.ListOptions
	client.PrependReactor("list", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		opts := a.(k8stesting.ListActionImpl).ListOptions
		seen = append(seen, opts)

		page := &unstructured.UnstructuredList{}
		page.SetAPIVersion("apps/v1")
		page.SetKind("DeploymentList")
		if opts.Continue == "" {
			page.Items = []unstructured.Unstructured{*makeObj("apps/v1", "Deployment", "default", "first")}
			page.SetContinue("page-2")
		} else {
			page.Items = []unstructured.Unstructured{*makeObj("apps/v1", "Deployment", "default", "second")}
		}
		return true, page, nil
	})

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.NoError(t, err)

	names := namesOf(result)
	assert.True(t, names["first"])
	assert.True(t, names["second"])
	assert.Len(t, result, 2)

	require.Len(t, seen, 2)
	assert.Equal(t, int64(500), seen[0].Limit)
	assert.Empty(t, seen[0].Continue)
	assert.Equal(t, int64(500), seen[1].Limit)
	assert.Equal(t, "page-2", seen[1].Continue)
}

func TestFetch_ExpiredContinueTokenFallsBackToFullList(t *testing.T) {
	client := newFakeClient(makeObj("v1", "Service", "default", "web-svc"))
	client.PrependReactor("list", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		opts := a.(k8stesting.ListActionImpl).ListOptions
		if opts.Continue != "" {
			return true, nil, apierrors.NewResourceExpired("continue token expired")
		}
		page := &unstructured.UnstructuredList{}
		page.SetAPIVersion("apps/v1")
		page.SetKind("DeploymentList")
		page.Items = []unstructured.Unstructured{*makeObj("apps/v1", "Deployment", "default", "first")}
		if opts.Limit == 0 {
			page.Items = append(page.Items, *makeObj("apps/v1", "Deployment", "default", "second"))
		} else {
			page.SetContinue("page-2")
		}
		return true, page, nil
	})

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.Len(t, result, 3, "the full list replaces the pages read so far")
	names := namesOf(result)
	assert.True(t, names["web-svc"])
	assert.True(t, names["first"])
	assert.True(t, names["second"])
}

func TestFetch_OtherErrorOnLaterPageSkipsTypeWhole(t *testing.T) {
	client := newFakeClient(makeObj("v1", "Service", "default", "web-svc"))
	client.PrependReactor("list", "deployments", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.ListActionImpl).ListOptions.Continue != "" {
			return true, nil, serviceUnavailable()
		}
		page := &unstructured.UnstructuredList{}
		page.SetAPIVersion("apps/v1")
		page.SetKind("DeploymentList")
		page.Items = []unstructured.Unstructured{*makeObj("apps/v1", "Deployment", "default", "first")}
		page.SetContinue("page-2")
		return true, page, nil
	})

	result, err := Fetch(context.Background(), Connection{Client: client}, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"web-svc": true}, namesOf(result.Objects))
	assert.Equal(t,
		[]Skipped{{
			Kind: kind("apps", "Deployment"), Resource: schema.GroupResource{Group: "apps", Resource: "deployments"},
			Reason: "503", Err: serviceUnavailable(),
		}}, result.Skipped)
	assert.NotContains(t, result.Listed, kind("apps", "Deployment"), "a type read in part is not listed")
}

func TestFetch_ContextCancellation(t *testing.T) {
	t.Run("cancelled before start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		result, err := fetchObjects(ctx, newFakeClient(), Options{Namespace: "default"})
		require.Error(t, err)
		assert.Nil(t, result)
		assert.ErrorIs(t, err, context.Canceled)
	})

	t.Run("cancelled during a list call", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
		listed := 0
		client.PrependReactor("list", "*", func(_ k8stesting.Action) (bool, runtime.Object, error) {
			listed++
			if listed == 3 {
				cancel()
				return true, nil, apierrors.NewTimeoutError("request cancelled", 1)
			}
			return false, nil, nil
		})

		result, err := fetchObjects(ctx, client, Options{Namespace: "default"})
		require.Error(t, err)
		assert.Nil(t, result)
		assert.ErrorIs(t, err, context.Canceled)
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)

		_, err := fetchObjects(ctx, newFakeClient(), Options{Namespace: "default"})
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestFetch_EmptyCluster(t *testing.T) {
	result, err := fetchObjects(context.Background(), newFakeClient(), Options{Namespace: "default"})
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestFetch_ListScopes(t *testing.T) {
	client := newFakeClient()
	var seen []k8stesting.Action
	client.PrependReactor("list", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
		seen = append(seen, a)
		return false, nil, nil
	})

	_, err := fetchObjects(context.Background(), client, Options{Namespace: "ns1"})
	require.NoError(t, err)
	require.Len(t, seen, 21, "22 types minus ClusterRoles in namespace mode")

	for _, a := range seen {
		if a.GetResource().Resource == "clusterrolebindings" {
			assert.Empty(t, a.GetNamespace(), "ClusterRoleBindings are listed at cluster scope")
		} else {
			assert.Equal(t, "ns1", a.GetNamespace())
		}
	}
}

func TestFetch_WithBuildDependencies(t *testing.T) {
	deploy := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]any{
				"name":      "web",
				"namespace": "default",
				"labels":    map[string]any{"app": "web"},
			},
			"spec": map[string]any{
				"selector": map[string]any{
					"matchLabels": map[string]any{"app": "web"},
				},
				"template": map[string]any{
					"metadata": map[string]any{
						"labels": map[string]any{"app": "web"},
					},
					"spec": map[string]any{
						"containers": []any{
							map[string]any{
								"name":  "web",
								"image": "nginx",
								"env": []any{
									map[string]any{
										"name": "DB_PASS",
										"valueFrom": map[string]any{
											"secretKeyRef": map[string]any{
												"name": "db-creds",
												"key":  "password",
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	secret := makeObj("v1", "Secret", "default", "db-creds")
	svc := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Service",
			"metadata": map[string]any{
				"name":      "web-svc",
				"namespace": "default",
			},
			"spec": map[string]any{
				"selector": map[string]any{"app": "web"},
				"ports": []any{
					map[string]any{"port": int64(80)},
				},
			},
		},
	}

	client := newFakeClient(deploy, secret, svc)

	result, err := fetchObjects(context.Background(), client, Options{Namespace: "default"})
	require.NoError(t, err)
	assert.Len(t, result, 3)

	g := dependency.Build(result, dependency.Options{})
	assert.True(t, hasEdge(g, "default/Deployment/web", "default/Secret/db-creds", "env"),
		"expected Deployment/web → Secret/db-creds env edge")
	assert.True(t, hasEdge(g, "default/Service/web-svc", "default/Deployment/web", "selector"),
		"expected Service/web-svc → Deployment/web selector edge")
}
