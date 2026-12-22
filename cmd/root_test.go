package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	analyze "github.com/HMetcalfeW/cartographer/cmd/analyze"
)

const (
	configName = ".cartographer.yaml"

	// Nothing listens on these loopback ports, so no test reaches a cluster.
	harmlessServer = "127.0.0.1:1"
	plantedServer  = "127.0.0.1:9"

	localCluster = "cluster:\n  kubeconfig: /local/kubeconfig\n  context: local-ctx\n"
	homeCluster  = "cluster:\n  kubeconfig: /home/kubeconfig\n  context: home-ctx\n"
)

type sandbox struct {
	home string
	work string
	logs *logtest.Hook
}

// isolate gives a test its own home, working directory, kubeconfig, viper
// state and logger, and restores them afterwards.
func isolate(t *testing.T) sandbox {
	t.Helper()
	s := sandbox{home: t.TempDir(), work: t.TempDir()}

	harmless := filepath.Join(t.TempDir(), "kubeconfig")
	writeFile(t, harmless, fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://%s"}}]
users: [{name: u, user: {}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`, harmlessServer))

	t.Setenv("HOME", s.home)
	t.Setenv("KUBECONFIG", harmless)
	t.Setenv("CLUSTER.KUBECONFIG", "")
	t.Setenv("CLUSTER.CONTEXT", "")
	t.Chdir(s.work)

	prevConfig, prevLevel, prevOut := cfgFile, log.GetLevel(), log.StandardLogger().Out
	prevHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	cfgFile = ""
	viper.Reset()
	log.SetLevel(log.InfoLevel)
	log.SetOutput(io.Discard)
	s.logs = logtest.NewGlobal()

	t.Cleanup(func() {
		cfgFile = prevConfig
		viper.Reset()
		log.SetLevel(prevLevel)
		log.SetOutput(prevOut)
		log.StandardLogger().ReplaceHooks(prevHooks)
	})
	return s
}

// unknownHomes break HOME in the ways that leave no home directory to trust.
// viper resolves "$HOME" to the working directory when HOME is unset.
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

// writeFile writes content to path, or nothing when content is empty.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if content == "" {
		return
	}
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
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
	var messages []string
	for _, e := range s.logs.AllEntries() {
		if e.Level == log.WarnLevel {
			messages = append(messages, e.Message)
		}
	}
	return messages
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

func assertCluster(t *testing.T, kubeconfig, context string) {
	t.Helper()
	assert.Equal(t, kubeconfig, viper.GetString("cluster.kubeconfig"), "cluster.kubeconfig")
	assert.Equal(t, context, viper.GetString("cluster.context"), "cluster.context")
}

func TestInitConfig_ClusterSettings(t *testing.T) {
	tests := []struct {
		name           string
		home           string
		localName      string
		local          string
		wantKubeconfig string
		wantContext    string
		wantWarning    bool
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
		{name: "mixed case keys", local: "Cluster:\n  KubeConfig: /local/kubeconfig\n", wantWarning: true},
		{
			name:        "dotted keys",
			local:       "cluster.kubeconfig: /local/kubeconfig\ncluster.context: local-ctx\n",
			wantWarning: true,
		},
		{
			name: "another file format", localName: ".cartographer.json",
			local:       `{"cluster": {"kubeconfig": "/local/kubeconfig", "context": "local-ctx"}}`,
			wantWarning: true,
		},
		{
			name: "home file alone", home: homeCluster,
			wantKubeconfig: "/home/kubeconfig", wantContext: "home-ctx",
		},
		{name: "no config file"},
		{
			name: "malformed local file keeps the home settings", home: homeCluster, local: "cluster: [\n",
			wantKubeconfig: "/home/kubeconfig", wantContext: "home-ctx",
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

			initConfig()

			assertCluster(t, tc.wantKubeconfig, tc.wantContext)
			if !tc.wantWarning {
				assert.Empty(t, s.ignoredWarnings())
				return
			}
			warnings := s.ignoredWarnings()
			require.Len(t, warnings, 1)
			assert.Contains(t, warnings[0], filepath.Join(filepath.Base(s.work), localName))
			assert.Contains(t, warnings[0], "Use --config with this file only if you trust it")
			quoted := fmt.Sprintf("%q", viper.ConfigFileUsed())
			assert.Equal(t, 1, strings.Count(warnings[0], strings.Trim(quoted, `"`)), "the path appears once")
		})
	}
}

func TestInitConfig_LocalExcludeAloneWarnsAboutNothing(t *testing.T) {
	for _, envContext := range []string{"", "env-ctx"} {
		t.Run("CLUSTER.CONTEXT="+envContext, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.work, configName), "exclude:\n  kinds: []\n")
			t.Setenv("CLUSTER.CONTEXT", envContext)

			initConfig()

			assert.Empty(t, s.warnings())
			assertCluster(t, "", envContext)
		})
	}
}

func TestInitConfig_LocalFileKeepsOtherSettings(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.work, configName),
		localCluster+"log:\n  level: debug\nexclude:\n  kinds: [Secret]\n  names: [web]\n")

	initConfig()

	assert.Equal(t, []string{"Secret"}, viper.GetStringSlice("exclude.kinds"))
	assert.Equal(t, []string{"web"}, viper.GetStringSlice("exclude.names"))
	assert.Equal(t, log.DebugLevel, log.GetLevel())
}

