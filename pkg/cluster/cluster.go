package cluster

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	// defaultRequestTimeout bounds every API request so an unreachable server
	// fails instead of hanging the run.
	defaultRequestTimeout = 60 * time.Second

	// listPageSize caps each List response; the apiserver returns a continue
	// token for the rest.
	listPageSize = 500

	kindServiceAccount        = "ServiceAccount"
	kindGroup                 = "Group"
	serviceAccountGroupPrefix = "system:serviceaccounts:"
)

// resourceType describes one GroupVersionResource the dependency engine understands.
type resourceType struct {
	gvr      schema.GroupVersionResource
	listKind string

	// clusterScoped resources are listed only with allNamespaces, unless
	// namespaceSubjects is also set.
	clusterScoped bool

	// namespaceSubjects makes a cluster-scoped resource appear in namespace mode
	// when one of its subjects is a ServiceAccount of the target namespace, or
	// the system:serviceaccounts:<namespace> group.
	namespaceSubjects bool
}

var supportedResources = []resourceType{
	// Workloads
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, listKind: "DeploymentList"},
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, listKind: "DaemonSetList"},
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, listKind: "StatefulSetList"},
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, listKind: "ReplicaSetList"},
	{gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, listKind: "JobList"},
	{gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, listKind: "CronJobList"},
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, listKind: "PodList"},

	// Networking
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, listKind: "ServiceList"},
	{
		gvr:      schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
		listKind: "IngressList",
	},
	{
		gvr:      schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"},
		listKind: "NetworkPolicyList",
	},

	// Config & Storage
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, listKind: "ConfigMapList"},
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, listKind: "SecretList"},
	{
		gvr:      schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"},
		listKind: "PersistentVolumeClaimList",
	},

	// RBAC
	{
		gvr:      schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"},
		listKind: "RoleList",
	},
	{
		gvr:           schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"},
		listKind:      "ClusterRoleList",
		clusterScoped: true,
	},
	{
		gvr:      schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"},
		listKind: "RoleBindingList",
	},
	{
		gvr:               schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"},
		listKind:          "ClusterRoleBindingList",
		clusterScoped:     true,
		namespaceSubjects: true,
	},
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, listKind: "ServiceAccountList"},

	// Autoscaling & Policy
	{
		gvr:      schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"},
		listKind: "HorizontalPodAutoscalerList",
	},
	{
		gvr:      schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"},
		listKind: "PodDisruptionBudgetList",
	},
}

// NewClient builds a dynamic.Interface from the given kubeconfig path and
// context name. Empty strings use defaults (standard kubeconfig resolution
// and current-context, respectively).
func NewClient(kubeconfigPath, contextName string) (dynamic.Interface, error) {
	config, err := buildRESTConfig(kubeconfigPath, contextName)
	if err != nil {
		return nil, err
	}

	client, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create dynamic client: %w", err)
	}
	return client, nil
}

func buildRESTConfig(kubeconfigPath, contextName string) (*rest.Config, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfigPath != "" {
		rules.ExplicitPath = kubeconfigPath
	}

	overrides := &clientcmd.ConfigOverrides{}
	if contextName != "" {
		overrides.CurrentContext = contextName
	}

	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		rules, overrides,
	).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("failed to build kubeconfig: %w", err)
	}
	applyDefaultTimeout(config)
	return config, nil
}

func applyDefaultTimeout(config *rest.Config) {
	if config.Timeout == 0 {
		config.Timeout = defaultRequestTimeout
	}
}

// FetchResources lists all supported Kubernetes resource types from the cluster.
// If allNamespaces is true, resources are listed across all namespaces and
// cluster-scoped resources (ClusterRole, ClusterRoleBinding) are included.
// When a specific namespace is given, ClusterRoles are skipped (they appear as
// roleRef edge targets) and only ClusterRoleBindings granting access to that
// namespace's ServiceAccounts are kept, since a binding is an edge source and
// would otherwise be invisible.
//
// A resource type that is not served (404), forbidden (403) or fails with
// another API status error is logged and skipped so the rest of the graph is
// still built. An error is returned when the context ends, when the API server
// cannot be reached, or when no resource type could be listed at all.
func FetchResources(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	allNamespaces bool,
) ([]*unstructured.Unstructured, error) {
	var (
		result []*unstructured.Unstructured
		sum    listSummary
	)

	for _, rt := range supportedResources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rt.clusterScoped && !allNamespaces && !rt.namespaceSubjects {
			continue
		}

		items, err := fetchResourceType(ctx, client, rt, namespace, allNamespaces)
		if err == nil {
			sum.succeeded++
			result = append(result, items...)
			continue
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if !isStatusError(err) {
			return nil, unreachableError(err)
		}
		sum.record(rt, scopeNamespace(rt, namespace, allNamespaces), allNamespaces, err)
	}

	if err := sum.finish(); err != nil {
		return nil, err
	}
	log.WithField("func", "FetchResources").Infof("Fetched %d resources from cluster", len(result))
	return result, nil
}

