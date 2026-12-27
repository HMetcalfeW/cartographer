package cluster

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

const (
	discoveryListKind = "APIGroupDiscoveryList"

	// discoveryAccept asks for the aggregated format, which holds every group,
	// version and resource in one document. Kubernetes 1.27 to 1.29 have it as
	// v2beta1, which reads the same. A server without it then answers in the
	// older format instead of refusing.
	discoveryAccept = "application/json;g=apidiscovery.k8s.io;v=v2;as=" + discoveryListKind +
		",application/json;g=apidiscovery.k8s.io;v=v2beta1;as=" + discoveryListKind +
		",application/json"

	scopeCluster = "Cluster"
	verbList     = "list"
	// freshnessStale marks a group version that the aggregated discovery could
	// not read from the server that has it.
	freshnessStale = "Stale"
)

var (
	// discoveryPaths serve the core group and every other group.
	discoveryPaths = []string{"/api", "/apis"}

	errNoAggregatedDiscovery = errors.New("no aggregated discovery, which needs Kubernetes 1.27 or newer")
)

// discoveryList is what is read of an APIGroupDiscoveryList. client-go's
// discovery package decodes it too, but brings every built-in API type along.
type discoveryList struct {
	Kind  string           `json:"kind"`
	Items []discoveryGroup `json:"items"`
}

type discoveryGroup struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	// Versions come in the server's order of preference.
	Versions []discoveryVersion `json:"versions"`
}

type discoveryVersion struct {
	Version   string              `json:"version"`
	Freshness string              `json:"freshness"`
	Resources []discoveryResource `json:"resources"`
}

type discoveryResource struct {
	Resource     string `json:"resource"`
	ResponseKind struct {
		Kind string `json:"kind"`
	} `json:"responseKind"`
	Scope string   `json:"scope"`
	Verbs []string `json:"verbs"`
}

// lookup is what discovery made of the kinds that the table does not have.
type lookup struct {
	types []resourceType
	// notLookedUp and failed are Result.NotLookedUp and Result.Discovery.
	notLookedUp []schema.GroupKind
	failed      *Skipped
	// unsearched is Result.Unsearched.
	unsearched *Skipped
	// asked is set when discovery was tried. groups holds its whole answer, and
	// err why there is none.
	asked  bool
	groups []discoveryGroup
	err    error
}

// lookUp finds the resources that serve those of kinds that the table does not
// have. The server is asked only when there is such a kind.
func lookUp(ctx context.Context, client rest.Interface, kinds []schema.GroupKind) lookup {
	wanted := outsideTable(kinds)
	if len(wanted) == 0 {
		return lookup{}
	}
	groups, err := discover(ctx, client)
	if err != nil {
		f := listFailure{err: err}
		skipped := &Skipped{Reason: f.reason(), Err: f.cause()}
		return lookup{asked: true, err: err, notLookedUp: wanted, failed: skipped}
	}
	found := lookup{asked: true, groups: groups, types: servedTypes(groups, wanted)}
	found.notLookedUp, found.failed = behindStale(groups, wanted, found.types)
	found.unsearched = besideStale(groups, wanted, found.types)
	return found
}

// behindStale returns those of wanted that types does not serve and that a stale
// group version may hold, with a Skipped that names those versions. Such a
// version can come without its resources, so a kind that is missing from it
// cannot be told from one that the server does not have.
func behindStale(
	groups []discoveryGroup,
	wanted []schema.GroupKind,
	types []resourceType,
) ([]schema.GroupKind, *Skipped) {
	var (
		kinds    []schema.GroupKind
		versions []string
	)
	for _, want := range wanted {
		if slices.ContainsFunc(types, func(rt resourceType) bool { return namesKind(want, rt.groupKind()) }) {
			continue
		}
		if stale := staleVersions(groups, want.Group); len(stale) > 0 {
			kinds, versions = append(kinds, want), append(versions, stale...)
		}
	}
	if len(kinds) == 0 {
		return nil, nil
	}
	return kinds, staleSkipped(versions, "")
}

