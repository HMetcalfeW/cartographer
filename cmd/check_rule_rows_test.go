package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	rowDeployment = "shop/Deployment/web -> "
	rowStorage    = "shop/PersistentVolumeClaim/data -> StorageClass/manual (storageClass)"
)

var (
	// ruleRowsFindings are in the order of the report.
	ruleRowsFindings = []string{
		rowDeployment + "shop/ResourceClaimTemplate/one-gpu (resourceClaimTemplate)",
		rowDeployment + "shop/Secret/azure-key (volume)",
		rowDeployment + "shop/Secret/rbd-key (volume)",
		rowDeployment + "shop/ServiceAccount/old-account (serviceAccount)",
		"shop/HTTPRoute/web -> shop/Service/shadow (backendRef)",
		"shop/PersistentVolumeClaim/data -> VolumeAttributesClass/gold (volumeAttributesClass)",
	}
)

func TestCheckCommand_RuleRows(t *testing.T) {
	// The classes and the namespace are in the input, so that nothing is skipped
	// as external.
	input := ruleRowsYAML + "---\napiVersion: storage.k8s.io/v1\nkind: VolumeAttributesClass\nmetadata: {name: silver}\n"
	present := input + `---
apiVersion: v1
kind: ServiceAccount
metadata: {name: old-account, namespace: shop}
---
apiVersion: resource.k8s.io/v1
kind: ResourceClaimTemplate
metadata: {name: one-gpu, namespace: shop}
---
apiVersion: v1
kind: Secret
metadata: {name: azure-key, namespace: shop}
---
apiVersion: v1
kind: Secret
metadata: {name: rbd-key, namespace: shop}
---
apiVersion: storage.k8s.io/v1
kind: VolumeAttributesClass
metadata: {name: gold}
---
apiVersion: v1
kind: Service
metadata: {name: shadow, namespace: shop}
spec: {ports: [{port: 80}]}
`

	t.Run("text", func(t *testing.T) {
		code, stdout, stderr := run(t, input, "check")

		assert.Equal(t, exitFound, code, stderr)
		for _, line := range ruleRowsFindings {
			assert.Contains(t, stdout, "ERROR "+line+": not in input\n")
		}
		assert.Contains(t, stdout, "\n6 broken references\n")
	})

	t.Run("json", func(t *testing.T) {
		code, stdout, stderr := run(t, input, "check", "-o", "json")

		assert.Equal(t, exitFound, code, stderr)
		assertJSONReport(t, []byte(stdout), wantReport{found: ruleRowsFindings})
	})

	t.Run("github", func(t *testing.T) {
		code, stdout, stderr := run(t, input, "check", "-o", "github")

		assert.Equal(t, exitFound, code, stderr)
		assert.Equal(t, len(ruleRowsFindings), strings.Count(stdout, "::error "))
		for _, line := range ruleRowsFindings {
			assert.Contains(t, stdout, line)
		}
	})

	t.Run("every target declared", func(t *testing.T) {
		code, stdout, stderr := run(t, present, "check")

		assert.Equal(t, exitOK, code, stderr)
		assert.Empty(t, stdout)
	})
}

func TestCheckCommand_RuleRows_StorageClass(t *testing.T) {
	const (
		claim = `
apiVersion: v1
kind: PersistentVolumeClaim
metadata: {name: data, namespace: shop}
spec: {storageClassName: manual}
---
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata: {name: standard}
`
		volume = `---
apiVersion: v1
kind: PersistentVolume
metadata: {name: disk}
spec: {storageClassName: manual}
`
		ofVolume = "PersistentVolume/disk -> StorageClass/manual (storageClass)"
	)
	optional := wantReport{
		skipped: []string{ofVolume + " optional", rowStorage + " optional"},
		summary: "0 broken references; 2 skipped (2 optional)",
	}
	tests := []struct {
		name, stdin string
		want        wantReport
	}{
		{"a volume of the class", claim + volume, optional},
		{"a bound claim", strings.Replace(claim, "manual}", "manual, volumeName: disk}", 1) + volume, optional},
		{"nothing explains the class", claim,
			wantReport{found: []string{rowStorage}, summary: "1 broken reference", line: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertCheck(t, tt.stdin, tt.want)
		})
	}

	t.Run("github", func(t *testing.T) {
		code, stdout, stderr := run(t, claim+volume, "check", "-o", "github")

		assert.Equal(t, exitOK, code, stderr)
		assert.NotContains(t, stdout, "::error")
		assert.Contains(t, stdout, "2 skipped (2 optional)")
	})
}
