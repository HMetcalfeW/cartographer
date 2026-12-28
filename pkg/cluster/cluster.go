package cluster

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/tools/pager"

	"github.com/HMetcalfeW/cartographer/internal/printable"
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

	reasonForbidden   = "forbidden"
	reasonUnreachable = "unreachable"
	reasonUnsupported = "unsupported"
	reasonUnreadable  = "unreadable"
	reasonStale       = "stale"

	// installAdvice starts what client-go adds to the error of a credential
	// plugin that is not installed, which pluginError starts.
	installAdvice = "\n\nIt looks like you are trying to use a client-go credential plugin"
	pluginError   = "getting credentials: exec: executable "
)

// client-go and its YAML decoder end some load errors with what they were
// reading, credentials included: a list of entries, a value or the whole file.
// Each is cut at its marker, and keep stands in for the marker.
var (
	// The JSON decoder quotes a number that does not fit, such as one in a list
	// under a -data field, ahead of the name of the field.
	loadErrorNumber = regexp.MustCompile(`(cannot unmarshal number) [-+.0-9eE]*[0-9]`)

	loadErrorDumps = []struct{ marker, keep string }{
		{marker: `" in list: `, keep: `"`},
		{marker: " is missing in '", keep: " is missing"},
		{marker: "invalid map key: ", keep: "invalid map key"},
		{marker: "unsupported map key of type: ", keep: "unsupported map key"},
		{marker: "anchor '", keep: "anchor"},
		{marker: "cannot decode !!", keep: "cannot decode"},
	}
)

// Options chooses what Fetch reads: one namespace, or all of them.
type Options struct {
	Namespace     string
	AllNamespaces bool
	// Kinds are read too when the server has them. A kind without a group
	// means that kind in any group, unless a built-in kind has that name.
	Kinds []schema.GroupKind
}

// Connection is a client and the kubeconfig context it was built from.
type Connection struct {
	Client dynamic.Interface
	// Context is the one in use, also when it is the kubeconfig's current one.
	// It and Namespace are empty inside a cluster.
	Context   string
	Namespace string
	// Files are the kubeconfig files that Connect loaded, and those that the
	// context in use names, such as a key.
	Files []string
	// discovery shares the HTTP client of Client. Only Connect sets it, so
	// Options.Kinds and the check of a 404 need a Connection from there.
	discovery rest.Interface
}

// Skipped is a kind that could not be listed. Its objects are not in the
// Result.
type Skipped struct {
	Kind schema.GroupKind
	// Resource is the name that the list was asked by.
	Resource schema.GroupResource
	Reason   string
	// Err is the cause, on one line, without the request URL, which can hold a
	// username. It is nil for a refusal, whose text names the user and adds
	// nothing.
	Err error
}

// Forbidden reports whether the server refused to list the kind, as it does for a
// user who may not read it. Anything else is a failed read.
func (s Skipped) Forbidden() bool {
	return s.Reason == reasonForbidden
}

// Stale reports whether the server's discovery of a group version was stale, so
// that a kind was not looked for in it.
func (s Skipped) Stale() bool {
	return s.Reason == reasonStale
}

// Result is what Fetch read.
type Result struct {
	Objects []*unstructured.Unstructured
	// Listed holds every kind that was listed in full for the mode.
	Listed  []schema.GroupKind
	Skipped []Skipped
	// ClusterScoped holds the kinds of Options.Kinds that the server has
	// without a namespace, listed or not.
	ClusterScoped []schema.GroupKind
	// Discovery is set when kinds of Options.Kinds could not be looked up: the
	// request failed, or the server's answer for a group version that may hold
	// them is stale. Its Kind and Resource are empty.
	Discovery *Skipped
	// NotLookedUp holds those kinds, so that none of them was read. A kind
	// without a group may stand for any.
	NotLookedUp []schema.GroupKind
	// Unsearched is set when a kind without a group was found, and a stale group
	// version of a group that it was not found in may hold it too. Its Kind and
	// Resource are empty.
	Unsearched *Skipped
}

