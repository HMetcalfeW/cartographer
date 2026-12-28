package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"text/template"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

const (
	usageHint = "Run 'cartographer analyze --help' for usage.\n"
)

func TestMain_Success(t *testing.T) {
	manifest := writeTestInput(t, multiResourceYAML)

	tests := []struct {
		name       string
		args       []string
		wantStdout []string
	}{
		{name: "a valid manifest", args: []string{"analyze", manifest, "-o", "dot"}, wantStdout: []string{"digraph"}},
		{name: "version", args: []string{"version"}, wantStdout: []string{"cartographer dev", "commit:", "built:"}},
		{name: "no command prints help", wantStdout: []string{"Usage:", "Examples:"}},
		{name: "help flag", args: []string{"analyze", "--help"}, wantStdout: []string{"Examples:", "[PATH... | -]", "--exclude"}},
		{name: "quiet and verbose help", args: []string{"--help", "-q", "-v"}, wantStdout: []string{"Usage:"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, 0, code)
			assert.Empty(t, stderr)
			for _, want := range tt.wantStdout {
				assert.Contains(t, stdout, want)
			}
		})
	}
}

func TestMain_UsageErrors(t *testing.T) {
	manifest := writeTestInput(t, multiResourceYAML)
	const rootHint = "Run 'cartographer --help' for usage.\n"

	tests := []struct {
		name    string
		args    []string
		message string
		hint    string
	}{
		{name: "unknown flag", args: []string{"analyze", "--bogus"}, message: "unknown flag: --bogus", hint: usageHint},
		{name: "unknown root flag", args: []string{"--bogus"}, message: "unknown flag: --bogus", hint: rootHint},
		{name: "removed log level flag", args: []string{"analyze", "--log-level", "debug"}, message: "unknown flag: --log-level", hint: usageHint},
		{name: "unknown command", args: []string{"nope"}, message: `unknown command "nope" for "cartographer"`, hint: rootHint},
		{name: "misspelled command keeps its suggestion lines", args: []string{"analyz"}, message: "unknown command \"analyz\" for \"cartographer\"\n\nDid you mean this?\n\tanalyze\n", hint: rootHint},
		{name: "control characters in a flag", args: []string{"analyze", "--a\x1b[2J"}, message: `unknown flag: --a\x1b[2J`, hint: usageHint},
		{name: "flag without its value", args: []string{"analyze", "--exclude"}, message: "flag needs an argument: --exclude", hint: usageHint},
		{name: "quiet and verbose", args: []string{"analyze", "-q", "-v", manifest}, message: "--quiet and --verbose cannot be used together", hint: usageHint},
		{name: "quiet and verbose before the command", args: []string{"--quiet", "--verbose", "version"}, message: "--quiet and --verbose cannot be used together", hint: "Run 'cartographer version --help' for usage.\n"},
		{name: "all namespaces of a file", args: []string{"analyze", manifest, "--cluster=false", "-A"}, message: "--all-namespaces can only be used with --cluster", hint: usageHint},
		{name: "unknown format", args: []string{"analyze", manifest, "-o", "gif"}, message: `unknown output format "gif": use tree, dot, mermaid, json, png or svg`, hint: usageHint},
		{name: "image on stdout", args: []string{"analyze", manifest, "-o", "png"}, message: "-o png needs --out FILE, or --out - for stdout", hint: usageHint},
		{name: "svg to an empty output file", args: []string{"analyze", manifest, "-o", "svg", "--out", ""}, message: "--out is empty", hint: usageHint},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: "+tt.message+"\n"+tt.hint, stderr)
		})
	}
}

// cobra prints help and succeeds for these.
func TestMain_UnknownNameAfterHelpOrCompletion(t *testing.T) {
	const (
		helpHint       = "Run 'cartographer help --help' for usage.\n"
		completionHint = "Run 'cartographer completion --help' for usage.\n"
	)

	tests := []struct {
		args    []string
		message string
		hint    string
	}{
		{args: []string{"help", "nosuch"}, message: `unknown command "nosuch" for "cartographer"`, hint: helpHint},
		{args: []string{"help", "analyz"}, message: "unknown command \"analyz\" for \"cartographer\"\n\nDid you mean this?\n\tanalyze\n", hint: helpHint},
		{args: []string{"help", "nosuch", "check"}, message: `unknown command "nosuch" for "cartographer"`, hint: helpHint},
		{args: []string{"help", "check", "nosuch"}, message: `unknown command "nosuch" for "cartographer check"`, hint: helpHint},
		{args: []string{"help", "completion", "zhs"}, message: `unknown command "zhs" for "cartographer completion"`, hint: helpHint},
		{args: []string{"help", "a\x1b[2J"}, message: `unknown command "a\x1b[2J" for "cartographer"`, hint: helpHint},
		{args: []string{"completion", "zhs"}, message: `unknown command "zhs" for "cartographer completion"`, hint: completionHint},
		{args: []string{"completion", "zhs", "--help"}, message: `unknown command "zhs" for "cartographer completion"`, hint: completionHint},
		{args: []string{"completion", "-h", "zhs"}, message: `unknown command "zhs" for "cartographer completion"`, hint: completionHint},
		{args: []string{"completion", "--help", "zhs"}, message: `unknown command "zhs" for "cartographer completion"`, hint: completionHint},
		{args: []string{"completion", "-h", "zhs", "zsh"}, message: `unknown command "zhs" for "cartographer completion"`, hint: completionHint},
		{args: []string{"completion", "--config", "x", "-h", "zhs"}, message: `unknown command "zhs" for "cartographer completion"`, hint: completionHint},
		{args: []string{"completion", "-q", "zhs", "zsh"}, message: `unknown command "zhs" for "cartographer completion"`, hint: completionHint},
		{args: []string{"completion", "zsh", "nosuch"}, message: `unknown command "nosuch" for "cartographer completion zsh"`, hint: "Run 'cartographer completion zsh --help' for usage.\n"},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Equal(t, "Error: "+tt.message+"\n"+tt.hint, stderr)
		})
	}
}

