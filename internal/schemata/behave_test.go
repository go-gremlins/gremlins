//go:build !gremlins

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

// These tests build and run Go programs. The gremlins self-check runs a
// package's tests once per mutant, so .gremlins.yaml leaves them out.

package schemata_test

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// formsMutators are the mutators with an expression form.
var formsMutators = []mutator.Type{
	mutator.ArithmeticBase, mutator.ConditionalsBoundary, mutator.ConditionalsNegation,
	mutator.IncrementDecrement, mutator.InvertNegatives, mutator.InvertBitwise, mutator.InvertLogical,
}

// plainMutant is one mutant as the engine applies it: tok at pos becomes the
// token engine.TokenMutation maps it to.
type plainMutant struct {
	id  int
	pos token.Pos
	tok token.Token
	mt  mutator.Type
}

// discover finds the sites the engine would, restricted to formsMutators,
// and numbers their mutants from 1 in source position order. The | of a type
// union is left out: the engine's mutant there (~int & ~string) never
// compiles, the rewriter refuses it (TestNewRewriter), and the fixtures
// promise only mutants that compile. Constant-valued sites have no form and
// are left out too.
func discover(f *ast.File, info *types.Info) ([]schemata.Site, []plainMutant) {
	return discoverFor(f, info, formsMutators)
}

// discoverFor is discover restricted to the mutators mts.
func discoverFor(f *ast.File, info *types.Info, mts []mutator.Type) ([]schemata.Site, []plainMutant) {
	type found struct {
		node ast.Node
		pos  token.Pos
		tok  token.Token
		mts  []mutator.Type
	}
	var typeExprs []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.InterfaceType:
			typeExprs = append(typeExprs, n)
		case *ast.TypeSpec:
			if n.TypeParams != nil {
				typeExprs = append(typeExprs, n.TypeParams)
			}
		case *ast.FuncType:
			if n.TypeParams != nil {
				typeExprs = append(typeExprs, n.TypeParams)
			}
		}

		return true
	})
	var all []found
	ast.Inspect(f, func(n ast.Node) bool {
		tn, ok := engine.NewTokenNode(n)
		if !ok {
			return true
		}
		if slices.ContainsFunc(typeExprs, func(x ast.Node) bool { return x.Pos() <= n.Pos() && n.End() <= x.End() }) {
			return true
		}
		if e, ok := n.(ast.Expr); ok && info.Types[e].Value != nil {
			return true
		}
		cands, ok := engine.MutantTypesFor(tn)
		if !ok {
			return true
		}
		var keep []mutator.Type
		for _, mt := range cands {
			if slices.Contains(mts, mt) {
				keep = append(keep, mt)
			}
		}
		if len(keep) > 0 {
			all = append(all, found{node: n, pos: tn.TokPos, tok: tn.Tok(), mts: keep})
		}

		return true
	})
	slices.SortFunc(all, func(a, b found) int { return int(a.pos) - int(b.pos) })
	var sites []schemata.Site
	var plain []plainMutant
	for _, s := range all {
		site := schemata.Site{Node: s.node, Tok: s.tok}
		for _, mt := range s.mts {
			id := len(plain) + 1
			site.Muts = append(site.Muts, schemata.Mutant{ID: id, Type: mt})
			plain = append(plain, plainMutant{id: id, pos: s.pos, tok: s.tok, mt: mt})
		}
		sites = append(sites, site)
	}

	return sites, plain
}

// runFixture runs the fixture test binary bin and returns its output.
func runFixture(t *testing.T, bin string, env ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestPrint$", "-test.timeout=50s")
	cmd.Env = append(os.Environ(), "GREMLINS_MUTANT=")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run %s: %v\n%s", bin, err, out)
	}

	return out
}

