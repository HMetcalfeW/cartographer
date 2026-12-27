package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	sealedMissing = "default/Pod/api -> default/Secret/db (envFrom)"
	claimMissing  = "default/Pod/backup -> default/PersistentVolumeClaim/data-pg-0 (volume)"
	acmeMissing   = "default/Ingress/shop -> default/Secret/shop-tls (tlsSecret)"
)

// assertCheckEveryFormat is assertCheck with the github format too, which names
// a finding in an "::error" line and a skip in its summary only.
func assertCheckEveryFormat(t *testing.T, stdin string, want wantReport, args ...string) {
	t.Helper()
	assertCheck(t, stdin, want, args...)
	t.Run(formatGitHub, func(t *testing.T) {
		code, stdout, stderr := run(t, stdin, append([]string{"check", "-o", formatGitHub}, args...)...)

		assert.Equal(t, want.code(), code, stderr)
		assert.Equal(t, len(want.found), strings.Count(stdout, "::error"), stdout)
		assert.Contains(t, stdout, want.summary)
	})
}

func createdSkip(missing string) wantReport {
	return wantReport{skipped: []string{missing + " created"}, summary: "0 broken references; 1 skipped (1 created)"}
}

func brokenAt(missing string, line int) wantReport {
	return wantReport{found: []string{missing}, summary: "1 broken reference", line: line}
}

func TestCheckCommand_CreatedMore(t *testing.T) {
	sealed := sealedSecretYAML + "---" + sealedSecretReader
	claim := claimTemplateSet + "---" + claimTemplateReader
	claimNamed := func(name string) (string, string) {
		return strings.Replace(claim, "data-pg-0", `"`+name+`"`, 1),
			strings.Replace(claimMissing, "data-pg-0", name, 1)
	}

	tests := []struct {
		name  string
		stdin string
		args  []string
		want  wantReport
	}{
		{name: "a SealedSecret makes it", stdin: sealed, want: createdSkip(sealedMissing)},
		{
			name: "the SealedSecret excluded", stdin: sealed, args: []string{"--exclude", "SealedSecret"},
			want: createdSkip(sealedMissing),
		},
		{
			name:  "a SealedSecret of another group",
			stdin: strings.Replace(sealed, "bitnami.com/v1alpha1", "example.com/v1", 1),
			want:  brokenAt(sealedMissing, 7),
		},
		{name: "a claim template makes it", stdin: claim, want: createdSkip(claimMissing)},
		{
			name: "the StatefulSet excluded", stdin: claim, args: []string{"--exclude", "StatefulSet"},
			want: createdSkip(claimMissing),
		},
		{
			name:  "no claim template",
			stdin: strings.Replace(claim, "volumeClaimTemplates: [{metadata: {name: data}}]", "replicas: 1", 1),
			want:  brokenAt(claimMissing, 9),
		},
		{
			name:  "a StatefulSet in another namespace",
			stdin: strings.Replace(claim, "{name: pg}", "{name: pg, namespace: other}", 1),
			want:  brokenAt(claimMissing, 9),
		},
		{
			name: "a claim template outside the default namespace",
			stdin: strings.NewReplacer("{name: pg}", "{name: pg, namespace: shop}",
				"{name: backup}", "{name: backup, namespace: shop}").Replace(claim),
			want: createdSkip(strings.ReplaceAll(claimMissing, "default/", "shop/")),
		},
		{name: "tls-acme makes it", stdin: acmeIngress, want: createdSkip(acmeMissing)},
		{
			name:  "tls-acme that ParseBool reads as true",
			stdin: strings.Replace(acmeIngress, `"true"`, `"True"`, 1),
			want:  createdSkip(acmeMissing),
		},
		{
			name:  "tls-acme that ParseBool rejects",
			stdin: strings.Replace(acmeIngress, `"true"`, `"yes"`, 1),
			want:  brokenAt(acmeMissing, 2),
		},
		{
			name:  "tls-acme false",
			stdin: strings.Replace(acmeIngress, `"true"`, `"false"`, 1),
			want:  brokenAt(acmeMissing, 2),
		},
	}
	for _, name := range []string{"data-pg-x", "data-pg-"} {
		stdin, missing := claimNamed(name)
		tests = append(tests, struct {
			name  string
			stdin string
			args  []string
			want  wantReport
		}{name: "claim " + name, stdin: stdin, want: brokenAt(missing, 9)})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCheckEveryFormat(t, tt.stdin, tt.want, tt.args...)
		})
	}
}

// A cluster was read, so a claim that it does not hold is missing.
func TestCheckCommand_CreatedMore_ClaimTemplateInACluster(t *testing.T) {
	const (
		set = `{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"pg","namespace":"default"},` +
			`"spec":{"volumeClaimTemplates":[{"metadata":{"name":"data"}}]}}`
		pod = `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"backup","namespace":"default"},` +
			`"spec":{"volumes":[{"name":"v","persistentVolumeClaim":{"claimName":"data-pg-0"}}]}}`
	)
	want := wantReport{found: []string{claimMissing}, summary: "1 broken reference"}

	isolate(t)
	serveLists(t, map[string]string{"statefulsets": set, "pods": pod})

	code, stdout, stderr := call("", "check", "--cluster", "-n", "default")

	assert.Equal(t, exitFound, code, stderr)
	assert.Equal(t, want.text(), stdout)
}