// listSummary tallies the outcome of every list call so FetchResources can
// decide whether a partial graph is still worth returning.
type listSummary struct {
	succeeded int
	notFound  int
	skipped   []string
	firstErr  error
}

func (s *listSummary) record(rt resourceType, namespace string, allNamespaces bool, err error) {
	fields := log.Fields{"func": "listSummary.record", "gvr": rt.gvr.String()}

	switch {
	case apierrors.IsNotFound(err):
		s.notFound++
		log.WithFields(fields).Debug("Resource type not served")
		return
	case apierrors.IsForbidden(err) && rt.namespaceSubjects && !allNamespaces:
		// Namespace-limited users cannot list at cluster scope; that is expected.
		log.WithFields(fields).Infof(
			"Cannot list %s at cluster scope; cluster-level grants to this namespace's ServiceAccounts are not shown",
			rt.gvr.Resource,
		)
		return
	case apierrors.IsForbidden(err):
		fields["namespace"] = namespace
		log.WithFields(fields).Warn("Not permitted to list resource type")
		s.fail(rt, "forbidden", err)
		return
	}

	fields["error"] = err
	log.WithFields(fields).Warn("Failed to list resource type")
	var status apierrors.APIStatus
	errors.As(err, &status)
	s.fail(rt, strconv.Itoa(int(status.Status().Code)), err)
}

func (s *listSummary) fail(rt resourceType, reason string, err error) {
	s.skipped = append(s.skipped, fmt.Sprintf("%s (%s)", rt.gvr.Resource, reason))
	if s.firstErr == nil {
		s.firstErr = fmt.Errorf("failed to list %s: %w", rt.gvr.Resource, err)
	}
}

func (s *listSummary) finish() error {
	fields := log.Fields{"func": "FetchResources"}

	if s.succeeded == 0 && s.firstErr != nil {
		return fmt.Errorf("failed to list any resource type (%d failed): %w", len(s.skipped), s.firstErr)
	}
	if s.succeeded == 0 && len(s.skipped) == 0 {
		log.WithFields(fields).Warn("no supported resource types are served by this cluster")
	}
	if len(s.skipped) > 0 {
		fields["skipped"] = len(s.skipped)
		log.WithFields(fields).Warnf(
			"Graph is incomplete, skipped resource types: [%s]", strings.Join(s.skipped, ", "),
		)
	}
	return nil
}

func isStatusError(err error) bool {
	var status apierrors.APIStatus
	return errors.As(err, &status)
}

// unreachableError reduces a transport failure (refused, DNS, TLS, timeout) to
// a short message; the raw error repeats the full request URL.
func unreachableError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return fmt.Errorf("cannot reach API server: %w", err)
	}
	if u, parseErr := url.Parse(urlErr.URL); parseErr == nil && u.Host != "" {
		return fmt.Errorf("cannot reach API server %s: %w", u.Host, urlErr.Err)
	}
	return fmt.Errorf("cannot reach API server: %w", urlErr.Err)
}

// scopeNamespace returns the namespace a list call is made in, or "" for a
// cluster-wide call.
func scopeNamespace(rt resourceType, namespace string, allNamespaces bool) string {
	if allNamespaces || rt.clusterScoped {
		return ""
	}
	return namespace
}

func fetchResourceType(
	ctx context.Context,
	client dynamic.Interface,
	rt resourceType,
	namespace string,
	allNamespaces bool,
) ([]*unstructured.Unstructured, error) {
	var ri dynamic.ResourceInterface
	if ns := scopeNamespace(rt, namespace, allNamespaces); ns != "" {
		ri = client.Resource(rt.gvr).Namespace(ns)
	} else {
		ri = client.Resource(rt.gvr)
	}

	var result []*unstructured.Unstructured
	opts := metav1.ListOptions{Limit: listPageSize}
	for {
		list, err := ri.List(ctx, opts)
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			item := &list.Items[i]
			if rt.namespaceSubjects && !allNamespaces && !grantsToNamespace(item, namespace) {
				continue
			}
			result = append(result, item)
		}
		if list.GetContinue() == "" {
			return result, nil
		}
		opts.Continue = list.GetContinue()
	}
}

// grantsToNamespace reports whether obj has a ServiceAccount subject in
// namespace, or the Group subject covering all of its ServiceAccounts. Other
// User and Group subjects, including the cluster-wide system:serviceaccounts
// and system:authenticated groups, do not qualify.
func grantsToNamespace(obj *unstructured.Unstructured, namespace string) bool {
	subjects, _, _ := unstructured.NestedSlice(obj.Object, "subjects")
	for _, s := range subjects {
		subject, ok := s.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := subject["kind"].(string)
		name, _ := subject["name"].(string)
		ns, _ := subject["namespace"].(string)
		switch {
		case kind == kindServiceAccount && ns == namespace:
			return true
		case kind == kindGroup && name == serviceAccountGroupPrefix+namespace:
			return true
		}
	}
	return false
}
