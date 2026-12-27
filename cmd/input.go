package cmd

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/HMetcalfeW/cartographer/internal/printable"
	"github.com/HMetcalfeW/cartographer/pkg/cluster"
	"github.com/HMetcalfeW/cartographer/pkg/dependency"
	"github.com/HMetcalfeW/cartographer/pkg/parser"
)

const (
	defaultNamespace = "default"
	// stdinPath is the PATH that stands for standard input.
	stdinPath = "-"
	stdinName = "stdin"
	noInput   = "no input: give a PATH, pipe manifests on stdin, or use --cluster"
	// notInKind is what no kind holds: an entry with any of it was meant as a
	// glob or a name, or holds a space or tab, as two kinds without a comma do
	// and a config entry, which is not trimmed, may.
	notInKind = "*?[\\/ \t"
)

// inputOptions are the flags of a command that reads manifests or a cluster.
type inputOptions struct {
	cluster, allNamespaces bool
	context, namespace     string
	// exclude is nil unless --exclude was given.
	exclude []string
	refs    []string
	// kinds are those that the rules of refs name, which a cluster read looks up.
	kinds []schema.GroupKind
	// asFound reads a file as a folder reads one that it finds, so that a shell
	// glob such as k8s/*.yaml works.
	asFound bool
}

func (o *inputOptions) addFlags(cmd *cobra.Command) {
	o.addClusterFlags(cmd)
	o.addObjectFlags(cmd, "Namespace to read with --cluster; otherwise the namespace of objects that name none")
}

func (o *inputOptions) addClusterFlags(cmd *cobra.Command) {
	fs := cmd.Flags()
	fs.BoolVar(&o.cluster, "cluster", false, "Read resources from a live Kubernetes cluster")
	fs.BoolVarP(&o.allNamespaces, "all-namespaces", "A", false, "Read all namespaces (requires --cluster)")
	fs.StringVar(&o.context, "context", "", "Kubeconfig context to read (requires --cluster)")
}

// addObjectFlags adds the flags that apply to objects from any source.
func (o *inputOptions) addObjectFlags(cmd *cobra.Command, namespaceUsage string) {
	fs := cmd.Flags()
	fs.StringVarP(&o.namespace, "namespace", "n", "", namespaceUsage)
	// Not a StringSlice, which reads one CSV record and so drops every line of a
	// value after the first.
	fs.StringArrayVar(&o.exclude, "exclude", nil,
		"Leave out these `entries` (Kind, Kind.group or [namespace/]Kind/name globs); replaces "+
			"the config's exclude keys and the default, which hides Pods and ReplicaSets that "+
			"belong to another object ('' leaves out nothing)")
	fs.StringArrayVar(&o.refs, "refs", nil,
		"Kustomize configuration `file` whose nameReference list adds references, such as those of "+
			"custom resources; repeatable")
}

// validate rejects flags that do not go with each other or with paths.
func (o *inputOptions) validate(paths ...string) error {
	named := slices.ContainsFunc(paths, func(path string) bool { return path != "" })
	stdin := slices.Index(paths, stdinPath)
	switch {
	case o.cluster && named:
		return usagef("--cluster and PATH are mutually exclusive")
	case stdin >= 0 && slices.Contains(paths[stdin+1:], stdinPath):
		return usagef("only one input can be stdin")
	case o.allNamespaces && !o.cluster:
		return usagef("--all-namespaces can only be used with --cluster")
	case o.context != "" && !o.cluster:
		return usagef("--context can only be used with --cluster")
	case o.allNamespaces && o.namespace != "":
		return usagef("--namespace and --all-namespaces cannot be used together")
	}
	if _, err := parseExclude(o.exclude); err != nil {
		return usagef("--exclude: %w", err)
	}
	for _, file := range o.refs {
		switch file {
		case "":
			return usagef("--refs is empty")
		case stdinPath:
			return usagef("--refs takes a file, not stdin")
		}
	}
	return nil
}

