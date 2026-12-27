package cmd

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/internal/logtest"
)

const (
	// Nothing listens on these loopback ports, so no test reaches a cluster.
	harmlessServer = "127.0.0.1:1"
	plantedServer  = "127.0.0.1:9"

	localCluster = "cluster:\n  kubeconfig: /local/kubeconfig\n  context: local-ctx\n"
	homeCluster  = "cluster:\n  kubeconfig: /home/kubeconfig\n  context: home-ctx\n"

	oneObject = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n"
)

type sandbox struct {
	home string
	work string
	// logs holds what a direct call logs. Main logs to its own stderr.
	logs *logtest.Recorder
}

// isolate gives a test its own home, working directory, kubeconfig and logger,
// and restores them afterwards.
func isolate(t *testing.T) sandbox {
	t.Helper()
	s := sandbox{home: t.TempDir(), work: t.TempDir()}

	t.Setenv("HOME", s.home)
	t.Setenv("KUBECONFIG", writeKubeconfig(t, "https://"+harmlessServer))
	t.Chdir(s.work)

	s.logs = logtest.Capture(t, slog.LevelInfo)
	return s
}

// unknownHomes break HOME in the ways that leave no home directory to trust.
// An empty or relative HOME would otherwise name the working directory.
var unknownHomes = []struct {
	name     string
	breakEnv func(t *testing.T)
}{
	{name: "HOME unset", breakEnv: func(t *testing.T) {
		t.Helper()
		t.Setenv("HOME", "") // restores HOME after the test
		require.NoError(t, os.Unsetenv("HOME"))
	}},
	{name: "HOME empty", breakEnv: func(t *testing.T) {
		t.Helper()
		t.Setenv("HOME", "")
	}},
	{name: "HOME relative", breakEnv: func(t *testing.T) {
		t.Helper()
		t.Setenv("HOME", ".")
	}},
}

// workUnderHome moves to a directory below home, where cloned repositories
// usually are.
func (s *sandbox) workUnderHome(t *testing.T) {
	t.Helper()
	s.work = filepath.Join(s.home, "sub")
	require.NoError(t, os.Mkdir(s.work, 0o700))
	t.Chdir(s.work)
}

func (s sandbox) warnings() []string {
	return s.logs.Messages(slog.LevelWarn)
}

// ignoredWarnings returns the warnings that tell the user to pass --config.
func (s sandbox) ignoredWarnings() []string {
	var messages []string
	for _, m := range s.warnings() {
		if strings.Contains(m, "--config") {
			messages = append(messages, m)
		}
	}
	return messages
}

func assertCluster(t *testing.T, cfg config, kubeconfig, context string) {
	t.Helper()
	assert.Equal(t, clusterConfig{Kubeconfig: kubeconfig, Context: context}, cfg.Cluster)
}

// mustLoad loads the config as a command without --config does.
func mustLoad(t *testing.T) config {
	t.Helper()
	cfg, err := loadConfig("")
	require.NoError(t, err)
	return cfg
}

