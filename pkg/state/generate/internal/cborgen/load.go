package cborgen

import (
	"errors"
	"fmt"
	"go/types"
	"path/filepath"

	"golang.org/x/tools/go/packages"
)

// Package is the loaded target package with the type infos of the requested types.
type Package struct {
	Name      string
	PkgPath   string
	TypeInfos []*GenTypeInfo
}

// Load type-checks the package in dir and parses the type infos of the named struct types, in the given order.
// The file the generator writes to (output, if not empty) is replaced with an empty file while loading, so a
// stale or broken generated file doesn't affect the result. Syntax errors fail the load. Type and compile errors
// in the target package are ignored, because they are expected when the generated methods are missing, as long
// as the requested types are resolved; otherwise they are reported along with the lookup error.
func Load(dir, output string, typeNames []string) (*Package, error) {
	if len(typeNames) == 0 {
		return nil, errors.New("no types to generate")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory %q: %w", dir, err)
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo,
		Dir:  absDir,
	}
	if output != "" {
		absOut, absErr := filepath.Abs(output)
		if absErr != nil {
			return nil, fmt.Errorf("failed to resolve output %q: %w", output, absErr)
		}
		// The package name is not known yet, a file with only a comment is a valid empty Go file for the loader.
		cfg.Overlay = map[string][]byte{absOut: []byte("//go:build ignore\n\npackage ignore\n")}
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		return nil, fmt.Errorf("failed to load package in %q: %w", dir, err)
	}
	if len(pkgs) != 1 {
		return nil, fmt.Errorf("expected one package in %q, got %d", dir, len(pkgs))
	}
	p := pkgs[0]
	var loadErrs []error
	for _, e := range p.Errors {
		if e.Kind == packages.ParseError {
			return nil, fmt.Errorf("failed to load package in %q: %w", dir, e)
		}
		loadErrs = append(loadErrs, e)
	}
	if p.Types == nil || p.Types.Scope().Len() == 0 {
		return nil, fmt.Errorf("failed to load package in %q: %w", dir,
			errors.Join(append([]error{errors.New("no type information")}, loadErrs...)...))
	}
	res, err := parsePackage(p.Types, typeNames)
	if err != nil {
		return nil, errors.Join(append([]error{err}, loadErrs...)...)
	}
	return res, nil
}

func parsePackage(pkg *types.Package, typeNames []string) (*Package, error) {
	out := &Package{Name: pkg.Name(), PkgPath: pkg.Path(), TypeInfos: make([]*GenTypeInfo, 0, len(typeNames))}
	seen := make(map[string]struct{}, len(typeNames))
	for _, name := range typeNames {
		if _, ok := seen[name]; ok {
			return nil, fmt.Errorf("type %s is listed more than once", name)
		}
		seen[name] = struct{}{}
		obj := pkg.Scope().Lookup(name)
		if obj == nil {
			return nil, fmt.Errorf("type %s not found in package %s", name, pkg.Path())
		}
		tn, ok := obj.(*types.TypeName)
		if !ok || tn.IsAlias() {
			return nil, fmt.Errorf("%s is not a defined type", name)
		}
		named, ok := tn.Type().(*types.Named)
		if !ok {
			return nil, fmt.Errorf("%s is not a named type", name)
		}
		gti, err := ParseTypeInfo(named)
		if err != nil {
			return nil, err
		}
		out.TypeInfos = append(out.TypeInfos, gti)
	}
	return out, nil
}