// load reads the objects that path and the flags name. An input that is returned
// with an error holds the notices that may explain it.
func (o *inputOptions) load(ctx context.Context, cfg config, stdin io.Reader, path string) (*input, error) {
	exclude, err := o.exclusions(cfg.Exclude)
	if err != nil {
		return nil, err
	}
	in := &input{
		defaultNamespace: cmp.Or(o.namespace, defaultNamespace),
		namespaceGiven:   !o.cluster && o.namespace != "",
		exclude:          exclude,
		files:            slices.Concat(cfg.files, o.refs),
	}

	switch {
	case o.cluster:
		err = o.readCluster(ctx, cfg.Cluster, in)
	case path == "" && isTerminal(stdin):
		err = usagef(noInput)
	case path == "" || path == stdinPath:
		in.files = append(in.files, "")
		err = in.readStdin(stdin)
	default:
		in.files = append(in.files, path)
		err = in.readPath(path, o.asFound)
	}
	return in, err
}

// read loads the config, the files of --refs and then the input at each of
// paths, and prints what each one lacks unless --quiet is given.
func (o *inputOptions) read(cmd *cobra.Command, global *globalOptions, paths ...string) ([]*input, error) {
	cfg, err := loadConfig(global.config)
	if err != nil {
		return nil, err
	}
	rules, err := loadRules(o.refs)
	if err != nil {
		return nil, err
	}
	o.kinds = dependency.RuleKinds(rules)
	inputs := make([]*input, len(paths))
	for i, path := range paths {
		in, err := o.load(cmd.Context(), cfg, cmd.InOrStdin(), path)
		if in != nil {
			in.useRules(rules)
			printNotices(cmd, global, in.notices)
		}
		if err != nil {
			return nil, err
		}
		inputs[i] = in
	}
	return inputs, nil
}

// readAll is read for paths whose objects are one input. Without any, that is
// stdin or the cluster.
func (o *inputOptions) readAll(cmd *cobra.Command, global *globalOptions, paths []string) (*input, error) {
	if len(paths) == 0 {
		paths = []string{""}
	}
	o.asFound = len(paths) > 1
	inputs, err := o.read(cmd, global, paths...)
	if err != nil {
		return nil, err
	}
	return merge(inputs)
}

// merge makes one input of several, in their order. The same options gave each
// its namespace, exclusions and rules.
func merge(inputs []*input) (*input, error) {
	in := inputs[0]
	if len(inputs) == 1 {
		return in, nil
	}
	for _, next := range inputs[1:] {
		in.objs = append(in.objs, next.objs...)
		maps.Copy(in.sources, next.sources)
		in.files = append(in.files, next.files...)
		in.notices = append(in.notices, next.notices...)
	}
	if len(in.objs) == 0 {
		return nil, errors.New("no Kubernetes objects in any input")
	}
	in.title = fmt.Sprintf("%s and %d more", in.title, len(inputs)-1)
	return in, nil
}

// loadRules reads the files of --refs. Their rules apply in the order given.
func loadRules(files []string) ([]dependency.Rule, error) {
	var rules []dependency.Rule
	for _, file := range files {
		loaded, err := readRefs(file)
		if err != nil {
			return nil, fmt.Errorf("--refs %q: %w", file, err)
		}
		rules = append(rules, loaded...)
	}
	return rules, nil
}

// readRefs reads one file of --refs.
func readRefs(file string) ([]dependency.Rule, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, withoutPath(err)
	}
	return dependency.LoadRules(bytes.NewReader(data))
}

// withoutPath is for a message that names the file itself: a PathError would
// print the path a second time.
func withoutPath(err error) error {
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return pathErr.Err
	}
	return err
}

// useRules gives in the rules of --refs, with a notice for those that have
// nothing to apply to because a cluster read does not list their source.
func (in *input) useRules(rules []dependency.Rule) {
	in.rules = rules
	if in.listed == nil {
		return
	}
	if unread := dependency.SourcesOutside(rules, in.listed); len(unread) > 0 {
		in.notices = append(in.notices, "--cluster did not read "+strings.Join(unread, ", ")+
			", so the --refs rules for these kinds do nothing")
	}
}