func TestLoadConfig_ClusterSettings(t *testing.T) {
	tests := []struct {
		name           string
		home           string
		localName      string
		local          string
		wantKubeconfig string
		wantContext    string
		wantWarning    bool
		wantErr        string
	}{
		{name: "local file is ignored", local: localCluster, wantWarning: true},
		{
			name: "home file replaces the local one", home: homeCluster, local: localCluster,
			wantKubeconfig: "/home/kubeconfig", wantContext: "home-ctx", wantWarning: true,
		},
		{
			name: "home file applies when the local file only sets exclude",
			home: homeCluster, local: "exclude:\n  kinds: []\n",
			wantKubeconfig: "/home/kubeconfig", wantContext: "home-ctx",
		},
		{name: "local context alone", local: "cluster:\n  context: local-ctx\n", wantWarning: true},
		{name: "local kubeconfig alone", local: "cluster:\n  kubeconfig: /local/kubeconfig\n", wantWarning: true},
		{name: "local empty values set nothing", local: "cluster:\n  kubeconfig: \"\"\n  context: \"\"\n"},
		{
			name: "keys in another case", local: "Cluster:\n  KubeConfig: /local/kubeconfig\n",
			wantErr: `unknown field "Cluster": use "cluster"`,
		},
		{
			name:    "dotted keys",
			local:   "cluster.kubeconfig: /local/kubeconfig\ncluster.context: local-ctx\n",
			wantErr: `unknown field "cluster.`,
		},
		{
			name: "another file format is not read", localName: ".cartographer.json",
			local: `{"cluster": {"kubeconfig": "/local/kubeconfig", "context": "local-ctx"}}`,
		},
		{
			name: "home file alone", home: homeCluster,
			wantKubeconfig: "/home/kubeconfig", wantContext: "home-ctx",
		},
		{name: "no config file"},
		{
			name: "malformed local file is an error", home: homeCluster, local: "cluster: [\n",
			wantErr: "did not find expected node content",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := isolate(t)
			localName := tc.localName
			if localName == "" {
				localName = configName
			}
			writeFile(t, filepath.Join(s.home, configName), tc.home)
			writeFile(t, filepath.Join(s.work, localName), tc.local)

			cfg, err := loadConfig("")

			assertCluster(t, cfg, tc.wantKubeconfig, tc.wantContext)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.ErrorContains(t, err, fmt.Sprintf("%q", filepath.Join(s.work, localName)))
				return
			}
			require.NoError(t, err)
			if !tc.wantWarning {
				assert.Empty(t, s.ignoredWarnings())
				return
			}
			warnings := s.ignoredWarnings()
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], filepath.Join(filepath.Base(s.work), localName))
			assert.Contains(t, warnings[0], "Use --config with this file only if you trust it")
			quoted := fmt.Sprintf("%q", filepath.Join(s.work, localName))
			assert.Equal(t, 1, strings.Count(warnings[0], strings.Trim(quoted, `"`)), "the path appears once")
		})
	}
}

func TestLoadConfig_LocalExcludeAloneWarnsAboutNothing(t *testing.T) {
	for _, envContext := range []string{"", "env-ctx"} {
		t.Run("CLUSTER.CONTEXT="+envContext, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.work, configName), "exclude:\n  kinds: []\n")
			t.Setenv("CLUSTER.CONTEXT", envContext)

			cfg := mustLoad(t)

			assert.Empty(t, s.warnings())
			assertCluster(t, cfg, "", "")
		})
	}
}

func TestLoadConfig_LocalFileKeepsOtherSettings(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.work, configName),
		localCluster+"exclude:\n  kinds: [Secret]\n  names: [web]\n")

	cfg := mustLoad(t)

	assert.Equal(t, excludeConfig{Kinds: []string{"Secret"}, Names: []string{"web"}}, cfg.Exclude)
}

// A file cannot hide the warning about itself: there is no log level to set.
func TestLoadConfig_WarningSurvivesLocalLogLevel(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.work, configName), localCluster+"log:\n  level: panic\n")

	cfg, err := loadConfig("")

	require.ErrorContains(t, err, `unknown field "log"`)
	assertCluster(t, cfg, "", "")
	assert.True(t, slog.Default().Enabled(t.Context(), slog.LevelWarn))
}

func TestLoadConfig_ExplicitConfigIsTrusted(t *testing.T) {
	for _, name := range []string{configName, "elsewhere.yaml"} {
		t.Run(name, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.home, configName), homeCluster)
			writeFile(t, filepath.Join(s.work, name), localCluster)
			cfg, err := loadConfig(name)

			require.NoError(t, err)
			assertCluster(t, cfg, "/local/kubeconfig", "local-ctx")
			assert.Empty(t, s.ignoredWarnings())
		})
	}
}