// buildFixture writes files as a module and compiles its test binary.
func buildFixture(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := writeModule(t, files)
	bin := filepath.Join(dir, "fixture.test")
	if out, err := goCmd(t, dir, nil, "test", "-c", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	return bin
}

// TestFormsBehave renders every default-mutator site of testdata/forms with
// NewRewriter and requires the one schema binary, run with each mutant id
// (and with none), to print exactly what the plain token mutant -- the source
// with that one operator rewritten, as the engine does -- prints.
func TestFormsBehave(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("testdata/forms/forms_go")
	if err != nil {
		t.Fatal(err)
	}
	driver, err := os.ReadFile("testdata/forms/forms_test_go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, info := typeCheck(t, fset, "forms.go", src)
	df, err := parser.ParseFile(fset, "forms_test.go", driver, 0)
	if err != nil {
		t.Fatal(err)
	}
	sites, plain := discover(f, info)
	covered := map[mutator.Type]bool{}
	for _, p := range plain {
		covered[p.mt] = true
	}
	if len(covered) != len(formsMutators) {
		t.Fatalf("fixture covers %v, want every one of %v", covered, formsMutators)
	}

	prefix := schemata.ChoosePrefix([]*ast.File{f, df})
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fset, fset.File(f.Pos()), src, sites, schemata.NewRewriter(info, []*ast.File{f}, prefix, h))
	for _, e := range errs {
		t.Errorf("site at %s not rewritten: %v", fset.Position(e.Site.Node.Pos()), e.Err)
	}
	if t.Failed() {
		t.FailNow()
	}
	if got, want := bytes.Count(out, []byte("\n")), bytes.Count(src, []byte("\n")); got != want {
		t.Fatalf("rewrite has %d lines, original %d", got, want)
	}
	schemaBin := buildFixture(t, map[string][]byte{
		"forms.go": out, "forms_test.go": driver, "gremlins_schemata.go": helperFile(t, h, "forms", prefix),
	})
	origBin := buildFixture(t, map[string][]byte{"forms.go": src, "forms_test.go": driver})

	t.Run("id0", func(t *testing.T) {
		t.Parallel()
		want := runFixture(t, origBin)
		// The fixture must exercise what it is there for: recover still
		// catching, and the side-effecting key evaluated exactly once.
		for _, line := range []string{"Recovered: true\n", "IncMap: [map[k:1] 1]\n", "Closures: [0 1 2]\n", "Order: [false 6]\n"} {
			if !bytes.Contains(want, []byte(line)) {
				t.Errorf("original output lacks %q:\n%s", line, want)
			}
		}
		if got := runFixture(t, schemaBin); !bytes.Equal(got, want) {
			t.Errorf("schema without a mutant printed\n%s\nthe original printed\n%s", got, want)
		}
	})
	for _, p := range plain {
		name := fmt.Sprintf("id%d_%s_%s_line%d", p.id, p.mt, p.tok, fset.Position(p.pos).Line)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			to, ok := engine.TokenMutation(p.mt, p.tok)
			if !ok {
				t.Fatalf("engine has no %s mutation for %s", p.mt, p.tok)
			}
			off := fset.Position(p.pos).Offset
			mutated := slices.Concat(src[:off:off], []byte(to.String()), src[off+len(p.tok.String()):])
			want := runFixture(t, buildFixture(t, map[string][]byte{"forms.go": mutated, "forms_test.go": driver}))
			got := runFixture(t, schemaBin, "GREMLINS_MUTANT="+strconv.Itoa(p.id))
			if !bytes.Equal(got, want) {
				t.Errorf("schema with mutant %d printed\n%s\nthe plain mutant printed\n%s", p.id, got, want)
			}
		})
	}
}

// stmtMutators are the mutators TestStmtFormsBehave discovers: every one
// with a form, so that expression sites nest inside statement sites.
var stmtMutators = slices.Concat(formsMutators, assignMutators)

// plainSource is src with p's token rewritten as the engine rewrites it.
func plainSource(t *testing.T, src []byte, fset *token.FileSet, p plainMutant) []byte {
	t.Helper()
	to, ok := engine.TokenMutation(p.mt, p.tok)
	if !ok {
		t.Fatalf("engine has no %s mutation for %s", p.mt, p.tok)
	}
	off := fset.Position(p.pos).Offset

	return slices.Concat(src[:off:off], []byte(to.String()), src[off+len(p.tok.String()):])
}

// viable drops the mutants whose plain source does not type-check, as the
// engine's TypeViability does before generating them, and returns the
// dropped ones.
func viable(t *testing.T, src []byte, fset *token.FileSet, sites []schemata.Site, plain []plainMutant) ([]schemata.Site, []plainMutant, []plainMutant) {
	t.Helper()
	dropped := map[int]bool{}
	var kept, gone []plainMutant
	for _, p := range plain {
		mfset := token.NewFileSet()
		f, err := parser.ParseFile(mfset, "stmt.go", plainSource(t, src, fset, p), 0)
		if err == nil {
			conf := types.Config{Importer: importer.Default()}
			_, err = conf.Check("fixture", mfset, []*ast.File{f}, nil)
		}
		if err != nil {
			dropped[p.id] = true
			gone = append(gone, p)

			continue
		}
		kept = append(kept, p)
	}
	var out []schemata.Site
	for _, s := range sites {
		s.Muts = slices.DeleteFunc(slices.Clone(s.Muts), func(m schemata.Mutant) bool { return dropped[m.ID] })
		if len(s.Muts) > 0 {
			out = append(out, s)
		}
	}

	return out, kept, gone
}

