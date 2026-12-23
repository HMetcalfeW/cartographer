package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// whereShop lacks the Secret that its Deployment reads, and has an optional
	// reference, which is skipped.
	whereShop = `# The shop.
---
# Source: shop/templates/deployment.yaml
apiVersion: apps/v1
kind: Deployment
metadata: {name: api, namespace: shop}
spec:
  template:
    spec:
      containers:
        - name: api
          image: api:1
          envFrom:
            - secretRef: {name: api-creds}
            - configMapRef: {name: flags, optional: true}
`
	// whereWeb is a second file with a finding of its own.
	whereWeb = `apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: web, namespace: shop}
spec:
  defaultBackend: {service: {name: web, port: {number: 80}}}
---
apiVersion: v1
kind: Service
metadata: {name: other, namespace: shop}
`
	whereCreds    = "shop/Deployment/api -> shop/Secret/api-creds (envFrom): not in input"
	whereService  = "shop/Ingress/web -> shop/Service/web (ingressBackend): not in input"
	whereTemplate = "shop/templates/deployment.yaml"
	whereSummary  = "1 broken reference; 1 skipped (1 optional)\n"
	twoSummary    = "2 broken references; 1 skipped (1 optional)\n"
)

// whereCases are the ways to give input, each in a folder that holds
// k8s/shop.yaml and web.yaml. at is what the text and the GitHub message say of
// the Deployment, mark what the GitHub command says of the file, and file what
// JSON says.
var whereCases = []struct {
	name  string
	stdin string
	args  []string
	file  string
	at    string
	mark  string
	// web says that web.yaml is read too.
	web bool
}{
	{name: "a file", args: []string{"k8s/shop.yaml"}, file: "k8s/shop.yaml",
		at: "k8s/shop.yaml:4", mark: "file=k8s/shop.yaml,line=4,"},
	{name: "a file as ./", args: []string{"./k8s/shop.yaml"}, file: "./k8s/shop.yaml",
		at: "./k8s/shop.yaml:4", mark: "file=k8s/shop.yaml,line=4,"},
	{name: "a folder", args: []string{"k8s"}, file: "k8s/shop.yaml",
		at: "k8s/shop.yaml:4", mark: "file=k8s/shop.yaml,line=4,"},
	{name: "stdin", stdin: whereShop, args: []string{"-"}, at: "stdin:4"},
	{name: "two paths", args: []string{"k8s", "web.yaml"}, file: "k8s/shop.yaml",
		at: "k8s/shop.yaml:4", mark: "file=k8s/shop.yaml,line=4,", web: true},
}

// chdirWhere moves to a folder that holds the files of whereCases.
func chdirWhere(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	require.NoError(t, os.Mkdir("k8s", 0o700))
	writeFile(t, filepath.Join("k8s", "shop.yaml"), whereShop)
	writeFile(t, "web.yaml", whereWeb)
}

func TestCheckCommand_Where_Text(t *testing.T) {
	for _, tt := range whereCases {
		t.Run(tt.name, func(t *testing.T) {
			chdirWhere(t)
			want := "ERROR " + whereCreds + "\n  at " + tt.at + " (" + whereTemplate + ")\n"
			summary := whereSummary
			if tt.web {
				want += "ERROR " + whereService + "\n  at web.yaml:1\n"
				summary = twoSummary
			}

			code, stdout, stderr := run(t, tt.stdin, append([]string{"check"}, tt.args...)...)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, want+summary, stdout)
			assert.Empty(t, stderr)
		})
	}
}

func TestCheckCommand_Where_JSON(t *testing.T) {
	for _, tt := range whereCases {
		t.Run(tt.name, func(t *testing.T) {
			chdirWhere(t)
			at := `"line": 4, "template": "` + whereTemplate + `"`
			if tt.file != "" {
				at += `, "file": "` + tt.file + `"`
			}
			found := `{"from": "shop/Deployment/api", "to": "shop/Secret/api-creds", "reason": "envFrom", ` + at + `}`
			if tt.web {
				found += `, {"from": "shop/Ingress/web", "to": "shop/Service/web", "reason": "ingressBackend",
					"file": "web.yaml", "line": 1}`
			}

			code, stdout, stderr := run(t, tt.stdin, append([]string{"check", "-o", "json"}, tt.args...)...)

			assert.Equal(t, exitFound, code, stderr)
			assert.JSONEq(t, `{"schemaVersion": 1, "findings": [`+found+`], "skipped": [
				{"from": "shop/Deployment/api", "to": "shop/ConfigMap/flags", "reason": "envFrom", "why": "optional", `+
				at+`}]}`, stdout)
		})
	}
}

func TestCheckCommand_Where_GitHub(t *testing.T) {
	for _, tt := range whereCases {
		t.Run(tt.name, func(t *testing.T) {
			chdirWhere(t)
			want := "::error " + tt.mark + "title=cartographer::" + whereCreds +
				"; at " + tt.at + " (" + whereTemplate + ")\n"
			summary := whereSummary
			if tt.web {
				want += "::error file=web.yaml,line=1,title=cartographer::" + whereService + "; at web.yaml:1\n"
				summary = twoSummary
			}

			code, stdout, stderr := run(t, tt.stdin, append([]string{"check", "-o", "github"}, tt.args...)...)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, want+summary, stdout)
			assert.Empty(t, stderr)
		})
	}
}