func TestLoadConfig_HomeDirectory(t *testing.T) {
	t.Run("running in home", func(t *testing.T) {
		s := isolate(t)
		writeFile(t, filepath.Join(s.home, configName), homeCluster)
		t.Chdir(s.home)

		cfg := mustLoad(t)

		assertCluster(t, cfg, "/home/kubeconfig", "home-ctx")
		assert.Empty(t, s.ignoredWarnings())
	})

	t.Run("running in a subdirectory of home", func(t *testing.T) {
		s := isolate(t)
		writeFile(t, filepath.Join(s.home, configName), homeCluster)
		s.workUnderHome(t)
		writeFile(t, filepath.Join(s.work, configName), localCluster)

		cfg := mustLoad(t)

		assertCluster(t, cfg, "/home/kubeconfig", "home-ctx")
		assert.Len(t, s.ignoredWarnings(), 1)
	})

	t.Run("running in home through a symlink", func(t *testing.T) {
		s := isolate(t)
		writeFile(t, filepath.Join(s.home, configName), homeCluster)
		link := filepath.Join(s.work, "home-link")
		require.NoError(t, os.Symlink(s.home, link))
		t.Chdir(link)

		cfg := mustLoad(t)

		assertCluster(t, cfg, "/home/kubeconfig", "home-ctx")
		assert.Empty(t, s.ignoredWarnings())
	})

	t.Run("home file symlinked from elsewhere", func(t *testing.T) {
		s := isolate(t)
		dotfile := filepath.Join(t.TempDir(), "cartographer.yaml")
		writeFile(t, dotfile, homeCluster)
		require.NoError(t, os.Symlink(dotfile, filepath.Join(s.home, configName)))
		t.Chdir(s.home)

		cfg := mustLoad(t)

		assertCluster(t, cfg, "/home/kubeconfig", "home-ctx")
		assert.Empty(t, s.ignoredWarnings())
	})

	t.Run("local symlink to a file elsewhere", func(t *testing.T) {
		s := isolate(t)
		target := filepath.Join(s.home, "shared.yaml")
		writeFile(t, target, localCluster)
		require.NoError(t, os.Symlink(target, filepath.Join(s.work, configName)))

		cfg := mustLoad(t)

		assertCluster(t, cfg, "", "")
		assert.Len(t, s.ignoredWarnings(), 1)
	})

	for _, home := range unknownHomes {
		t.Run(home.name, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.work, configName), localCluster)
			home.breakEnv(t)

			cfg := mustLoad(t)

			assertCluster(t, cfg, "", "")
			assert.Len(t, s.ignoredWarnings(), 1)
		})
	}
}

func TestLoadConfig_EnvironmentIsNotBound(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.home, configName), homeCluster)
	writeFile(t, filepath.Join(s.work, configName), localCluster)
	t.Setenv("CLUSTER.CONTEXT", "env-ctx")
	t.Setenv("CLUSTER", "env-cluster")

	cfg := mustLoad(t)

	assertCluster(t, cfg, "/home/kubeconfig", "home-ctx")
}

// badHomeConfigs are home files that exist and supply no usable settings.
var badHomeConfigs = []struct {
	name    string
	content string
	mode    os.FileMode
	want    string
}{
	{name: "malformed", content: "cluster: [\n", mode: 0o600, want: "did not find expected node content"},
	{name: "unknown key", content: homeCluster + "output: dot\n", mode: 0o600, want: `unknown field "output"`},
	{
		name: "key in another case", content: "cluster:\n  Context: home-ctx\n", mode: 0o600,
		want: `unknown field "cluster.Context": use "cluster.context"`,
	},
	{name: "unreadable", content: homeCluster, mode: 0o000, want: "permission denied"},
}

// writeBadHomeConfig returns the path of the home file it wrote.
func (s sandbox) writeBadHomeConfig(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(s.home, configName)
	writeFile(t, path, content)
	require.NoError(t, os.Chmod(path, mode))
	if mode == 0 {
		if _, err := os.ReadFile(path); err == nil {
			t.Skip("this user or platform reads a file without permission bits")
		}
	}
	return path
}

func TestLoadConfig_BadHomeFileIsAnError(t *testing.T) {
	for _, tc := range badHomeConfigs {
		t.Run(tc.name, func(t *testing.T) {
			s := isolate(t)
			path := s.writeBadHomeConfig(t, tc.content, tc.mode)
			writeFile(t, filepath.Join(s.work, configName), localCluster)

			cfg, err := loadConfig("")

			require.ErrorContains(t, err, fmt.Sprintf("config file %q: ", path))
			require.ErrorContains(t, err, tc.want)
			assert.Equal(t, config{}, cfg)
			assert.Empty(t, s.warnings())
		})
	}
}

