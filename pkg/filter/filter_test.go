package filter_test

import (
	"fmt"
	"testing"

	"github.com/HMetcalfeW/cartographer/pkg/filter"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func makeObj(kind, name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       kind,
			"metadata": map[string]interface{}{
				"name":      name,
				"namespace": "default",
			},
		},
	}
}

func TestApply(t *testing.T) {
	tests := []struct {
		name         string
		objs         []*unstructured.Unstructured
		excludeKinds []string
		excludeNames []string
		wantCount    int
		wantKinds    []string
	}{
		{
			name:         "empty exclusions returns all",
			objs:         []*unstructured.Unstructured{makeObj("Deployment", "web"), makeObj("ConfigMap", "cfg")},
			excludeKinds: nil,
			excludeNames: nil,
			wantCount:    2,
		},
		{
			name:         "exclude by kind",
			objs:         []*unstructured.Unstructured{makeObj("Deployment", "web"), makeObj("ConfigMap", "cfg"), makeObj("ConfigMap", "other")},
			excludeKinds: []string{"ConfigMap"},
			wantCount:    1,
			wantKinds:    []string{"Deployment"},
		},
		{
			name:         "exclude by name",
			objs:         []*unstructured.Unstructured{makeObj("ConfigMap", "kube-root-ca.crt"), makeObj("ConfigMap", "app-config")},
			excludeNames: []string{"kube-root-ca.crt"},
			wantCount:    1,
			wantKinds:    []string{"ConfigMap"},
		},
		{
			name:         "exclude by kind and name",
			objs:         []*unstructured.Unstructured{makeObj("Secret", "db-creds"), makeObj("ConfigMap", "cfg"), makeObj("Deployment", "web")},
			excludeKinds: []string{"Secret"},
			excludeNames: []string{"cfg"},
			wantCount:    1,
			wantKinds:    []string{"Deployment"},
		},
		{
			name:         "case-insensitive kind matching",
			objs:         []*unstructured.Unstructured{makeObj("ConfigMap", "cfg"), makeObj("Deployment", "web")},
			excludeKinds: []string{"configmap"},
			wantCount:    1,
			wantKinds:    []string{"Deployment"},
		},
		{
			name:         "no matches leaves all",
			objs:         []*unstructured.Unstructured{makeObj("Deployment", "web"), makeObj("Service", "svc")},
			excludeKinds: []string{"ConfigMap"},
			excludeNames: []string{"nonexistent"},
			wantCount:    2,
		},
		{
			name:         "empty input returns empty",
			objs:         []*unstructured.Unstructured{},
			excludeKinds: []string{"ConfigMap"},
			wantCount:    0,
		},
		{
			name:         "all excluded returns empty",
			objs:         []*unstructured.Unstructured{makeObj("ConfigMap", "a"), makeObj("ConfigMap", "b")},
			excludeKinds: []string{"ConfigMap"},
			wantCount:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := filter.Apply(tt.objs, tt.excludeKinds, tt.excludeNames)
			assert.Len(t, result, tt.wantCount)
			if tt.wantKinds != nil {
				for i, obj := range result {
					assert.Equal(t, tt.wantKinds[i], obj.GetKind())
				}
			}
		})
	}
}

// makeNamespacedObj builds an object; an empty namespace leaves the field out.
func makeNamespacedObj(namespace, kind, name string) *unstructured.Unstructured {
	obj := makeObj(kind, name)
	obj.SetNamespace(namespace)
	return obj
}

func captureLogs(t *testing.T) *logtest.Hook {
	t.Helper()
	logger := log.StandardLogger()
	level := logger.GetLevel()
	hooks := logger.ReplaceHooks(make(log.LevelHooks))
	logger.SetLevel(log.DebugLevel)
	hook := logtest.NewLocal(logger)
	t.Cleanup(func() {
		logger.ReplaceHooks(hooks)
		logger.SetLevel(level)
	})
	return hook
}

func entriesAt(hook *logtest.Hook, level log.Level) []*log.Entry {
	var entries []*log.Entry
	for _, e := range hook.AllEntries() {
		if e.Level == level {
			entries = append(entries, e)
		}
	}
	return entries
}

