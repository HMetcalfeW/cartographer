package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	copiesConfig = `apiVersion: apps.openshift.io/v1
kind: DeploymentConfig
metadata: {name: web, namespace: shop}
spec: {template: {spec: {containers: [{name: c, image: app:1, envFrom: [{configMapRef: {name: gone}}]}]}}}
`
	copiesRevisionOwner = "ownerReferences: [{apiVersion: apps.openshift.io/v1, kind: DeploymentConfig, name: web, uid: u}]"
	copiesRevision      = `---
apiVersion: v1
kind: ReplicationController
metadata: {name: web-1, namespace: shop, ` + copiesRevisionOwner + `}
spec: {template: {spec: {containers: [{name: c, image: app:1, envFrom: [{configMapRef: {name: gone}}]}]}}}
`
	copiedConfig       = "shop/DeploymentConfig.apps.openshift.io/web -> shop/ConfigMap/gone (envFrom)"
	copiedLegacyConfig = "shop/DeploymentConfig/web -> shop/ConfigMap/gone (envFrom)"
	copiedRevision     = "shop/ReplicationController/web-1 -> shop/ConfigMap/gone (envFrom)"
)

// legacyConfig writes a DeploymentConfig of manifest in the core group.
var legacyConfig = strings.NewReplacer("apiVersion: apps.openshift.io/v1\nkind:", "apiVersion: v1\nkind:")

func TestCheckCommand_CopiedReferences(t *testing.T) {
	orphan := strings.Replace(copiesRevision, ", "+copiesRevisionOwner, "", 1)
	more := strings.Replace(copiesRevision, "{name: gone}}", "{name: gone}}, {configMapRef: {name: other}}", 1)
	const ownOnly = "shop/ReplicationController/web-1 -> shop/ConfigMap/other (envFrom)"

	type finding struct {
		id   string
		line string
	}
	for _, tt := range []struct {
		name, input string
		findings    []finding
	}{
		{"a DeploymentConfig and its ReplicationController", copiesConfig + copiesRevision,
			[]finding{{copiedConfig, "1"}}},
		{"a DeploymentConfig of the core group", legacyConfig.Replace(copiesConfig) + copiesRevision,
			[]finding{{copiedLegacyConfig, "1"}}},
		{"nothing owns the ReplicationController", copiesConfig + orphan,
			[]finding{{copiedConfig, "1"}, {copiedRevision, "6"}}},
		{"the owner is not in the input", strings.TrimPrefix(copiesRevision, "---\n"),
			[]finding{{copiedRevision, "1"}}},
		{"a reference of the ReplicationController alone", copiesConfig + more,
			[]finding{{copiedConfig, "1"}, {ownOnly, "6"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var text, github strings.Builder
			var ids []string
			for _, f := range tt.findings {
				ids = append(ids, f.id)
				text.WriteString("ERROR " + f.id + ": not in input\n  at stdin:" + f.line + "\n")
				github.WriteString("::error title=cartographer::" + f.id + ": not in input; at stdin:" + f.line + "\n")
			}
			summary := "1 broken reference\n"
			if len(ids) > 1 {
				summary = "2 broken references\n"
			}

			code, stdout, stderr := run(t, tt.input, "check")
			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, text.String()+summary, stdout)

			code, stdout, stderr = run(t, tt.input, "check", "-o", "json")
			assert.Equal(t, exitFound, code, stderr)
			assertJSONReport(t, []byte(stdout), wantReport{found: ids})

			code, stdout, stderr = run(t, tt.input, "check", "-o", "github")
			assert.Equal(t, exitFound, code, stderr)
			assert.Equal(t, github.String()+summary, stdout)
		})
	}
}

func TestCheckCommand_ImagesLegacyDeploymentConfig(t *testing.T) {
	const (
		warn = "shop/DeploymentConfig/web -> app: image has no fixed tag or digest"
		id   = "shop/DeploymentConfig/web -> app (unpinnedImage)"
	)
	input := legacyConfig.Replace(imagesConfig + imagesRevision)

	assertImages(t, input,
		"WARN "+warn+"\n  at stdin:2\n0 broken references; 1 unpinned image\n",
		wantReport{found: []string{id}})

	assertImagesGitHub(t, input,
		"::warning title=cartographer::"+warn+"; at stdin:2\n0 broken references; 1 unpinned image\n")
}
