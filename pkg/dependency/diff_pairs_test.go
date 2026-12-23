package dependency_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/HMetcalfeW/cartographer/pkg/dependency"
)

const (
	oldHash = "4d7m6k5b42"
	newHash = "db69mc56tf"
)

// shopObject is a manifest in namespace shop. meta continues its metadata, and
// rest follows it.
func shopObject(apiVersion, kind, name, meta, rest string) string {
	return "apiVersion: " + apiVersion + "\nkind: " + kind +
		"\nmetadata: {name: " + name + ", namespace: shop" + meta + "}\n" + rest + "\n"
}

func configMap(name string) string { return shopObject("v1", "ConfigMap", name, "", "") }

// consumer is a Deployment whose pod spec is rest.
func consumer(name, rest string) string {
	return shopObject("apps/v1", "Deployment", name, "",
		"spec: {template: {spec: {containers: [{name: c}], "+rest+"}}}")
}

func volumeOf(name string) string { return "volumes: [{name: v, configMap: {name: " + name + "}}]" }

// unwrittenNamespace takes the namespace shop out of a manifest.
func unwrittenNamespace(manifest string) string {
	return strings.Replace(manifest, ", namespace: shop", "", 1)
}

func inBlog(manifest string) string { return strings.Replace(manifest, "shop", "blog", 1) }

// ids writes the resources and links of d, one string each.
func ids(d dependency.Diff) (added, removed, changed, addedLinks, removedLinks []string) {
	for _, r := range d.AddedNodes {
		added = append(added, r.ID())
	}
	for _, r := range d.RemovedNodes {
		removed = append(removed, r.ID())
	}
	for _, n := range d.ChangedNodes {
		changed = append(changed, n.ID())
	}
	link := func(l dependency.Link) string { return l.From.ID() + " -" + l.Reason + "-> " + l.To.ID() }
	for _, l := range d.AddedLinks {
		addedLinks = append(addedLinks, link(l))
	}
	for _, l := range d.RemovedLinks {
		removedLinks = append(removedLinks, link(l))
	}
	return added, removed, changed, addedLinks, removedLinks
}

