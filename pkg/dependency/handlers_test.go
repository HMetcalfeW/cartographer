package dependency_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

// What the handlers link when a part of the object is there, and when it is not.
// A row without want must link nothing.
func TestHandlers(t *testing.T) {
	ingress := func(name, spec string) string {
		return object("networking.k8s.io/v1", "Ingress", name, "", "spec: "+spec)
	}
	autoscaler := func(name, spec string) string {
		return object("autoscaling/v2", "HorizontalPodAutoscaler", name, "", "spec: "+spec)
	}
	binding := func(name string, fields ...string) string {
		return object("rbac.authorization.k8s.io/v1", "RoleBinding", name, "", fields...)
	}
	const (
		roleRef  = "roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: app-role}"
		subjects = "subjects: [{kind: ServiceAccount, name: some-sa}]"
	)

	tests := []struct {
		name, manifest string
		want           []string
	}{
		{
			name: "Ingress backends and TLS secret",
			manifest: ingress("my-ing", `{
  rules: [{http: {paths: [
    {path: /api, backend: {service: {name: api-svc, port: {number: 8080}}}},
    {path: /web, backend: {service: {name: web-svc, port: {number: 80}}}}]}}],
  tls: [{secretName: tls-cert}]}`),
			want: []string{
				"default/Ingress/my-ing -tlsSecret-> default/Secret/tls-cert",
				"default/Ingress/my-ing -ingressBackend-> default/Service/api-svc",
				"default/Ingress/my-ing -ingressBackend-> default/Service/web-svc",
			},
		},
		{
			name: "Ingress older backend style",
			manifest: object("extensions/v1beta1", "Ingress", "legacy-ing", "",
				"spec: {rules: [{http: {paths: [{path: /, backend: {serviceName: legacy-svc}}]}}]}"),
			want: []string{"default/Ingress/legacy-ing -ingressBackend-> default/Service/legacy-svc"},
		},
		{name: "Ingress without rules or TLS", manifest: ingress("empty-ing", "{}")},
		{name: "Ingress rule without http", manifest: ingress("no-http-ing", "{rules: [{host: example.com}]}")},

		{name: "HPA without a scaleTargetRef", manifest: autoscaler("empty-hpa", "{}")},
		{name: "HPA scaleTargetRef without a name",
			manifest: autoscaler("hpa-no-name", "{scaleTargetRef: {kind: Deployment}}")},
		{name: "HPA scaleTargetRef without a kind",
			manifest: autoscaler("hpa-no-kind", "{scaleTargetRef: {name: my-deploy}}")},

		// An absent podSelector is defaulted to {}.
		{
			name:     "NetworkPolicy without a spec selects every pod source",
			manifest: object("networking.k8s.io/v1", "NetworkPolicy", "no-spec", "") + deployment(""),
			want:     []string{"default/NetworkPolicy/no-spec -podSelector-> default/Deployment/web"},
		},
		{name: "PodDisruptionBudget without a spec selects nothing",
			manifest: object("policy/v1", "PodDisruptionBudget", "no-spec", "") + deployment("")},

		{
			name:     "RoleBinding without a roleRef",
			manifest: binding("no-roleref", subjects),
			want:     []string{"default/RoleBinding/no-roleref -subject-> default/ServiceAccount/some-sa"},
		},
		{
			name:     "RoleBinding without subjects",
			manifest: binding("no-subjects", roleRef),
			want:     []string{"default/RoleBinding/no-subjects -roleRef-> default/Role/app-role"},
		},
		{name: "RoleBinding with neither", manifest: binding("empty-rb")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := buildYAML(t, tt.manifest, dependency.Options{})
			assert.Equal(t, tt.want, edgeList(g))
		})
	}
}
