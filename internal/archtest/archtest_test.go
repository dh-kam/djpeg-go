// Package archtest enforces the dependency rule of the architecture: imports
// point inward, from the public facades to the use-case layer to the stage
// adapters to the domain vocabulary, and never the other way round.
//
//	facade     root djpeg, codec, cmd/djpeg, internal/djpegcli, internal/portable
//	use-case   internal/decoder
//	adapters   internal/marker, entropy, idct, colorconv, output
//	domain     internal/domain
//
// Adding a package without classifying it below fails the test on purpose.
package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

const modulePath = "github.com/dh-kam/djpeg-go"

// allowed maps a package (path relative to the module root, "." for the root
// package) to the module packages its non-test code may import.
var allowed = map[string][]string{
	// innermost: vocabulary and rules, no module dependencies
	"internal/domain": {},

	// stage adapters: depend on the domain only
	"internal/marker":    {"internal/domain"},
	"internal/entropy":   {"internal/domain"},
	"internal/idct":      {"internal/domain"},
	"internal/colorconv": {"internal/domain"},
	"internal/render":    {"internal/domain", "internal/colorconv"},
	"internal/output":    {},

	// use-case layer: orchestrates the adapters
	"internal/decoder": {"internal/domain", "internal/marker", "internal/entropy", "internal/idct", "internal/colorconv", "internal/render"},

	// facades
	".":                 {"internal/decoder", "internal/domain", "internal/marker", "internal/output"},
	"codec":             {".", "internal/portable"},
	"internal/portable": {".", "internal/domain"},
	"internal/djpegcli": {".", "internal/output"},
	"cmd/djpeg":         {"internal/djpegcli"},

	// test and tooling support
	"internal/testutil": {},
	"internal/magick":   {".", "internal/portable"},
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source")
	}
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// packageImports returns the module-internal imports of the non-test files of
// one package directory.
func packageImports(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == modulePath {
				out["."] = true
			} else if strings.HasPrefix(p, modulePath+"/") {
				out[strings.TrimPrefix(p, modulePath+"/")] = true
			}
		}
	}
	return out
}

func goPackages(t *testing.T, root string) []string {
	t.Helper()
	var pkgs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "jpeg-9f", "docs", "scripts", "testdata", "dist", ".github":
				return filepath.SkipDir
			}
			files, _ := filepath.Glob(filepath.Join(path, "*.go"))
			hasCode := false
			for _, f := range files {
				if !strings.HasSuffix(f, "_test.go") {
					hasCode = true
				}
			}
			if hasCode {
				rel, _ := filepath.Rel(root, path)
				pkgs = append(pkgs, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(pkgs)
	return pkgs
}

func TestDependencyRule(t *testing.T) {
	root := moduleRoot(t)
	for _, pkg := range goPackages(t, root) {
		rules, known := allowed[pkg]
		if !known {
			t.Errorf("package %q is not classified in archtest.allowed", pkg)
			continue
		}
		ok := map[string]bool{}
		for _, a := range rules {
			ok[a] = true
		}
		for imp := range packageImports(t, filepath.Join(root, filepath.FromSlash(pkg))) {
			if !ok[imp] {
				t.Errorf("%s must not import %s (allowed: %v)", pkg, imp, rules)
			}
		}
	}
}

func TestEveryClassifiedPackageExists(t *testing.T) {
	root := moduleRoot(t)
	existing := map[string]bool{}
	for _, p := range goPackages(t, root) {
		existing[p] = true
	}
	for pkg := range allowed {
		if !existing[pkg] {
			t.Errorf("archtest.allowed lists %q, which does not exist", pkg)
		}
	}
}

// The standard library may be used anywhere, but the vocabulary layer must not
// reach for I/O or process facilities.
func TestDomainStaysPure(t *testing.T) {
	root := moduleRoot(t)
	entries, _ := os.ReadDir(filepath.Join(root, "internal", "domain"))
	fset := token.NewFileSet()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, "internal", "domain", e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			switch strings.Trim(imp.Path.Value, `"`) {
			case "os", "os/exec", "io", "net", "net/http", "syscall":
				t.Errorf("domain/%s imports %s", e.Name(), imp.Path.Value)
			}
		}
	}
}

// The session core depends on the parser, entropy, IDCT and rendering stages
// only through the interfaces in internal/decoder/ports.go. Only the stage_*.go
// files, which implement those interfaces, may import the adapter packages.
func TestSessionCoreDependsOnPortsNotAdapters(t *testing.T) {
	root := moduleRoot(t)
	dir := filepath.Join(root, "internal", "decoder")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	forbidden := map[string]bool{
		modulePath + "/internal/marker":    true,
		modulePath + "/internal/entropy":   true,
		modulePath + "/internal/idct":      true,
		modulePath + "/internal/render":    true,
		modulePath + "/internal/colorconv": true,
	}
	fset := token.NewFileSet()
	stageFiles := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if strings.HasPrefix(name, "stage_") {
			stageFiles++
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if p := strings.Trim(imp.Path.Value, `"`); forbidden[p] {
				t.Errorf("internal/decoder/%s imports %s; only stage_*.go may", name, p)
			}
		}
	}
	if stageFiles == 0 {
		t.Error("no stage_*.go files found")
	}
}
