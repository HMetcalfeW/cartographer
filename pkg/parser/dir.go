package parser

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/HMetcalfeW/cartographer/internal/printable"
)

const (
	chartFile        = "Chart.yaml"
	helmRender       = "helm template %s | cartographer analyze -"
	kustomizeReason  = "files are read as written; for the built result run kustomize build"
	symlinkDirReason = "symlink to a directory"
	irregularReason  = "not a regular file"
)

// Skipped is a file, document or link that ParseDir or ParseFile did not read
// objects from.
type Skipped struct {
	Path, Reason string
}

type dirParser struct {
	objs    []*unstructured.Unstructured
	sources Sources
	skipped []Skipped
	// read takes each manifest that walk finds.
	read func(path, name string) error
}

// ParseDir parses every .yaml, .yml and .json file under dir, in lexical order,
// as ParseYAML does, except that a document which is not a Kubernetes object is
// returned as Skipped instead of failing. Entries whose names start with a dot
// are not read, kustomization files are Skipped, and symlinked directories are
// not entered. A manifest name that is not a regular file, after a symlink, is
// Skipped too. The Sources name each file as dir joined with its path below dir,
// cleaned as filepath.Join does unless that would name another directory.
// A Helm chart and a directory without any object are errors. The latter is
// returned with the Skipped entries, so that the caller can say why; with any
// other error they are nil.
func ParseDir(dir string) ([]*unstructured.Unstructured, []Skipped, Sources, error) {
	p := dirParser{sources: Sources{}}
	p.read = p.readManifest
	if err := p.walk(dir); err != nil {
		return nil, nil, nil, err
	}
	if len(p.objs) == 0 {
		return nil, p.skipped, nil, fmt.Errorf("no Kubernetes objects found under %s", printable.Text(dir))
	}
	return p.objs, p.skipped, p.sources, nil
}

// ManifestFiles returns the files under dir that ParseDir reads, whether or not
// they hold an object, and the kustomization files that it skips. It names them
// as ParseDir does.
func ManifestFiles(dir string) ([]string, error) {
	var files []string
	p := dirParser{read: func(_, name string) error {
		files = append(files, name)
		return nil
	}}
	if err := p.walk(dir); err != nil {
		return nil, err
	}
	return files, nil
}

// walk gives p.read each manifest under dir, in lexical order.
func (p *dirParser) walk(dir string) error {
	root, err := dirRoot(dir)
	if err != nil {
		return err
	}

	named := namerBelow(dir)
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			// SkipDir on a file would skip the rest of its directory.
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return p.visit(path, named(rel), d)
	})
	if err != nil {
		return printable.PathError(err)
	}
	return nil
}

// ParseFile reads one file as ParseDir reads a manifest that it finds, whatever
// the name of the file ends in. The caller chose path, so a pipe or a device,
// such as /dev/stdin, is read too. A file without any object is not an error.
func ParseFile(path string) ([]*unstructured.Unstructured, []Skipped, Sources, error) {
	p := dirParser{sources: Sources{}}
	if err := p.readManifest(path, path); err != nil {
		return nil, nil, nil, err
	}
	return p.objs, p.skipped, p.sources, nil
}

// dirRoot rejects what ParseDir cannot take and resolves dir, because WalkDir
// does not follow a root that is a symlink.
func dirRoot(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", printable.PathError(err)
	}
	if slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == chartFile }) {
		return "", fmt.Errorf("%s is a Helm chart; render it first: "+helmRender, printable.Text(dir), printable.Text(dir))
	}
	return filepath.EvalSymlinks(dir)
}

// CleanPath is filepath.Clean of path, unless that would name another file than
// the system reads: it drops "link/.." as text. Such a path stays as written.
func CleanPath(path string) string {
	clean := filepath.Clean(path)
	given, err := os.Stat(path)
	if err != nil {
		return clean
	}
	if cleaned, err := os.Stat(clean); err != nil || !os.SameFile(given, cleaned) {
		return path
	}
	return clean
}

// namerBelow returns how the file at rel below dir is named: cleaned as
// CleanPath cleans dir.
func namerBelow(dir string) func(rel string) string {
	if clean := CleanPath(dir); clean == filepath.Clean(dir) {
		return func(rel string) string { return filepath.Join(clean, rel) }
	}
	separator := string(filepath.Separator)
	prefix := strings.TrimRight(dir, separator) + separator
	return func(rel string) string { return prefix + rel }
}

// visit handles one entry that is not a directory. path is what to read and name
// is what to report; they differ when dir was a symlink.
func (p *dirParser) visit(path, name string, d fs.DirEntry) error {
	mode := d.Type()
	if mode&fs.ModeSymlink != 0 {
		target, err := os.Stat(path)
		if err != nil {
			if !isManifest(path) {
				return nil
			}
			return fmt.Errorf("%s: broken symlink: %w", printable.Text(name), printable.PathError(err))
		}
		if target.IsDir() {
			p.skip(name, symlinkDirReason)
			return nil
		}
		mode = target.Mode()
	}
	if !isManifest(path) {
		return nil
	}
	// Reading a pipe or a device may never end.
	if !mode.IsRegular() {
		p.skip(name, irregularReason)
		return nil
	}
	return p.read(path, name)
}

// readManifest reads path and reports it as name, as visit does.
func (p *dirParser) readManifest(path, name string) error {
	if base := filepath.Base(path); base == "kustomization.yaml" || base == "kustomization.yml" {
		p.skip(name, kustomizeReason)
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return printable.PathError(err)
	}
	objs, sources, err := parseDocuments(data, name, func(why error) error {
		p.skip(name, why.Error())
		return nil
	})
	if err != nil {
		return fileError(name, data, err)
	}
	p.objs = append(p.objs, objs...)
	maps.Copy(p.sources, sources)
	return nil
}

func (p *dirParser) skip(path, reason string) {
	p.skipped = append(p.skipped, Skipped{Path: path, Reason: reason})
}

func isManifest(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml", ".json":
		return true
	}
	return false
}

// fileError names the file, and suggests rendering when what failed to decode
// looks like a template. The chart is left unnamed: dir is known not to be one.
func fileError(name string, data []byte, err error) error {
	var invalid decodeError
	name = printable.Text(name)
	if errors.As(err, &invalid) && bytes.Contains(data, []byte("{{")) {
		return fmt.Errorf("%s: %w; if this is a Helm template, render the chart first: "+helmRender, name, err, "<chart>")
	}
	return fmt.Errorf("%s: %w", name, err)
}