func TestCompare_HashedPairs(t *testing.T) {
	object := func(kind, name string) string { return shopObject("v1", kind, name, "", "") }
	tests := []struct {
		name          string
		before, after []string
		want          map[string]string
	}{
		{
			name:   "ConfigMap",
			before: []string{object("ConfigMap", "cfg-"+oldHash)},
			after:  []string{object("ConfigMap", "cfg-"+newHash)},
			want:   map[string]string{"shop/ConfigMap/cfg-" + oldHash: "shop/ConfigMap/cfg-" + newHash},
		},
		{
			name:   "Secret with a name prefix",
			before: []string{object("Secret", "prod-db-creds-"+oldHash)},
			after:  []string{object("Secret", "prod-db-creds-"+newHash)},
			want:   map[string]string{"shop/Secret/prod-db-creds-" + oldHash: "shop/Secret/prod-db-creds-" + newHash},
		},
		{
			name:   "every character of the alphabet",
			before: []string{object("ConfigMap", "cfg-2456789bcd")},
			after:  []string{object("ConfigMap", "cfg-fghkmtfghk")},
			want:   map[string]string{"shop/ConfigMap/cfg-2456789bcd": "shop/ConfigMap/cfg-fghkmtfghk"},
		},
		{
			name:   "two bases",
			before: []string{object("ConfigMap", "a-"+oldHash), object("ConfigMap", "b-"+oldHash)},
			after:  []string{object("ConfigMap", "a-"+newHash), object("ConfigMap", "b-"+newHash)},
			want: map[string]string{
				"shop/ConfigMap/a-" + oldHash: "shop/ConfigMap/a-" + newHash,
				"shop/ConfigMap/b-" + oldHash: "shop/ConfigMap/b-" + newHash,
			},
		},
		{
			name:   "another hash of the base stays on both sides",
			before: []string{object("ConfigMap", "cfg-"+oldHash), object("ConfigMap", "cfg-tttttttttt")},
			after:  []string{object("ConfigMap", "cfg-"+newHash), object("ConfigMap", "cfg-tttttttttt")},
		},
		{
			name:   "another hash of the base stays in another namespace",
			before: []string{object("ConfigMap", "cfg-"+oldHash), inBlog(object("ConfigMap", "cfg-tttttttttt"))},
			after:  []string{object("ConfigMap", "cfg-"+newHash), inBlog(object("ConfigMap", "cfg-tttttttttt"))},
			want:   map[string]string{"shop/ConfigMap/cfg-" + oldHash: "shop/ConfigMap/cfg-" + newHash},
		},
		{
			name: "a hash of another base and of another kind stays",
			before: []string{object("ConfigMap", "cfg-"+oldHash),
				object("ConfigMap", "conf-tttttttttt"), object("Secret", "cfg-tttttttttt")},
			after: []string{object("ConfigMap", "cfg-"+newHash),
				object("ConfigMap", "conf-tttttttttt"), object("Secret", "cfg-tttttttttt")},
			want: map[string]string{"shop/ConfigMap/cfg-" + oldHash: "shop/ConfigMap/cfg-" + newHash},
		},
		{
			name: "a user in shop names the old hash of a ConfigMap without a namespace",
			before: []string{unwrittenNamespace(object("ConfigMap", "cfg-"+oldHash)),
				consumer("api", volumeOf("cfg-"+oldHash))},
			after: []string{unwrittenNamespace(object("ConfigMap", "cfg-"+newHash)),
				consumer("api", volumeOf("cfg-"+oldHash))},
		},
		{
			name: "a user without a namespace names the old hash of a ConfigMap in shop",
			before: []string{object("ConfigMap", "cfg-"+oldHash),
				unwrittenNamespace(consumer("api", volumeOf("cfg-"+oldHash)))},
			after: []string{object("ConfigMap", "cfg-"+newHash),
				unwrittenNamespace(consumer("api", volumeOf("cfg-"+oldHash)))},
		},
		{
			name: "the old name is declared and used in another namespace",
			before: []string{object("ConfigMap", "cfg-"+oldHash),
				inBlog(object("ConfigMap", "cfg-"+oldHash)), inBlog(consumer("api", volumeOf("cfg-"+oldHash)))},
			after: []string{object("ConfigMap", "cfg-"+newHash),
				inBlog(object("ConfigMap", "cfg-"+oldHash)), inBlog(consumer("api", volumeOf("cfg-"+oldHash)))},
			want: map[string]string{"shop/ConfigMap/cfg-" + oldHash: "shop/ConfigMap/cfg-" + newHash},
		},
		{
			name:   "a missing Secret of the old name",
			before: []string{object("ConfigMap", "cfg-"+oldHash)},
			after: []string{object("ConfigMap", "cfg-"+newHash),
				consumer("api", "volumes: [{name: v, secret: {secretName: cfg-"+oldHash+"}}]")},
			want: map[string]string{"shop/ConfigMap/cfg-" + oldHash: "shop/ConfigMap/cfg-" + newHash},
		},
		{
			name:   "no hyphen before the hash",
			before: []string{object("ConfigMap", "cfg"+oldHash)},
			after:  []string{object("ConfigMap", "cfg"+newHash)},
		},
		{
			name:   "a hyphen and a hash without a base",
			before: []string{object("ConfigMap", "-"+oldHash)},
			after:  []string{object("ConfigMap", "-"+newHash)},
		},
		{
			name:   "a Deployment is not hashed",
			before: []string{shopObject("apps/v1", "Deployment", "api-"+oldHash, "", "")},
			after:  []string{shopObject("apps/v1", "Deployment", "api-"+newHash, "", "")},
		},
		{
			name:   "a custom ConfigMap is not hashed",
			before: []string{shopObject("example.com/v1", "ConfigMap", "cfg-"+oldHash, "", "")},
			after:  []string{shopObject("example.com/v1", "ConfigMap", "cfg-"+newHash, "", "")},
		},
		{
			name:   "two added with one base",
			before: []string{object("ConfigMap", "cfg-"+oldHash)},
			after:  []string{object("ConfigMap", "cfg-"+newHash), object("ConfigMap", "cfg-tttttttttt")},
		},
		{
			name:   "two removed with one base",
			before: []string{object("ConfigMap", "cfg-"+oldHash), object("ConfigMap", "cfg-tttttttttt")},
			after:  []string{object("ConfigMap", "cfg-"+newHash)},
		},
		{
			name:   "one base in two namespaces",
			before: []string{object("ConfigMap", "cfg-"+oldHash)},
			after:  []string{strings.Replace(object("ConfigMap", "cfg-"+newHash), "shop", "blog", 1)},
		},
		{
			name:   "another kind",
			before: []string{object("ConfigMap", "cfg-"+oldHash)},
			after:  []string{object("Secret", "cfg-"+newHash)},
		},
		{
			name:   "another base",
			before: []string{object("ConfigMap", "cfg-"+oldHash)},
			after:  []string{object("ConfigMap", "conf-"+newHash)},
		},
		{
			name:   "the new side still names the old hash",
			before: []string{object("ConfigMap", "cfg-"+oldHash), consumer("api", volumeOf("cfg-"+oldHash))},
			after:  []string{object("ConfigMap", "cfg-"+newHash), consumer("api", volumeOf("cfg-"+oldHash))},
		},
		{
			name: "one user moved and another still names the old hash",
			before: []string{object("ConfigMap", "cfg-"+oldHash),
				consumer("api", volumeOf("cfg-"+oldHash)), consumer("web", volumeOf("cfg-"+oldHash))},
			after: []string{object("ConfigMap", "cfg-"+newHash),
				consumer("api", volumeOf("cfg-"+newHash)), consumer("web", volumeOf("cfg-"+oldHash))},
		},
		{
			name:   "a name without a hash before",
			before: []string{object("ConfigMap", "cfg")},
			after:  []string{object("ConfigMap", "cfg-"+newHash)},
		},
	}
	for _, suffix := range []string{
		"db69mc56ta", "db69mc56te", "db69mc56t0", "db69mc56t1", "db69mc56t3",
		"db69mc56t", "db69mc56tff", "DB69MC56TF",
	} {
		tests = append(tests, struct {
			name          string
			before, after []string
			want          map[string]string
		}{
			name:   "no hash: " + suffix,
			before: []string{object("ConfigMap", "cfg-"+oldHash)},
			after:  []string{object("ConfigMap", "cfg-"+suffix)},
		})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := compareYAML(t, manifests(tt.before...), manifests(tt.after...))

			want := tt.want
			if want == nil {
				want = map[string]string{}
			}
			assert.Equal(t, want, d.Renamed())

			added, removed, _, _, _ := ids(d)
			var paired []string
			for _, n := range d.ChangedNodes {
				if n.Was != (dependency.Ref{}) {
					paired = append(paired, n.ID())
					assert.Equal(t, n.ID(), want[n.Was.ID()])
				}
			}
			var oldIDs, newIDs []string
			for before, after := range want {
				oldIDs, newIDs = append(oldIDs, before), append(newIDs, after)
			}
			assert.ElementsMatch(t, newIDs, paired)
			for _, id := range oldIDs {
				assert.NotContains(t, removed, id)
			}
			for _, id := range newIDs {
				assert.NotContains(t, added, id)
			}
			if tt.want == nil {
				assert.NotEmpty(t, added)
				assert.NotEmpty(t, removed)
			}
		})
	}
}

