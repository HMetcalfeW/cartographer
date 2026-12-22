package cmd

import (
	"errors"
	"os"
	"path/filepath"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	analyze "github.com/HMetcalfeW/cartographer/cmd/analyze"
	versionCmd "github.com/HMetcalfeW/cartographer/cmd/version"
)

var cfgFile string

// rootCmd represents the base command.
var RootCmd = &cobra.Command{
	Use:   "cartographer",
	Short: "Visualize dependencies between Kubernetes resources",
	Run: func(cmd *cobra.Command, args []string) {
		if err := cmd.Help(); err != nil {
			log.WithError(err).Fatal()
		}
	},
}

// Execute adds all child commands to the root command and sets flags appropriately.
func Execute() {
	if err := RootCmd.Execute(); err != nil {
		log.WithField("func", "root.Execute").WithError(err).Fatal()
	}
}

func init() {
	cobra.OnInitialize(initConfig)

	// Global flag for config file.
	RootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default: ./.cartographer.yaml or $HOME/.cartographer.yaml)")

	// Configure logrus to use a text formatter with full timestamps.
	log.SetFormatter(&log.TextFormatter{
		FullTimestamp: true,
	})
	// Set the log level to info (you can adjust this as needed).
	log.SetLevel(log.InfoLevel)

	// Register subcommands.
	RootCmd.AddCommand(analyze.AnalyzeCmd)
	RootCmd.AddCommand(versionCmd.VersionCmd)

	log.WithField("func", "root.init").Debug("root initialization complete")
}

func initConfig() {
	logger := log.WithField("func", "initConfig")
	logger.Debug("Initializing root config")

	if cfgFile != "" {
		viper.SetConfigFile(cfgFile)
	} else {
		viper.AddConfigPath(".")     // project-local config takes priority
		viper.AddConfigPath("$HOME") // then fall back to global config
		viper.SetConfigName(".cartographer")
	}
	viper.AutomaticEnv() // read in environment variables that match

	// Defaults for cluster and exclusion config.
	viper.SetDefault("cluster.kubeconfig", "")
	viper.SetDefault("cluster.context", "")
	viper.SetDefault("exclude.kinds", []string{"ReplicaSet", "Pod"})
	viper.SetDefault("exclude.names", []string{})

	if err := viper.ReadInConfig(); err == nil {
		logger.Info("Using config file:", viper.ConfigFileUsed())
	} else {
		logger.WithError(err).Warn("Could not read config file, using defaults")
	}

	// Must precede log.level, which the same file can set to hide the warning.
	if used := viper.ConfigFileUsed(); cfgFile == "" && used != "" && !inHomeDir(used) {
		restrictClusterConfig(used)
	}

	// Now update the logging level based on the configuration.
	levelStr := viper.GetString("log.level")
	if levelStr != "" {
		lvl, err := log.ParseLevel(levelStr)
		if err != nil {
			logger.Warnf("Invalid log level %q, using default Info level", levelStr)
		} else {
			log.SetLevel(lvl)
			logger.Infof("Log level set to %s", lvl)
		}
	}
}

// restrictClusterConfig discards cluster.* from a config file that is not directly
// in the home directory. A kubeconfig can name a credential plugin that client-go runs, and
// the context chooses which of the user's credentials is used, so only the
// environment and the home config may set them.
func restrictClusterConfig(file string) {
	trusted := homeConfig()
	ignored := false
	for _, key := range []string{"cluster.kubeconfig", "cluster.context"} {
		if viper.InConfig(key) && viper.GetString(key) != "" {
			ignored = true
		}
		// Set outranks the file however it spells the key, "cluster.context" included.
		viper.Set(key, trusted.GetString(key))
	}
	if ignored {
		log.WithField("func", "restrictClusterConfig").Warnf(
			"Ignoring cluster settings in %q: cluster.kubeconfig and cluster.context are read only from "+
				"the config file directly in $HOME, or from a file given with --config. "+
				"Use --config with this file only if you trust it",
			file,
		)
	}
}

// homeConfig reads the environment and the config file in the home directory.
func homeConfig() *viper.Viper {
	config := viper.New()
	config.AutomaticEnv()

	home, ok := homeDir()
	if !ok {
		return config
	}
	config.AddConfigPath(home)
	config.SetConfigName(".cartographer")

	var notFound viper.ConfigFileNotFoundError
	if err := config.ReadInConfig(); err != nil && !errors.As(err, &notFound) {
		log.WithField("func", "homeConfig").WithError(err).Warn("Could not read the home config file")
	}
	return config
}

// inHomeDir reports whether file sits directly in the home directory. A symlinked
// file is not resolved: dotfile setups link it from elsewhere.
func inHomeDir(file string) bool {
	home, ok := homeDir()
	if !ok {
		return false
	}
	homeInfo, err := os.Stat(home)
	if err != nil {
		return false
	}
	dirInfo, err := os.Stat(filepath.Dir(file))
	return err == nil && os.SameFile(homeInfo, dirInfo)
}

// homeDir returns false when the home directory is unknown. An empty or relative
// one would resolve to the working directory, as viper does with an unset $HOME.
func homeDir() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", false
	}
	return home, true
}