// resourceType describes one GroupVersionResource the dependency engine understands.
type resourceType struct {
	gvr  schema.GroupVersionResource
	kind string

	// clusterScoped resources are listed only with AllNamespaces, unless
	// namespaceSubjects is also set.
	clusterScoped bool

	// namespaceSubjects makes a cluster-scoped resource appear in namespace mode
	// when one of its subjects is a ServiceAccount of the target namespace, or
	// the system:serviceaccounts:<namespace> group.
	namespaceSubjects bool
}

func (rt resourceType) groupKind() schema.GroupKind {
	return schema.GroupKind{Group: rt.gvr.Group, Kind: rt.kind}
}

var supportedResources = []resourceType{
	// Workloads
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}, kind: "Deployment"},
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}, kind: "DaemonSet"},
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}, kind: "StatefulSet"},
	{gvr: schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}, kind: "ReplicaSet"},
	{gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}, kind: "Job"},
	{gvr: schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}, kind: "CronJob"},
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}, kind: "Pod"},

	// Networking
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}, kind: "Service"},
	{gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, kind: "Ingress"},
	{gvr: schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"}, kind: "NetworkPolicy"},

	// Config & Storage
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}, kind: "ConfigMap"},
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "secrets"}, kind: "Secret"},
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}, kind: "PersistentVolumeClaim"},
	{
		gvr:           schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumes"},
		kind:          "PersistentVolume",
		clusterScoped: true,
	},
	{
		gvr:           schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"},
		kind:          "StorageClass",
		clusterScoped: true,
	},
	{
		gvr:           schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingressclasses"},
		kind:          "IngressClass",
		clusterScoped: true,
	},
	{
		gvr:           schema.GroupVersionResource{Group: "scheduling.k8s.io", Version: "v1", Resource: "priorityclasses"},
		kind:          "PriorityClass",
		clusterScoped: true,
	},
	{
		gvr:           schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "volumeattributesclasses"},
		kind:          "VolumeAttributesClass",
		clusterScoped: true,
	},

	// RBAC
	{gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"}, kind: "Role"},
	{
		gvr:           schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"},
		kind:          "ClusterRole",
		clusterScoped: true,
	},
	{gvr: schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, kind: "RoleBinding"},
	{
		gvr:               schema.GroupVersionResource{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"},
		kind:              "ClusterRoleBinding",
		clusterScoped:     true,
		namespaceSubjects: true,
	},
	{gvr: schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}, kind: "ServiceAccount"},

	// Autoscaling & Policy
	{gvr: schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}, kind: "HorizontalPodAutoscaler"},
	{gvr: schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}, kind: "PodDisruptionBudget"},

	// Device allocation
	{gvr: schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaims"}, kind: "ResourceClaim"},
	{
		gvr:  schema.GroupVersionResource{Group: "resource.k8s.io", Version: "v1", Resource: "resourceclaimtemplates"},
		kind: "ResourceClaimTemplate",
	},
}

// ListsBuiltIn reports whether Fetch lists a built-in kind of this name.
func ListsBuiltIn(kind string) bool {
	return len(outsideTable([]schema.GroupKind{{Kind: kind}})) == 0
}

// Connect builds a client from a kubeconfig path and a context name. Empty
// strings use the standard kubeconfig resolution and the current context. A
// leading ~/ in the path stands for the home directory.
func Connect(kubeconfig, contextName string) (Connection, error) {
	path, err := expandHome(kubeconfig)
	if err != nil {
		return Connection{}, err
	}

	loader := newClientConfig(path, contextName)
	raw, err := loader.RawConfig()
	if err != nil {
		return Connection{}, loadError(err)
	}
	// client-go repeats a URL that it cannot use, password included, in errors
	// that share no type, so each URL is checked before client-go can report it.
	clusterName, cluster := selectedCluster(raw, contextName)
	if err := checkProxyURL(clusterName, cluster); err != nil {
		return Connection{}, err
	}

	config, err := buildRESTConfig(loader)
	if err != nil {
		return Connection{}, err
	}
	if err := checkServerURL(clusterName, cluster, config); err != nil {
		return Connection{}, err
	}

	conn, err := newClients(config)
	if err != nil {
		return Connection{}, err
	}
	conn.Context, conn.Namespace = contextInUse(raw, contextName)
	conn.Files = loadedFiles(loader, raw, contextName)
	return conn, nil
}

