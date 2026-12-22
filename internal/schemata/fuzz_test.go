/*
 * Copyright 2026 The Gremlins Authors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package schemata_test

import (
	"bytes"
	"errors"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// FuzzRenderRoundTrip checks Render's promise that no line outside a site
// moves: an identity rewrite returns the source, and a rewrite that masks
// every site leaves the lines no site touches as they were.
func FuzzRenderRoundTrip(f *testing.F) {
	addSchemataSeeds(f)
	f.Fuzz(func(t *testing.T, src []byte) {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
		if err != nil {
			t.Skip()
		}
		file := fset.File(parsed.Pos())
		sites := engineSites(parsed)

		out, errs := schemata.Render(fset, file, src, sites, identity)
		if len(errs) > 0 || !bytes.Equal(out, src) {
			t.Fatalf("identity rewrite changed the source or failed: %v\n%s\nbecame\n%s", errs, src, out)
		}

		out, errs = schemata.Render(fset, file, src, sites, mask)
		if len(errs) > 0 {
			t.Fatalf("masking rewrite failed: %v\n%s", errs, src)
		}
		checkUntouchedLines(t, src, out, touchedLines(file, src, sites))
	})
}

// addSchemataSeeds seeds f with the schemata and engine fixtures.
func addSchemataSeeds(f *testing.F) {
	f.Helper()
	for _, pattern := range []string{"testdata/*/*_go", "../engine/testdata/fixtures/*_go"} {
		names, err := filepath.Glob(pattern)
		if err != nil {
			f.Fatal(err)
		}
		for _, name := range names {
			//nolint:gosec // name comes from globbing the repository's fixtures
			src, err := os.ReadFile(name)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(src)
		}
	}
}

// engineSites returns a site for every node the engine would mutate, so the
// fuzzer needs no type information.
func engineSites(file *ast.File) []schemata.Site {
	var sites []schemata.Site
	ast.Inspect(file, func(n ast.Node) bool {
		tn, ok := engine.NewTokenNode(n)
		if !ok {
			return true
		}
		types, ok := engine.MutantTypesFor(tn)
		if !ok {
			return true
		}
		sites = append(sites, schemata.Site{
			Node: n,
			Tok:  tn.Tok(),
			Muts: []schemata.Mutant{{ID: len(sites) + 1, Type: types[0]}},
		})

		return true
	})

	return sites
}

func identity(s schemata.Site, inner func(ast.Node) string) (string, error) {
	return inner(s.Node), nil
}

// mask keeps the newlines of a site and nothing else, so any byte of a site
// that leaks onto another line shows.
func mask(s schemata.Site, inner func(ast.Node) string) (string, error) {
	text := []byte(inner(s.Node))
	for i, c := range text {
		if c != '\n' {
			text[i] = 'x'
		}
	}

	return string(text), nil
}

// touchedLines returns the indexes of the lines of src that some site spans.
func touchedLines(file *token.File, src []byte, sites []schemata.Site) map[int]bool {
	touched := make(map[int]bool)
	for _, s := range sites {
		start, end := file.Offset(s.Node.Pos()), file.Offset(s.Node.End())
		first := bytes.Count(src[:start], []byte("\n"))
		last := first + bytes.Count(src[start:end], []byte("\n"))
		for line := first; line <= last; line++ {
			touched[line] = true
		}
	}

	return touched
}

// checkUntouchedLines fails t unless out has as many lines as src and every
// line not in touched is the same in both.
func checkUntouchedLines(t *testing.T, src, out []byte, touched map[int]bool) {
	t.Helper()
	before, after := bytes.Split(src, []byte("\n")), bytes.Split(out, []byte("\n"))
	if len(before) != len(after) {
		t.Fatalf("masking changed the line count from %d to %d:\n%s\nbecame\n%s", len(before), len(after), src, out)
	}
	for i := range before {
		if !touched[i] && !bytes.Equal(before[i], after[i]) {
			t.Errorf("line %d, which no site touches, changed from %q to %q", i+1, before[i], after[i])
		}
	}
}

// stdImporter type-checks the standard library from source once per process,
// not once per input. It keeps its own FileSet, so each input may use a fresh
// one. It is not safe for concurrent use, so checkPackage serializes access
// under stdImporterMu: parallel tests share it with the fuzz targets.
var (
	stdImporter   = cachedImporter{importer.ForCompiler(token.NewFileSet(), "source", nil), map[string]*types.Package{}}
	stdImporterMu sync.Mutex
)

// cachedImporter keeps the packages it imported. The source importer has a cache
// too, but looks for the package's directory before it reads it.
type cachedImporter struct {
	types.Importer
	pkgs map[string]*types.Package
}

func (c cachedImporter) Import(path string) (*types.Package, error) {
	if pkg := c.pkgs[path]; pkg != nil {
		return pkg, nil
	}
	pkg, err := c.Importer.Import(path)
	if err == nil {
		c.pkgs[path] = pkg
	}

	return pkg, err
}

// FuzzSchemaTypeChecks checks that a source that type-checks still does once
// every site the engine finds is rewritten, together with its helper file, and
// that every site the rewriter refuses is refused as ErrUnsupported.
func FuzzSchemaTypeChecks(f *testing.F) {
	addSchemataSeeds(f)
	// A site right after its keyword once fused with it: if+a became if_zzXor (#595).
	f.Add([]byte("package A\nfunc X2z() {\na :=1\n  if+a !=000{ }} "))
	f.Fuzz(func(t *testing.T, src []byte) {
		fset := token.NewFileSet()
		parsed, info, err := checkPackage(fset, map[string][]byte{"p.go": src})
		if err != nil {
			t.Skip()
		}
		file := parsed[0]
		sites := schemata.GroupConstantSites(fset, info, parsed, compiling(fset, info, file))
		prefix := schemata.ChoosePrefix(parsed)
		h := &schemata.HelperSet{}
		out, errs := schemata.Render(fset, fset.File(file.Pos()), src, sites, schemata.NewRewriter(info, parsed, prefix, h))
		for _, e := range errs {
			if !errors.Is(e, schemata.ErrUnsupported) {
				t.Errorf("site at %s failed with an error other than ErrUnsupported: %v", fset.Position(e.Site.Node.Pos()), e)
			}
		}
		helpers, err := h.File(file.Name.Name, prefix)
		if err != nil {
			t.Fatalf("helper file: %v\n%s", err, helpers)
		}
		if _, _, err := checkPackage(token.NewFileSet(), map[string][]byte{"p.go": out, "helpers.go": helpers}); err != nil {
			t.Fatalf("schema does not type-check: %v\n%s\nbecame\n%s\nwith helpers\n%s", err, src, out, helpers)
		}
	})
}

// compiling returns the sites of file without the constant mutants that don't
// compile, such as a division by zero, which the engine never hands over.
func compiling(fset *token.FileSet, info *types.Info, file *ast.File) []schemata.Site {
	sites, _ := discover(file)
	stdImporterMu.Lock()
	defer stdImporterMu.Unlock()
	var out []schemata.Site
	for _, s := range sites {
		var op *token.Token
		switch n := s.Node.(type) {
		case *ast.BinaryExpr:
			op = &n.Op
		case *ast.UnaryExpr:
			op = &n.Op
		}
		// Only a constant is computed, and so refused, while type-checking.
		if n, ok := s.Node.(ast.Expr); ok && op != nil && info.Types[n].Value != nil {
			s.Muts = slices.DeleteFunc(s.Muts, func(m schemata.Mutant) bool {
				*op, _ = engine.TokenMutation(m.Type, s.Tok)
				defer func() { *op = s.Tok }()
				_, err := (&types.Config{Importer: stdImporter}).Check("p", fset, []*ast.File{file}, nil)

				return err != nil
			})
		}
		if len(s.Muts) > 0 {
			out = append(out, s)
		}
	}

	return out
}

// checkPackage parses and type-checks files as one package, returning the
// first error either step finds.
func checkPackage(fset *token.FileSet, files map[string][]byte) ([]*ast.File, *types.Info, error) {
	var parsed []*ast.File
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, err := parser.ParseFile(fset, name, files[name], parser.ParseComments)
		if err != nil {
			return nil, nil, err
		}
		parsed = append(parsed, f)
	}
	info := newInfo()
	stdImporterMu.Lock()
	defer stdImporterMu.Unlock()
	conf := types.Config{Importer: stdImporter}
	_, err := conf.Check("p", fset, parsed, info)

	return parsed, info, err
}