// exclusions are those of --exclude, which replaces both config keys, or else
// those of the config.
func (o *inputOptions) exclusions(cfg excludeConfig) (exclusions, error) {
	if o.exclude != nil {
		return parseExclude(o.exclude)
	}
	patterns, err := cfg.parse()
	if err != nil {
		return exclusions{}, err
	}
	// An empty list turns the default off; only an absent or null key is nil.
	return exclusions{kinds: cfg.Kinds, patterns: patterns, owned: cfg.Kinds == nil}, nil
}

func (o *inputOptions) readCluster(ctx context.Context, cfg clusterConfig, in *input) error {
	conn, err := cluster.Connect(cfg.Kubeconfig, cmp.Or(o.context, cfg.Context))
	if err != nil {
		return fmt.Errorf("failed to create cluster client: %w", err)
	}
	// Not by loading the kubeconfig again: a pipe gives its content once.
	in.files = append(in.files, conn.Files...)

	opts := cluster.Options{AllNamespaces: o.allNamespaces, Kinds: o.kinds}
	source := "the cluster"
	if !o.allNamespaces {
		opts.Namespace = cmp.Or(o.namespace, conn.Namespace, defaultNamespace)
		source = "namespace " + opts.Namespace
		in.defaultNamespace = opts.Namespace
	}

	result, err := cluster.Fetch(ctx, conn, opts)
	if err != nil {
		return fmt.Errorf("failed to fetch cluster resources: %w", err)
	}
	in.title, in.objs, in.listed = conn.Context, result.Objects, result.Listed
	in.unlisted = unlistedKinds(result)
	in.clusterScoped = result.ClusterScoped
	if err := in.noteUnread(result); err != nil {
		return err
	}
	if len(in.objs) == 0 {
		return fmt.Errorf("no Kubernetes objects in %s", source)
	}
	return nil
}

// noteUnread gives in a notice for what a cluster read left out and may leave
// out: a refusal, which a user limited to a namespace meets, and a kind that
// --exclude or the config names. Any other kind that was not read is an error,
// so that half a cluster is never taken for the whole. --quiet hides the notices
// and not the error.
func (in *input) noteUnread(result cluster.Result) error {
	var (
		failed []string
		unread []string // the kinds to exclude, to run without them
		// ungrouped are those that a group would limit to groups that are not stale.
		ungrouped []string
	)
	note := func(line string, s cluster.Skipped, kinds ...schema.GroupKind) {
		kinds = slices.DeleteFunc(slices.Clone(kinds), in.exclude.ofKind)
		if s.Forbidden() || len(kinds) == 0 {
			in.notices = append(in.notices, line)
			return
		}
		failed = append(failed, "\t"+printable.Text(line))
		unread = append(unread, kindNames(kinds)...)
	}
	if d := result.Discovery; d != nil {
		line := skipNotice("discovery", *d) + ", so --cluster did not read " +
			strings.Join(kindNames(result.NotLookedUp), ", ")
		note(line, *d, result.NotLookedUp...)
		if d.Stale() {
			ungrouped = ungroupedKinds(result.NotLookedUp, in.exclude)
		}
	}
	if u := result.Unsearched; u != nil {
		in.notices = append(in.notices, skipNotice("discovery", *u))
	}
	for _, s := range result.Skipped {
		note(skipNotice(s.Resource.String(), s), s, s.Kind)
	}
	if len(failed) == 0 {
		return nil
	}
	hint := ""
	if len(ungrouped) > 0 {
		hint = "\nOr give " + printable.Text(strings.Join(ungrouped, ", ")) +
			" its group in the --refs file, so that no other group is looked at for it"
	}
	return fmt.Errorf("failed to read the cluster in full, so nothing is written:\n%s\n"+
		"To run without a kind, name it in --exclude or in the config's exclude.kinds, as in --exclude %s%s",
		strings.Join(failed, "\n"), printable.Text(strings.Join(unread, ",")), hint)
}