func TestCheckCommand_Where_GitHubOut(t *testing.T) {
	chdirWhere(t)

	code, stdout, stderr := run(t, "", "check", "k8s", "-o", "github", "--out", "marks")

	assert.Equal(t, exitFound, code, stderr)
	assert.Empty(t, stdout)
	data, err := os.ReadFile("marks")
	require.NoError(t, err)
	assert.Equal(t, "::error file=k8s/shop.yaml,line=4,title=cartographer::"+whereCreds+
		"; at k8s/shop.yaml:4 ("+whereTemplate+")\n"+whereSummary, string(data))
}

// The objects of the graph must be those that the parser gave a source to,
// however the input is narrowed or wrapped.
func TestCheckCommand_Where_KeptSources(t *testing.T) {
	const list = `
---
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: Pod
    metadata: {name: once}
    spec: {containers: [{name: c, image: "i:1", envFrom: [{secretRef: {name: gone}}]}]}
`
	const found = "ERROR shop/Pod/once -> shop/Secret/gone (envFrom): not in input\n"
	chdirWhere(t)
	writeFile(t, "list.yaml", list)

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "a List with a namespace", args: []string{"list.yaml", "-n", "shop"},
			want: found + "  at list.yaml:3\n1 broken reference\n"},
		{name: "with exclusions and several paths",
			args: []string{"web.yaml", "list.yaml", "-n", "shop", "--exclude", "Service/other"},
			want: "ERROR " + whereService + "\n  at web.yaml:1\n" + found + "  at list.yaml:3\n2 broken references\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := run(t, "", append([]string{"check"}, tt.args...)...)

			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, tt.want, stdout)
		})
	}
}

// A file whose lines end in a bare CR has no lines to count, and then no output
// says where.
func TestCheckCommand_Where_NoLine(t *testing.T) {
	input := strings.ReplaceAll(strings.TrimPrefix(whereShop, "# The shop.\n---\n"), "\n", "\r")
	file := writeTestInput(t, input)
	tests := []struct {
		format string
		want   string
	}{
		{format: formatText, want: "ERROR " + whereCreds + "\n" + whereSummary},
		{format: formatGitHub, want: "::error title=cartographer::" + whereCreds + "\n" + whereSummary},
		{format: formatJSON},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			code, stdout, stderr := run(t, "", "check", file, "-o", tt.format)

			assert.Equal(t, exitFound, code, stderr)
			if tt.format != formatJSON {
				assert.Equal(t, tt.want, stdout)
				return
			}
			for _, field := range []string{`"file"`, `"line"`, `"template"`} {
				assert.NotContains(t, stdout, field)
			}
		})
	}
}

// What a cluster holds is in no file.
func TestCheckCommand_Where_Cluster(t *testing.T) {
	for _, format := range reportFormats {
		t.Run(format, func(t *testing.T) {
			isolate(t)
			serveLists(t, clusterLists())

			code, stdout, stderr := call("", "check", "--cluster", "-o", format)

			assert.Equal(t, exitFound, code, stderr)
			assert.Contains(t, stdout, "default/Secret/creds")
			for _, location := range []string{"  at ", `"file"`, `"line"`, `"template"`, "file=", "line=", "; at "} {
				assert.NotContains(t, stdout, location)
			}
			if format == formatGitHub {
				assert.Contains(t, stdout, "::error title=cartographer::default/Deployment/web -> ")
			}
		})
	}
}

// A file name is the user's own text, and ends the message of its mark.
func TestCheckCommand_Where_GitHubHostile(t *testing.T) {
	const name = "a%0A::b,c\n::error d.yaml"
	t.Chdir(t.TempDir())
	writeFile(t, name, strings.Replace(whereShop, whereTemplate, "t%::set-output name=x::y\u202e", 1))

	code, stdout, stderr := run(t, "", "check", name, "-o", "github")

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, `::error file=a%250A%3A%3Ab%2Cc\n%3A%3Aerror d.yaml,line=4,title=cartographer::`+whereCreds+
		`; at a%250A::b,c\n::error d.yaml:4 (t%25::set-output name=x::y\u202e)`+"\n"+whereSummary, stdout)
}

// A baseline that says where a finding was matches it after a move.
func TestCheckCommand_Where_BaselineOfMovedObject(t *testing.T) {
	chdirWhere(t)
	code, _, stderr := run(t, "", "check", "k8s/shop.yaml", "-o", "json", "--out", "baseline.json")
	require.Equal(t, exitFound, code, stderr)
	data, err := os.ReadFile("baseline.json")
	require.NoError(t, err)
	for _, field := range []string{`"file": "k8s/shop.yaml"`, `"line": 4`, `"template": "` + whereTemplate + `"`} {
		require.Contains(t, string(data), field)
	}
	writeFile(t, "moved.yaml", "# One more line.\n"+strings.Replace(whereShop, whereTemplate, "moved.yaml", 1))

	code, stdout, stderr := run(t, "", "check", "moved.yaml", "--baseline", "baseline.json")

	assert.Equal(t, exitOK, code, stderr)
	assert.Equal(t, "0 broken references; 2 skipped (1 optional, 1 baselined)\n", stdout)
}

func TestCheckCommand_Where_UnknownFormat(t *testing.T) {
	code, stdout, stderr := run(t, whereShop, "check", "-o", "sarif")

	assert.Equal(t, exitError, code)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, `unknown output format "sarif": use text, json or github`)
}

func TestCheckCommand_Where_Help(t *testing.T) {
	code, stdout, stderr := run(t, "", "check", "--help")

	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, stdout, "Each finding names the file and line")
	assert.Contains(t, stdout, "With -o github, each finding is a GitHub workflow command")
	assert.Contains(t, stdout, "cartographer check ./manifests -o github")
	assert.Contains(t, stdout, "Report format: text, json or github")
}