// stmtFixture is a testdata module rendered into one schema binary, with the
// original and the sites' plain mutants to compare it against.
type stmtFixture struct {
	name      string
	src       []byte
	driver    []byte
	fset      *token.FileSet
	plain     []plainMutant
	gone      []plainMutant // mutants dropped as not viable
	schemaBin string
	origBin   string
	gomod     []byte
}

// renderFixture renders every site of the mutators mts in testdata/<name>
// -- name.go, driven by name_test.go -- and builds the schema and the
// original binary.
func renderFixture(t *testing.T, name string, mts []mutator.Type) *stmtFixture {
	t.Helper()
	dir := filepath.Join("testdata", name)
	src, err := os.ReadFile(filepath.Join(dir, name+"_go")) //nolint:gosec // G304: the path is a testdata fixture named by this test
	if err != nil {
		t.Fatal(err)
	}
	driver, err := os.ReadFile(filepath.Join(dir, name+"_test_go")) //nolint:gosec // G304: the path is a testdata fixture named by this test
	if err != nil {
		t.Fatal(err)
	}
	gomod, err := os.ReadFile(filepath.Join(dir, "go.mod")) //nolint:gosec // G304: the path is a testdata fixture named by this test
	if err != nil {
		t.Fatal(err)
	}
	fx := &stmtFixture{name: name, src: src, driver: driver, fset: token.NewFileSet(), gomod: gomod}
	f, info := typeCheck(t, fx.fset, name+".go", src)
	df, err := parser.ParseFile(fx.fset, name+"_test.go", driver, 0)
	if err != nil {
		t.Fatal(err)
	}
	sites, plain := discoverFor(f, info, mts)
	sites, fx.plain, fx.gone = viable(t, src, fx.fset, sites, plain)

	prefix := schemata.ChoosePrefix([]*ast.File{f, df})
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fx.fset, fx.fset.File(f.Pos()), src, sites, schemata.NewRewriter(info, []*ast.File{f}, prefix, h))
	for _, e := range errs {
		t.Errorf("site at %s not rewritten: %v", fx.fset.Position(e.Site.Node.Pos()), e.Err)
	}
	if t.Failed() {
		t.FailNow()
	}
	if got, want := bytes.Count(out, []byte("\n")), bytes.Count(src, []byte("\n")); got != want {
		t.Fatalf("rewrite has %d lines, original %d", got, want)
	}
	fx.schemaBin = buildFixture(t, map[string][]byte{
		"go.mod": gomod, name + ".go": out, name + "_test.go": driver, "gremlins_schemata.go": helperFile(t, h, name, prefix),
	})
	fx.origBin = buildFixture(t, map[string][]byte{"go.mod": gomod, name + ".go": src, name + "_test.go": driver})

	return fx
}

// runBehave is the subtest per run: with no mutant the schema must print
// what the original does, containing each line of mustPrint; under each
// mutant id it must print what the plain mutant prints.
func (fx *stmtFixture) runBehave(t *testing.T, mustPrint []string) {
	t.Helper()
	t.Run("id0", func(t *testing.T) {
		t.Parallel()
		want := runFixture(t, fx.origBin)
		for _, line := range mustPrint {
			if !bytes.Contains(want, []byte(line)) {
				t.Errorf("original output lacks %q:\n%s", line, want)
			}
		}
		if got := runFixture(t, fx.schemaBin); !bytes.Equal(got, want) {
			t.Errorf("schema without a mutant printed\n%s\nthe original printed\n%s", got, want)
		}
	})
	for _, p := range fx.plain {
		name := fmt.Sprintf("id%d_%s_%s_line%d", p.id, p.mt, p.tok, fx.fset.Position(p.pos).Line)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := map[string][]byte{
				"go.mod": fx.gomod, fx.name + ".go": plainSource(t, fx.src, fx.fset, p), fx.name + "_test.go": fx.driver,
			}
			want := runFixture(t, buildFixture(t, files))
			got := runFixture(t, fx.schemaBin, "GREMLINS_MUTANT="+strconv.Itoa(p.id))
			if !bytes.Equal(got, want) {
				t.Errorf("schema with mutant %d printed\n%s\nthe plain mutant printed\n%s", p.id, got, want)
			}
		})
	}
}