func TestApply_NameForms(t *testing.T) {
	tests := []struct {
		entry     string
		namespace string
		kind      string
		name      string
		want      bool
	}{
		// name
		{entry: "web", namespace: "default", kind: "Deployment", name: "web", want: true},
		{entry: "web", namespace: "prod", kind: "Service", name: "web", want: true},
		{entry: "web", namespace: "", kind: "ConfigMap", name: "web", want: true},
		{entry: "web", namespace: "default", kind: "Deployment", name: "web-2", want: false},
		{entry: "web", namespace: "default", kind: "Deployment", name: "Web", want: false},
		{entry: "web-*", namespace: "default", kind: "Deployment", name: "web-2", want: true},
		{entry: "web-*", namespace: "default", kind: "Deployment", name: "api-2", want: false},
		{entry: "web-*", namespace: "default", kind: "Deployment", name: "Web-2", want: false},
		{entry: "web-?", namespace: "default", kind: "Deployment", name: "web-2", want: true},
		{entry: "web-?", namespace: "default", kind: "Deployment", name: "web-22", want: false},
		{entry: "web-[0-9]", namespace: "default", kind: "Deployment", name: "web-2", want: true},
		{entry: "web-[0-9]", namespace: "default", kind: "Deployment", name: "web-a", want: false},
		{entry: "system:node", namespace: "", kind: "ClusterRole", name: "system:node", want: true},
		{entry: "system:*", namespace: "", kind: "ClusterRole", name: "system:controller:job", want: true},
		{entry: "system:*", namespace: "", kind: "ClusterRole", name: "kubeadm:node", want: false},
		{entry: `team\[1\]`, namespace: "", kind: "ClusterRole", name: "team[1]", want: true},
		{entry: `team\[1\]`, namespace: "", kind: "ClusterRole", name: "team1", want: false},

		// Kind/name
		{entry: "Deployment/web", namespace: "default", kind: "Deployment", name: "web", want: true},
		{entry: "deployment/web", namespace: "default", kind: "Deployment", name: "web", want: true},
		{entry: "DEPLOYMENT/web", namespace: "", kind: "Deployment", name: "web", want: true},
		{entry: "Deployment/web", namespace: "default", kind: "Service", name: "web", want: false},
		{entry: "Deployment/web", namespace: "default", kind: "Deployment", name: "Web", want: false},
		{entry: "Deployment/web", namespace: "default", kind: "Deployment", name: "api", want: false},
		{entry: "*set/web", namespace: "default", kind: "StatefulSet", name: "web", want: true},
		{entry: "*Set/web", namespace: "default", kind: "DaemonSet", name: "web", want: true},
		{entry: "*Set/web", namespace: "default", kind: "Deployment", name: "web", want: false},
		{entry: "ClusterRole/system:*", namespace: "", kind: "ClusterRole", name: "system:node", want: true},
		{entry: "ClusterRole/system:*", namespace: "", kind: "ClusterRoleBinding", name: "system:node", want: false},
		{entry: "clusterrolebinding/system:controller:*", namespace: "", kind: "ClusterRoleBinding", name: "system:controller:job", want: true},

		// namespace/Kind/name
		{entry: "prod/Deployment/web", namespace: "prod", kind: "Deployment", name: "web", want: true},
		{entry: "prod/deployment/web", namespace: "prod", kind: "Deployment", name: "web", want: true},
		{entry: "prod/Deployment/web", namespace: "default", kind: "Deployment", name: "web", want: false},
		{entry: "prod/Deployment/web", namespace: "Prod", kind: "Deployment", name: "web", want: false},
		{entry: "prod/Deployment/web", namespace: "prod", kind: "Service", name: "web", want: false},
		{entry: "prod/Deployment/web", namespace: "prod", kind: "Deployment", name: "Web", want: false},
		{entry: "prod-*/Deployment/web", namespace: "prod-eu", kind: "Deployment", name: "web", want: true},
		{entry: "prod-*/Deployment/web", namespace: "staging", kind: "Deployment", name: "web", want: false},
		{entry: "prod/*/*", namespace: "prod", kind: "Secret", name: "db", want: true},
		{entry: "prod/*/*", namespace: "dev", kind: "Secret", name: "db", want: false},

		// objects with no namespace
		{entry: "prod/Deployment/web", namespace: "", kind: "Deployment", name: "web", want: false},
		{entry: "default/Deployment/web", namespace: "", kind: "Deployment", name: "web", want: false},
		{entry: "?*/Deployment/web", namespace: "", kind: "Deployment", name: "web", want: false},
		{entry: "**/Deployment/web", namespace: "", kind: "Deployment", name: "web", want: false},
		{entry: "*/Deployment/web", namespace: "", kind: "Deployment", name: "web", want: true},
		{entry: "*/Deployment/web", namespace: "prod", kind: "Deployment", name: "web", want: true},
		{entry: "*/Deployment/web", namespace: "", kind: "Service", name: "web", want: false},
		{entry: "*/ClusterRole/system:*", namespace: "", kind: "ClusterRole", name: "system:node", want: true},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s against %q %s %s", tt.entry, tt.namespace, tt.kind, tt.name), func(t *testing.T) {
			hook := captureLogs(t)
			objs := []*unstructured.Unstructured{makeNamespacedObj(tt.namespace, tt.kind, tt.name)}

			result := filter.Apply(objs, nil, []string{tt.entry})

			if tt.want {
				assert.Empty(t, result)
			} else {
				assert.Equal(t, objs, result)
			}
			assert.Empty(t, entriesAt(hook, log.WarnLevel))
		})
	}
}