func TestMain_KnownNameAfterHelpOrCompletion(t *testing.T) {
	// The help of a command, asked for in both ways.
	for _, path := range [][]string{
		{"analyze"}, {"check"}, {"why"}, {"diff"}, {"version"},
		{"completion"}, {"completion", "zsh"},
	} {
		t.Run("help "+strings.Join(path, " "), func(t *testing.T) {
			_, flagged, _ := run(t, "", append(slices.Clone(path), "--help")...)

			code, stdout, stderr := run(t, "", append([]string{"help"}, path...)...)

			assert.Equal(t, exitOK, code)
			assert.Empty(t, stderr)
			assert.Contains(t, stdout, "cartographer "+strings.Join(path, " "))
			assert.Equal(t, flagged, stdout)
		})
	}

	tests := []struct {
		args []string
		want string
	}{
		{args: []string{"help"}, want: "Usage:\n  cartographer [flags]\n"},
		{args: []string{"help", "help"}, want: "Usage:\n  cartographer help [command] [flags]\n"},
		// completion alone runs nothing, so its help names no flags of its own.
		{args: []string{"completion"}, want: "Usage:\n  cartographer completion [command]\n"},
		{args: []string{"completion", "bash"}, want: "# bash completion V2 for cartographer"},
		{args: []string{"completion", "zsh"}, want: "#compdef cartographer\n"},
		{args: []string{"completion", "fish"}, want: "# fish completion for cartographer"},
		{args: []string{"completion", "powershell"}, want: "# powershell completion for cartographer"},
		{args: []string{"__complete", "help", "che"}, want: "check\t"},
		{args: []string{"__complete", "completion", "zs"}, want: "zsh\t"},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, stdout, _ := run(t, "", tt.args...)

			assert.Equal(t, exitOK, code)
			assert.Contains(t, stdout, tt.want)
		})
	}
}

// A flag before a known name does not take the name for its value.
func TestMain_FlagBeforeNameAfterHelpOrCompletion(t *testing.T) {
	tests := []struct {
		args []string
		same []string
	}{
		{args: []string{"completion", "-h", "bash"}, same: []string{"completion", "bash", "--help"}},
		{args: []string{"completion", "--help", "bash"}, same: []string{"completion", "bash", "--help"}},
		{args: []string{"completion", "-h", "zsh"}, same: []string{"completion", "zsh", "--help"}},
		{args: []string{"completion", "--help", "zsh"}, same: []string{"completion", "zsh", "--help"}},
		{args: []string{"completion", "-h", "fish"}, same: []string{"completion", "fish", "--help"}},
		{args: []string{"completion", "-h", "powershell"}, same: []string{"completion", "powershell", "--help"}},
		{args: []string{"completion", "-q", "-h", "zsh"}, same: []string{"completion", "zsh", "--help"}},
		{args: []string{"completion", "--config", "x", "-h", "zsh"}, same: []string{"completion", "zsh", "--help"}},
		{args: []string{"completion", "--config", "x", "zsh"}, same: []string{"completion", "zsh"}},
		{args: []string{"completion", "-h"}, same: []string{"completion"}},
		{args: []string{"completion", "--config", "x"}, same: []string{"completion"}},
		{args: []string{"help", "-q", "check"}, same: []string{"help", "check"}},
		{args: []string{"help", "--config", "x", "check"}, same: []string{"help", "check"}},
		{args: []string{"help", "-h", "check"}, same: []string{"help", "--help"}},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			wantCode, want, _ := run(t, "", tt.same...)
			require.Equal(t, exitOK, wantCode)

			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, exitOK, code)
			assert.Empty(t, stderr)
			assert.Equal(t, want, stdout)
		})
	}
}

// An empty value, as an unset shell variable gives, is not a flag left out.
func TestMain_EmptyFlagValue(t *testing.T) {
	manifest := writeTestInput(t, multiResourceYAML)

	tests := []struct {
		path  string
		args  []string
		flags []string
	}{
		{path: "cartographer", flags: []string{"--config"}},
		{path: "cartographer analyze", args: []string{"analyze", manifest}, flags: []string{"--out", "--config", "--context", "--namespace", "-n"}},
		{path: "cartographer check", args: []string{"check", manifest}, flags: []string{"--out", "--config", "--context", "--namespace", "-n"}},
		{path: "cartographer why", args: []string{"why", "Secret/db-creds", "-f", manifest}, flags: []string{"--config", "--context", "--namespace", "-n"}},
		{path: "cartographer diff", args: []string{"diff", manifest, manifest}, flags: []string{"--out", "--config", "--namespace", "-n"}},
		{path: "cartographer version", args: []string{"version"}, flags: []string{"--config"}},
	}

	for _, tt := range tests {
		for _, flag := range tt.flags {
			long := flag
			if flag == "-n" {
				long = "--namespace"
			}
			// pflag reads "-n=" as the namespace "=", which counts as empty.
			for _, form := range [][]string{{flag, ""}, {flag + "="}} {
				t.Run(fmt.Sprintf("%s %q", tt.path, form), func(t *testing.T) {
					code, stdout, stderr := runWith(t, unread{t}, append(slices.Clone(tt.args), form...)...)

					assert.Equal(t, exitError, code)
					assert.Empty(t, stdout)
					assert.Equal(t, fmt.Sprintf("Error: %s is empty\nRun '%s --help' for usage.\n", long, tt.path), stderr)
				})
			}
		}
	}
}