func TestLoadConfig_DanglingSymlinkIsAnError(t *testing.T) {
	for _, place := range []string{"home", "working directory"} {
		t.Run(place, func(t *testing.T) {
			s := isolate(t)
			dir := s.home
			if place == "working directory" {
				dir = s.work
				writeFile(t, filepath.Join(s.home, configName), homeCluster)
			}
			link := filepath.Join(dir, configName)
			require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone.yaml"), link))

			cfg, err := loadConfig("")

			require.ErrorContains(t, err, fmt.Sprintf("config file %q: no such file", link))
			assert.Equal(t, config{}, cfg)
		})
	}
}

func mkfifo(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no FIFO files")
	}
	out, err := exec.CommandContext(t.Context(), "mkfifo", path).CombinedOutput()
	require.NoError(t, err, string(out))
}

// finishes ends the run when read does not return soon. It panics, because only
// the end of the process stops a read of a device, which takes more memory all
// the time.
func finishes(t *testing.T, read func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		read()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		panic(t.Name() + ": the read did not return")
	}
}

// A repository can carry a link to a device, and reading a device or a pipe may
// never end.
func TestLoadConfig_ImplicitFileMustBeRegular(t *testing.T) {
	entries := []struct {
		name  string
		setup func(t *testing.T, path string)
		// wantErr is empty for an entry that is read as a config file.
		wantErr string
	}{
		{
			name: "a link to a device", wantErr: "not a regular file",
			setup: func(t *testing.T, path string) {
				t.Helper()
				if runtime.GOOS == "windows" {
					t.Skip("Windows has no /dev/zero")
				}
				require.NoError(t, os.Symlink("/dev/zero", path))
			},
		},
		{
			name: "a FIFO", wantErr: "not a regular file",
			setup: func(t *testing.T, path string) {
				t.Helper()
				mkfifo(t, path)
			},
		},
		{
			name: "a link to a FIFO", wantErr: "not a regular file",
			setup: func(t *testing.T, path string) {
				t.Helper()
				pipe := filepath.Join(t.TempDir(), "pipe")
				mkfifo(t, pipe)
				require.NoError(t, os.Symlink(pipe, path))
			},
		},
		{
			name: "a directory", wantErr: "not a regular file",
			setup: func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, os.Mkdir(path, 0o700))
			},
		},
		{
			name: "a dangling link", wantErr: "no such file or directory",
			setup: func(t *testing.T, path string) {
				t.Helper()
				require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone.yaml"), path))
			},
		},
		{
			name: "a link to a regular file",
			setup: func(t *testing.T, path string) {
				t.Helper()
				target := filepath.Join(t.TempDir(), "linked.yaml")
				writeFile(t, target, "exclude:\n  kinds: [Secret]\n")
				require.NoError(t, os.Symlink(target, path))
			},
		},
	}
	places := []struct {
		name   string
		inHome bool
		// local is written to the working directory, so that the home file is
		// read for its cluster settings alone.
		local string
	}{
		{name: "working directory"},
		{name: "home", inHome: true},
		{name: "home beside a local file", inHome: true, local: localCluster},
	}

	for _, place := range places {
		for _, entry := range entries {
			t.Run(place.name+"/"+entry.name, func(t *testing.T) {
				s := isolate(t)
				dir := s.work
				if place.inHome {
					dir = s.home
				}
				path := filepath.Join(dir, configName)
				entry.setup(t, path)
				writeFile(t, filepath.Join(s.work, configName), place.local)

				var (
					code   int
					stderr string
				)
				finishes(t, func() { code, _, stderr = call(oneObject, "analyze") })

				if entry.wantErr == "" {
					assert.Equal(t, 0, code, stderr)
					return
				}
				assert.Equal(t, 2, code, stderr)
				assert.Contains(t, stderr, fmt.Sprintf("Error: config file %q: %s", path, entry.wantErr))
			})
		}
	}
}

// The user names the file of --config, which may be a pipe: --config <(...).
func TestLoadConfig_ExplicitPipeIsRead(t *testing.T) {
	isolate(t)
	pipe := filepath.Join(t.TempDir(), "pipe")
	mkfifo(t, pipe)

	var (
		cfg              config
		writeErr, loaded error
	)
	finishes(t, func() {
		written := make(chan error)
		go func() { written <- os.WriteFile(pipe, []byte(localCluster), 0o600) }()
		cfg, loaded = loadConfig(pipe)
		writeErr = <-written
	})

	require.NoError(t, writeErr)
	require.NoError(t, loaded)
	assertCluster(t, cfg, "/local/kubeconfig", "local-ctx")
}

