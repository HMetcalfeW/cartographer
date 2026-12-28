package dependency

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const (
	// reasonCreates marks a link from an object to what the cluster makes for it.
	reasonCreates = "creates"

	issuerAnnotation        = "cert-manager.io/issuer"
	clusterIssuerAnnotation = "cert-manager.io/cluster-issuer"
)

var (
	certificateKind       = schema.GroupKind{Group: "cert-manager.io", Kind: "Certificate"}
	externalSecretKind    = schema.GroupKind{Group: "external-secrets.io", Kind: "ExternalSecret"}
	sealedSecretKind      = schema.GroupKind{Group: "bitnami.com", Kind: "SealedSecret"}
	networkingIngressKind = schema.GroupKind{Group: "networking.k8s.io", Kind: "Ingress"}
	extensionsIngressKind = schema.GroupKind{Group: "extensions", Kind: "Ingress"}
)

// addCreated links src to each Secret that cert-manager, External Secrets or
// Sealed Secrets makes for obj.
func (b *builder) addCreated(src source, obj *unstructured.Unstructured) {
	switch obj.GroupVersionKind().GroupKind() {
	case certificateKind:
		b.addMadeSecret(src, text(obj.Object, "spec", "secretName"))
	case externalSecretKind:
		b.addExternalSecretTarget(src, obj)
	case sealedSecretKind:
		// Its template cannot name the Secret otherwise: unsealing sets the name
		// and namespace of the SealedSecret.
		b.addMadeSecret(src, obj.GetName())
	case networkingIngressKind, extensionsIngressKind:
		if namesIssuer(obj) || asksForDefaultIssuer(obj) {
			b.addIngressCertificates(src, obj)
		}
	case gatewayKind, listenerSetKind:
		if namesIssuer(obj) {
			b.addListenerCertificates(src, obj)
		}
	}
}

// namesIssuer reports whether an annotation of obj has cert-manager issue
// certificates for its hosts. It rejects an object that has both, even when one
// is empty, and one that says more about the issuer beside a cluster issuer.
func namesIssuer(obj *unstructured.Unstructured) bool {
	if !hasAnnotation(obj, clusterIssuerAnnotation) {
		return annotation(obj, issuerAnnotation) != ""
	}
	others := []string{issuerAnnotation, "cert-manager.io/issuer-kind", "cert-manager.io/issuer-group"}
	return annotation(obj, clusterIssuerAnnotation) != "" &&
		!slices.ContainsFunc(others, func(name string) bool { return hasAnnotation(obj, name) })
}

// asksForDefaultIssuer reports whether obj has cert-manager issue certificates
// from the issuer that it is set up with. An issuer annotation, even an empty
// one, takes the place of that issuer, and then namesIssuer decides.
func asksForDefaultIssuer(obj *unstructured.Unstructured) bool {
	// Read as cert-manager reads it, which takes "True" and "1" too.
	acme, _ := strconv.ParseBool(annotation(obj, "kubernetes.io/tls-acme"))
	return acme && !hasAnnotation(obj, issuerAnnotation) && !hasAnnotation(obj, clusterIssuerAnnotation)
}

// hasAnnotation reports whether obj has the annotation name, even an empty one.
func hasAnnotation(obj *unstructured.Unstructured, name string) bool {
	_, found, _ := unstructured.NestedFieldNoCopy(obj.Object, "metadata", "annotations", name)
	return found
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

// addIngressCertificates links an Ingress to the Secrets of its tls entries that
// have hosts.
func (b *builder) addIngressCertificates(src source, obj *unstructured.Unstructured) {
	// cert-manager makes one Certificate for each entry, named as its Secret, so it
	// rejects the whole Ingress when two have the same secretName.
	if repeatsSecretName(obj) {
		return
	}
	walk(obj.Object, []string{"spec", "tls", "secretName"}, func(tls map[string]any, name string) {
		if hosts, _ := tls["hosts"].([]any); len(hosts) > 0 {
			b.addMadeSecret(src, name)
		}
	})
}

// repeatsSecretName reports whether two tls entries of an Ingress have the same
// secretName. Two entries without one count too.
func repeatsSecretName(obj *unstructured.Unstructured) bool {
	v, _, _ := unstructured.NestedFieldNoCopy(obj.Object, "spec", "tls")
	entries, _ := v.([]any)
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		fields, _ := entry.(map[string]any)
		name := text(fields, "secretName")
		if seen[name] {
			return true
		}
		seen[name] = true
	}
	return false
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

// claimStem is what the claims of one template of a StatefulSet share: their
// namespace, and "<template>-<statefulset>" before the ordinal.
type claimStem struct{ namespace, name string }

// addStatefulSetClaims links each StatefulSet to the claims of its templates
// that are referred to and not declared. A node for the claim of every replica
// would be noise.
func (b *builder) addStatefulSetClaims() {
	makers := b.claimMakers()
	for _, k := range slices.Collect(maps.Keys(b.edges)) {
		if k.to.GroupKind != pvcKind || b.isDeclared(k.to) {
			continue
		}
		stem, ok := cutOrdinal(k.to.Name)
		if !ok {
			continue
		}
		for _, set := range makers[claimStem{k.to.Namespace, stem}] {
			b.link(set, k.to, Reason{Name: reasonCreates, Creates: true})
		}
	}
}

// claimMakers returns the StatefulSets by the stems of the claims they make.
func (b *builder) claimMakers() map[claimStem][]Ref {
	makers := make(map[claimStem][]Ref)
	for _, d := range b.declarations {
		if d.ref.GroupKind != statefulSetKind {
			continue
		}
		path := []string{"spec", "volumeClaimTemplates", "metadata", "name"}
		walk(d.obj.Object, path, func(_ map[string]any, template string) {
			stem := claimStem{d.ref.Namespace, template + "-" + d.ref.Name}
			makers[stem] = append(makers[stem], d.ref)
		})
	}
	return makers
}

// cutOrdinal returns what comes before the ordinal that ends a claim name.
// Kubernetes writes one without a sign or a leading zero.
func cutOrdinal(name string) (string, bool) {
	stem, ordinal, found := strings.CutLast(name, "-")
	n, err := strconv.Atoi(ordinal)
	return stem, found && err == nil && strconv.Itoa(n) == ordinal
}