// newClients builds both clients on one REST client, so that discovery reaches
// the server with the connections and credentials of the lists.
func newClients(config *rest.Config) (Connection, error) {
	config = dynamic.ConfigFor(config)
	// answerSerializer reads JSON only, whatever client-go's features ask for.
	config.AcceptContentTypes, config.ContentType = runtime.ContentTypeJSON, runtime.ContentTypeJSON
	config.NegotiatedSerializer = answerSerializer{config.NegotiatedSerializer}
	httpClient, err := rest.HTTPClientFor(config)
	if err != nil {
		return Connection{}, fmt.Errorf("failed to create dynamic client: %w", err)
	}
	client, err := rest.UnversionedRESTClientForConfigAndClient(config, httpClient)
	if err != nil {
		return Connection{}, fmt.Errorf("failed to create dynamic client: %w", err)
	}
	return Connection{Client: dynamic.New(client), discovery: client}, nil
}

// expandHome replaces a leading ~/, which only a shell would otherwise do.
func expandHome(path string) (string, error) {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to expand %q: %w", path, err)
	}
	// A relative HOME would name a kubeconfig in the working directory, which
	// may not be trusted.
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("failed to expand %q: $HOME is not an absolute path", path)
	}
	return filepath.Join(home, rest), nil
}

func newClientConfig(kubeconfigPath, contextName string) clientcmd.ClientConfig {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfigPath != "" {
		rules.ExplicitPath = kubeconfigPath
	}

	overrides := &clientcmd.ConfigOverrides{}
	if contextName != "" {
		overrides.CurrentContext = contextName
	}

	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
}

// contextInUse returns the name and namespace of the context that the client
// was built from. A context that names no server is not that one: client-go has
// then fallen back to the cluster that the process runs in.
func contextInUse(raw clientcmdapi.Config, contextName string) (name, namespace string) {
	if contextName == "" {
		contextName = raw.CurrentContext
	}
	selected := raw.Contexts[contextName]
	if selected == nil {
		return "", ""
	}
	if cluster := raw.Clusters[selected.Cluster]; cluster == nil || cluster.Server == "" {
		return "", ""
	}
	return contextName, selected.Namespace
}

// selectedCluster returns the cluster entry that client-go reads, which is the
// one named "" when the current context does not exist. A context that was asked
// for and does not exist selects none.
func selectedCluster(raw clientcmdapi.Config, contextName string) (string, *clientcmdapi.Cluster) {
	if contextName != "" && raw.Contexts[contextName] == nil {
		return "", nil
	}
	if contextName == "" {
		contextName = raw.CurrentContext
	}
	var name string
	if selected := raw.Contexts[contextName]; selected != nil {
		name = selected.Cluster
	}
	return name, raw.Clusters[name]
}

// checkProxyURL applies client-go's rule for proxy-url, which it does not export.
func checkProxyURL(clusterName string, cluster *clientcmdapi.Cluster) error {
	if cluster == nil || cluster.ProxyURL == "" {
		return nil
	}
	if u, err := url.Parse(cluster.ProxyURL); err == nil {
		switch u.Scheme {
		case "http", "https", "socks5":
			return nil
		}
	}
	return fmt.Errorf("kubeconfig cluster %q: the proxy-url is not a valid http, https or socks5 URL", clusterName)
}