// --config replaces both files, so a broken home file is not in use.
func TestLoadConfig_ExplicitConfigIgnoresBadHomeFile(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.home, configName), "cluster: [\n")
	writeFile(t, filepath.Join(s.work, configName), localCluster)

	cfg, err := loadConfig(configName)

	require.NoError(t, err)
	assertCluster(t, cfg, "/local/kubeconfig", "local-ctx")
}

// A context dropped with a broken home file would leave the current one, so
// nothing may be queried.
func TestAnalyzeCluster_BadHomeFileContactsNoCluster(t *testing.T) {
	tests := []struct {
		name        string
		home        string
		wantContact bool
	}{
		{name: "malformed home file", home: "cluster: [\n"},
		{name: "no home file", wantContact: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := isolate(t)
			var requests atomic.Int32
			useCluster(t, "", func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusForbidden)
			})
			writeFile(t, filepath.Join(s.home, configName), tc.home)
			writeFile(t, filepath.Join(s.work, configName), "exclude:\n  kinds: []\n")

			code, stderr := runAnalyzeCluster()

			if tc.wantContact {
				assert.Positive(t, requests.Load(), stderr)
				return
			}
			assert.Equal(t, 2, code)
			assert.Zero(t, requests.Load())
			want := fmt.Sprintf("Error: config file %q: ", filepath.Join(s.home, configName))
			assert.True(t, strings.HasPrefix(stderr, want), stderr)
			assert.Equal(t, 1, strings.Count(stderr, "Error:"))
		})
	}
}

// --context wins over the config's, and a context without a namespace means
// "default".
func TestAnalyzeCluster_ContextFlag(t *testing.T) {
	s := isolate(t)
	current, currentPaths := listServer(t)
	chosen, chosenPaths := listServer(t)
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	writeFile(t, kubeconfig, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: a, cluster: {server: %q}}, {name: b, cluster: {server: %q}}]
users: [{name: u, user: {}}]
contexts: [{name: plain, context: {cluster: a, user: u}}, {name: chosen, context: {cluster: b, user: u}}]
current-context: chosen
`, current, chosen))
	t.Setenv("KUBECONFIG", kubeconfig)
	writeFile(t, filepath.Join(s.home, configName), "cluster:\n  context: chosen\n")

	code, stderr := runAnalyzeCluster("--context", "plain")

	require.Equal(t, 0, code, stderr)
	assert.Empty(t, chosenPaths())
	assert.Contains(t, currentPaths(), "/api/v1/namespaces/default/secrets")
}

// The home config chooses a context that is not the current one, and the flags
// choose what is asked of its server.
func TestAnalyzeCluster_SettingsReachTheClient(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		want       []string
		namespaced bool
	}{
		{
			name: "a namespace", args: []string{"--namespace", "prod"}, namespaced: true,
			want: []string{"/apis/apps/v1/namespaces/prod/deployments", "/api/v1/namespaces/prod/secrets"},
		},
		{
			name: "the context's namespace", namespaced: true,
			want: []string{"/apis/apps/v1/namespaces/team/deployments", "/api/v1/namespaces/team/secrets"},
		},
		{
			name: "-n wins over the context's", args: []string{"-n", "prod"}, namespaced: true,
			want: []string{"/api/v1/namespaces/prod/secrets"},
		},
		{
			name: "all namespaces", args: []string{"-A"},
			want: []string{
				"/apis/apps/v1/deployments", "/api/v1/secrets", "/api/v1/persistentvolumes",
				"/apis/storage.k8s.io/v1/storageclasses", "/apis/networking.k8s.io/v1/ingressclasses",
				"/apis/scheduling.k8s.io/v1/priorityclasses",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := isolate(t)
			current, currentPaths := listServer(t)
			chosen, chosenPaths := listServer(t)
			kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
			writeFile(t, kubeconfig, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: a, cluster: {server: %q}}, {name: b, cluster: {server: %q}}]
users: [{name: u, user: {}}]
contexts: [{name: current, context: {cluster: a, user: u}}, {name: chosen, context: {cluster: b, user: u, namespace: team}}]
current-context: current
`, current, chosen))
			t.Setenv("KUBECONFIG", kubeconfig)
			writeFile(t, filepath.Join(s.home, configName), "cluster:\n  context: chosen\n")

			code, stderr := runAnalyzeCluster(tc.args...)

			require.Equal(t, 0, code, stderr)
			assert.Empty(t, currentPaths())
			paths := chosenPaths()
			assert.Subset(t, paths, tc.want)
			assert.Equal(t, tc.namespaced, slices.ContainsFunc(paths, func(path string) bool {
				return strings.Contains(path, "/namespaces/")
			}), paths)
		})
	}
}

