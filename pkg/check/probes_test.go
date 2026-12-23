package check_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
)

// container is a container with an image, which declares the port "http".
func container(name, more string) string {
	return "{name: " + name + ", image: " + name + ":1, ports: [{name: http, containerPort: 8080}]" + more + "}"
}

// deploymentWith is the Deployment shop/in with the containers.
func deploymentWith(containers ...string) string {
	return inShop("apps/v1", "Deployment", "{template: {spec: {containers: ["+strings.Join(containers, ", ")+"]}}}")
}

func probeFinding(from, field, port string) check.Finding {
	return check.Finding{From: from, To: from, Reason: field, Port: port}
}

func TestRun_ProbePorts(t *testing.T) {
	tests := []struct {
		name, field, probe string
	}{
		{"liveness by HTTP", "livenessProbe", "livenessProbe: {httpGet: {port: htp}}"},
		{"readiness by TCP", "readinessProbe", "readinessProbe: {tcpSocket: {port: htp}}"},
		{"startup", "startupProbe", "startupProbe: {httpGet: {port: htp}}"},
		{"Lifecycle postStart", "postStart", "lifecycle: {postStart: {httpGet: {port: htp}}}"},
		{"Lifecycle preStop by name", "preStop", "lifecycle: {preStop: {httpGet: {port: htp}}}"},
		{"Lifecycle preStop by TCP", "preStop", "lifecycle: {preStop: {tcpSocket: {port: htp}}}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wrong := check.Run(build(t, deploymentWith(container("app", ", "+tt.probe))), check.Options{})
			right := check.Run(build(t, deploymentWith(container("app", ", "+strings.Replace(tt.probe, "htp", "http", 1)))),
				check.Options{})

			assertOutcome(t, wrong, probeFinding("shop/Deployment/in", tt.field, "htp"), "")
			assertNothing(t, right)
		})
	}
}

func TestRun_ProbePortsOfEveryKindWithAPodSpec(t *testing.T) {
	spec := "{containers: [" + container("app", ", livenessProbe: {httpGet: {port: htp}}") + "]}"
	template := "{template: {spec: " + spec + "}}"

	tests := []struct {
		apiVersion, kind, spec, from string
	}{
		{"v1", "Pod", spec, "shop/Pod/in"},
		{"apps/v1", "Deployment", template, "shop/Deployment/in"},
		{"apps/v1", "StatefulSet", template, "shop/StatefulSet/in"},
		{"apps/v1", "DaemonSet", template, "shop/DaemonSet/in"},
		{"apps/v1", "ReplicaSet", template, "shop/ReplicaSet/in"},
		{"batch/v1", "Job", template, "shop/Job/in"},
		{"batch/v1", "CronJob", "{jobTemplate: {spec: " + template + "}}", "shop/CronJob/in"},
		{"argoproj.io/v1alpha1", "Rollout", template, "shop/Rollout.argoproj.io/in"},
	}
	for _, tt := range tests {
		t.Run(tt.kind, func(t *testing.T) {
			report := check.Run(build(t, inShop(tt.apiVersion, tt.kind, tt.spec)), check.Options{})

			assertOutcome(t, report, probeFinding(tt.from, "livenessProbe", "htp"), "")
		})
	}
}

func TestRun_ProbePortOfAnotherContainer(t *testing.T) {
	report := check.Run(build(t, deploymentWith(
		"{name: app, image: app:1, livenessProbe: {httpGet: {port: http}}}",
		container("proxy", ""),
	)), check.Options{})

	assertOutcome(t, report, probeFinding("shop/Deployment/in", "livenessProbe", "http"), "")
}

func TestRun_ProbePortOfAnInitContainer(t *testing.T) {
	sidecar := func(port string) string {
		return inShop("apps/v1", "Deployment", "{template: {spec: {containers: ["+container("app", "")+"], initContainers: ["+
			container("logs", ", restartPolicy: Always, readinessProbe: {httpGet: {port: "+port+"}}")+"]}}}")
	}

	assertOutcome(t, check.Run(build(t, sidecar("metrics")), check.Options{}),
		probeFinding("shop/Deployment/in", "readinessProbe", "metrics"), "")
	assertNothing(t, check.Run(build(t, sidecar("http")), check.Options{}))
}

// The operator of a custom kind may add the port where none is written, as the
// one of a Kubeflow Notebook does.
func TestRun_ProbePortOfACustomWorkload(t *testing.T) {
	const probe = "readinessProbe: {httpGet: {port: notebook-port}}"
	notebook := func(list, more string) string {
		return inShop("kubeflow.org/v1", "Notebook",
			"{template: {spec: {"+list+": [{name: nb, image: nb:1, "+more+probe+"}]}}}")
	}

	for _, list := range []string{"containers", "initContainers"} {
		assertNothing(t, check.Run(build(t, notebook(list, "")), check.Options{}))
		assertNothing(t, check.Run(build(t, notebook(list, "ports: [], ")), check.Options{}))
	}
	assertOutcome(t, check.Run(build(t, notebook("containers", "ports: [{containerPort: 80}], ")), check.Options{}),
		probeFinding("shop/Notebook.kubeflow.org/in", "readinessProbe", "notebook-port"), "")
	assertOutcome(t, check.Run(build(t, deploymentWith("{name: nb, image: nb:1, "+probe+"}")), check.Options{}),
		probeFinding("shop/Deployment/in", "readinessProbe", "notebook-port"), "")
}