// checkServerURL leaves a cluster that names no server alone: client-go may then
// use the in-cluster config, whose host is not from the kubeconfig.
func checkServerURL(clusterName string, cluster *clientcmdapi.Cluster, config *rest.Config) error {
	if cluster == nil || cluster.Server == "" {
		return nil
	}
	if _, _, err := rest.DefaultServerUrlFor(config); err != nil {
		return fmt.Errorf("kubeconfig cluster %q: the server URL is not valid", clusterName)
	}
	return nil
}

func buildRESTConfig(loader clientcmd.ClientConfig) (*rest.Config, error) {
	config, err := loader.ClientConfig()
	if err != nil {
		return nil, loadError(err)
	}
	applyDefaultTimeout(config)
	// A run is one short burst of lists, which client-go's default of 5 per
	// second only delays; the server's priority and fairness still applies.
	config.QPS = -1
	config.WarningHandlerWithContext = &warningLog{}
	return config, nil
}

// loadError is the error for a kubeconfig that client-go cannot load. One that
// quotes the file is rebuilt, so that nothing wraps the original.
func loadError(err error) error {
	errs := []error{err}
	if aggregate, ok := errors.AsType[utilerrors.Aggregate](err); ok {
		errs = slices.Clone(aggregate.Errors())
	}
	rebuilt := false
	for i, e := range errs {
		if short, cut := withoutDump(e.Error()); cut {
			errs[i], rebuilt = errors.New(short), true
		}
	}
	if rebuilt {
		err = utilerrors.NewAggregate(errs)
	}
	return fmt.Errorf("failed to build kubeconfig: %w", onOneLine(err))
}

// onOneLine escapes what client-go and Go put into their messages as they find
// it, such as a path or a name in a certificate: a line break there would split
// the message, which is printed with its line breaks.
func onOneLine(err error) error {
	msg := printable.Text(err.Error())
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}

// keepingInstallAdvice is onOneLine for the error of a request. client-go lays
// out its advice on a credential plugin that is not installed, the kubeconfig's
// installHint included, over several lines, which stay. Each is escaped, as is
// what comes before the advice, the plugin's name included, as one line. Any
// other error is one line: it can hold the advice's words in text of the server,
// such as a name in its certificate.
func keepingInstallAdvice(err error) error {
	msg := err.Error()
	at := strings.Index(msg, installAdvice)
	if at < 0 || !strings.HasPrefix(msg, pluginError) {
		return onOneLine(err)
	}
	lines := strings.Split(msg[at:], "\n")
	for i, line := range lines {
		// A tab that starts a line is layout too.
		text := strings.TrimLeft(line, "\t")
		lines[i] = line[:len(line)-len(text)] + printable.Text(text)
	}
	return errors.New(printable.Text(msg[:at]) + strings.Join(lines, "\n"))
}

// withoutDump cuts msg at its earliest marker: a dump can hold the text of
// another one. A quoted number is taken out too.
func withoutDump(msg string) (string, bool) {
	at, keep := len(msg), ""
	for _, dump := range loadErrorDumps {
		if i := strings.Index(msg, dump.marker); i >= 0 && i < at {
			at, keep = i, dump.keep
		}
	}
	short := loadErrorNumber.ReplaceAllString(msg[:at]+keep, "$1")
	return short, short != msg
}

func applyDefaultTimeout(config *rest.Config) {
	if config.Timeout == 0 {
		config.Timeout = defaultRequestTimeout
	}
}