// A flag left out is no error, "-n=" with a name gives that name, and an empty
// --exclude leaves out nothing.
func TestMain_FlagsThatMayBeAbsentOrEmpty(t *testing.T) {
	manifest := writeTestInput(t, multiResourceYAML)

	for _, args := range [][]string{
		{"analyze", manifest},
		{"check", manifest},
		{"why", "Secret/db-creds", "-f", manifest},
		{"diff", manifest, manifest},
	} {
		for name, more := range map[string][]string{
			"left out":        nil,
			"-n= with a name": {"-n=default"},
			"empty --exclude": {"--exclude", ""},
		} {
			t.Run(args[0]+" "+name, func(t *testing.T) {
				code, stdout, stderr := run(t, "", append(slices.Clone(args), more...)...)

				assert.NotEqual(t, exitError, code)
				assert.NotContains(t, stderr, "is empty")
				if args[0] != "diff" && args[0] != "check" {
					assert.NotEmpty(t, stdout)
				}
			})
		}
	}
}

func TestMain_EmptyFlagContactsNoCluster(t *testing.T) {
	for _, tt := range []struct {
		args  []string
		flags []string
	}{
		{args: []string{"analyze"}, flags: []string{"--context", "--namespace", "--config", "--out"}},
		{args: []string{"check"}, flags: []string{"--context", "--namespace", "--config", "--out"}},
		{args: []string{"why", "x"}, flags: []string{"--context", "--namespace", "--config"}},
	} {
		for _, flag := range tt.flags {
			t.Run(tt.args[0]+" "+flag, func(t *testing.T) {
				isolate(t)
				asked := serveObjects(t, nil)

				code, stdout, stderr := call("", append(slices.Clone(tt.args), "--cluster", flag, "")...)

				assert.Equal(t, exitError, code)
				assert.Empty(t, stdout)
				assert.Contains(t, stderr, flag+" is empty")
				assert.Empty(t, asked(), "the cluster was read")
			})
		}

		// The server does see a run that has no empty flag.
		t.Run(tt.args[0]+" without the flag", func(t *testing.T) {
			isolate(t)
			asked := serveObjects(t, nil)

			call("", append(slices.Clone(tt.args), "--cluster")...)

			assert.NotEmpty(t, asked())
		})
	}
}

func TestRejectEmptyFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		message string
	}{
		{name: "not given"},
		{name: "a file", args: []string{"--out", "f"}},
		{name: "stdout", args: []string{"--out", "-"}},
		{name: "another flag, empty", args: []string{"--exclude", ""}},
		{name: "a file named =", args: []string{"--out", "="}},
		{name: "-n= with a name", args: []string{"-n=prod"}},
		{name: "-n= without a name", args: []string{"-n="}, message: "--namespace is empty"},
		{name: "--namespace =", args: []string{"--namespace", "="}, message: "--namespace is empty"},
		{name: "empty --out", args: []string{"--out", ""}, message: "--out is empty"},
		{name: "empty --config", args: []string{"--config", ""}, message: "--config is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{}
			// Without --context, as diff is.
			for _, name := range []string{"out", "config", "exclude"} {
				cmd.Flags().String(name, "", "")
			}
			cmd.Flags().StringP("namespace", "n", "", "")
			require.NoError(t, cmd.ParseFlags(tt.args))

			err := rejectEmptyFlags(cmd)

			if tt.message == "" {
				assert.NoError(t, err)
				return
			}
			var usage usageError
			require.ErrorAs(t, err, &usage)
			assert.EqualError(t, err, tt.message)
		})
	}
}

// A runtime error is printed once, without the usage hint.
func TestMain_RuntimeErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.yaml")

	tests := []struct {
		name string
		args []string
		want string
		also string
	}{
		{name: "missing input file", args: []string{"analyze", missing}, want: "failed to read input file"},
		{name: "missing config file", args: []string{"analyze", "--config", missing, missing}, want: "config file"},
		{name: "invalid manifest", args: []string{"analyze", writeTestInput(t, brokenSecondDocYAML), "-o", "json"}, want: "failed to parse YAML content", also: "document 2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.True(t, strings.HasPrefix(stderr, "Error: "+tt.want), stderr)
			assert.Equal(t, 1, strings.Count(stderr, "Error:"))
			assert.Equal(t, 1, strings.Count(stderr, tt.want))
			assert.Contains(t, stderr, tt.also)
			assert.NotContains(t, stderr, "for usage")
		})
	}
}

// The path of a broken file is from outside, so it cannot control the terminal.
func TestMain_ErrorEscapesPaths(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a\x1b[2J\rb")
	require.NoError(t, os.Mkdir(dir, 0o700))
	writeFile(t, filepath.Join(dir, "broken.yaml"), brokenSecondDocYAML)

	code, stdout, stderr := run(t, "", "analyze", dir)

	assert.Equal(t, 2, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, `a\x1b[2J\rb/broken.yaml: document 2: `)
	assert.NotContains(t, stderr, "\x1b")
	assert.NotContains(t, stderr, "\r")
}

// A GraphViz that is missing or fails is reported on the lines it was written on.
func TestMain_ErrorKeepsGraphVizLines(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for dot is a shell script")
	}
	failing := t.TempDir()
	script := "#!/bin/sh\nprintf 'first\\n\\tsecond \\033[2J\\n' >&2\nexit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(failing, "dot"), []byte(script), 0o700))

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "missing", path: t.TempDir(), want: "\n\nInstall GraphViz:\n  macOS:   brew install graphviz\n"},
		{name: "fails", path: failing, want: "exit status 1\nstderr: first\n\tsecond \\x1b[2J\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("PATH", tt.path)

			code, _, stderr := run(t, multiResourceYAML, "analyze",
				"--out", filepath.Join(t.TempDir(), "graph.svg"))

			assert.Equal(t, 2, code)
			assert.Contains(t, stderr, tt.want)
			assert.NotContains(t, stderr, "\x1b")
		})
	}
}

