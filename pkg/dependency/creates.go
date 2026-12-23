package dependency

import (
	"cmp"
	"slices"
	"strings"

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

// namesIssuer reports whether an annotation of obj has cert-manager issue
// certificates for its hosts. It rejects an object that has both.
func namesIssuer(obj *unstructured.Unstructured) bool {
	return (annotation(obj, "cert-manager.io/cluster-issuer") != "") !=
		(annotation(obj, "cert-manager.io/issuer") != "")
}

func annotation(obj *unstructured.Unstructured, name string) string {
	// Not GetAnnotations, which drops them all if any one value is not a string.
	return text(obj.Object, "metadata", "annotations", name)
}

// addMadeSecret links src to the Secret name in its namespace.
func (b *builder) addMadeSecret(src source, name string) {
	if name == "" {
		return
	}
	b.linkCreated(src, reference{gk: secretKind, name: name, referrer: src.ref})
}

// linkCreated links src to the Secret that ref names. A maker makes it in its own
// namespace only, so one that wrote none does not mean a Secret elsewhere.
func (b *builder) linkCreated(src source, ref reference) {
	ref.namespace = src.ref.Namespace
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
// hostname that it is not told to ignore, and only in the namespace of the object.
func (b *builder) addListenerCertificates(src source, obj *unstructured.Unstructured) {
	ignored := strings.Split(annotation(obj, "cert-manager.io/ignore-tls-listeners"), ",")
	walkValues(obj.Object, []string{"spec", "listeners", "tls"}, func(listener map[string]any, value any) {
		protocol := text(listener, "protocol")
		tls, _ := value.(map[string]any)
		name := text(listener, "name")
		isName := func(entry string) bool { return name != "" && strings.TrimSpace(entry) == name }
		if protocol != "HTTPS" && protocol != "TLS" || text(listener, "hostname") == "" ||
			text(tls, "mode") == "Passthrough" || slices.ContainsFunc(ignored, isName) {
			return
		}
		walk(tls, []string{"certificateRefs", "name"}, func(ref map[string]any, name string) {
			// Read as the certificateRef link is, so that both are one edge where it
			// means a Secret in the namespace of the object.
			to, ok := certificateRule.reference(src, ref, name)
			if ok && to.gk == secretKind && cmp.Or(to.namespace, b.defaultNamespace) == src.ref.Namespace {
				b.linkCreated(src, to)
			}
		})
	})
}
