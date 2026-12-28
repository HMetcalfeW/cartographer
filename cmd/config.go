package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	configName = ".cartographer.yaml"
)

type config struct {
	Cluster clusterConfig `json:"cluster"`
	Exclude excludeConfig `json:"exclude"`
	// files are those that the settings were read from.
	files []string
}

type clusterConfig struct {
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
}

type excludeConfig struct {
	Kinds []string `json:"kinds"`
	Names []string `json:"names"`
}

// parse checks both keys and returns the patterns of exclude.names.
func (c excludeConfig) parse() ([]dependency.Pattern, error) {
	for _, kind := range c.Kinds {
		if !validKind(kind) {
			return nil, fmt.Errorf("exclude.kinds: invalid kind %q: names and globs go in exclude.names", kind)
		}
	}
	patterns, err := parsePatterns(c.Names)
	if err != nil {
		return nil, fmt.Errorf("exclude.names: %w", err)
	}
	return patterns, nil
}

// loadConfig reads explicit, the file named by --config. Without one it reads
// the first config file found in the working directory and in $HOME.
func loadConfig(explicit string) (config, error) {
	file, read := explicit, readConfig
	if file == "" {
		file, read = findConfig(), readImplicitConfig
	}

	var cfg config
	if file != "" {
		var err error
		if cfg, err = read(file); err != nil {
			return config{}, err
		}
		cfg.files = []string{file}
		slog.Debug("Using config file", "path", file)
	}

	if explicit == "" && file != "" && !inHomeDir(file) {
		if err := restrictClusterConfig(&cfg, file); err != nil {
			return config{}, err
		}
	}
	return cfg, nil
}

// findConfig returns "" when there is no config file to read.
func findConfig() string {
	local, err := filepath.Abs(configName)
	if err != nil {
		local = configName
	}
	if exists(local) {
		return local
	}
	if home, ok := homeDir(); ok {
		if file := filepath.Join(home, configName); exists(file) {
			return file
		}
	}
	return ""
}

// exists is also true for a dangling symlink. Reading that fails, which is
// better than going on without the settings the user meant to link. Any other
// Lstat error counts as no file: a process whose HOME belongs to another user,
// common in containers, must still run.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// readImplicitConfig reads a config file that the user did not name. A
// repository can carry it as a link to a device, and reading a device or a pipe
// may never end. A dangling link is left to readConfig to report.
func readImplicitConfig(file string) (config, error) {
	if info, err := os.Stat(file); err == nil && !info.Mode().IsRegular() {
		return config{}, fmt.Errorf("config file %q: not a regular file", file)
	}
	return readConfig(file)
}

// readConfig rejects unknown and repeated keys, a second document and an
// invalid exclude entry.
func readConfig(file string) (config, error) {
	var cfg config
	data, err := os.ReadFile(file)
	if err == nil {
		err = yaml.UnmarshalStrict(data, &cfg)
	}
	if err == nil {
		err = checkKeys(data)
	}
	if err == nil {
		err = checkOneDocument(data)
	}
	if err == nil {
		_, err = cfg.Exclude.parse()
	}
	if err == nil {
		return cfg, nil
	}

	return config{}, fmt.Errorf("config file %q: %w", file, withoutPath(err))
}

// checkKeys rejects a key that differs in case from the one it was taken for.
// UnmarshalStrict decodes with encoding/json, which ignores case, so of
// "exclude" and "Exclude" one would silently replace the other.
func checkKeys(data []byte) error {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	return checkSpelling("", doc, reflect.TypeFor[config]())
}

// checkSpelling checks the keys of doc, which was decoded into a t.
func checkSpelling(prefix string, doc map[string]any, t reflect.Type) error {
	for _, key := range slices.Sorted(maps.Keys(doc)) {
		for field := range t.Fields() {
			name := field.Tag.Get("json")
			if !strings.EqualFold(key, name) {
				continue
			}
			if key != name {
				return fmt.Errorf("unknown field %q: use %q", prefix+key, prefix+name)
			}
			if section, ok := doc[key].(map[string]any); ok {
				if err := checkSpelling(prefix+name+".", section, field.Type); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// checkOneDocument rejects a document after the first that is not empty, which
// UnmarshalStrict would skip without a word.
func checkOneDocument(data []byte) error {
	decoder := yamlv3.NewDecoder(bytes.NewReader(data))
	for n := 1; ; n++ {
		var doc any
		switch err := decoder.Decode(&doc); {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		case n > 1 && doc != nil:
			return errors.New("it holds more than one YAML document")
		}
	}
}

// restrictClusterConfig discards cluster.* from a config file that is not directly
// in the home directory. A kubeconfig can name a credential plugin that client-go runs, and
// the context chooses which of the user's credentials is used, so only the
// home config or a --config file may set them.
func restrictClusterConfig(cfg *config, file string) error {
	home, err := homeConfig()
	if err != nil {
		return err
	}
	ignored := cfg.Cluster != clusterConfig{}
	cfg.Cluster = home.Cluster
	cfg.files = append(cfg.files, home.files...)
	if ignored {
		slog.Warn(fmt.Sprintf(
			"Ignoring cluster settings in %q: cluster.kubeconfig and cluster.context are read only from "+
				"the config file directly in $HOME, or from a file given with --config. "+
				"Use --config with this file only if you trust it",
			file,
		))
	}
	return nil
}

// homeConfig reads the config file in the home directory. Without one it
// supplies nothing. One that cannot be read is an error: going on would drop the
// user's context and query whichever is current.
func homeConfig() (config, error) {
	home, ok := homeDir()
	if !ok {
		return config{}, nil
	}
	file := filepath.Join(home, configName)
	if !exists(file) {
		return config{}, nil
	}
	cfg, err := readImplicitConfig(file)
	cfg.files = []string{file}
	return cfg, err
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
// one would resolve to the working directory.
func homeDir() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", false
	}
	return home, true
}