// No command returns errFound yet, so a stub stands in for one.
func TestMain_ExitCodeFromCommandError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantCode   int
		wantStderr string
	}{
		{name: "nothing found wrong", wantCode: 0},
		{name: "found", err: errFound, wantCode: 1},
		{name: "found, wrapped", err: fmt.Errorf("check: %w", errFound), wantCode: 1},
		{name: "failure", err: errors.New("boom"), wantCode: 2, wantStderr: "Error: boom\n"},
		{
			name: "usage, wrapped", err: fmt.Errorf("stub: %w", usagef("bad %s", "args")), wantCode: 2,
			wantStderr: "Error: stub: bad args\nRun 'cartographer stub --help' for usage.\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, opts := newRootCmd()
			root.AddCommand(&cobra.Command{Use: "stub", RunE: func(*cobra.Command, []string) error { return tt.err }})
			var stdout, stderr strings.Builder
			root.SetOut(&stdout)
			root.SetErr(&stderr)
			root.SetArgs([]string{"stub"})

			code := runTree(root, opts)

			assert.Equal(t, tt.wantCode, code)
			assert.Equal(t, tt.wantStderr, stderr.String())
			assert.Empty(t, stdout.String())
		})
	}
}

// Main is given its arguments, so it must not fall back to the process's.
func TestMain_NilArgs(t *testing.T) {
	processArgs := os.Args
	t.Cleanup(func() { os.Args = processArgs })
	os.Args = []string{"cartographer", "version"}
	var stdout, stderr strings.Builder

	code := Main(nil, strings.NewReader(""), &stdout, &stderr)

	assert.Equal(t, 0, code)
	assert.Contains(t, stdout.String(), "Usage:")
	assert.Empty(t, stderr.String())
}

func TestMain_CallsShareNothing(t *testing.T) {
	manifest := writeTestInput(t, multiResourceYAML)
	noServices := writeTestInput(t, "exclude:\n  kinds: [Service]\n")
	plain := []string{"analyze", manifest}

	tests := []struct {
		name  string
		first []string
	}{
		{name: "format", first: []string{"analyze", manifest, "-o", "json"}},
		{name: "output file", first: []string{"analyze", manifest, "--out", tempFile(t, "shared-*.dot", "")}},
		{name: "config", first: []string{"analyze", manifest, "--config", noServices}},
		{name: "namespace", first: []string{"analyze", manifest, "--namespace", "prod"}},
		{name: "verbose", first: []string{"analyze", manifest, "--verbose"}},
		{name: "quiet", first: []string{"analyze", manifest, "--quiet"}},
		{name: "cluster", first: []string{"analyze", "--cluster", "--config", filepath.Join(t.TempDir(), "absent")}},
		{name: "all namespaces", first: []string{"analyze", manifest, "-A"}},
		{name: "help", first: []string{"analyze", "--help"}},
	}

	wantCode, wantStdout, wantStderr := run(t, "", plain...)
	require.Equal(t, 0, wantCode)
	require.Contains(t, wantStdout, "Service/web-svc")

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run(t, "", tt.first...)

			code, stdout, stderr := run(t, "", plain...)

			assert.Equal(t, wantCode, code)
			assert.Equal(t, wantStdout, stdout)
			assert.Equal(t, wantStderr, stderr)
		})
	}

	// The verbose flag of one call must not make -q of the next an error.
	t.Run("quiet after verbose", func(t *testing.T) {
		run(t, "", "version", "--verbose")

		code, _, stderr := run(t, "", "version", "--quiet")

		assert.Equal(t, 0, code, stderr)
	})
}

func TestMain_EnvironmentIsNotBound(t *testing.T) {
	args := []string{"analyze", writeTestInput(t, multiResourceYAML)}
	wantCode, wantStdout, wantStderr := run(t, "", args...)
	require.Equal(t, 0, wantCode)

	for name, value := range map[string]string{
		"CLUSTER":         "prod",
		"CLUSTER.CONTEXT": "prod",
		"EXCLUDE":         "Service",
		"EXCLUDE.KINDS":   "Service",
		"CONFIG":          "/absent",
		"INPUT":           "/absent",
		"QUIET":           "true",
		"VERBOSE":         "true",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)

			code, stdout, stderr := run(t, "", args...)

			assert.Equal(t, wantCode, code)
			assert.Equal(t, wantStdout, stdout)
			assert.Equal(t, wantStderr, stderr)
		})
	}
}

func TestMain_ConfigFile(t *testing.T) {
	// Each entry leaves the named resources out of an otherwise full graph.
	tests := []struct {
		name    string
		content string
		absent  []string
	}{
		{name: "empty file", content: ""},
		{name: "comments only", content: "# nothing\n"},
		{name: "null lists keep the default", content: "exclude:\n  kinds:\n  names:\n"},
		{name: "kinds", content: "exclude:\n  kinds: [Service]\n", absent: []string{"Service/web-svc"}},
		{name: "names", content: "exclude:\n  names: [web-svc]\n", absent: []string{"Service/web-svc"}},
		{name: "leading document marker", content: "---\nexclude:\n  kinds: [Service]\n", absent: []string{"Service/web-svc"}},
		{name: "end marker", content: "exclude:\n  kinds: [Service]\n...\n", absent: []string{"Service/web-svc"}},
		{name: "empty documents after", content: "exclude:\n  kinds: [Service]\n---\n# nothing\n---\nnull\n", absent: []string{"Service/web-svc"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o600))

			code, stdout, stderr := run(t, "", "analyze", "--config", path, writeTestInput(t, multiResourceYAML))

			require.Equal(t, 0, code, stderr)
			for _, name := range []string{"Deployment/web", "Secret/db-creds", "Service/web-svc"} {
				assert.Equal(t, !slices.Contains(tt.absent, name), strings.Contains(stdout, name), name)
			}
		})
	}
}