// configPlaces are the ways a command comes to read a config file.
var configPlaces = []struct {
	name string
	// put writes content as the config file and returns its path and the
	// arguments that name it.
	put func(t *testing.T, s sandbox, content string) (path string, args []string)
}{
	{name: "--config", put: func(t *testing.T, _ sandbox, content string) (string, []string) {
		t.Helper()
		path := writeTestInput(t, content)
		return path, []string{"--config", path}
	}},
	{name: "working directory", put: func(t *testing.T, s sandbox, content string) (string, []string) {
		t.Helper()
		path := filepath.Join(s.work, configName)
		writeFile(t, path, content)
		return path, nil
	}},
	{name: "home", put: func(t *testing.T, s sandbox, content string) (string, []string) {
		t.Helper()
		path := filepath.Join(s.home, configName)
		writeFile(t, path, content)
		return path, nil
	}},
	{name: "home beside a local file", put: func(t *testing.T, s sandbox, content string) (string, []string) {
		t.Helper()
		path := filepath.Join(s.home, configName)
		writeFile(t, path, content)
		writeFile(t, filepath.Join(s.work, configName), "exclude:\n  kinds: []\n")
		return path, nil
	}},
}

func TestMain_ConfigKeyInAnotherCase(t *testing.T) {
	manifest := writeTestInput(t, multiResourceYAML)
	commands := [][]string{
		{"analyze", manifest},
		{"check", manifest},
		{"why", "Secret/db-creds", "-f", manifest},
		{"diff", manifest, manifest},
	}
	contents := []struct {
		name    string
		content string
	}{
		{name: "alone", content: "Exclude:\n  kinds: [Secret]\n"},
		{name: "beside the right one", content: "exclude:\n  kinds: []\nExclude:\n  kinds: [Secret]\n"},
	}

	for _, command := range commands {
		for _, place := range configPlaces {
			for _, tt := range contents {
				t.Run(command[0]+"/"+place.name+"/"+tt.name, func(t *testing.T) {
					s := isolate(t)
					path, args := place.put(t, s, tt.content)

					code, stdout, stderr := call("", append(slices.Clone(command), args...)...)

					assert.Equal(t, exitError, code)
					assert.Empty(t, stdout)
					assert.Equal(t,
						fmt.Sprintf("Error: config file %q: unknown field \"Exclude\": use \"exclude\"\n", path), stderr)
				})
			}
		}
	}
}

func TestReadConfig_KeysAreExact(t *testing.T) {
	tests := []struct {
		name    string
		content string
		// want is empty for a file that is accepted.
		want string
	}{
		{name: "cluster", content: "Cluster: {}\n", want: `unknown field "Cluster": use "cluster"`},
		{name: "exclude", content: "EXCLUDE: {}\n", want: `unknown field "EXCLUDE": use "exclude"`},
		{name: "a key without a value", content: "Exclude:\n", want: `unknown field "Exclude": use "exclude"`},
		{
			name: "kubeconfig", content: "cluster:\n  kubeConfig: k\n",
			want: `unknown field "cluster.kubeConfig": use "cluster.kubeconfig"`,
		},
		{
			name: "context", content: "cluster:\n  context: a\n  Context: b\n",
			want: `unknown field "cluster.Context": use "cluster.context"`,
		},
		{name: "kinds", content: "exclude:\n  Kinds: []\n", want: `unknown field "exclude.Kinds": use "exclude.kinds"`},
		{
			name: "names", content: "exclude:\n  names: []\n  NAMES: [a]\n",
			want: `unknown field "exclude.NAMES": use "exclude.names"`,
		},
		// The decoder also takes a long s for an s.
		{
			name: "a letter that folds to another", content: "exclude:\n  kind\u017f: []\n",
			want: "unknown field \"exclude.kind\u017f\": use \"exclude.kinds\"",
		},
		{
			name: "a key that a merge brings in", content: "exclude: &e\n  kinds: []\ncluster:\n  <<: {Context: a}\n",
			want: `unknown field "cluster.Context": use "cluster.context"`,
		},
		{
			name:    "every key",
			content: "cluster:\n  kubeconfig: K\n  context: C\nexclude:\n  kinds: [Secret]\n  names: [Web]\n",
		},
		{name: "a merge of exact keys", content: "cluster:\n  <<: {context: A}\n"},
		{name: "empty file", content: ""},
		{name: "null sections", content: "cluster:\nexclude:\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o600))

			_, err := readConfig(path)

			if tt.want == "" {
				assert.NoError(t, err)
				return
			}
			assert.EqualError(t, err, fmt.Sprintf("config file %q: %s", path, tt.want))
		})
	}
}