func TestApply_InvalidNameEntry(t *testing.T) {
	objs := []*unstructured.Unstructured{
		makeNamespacedObj("prod", "Deployment", "web"),
		makeNamespacedObj("", "ClusterRole", "web["),
		makeNamespacedObj("", "ClusterRole", `web\`),
		makeNamespacedObj("default", "Service", "web"),
		makeNamespacedObj("default", "Pod", ""),
	}
	tests := []struct {
		name    string
		entry   string
		wantErr string
	}{
		{name: "unclosed class", entry: "web[", wantErr: "syntax error in pattern"},
		{name: "trailing escape", entry: `web\`, wantErr: "syntax error in pattern"},
		{name: "bad pattern after a star", entry: "w*[", wantErr: "syntax error in pattern"},
		{name: "bad name pattern", entry: "Deployment/web[", wantErr: "syntax error in pattern"},
		{name: "bad kind pattern", entry: "prod/[/web", wantErr: "syntax error in pattern"},
		{name: "bad namespace pattern", entry: "[/Deployment/web", wantErr: "syntax error in pattern"},
		{name: "empty entry", entry: "", wantErr: "empty part"},
		{name: "empty kind", entry: "/web", wantErr: "empty part"},
		{name: "empty name", entry: "Deployment/", wantErr: "empty part"},
		{name: "empty namespace", entry: "/Deployment/web", wantErr: "empty part"},
		{name: "empty middle part", entry: "prod//web", wantErr: "empty part"},
		{name: "four parts", entry: "apps/prod/Deployment/web", wantErr: "more than three parts"},
		{name: "four glob parts", entry: "*/*/*/*", wantErr: "more than three parts"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook := captureLogs(t)

			result := filter.Apply(objs, nil, []string{tt.entry})

			assert.Equal(t, objs, result)
			warnings := entriesAt(hook, log.WarnLevel)
			require.Len(t, warnings, 1)
			assert.Equal(t, tt.entry, warnings[0].Data["entry"])
			assert.NotEmpty(t, warnings[0].Data["func"])
			err, ok := warnings[0].Data[log.ErrorKey].(error)
			require.True(t, ok)
			assert.EqualError(t, err, tt.wantErr)
		})
	}
}

func TestApply_InvalidEntryLeavesValidOnesActive(t *testing.T) {
	hook := captureLogs(t)
	objs := []*unstructured.Unstructured{
		makeObj("Deployment", "web"),
		makeObj("Service", "web"),
		makeObj("ConfigMap", "cfg"),
	}

	result := filter.Apply(objs, nil, []string{"web[", "Service/web", "cfg"})

	assert.Equal(t, objs[:1], result)
	assert.Len(t, entriesAt(hook, log.WarnLevel), 1)
}

func TestApply_KindsTakeNoGlobs(t *testing.T) {
	objs := []*unstructured.Unstructured{makeObj("ConfigMap", "cfg"), makeObj("Secret", "db")}

	for _, kind := range []string{"Config*", "*", "Secre?", "Secret/db", "default/Secret/db"} {
		t.Run(kind, func(t *testing.T) {
			assert.Equal(t, objs, filter.Apply(objs, []string{kind}, nil))
		})
	}
}

func TestApply_LogsEachExclusionOnce(t *testing.T) {
	hook := captureLogs(t)
	objs := []*unstructured.Unstructured{
		makeObj("Secret", "db"),
		makeObj("ConfigMap", "cfg"),
		makeObj("Deployment", "web"),
	}

	filter.Apply(objs, []string{"secret"}, []string{"db", "cfg"})

	got := map[any]any{}
	count := 0
	for _, e := range entriesAt(hook, log.DebugLevel) {
		if id, ok := e.Data["id"]; ok {
			got[id] = e.Data["reason"]
			count++
		}
	}
	assert.Equal(t, 2, count)
	assert.Equal(t, map[any]any{"Secret/db": "kind", "ConfigMap/cfg": "name"}, got)
}