func TestMain_ConfigFileIsStrict(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "unknown top-level key", content: "output: dot\n", want: `unknown field "output"`},
		{name: "unknown cluster key", content: "cluster:\n  namespace: prod\n", want: `unknown field "namespace"`},
		{name: "unknown exclude key", content: "exclude:\n  kind: [Secret]\n", want: `unknown field "kind"`},
		{name: "removed log level", content: "log:\n  level: debug\n", want: `unknown field "log"`},
		{name: "repeated key", content: "exclude:\n  kinds: []\n  kinds: []\n", want: "already set in map"},
		{name: "wrong type", content: "exclude:\n  kinds: Secret\n", want: "cannot unmarshal"},
		{name: "not a mapping", content: "- exclude\n", want: "cannot unmarshal"},
		{name: "malformed", content: "cluster: [\n", want: "did not find expected node content"},
		{name: "second document", content: "exclude: {}\n---\nexclude:\n  kinds: [Secret]\n", want: "it holds more than one YAML document"},
		{name: "document after an empty one", content: "---\n---\nexclude: {}\n", want: "it holds more than one YAML document"},
		{name: "second document of another shape", content: "exclude: {}\n---\n- Secret\n", want: "it holds more than one YAML document"},
		{name: "malformed second document", content: "exclude: {}\n---\ncluster: [\n", want: "did not find expected node content"},
		{name: "text after the end marker", content: "exclude: {}\n...\nexclude: {}\n", want: "yaml: "},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTestInput(t, tt.content)

			code, stdout, stderr := run(t, "", "analyze", "--config", path, writeTestInput(t, multiResourceYAML))

			assert.Equal(t, 2, code)
			assert.Empty(t, stdout)
			assert.True(t, strings.HasPrefix(stderr, fmt.Sprintf("Error: config file %q: ", path)), stderr)
			assert.Contains(t, stderr, tt.want)
		})
	}
}

func TestMain_MissingConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent\nconfig.yaml")

	code, _, stderr := run(t, "", "analyze", "--config", path, writeTestInput(t, multiResourceYAML))

	assert.Equal(t, 2, code)
	want := fmt.Sprintf("Error: config file %q: ", path)
	assert.True(t, strings.HasPrefix(stderr, want), stderr)
	assert.Equal(t, 1, strings.Count(stderr, "\n"), "the path appears once, quoted")
}

// The working directory's file is read, --config replaces it, and without
// either the home file applies.
func TestMain_ConfigLookup(t *testing.T) {
	manifest := writeTestInput(t, multiResourceYAML)
	const (
		noService = "exclude:\n  kinds: [Service]\n"
		noSecret  = "exclude:\n  kinds: [Secret]\n"
	)

	tests := []struct {
		name        string
		local, home string
		flag        string
		service     bool
		secret      bool
	}{
		{name: "defaults", service: true, secret: true},
		{name: "home file", home: noSecret, service: true},
		{name: "local file alone", local: noService, secret: true},
		{name: "local file before home", local: noService, home: noSecret, secret: true},
		{name: "--config before both", flag: noSecret, local: noService, home: noService, service: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := isolate(t)
			writeFile(t, filepath.Join(s.work, configName), tt.local)
			writeFile(t, filepath.Join(s.home, configName), tt.home)
			args := []string{"analyze", manifest}
			if tt.flag != "" {
				args = append(args, "--config", writeTestInput(t, tt.flag))
			}

			code, stdout, stderr := call("", args...)

			require.Equal(t, 0, code, stderr)
			assert.Equal(t, tt.service, strings.Contains(stdout, "Service/web-svc"), "Service")
			assert.Equal(t, tt.secret, strings.Contains(stdout, "Secret/db-creds"), "Secret")
		})
	}
}

// version needs no config, so a broken one does not stop it.
func TestMain_VersionReadsNoConfig(t *testing.T) {
	s := isolate(t)
	writeFile(t, filepath.Join(s.work, configName), "cluster: [\n")

	code, stdout, stderr := call("", "version")

	assert.Equal(t, 0, code)
	assert.Contains(t, stdout, "cartographer")
	assert.Empty(t, stderr)
}

func TestNewRootCmd_EveryCommandHasAnExample(t *testing.T) {
	root, _ := newRootCmd()

	require.NotEmpty(t, root.Commands())
	for _, c := range append(root.Commands(), root) {
		assert.NotEmpty(t, c.Example, c.CommandPath())
	}
}

// Main catches no signal, so Ctrl-C ends a run that is blocked reading a pipe,
// and what it has read by then does not replace a file.
func TestMain_SignalWhileReading(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("signals cannot be sent to a process")
	}
	binary := filepath.Join(t.TempDir(), "cartographer")
	out, err := exec.Command("go", "build", "-o", binary, "github.com/HMetcalfeW/cartographer").CombinedOutput()
	require.NoError(t, err, string(out))
	// More than a pipe holds, so writing it returns only once the command is
	// reading.
	partial := multiResourceYAML + strings.Repeat("# padding\n", 100_000)
	// A child inherits an ignored signal, as a shell's background job does
	// SIGINT. One that is caught here is at its default in the child.
	caught := make(chan os.Signal, 1)
	signal.Notify(caught, os.Interrupt, syscall.SIGTERM)
	t.Cleanup(func() { signal.Stop(caught) })

	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			dir := t.TempDir()
			output := filepath.Join(dir, "graph.dot")
			writeFile(t, output, "keep me")
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			t.Cleanup(cancel)
			command := exec.CommandContext(ctx, binary, "analyze", "-", "--out", output)
			command.Dir = dir
			command.Env = append(os.Environ(), "HOME="+dir, "KUBECONFIG="+filepath.Join(dir, "absent"))
			stdin, err := command.StdinPipe()
			require.NoError(t, err)
			require.NoError(t, command.Start())
			_, err = io.WriteString(stdin, partial)
			require.NoError(t, err)

			require.NoError(t, command.Process.Signal(sig))

			var exit *exec.ExitError
			require.ErrorAs(t, command.Wait(), &exit)
			status, ok := exit.Sys().(syscall.WaitStatus)
			require.True(t, ok)
			require.True(t, status.Signaled(), "exited with %d", exit.ExitCode())
			assert.Equal(t, sig, status.Signal(), "SIGKILL means the deadline passed")
			written, err := os.ReadFile(output)
			require.NoError(t, err)
			assert.Equal(t, "keep me", string(written))
		})
	}
}

