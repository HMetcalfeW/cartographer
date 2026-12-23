package dependency

import (
	"cmp"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// reasonCreates marks a link from an object to a Secret that an operator makes
// for it.
const reasonCreates = "creates"

var (
	certificateKind       = schema.GroupKind{Group: "cert-manager.io", Kind: "Certificate"}
	externalSecretKind    = schema.GroupKind{Group: "external-secrets.io", Kind: "ExternalSecret"}
	networkingIngressKind = schema.GroupKind{Group: "networking.k8s.io", Kind: "Ingress"}
	extensionsIngressKind = schema.GroupKind{Group: "extensions", Kind: "Ingress"}

	// issuerAnnotations make cert-manager issue certificates for the hosts of
	// the object that has one.
	issuerAnnotations = []string{"cert-manager.io/cluster-issuer", "cert-manager.io/issuer"}
)

// addCreated links src to each Secret that cert-manager or External Secrets
// makes for obj.
func (b *builder) addCreated(src source, obj *unstructured.Unstructured) {
	switch obj.GroupVersionKind().GroupKind() {
	case certificateKind:
		b.addMadeSecret(src, text(obj.Object, "spec", "secretName"))
	case externalSecretKind:
		b.addExternalSecretTarget(src, obj)
	case networkingIngressKind, extensionsIngressKind:
		if namesIssuer(obj) {
			b.addIngressCertificates(src, obj)
		}
	case gatewayKind, listenerSetKind:
		if namesIssuer(obj) {
			b.addListenerCertificates(src, obj)
		}
	}
}

func namesIssuer(obj *unstructured.Unstructured) bool {
	return slices.ContainsFunc(issuerAnnotations, func(annotation string) bool {
		// Not GetAnnotations, which drops them all if any one value is not a string.
		return text(obj.Object, "metadata", "annotations", annotation) != ""
	})
}

// addMadeSecret links src to the Secret name in its namespace.
func (b *builder) addMadeSecret(src source, name string) {
	if name == "" {
		return
	}
	b.linkCreated(src, reference{gk: secretKind, namespace: src.namespace, name: name, referrer: src.ref})
}

func (b *builder) linkCreated(src source, ref reference) {
	b.link(src.ref, b.resolve(ref), Reason{Name: reasonCreates, Creates: true})
}

func (b *builder) addExternalSecretTarget(src source, obj *unstructured.Unstructured) {
	policy := text(obj.Object, "spec", "target", "creationPolicy")
	// A manifest can make an object of another kind.
	manifest, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "target", "manifest")
	if policy == "Merge" || policy == "None" || manifest != nil {
		return
	}
	b.addMadeSecret(src, cmp.Or(text(obj.Object, "spec", "target", "name"), obj.GetName()))
}

func (b *builder) addIngressCertificates(src source, obj *unstructured.Unstructured) {
	walk(obj.Object, []string{"spec", "tls", "secretName"}, func(tls map[string]any, name string) {
		if hosts, _ := tls["hosts"].([]any); len(hosts) > 0 {
			b.addMadeSecret(src, name)
		}
	})
}

// addListenerCertificates links a Gateway or ListenerSet to the Secrets that its
// listeners terminate TLS with. cert-manager makes one only for a listener with a
// hostname, and only in the namespace of the object.
func (b *builder) addListenerCertificates(src source, obj *unstructured.Unstructured) {
	walkValues(obj.Object, []string{"spec", "listeners", "tls"}, func(listener map[string]any, value any) {
		protocol := text(listener, "protocol")
		tls, _ := value.(map[string]any)
		if protocol != "HTTPS" && protocol != "TLS" || text(listener, "hostname") == "" ||
			text(tls, "mode") == "Passthrough" {
			return
		}
		walk(tls, []string{"certificateRefs", "name"}, func(ref map[string]any, name string) {
			// Read as the certificateRef link is, so that both are one edge.
			to, ok := certificateRule.reference(src, ref, name)
			if ok && to.gk == secretKind && cmp.Or(to.namespace, b.defaultNamespace) == src.ref.Namespace {
				b.linkCreated(src, to)
			}
		})
	})
}