func TestInitConfig_WarningSurvivesLocalLogLevel(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.work, configName), localCluster+"log:\n  level: panic\n")

	initConfig()

	assert.Equal(t, log.PanicLevel, log.GetLevel())
	assert.Len(t, s.ignoredWarnings(), 1)
}

func TestInitConfig_ExplicitConfigIsTrusted(t *testing.T) {
	for _, name := range []string{configName, "elsewhere.yaml"} {
		t.Run(name, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.home, configName), homeCluster)
			writeFile(t, filepath.Join(s.work, name), localCluster)
			cfgFile = name

			initConfig()

			assertCluster(t, "/local/kubeconfig", "local-ctx")
			assert.Empty(t, s.ignoredWarnings())
		})
	}
}

func TestInitConfig_HomeDirectory(t *testing.T) {
	t.Run("running in home", func(t *testing.T) {
		s := isolate(t)
		writeFile(t, filepath.Join(s.home, configName), homeCluster)
		t.Chdir(s.home)

		initConfig()

		assertCluster(t, "/home/kubeconfig", "home-ctx")
		assert.Empty(t, s.ignoredWarnings())
	})

	t.Run("running in a subdirectory of home", func(t *testing.T) {
		s := isolate(t)
		writeFile(t, filepath.Join(s.home, configName), homeCluster)
		s.workUnderHome(t)
		writeFile(t, filepath.Join(s.work, configName), localCluster)

		initConfig()

		assertCluster(t, "/home/kubeconfig", "home-ctx")
		assert.Len(t, s.ignoredWarnings(), 1)
	})

	t.Run("running in home through a symlink", func(t *testing.T) {
		s := isolate(t)
		writeFile(t, filepath.Join(s.home, configName), homeCluster)
		link := filepath.Join(s.work, "home-link")
		require.NoError(t, os.Symlink(s.home, link))
		t.Chdir(link)

		initConfig()

		assertCluster(t, "/home/kubeconfig", "home-ctx")
		assert.Empty(t, s.ignoredWarnings())
	})

	t.Run("home file symlinked from elsewhere", func(t *testing.T) {
		s := isolate(t)
		dotfile := filepath.Join(t.TempDir(), "cartographer.yaml")
		writeFile(t, dotfile, homeCluster)
		require.NoError(t, os.Symlink(dotfile, filepath.Join(s.home, configName)))
		t.Chdir(s.home)

		initConfig()

		assertCluster(t, "/home/kubeconfig", "home-ctx")
		assert.Empty(t, s.ignoredWarnings())
	})

	t.Run("local symlink to a file elsewhere", func(t *testing.T) {
		s := isolate(t)
		target := filepath.Join(s.home, "shared.yaml")
		writeFile(t, target, localCluster)
		require.NoError(t, os.Symlink(target, filepath.Join(s.work, configName)))

		initConfig()

		assertCluster(t, "", "")
		assert.Len(t, s.ignoredWarnings(), 1)
	})

	for _, home := range unknownHomes {
		t.Run(home.name, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.work, configName), localCluster)
			home.breakEnv(t)

			initConfig()

			assertCluster(t, "", "")
			assert.Len(t, s.ignoredWarnings(), 1)
		})
	}
}

func TestInitConfig_EnvironmentStillWins(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.home, configName), homeCluster)
	writeFile(t, filepath.Join(s.work, configName), localCluster)
	t.Setenv("CLUSTER.CONTEXT", "env-ctx")

	initConfig()

	assert.Equal(t, "env-ctx", viper.GetString("cluster.context"))
}

func TestInitConfig_MalformedHomeFileIsReported(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.home, configName), "cluster: [\n")
	writeFile(t, filepath.Join(s.work, configName), "exclude:\n  kinds: []\n")

	initConfig()

	warnings := s.warnings()
	require.Len(t, warnings, 1)
	assert.Contains(t, warnings[0], "home config")
	assertCluster(t, "", "")
}

// runAnalyzeCluster executes `analyze --cluster` through the root command and
// resets the flags it parsed.
func runAnalyzeCluster(t *testing.T, args ...string) error {
	t.Helper()
	t.Cleanup(func() {
		RootCmd.SetArgs(nil)
		RootCmd.SetOut(nil)
		RootCmd.SetErr(nil)
		require.NoError(t, analyze.AnalyzeCmd.Flags().Set("cluster", "false"))
		analyze.AnalyzeCmd.Flags().Lookup("cluster").Changed = false
		require.NoError(t, RootCmd.PersistentFlags().Set("config", ""))
		RootCmd.PersistentFlags().Lookup("config").Changed = false
	})
	RootCmd.SetArgs(append([]string{"analyze", "--cluster"}, args...))
	RootCmd.SetOut(io.Discard)
	RootCmd.SetErr(io.Discard)
	return RootCmd.Execute()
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
	}
	tests := []plantedCase{
		{
			name:  "working-directory config names it",
			local: func(k string) string { return k },
		},
		{
			name: "working-directory config is the kubeconfig",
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

			err := runAnalyzeCluster(t, tc.args...)

			require.Error(t, err, "no test server is listening")
			if tc.wantRun {
				assert.FileExists(t, marker)
				assert.Contains(t, err.Error(), plantedServer)
				return
			}
			assert.NoFileExists(t, marker)
			assert.Contains(t, err.Error(), harmlessServer)
		})
	}
}
