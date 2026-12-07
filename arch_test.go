package main

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "github.com/DanielTso/ccdeck/"

type boundaryRule struct {
	pkg             string
	onlyStdlibAnd   bool
	allowedInternal []string
}

var packageBoundaries = []boundaryRule{
	{pkg: "internal/core", onlyStdlibAnd: true},
	{pkg: "internal/procres", onlyStdlibAnd: true, allowedInternal: []string{"internal/core"}},
	{pkg: "internal/tui", allowedInternal: []string{"internal/core"}},
	{pkg: "internal/claude", allowedInternal: []string{"internal/core", "internal/procres"}},
	{pkg: "internal/agy", allowedInternal: []string{"internal/core", "internal/procres"}},
	{pkg: "internal/index", allowedInternal: []string{"internal/core", "internal/claude", "internal/meter"}},
	{pkg: "internal/config"},
	{pkg: "internal/meter", allowedInternal: []string{"internal/core"}},
	{pkg: "internal/launch", allowedInternal: []string{"internal/core"}},
	{pkg: "internal/demo", allowedInternal: []string{"internal/core"}},
}

func isStdlibImport(imp string) bool {
	first, _, _ := strings.Cut(imp, "/")
	return !strings.Contains(first, ".")
}

func checkBoundary(rule boundaryRule, imports []string) []string {
	var violations []string
	for _, imp := range imports {
		if strings.HasPrefix(imp, modulePrefix) {
			rel := strings.TrimPrefix(imp, modulePrefix)
			if !slices.Contains(rule.allowedInternal, rel) {
				violations = append(violations, fmt.Sprintf("%s imports forbidden internal package %q", rule.pkg, rel))
			}
			continue
		}
		if rule.onlyStdlibAnd && !isStdlibImport(imp) {
			violations = append(violations, fmt.Sprintf("%s imports non-stdlib package %q", rule.pkg, imp))
		}
	}
	return violations
}

func collectPackageImports(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("glob %s: %v", dir, err)
	}
	fset := token.NewFileSet()
	seen := make(map[string]bool)
	var out []string
	for _, path := range entries {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, spec := range f.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("unquote %s in %s: %v", spec.Path.Value, path, err)
			}
			if !seen[imp] {
				seen[imp] = true
				out = append(out, imp)
			}
		}
	}
	return out
}

func TestPackageBoundaries(t *testing.T) {
	known := make(map[string]bool, len(packageBoundaries))
	for _, rule := range packageBoundaries {
		known[rule.pkg] = true
		imports := collectPackageImports(t, rule.pkg)
		if len(imports) == 0 {
			t.Fatalf("expected non-empty imports in %s", rule.pkg)
		}
		for _, v := range checkBoundary(rule, imports) {
			t.Errorf("package boundary violation: %s", v)
		}
	}

	err := filepath.WalkDir("internal", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() || path == "internal" {
			return nil
		}
		if d.Name() == "testdata" {
			return filepath.SkipDir
		}
		norm := filepath.ToSlash(path)
		if !known[norm] {
			t.Errorf("unregistered internal package %q: add its boundary rule in arch_test.go", norm)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal: %v", err)
	}
}

func TestPackageBoundariesDetectsPlantedViolation(t *testing.T) {
	dir := t.TempDir()
	src := "package tui\nimport _ \"" + modulePrefix + "internal/claude\"\n"
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("write planted file: %v", err)
	}
	imports := collectPackageImports(t, dir)
	rule := boundaryRule{pkg: "internal/tui", allowedInternal: []string{"internal/core"}}
	got := checkBoundary(rule, imports)
	if len(got) != 1 || !strings.Contains(got[0], `forbidden internal package "internal/claude"`) {
		t.Fatalf("checkBoundary(planted) = %v, want 1 forbidden internal/claude violation", got)
	}
}
