package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// longHelp returns the long help of a command as one line.
func longHelp(t *testing.T, command string) string {
	t.Helper()
	code, stdout, stderr := run(t, "", command, "--help")
	require.Equal(t, exitOK, code, stderr)
	long, _, found := strings.Cut(stdout, "\nUsage:\n")
	require.True(t, found, stdout)
	return strings.Join(strings.Fields(long), " ")
}

// The writing rule of AGENTS.md: a long help says what the exit codes mean,
// calls a Kubernetes object an object and has no sales words.
func TestLongHelp_WritingRule(t *testing.T) {
	for _, command := range []string{"analyze", "check", "diff", "why"} {
		t.Run(command, func(t *testing.T) {
			long := longHelp(t, command)

			assert.Contains(t, long, "The exit code is 0")
			assert.NotRegexp(t, `(?i)\bresources?\b|\b(powerful|seamless|simply)\b`, long)
		})
	}
}

func TestLongHelp_Statements(t *testing.T) {
	tests := []struct {
		command string
		want    []string
		// gone are statements that were wrong or too narrow.
		gone []string
	}{
		{
			command: "analyze",
			want: []string{
				"With --cluster, analyze reads a live cluster instead, and takes no PATH.",
				"By default, analyze prints a tree on stdout.",
				"The png and svg formats need Graphviz, and --out.",
				"The exit code is 0 when the result is written, and 2 on an error, such as a --focus pattern " +
					"that matches nothing.",
			},
		},
		{
			command: "check",
			want: []string{
				"that no pod it selects has under the protocol of that Service port.",
				"An init container counts for this only as a sidecar, with restartPolicy Always.",
				"a targetPort or backend port of an ExternalName Service, and a targetPort of a headless Service.",
				"A port that a selector looks for is not reported on a Pod, Job or CronJob that lists no ports.",
				"A finding about such an object that only repeats one about its controller is left out, " +
					"unless --exclude leaves out the controller. This holds for findings about objects, keys, " +
					"ports and images.",
				"The exit code is 0 without findings, 1 with findings, which include WARN lines, and 2 on an error.",
			},
			gone: []string{"is reported for the controller only"},
		},
		{
			command: "diff",
			want: []string{
				"check leaves out a finding that only repeats one about a controller. diff does not list it " +
					"either, but counts it as reported. So a reference that was left out of OLD this way is not " +
					"broken in NEW, and one that is left out of NEW is not fixed.",
				`When the missing object, key, port or listener has a "${...}", which is filled in later, ` +
					"check skips the reference. diff reads the name as it is written. It lists the reference as " +
					"broken only when OLD writes or makes that exact name, and never lists it as fixed.",
				"diff still lists it as broken when the change removed the object that it needs, or stopped " +
					"that object from being made.",
			},
			gone: []string{"Nor is a reference to such a name ever listed as fixed"},
		},
		{
			command: "why",
			want: []string{
				"An object that the input refers to but lacks can be named too.",
				`"why TARGET SOURCE" prints the shortest chain of links that leads from SOURCE to TARGET.`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			long := longHelp(t, tt.command)

			for _, want := range tt.want {
				assert.Contains(t, long, want)
			}
			for _, gone := range tt.gone {
				assert.NotContains(t, long, gone)
			}
		})
	}
}