// besideStale is for those of wanted that have no group and that types does
// serve: a stale group version of another group may hold them too.
func besideStale(groups []discoveryGroup, wanted []schema.GroupKind, types []resourceType) *Skipped {
	var names, versions []string
	for _, want := range wanted {
		if want.Group != "" {
			continue
		}
		var in []string
		for _, rt := range types {
			if rt.kind == want.Kind {
				in = append(in, rt.gvr.Group)
			}
		}
		if len(in) == 0 {
			continue // behindStale has it
		}
		others := slices.DeleteFunc(slices.Clone(groups), func(g discoveryGroup) bool {
			return slices.Contains(in, g.Metadata.Name)
		})
		if stale := staleVersions(others, ""); len(stale) > 0 {
			names, versions = append(names, want.Kind), append(versions, stale...)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return staleSkipped(versions, ", which was not searched for "+printable.Text(strings.Join(names, ", ")))
}

// staleSkipped names versions, each once, with what follows from them.
func staleSkipped(versions []string, consequence string) *Skipped {
	slices.Sort(versions)
	names := printable.Text(strings.Join(slices.Compact(versions), ", "))
	err := errors.New("the server has no current discovery of " + names + consequence)
	return &Skipped{Reason: reasonStale, Err: err}
}

// staleVersions returns the stale versions of the group of that name, or of
// every group without a name.
func staleVersions(groups []discoveryGroup, name string) []string {
	var versions []string
	for _, group := range groups {
		if name != "" && group.Metadata.Name != name {
			continue
		}
		for _, v := range group.Versions {
			if v.Freshness == freshnessStale {
				versions = append(versions, group.Metadata.Name+"/"+v.Version)
			}
		}
	}
	return versions
}

// groupsToCheck is discovery for a refused or missing type when no kind of
// Options.Kinds asked for it.
func groupsToCheck(ctx context.Context, client rest.Interface) ([]discoveryGroup, error) {
	// A Connection that Connect did not make has no discovery client.
	if client == nil {
		return nil, errNoAggregatedDiscovery
	}
	groups, err := discover(ctx, client)
	if err != nil {
		slog.Debug("Cannot check a refused or missing type, discovery failed", "reason", listFailure{err: err}.reason())
	}
	return groups, err
}

// saysNothing reports whether discovery failed as it does on a server that
// cannot be asked: one that refuses it, or that lacks the aggregated format.
// Such a server's 404 is taken at its word.
func saysNothing(err error) bool {
	return errors.Is(err, errNoAggregatedDiscovery) || apierrors.IsForbidden(err)
}

// outsideTable returns the kinds that name nothing in supportedResources.
func outsideTable(kinds []schema.GroupKind) []schema.GroupKind {
	return slices.DeleteFunc(slices.Clone(kinds), func(want schema.GroupKind) bool {
		return slices.ContainsFunc(supportedResources, func(rt resourceType) bool {
			return namesKind(want, rt.groupKind())
		})
	})
}

// namesKind reports whether want names gk; without a group it names any.
func namesKind(want, gk schema.GroupKind) bool {
	return want.Kind == gk.Kind && (want.Group == "" || want.Group == gk.Group)
}

// discover returns every group that the server serves, the core group included.
func discover(ctx context.Context, client rest.Interface) ([]discoveryGroup, error) {
	var groups []discoveryGroup
	for _, path := range discoveryPaths {
		answer := client.Get().AbsPath(path).SetHeader("Accept", discoveryAccept).Do(ctx)
		body, err := answer.Raw()
		if err != nil {
			var code int
			answer.StatusCode(&code)
			// Raw leaves unread the Status that a failed answer may hold.
			return nil, withoutAnswer(answer.Error(), code)
		}
		var list discoveryList
		if err := json.Unmarshal(body, &list); err != nil {
			return nil, withoutAnswer(err, 0)
		}
		if list.Kind != discoveryListKind {
			return nil, errNoAggregatedDiscovery
		}
		// Without items the document would pass for a server with no groups.
		if list.Items == nil {
			return nil, errUndecodable
		}
		groups = append(groups, list.Items...)
	}
	return groups, nil
}

// servedTypes returns the resource of each wanted kind in each group that it
// names, each once, sorted by group and kind.
func servedTypes(groups []discoveryGroup, wanted []schema.GroupKind) []resourceType {
	var types []resourceType
	found := make(map[schema.GroupKind]bool)
	for _, group := range groups {
		for _, want := range wanted {
			gk := schema.GroupKind{Group: group.Metadata.Name, Kind: want.Kind}
			if !namesKind(want, gk) || found[gk] {
				continue
			}
			if rt, ok := listableType(group, want.Kind); ok {
				found[gk] = true
				types = append(types, rt)
			}
		}
	}
	slices.SortFunc(types, func(a, b resourceType) int {
		x, y := a.groupKind(), b.groupKind()
		return cmp.Or(cmp.Compare(x.Group, y.Group), cmp.Compare(x.Kind, y.Kind))
	})
	return types
}

// servesVersion reports whether discovery lists the kind of rt at its version.
func servesVersion(groups []discoveryGroup, rt resourceType) bool {
	for _, group := range groups {
		if group.Metadata.Name != rt.gvr.Group {
			continue
		}
		for _, v := range group.Versions {
			if v.Version != rt.gvr.Version {
				continue
			}
			group.Versions = []discoveryVersion{v}
			if _, ok := listableType(group, rt.kind); ok {
				return true
			}
		}
	}
	return false
}

// listableType returns the resource of kind in the most preferred version of
// group that lists it. The server converts stored objects to that version, so
// one version holds them all.
func listableType(group discoveryGroup, kind string) (resourceType, bool) {
	for _, version := range group.Versions {
		for _, r := range version.Resources {
			if r.ResponseKind.Kind != kind || !slices.Contains(r.Verbs, verbList) {
				continue
			}
			return resourceType{
				gvr: schema.GroupVersionResource{
					Group:    group.Metadata.Name,
					Version:  version.Version,
					Resource: r.Resource,
				},
				kind:          kind,
				clusterScoped: r.Scope == scopeCluster,
			}, true
		}
	}
	return resourceType{}, false
}

func clusterScopedKinds(types []resourceType) []schema.GroupKind {
	var kinds []schema.GroupKind
	for _, rt := range types {
		if rt.clusterScoped {
			kinds = append(kinds, rt.groupKind())
		}
	}
	return kinds
}