// Fetch lists all supported Kubernetes resource types from the cluster, and
// those of Options.Kinds that discovery finds on the server.
// With AllNamespaces, resources are listed across all namespaces and
// cluster-scoped resources are included. With one namespace, cluster-scoped
// resources are left out (they appear as edge targets) except the
// ClusterRoleBindings granting access to that namespace's ServiceAccounts,
// since a binding is an edge source and would otherwise be invisible.
//
// The first type is listed alone, then the rest concurrently; results keep the
// order of supportedResources, followed by the found kinds by group and kind.
//
// A type whose kind the server serves only at other versions than the one that
// was asked for is listed at the one that the server prefers.
//
// A type that cannot be listed in full is left out, so that the rest of the
// graph is still built, and is returned in Skipped, where Skipped.Forbidden
// tells a refusal from a failure. A 404 is such a failure for a kind of the core
// group, for a kind that discovery lists or whose group has a stale version,
// after an answered page, and when discovery fails other than by refusal on a
// server that has the aggregated format. Any other 404 is of a type that the
// server does not serve, which is left out without a Skipped. So is a refusal of
// a type that discovery, answering in full, does not list at any version, and
// one of the first page of ClusterRoleBindings with one namespace. An error is
// returned when the context ends, or when types failed and none could
// be listed. A failed or stale discovery is no error: the kinds of Options.Kinds
// that it left unread are in NotLookedUp, and the cause is in Discovery. A kind
// that was read and may be in a stale group too is named in Unsearched.
func Fetch(ctx context.Context, conn Connection, opts Options) (Result, error) {
	if opts.AllNamespaces && opts.Namespace != "" {
		return Result{}, errors.New("a namespace and all namespaces are mutually exclusive")
	}
	if !opts.AllNamespaces && opts.Namespace == "" {
		return Result{}, errors.New("either a namespace or all namespaces must be set")
	}

	outcomes, found := listTypes(ctx, conn, opts)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	result := Result{
		ClusterScoped: clusterScopedKinds(found.types),
		Discovery:     found.failed,
		NotLookedUp:   found.notLookedUp,
		Unsearched:    found.unsearched,
	}
	var sum listSummary
	for _, o := range outcomes {
		if o.err != nil {
			sum.record(o, opts.Namespace)
			continue
		}
		result.Listed = append(result.Listed, o.rt.groupKind())
		result.Objects = append(result.Objects, o.items...)
	}

	skipped, err := sum.finish(len(result.Listed))
	if err != nil {
		return Result{}, err
	}
	result.Skipped = skipped
	return result, nil
}

// listOutcome is what listing one resource type produced.
type listOutcome struct {
	rt    resourceType
	items []*unstructured.Unstructured
	err   error
	// answered is set when the server answered a page.
	answered bool
	// served is set when a 404 is a failure: something shows that the server has
	// the type, or discovery could not say.
	served bool
	// unconfirmed is why discovery could not say, when that is all that makes a
	// 404 a failure.
	unconfirmed error
	// absent is set when discovery shows that the server does not have the type
	// that it refused.
	absent bool
}

// expectedRefusal reports whether o is the refusal that a user limited to a
// namespace meets: such a user cannot list at cluster scope. After an answered
// page it is not expected, because what that page held is lost.
func (o listOutcome) expectedRefusal(namespace string) bool {
	return apierrors.IsForbidden(o.err) && o.rt.namespaceSubjects && namespace != "" && !o.answered
}

// listTypes lists the types that apply to the mode, the first of the table
// alone, then the rest and those that discovery finds at once. The outcomes are
// in table order, followed by the found types.
//
// Fetch has checked opts, so from here on an empty namespace means all
// namespaces.
func listTypes(ctx context.Context, conn Connection, opts Options) ([]listOutcome, lookup) {
	list := func(o *listOutcome) {
		o.items, o.answered, o.err = fetchResourceType(ctx, conn.Client, o.rt, opts.Namespace)
		o.served = o.served || o.answered
	}
	outcomes := outcomesFor(supportedResources, opts.Namespace)
	list(&outcomes[0])
	if failsEveryList(outcomes[0].err) {
		return outcomes[:1], lookup{}
	}

	found := lookUp(ctx, conn.discovery, opts.Kinds)
	for _, o := range outcomesFor(found.types, opts.Namespace) {
		o.served = true // discovery lists it
		outcomes = append(outcomes, o)
	}
	var wg sync.WaitGroup
	for i := 1; i < len(outcomes); i++ {
		o := &outcomes[i]
		wg.Go(func() { list(o) })
	}
	wg.Wait()
	settleUnserved(ctx, conn.discovery, opts.Namespace, found, outcomes, list)
	return outcomes, found
}