func TestCompare_HashedLinks(t *testing.T) {
	before, after := "cfg-"+oldHash, "cfg-"+newHash
	oldID, newID := "shop/ConfigMap/"+before, "shop/ConfigMap/"+after
	envFrom := func(name string) string {
		return consumer("api", "initContainers: [{name: i, envFrom: [{configMapRef: {name: "+name+"}}]}]")
	}
	owned := func(owner, name string) string {
		return shopObject("v1", "Secret", name,
			", ownerReferences: [{apiVersion: v1, kind: ConfigMap, name: "+owner+", uid: u}]", "")
	}

	tests := []struct {
		name                  string
		before, after         []string
		addedLinks, gone      []string
		added, removed, dirty []string
	}{
		{
			name:   "a link to the renamed resource cancels",
			before: []string{configMap(before), consumer("api", volumeOf(before))},
			after:  []string{configMap(after), consumer("api", volumeOf(after))},
			dirty:  []string{newID, "shop/Deployment/api"},
		},
		{
			name:   "a link from the renamed resource cancels",
			before: []string{configMap(before), owned(before, "owned")},
			after:  []string{configMap(after), owned(after, "owned")},
			dirty:  []string{newID},
		},
		{
			name:       "a link whose reason changed too is listed twice",
			before:     []string{configMap(before), consumer("api", volumeOf(before))},
			after:      []string{configMap(after), envFrom(after)},
			addedLinks: []string{"shop/Deployment/api -envFrom-> " + newID},
			gone:       []string{"shop/Deployment/api -volume-> " + oldID},
			dirty:      []string{newID, "shop/Deployment/api"},
		},
		{
			name:       "a new user of the resource adds a link",
			before:     []string{configMap(before)},
			after:      []string{configMap(after), consumer("web", volumeOf(after))},
			addedLinks: []string{"shop/Deployment/web -volume-> " + newID},
			added:      []string{"shop/Deployment/web"},
			dirty:      []string{newID},
		},
		{
			name:    "a user that drops the resource removes a link",
			before:  []string{configMap(before), consumer("web", volumeOf(before))},
			after:   []string{configMap(after)},
			gone:    []string{"shop/Deployment/web -volume-> " + oldID},
			removed: []string{"shop/Deployment/web"},
			dirty:   []string{newID},
		},
		{
			name:    "a user that keeps the old name leaves no pair",
			before:  []string{configMap(before), consumer("web", volumeOf(before))},
			after:   []string{configMap(after), consumer("web", volumeOf(before))},
			added:   []string{newID},
			removed: []string{oldID},
		},
		{
			name: "one user that keeps the old name leaves every link listed",
			before: []string{configMap(before),
				consumer("api", volumeOf(before)), consumer("web", volumeOf(before))},
			after: []string{configMap(after),
				consumer("api", volumeOf(after)), consumer("web", volumeOf(before))},
			addedLinks: []string{"shop/Deployment/api -volume-> " + newID},
			gone:       []string{"shop/Deployment/api -volume-> " + oldID},
			added:      []string{newID},
			removed:    []string{oldID},
			dirty:      []string{"shop/Deployment/api"},
		},
		{
			name:   "a user that named the new one early keeps its link",
			before: []string{configMap(before), consumer("web", volumeOf(after))},
			after:  []string{configMap(after), consumer("web", volumeOf(after))},
			dirty:  []string{newID},
		},
		{
			name: "a user of both names that drops the old one removes its link",
			before: []string{configMap(before), consumer("web", "volumes: ["+
				"{name: a, configMap: {name: "+before+"}}, {name: b, configMap: {name: "+after+"}}]")},
			after: []string{configMap(after), consumer("web", volumeOf(after))},
			gone:  []string{"shop/Deployment/web -volume-> " + oldID},
			dirty: []string{newID, "shop/Deployment/web"},
		},
		{
			name:   "a link between two renamed resources cancels",
			before: []string{configMap(before), owned(before, "owned-"+oldHash)},
			after:  []string{configMap(after), owned(after, "owned-"+newHash)},
			dirty:  []string{newID, "shop/Secret/owned-" + newHash},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := compareYAML(t, manifests(tt.before...), manifests(tt.after...))

			added, removed, changed, addedLinks, removedLinks := ids(d)
			assert.Equal(t, tt.added, added)
			assert.Equal(t, tt.removed, removed)
			assert.Equal(t, tt.dirty, changed)
			assert.Equal(t, tt.addedLinks, orNil(addedLinks))
			assert.Equal(t, tt.gone, orNil(removedLinks))
		})
	}
}

