package cluster

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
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
- name: ctx-b
  context:
    cluster: test-cluster
    user: test-user
current-context: ctx-a
`

func listKinds() map[schema.GroupVersionResource]string {
	kinds := make(map[schema.GroupVersionResource]string, len(supportedResources))
	for _, rt := range supportedResources {
		kinds[rt.gvr] = rt.listKind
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

func captureLogs(t *testing.T, level log.Level) *logtest.Hook {
	t.Helper()
	logger := log.StandardLogger()
	prev := logger.GetLevel()
	logger.SetLevel(level)
	hook := logtest.NewGlobal()
	t.Cleanup(func() {
		logger.SetLevel(prev)
		logger.ReplaceHooks(make(log.LevelHooks))
	})
	return hook
}

func entriesAt(hook *logtest.Hook, level log.Level) []*log.Entry {
	var out []*log.Entry
	for _, e := range hook.AllEntries() {
		if e.Level == level {
			out = append(out, e)
		}
	}
	return out
}

func writeKubeconfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(testKubeconfig), 0o600))
	t.Setenv("KUBECONFIG", path)
	return path
}

func TestSupportedResources_Table(t *testing.T) {
	assert.Len(t, supportedResources, 20)

	seen := make(map[schema.GroupVersionResource]bool)
	var clusterScoped []string
	for _, rt := range supportedResources {
		assert.False(t, seen[rt.gvr], "duplicate GVR %s", rt.gvr)
		seen[rt.gvr] = true
		assert.NotEmpty(t, rt.listKind, rt.gvr.String())
		if rt.clusterScoped {
			clusterScoped = append(clusterScoped, rt.gvr.Resource)
		}
	}
	assert.ElementsMatch(t, []string{"clusterroles", "clusterrolebindings"}, clusterScoped)
}

func TestNewClient(t *testing.T) {
	t.Run("explicit path and context", func(t *testing.T) {
		path := writeKubeconfig(t)
		client, err := NewClient(path, "ctx-b")
		require.NoError(t, err)
		assert.NotNil(t, client)
	})

	t.Run("explicit path and default context", func(t *testing.T) {
		path := writeKubeconfig(t)
		client, err := NewClient(path, "")
		require.NoError(t, err)
		assert.NotNil(t, client)
	})

	t.Run("path resolved from KUBECONFIG", func(t *testing.T) {
		writeKubeconfig(t)
		client, err := NewClient("", "")
		require.NoError(t, err)
		assert.NotNil(t, client)
	})

	t.Run("nonexistent context", func(t *testing.T) {
		path := writeKubeconfig(t)
		client, err := NewClient(path, "no-such-context")
		require.Error(t, err)
		assert.Nil(t, client)
		assert.Contains(t, err.Error(), "failed to build kubeconfig")
	})

	t.Run("nonexistent path", func(t *testing.T) {
		writeKubeconfig(t)
		missing := filepath.Join(t.TempDir(), "missing")
		client, err := NewClient(missing, "")
		require.Error(t, err)
		assert.Nil(t, client)
		assert.Contains(t, err.Error(), "failed to build kubeconfig")
	})

	t.Run("invalid kubeconfig content", func(t *testing.T) {
		writeKubeconfig(t)
		bad := filepath.Join(t.TempDir(), "bad")
		require.NoError(t, os.WriteFile(bad, []byte("clusters: [not: valid"), 0o600))
		client, err := NewClient(bad, "")
		require.Error(t, err)
		assert.Nil(t, client)
	})
}

func TestBuildRESTConfig_Timeout(t *testing.T) {
	path := writeKubeconfig(t)

	config, err := buildRESTConfig(path, "")
	require.NoError(t, err)
	assert.Equal(t, defaultRequestTimeout, config.Timeout)
	assert.Equal(t, 60*time.Second, defaultRequestTimeout)
}

func TestBuildRESTConfig_NoClientRateLimit(t *testing.T) {
	path := writeKubeconfig(t)

	config, err := buildRESTConfig(path, "")
	require.NoError(t, err)
	assert.Equal(t, float32(-1), config.QPS)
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

func TestFetchResources_Basic(t *testing.T) {
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "default", "web"),
		makeObj("v1", "Service", "default", "web-svc"),
		makeObj("v1", "Secret", "default", "db-creds"),
	)

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.Len(t, result, 3)

	names := namesOf(result)
	assert.True(t, names["web"])
	assert.True(t, names["web-svc"])
	assert.True(t, names["db-creds"])
}

func TestFetchResources_AllNamespaces(t *testing.T) {
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "ns1", "app1"),
		makeObj("apps/v1", "Deployment", "ns2", "app2"),
		makeObj("v1", "Service", "ns1", "svc1"),
	)

	result, err := FetchResources(context.Background(), client, "", true)
	require.NoError(t, err)
	assert.Len(t, result, 3)
}

func TestFetchResources_NamespaceScoped(t *testing.T) {
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "ns1", "app1"),
		makeObj("apps/v1", "Deployment", "ns2", "app2"),
	)

	result, err := FetchResources(context.Background(), client, "ns1", false)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "app1", result[0].GetName())
}

func TestFetchResources_ClusterScopedInNamespaceMode(t *testing.T) {
	objs := []runtime.Object{
		makeObj("apps/v1", "Deployment", "default", "web"),
		makeObj("rbac.authorization.k8s.io/v1", "ClusterRole", "", "admin"),
		makeObj("rbac.authorization.k8s.io/v1", "ClusterRoleBinding", "", "admin-binding"),
	}
	client := newFakeClient(objs...)

	// Namespace mode: no ClusterRoles, and a binding with no ServiceAccount subject is dropped.
	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	require.Len(t, result, 1)
	assert.Equal(t, "Deployment", result[0].GetKind())

	// All-namespaces: includes cluster-scoped resources.
	resultAll, err := FetchResources(context.Background(), client, "", true)
	require.NoError(t, err)
	kinds := kindsOf(resultAll)
	assert.True(t, kinds["Deployment"])
	assert.True(t, kinds["ClusterRole"])
	assert.True(t, kinds["ClusterRoleBinding"])
}

func TestFetchResources_NamespaceModeClusterRoleBindings(t *testing.T) {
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
		result, err := FetchResources(context.Background(), client, ns, false)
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
		result, err := FetchResources(context.Background(), client, "", true)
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

func TestFetchResources_NamespaceModeProducesCleanGraph(t *testing.T) {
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

	result, err := FetchResources(context.Background(), client, ns, false)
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

func TestFetchResources_NotFoundIsSkippedQuietly(t *testing.T) {
	hook := captureLogs(t, log.DebugLevel)
	client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
	failList(client, "ingresses", apierrors.NewNotFound(
		schema.GroupResource{Group: "networking.k8s.io", Resource: "ingresses"}, "",
	))

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.True(t, kindsOf(result)["Deployment"])

	assert.Empty(t, entriesAt(hook, log.WarnLevel), "NotFound must not warn")
	var debugMessages []string
	for _, e := range entriesAt(hook, log.DebugLevel) {
		debugMessages = append(debugMessages, e.Message)
	}
	assert.Contains(t, debugMessages, "Resource type not served")
}

func TestFetchResources_ForbiddenWarnsAndContinues(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "default", "web"),
		makeObj("v1", "Secret", "default", "db-creds"),
		makeObj("v1", "Service", "default", "web-svc"),
	)
	failList(client, "secrets", apierrors.NewForbidden(
		schema.GroupResource{Resource: "secrets"}, "", fmt.Errorf("forbidden"),
	))

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)

	kinds := kindsOf(result)
	assert.True(t, kinds["Deployment"])
	assert.True(t, kinds["Service"])
	assert.False(t, kinds["Secret"])

	warns := entriesAt(hook, log.WarnLevel)
	require.Len(t, warns, 2, "one per-type warning plus the summary")
	assert.Equal(t, "Not permitted to list resource type", warns[0].Message)
	assert.Equal(t, "/v1, Resource=secrets", warns[0].Data["gvr"])
	assert.Equal(t, "default", warns[0].Data["namespace"])
	assert.Contains(t, warns[1].Message, "skipped resource types: [secrets (forbidden)]")
}

func TestFetchResources_OtherErrorSkipsTypeAndContinues(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
	client := newFakeClient(
		makeObj("apps/v1", "Deployment", "default", "web"),
		makeObj("v1", "Secret", "default", "db-creds"),
	)
	failList(client, "horizontalpodautoscalers", serviceUnavailable())
	failList(client, "secrets", apierrors.NewForbidden(
		schema.GroupResource{Resource: "secrets"}, "", fmt.Errorf("forbidden"),
	))

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"Deployment": true}, kindsOf(result))

	warns := entriesAt(hook, log.WarnLevel)
	require.Len(t, warns, 3)
	var failed *log.Entry
	for _, w := range warns {
		if w.Message == "Failed to list resource type" {
			failed = w
		}
	}
	require.NotNil(t, failed)
	assert.Equal(t, "autoscaling/v2, Resource=horizontalpodautoscalers", failed.Data["gvr"])
	assert.Error(t, failed.Data["error"].(error))

	summary := warns[len(warns)-1].Message
	assert.Contains(t, summary, "secrets (forbidden)")
	assert.Contains(t, summary, "horizontalpodautoscalers (503)")
}

func TestFetchResources_ShortReasonsInSummary(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
	client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
	failList(client, "pods", apierrors.NewTooManyRequests("slow down", 1))

	_, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)

	warns := entriesAt(hook, log.WarnLevel)
	require.NotEmpty(t, warns)
	summary := warns[len(warns)-1].Message
	assert.Contains(t, summary, "pods (429)")
	assert.NotContains(t, summary, "slow down")
}

func TestFetchResources_OnlyTransportErrors(t *testing.T) {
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
			wantListed: 19,
		},
		{
			name: "url error reports the host only",
			err: &url.Error{
				Op: "Get", URL: "https://api.example.test:6443/api/v1/namespaces/default/pods?limit=500", Err: refused,
			},
			wantMsg:    "cannot reach API server api.example.test:6443: dial tcp 127.0.0.1:6443: connect: connection refused",
			wantListed: 19,
		},
		{
			name:       "plain error",
			err:        errors.New("connection reset"),
			wantMsg:    "cannot reach API server: connection reset",
			wantListed: 19,
		},
		{
			name:       "url error with unparseable URL",
			err:        &url.Error{Op: "Get", URL: "://bad", Err: refused},
			wantMsg:    "cannot reach API server: dial tcp 127.0.0.1:6443: connect: connection refused",
			wantListed: 19,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hook := captureLogs(t, log.InfoLevel)
			client := newFakeClient()
			listed := 0
			client.PrependReactor("list", "*", func(_ k8stesting.Action) (bool, runtime.Object, error) {
				listed++
				return true, nil, tc.err
			})

			result, err := FetchResources(context.Background(), client, "default", false)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.Equal(t, tc.wantMsg, err.Error())
			assert.NotContains(t, err.Error(), "/api/v1")
			assert.Equal(t, tc.wantListed, listed)
			assert.Empty(t, entriesAt(hook, log.WarnLevel), "no per-type warnings for transport errors")
		})
	}
}

func TestFetchResources_WarningOmitsRequestURL(t *testing.T) {
	cause := errors.New("EOF")
	hook := captureLogs(t, log.InfoLevel)
	client := newFakeClient()
	failList(client, "secrets", &url.Error{
		Op: "Get", URL: "https://someone@api.example.test:6443/api/v1/secrets?limit=500", Err: cause,
	})

	_, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)

	warns := entriesAt(hook, log.WarnLevel)
	require.Len(t, warns, 2)
	assert.Equal(t, cause, warns[0].Data["error"])
}

func TestFetchResources_AllTypesFailing(t *testing.T) {
	cause := apierrors.NewServiceUnavailable("api server down")

	t.Run("no successful list returns one short error naming the count and first cause", func(t *testing.T) {
		client := newFakeClient()
		failList(client, "*", cause)

		result, err := FetchResources(context.Background(), client, "default", false)
		require.Error(t, err)
		assert.Nil(t, result)
		assert.ErrorIs(t, err, cause)
		assert.True(t, apierrors.IsServiceUnavailable(err))
		assert.Contains(t, err.Error(), "failed to list any resource type (19 failed)")
		assert.Contains(t, err.Error(), "failed to list deployments")
		assert.NotContains(t, err.Error(), "daemonsets", "only the first cause is reported")
	})

	t.Run("a NotFound among the failures does not rescue the run", func(t *testing.T) {
		client := newFakeClient()
		failList(client, "*", cause)
		failList(client, "ingresses", apierrors.NewNotFound(schema.GroupResource{Resource: "ingresses"}, ""))

		result, err := FetchResources(context.Background(), client, "default", false)
		require.Error(t, err)
		assert.Nil(t, result)
		assert.Contains(t, err.Error(), "(18 failed)")
	})

	t.Run("a single success is enough", func(t *testing.T) {
		client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
		failList(client, "secrets", cause)

		result, err := FetchResources(context.Background(), client, "default", false)
		require.NoError(t, err)
		assert.Len(t, result, 1)
	})
}

func TestFetchResources_NothingServed(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
	client := newFakeClient()
	failList(client, "*", apierrors.NewNotFound(schema.GroupResource{Resource: "x"}, ""))

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.Empty(t, result)

	warns := entriesAt(hook, log.WarnLevel)
	require.Len(t, warns, 1)
	assert.Equal(t, "no supported resource types are served by this cluster", warns[0].Message)
}

func TestFetchResources_ClusterRoleBindingForbiddenInNamespaceMode(t *testing.T) {
	forbidden := apierrors.NewForbidden(
		schema.GroupResource{Group: "rbac.authorization.k8s.io", Resource: "clusterrolebindings"}, "",
		fmt.Errorf("forbidden"),
	)

	t.Run("namespace mode logs at Info and is not a skipped type", func(t *testing.T) {
		hook := captureLogs(t, log.InfoLevel)
		client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
		failList(client, "clusterrolebindings", forbidden)

		result, err := FetchResources(context.Background(), client, "default", false)
		require.NoError(t, err)
		assert.True(t, kindsOf(result)["Deployment"])

		assert.Empty(t, entriesAt(hook, log.WarnLevel), "expected for namespace-limited users")
		var infos []string
		for _, e := range entriesAt(hook, log.InfoLevel) {
			infos = append(infos, e.Message)
		}
		assert.Contains(t, infos,
			"Cannot list clusterrolebindings at cluster scope; "+
				"cluster-level grants to this namespace's ServiceAccounts are not shown")
	})

	t.Run("it does not count as a failure for the unusable-cluster rule", func(t *testing.T) {
		client := newFakeClient()
		failList(client, "*", apierrors.NewNotFound(schema.GroupResource{Resource: "x"}, ""))
		failList(client, "clusterrolebindings", forbidden)

		result, err := FetchResources(context.Background(), client, "default", false)
		require.NoError(t, err)
		assert.Empty(t, result)
	})

	t.Run("all-namespaces mode still warns", func(t *testing.T) {
		hook := captureLogs(t, log.InfoLevel)
		client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
		failList(client, "clusterrolebindings", forbidden)

		_, err := FetchResources(context.Background(), client, "", true)
		require.NoError(t, err)

		warns := entriesAt(hook, log.WarnLevel)
		require.Len(t, warns, 2)
		assert.Contains(t, warns[1].Message, "clusterrolebindings (forbidden)")
	})
}

func TestFetchResources_OutcomeTable(t *testing.T) {
	notFound := apierrors.NewNotFound(schema.GroupResource{Resource: "x"}, "")
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "x"}, "", errors.New("forbidden"))
	transport := &url.Error{
		Op: "Get", URL: "https://api.example.test:6443/apis/apps/v1/deployments?limit=500", Err: errors.New("EOF"),
	}

	tests := []struct {
		name string
		// every is the error for each type that perType does not name; nil lists it.
		every    error
		perType  map[string]error
		wantErr  []string
		wantIs   error
		wantWarn []string
	}{
		{
			name:    "one listed type turns every failure into a warning, in table order",
			perType: map[string]error{"secrets": transport, "pods": serviceUnavailable(), "jobs": notFound},
			wantWarn: []string{
				"Failed to list resource type",
				"Failed to list resource type",
				"Graph is incomplete, skipped resource types: [pods (503), secrets (unreachable)]",
			},
		},
		{
			name:     "all types not served",
			every:    notFound,
			wantWarn: []string{"no supported resource types are served by this cluster"},
		},
		{
			name:    "status and transport failures with nothing listed",
			every:   transport,
			perType: map[string]error{"statefulsets": serviceUnavailable(), "secrets": forbidden, "jobs": notFound},
			wantErr: []string{
				"failed to list any resource type (18 failed): failed to list statefulsets: backend down",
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
			wantErr: []string{"(18 failed)"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hook := captureLogs(t, log.InfoLevel)
			client := newFakeClient(makeObj("apps/v1", "Deployment", "default", "web"))
			client.PrependReactor("list", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
				if err, ok := tc.perType[a.GetResource().Resource]; ok {
					return true, nil, err
				}
				return tc.every != nil, nil, tc.every
			})

			result, err := FetchResources(context.Background(), client, "default", false)
			if tc.wantErr == nil {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Nil(t, result)
				for _, want := range tc.wantErr {
					assert.Contains(t, err.Error(), want)
				}
			}
			if tc.wantIs != nil {
				assert.ErrorIs(t, err, tc.wantIs)
			}

			var warns []string
			for _, e := range entriesAt(hook, log.WarnLevel) {
				warns = append(warns, e.Message)
			}
			assert.Equal(t, tc.wantWarn, warns)
		})
	}
}

func TestFetchResources_Pagination(t *testing.T) {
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

	result, err := FetchResources(context.Background(), client, "default", false)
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

func TestFetchResources_ExpiredContinueTokenFallsBackToFullList(t *testing.T) {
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

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.Len(t, result, 3, "the full list replaces the pages read so far")
	names := namesOf(result)
	assert.True(t, names["web-svc"])
	assert.True(t, names["first"])
	assert.True(t, names["second"])
}

func TestFetchResources_OtherErrorOnLaterPageSkipsTypeWhole(t *testing.T) {
	hook := captureLogs(t, log.InfoLevel)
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

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"web-svc": true}, namesOf(result))

	warns := entriesAt(hook, log.WarnLevel)
	require.Len(t, warns, 2)
	assert.Contains(t, warns[1].Message, "deployments (503)")
}

func TestFetchResources_ContextCancellation(t *testing.T) {
	t.Run("cancelled before start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		result, err := FetchResources(ctx, newFakeClient(), "default", false)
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

		result, err := FetchResources(ctx, client, "default", false)
		require.Error(t, err)
		assert.Nil(t, result)
		assert.ErrorIs(t, err, context.Canceled)
	})

	t.Run("deadline exceeded", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)

		_, err := FetchResources(ctx, newFakeClient(), "default", false)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
}

func TestFetchResources_EmptyCluster(t *testing.T) {
	result, err := FetchResources(context.Background(), newFakeClient(), "default", false)
	require.NoError(t, err)
	assert.Empty(t, result)
}

func TestFetchResources_ListScopes(t *testing.T) {
	client := newFakeClient()
	var seen []k8stesting.Action
	client.PrependReactor("list", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
		seen = append(seen, a)
		return false, nil, nil
	})

	_, err := FetchResources(context.Background(), client, "ns1", false)
	require.NoError(t, err)
	require.Len(t, seen, 19, "20 types minus ClusterRoles in namespace mode")

	for _, a := range seen {
		if a.GetResource().Resource == "clusterrolebindings" {
			assert.Empty(t, a.GetNamespace(), "ClusterRoleBindings are listed at cluster scope")
		} else {
			assert.Equal(t, "ns1", a.GetNamespace())
		}
	}
}

func TestFetchResources_WithBuildDependencies(t *testing.T) {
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

	result, err := FetchResources(context.Background(), client, "default", false)
	require.NoError(t, err)
	assert.Len(t, result, 3)

	g := dependency.Build(result, dependency.Options{})
	assert.True(t, hasEdge(g, "default/Deployment/web", "default/Secret/db-creds", "env"),
		"expected Deployment/web → Secret/db-creds env edge")
	assert.True(t, hasEdge(g, "default/Service/web-svc", "default/Deployment/web", "selector"),
		"expected Service/web-svc → Deployment/web selector edge")
}