// Without a help flag of its own, the root takes the command after -h for the
// value of -h.
func TestRootCmd_HelpFlagBeforeCommand(t *testing.T) {
	_, rootHelp, _ := run(t, "", "--help")

	tests := []struct {
		args []string
		same []string
	}{
		{args: []string{"-h", "analyze"}, same: []string{"analyze", "--help"}},
		{args: []string{"--help", "analyze"}, same: []string{"analyze", "--help"}},
		{args: []string{"-h", "check"}, same: []string{"check", "--help"}},
		{args: []string{"-h", "why"}, same: []string{"why", "--help"}},
		{args: []string{"-h", "why", "Secret/db-creds"}, same: []string{"why", "--help"}},
		{args: []string{"-h", "diff"}, same: []string{"diff", "--help"}},
		{args: []string{"-h", "version"}, same: []string{"version", "--help"}},
		{args: []string{"-h", "help"}, same: []string{"help", "--help"}},
		{args: []string{"-q", "-h", "analyze"}, same: []string{"analyze", "--help"}},
		{args: []string{"--config", "x", "-h", "check"}, same: []string{"check", "--help"}},
		{args: []string{"-h", "completion"}, same: []string{"completion", "--help"}},
		{args: []string{"-h", "completion", "bash"}, same: []string{"completion", "bash", "--help"}},
		{args: []string{"-h", "completion", "zsh"}, same: []string{"completion", "zsh", "--help"}},
		{args: []string{"-h", "completion", "fish"}, same: []string{"completion", "fish", "--help"}},
		{args: []string{"-h", "completion", "powershell"}, same: []string{"completion", "powershell", "--help"}},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			wantCode, want, _ := run(t, "", tt.same...)
			require.Equal(t, exitOK, wantCode)
			require.NotEqual(t, want, rootHelp, "the help of no command")

			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, exitOK, code)
			assert.Empty(t, stderr)
			assert.Equal(t, want, stdout)
		})
	}
}

func TestRootCmd_HelpFlagBeforeUnknownName(t *testing.T) {
	const (
		rootHint       = "Run 'cartographer --help' for usage.\n"
		completionHint = "Run 'cartographer completion --help' for usage.\n"
	)

	tests := []struct {
		args []string
		want string
	}{
		{args: []string{"-h", "nosuch"}, want: "Error: unknown command \"nosuch\" for \"cartographer\"\n" + rootHint},
		{
			args: []string{"--help", "analyz"},
			want: "Error: unknown command \"analyz\" for \"cartographer\"\n\nDid you mean this?\n\tanalyze\n\n" + rootHint,
		},
		{
			args: []string{"-h", "completion", "zhs"},
			want: "Error: unknown command \"zhs\" for \"cartographer completion\"\n" + completionHint,
		},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			code, stdout, stderr := run(t, "", tt.args...)

			assert.Equal(t, exitError, code)
			assert.Empty(t, stdout)
			assert.Equal(t, tt.want, stderr)
		})
	}
}

// runAs is run by a process that was started as path.
func runAs(t *testing.T, path string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	processArgs := os.Args
	t.Cleanup(func() { os.Args = processArgs })
	os.Args = []string{path}
	return run(t, "", args...)
}

var (
	pluginPaths = []string{
		"kubectl-cartographer",
		"/home/someone/.krew/bin/kubectl-cartographer",
		"kubectl-cartographer.exe",
	}
	plainPaths = []string{
		"cartographer",
		"/usr/local/bin/cartographer",
		"cartographer.exe",
		"mykubectl-cartographer",
		"/opt/kubectl-plugins/cartographer",
	}
	// commandHelps are the commands whose help suggests command lines.
	commandHelps = [][]string{
		nil, {"analyze"}, {"check"}, {"why"}, {"diff"}, {"version"}, {"help"},
		{"completion"}, {"completion", "bash"}, {"completion", "zsh"},
		{"completion", "fish"}, {"completion", "powershell"},
	}
	// bareName is the name as a command, not as part of a path or a file name.
	bareName = regexp.MustCompile(`(?m)(^|[\s("'])cartographer($|[\s"'])`)
)

func TestRootCmd_PluginNameInHelp(t *testing.T) {
	for _, path := range pluginPaths {
		for _, command := range commandHelps {
			args := append(slices.Clone(command), "--help")
			t.Run(path+" "+strings.Join(args, " "), func(t *testing.T) {
				code, stdout, stderr := runAs(t, path, args...)

				assert.Equal(t, exitOK, code)
				assert.Empty(t, stderr)
				usage := strings.Join(append([]string{"Usage:\n  kubectl cartographer"}, command...), " ")
				assert.Contains(t, stdout, usage)
				assert.NotRegexp(t, bareName, strings.ReplaceAll(stdout, "kubectl cartographer", ""))
			})
		}
	}

	tests := []struct {
		args []string
		want []string
	}{
		{args: nil, want: []string{
			"  kubectl cartographer [flags]\n  kubectl cartographer [command]\n",
			"  kubectl cartographer analyze manifests.yaml\n",
			"| kubectl cartographer check -\n",
			"help for kubectl cartographer\n",
			`Use "kubectl cartographer [command] --help"`,
		}},
		{args: []string{"-h", "analyze"}, want: []string{"| kubectl cartographer analyze - -o mermaid\n"}},
		{args: []string{"why", "--help"}, want: []string{"| kubectl cartographer why Secret/db-creds\n"}},
		{args: []string{"version", "--help"}, want: []string{"  kubectl cartographer version\n"}},
		{args: []string{"help", "help"}, want: []string{"Simply type kubectl cartographer help [path to command]"}},
		{args: []string{"completion", "bash", "--help"}, want: []string{
			"source <(kubectl cartographer completion bash)\n",
			"kubectl cartographer completion bash > /etc/bash_completion.d/cartographer\n",
		}},
		{args: []string{"completion", "zsh", "--help"}, want: []string{
			`kubectl cartographer completion zsh > "${fpath[1]}/_cartographer"`,
		}},
	}

	for _, tt := range tests {
		t.Run("says "+strings.Join(tt.args, " "), func(t *testing.T) {
			_, stdout, _ := runAs(t, "kubectl-cartographer", tt.args...)

			for _, want := range tt.want {
				assert.Contains(t, stdout, want)
			}
		})
	}
}