// orNil makes no links nil, however Compare leaves the empty list.
func orNil(links []string) []string {
	if len(links) == 0 {
		return nil
	}
	return links
}

func TestCompare_HashedNeededBy(t *testing.T) {
	uses := func(owner string) string {
		return shopObject("v1", "Secret", "tok-"+newHash,
			", ownerReferences: [{apiVersion: v1, kind: ConfigMap, name: "+owner+", uid: u}]", "")
	}
	d := compareYAML(t,
		manifests(configMap("cfg-"+oldHash), consumer("api", volumeOf("cfg-"+oldHash)),
			shopObject("v1", "Secret", "tok-"+oldHash, "", "")),
		manifests(configMap("cfg-"+newHash), consumer("api", volumeOf("cfg-"+newHash)),
			consumer("web", volumeOf("cfg-"+newHash)), uses("cfg-"+newHash)),
	)

	require.Len(t, d.ChangedNodes, 3)
	cfg := d.ChangedNodes[0]
	require.Equal(t, "shop/ConfigMap/cfg-"+newHash, cfg.ID())
	require.Len(t, cfg.NeededBy, 2)
	assert.Equal(t, "shop/Deployment/api", cfg.NeededBy[0].From.ID())
	assert.True(t, cfg.NeededBy[0].Changed)
	assert.False(t, cfg.NeededBy[0].Added)
	assert.Equal(t, "shop/Deployment/web", cfg.NeededBy[1].From.ID())
	assert.True(t, cfg.NeededBy[1].Added)
	assert.Contains(t, d.Text(), "    needed by shop/Deployment/api (volume), also changed\n")
	assert.Contains(t, d.Text(), "    needed by shop/Deployment/web (volume), added\n")

	// The owner link runs to the Secret, so the renamed Secret needs nothing
	// new, and the renamed ConfigMap that owns it is no dependent of itself.
	tok := d.ChangedNodes[2]
	require.Equal(t, "shop/Secret/tok-"+newHash, tok.ID())
	require.Len(t, tok.NeededBy, 1)
	assert.Equal(t, "shop/ConfigMap/cfg-"+newHash, tok.NeededBy[0].From.ID())
	assert.True(t, tok.NeededBy[0].Changed, "a renamed dependent is changed")
	assert.False(t, tok.NeededBy[0].Added, "a renamed dependent is not added")
}

