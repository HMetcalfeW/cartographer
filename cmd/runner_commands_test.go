package cmd

import (
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// runnerFile is a file name that both forms of a command can come from.
	runnerFile = "::error::##[warning]f.yaml"

	// Every text of hostilePods is one that the runner would act on: at the
	// start of a line, or, with "##[", anywhere in one.
	hostilePods = `# Source: ##[error]chart/t.yaml
apiVersion: v1
kind: Pod
metadata:
  name: "##[add-mask]app"
  namespace: "::error::ns"
  labels: {app.kubernetes.io/instance: "::error::##[group]i", tier: web}
  annotations: {cartographer/ignore-missing: "##[error]bad"}
spec:
  containers:
  - name: c
    image: "##[debug]img"
    envFrom: [{secretRef: {name: "##[add-mask]s"}}]
    env:
    - name: k
      valueFrom: {configMapKeyRef: {name: cm, key: "##[error]k"}}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: cm
  namespace: "::error::ns"
  ownerReferences: [{apiVersion: v1, kind: "::error::##[notice]K", name: owner}]
data: {other: v}
---
apiVersion: v1
kind: Service
metadata: {name: "::error::web", namespace: "::error::ns"}
spec:
  selector: {tier: web}
  ports: [{port: 80}]
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: in, namespace: "::error::ns"}
spec:
  defaultBackend: {service: {name: "::error::web", port: {name: "##[warning]p"}}}
---
apiVersion: v1
kind: Service
metadata: {name: "##[error]none", namespace: "::error::ns"}
spec:
  selector: {tier: none}
---
apiVersion: v1
kind: Pod
metadata:
  name: "##[add-mask]app"
  namespace: other
  labels: "##[error] not a map"
`

	// hostileOwner has no namespace, so that a tree line starts with a kind.
	hostileOwner = `apiVersion: v1
kind: ConfigMap
metadata:
  name: app
  ownerReferences: [{apiVersion: v1, kind: "::error::##[notice]K", name: owner}]
`
)

var (
	// runnerCommands are the commands that actions/runner registers.
	runnerCommands = []string{
		"add-mask", "add-matcher", "add-path", "debug", "echo", "endgroup", "error", "group",
		"internal-set-repo-path", "notice", "remove-matcher", "save-state", "set-env",
		"set-output", "stop-commands", "warning",
	}
)

// registered is the lookup of the command name that both parsers do.
func registered(info string) bool {
	name, _, _ := strings.Cut(info, " ")
	return slices.ContainsFunc(runnerCommands, func(c string) bool { return strings.EqualFold(c, name) })
}

// parsesV2 reports whether ActionCommand.TryParseV2 of actions/runner reads
// line as a command: "::name properties::data".
func parsesV2(line string) bool {
	rest, ok := strings.CutPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "::")
	if !ok {
		return false
	}
	info, _, ok := strings.Cut(rest, "::")
	return ok && registered(info)
}

// parsesV1 is the same for ActionCommand.TryParse: "##[name properties]data".
func parsesV1(line string) bool {
	_, rest, ok := strings.Cut(line, "##[")
	if !ok {
		return false
	}
	info, _, ok := strings.Cut(rest, "]")
	return ok && registered(info)
}

// runnerLines splits out as the runner reads the output of a step.
func runnerLines(out string) []string {
	return strings.FieldsFunc(out, func(r rune) bool { return r == '\n' || r == '\r' })
}

func TestRunnerParsers(t *testing.T) {
	tests := []struct {
		line   string
		v2, v1 bool
	}{
		{line: "::error::x", v2: true},
		{line: " \t::add-mask::x", v2: true},
		{line: "::warning file=a,line=1::x", v2: true},
		{line: "::ERROR::x", v2: true},
		{line: "##[error]x", v1: true},
		{line: "a ##[set-output name=a]b", v1: true},
		{line: "a ::error::x"},
		{line: "::nothing::x"},
		{line: "::error"},
		{line: "##[nothing]x"},
		{line: "##[error"},
		{line: `##\x5berror]x`},
		{line: `\x3a:error::x`},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			assert.Equal(t, tt.v2, parsesV2(tt.line))
			assert.Equal(t, tt.v1, parsesV1(tt.line))
		})
	}
}