// TestStmtFormsBehave is TestFormsBehave for the statement forms: every
// site of testdata/stmt, of every mutator with a form, rendered into one
// schema binary that must print, under each mutant id, exactly what the plain
// token mutant prints.
func TestStmtFormsBehave(t *testing.T) {
	t.Parallel()
	fx := renderFixture(t, "stmt", stmtMutators)
	covered := map[mutator.Type]bool{}
	for _, p := range fx.plain {
		covered[p.mt] = true
	}
	for _, mt := range assignMutators {
		if !covered[mt] {
			t.Errorf("fixture has no %s mutant", mt)
		}
	}
	// The fixture must hold the sites a mutant is missing from: s -= t on a
	// string, and x = n for a count of another type than the value.
	var goneAssign []string
	for _, p := range fx.gone {
		if slices.Contains(assignMutators, p.mt) {
			goneAssign = append(goneAssign, fmt.Sprintf("%s %s line %d", p.mt, p.tok, fx.fset.Position(p.pos).Line))
		}
	}
	if len(goneAssign) == 0 {
		t.Error("no assignment mutant was dropped as not viable")
	}
	t.Logf("not viable: %v", goneAssign)

	// The fixture must hold the helper form of a shift whose count is a
	// constant, with its x = count mutant: SimpleShiftConst's nine sites.
	start := bytes.Index(fx.src, []byte("\nfunc SimpleShiftConst("))
	if start < 0 {
		t.Fatal("fixture has no SimpleShiftConst")
	}
	// "\n}" and not "\n}\n": a checkout on Windows may end its lines "\r\n".
	end := start + bytes.Index(fx.src[start:], []byte("\n}"))
	if end < start {
		t.Fatal("SimpleShiftConst has no end")
	}
	constShifts := 0
	for _, p := range fx.plain {
		off := fx.fset.Position(p.pos).Offset
		if p.mt == mutator.RemoveSelfAssignments && off > start && off < end {
			constShifts++
		}
	}
	if constShifts != 9 {
		t.Errorf("SimpleShiftConst has %d viable REMOVE_SELF_ASSIGNMENTS mutants, want 9", constShifts)
	}

	// The fixture must exercise what it is there for: each side effect
	// once, the label taken, the closures per iteration.
	fx.runBehave(t, []string{
		"AddAssignSideEffectLHS: [[1 4 3] 1]\n", "AddAssignSideEffectRHS: [6 1]\n",
		"MapAssignNamedMap: [map[a:9 b:9] 2]\n", "LabelledAssign: [4 13]\n", "ForPostAddAssign: [0 3 6 9]\n",
		"SimpleShiftConst: [[48 6 96 6] map[0:48 1:1 2:24] 128 33]\n",
	})
}

// TestLoopCtrlFormsBehave is TestStmtFormsBehave for the break and continue
// form, over testdata/loopctrl.
func TestLoopCtrlFormsBehave(t *testing.T) {
	t.Parallel()
	fx := renderFixture(t, "loopctrl", []mutator.Type{mutator.InvertLoopCtrl})
	var breaks, continues, gone int
	for _, p := range fx.plain {
		if p.tok == token.BREAK {
			breaks++
		} else {
			continues++
		}
	}
	gone = len(fx.gone)
	// Five breaks and three continues compile as their opposite, and the two
	// breaks outside a loop do not.
	if breaks != 5 || continues != 3 || gone != 2 {
		t.Errorf("fixture has %d break, %d continue mutants, %d not viable; want 5, 3 and 2", breaks, continues, gone)
	}
	fx.runBehave(t, []string{
		"BreakInFor: [0 1 2]\n", "ContinueInFor: [0 2 4]\n", "BreakInSwitchInLoop: [0 0 10 2 20 3 30]\n",
		"BreakInSelectInLoop: [0 0 10 2 20]\n", "LabelledBreak: [0]\n", "LabelledContinueOuter: [0 10 20]\n",
		"RangeOverFuncBreak: [0 1 2]\n", "RangeOverFuncContinue: [1 3]\n",
	})
}
