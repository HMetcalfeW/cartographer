package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const generateNameYAML = `
apiVersion: batch/v1
kind: Job
metadata:
  generateName: mig-
spec:
  template:
    spec:
      containers:
        - name: migrate
          image: busybox
          envFrom:
            - secretRef:
                name: migcreds
`

func TestAnalyzeCommand_GenerateName(t *testing.T) {
	absent := []string{"mig-*(2)"}

	assertEveryFormat(t, generateNameYAML,
		resources{present: []string{"default/Job/mig-*", "default/Secret/migcreds"}, absent: absent},
		resources{present: []string{"Job/mig-*", "Secret/migcreds"}, absent: absent})
}

func TestAnalyzeCommand_GenerateName_PNG(t *testing.T) {
	data := analyze(t, generateNameYAML, "png", false)
	empty := analyze(t, loneConfigMapYAML, "png", false)

	assert.NotEqual(t, empty, data, "the generated object and its edge are drawn")
}