// settleUnserved looks into the types that answered 404, or 403: the server
// authorizes before it routes, so a user without a grant is refused what it does
// not have. Discovery is asked only for such an answer, and only when
// Options.Kinds did not have it asked already.
//
// A 404 of a kind that discovery lists is a failure, unless the kind is listed
// only at other versions than the one that was asked for: that type is listed
// again, at the version that the server prefers. A 404 that a failed discovery
// cannot confirm is a failure too, as is one of a kind that no version lists
// while the group has a stale one. A refusal is dropped only when discovery
// shows that the kind is not there.
func settleUnserved(
	ctx context.Context,
	client rest.Interface,
	namespace string,
	found lookup,
	outcomes []listOutcome,
	list func(*listOutcome),
) {
	var wg sync.WaitGroup
	for i := range outcomes {
		o := &outcomes[i]
		notFound := apierrors.IsNotFound(o.err)
		refused := apierrors.IsForbidden(o.err) && !o.expectedRefusal(namespace)
		if o.served || !notFound && !refused {
			continue
		}
		if !found.asked {
			found.asked = true
			found.groups, found.err = groupsToCheck(ctx, client)
		}
		if found.err != nil {
			if notFound && !saysNothing(found.err) {
				o.served, o.unconfirmed = true, found.err
			}
			continue
		}
		served := servedTypes(found.groups, []schema.GroupKind{o.rt.groupKind()})
		if len(served) == 0 {
			// A stale group may hold what it does not list.
			stale := len(staleVersions(found.groups, o.rt.gvr.Group)) > 0
			o.served = notFound && stale
			o.absent = refused && !stale
			continue
		}
		if refused {
			continue
		}
		o.served = true
		if !servesVersion(found.groups, o.rt) {
			// The scope and namespaceSubjects stay those of the table.
			o.rt.gvr = served[0].gvr
			slog.Debug("Listing at the served version", "gvr", o.rt.gvr.String())
			wg.Go(func() { list(o) })
		}
	}
	wg.Wait()
}