func TestRunnerCommands(t *testing.T) {
	isolate(t)
	writeFile(t, runnerFile, hostilePods)
	writeFile(t, "owner.yaml", hostileOwner)
	require.NoError(t, os.Mkdir("chart", 0o700))
	writeFile(t, "chart/app.yaml", hostileOwner)
	writeFile(t, "chart/##[error]values.yaml", "replicas: 1\n")
	require.NoError(t, os.Mkdir("##[error]bad", 0o700))
	writeFile(t, "##[error]bad/::error::bad.yaml", "kind: [##[error]\n")

	const (
		escaped = `##\x5b`
		pod     = "::error::ns/Pod/##[add-mask]app"
		owner   = "::error::ns/::error::##[notice]K/owner"
	)
	// want is text that shows that the hostile input reached stdout or stderr.
	tests := []struct {
		name  string
		args  []string
		code  int
		want  []string
		image bool
	}{
		{name: "analyze tree", args: []string{"analyze", runnerFile, "-v"}, want: []string{
			"\n" + `\x3a:error::ns/`, `##\x5badd-mask]s`, `\x3a:error::##\x5bwarning]f.yaml (`,
			`level=WARN msg="Ignoring pod labels`,
		}},
		{name: "analyze tree, kind first", args: []string{"analyze", "owner.yaml"}, want: []string{
			"\n" + `\x3a:error::##\x5bnotice]K/owner`,
		}},
		{name: "skipped file", args: []string{"analyze", "chart"}, want: []string{`warning: chart/##\x5berror]values.yaml`}},
		{name: "analyze dot", args: []string{"analyze", runnerFile, "-o", "dot", "-v"}, want: []string{`##\\x5badd-mask]s`}},
		{name: "analyze mermaid", args: []string{"analyze", runnerFile, "-o", "mermaid"}, want: []string{"#35;#35;#92;x5badd-mask]s"}},
		{name: "analyze json", args: []string{"analyze", runnerFile, "-o", "json"}, want: []string{`##\u005badd-mask]s`}},
		{name: "analyze svg", args: []string{"analyze", runnerFile, "-o", "svg", "--out", "-"}, image: true, want: []string{`##\x5badd`}},
		{name: "check text", args: []string{"check", runnerFile, "--images", "--selectors", "-v"}, code: 1, want: []string{
			`##\x5badd-mask]s`, `key "##\x5berror]k"`, `port ##\x5bwarning]p`, `##\x5bdebug]img`,
			`##\x5berror]none`, `at \x3a:error::##\x5bwarning]f.yaml:2 (##\x5berror]chart/t.yaml)`,
			`warning: \x3a:error::ns/`,
		}},
		{name: "check json", args: []string{"check", runnerFile, "--images", "--selectors", "-o", "json"}, code: 1, want: []string{
			`##\u005badd-mask]s`, `##\u005berror]k`, `##\u005bwarning]p`, `##\u005bdebug]img`,
		}},
		{name: "check github", args: []string{"check", runnerFile, "--images", "--selectors", "-o", "github"}, code: 1, want: []string{
			`##\x5badd-mask]s`, `::error file=\x3a`, `::warning file=`,
		}},
		{name: "diff text", args: []string{"diff", "owner.yaml", runnerFile, "-v"}, code: 1, want: []string{`##\x5badd-mask]s`}},
		{name: "diff json", args: []string{"diff", "owner.yaml", runnerFile, "-o", "json"}, code: 1, want: []string{`##\u005badd-mask]s`}},
		{name: "diff markdown", args: []string{"diff", "owner.yaml", runnerFile, "-o", "markdown"}, code: 1, want: []string{
			`##\x5badd-mask]s`, "#35;#35;#92;x5badd-mask]s",
		}},
		{name: "diff, removed", args: []string{"diff", runnerFile, "owner.yaml"}, code: 1, want: []string{escaped}},
		{name: "why tree", args: []string{"why", "Secret/*add-mask*", "--file", runnerFile}, want: []string{escaped}},
		{name: "why, nothing depends", args: []string{"why", "::error::ns/Service/::error::web", "--file", runnerFile}, want: []string{`\x3a:error::ns/Service/`}},
		{name: "why path", args: []string{"why", "::error::ns/Secret/##[add-mask]s", "::error::ns/Service/::error::web", "--file", runnerFile}, want: []string{"\n" + `└─ \x3a:error::ns/`}},
		{name: "why, same resource", args: []string{"why", pod, pod, "--file", runnerFile}, want: []string{escaped}},
		{name: "why, no path", args: []string{"why", owner, pod, "--file", runnerFile}, code: 1, want: []string{"no path from " + `\x3a:error::ns/`}},
		{name: "why, several matches", args: []string{"why", "Pod/*app", owner, "--file", runnerFile}, code: 2, want: []string{
			"\n\t" + `\x3a:error::ns/Pod/##\x5badd-mask]app`,
		}},
		{name: "why, no match", args: []string{"why", "::error::##[error]gone", "--file", runnerFile}, code: 2, want: []string{`##\x5berror]gone`}},
		{name: "invalid YAML", args: []string{"analyze", "##[error]bad", "-v"}, code: 2, want: []string{`##\x5berror]bad`}},
		{name: "path with a line break", args: []string{"check", "gone\n::error::x\n  ##[error]y"}, code: 2, want: []string{
			`gone\n::error::x\n  ##\x5berror]y`,
		}},
		{name: "flag with line breaks", args: []string{"check", "--x\n::error::y\n  ##[error]z"}, code: 2, want: []string{
			"\n" + `\x3a:error::y`, `  ##\x5berror]z`,
		}},
		{name: "unknown format", args: []string{"analyze", runnerFile, "-o", "##[error]x"}, code: 2, want: []string{escaped}},
		{name: "unknown flag", args: []string{"check", "--##[error]x"}, code: 2, want: []string{escaped}},
		{name: "unknown command", args: []string{"::error::##[error]x"}, code: 2, want: []string{escaped}},
		{name: "config file that is not there", args: []string{"analyze", runnerFile, "--config", runnerFile + "x"}, code: 2, want: []string{escaped}},
		{name: "output file that cannot be made", args: []string{"analyze", runnerFile, "--out", "##[error]gone/x"}, code: 2, want: []string{escaped}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.image && !graphvizAvailable() {
				t.Skip("graphviz not installed")
			}

			code, stdout, stderr := call("", tt.args...)

			require.Equal(t, tt.code, code, "stdout: %s\nstderr: %s", stdout, stderr)
			for _, want := range tt.want {
				assert.Contains(t, "\n"+stdout+"\n"+stderr, want)
			}
			assert.NotContains(t, stdout+stderr, "##[")
			findings := slices.Contains(tt.args, "github")
			for _, line := range runnerLines(stdout) {
				assert.False(t, parsesV1(line), "stdout: %q", line)
				if findings && (strings.HasPrefix(line, "::error ") || strings.HasPrefix(line, "::warning ")) {
					continue
				}
				assert.False(t, parsesV2(line), "stdout: %q", line)
			}
			for _, line := range runnerLines(stderr) {
				assert.False(t, parsesV1(line) || parsesV2(line), "stderr: %q", line)
			}
		})
	}
}