// ungroupedKinds returns those of kinds that have no group and that exclude does
// not leave out.
func ungroupedKinds(kinds []schema.GroupKind, exclude exclusions) []string {
	var names []string
	for _, gk := range kinds {
		if gk.Group == "" && !exclude.ofKind(gk) {
			names = append(names, gk.Kind)
		}
	}
	return names
}

// kindNames writes each of kinds as --exclude takes it.
func kindNames(kinds []schema.GroupKind) []string {
	names := make([]string, len(kinds))
	for i, gk := range kinds {
		names[i] = gk.String()
	}
	return names
}

// unlistedKinds returns the kinds that the server has and whose objects were not
// all listed: those that failed, and the cluster-scoped ones that the mode leaves
// out.
func unlistedKinds(result cluster.Result) []schema.GroupKind {
	var kinds []schema.GroupKind
	for _, s := range result.Skipped {
		kinds = append(kinds, s.Kind)
	}
	for _, gk := range result.ClusterScoped {
		if !slices.Contains(result.Listed, gk) {
			kinds = append(kinds, gk)
		}
	}
	return kinds
}

// skipNotice says why what was not read.
func skipNotice(what string, s cluster.Skipped) string {
	if s.Err == nil {
		return what + ": " + s.Reason
	}
	message := s.Err.Error()
	// An answer without a Status is reported by its code, which is the reason.
	if message == s.Reason || strings.HasPrefix(message, s.Reason+" ") {
		return what + ": " + message
	}
	return what + ": " + s.Reason + ": " + message
}

// input is what was read, and how to draw it.
type input struct {
	objs []*unstructured.Unstructured // not filtered
	// sources says where each of objs is declared. A cluster read has none.
	sources parser.Sources
	// files are what the run read for this input besides the files of sources:
	// the config, the --refs files and the PATH, "" for stdin, or the kubeconfig
	// files and those that they name. Some of them may have held no object.
	files []string
	// title is the file or directory base name, "stdin", or the context name,
	// and counts the other paths when there are several.
	title   string
	notices []string
	listed  []schema.GroupKind // nil for files: every kind counts as read
	// unlisted holds the kinds that a cluster has and were not listed in full.
	unlisted []schema.GroupKind
	// clusterScoped holds the custom kinds that a cluster has without a
	// namespace.
	clusterScoped []schema.GroupKind

	defaultNamespace string
	// namespaceGiven is set when -n says where the objects of files are that
	// name no namespace.
	namespaceGiven bool
	exclude        exclusions
	rules          []dependency.Rule
	// scopeFrom holds objects of another input whose CRDs count for this one.
	// Set it before the graph is built.
	scopeFrom []*unstructured.Unstructured

	full *dependency.Graph // set by fullGraph
}

// graph is the dependency graph without what is excluded. Names are matched
// after references are resolved, so an excluded object does not come back as
// one that the input lacks.
func (in *input) graph() *dependency.Graph {
	g := in.fullGraph()
	return g.Without(func(n dependency.Node) bool { return in.excluded(g, n.Ref) })
}

// fullGraph is the dependency graph of everything that was read. It is built
// once, because Build logs a warning for each malformed object.
func (in *input) fullGraph() *dependency.Graph {
	if in.full == nil {
		in.full = dependency.Build(in.objs, dependency.Options{
			DefaultNamespace: in.defaultNamespace,
			NamespaceGiven:   in.namespaceGiven,
			Rules:            in.rules,
			ScopeFrom:        in.scopeFrom,
			ClusterScoped:    in.clusterScoped,
			FromCluster:      in.listed != nil,
		})
	}
	return in.full
}

// excluded reports whether graph leaves out r, a node of g.
func (in *input) excluded(g *dependency.Graph, r dependency.Ref) bool {
	return in.exclude.matches(r, g.Object(r))
}

