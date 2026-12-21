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

package schemata

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TestGoModVersion checks the go version read from the go.mod above a
// directory: its go line, go 1.16 for a go.mod without one, and an error,
// which refuses the package, when no go.mod is found.
func TestGoModVersion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m // go 1.30\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if v, err := goModVersion(filepath.Join(dir, "p")); v != "1.16" || err != nil {
		t.Errorf("goModVersion without a go line = %q, %v; want 1.16", v, err)
	}
	none := filepath.Join(string(filepath.Separator), "no-such-gremlins-dir", "p")
	if v, err := goModVersion(none); err == nil {
		t.Errorf("goModVersion(%s) = %q, want no go.mod found", none, v)
	}
	if err := checkGoVersion(&packages.Package{Dir: none}); !errors.Is(err, ErrOldGoVersion) || !strings.Contains(err.Error(), "no go.mod") {
		t.Errorf("checkGoVersion without a go.mod = %v, want ErrOldGoVersion naming it", err)
	}
}

// TestFirstLine checks the first non-empty line of an error, and what stands
// in for an error with none.
func TestFirstLine(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"\n  boom \nmore": "boom", "": "no output", " \n\t\n": "no output"} {
		if got := firstLine(errors.New(in)); got != want {
			t.Errorf("firstLine(%q) = %q, want %q", in, got, want)
		}
	}
}

// pkgMutant is a fakeMutant in a package.
type pkgMutant struct {
	fakeMutant
	pkg string
}

func (m pkgMutant) Pkg() string { return m.pkg }

// TestRewriteNetsWhatItCannotLoad checks that mutants are netted with the
// load's error when the packages cannot be loaded at all, that no load runs
// when no mutant lies under the module root, and that a package that loads
// with errors nets its own mutants.
func TestRewriteNetsWhatItCannotLoad(t *testing.T) {
	t.Parallel()
	mutantIn := func(file string) mutator.Mutator {
		return pkgMutant{fakeMutant{pos: token.Position{Filename: file, Line: 1, Column: 1}, typ: mutator.ArithmeticBase}, "m/p"}
	}
	t.Run("no_patterns", func(t *testing.T) {
		t.Parallel()
		if pkgs, err := loadPackages(context.Background(), t.TempDir(), "", nil); pkgs != nil || err != nil {
			t.Errorf("loadPackages without patterns = %v, %v; want nothing loaded", pkgs, err)
		}
	})
	t.Run("load_fails", func(t *testing.T) {
		t.Parallel()
		root := filepath.Join(t.TempDir(), "gone")
		p := &preparer{mod: gomodule.GoModule{Name: "m", Root: root}, muts: []mutator.Mutator{mutantIn(filepath.Join(root, "p", "p.go"))}}
		p.reasons = make([]string, len(p.muts))
		if rewritten, _ := p.rewrite(context.Background(), ""); rewritten != nil || !strings.Contains(p.reasons[0], "load packages") {
			t.Errorf("rewrite = %v, reason %q; want the mutant netted with the load error", rewritten, p.reasons[0])
		}
	})
	t.Run("package_with_errors", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		for name, src := range map[string]string{"go.mod": "module m\n\ngo 1.22\n", "p/p.go": "package p\n\nvar X int = \"x\"\n"} {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		p := &preparer{mod: gomodule.GoModule{Name: "m", Root: root}, muts: []mutator.Mutator{mutantIn(filepath.Join(root, "p", "p.go"))}}
		p.reasons = make([]string, len(p.muts))
		p.rewrite(context.Background(), "")
		if !strings.HasPrefix(p.reasons[0], "schemata: load m/p: ") {
			t.Errorf("reason %q, want the package's load error", p.reasons[0])
		}
	})
}

// TestNullCheckStopsWithTheRun checks that a null check under a context that
// has ended runs nothing and returns the context's error.
func TestNullCheckStopsWithTheRun(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &preparer{mod: gomodule.GoModule{Name: "m", Root: t.TempDir()}}
	nullRun := func(*Build, string, string) error {
		t.Error("a null run started")

		return nil
	}
	b := &Build{Binaries: map[string]string{"m/a": "a.test"}}
	if err := p.nullCheck(ctx, b, map[string]string{}, map[string]bool{}, nullRun); !errors.Is(err, context.Canceled) {
		t.Errorf("nullCheck = %v, want context.Canceled", err)
	}
}

// TestSitesOfStatements checks that an increment and a branch statement --
// operators that are not expressions -- are found as sites.
func TestSitesOfStatements(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(string(filepath.Separator), "m", "p")
	src := "package p\n\nfunc F(n int) int {\n\tfor {\n\t\tn++\n\t\tbreak\n\t}\n\n\treturn n\n}\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(dir, "p.go"), src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	at := func(text string) token.Position {
		return fset.PositionFor(f.Pos()+token.Pos(strings.Index(src, text)), false)
	}
	muts := []mutator.Mutator{
		fakeMutant{pos: at("++"), typ: mutator.IncrementDecrement},
		fakeMutant{pos: at("break"), typ: mutator.InvertLoopControl},
	}
	p := &preparer{mod: gomodule.GoModule{Root: "/"}, muts: muts, reasons: make([]string, len(muts))}
	sites := p.sites(&packages.Package{Fset: fset, Syntax: []*ast.File{f}}, []int{0, 1})
	if len(sites) != 2 {
		t.Errorf("sites %+v, reasons %q; want the ++ and the break", sites, p.reasons)
	}
}