// outcomesFor holds a place for each of types that the mode lists.
func outcomesFor(types []resourceType, namespace string) []listOutcome {
	var outcomes []listOutcome
	for _, rt := range types {
		if rt.clusterScoped && namespace != "" && !rt.namespaceSubjects {
			continue
		}
		// Every server has the core group.
		outcomes = append(outcomes, listOutcome{rt: rt, served: rt.gvr.Group == ""})
	}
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

// listSummary tallies the outcome of every list call so Fetch can
// decide whether a partial graph is still worth returning.
type listSummary struct {
	failed []listFailure
}

// listFailure is held back until the outcome is known: per-type skips are only
// useful when the rest of the graph is returned.
type listFailure struct {
	rt  resourceType
	err error
	// unconfirmed is that of listOutcome.
	unconfirmed error
}

func (s *listSummary) record(o listOutcome, namespace string) {
	rt, err := o.rt, o.err
	switch {
	case o.absent || apierrors.IsNotFound(err) && !o.served:
		slog.Debug("Resource type not served", "gvr", rt.gvr.String())
	case o.expectedRefusal(namespace):
		slog.Debug(fmt.Sprintf(
			"Cannot list %s at cluster scope; cluster-level grants to this namespace's ServiceAccounts are not shown",
			rt.gvr.Resource,
		), "gvr", rt.gvr.String())
	default:
		s.failed = append(s.failed, listFailure{rt: rt, err: err, unconfirmed: o.unconfirmed})
	}
}

// reason is the short form of why the type could not be listed.
func (f listFailure) reason() string {
	if errors.Is(f.err, errNoAggregatedDiscovery) {
		return reasonUnsupported
	}
	if errors.Is(f.err, errUndecodable) {
		return reasonUnreadable
	}
	if apierrors.IsForbidden(f.err) {
		return reasonForbidden
	}
	var status apierrors.APIStatus
	if !errors.As(f.err, &status) {
		return reasonUnreachable
	}
	return strconv.Itoa(int(status.Status().Code))
}

// cause is the error to report for the failure, as Skipped.Err describes it.
func (f listFailure) cause() error {
	if apierrors.IsForbidden(f.err) {
		return nil
	}
	err := f.err
	if urlErr, ok := errors.AsType[*url.Error](err); ok {
		err = urlErr.Err
	}
	err = onOneLine(err)
	if f.unconfirmed != nil {
		discovery := listFailure{err: f.unconfirmed}
		// Not wrapped: the helpers that read err must find the list's error only.
		return fmt.Errorf("%w; whether the server has it is unknown, as discovery failed (%s): %v",
			err, discovery.reason(), discovery.cause())
	}
	return err
}

func (s *listSummary) finish(listed int) ([]Skipped, error) {
	// A run that lists nothing has a failure: the core group is never quiet.
	if listed == 0 && len(s.failed) > 0 {
		return nil, s.totalFailure()
	}

	var skipped []Skipped
	for _, f := range s.failed {
		skipped = append(skipped, Skipped{
			Kind:     f.rt.groupKind(),
			Resource: f.rt.gvr.GroupResource(),
			Reason:   f.reason(),
			Err:      f.cause(),
		})
	}
	return skipped, nil
}

// totalFailure is the error for a run that listed nothing. An answer of any kind
// shows the server was reached, so it wins over transport failures.
func (s *listSummary) totalFailure() error {
	for _, f := range s.failed {
		if answered(f.err) {
			return fmt.Errorf("failed to list any resource type (%d failed): failed to list %s: %w",
				len(s.failed), printable.Text(f.rt.gvr.Resource), f.err)
		}
	}
	return unreachableError(s.failed[0].err)
}

func answered(err error) bool {
	var status apierrors.APIStatus
	return errors.As(err, &status) || errors.Is(err, errUndecodable)
}

// unreachableError reduces a transport failure (refused, DNS, TLS, timeout) to
// a short message; the raw error repeats the full request URL.
func unreachableError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return fmt.Errorf("cannot reach API server: %w", onOneLine(err))
	}
	cause := keepingInstallAdvice(urlErr.Err)
	if u, parseErr := url.Parse(urlErr.URL); parseErr == nil && u.Host != "" {
		// A redirect makes the host the server's to choose.
		return fmt.Errorf("cannot reach API server %s: %w", printable.Text(u.Host), cause)
	}
	return fmt.Errorf("cannot reach API server: %w", cause)
}

// fetchResourceType returns every object of one type. The pager falls back to a
// full list when a continue token expires between pages. answered is set when the
// server answered a page, which a later failure does not undo.
func fetchResourceType(
	ctx context.Context,
	client dynamic.Interface,
	rt resourceType,
	namespace string,
) (items []*unstructured.Unstructured, answered bool, err error) {
	resource := client.Resource(rt.gvr)
	var ri dynamic.ResourceInterface = resource
	if namespace != "" && !rt.clusterScoped {
		ri = resource.Namespace(namespace)
	}

	page := func(ctx context.Context, opts metav1.ListOptions) (runtime.Object, error) {
		list, err := ri.List(ctx, opts)
		answered = answered || err == nil
		return list, err
	}
	list, _, err := pager.New(page).List(ctx, metav1.ListOptions{Limit: listPageSize})
	if err != nil {
		return nil, answered, withoutAnswer(err, 0)
	}

	err = meta.EachListItem(list, func(o runtime.Object) error {
		item := o.(*unstructured.Unstructured)
		if rt.namespaceSubjects && namespace != "" && !grantsToNamespace(item, namespace) {
			return nil
		}
		items = append(items, item)
		return nil
	})
	return items, answered, err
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