func TestRootCmd_PlainNameInHelp(t *testing.T) {
	for _, command := range commandHelps {
		args := append(slices.Clone(command), "--help")
		_, want, _ := runAs(t, "cartographer", args...)

		for _, path := range plainPaths {
			t.Run(path+" "+strings.Join(args, " "), func(t *testing.T) {
				code, stdout, stderr := runAs(t, path, args...)

				assert.Equal(t, exitOK, code)
				assert.Empty(t, stderr)
				usage := strings.Join(append([]string{"Usage:\n  cartographer"}, command...), " ")
				assert.Contains(t, stdout, usage)
				assert.NotContains(t, stdout, "kubectl cartographer")
				assert.Equal(t, want, stdout)
			})
		}
	}
}

// The completion scripts are for a command named cartographer, so the help of a
// plugin does not offer them. They are still written when asked for.
func TestRootCmd_CompletionInHelp(t *testing.T) {
	const listed = "\n  completion  Generate the autocompletion script for the specified shell\n"
	helps := [][]string{nil, {"--help"}, {"-h"}, {"help"}}

	for _, path := range pluginPaths {
		t.Run(path, func(t *testing.T) {
			for _, args := range helps {
				code, stdout, _ := runAs(t, path, args...)

				assert.Equal(t, exitOK, code)
				assert.Contains(t, stdout, "\n  check ")
				assert.NotContains(t, stdout, "\n  completion ")
			}

			_, completions, _ := runAs(t, path, "__complete", "help", "comp")
			assert.NotContains(t, completions, "completion\t")
			_, _, suggestions := runAs(t, path, "complet")
			assert.NotContains(t, suggestions, "\tcompletion\n")

			code, stdout, stderr := runAs(t, path, "completion", "zsh")
			assert.Equal(t, exitOK, code)
			assert.Empty(t, stderr)
			assert.Contains(t, stdout, "#compdef cartographer\n")
		})
	}

	for _, path := range plainPaths {
		t.Run(path, func(t *testing.T) {
			for _, args := range helps {
				_, stdout, _ := runAs(t, path, args...)

				assert.Contains(t, stdout, listed)
			}

			_, completions, _ := runAs(t, path, "__complete", "help", "comp")
			assert.Contains(t, completions, "completion\t")
			_, _, suggestions := runAs(t, path, "complet")
			assert.Contains(t, suggestions, "\tcompletion\n")
		})
	}
}

// The version names the program, not a command line, and completion scripts
// complete the command cartographer.
func TestRootCmd_PluginNameLeavesOutput(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"completion", "bash"}, {"completion", "zsh"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			_, want, _ := runAs(t, "cartographer", args...)

			code, stdout, stderr := runAs(t, "kubectl-cartographer", args...)

			assert.Equal(t, exitOK, code)
			assert.Empty(t, stderr)
			assert.Equal(t, want, stdout)
		})
	}
}

func TestRootCmd_NameInErrors(t *testing.T) {
	chart := writeDir(t, map[string]string{"Chart.yaml": "name: c\n"})
	unrendered := writeDir(t, map[string]string{"app.yaml": "kind: {{ .Kind }\n"})
	// What the user wrote is not rewritten.
	absent := filepath.Join(t.TempDir(), "my cartographer notes.yaml")

	tests := []struct {
		name string
		args []string
		want []string // %[1]s is how the program is run
	}{
		{name: "unknown flag", args: []string{"analyze", "--bogus"},
			want: []string{"Run '%[1]s analyze --help' for usage.\n"}},
		{name: "unknown command", args: []string{"nosuch"},
			want: []string{`unknown command "nosuch" for "%[1]s"`, "Run '%[1]s --help' for usage.\n"}},
		{name: "unknown help topic", args: []string{"help", "nosuch"},
			want: []string{`unknown command "nosuch" for "%[1]s"`, "Run '%[1]s help --help' for usage.\n"}},
		{name: "unknown shell", args: []string{"completion", "zhs"},
			want: []string{`unknown command "zhs" for "%[1]s completion"`, "Run '%[1]s completion --help' for usage.\n"}},
		{name: "unknown name after -h", args: []string{"-h", "nosuch"},
			want: []string{`unknown command "nosuch" for "%[1]s"`}},
		{name: "a Helm chart", args: []string{"analyze", chart},
			want: []string{"render it first: helm template " + chart + " | %[1]s analyze -\n"}},
		{name: "a Helm template", args: []string{"check", unrendered},
			want: []string{"render the chart first: helm template <chart> | %[1]s analyze -\n"}},
		{name: "a path with the name in it", args: []string{"analyze", absent},
			want: []string{"my cartographer notes.yaml"}},
	}

	names := map[string]string{"cartographer": "cartographer", "kubectl-cartographer": "kubectl cartographer"}
	for path, name := range names {
		for _, tt := range tests {
			t.Run(path+"/"+tt.name, func(t *testing.T) {
				code, stdout, stderr := runAs(t, path, tt.args...)

				assert.Equal(t, exitError, code)
				assert.Empty(t, stdout)
				for _, want := range tt.want {
					assert.Contains(t, stderr, strings.ReplaceAll(want, "%[1]s", name))
				}
				if path == "cartographer" {
					assert.NotContains(t, stderr, "kubectl cartographer")
				}
			})
		}
	}
}

