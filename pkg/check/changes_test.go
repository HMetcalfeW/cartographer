package check_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/check"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

func changeFinding(to, key string) check.Finding {
	return check.Finding{From: "shop/Deployment/api", To: "shop/ConfigMap/" + to, Reason: "env", Key: key}
}

// configMap is the Ref of a ConfigMap of shop.
func configMap(name string) dependency.Ref {
	return dependency.Ref{Kind: "ConfigMap", Namespace: "shop", Name: name}
}

// renamedTo says that Compare paired each ConfigMap cfg-old with cfg-new.
var renamedTo = dependency.Diff{ChangedNodes: []dependency.ChangedNode{{Ref: configMap("cfg-new"), Was: configMap("cfg-old")}}}

// references are the sentences of changes, as Text joins them.
func references(changes []dependency.ReferenceChange) []string {
	var out []string
	for _, c := range changes {
		out = append(out, c.Reference+": "+c.Problem)
	}
	return out
}

func TestChanges(t *testing.T) {
	skip := func(why string, f check.Finding) check.Report {
		return check.Report{Skipped: []check.Skip{{Finding: f, Why: why}}}
	}
	found := func(findings ...check.Finding) check.Report { return check.Report{Findings: findings} }
	gone := changeFinding("gone", "")
	const sentence = "shop/Deployment/api -> shop/ConfigMap/gone (env): not in input"

	tests := []struct {
		name          string
		before, after check.Report
		d             dependency.Diff
		broken, fixed []string
	}{
		{name: "nothing on either side"},
		{name: "new finding", after: found(gone), broken: []string{sentence}},
		{name: "finding on both sides", before: found(gone), after: found(gone)},
		{name: "finding that is gone", before: found(gone), fixed: []string{sentence}},
		{name: "skipped as external before", before: skip("external", gone), after: found(gone)},
		{name: "skipped as optional before", before: skip("optional", gone), after: found(gone), broken: []string{sentence}},
		{name: "skipped as annotated before", before: skip("annotated", gone), after: found(gone), broken: []string{sentence}},
		{name: "skipped as created before", before: skip("created", gone), after: found(gone), broken: []string{sentence}},
		{name: "skipped as external after", before: found(gone), after: skip("external", gone)},
		{name: "skipped as created after", before: found(gone), after: skip("created", gone)},
		{name: "skipped as annotated after", before: found(gone), after: skip("annotated", gone)},
		{name: "skipped as optional after", before: found(gone), after: skip("optional", gone)},
		{
			name:   "skipped after but never found",
			before: skip("annotated", gone), after: skip("annotated", gone),
		},
		{
			name:   "another key of the same object",
			before: found(changeFinding("cfg", "a")), after: found(changeFinding("cfg", "b")),
			broken: []string{`shop/Deployment/api -> shop/ConfigMap/cfg (env): key "b" not in input`},
			fixed:  []string{`shop/Deployment/api -> shop/ConfigMap/cfg (env): key "a" not in input`},
		},
		{
			name:   "a renamed target",
			before: found(changeFinding("cfg-old", "a")), after: found(changeFinding("cfg-new", "a")),
			d: renamedTo,
		},
		{
			name:   "a renamed consumer",
			before: found(check.Finding{From: "shop/ConfigMap/cfg-old", To: "t", Reason: "env"}),
			after:  found(check.Finding{From: "shop/ConfigMap/cfg-new", To: "t", Reason: "env"}),
			d:      renamedTo,
		},
		{
			name:   "an external skip of a renamed target",
			before: skip("external", changeFinding("cfg-old", "")),
			after:  found(changeFinding("cfg-new", "")),
			d:      renamedTo,
		},
		{
			name:   "the old name still used after",
			before: found(),
			after:  found(changeFinding("cfg-old", "")),
			d:      renamedTo,
			broken: []string{"shop/Deployment/api -> shop/ConfigMap/cfg-old (env): not in input"},
		},
		{
			name:   "a fixed finding of a renamed target has its new name",
			before: found(changeFinding("cfg-old", "a")),
			d:      renamedTo,
			fixed:  []string{`shop/Deployment/api -> shop/ConfigMap/cfg-new (env): key "a" not in input`},
		},
		{
			name:   "order of each report",
			before: found(changeFinding("z", ""), changeFinding("a", "")),
			after:  found(changeFinding("y", ""), changeFinding("b", "")),
			broken: []string{
				"shop/Deployment/api -> shop/ConfigMap/y (env): not in input",
				"shop/Deployment/api -> shop/ConfigMap/b (env): not in input",
			},
			fixed: []string{
				"shop/Deployment/api -> shop/ConfigMap/z (env): not in input",
				"shop/Deployment/api -> shop/ConfigMap/a (env): not in input",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := check.Changes(tt.before, tt.after, tt.after, tt.d)

			assert.Equal(t, tt.broken, references(broken))
			assert.Equal(t, tt.fixed, references(fixed))
		})
	}
}