// mustMatch is matching in g, a graph of in, with an error when nothing does.
// option is the flag that gave the pattern, with a space after it, or empty for
// an argument.
func mustMatch(in *input, g *dependency.Graph, p dependency.Pattern, option string) ([]dependency.Ref, error) {
	if refs := matching(g, p); len(refs) > 0 {
		return refs, nil
	}

	entry := p.String()
	err := fmt.Errorf("%s%s: no resource matches", option, entry)
	// Someone who copies the name of a Pod from kubectl must learn that it is
	// there, and hidden.
	if len(matching(in.fullGraph(), p)) > 0 {
		return nil, fmt.Errorf("%w; what it matches is excluded by --exclude, the config or the default "+
			"(--exclude '' excludes nothing)", err)
	}
	// "Kind" alone is read as a name, and "namespace/Kind" as a kind and a name,
	// so show how to write the kind. ParsePattern rejects a fourth part.
	if kind, parseErr := dependency.ParsePattern(entry + "/*"); parseErr == nil && len(matching(g, kind)) > 0 {
		err = fmt.Errorf("%w; for the kind, write %s'%s/*'", err, option, entry)
	}
	return nil, err
}

func matching(g *dependency.Graph, p dependency.Pattern) []dependency.Ref {
	var refs []dependency.Ref
	for _, n := range g.Nodes {
		if p.Matches(n.Ref) {
			refs = append(refs, n.Ref)
		}
	}
	return refs
}

func (in *input) readStdin(stdin io.Reader) error {
	data, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("failed to read stdin: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("stdin was empty")
	}
	in.title = stdinName
	return in.parse(data, stdinName)
}

// readPath reads a file or a directory.
func (in *input) readPath(path string, asFound bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("failed to read input file: %w", printable.PathError(err))
	}
	in.title = baseName(path)
	if info.IsDir() {
		return in.readDir(path)
	}
	if asFound {
		return in.readAsFound(path)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read input file: %w", printable.PathError(err))
	}
	if err := in.parse(data, path); err != nil {
		return err
	}
	nameFile(in.sources, path)
	return nil
}

// nameFile gives the sources the file that parser.ParseYAML is not told.
func nameFile(sources parser.Sources, file string) {
	for obj, source := range sources {
		source.File = file
		sources[obj] = source
	}
}

func (in *input) readDir(dir string) error {
	objs, skipped, sources, err := parser.ParseDir(dir)
	in.noteSkipped(skipped)
	in.objs, in.sources = objs, sources
	return err
}

// readAsFound reads one of several files, which may hold no object.
func (in *input) readAsFound(path string) error {
	objs, skipped, sources, err := parser.ParseFile(path)
	if err != nil {
		return err
	}
	in.noteSkipped(skipped)
	if len(objs) == 0 && len(skipped) == 0 {
		in.notices = append(in.notices, path+": no Kubernetes objects")
	}
	in.objs, in.sources = objs, sources
	return nil
}

func (in *input) noteSkipped(skipped []parser.Skipped) {
	for _, s := range skipped {
		in.notices = append(in.notices, s.Path+": "+s.Reason)
	}
}

func (in *input) parse(data []byte, source string) error {
	objs, sources, err := parser.ParseYAML(data)
	if err != nil {
		return fmt.Errorf("failed to parse YAML content: %s: %w", printable.Text(source), err)
	}
	if len(objs) == 0 {
		return fmt.Errorf("no Kubernetes objects in %s", printable.Text(source))
	}
	in.objs, in.sources = objs, sources
	return nil
}

// baseName is the last element of path, also when that is written "." or "..".
func baseName(path string) string {
	name := filepath.Base(path)
	if name != "." && name != ".." {
		return name
	}
	if dir, err := absolute(path); err == nil {
		return filepath.Base(dir)
	}
	return name
}