type goreleaserConfig struct {
	Builds []struct {
		Binary       string
		Goos, Goarch []string
	}
	Archives []struct {
		Formats         []string
		FormatOverrides []struct {
			Goos    string
			Formats []string
		} `yaml:"format_overrides"`
		NameTemplate string `yaml:"name_template"`
		Files        []string
	}
}

type krewPlugin struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string
	Metadata   struct{ Name string }
	Spec       struct {
		Version          string
		Homepage         string
		ShortDescription string `yaml:"shortDescription"`
		Description      string
		Platforms        []struct {
			Selector struct {
				MatchLabels struct{ OS, Arch string } `yaml:"matchLabels"`
			}
			URI    string
			Sha256 string
			Bin    string
			Files  []struct{ From, To string }
		}
	}
}

type krewAsset struct{ uri, bin string }

// renderKrew renders .krew.yaml for tag with the two functions of
// krew-release-bot (pkg/source/template.go), but downloads nothing to hash.
func renderKrew(t *testing.T, tag string) krewPlugin {
	t.Helper()
	funcs := template.FuncMap{
		// The bot renders the URL as a template of its own.
		"addURIAndSha": func(url, tag string) (string, error) {
			inner, err := template.New("url").Parse(url)
			if err != nil {
				return "", err
			}
			var uri strings.Builder
			err = inner.Execute(&uri, struct{ TagName string }{tag})
			return fmt.Sprintf("uri: %s\n    sha256: %s", uri.String(), strings.Repeat("0", 64)), err
		},
		"indent": func(spaces int, v string) string {
			v = strings.ReplaceAll(v, "    sha256:", "sha256:")
			pad := strings.Repeat(" ", spaces)
			return strings.TrimSpace(pad + strings.ReplaceAll(v, "\n", "\n"+pad))
		},
	}
	source, err := os.ReadFile("../.krew.yaml")
	require.NoError(t, err)
	manifest, err := template.New("krew").Funcs(funcs).Parse(string(source))
	require.NoError(t, err)
	var rendered bytes.Buffer
	require.NoError(t, manifest.Execute(&rendered, struct{ TagName string }{tag}))

	var plugin krewPlugin
	decoder := yaml.NewDecoder(bytes.NewReader(rendered.Bytes()))
	decoder.KnownFields(true)
	require.NoError(t, decoder.Decode(&plugin), "%s", rendered.String())
	return plugin
}

// releaseAssets returns what .goreleaser.yaml publishes for tag, by os/arch.
func releaseAssets(t *testing.T, tag string) map[string]krewAsset {
	t.Helper()
	source, err := os.ReadFile("../.goreleaser.yaml")
	require.NoError(t, err)
	var config goreleaserConfig
	require.NoError(t, yaml.Unmarshal(source, &config))
	require.Len(t, config.Builds, 1)
	require.Len(t, config.Archives, 1)
	build, archive := config.Builds[0], config.Archives[0]
	// krew refuses a plugin whose licence it cannot install.
	require.Subset(t, archive.Files, []string{"LICENSE", "NOTICE"})
	name, err := template.New("name").Parse(archive.NameTemplate)
	require.NoError(t, err)

	assets := map[string]krewAsset{}
	for _, goos := range build.Goos {
		format, bin := archive.Formats[0], build.Binary
		for _, override := range archive.FormatOverrides {
			if override.Goos == goos {
				format = override.Formats[0]
			}
		}
		if goos == "windows" {
			bin += ".exe"
		}
		for _, arch := range build.Goarch {
			var file strings.Builder
			// With no project_name, ProjectName is that of the repository.
			require.NoError(t, name.Execute(&file, map[string]string{
				"ProjectName": "cartographer", "Version": strings.TrimPrefix(tag, "v"), "Os": goos, "Arch": arch,
			}))
			assets[goos+"/"+arch] = krewAsset{
				uri: "https://github.com/HMetcalfeW/cartographer/releases/download/" + tag + "/" + file.String() + "." + format,
				bin: bin,
			}
		}
	}
	return assets
}

func TestKrewManifest(t *testing.T) {
	for _, tag := range []string{"v1.2.3", "v2.0.0-rc.1"} {
		t.Run(tag, func(t *testing.T) {
			plugin := renderKrew(t, tag)

			assert.Equal(t, "krew.googlecontainertools.github.com/v1alpha2", plugin.APIVersion)
			assert.Equal(t, "Plugin", plugin.Kind)
			assert.Equal(t, "cartographer", plugin.Metadata.Name)
			assert.Equal(t, tag, plugin.Spec.Version)
			assert.NotEmpty(t, plugin.Spec.ShortDescription)
			assert.LessOrEqual(t, len(plugin.Spec.ShortDescription), 50)
			assert.NotEmpty(t, plugin.Spec.Description)
			assert.NotContains(t, plugin.Spec.Description, "--")

			got := map[string]krewAsset{}
			for _, p := range plugin.Spec.Platforms {
				platform := p.Selector.MatchLabels.OS + "/" + p.Selector.MatchLabels.Arch
				assert.NotContains(t, got, platform, "listed twice")
				got[platform] = krewAsset{uri: p.URI, bin: p.Bin}
				assert.NotEmpty(t, p.Sha256, platform)
				// Without files, krew installs the whole archive, licence included.
				assert.Empty(t, p.Files, platform)
			}
			assert.Equal(t, releaseAssets(t, tag), got)
		})
	}
}
