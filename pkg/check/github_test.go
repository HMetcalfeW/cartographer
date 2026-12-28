package check_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

const backupCommand = "shop/CronJob/backup -> shop/ConfigMap/backup-script (volume): not in input"

func TestReport_GitHub(t *testing.T) {
	tests := []struct {
		name   string
		source *parser.Source
		want   string
	}{
		{
			name:   "file",
			source: &parser.Source{File: "k8s/shop.yaml", Line: 61},
			want:   "::error file=k8s/shop.yaml,line=61,title=cartographer::" + backupCommand + "; at k8s/shop.yaml:61",
		},
		{
			// The message has the path as given, as the text format does.
			name:   "only the path of the mark is cleaned",
			source: &parser.Source{File: "./k8s//base/../shop.yaml", Line: 61},
			want: "::error file=k8s/shop.yaml,line=61,title=cartographer::" + backupCommand +
				"; at ./k8s//base/../shop.yaml:61",
		},
		{
			name:   "file and template",
			source: &parser.Source{File: "shop.yaml", Line: 3, Template: "shop/templates/backup.yaml"},
			want: "::error file=shop.yaml,line=3,title=cartographer::" + backupCommand +
				"; at shop.yaml:3 (shop/templates/backup.yaml)",
		},
		{
			name:   "stdin",
			source: &parser.Source{Line: 218},
			want:   "::error title=cartographer::" + backupCommand + "; at stdin:218",
		},
		{
			name:   "stdin and template",
			source: &parser.Source{Line: 218, Template: "a.yaml"},
			want:   "::error title=cartographer::" + backupCommand + "; at stdin:218 (a.yaml)",
		},
		{
			name:   "line not found",
			source: &parser.Source{File: "k8s/shop.yaml", Template: "a.yaml"},
			want:   "::error title=cartographer::" + backupCommand,
		},
		{name: "no source", want: "::error title=cartographer::" + backupCommand},
		{
			name:   "file that would end a property",
			source: &parser.Source{File: "a,line=1:b%2C.yaml", Line: 2},
			want: "::error file=a%2Cline=1%3Ab%252C.yaml,line=2,title=cartographer::" + backupCommand +
				"; at a,line=1:b%252C.yaml:2",
		},
		{
			// Only "%" is decoded in a message.
			name:   "template with what a property escapes",
			source: &parser.Source{Line: 2, Template: "a,b:c%0A.yaml"},
			want:   "::error title=cartographer::" + backupCommand + "; at stdin:2 (a,b:c%250A.yaml)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want+"\n"+backupSummary, backup(tt.source).GitHub())
		})
	}
}

// "link/.." is the parent of what link points at, so a mark that drops the two
// is on another file.
func TestReport_GitHub_DotDotAfterALink(t *testing.T) {
	root := t.TempDir()
	for _, file := range []string{"real/shop.yaml", "shop.yaml"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(file)), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(root, file), nil, 0o600))
	}
	require.NoError(t, os.Mkdir(filepath.Join(root, "real", "sub"), 0o700))
	if err := os.Symlink("real/sub", filepath.Join(root, "link")); err != nil {
		t.Skipf("no symlinks: %v", err)
	}

	tests := []struct{ name, file, mark string }{
		{name: "after a link", file: "link/../shop.yaml", mark: "link/../shop.yaml"},
		{name: "after a directory", file: "./real/sub/../shop.yaml", mark: "real/shop.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(root)

			out := backup(&parser.Source{File: tt.file, Line: 4}).GitHub()

			assert.True(t, strings.HasPrefix(out, "::error file="+tt.mark+",line=4,"), out)
		})
	}
}

func TestReport_GitHub_Levels(t *testing.T) {
	report := check.Report{
		Findings: []check.Finding{
			{From: "a", To: "b", Reason: "r"},
			missingKey("env", "Secret", "K"),
			portFinding("shop/Ingress/in", "ingressBackend", "8080"),
			unpinnedImage("c", "nginx:latest"),
			emptySelector("d", "app=x"),
		},
		Sources: map[string]parser.Source{"c": {File: "c.yaml", Line: 7}},
		Stale:   1,
	}

	assert.Equal(t, `::error title=cartographer::a -> b (r): not in input
::error title=cartographer::shop/Pod/api -> shop/Secret/cfg (env): key "K" not in input
::error title=cartographer::shop/Ingress/in -> shop/Service/web (ingressBackend): port 8080 not in input
::warning file=c.yaml,line=7,title=cartographer::c -> nginx:latest: image has no fixed tag or digest; at c.yaml:7
::warning title=cartographer::d -> app=x: selects no pods in the input
3 broken references; 1 unpinned image; 1 empty selector; 1 baseline entry no longer applies
`, report.GitHub())
}

// A log that has lost the marks says what the text format says of each place.
func TestReport_GitHub_SaysWhereAsTextDoes(t *testing.T) {
	const hostile = "a%0A::error ::b\r\n\x1b[2K\u202e.yaml"
	for _, source := range []parser.Source{
		{File: "./k8s/shop.yaml", Line: 61},
		{Line: 3, Template: "shop/templates/backup.yaml"},
		{File: hostile, Line: 4, Template: hostile},
	} {
		report := backup(&source)

		text := strings.Split(report.Text(), "\n")[1]
		command, _, _ := strings.Cut(report.GitHub(), "\n")

		at, found := strings.CutPrefix(text, "  ")
		require.True(t, found, text)
		assert.True(t, strings.HasSuffix(command, "; "+strings.ReplaceAll(at, "%", "%25")), command)
	}
}

func TestReport_GitHub_NothingFound(t *testing.T) {
	for name, report := range map[string]check.Report{
		"empty":      {},
		"skips only": {Skipped: backup(nil).Skipped, Sources: backup(&parser.Source{Line: 1}).Sources},
		"stale only": {Stale: 2},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, report.Text(), report.GitHub())
		})
	}
}

// No text of a manifest or a file name may start or end a command.
func TestReport_GitHub_Hostile(t *testing.T) {
	const (
		raw = "x\r\n::add-mask::y%0A\u2028"
		// shown is raw in a message, and marked in a property.
		shown  = `x\r\n::add-mask::y%250A\u2028`
		marked = `x\r\n%3A%3Aadd-mask%3A%3Ay%250A\u2028`
	)
	finding := check.Finding{From: "a" + raw, To: "b" + raw, Reason: "r" + raw, Key: "k" + raw}
	port := check.Finding{From: "a" + raw, To: "b", Reason: "r", Port: "p" + raw}
	report := check.Report{
		Findings: []check.Finding{finding, port},
		Sources:  map[string]parser.Source{finding.From: {File: "f" + raw, Line: 1, Template: "t" + raw}},
	}

	out := report.GitHub()

	const at = "; at f" + shown + ":1 (t" + shown + ")\n"
	assert.Equal(t, "::error file=f"+marked+",line=1,title=cartographer::a"+shown+" -> b"+shown+" (r"+shown+
		`): key "k`+shown+`" not in input`+at+
		"::error file=f"+marked+",line=1,title=cartographer::a"+shown+" -> b (r): port p"+shown+
		" not in input"+at+"2 broken references\n", out)
	assert.Len(t, strings.Split(strings.TrimSuffix(out, "\n"), "\n"), 3)
}