// A patch is read with the ports of the object that it patches.
func TestRun_ProbePortInAPatch(t *testing.T) {
	patch := deploymentWith("{name: app, livenessProbe: {httpGet: {port: http}}}")

	assertNothing(t, check.Run(build(t, patch), check.Options{}))
	assertNothing(t, check.Run(build(t, deploymentWith(container("app", "")), patch), check.Options{}))
	assertNothing(t, check.Run(build(t, patch, deploymentWith(container("app", ""))), check.Options{}))
}

// A patch may add the probe, and the base the image without the port.
func TestRun_ProbePortInAPatchThatTheBaseLacks(t *testing.T) {
	base := deploymentWith("{name: app, image: app:1}")
	patch := deploymentWith("{name: app, livenessProbe: {httpGet: {port: http}}}")

	report := check.Run(build(t, base, patch), check.Options{})

	assertOutcome(t, report, probeFinding("shop/Deployment/in", "livenessProbe", "http"), "")
}

func TestRun_ProbePortsNotReported(t *testing.T) {
	probe := func(handler string) string {
		return deploymentWith(container("app", ", livenessProbe: "+handler))
	}
	withPorts := func(ports string) string {
		return deploymentWith("{name: app, image: app:1, ports: " + ports + ", livenessProbe: {httpGet: {port: htp}}}")
	}

	for name, manifest := range map[string]string{
		"number":                          probe("{httpGet: {port: 9999}}"),
		"digits in quotes":                probe(`{httpGet: {port: "8080"}}`),
		"name on the container":           probe("{httpGet: {port: http}}"),
		"grpc":                            probe("{grpc: {port: 9999}}"),
		"grpc by a name":                  probe("{grpc: {port: metrics}}"),
		"exec":                            deploymentWith(container("app", ", lifecycle: {preStop: {exec: {command: [a]}}}")),
		"sleep":                           deploymentWith(container("app", ", lifecycle: {preStop: {sleep: {seconds: 5}}}")),
		"empty port":                      probe(`{httpGet: {port: ""}}`),
		"no port":                         probe("{httpGet: {path: /}}"),
		"filled in later":                 probe(`{httpGet: {port: "${PORT_NAME}"}}`),
		"a declared name filled in later": withPorts(`[{name: "${PORT_NAME}", containerPort: 80}]`),
		"ports is a mapping":              withPorts("{name: http}"),
		"a port entry is a value":         withPorts("[80]"),
		"a port name is a number":         withPorts("[{name: 7}]"),
		"a container without an image":    deploymentWith("{name: app, livenessProbe: {httpGet: {port: htp}}}"),
		"a template without containers":   inShop("example.com/v1", "Widget", "{template: {spec: {livenessProbe: {}}}}"),
	} {
		t.Run(name, func(t *testing.T) {
			assertNothing(t, check.Run(build(t, manifest), check.Options{}))
		})
	}
}

func TestRun_ProbePortsAreSortedAndListedOnce(t *testing.T) {
	const probes = ", readinessProbe: {httpGet: {port: web}}, livenessProbe: {httpGet: {port: web}}"

	report := check.Run(build(t, deploymentWith(container("a", probes), container("b", probes))), check.Options{})

	assertFindings(t, report,
		probeFinding("shop/Deployment/in", "livenessProbe", "web"),
		probeFinding("shop/Deployment/in", "readinessProbe", "web"))
}

func TestRun_ProbePortEscapes(t *testing.T) {
	wrong := deploymentWith(container("app", ", livenessProbe: {httpGet: {port: htp}}"))
	annotated := strings.Replace(wrong, "namespace: shop}",
		`namespace: shop, annotations: {cartographer/ignore-missing: "Deployment/in: known"}}`, 1)
	f := probeFinding("shop/Deployment/in", "livenessProbe", "htp")

	tests := []struct {
		name, manifest string
		opts           check.Options
		why            string
	}{
		{"excluded", wrong, check.Options{Excluded: only("shop/Deployment/in")}, "excluded"},
		{"annotated", annotated, check.Options{}, "annotated"},
		{"baselined", wrong, check.Options{Baseline: []check.Finding{f}}, "baselined"},
		// --assume-exists is about objects, and the workload is there.
		{"assumed to exist", wrong, check.Options{AssumeExists: patterns(t, "Deployment/*")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertOutcome(t, check.Run(build(t, tt.manifest), tt.opts), f, tt.why)
		})
	}
}

func TestReport_ProbePort(t *testing.T) {
	report := check.Run(build(t,
		deploymentWith(container("app", ", livenessProbe: {httpGet: {port: htp}}")),
	), check.Options{})

	assert.Equal(t, `ERROR shop/Deployment/in (livenessProbe): port "htp" not in its container`+
		"\n1 broken reference\n", report.Text())
	assert.Equal(t, `::error title=cartographer::shop/Deployment/in (livenessProbe): port "htp" not in its container`+
		"\n1 broken reference\n", report.GitHub())
	assert.JSONEq(t, `{"schemaVersion": 1, "skipped": [], "findings": [
		{"from": "shop/Deployment/in", "to": "shop/Deployment/in", "reason": "livenessProbe", "port": "htp"}
	]}`, report.JSON())
	baseline, err := check.ReadBaseline(strings.NewReader(report.JSON()))
	require.NoError(t, err)
	assert.Equal(t, report.Findings, baseline)
}

func TestReport_ProbePortHostile(t *testing.T) {
	report := check.Run(build(t,
		deploymentWith(container("app", `, livenessProbe: {httpGet: {port: "a\r\n::error::x\u001b[2K"}}`)),
	), check.Options{})

	assert.Equal(t, `ERROR shop/Deployment/in (livenessProbe): port "a\r\n::error::x\x1b[2K" not in its container`+
		"\n1 broken reference\n", report.Text())
	assert.Equal(t, 2, strings.Count(report.GitHub(), "\n"))
}