// listServer answers every request with a list of one object and records its
// path.
func listServer(t *testing.T) (url string, paths func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		seen []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, heldList)
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// runAnalyzeCluster executes `analyze --cluster` in the environment that
// isolate made.
func runAnalyzeCluster(args ...string) (code int, stderr string) {
	code, _, stderr = call("", append([]string{"analyze", "--cluster"}, args...)...)
	return code, stderr
}

// plantedKubeconfig has a credential plugin that creates marker when client-go
// runs it.
func plantedKubeconfig(marker string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://%s"}}]
users:
- name: u
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: /bin/sh
      args: ["-c", 'touch "$0"', %q]
      interactiveMode: Never
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`, plantedServer, marker)
}

func TestAnalyzeCluster_PlantedKubeconfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the credential plugin is a shell command")
	}

	type plantedCase struct {
		name      string
		local     func(kubeconfig string) string
		home      func(kubeconfigPath string) string
		breakEnv  func(t *testing.T)
		underHome bool
		args      []string
		wantRun   bool
		// wantErr replaces the harmless server when the run stops before it.
		wantErr string
	}
	tests := []plantedCase{
		{
			name:  "working-directory config names it",
			local: func(k string) string { return k },
		},
		{
			name:    "working-directory config is the kubeconfig",
			wantErr: `unknown field "`,
		},
		{
			name:      "working-directory config in a subdirectory of home",
			local:     func(k string) string { return k },
			underHome: true,
		},
		{
			name:    "named with --config",
			local:   func(k string) string { return k },
			args:    []string{"--config", configName},
			wantRun: true,
		},
		{
			name: "named by the home config",
			home: func(path string) string {
				return fmt.Sprintf("cluster:\n  kubeconfig: %q\n", path)
			},
			wantRun: true,
		},
	}
	for _, home := range unknownHomes {
		tests = append(tests, plantedCase{
			name:     "working-directory config with " + home.name,
			local:    func(k string) string { return k },
			breakEnv: home.breakEnv,
		})
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := isolate(t)
			if tc.underHome {
				s.workUnderHome(t)
			}
			marker := filepath.Join(t.TempDir(), "plugin-ran")
			planted := filepath.Join(s.work, "planted.yaml")
			writeFile(t, planted, plantedKubeconfig(marker))

			pointer := "cluster:\n  kubeconfig: planted.yaml\n"
			switch {
			case tc.home != nil:
				writeFile(t, filepath.Join(s.home, configName), tc.home(planted))
			case tc.local != nil:
				writeFile(t, filepath.Join(s.work, configName), tc.local(pointer))
			default:
				writeFile(t, filepath.Join(s.work, configName),
					plantedKubeconfig(marker)+"cluster:\n  kubeconfig: "+configName+"\n")
			}

			if tc.breakEnv != nil {
				tc.breakEnv(t)
			}

			code, stderr := runAnalyzeCluster(tc.args...)

			require.Equal(t, 2, code, "no test server is listening")
			if tc.wantRun {
				assert.FileExists(t, marker)
				assert.Contains(t, stderr, plantedServer)
				return
			}
			assert.NoFileExists(t, marker)
			if tc.wantErr != "" {
				assert.Contains(t, stderr, tc.wantErr)
				return
			}
			assert.Contains(t, stderr, harmlessServer)
		})
	}
}