// entry is what check -o json writes for the only finding of r.
func entry(t *testing.T, r check.Report) string {
	t.Helper()
	var doc struct {
		Findings []json.RawMessage `json:"findings"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.JSON()), &doc))
	require.Len(t, doc.Findings, 1)
	return string(doc.Findings[0])
}

func TestChanges_Entry(t *testing.T) {
	report := check.Report{
		Findings: []check.Finding{changeFinding("cfg", "a")},
		Sources: map[string]parser.Source{
			"shop/Deployment/api": {File: "app.yaml", Line: 7, Template: "chart/templates/api.yaml"},
		},
	}

	t.Run("broken has the location of after", func(t *testing.T) {
		before := check.Report{Sources: map[string]parser.Source{"shop/Deployment/api": {File: "old.yaml", Line: 1}}}
		broken, fixed := check.Changes(before, report, report, dependency.Diff{})

		assert.Empty(t, fixed)
		require.Len(t, broken, 1)
		assert.Equal(t, "at app.yaml:7 (chart/templates/api.yaml)", broken[0].Location)
		data, err := json.Marshal(broken[0].JSON)
		require.NoError(t, err)
		assert.JSONEq(t, entry(t, report), string(data))
	})

	t.Run("fixed has no location", func(t *testing.T) {
		broken, fixed := check.Changes(report, check.Report{Sources: report.Sources}, check.Report{}, dependency.Diff{})

		assert.Empty(t, broken)
		require.Len(t, fixed, 1)
		assert.Empty(t, fixed[0].Location)
		data, err := json.Marshal(fixed[0].JSON)
		require.NoError(t, err)
		assert.JSONEq(t, `{"from":"shop/Deployment/api","to":"shop/ConfigMap/cfg","reason":"env","key":"a"}`,
			string(data))
	})
}

func TestChanges_Printable(t *testing.T) {
	after := check.Report{
		Findings: []check.Finding{{From: "shop/Deployment/a\n! x", To: "shop/Secret/s\x1b[2J", Reason: "env", Key: "k: v\r"}},
		Sources:  map[string]parser.Source{"shop/Deployment/a\n! x": {File: "f\n.yaml", Line: 2}},
	}

	broken, _ := check.Changes(check.Report{}, after, after, dependency.Diff{})

	require.Len(t, broken, 1)
	assert.Equal(t, `shop/Deployment/a\n! x -> shop/Secret/s\x1b[2J (env)`, broken[0].Reference)
	assert.Equal(t, `key "k: v\r" not in input`, broken[0].Problem)
	assert.Equal(t, `at f\n.yaml:2`, broken[0].Location)
	assert.NotContains(t, strings.Join(references(broken), ""), "\n")
}

func TestChanges_Parts(t *testing.T) {
	const reference = "shop/Deployment/api -> shop/ConfigMap/cfg (env)"
	whole := changeFinding("cfg", "")
	for name, part := range map[string]check.Finding{
		"key":     changeFinding("cfg", "a"),
		"port":    {From: whole.From, To: whole.To, Reason: whole.Reason, Port: "http"},
		"section": {From: whole.From, To: whole.To, Reason: whole.Reason, Section: "https"},
	} {
		found := func(f check.Finding) check.Report { return check.Report{Findings: []check.Finding{f}} }
		skip := func(why string, f check.Finding) check.Report {
			return check.Report{Skipped: []check.Skip{{Finding: f, Why: why}}}
		}
		changes := func(before, after check.Report) (broken, fixed []string) {
			b, f := check.Changes(before, after, after, dependency.Diff{})
			return references(b), references(f)
		}
		t.Run(name, func(t *testing.T) {
			t.Run("the object goes too", func(t *testing.T) {
				broken, fixed := changes(found(part), found(whole))

				assert.Equal(t, []string{reference + ": not in input"}, broken)
				assert.Empty(t, fixed)
			})

			for _, why := range []string{"annotated", "created", "external", "optional"} {
				t.Run("the object goes and is skipped as "+why, func(t *testing.T) {
					broken, fixed := changes(found(part), skip(why, whole))

					assert.Empty(t, broken)
					assert.Empty(t, fixed)
				})
			}

			t.Run("the object was missing and lacks the part", func(t *testing.T) {
				broken, fixed := changes(found(whole), found(part))

				assert.Empty(t, broken)
				assert.Empty(t, fixed)
			})

			for _, why := range []string{"annotated", "assumed", "created"} {
				t.Run("the object was missing and its part is skipped as "+why, func(t *testing.T) {
					broken, fixed := changes(found(whole), skip(why, part))

					assert.Empty(t, broken)
					assert.Empty(t, fixed)
				})
			}

			t.Run("the object was external and lacks the part", func(t *testing.T) {
				broken, fixed := changes(skip("external", whole), found(part))

				assert.Len(t, broken, 1)
				assert.Empty(t, fixed)
			})

			t.Run("the part is added", func(t *testing.T) {
				broken, fixed := changes(found(part), check.Report{})

				assert.Empty(t, broken)
				assert.Len(t, fixed, 1)
			})
		})
	}
}

func TestChanges_RemovedExternal(t *testing.T) {
	class := check.Finding{From: "shop/Ingress/web", To: "IngressClass/nginx", Reason: "ingressClassName"}
	ordinary := changeFinding("gone", "")
	ref := dependency.Ref{Group: "networking.k8s.io", Kind: "IngressClass", Name: "nginx"}
	removed := dependency.Diff{RemovedNodes: []dependency.Ref{ref}}
	skipped := func(why string) check.Report {
		return check.Report{
			Findings: []check.Finding{ordinary},
			Skipped:  []check.Skip{{Finding: class, Why: why}},
			Sources:  map[string]parser.Source{"shop/Ingress/web": {File: "new.yaml", Line: 3}},
		}
	}
	reported := check.Report{Findings: []check.Finding{ordinary, class}}
	const first = "shop/Deployment/api -> shop/ConfigMap/gone (env): not in input"
	const second = "shop/Ingress/web -> IngressClass/nginx (ingressClassName): not in input"

	tests := []struct {
		name            string
		after, complete check.Report
		d               dependency.Diff
		broken          []string
	}{
		{"removed, after the findings", skipped("external"), reported, removed, []string{first, second}},
		{"not removed", skipped("external"), reported, dependency.Diff{}, []string{first}},
		{"another escape would take it", skipped("external"), skipped("annotated"), removed, []string{first}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := check.Changes(check.Report{}, tt.after, tt.complete, tt.d)

			assert.Equal(t, tt.broken, references(broken))
			assert.Empty(t, fixed)
		})
	}

	t.Run("entry has the location of after", func(t *testing.T) {
		broken, _ := check.Changes(check.Report{}, skipped("external"), reported, removed)

		require.Len(t, broken, 2)
		assert.Equal(t, "at new.yaml:3", broken[1].Location)
	})
}

// A finding without a protocol stands for every protocol that its own Service
// asks the name under.
func TestChanges_Protocols(t *testing.T) {
	const (
		tcp     = "{port: 53, targetPort: dns}"
		udp     = "{port: 53, protocol: UDP, targetPort: dns}"
		unknown = "{port: 54, protocol: \"${P}\", targetPort: dns}"

		reference = "shop/Service/web -> shop/Pod/web (selector): "
		whole     = reference + "port dns not in input"
		onlyUDP   = reference + "UDP port dns not in input"
	)
	type side struct{ ports, container string }
	const (
		onTCP  = "{containerPort: 53, name: dns}"
		onUDP  = "{containerPort: 53, name: dns, protocol: UDP}"
		onSCTP = "{containerPort: 53, name: dns, protocol: SCTP}"
		none   = "{containerPort: 53, name: other}"
	)
	graph := func(s side) *dependency.Graph {
		return build(t, portService("{selector: {app: web}, ports: ["+s.ports+"]}"),
			portPod("web", "{containers: [{name: c, ports: ["+s.container+"]}]}"))
	}

	tests := []struct {
		name          string
		before, after side
		broken, fixed []string
	}{
		{"UDP was broken, TCP breaks too", side{tcp + ", " + udp, onTCP}, side{tcp + ", " + udp, none},
			[]string{whole}, nil},
		{"the Service starts to ask for UDP", side{tcp, onUDP}, side{tcp + ", " + udp, none},
			[]string{whole}, nil},
		{"the Service stops asking for TCP", side{tcp + ", " + udp, onTCP}, side{udp, none}, nil, nil},
		{"a new UDP port of a missing name", side{udp, none}, side{tcp + ", " + udp, onTCP}, nil, nil},
		{"a missing name, and TCP is no longer asked", side{tcp + ", " + udp, none}, side{udp, onTCP},
			nil, []string{whole}},
		{"a protocol that cannot be told was served", side{udp + ", " + unknown, onTCP},
			side{udp + ", " + unknown, none}, []string{whole}, nil},
		{"only the other protocol is left broken", side{udp, onTCP}, side{udp, onSCTP}, nil, nil},
		{"UDP stays broken", side{tcp + ", " + udp, onTCP}, side{tcp + ", " + udp, onTCP}, nil, nil},
		{"UDP breaks", side{tcp + ", " + udp, onTCP + ", " + onUDP}, side{tcp + ", " + udp, onTCP},
			[]string{onlyUDP}, nil},
		{"the Service starts to ask for UDP as the name comes back for TCP", side{tcp, none},
			side{tcp + ", " + udp, onTCP}, []string{onlyUDP}, []string{whole}},
		{"the Service stops asking for UDP as the name goes", side{tcp + ", " + udp, onTCP}, side{tcp, none},
			[]string{whole}, []string{onlyUDP}},
		{"a protocol that could not be told may have been UDP", side{unknown, none},
			side{udp + ", " + unknown, onTCP}, nil, []string{whole}},
		{"a protocol that cannot be told may still be UDP", side{udp + ", " + unknown, onTCP},
			side{unknown, none}, []string{whole}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, after := graph(tt.before), graph(tt.after)
			report := check.Run(after, check.Options{})

			broken, fixed := check.Changes(check.Run(before, check.Options{}), report, report,
				dependency.Compare(before, after))

			assert.Equal(t, tt.broken, references(broken))
			assert.Equal(t, tt.fixed, references(fixed))
		})
	}
}

// A name may hold what ends the reference in the sentence.
func TestChanges_ColonInName(t *testing.T) {
	f := check.Finding{From: "shop/Deployment/api: v2", To: "shop/ConfigMap/cfg: a", Reason: "env"}
	probe := check.Finding{From: "shop/Deployment/a: b", To: "shop/Deployment/a: b", Reason: "readinessProbe", Port: "p: q"}
	after := check.Report{Findings: []check.Finding{f, probe}}

	broken, _ := check.Changes(check.Report{}, after, after, dependency.Diff{})

	require.Len(t, broken, 2)
	assert.Equal(t, "shop/Deployment/api: v2 -> shop/ConfigMap/cfg: a (env)", broken[0].Reference)
	assert.Equal(t, "not in input", broken[0].Problem)
	assert.Equal(t, "shop/Deployment/a: b (readinessProbe)", broken[1].Reference)
	assert.Equal(t, `port "p: q" not in its container`, broken[1].Problem)
}

func TestChanges_Selected(t *testing.T) {
	service := dependency.Ref{Kind: "Service", Namespace: "shop", Name: "api"}
	workload := func(name string) dependency.Ref {
		return dependency.Ref{Group: "apps", Kind: "Deployment", Namespace: "shop", Name: name}
	}
	port := func(to, reason string) check.Finding {
		return check.Finding{From: service.ID(), To: workload(to).ID(), Reason: reason, Port: "http"}
	}
	key := check.Finding{From: service.ID(), To: workload("a").ID(), Reason: "env", Key: "k"}
	found := func(f check.Finding) check.Report { return check.Report{Findings: []check.Finding{f}} }
	skipped := func(f check.Finding) check.Report {
		return check.Report{Skipped: []check.Skip{{Finding: f, Why: "annotated"}}}
	}
	unlinked := func(reason string, removed ...dependency.Ref) dependency.Diff {
		return dependency.Diff{
			RemovedNodes: removed,
			RemovedLinks: []dependency.Link{{From: service, To: workload("a"), Reason: reason}},
		}
	}

	tests := []struct {
		name          string
		before, after check.Report
		d             dependency.Diff
		broken, fixed int
	}{
		{name: "another object is named", before: found(port("a", "selector")), after: found(port("b", "selector"))},
		{name: "another object is named by a skip", before: found(port("a", "selector")),
			after: skipped(port("b", "selector"))},
		{name: "another object of a name", before: found(port("a", "ingressBackend")),
			after: found(port("b", "ingressBackend")), broken: 1, fixed: 1},
		{name: "the link stays", before: found(port("a", "selector")), fixed: 1},
		{name: "the link goes", before: found(port("a", "selector")), d: unlinked("selector")},
		{name: "the link goes with its From", before: found(port("a", "selector")),
			d: unlinked("selector", service), fixed: 1},
		{name: "the link of a port by name goes", before: found(port("a", "ingressBackend")),
			d: unlinked("ingressBackend"), fixed: 1},
		{name: "the link of a key goes", before: found(key), d: unlinked("env"), fixed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			broken, fixed := check.Changes(tt.before, tt.after, tt.after, tt.d)

			assert.Len(t, broken, tt.broken)
			assert.Len(t, fixed, tt.fixed)
		})
	}
}
