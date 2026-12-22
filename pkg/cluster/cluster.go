package cluster

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/pager"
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
	// A run is one short burst of lists, which client-go's default of 5 per
	// second only delays; the server's priority and fairness still applies.
	config.QPS = -1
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
// The first type is listed alone, then the rest concurrently; results keep the
// order of supportedResources.
// A type that is not served (404) or fails is logged and skipped so the rest of
// the graph is still built. An error is returned when the context ends, or when
// types failed and none could be listed.
func FetchResources(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	allNamespaces bool,
) ([]*unstructured.Unstructured, error) {
	outcomes := listTypes(ctx, client, namespace, allNamespaces)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	var (
		result []*unstructured.Unstructured
		sum    listSummary
	)
	for _, o := range outcomes {
		if o.err != nil {
			sum.record(o.rt, scopeNamespace(o.rt, namespace, allNamespaces), allNamespaces, o.err)
			continue
		}
		sum.succeeded++
		result = append(result, o.items...)
	}

	if err := sum.finish(); err != nil {
		return nil, err
	}
	log.WithField("func", "FetchResources").Infof("Fetched %d resources from cluster", len(result))
	return result, nil
}

// listOutcome is what listing one resource type produced.
type listOutcome struct {
	rt    resourceType
	items []*unstructured.Unstructured
	err   error
}

// listTypes lists the types that apply to the mode, the first alone and then the
// rest at once, and returns the outcomes in table order.
func listTypes(
	ctx context.Context,
	client dynamic.Interface,
	namespace string,
	allNamespaces bool,
) []listOutcome {
	var outcomes []listOutcome
	for _, rt := range supportedResources {
		if rt.clusterScoped && !allNamespaces && !rt.namespaceSubjects {
			continue
		}
		outcomes = append(outcomes, listOutcome{rt: rt})
	}

	list := func(o *listOutcome) {
		o.items, o.err = fetchResourceType(ctx, client, o.rt, namespace, allNamespaces)
	}
	list(&outcomes[0])
	if failsEveryList(outcomes[0].err) {
		return outcomes[:1]
	}

	var wg sync.WaitGroup
	for i := 1; i < len(outcomes); i++ {
		o := &outcomes[i]
		wg.Go(func() { list(o) })
	}
	wg.Wait()
	return outcomes
}

// failsEveryList reports whether err would recur for every other type, so that
// listing them only repeats the cost: client-go does not cache a failed
// credential plugin run and would run it once per type, and a server or proxy
// that cannot be dialled would be waited for again. Go reports the proxy case as
// "proxyconnect", wrapping the dial error. The plugin failure has no type, only
// client-go's message prefix.
func failsEveryList(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) && (opErr.Op == "dial" || opErr.Op == "proxyconnect") {
		return true
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr) && strings.HasPrefix(urlErr.Err.Error(), "getting credentials:")
}

// listSummary tallies the outcome of every list call so FetchResources can
// decide whether a partial graph is still worth returning.
type listSummary struct {
	succeeded int
	failed    []listFailure
}

// listFailure is held back until the outcome is known: per-type warnings are
// only useful when the rest of the graph is returned.
type listFailure struct {
	rt        resourceType
	namespace string
	err       error
}

func (s *listSummary) record(rt resourceType, namespace string, allNamespaces bool, err error) {
	fields := log.Fields{"func": "listSummary.record", "gvr": rt.gvr.String()}

	switch {
	case apierrors.IsNotFound(err):
		log.WithFields(fields).Debug("Resource type not served")
	case apierrors.IsForbidden(err) && rt.namespaceSubjects && !allNamespaces:
		// Namespace-limited users cannot list at cluster scope; that is expected.
		log.WithFields(fields).Infof(
			"Cannot list %s at cluster scope; cluster-level grants to this namespace's ServiceAccounts are not shown",
			rt.gvr.Resource,
		)
	default:
		s.failed = append(s.failed, listFailure{rt: rt, namespace: namespace, err: err})
	}
}

// warn logs the failure and returns its short reason for the summary.
func (f listFailure) warn() string {
	fields := log.Fields{"func": "listFailure.warn", "gvr": f.rt.gvr.String()}

	if apierrors.IsForbidden(f.err) {
		fields["namespace"] = f.namespace
		log.WithFields(fields).Warn("Not permitted to list resource type")
		return "forbidden"
	}

	fields["error"] = f.err
	// url.Error repeats the request URL, which can hold a username.
	var urlErr *url.Error
	if errors.As(f.err, &urlErr) {
		fields["error"] = urlErr.Err
	}
	log.WithFields(fields).Warn("Failed to list resource type")
	var status apierrors.APIStatus
	if !errors.As(f.err, &status) {
		return "unreachable"
	}
	return strconv.Itoa(int(status.Status().Code))
}

func (s *listSummary) finish() error {
	fields := log.Fields{"func": "FetchResources"}

	if s.succeeded == 0 && len(s.failed) > 0 {
		return s.totalFailure()
	}
	if s.succeeded == 0 {
		log.WithFields(fields).Warn("no supported resource types are served by this cluster")
	}
	if len(s.failed) == 0 {
		return nil
	}

	skipped := make([]string, len(s.failed))
	for i, f := range s.failed {
		skipped[i] = fmt.Sprintf("%s (%s)", f.rt.gvr.Resource, f.warn())
	}
	fields["skipped"] = len(skipped)
	log.WithFields(fields).Warnf("Graph is incomplete, skipped resource types: [%s]", strings.Join(skipped, ", "))
	return nil
}

// totalFailure is the error for a run that listed nothing. Any API status error
// shows the server was reached, so it wins over transport failures.
func (s *listSummary) totalFailure() error {
	for _, f := range s.failed {
		if isStatusError(f.err) {
			return fmt.Errorf("failed to list any resource type (%d failed): failed to list %s: %w",
				len(s.failed), f.rt.gvr.Resource, f.err)
		}
	}
	return unreachableError(s.failed[0].err)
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

// fetchResourceType returns every object of one type. The pager falls back to a
// full list when a continue token expires between pages.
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

	page := func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		return ri.List(ctx, opts)
	}
	list, _, err := pager.New(page).List(ctx, metav1.ListOptions{Limit: listPageSize})
	if err != nil {
		return nil, err
	}

	var result []*unstructured.Unstructured
	err = meta.EachListItem(list, func(o runtime.Object) error {
		item := o.(*unstructured.Unstructured)
		if rt.namespaceSubjects && !allNamespaces && !grantsToNamespace(item, namespace) {
			return nil
		}
		result = append(result, item)
		return nil
	})
	return result, err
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