// absolute is filepath.Abs, except where that would name another directory than
// the system reads: it drops "link/.." as text.
func absolute(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	given, givenErr := os.Stat(path)
	cleaned, cleanedErr := os.Stat(abs)
	if givenErr == nil && cleanedErr == nil && os.SameFile(given, cleaned) {
		return abs, nil
	}
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err == nil {
			wd, err = filepath.EvalSymlinks(wd)
		}
		if err != nil {
			return "", err
		}
		// Not Join, which cleans.
		path = wd + string(filepath.Separator) + path
	}
	return filepath.EvalSymlinks(path)
}

// isTerminal reports whether r is a terminal. The null device is a character
// device too, but reading it is reading an empty input.
func isTerminal(r io.Reader) bool {
	file, ok := r.(interface{ Stat() (fs.FileInfo, error) })
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&fs.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, null)
}

// pathArgs accepts the PATHs of a command that reads manifests.
func pathArgs(_ *cobra.Command, args []string) error {
	// An unset shell variable must not turn into reading stdin.
	if slices.Contains(args, "") {
		return errors.New("PATH is empty")
	}
	return nil
}

// printNotices says on stderr what the input lacks, unless --quiet is given.
// Paths and errors come from outside, so control characters are escaped.
func printNotices(cmd *cobra.Command, global *globalOptions, notices []string) {
	if global.quiet {
		return
	}
	for _, notice := range notices {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", printable.Text(notice))
	}
}

// exclusions is what a graph leaves out.
type exclusions struct {
	kinds    []string
	patterns []dependency.Pattern
	// owned is the default: ReplicaSets and Pods that have an owner reference,
	// which is how it shows that a controller created them.
	owned bool
}

// splitList splits each value at commas and line breaks, trims the entries and
// drops the empty ones.
func splitList(values []string) []string {
	separator := func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }
	var entries []string
	for _, value := range values {
		for _, entry := range strings.FieldsFunc(value, separator) {
			if entry = strings.TrimSpace(entry); entry != "" {
				entries = append(entries, entry)
			}
		}
	}
	return entries
}

// parseExclude reads the values of --exclude, each a list as splitList reads it.
// An entry with a "/" is a pattern, any other a kind.
func parseExclude(values []string) (exclusions, error) {
	var kinds, names []string
	for _, entry := range splitList(values) {
		switch {
		case strings.Contains(entry, "/"):
			names = append(names, entry)
		case !validKind(entry):
			return exclusions{}, fmt.Errorf("invalid kind %q: a glob is written as Kind/name or */name", entry)
		default:
			kinds = append(kinds, entry)
		}
	}
	patterns, err := parsePatterns(names)
	if err != nil {
		return exclusions{}, err
	}
	return exclusions{kinds: kinds, patterns: patterns}, nil
}

// validKind reports whether entry can name a kind. One that cannot would exclude
// nothing without a word.
func validKind(entry string) bool {
	return entry != "" && !strings.ContainsAny(entry, notInKind)
}

func parsePatterns(entries []string) ([]dependency.Pattern, error) {
	var patterns []dependency.Pattern
	for _, entry := range entries {
		p, err := dependency.ParsePattern(entry)
		if err != nil {
			return nil, err
		}
		patterns = append(patterns, p)
	}
	return patterns, nil
}

// ofKind reports whether e leaves out every object of gk.
func (e exclusions) ofKind(gk schema.GroupKind) bool {
	return slices.ContainsFunc(e.kinds, func(kind string) bool {
		return strings.EqualFold(kind, gk.Kind) || strings.EqualFold(kind, gk.String())
	})
}

// matches reports whether r is left out. obj is the object that r stands for,
// and nil when the input does not have it.
func (e exclusions) matches(r dependency.Ref, obj *unstructured.Unstructured) bool {
	byName := func(p dependency.Pattern) bool { return p.Matches(r) }
	if e.ofKind(r.GroupKind) || slices.ContainsFunc(e.patterns, byName) {
		return true
	}
	return e.owned && (r.Kind == "ReplicaSet" || r.Kind == "Pod") &&
		obj != nil && len(obj.GetOwnerReferences()) > 0
}