// A pair is listed even when nothing but the name differs.
func TestCompare_HashedSameContent(t *testing.T) {
	d := compareYAML(t, configMap("cfg-"+oldHash), configMap("cfg-"+newHash))

	assert.False(t, d.Empty())
	assert.Equal(t, "~ resource shop/ConfigMap/cfg-"+newHash+" (was cfg-"+oldHash+")\n"+
		"1 resource changed\n", d.Text())
}

func TestDiff_HashedFormats(t *testing.T) {
	const secretBefore, secretAfter = "cGxhbnRlZC1vbGQ=", "cGxhbnRlZC1uZXc="
	secret := func(name, value string) string {
		return shopObject("v1", "Secret", name, "", "data: {password: "+value+"}")
	}
	d := compareYAML(t, secret("db-"+oldHash, secretBefore), secret("db-"+newHash, secretAfter))
	newID, oldID := "shop/Secret/db-"+newHash, "shop/Secret/db-"+oldHash

	text := d.Text()
	assert.Equal(t, "~ resource "+newID+" (was db-"+oldHash+")\n1 resource changed\n", text)

	doc := d.JSON()
	assert.JSONEq(t, `{"schemaVersion":1,"resources":{"added":[],"removed":[],
		"changed":[{"id":"`+newID+`","was":"`+oldID+`","neededBy":[]}]},
		"links":{"added":[],"removed":[]},"broken":[],"fixed":[]}`, doc)

	markdown := d.Markdown()
	assert.Contains(t, markdown, "### Resources: 0 added, 0 removed, 1 changed · Links: 0 added, 0 removed\n")
	assert.Equal(t, []string{"| ~ resource | `" + newID + "` (was `db-" + oldHash + "`) |  |  |"},
		tableRows(markdown))
	assert.NotContains(t, markdown, "<details>")

	for _, out := range []string{text, doc, markdown} {
		for _, value := range []string{secretBefore, secretAfter, "planted"} {
			assert.NotContains(t, out, value)
		}
	}
}

func TestDiff_HashedUnpairedHaveNoWas(t *testing.T) {
	d := compareYAML(t,
		manifests(shopObject("v1", "ConfigMap", "cfg", "", "data: {a: x}")),
		manifests(shopObject("v1", "ConfigMap", "cfg", "", "data: {a: y}")))

	assert.Empty(t, d.Renamed())
	assert.NotContains(t, d.JSON(), `"was"`)
	assert.NotContains(t, d.Text(), "(was")
	assert.NotContains(t, d.Markdown(), "(was")
}

func TestDiff_HashedHostileNames(t *testing.T) {
	// The base holds what could end a code span or a table cell, or colour a
	// terminal.
	const base = `a\x60b|c\u001b`
	d := compareYAML(t,
		configMap(`"`+base+"-"+oldHash+`"`), configMap(`"`+base+"-"+newHash+`"`))
	require.Len(t, d.Renamed(), 1)

	assert.Contains(t, d.Text(), "(was a`b|c\\x1b-"+oldHash+")\n")
	assert.NotContains(t, d.Text(), "\x1b")
	assert.Contains(t, d.Markdown(), "(was `a\\x60b\\x7cc\\x1b-"+oldHash+"`) |")
	assert.NotContains(t, d.JSON(), "\x1b")
}
