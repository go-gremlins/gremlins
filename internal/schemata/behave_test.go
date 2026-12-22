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
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// runFixture runs the fixture test binary bin and returns its output ending
// in its exit code, which gremlins judges a mutant by: a mutant that panics
// or exits must do so in the schema as in the plain mutant.
func runFixture(t *testing.T, bin string, env ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestPrint$", "-test.timeout=50s")
	cmd.Env = append(withoutMutant(), env...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && (ctx.Err() != nil || !errors.As(err, &exit)) {
		t.Fatalf("run %s: %v\n%s", bin, err, out)
	}

	// A panic's stack differs between two builds; its message does not.
	if i := bytes.Index(out, []byte("\ngoroutine ")); i >= 0 {
		out = out[:i+1]
	}

	return fmt.Appendf(out, "exit code %d\n", cmd.ProcessState.ExitCode())
}

// runSchema runs the schema binary bin with mutant id switched on, and
// returns its output and whether it reported the mutant's site reached.
func runSchema(t *testing.T, bin string, id int) ([]byte, bool) {
	t.Helper()
	reach := filepath.Join(t.TempDir(), "reached")
	out := runFixture(t, bin, "GREMLINS_MUTANT="+strconv.Itoa(id), "GREMLINS_REACHED="+reach)
	_, err := os.Stat(reach)

	return out, err == nil
}

// checkReach fails the test when a mutant changed the output without its
// site reporting itself reached, or reported reached with no mutant on.
func checkReach(t *testing.T, id int, reached bool, got, orig []byte) {
	t.Helper()
	switch {
	case id == 0 && reached:
		t.Errorf("schema without a mutant reported a site reached")
	case id != 0 && !reached && !bytes.Equal(got, orig):
		t.Errorf("mutant %d changed the output without reporting its site reached", id)
	}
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
	skipBuilds(t)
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
	sites, plain := discover(f)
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
	if got, want := funcLines(t, out), funcLines(t, src); !maps.Equal(got, want) {
		t.Fatalf("rewrite has functions at lines %v, original %v", got, want)
	}
	schemaBin := buildFixture(t, map[string][]byte{
		"forms.go": out, "forms_test.go": driver, "gremlins_schemata.go": helperFile(t, h, "forms", prefix),
	})
	origBin := buildFixture(t, map[string][]byte{"forms.go": src, "forms_test.go": driver})
	origOut := runFixture(t, origBin)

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
		got, reached := runSchema(t, schemaBin, 0)
		if !bytes.Equal(got, want) {
			t.Errorf("schema without a mutant printed\n%s\nthe original printed\n%s", got, want)
		}
		checkReach(t, 0, reached, got, want)
	})
	for _, p := range plain {
		name := fmt.Sprintf("id%d_%s_%s_line%d", p.id, p.mt, p.tok, fset.Position(p.pos).Line)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mutated := plainSource(t, src, fset, p)
			want := runFixture(t, buildFixture(t, map[string][]byte{"forms.go": mutated, "forms_test.go": driver}))
			got, reached := runSchema(t, schemaBin, p.id)
			if !bytes.Equal(got, want) {
				t.Errorf("schema with mutant %d printed\n%s\nthe plain mutant printed\n%s", p.id, got, want)
			}
			checkReach(t, p.id, reached, got, origOut)
		})
	}
}

// TestSchemaKeepsTheOrder runs every order case with and without the schema, no
// mutant on, where a call changes all it can reach. With j at 0 a division
// panics: the calls made before it must be the same.
func TestSchemaKeepsTheOrder(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	src := bytes.NewBufferString(orderDecls)
	var list strings.Builder
	for i, name := range slices.Sorted(maps.Keys(orderCases)) {
		src.WriteString(orderSource(fmt.Sprint("f", i), orderCases[name].body))
		fmt.Fprintf(&list, "\t{%q, f%d},\n", name, i)
	}
	driver := []byte(`package p

import (
	"fmt"
	"testing"
)

func TestPrint(t *testing.T) {
	for _, tc := range cases {
		for _, j := range []int{2, 0} {
			global = 1
			p := &node{x: 3, next: &node{x: 5}}
			xs, bs, rs := make([]int, 20), []byte("x"), []rune("x")
			m, ma := map[string]int{"a": 1}, map[any]int{2: 1}
			c := make(chan int, 99)
			c <- 1
			change = func() {
				p.x++
				p.next.x++
				p.f[0]++
				for i := range xs {
					xs[i]++
				}
				bs[0], rs[0] = 'a', 'a'
				m["a"]++
				m[fmt.Sprint(len(m))] = 1
				c <- 1
			}
			func() {
				defer func() { fmt.Println(tc.name, j, recover() != nil, global, p.x) }()
				r, b := tc.f(p, node{x: 1, next: p}, xs, bs, rs, m, ma, 1, j, 1, 2.5, true, c, 2, 2)
				fmt.Println(r, b, xs, m)
			}()
		}
	}
}

var cases = []struct {
	name string
	f    func(*node, node, []int, []byte, []rune, map[string]int, map[any]int, int, int, uint, float64, bool, chan int, any, any) (int, bool)
}{
` + list.String() + "}\n")
	fset := token.NewFileSet()
	f, info := typeCheck(t, fset, "p.go", src.Bytes())
	sites, _ := discover(f)
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fset, fset.File(f.Pos()), src.Bytes(), sites, schemata.NewRewriter(info, []*ast.File{f}, testPrefix, h))
	for _, e := range errs {
		if !errors.Is(e.Err, schemata.ErrUnsupported) {
			t.Errorf("site at %s: %v", fset.Position(e.Site.Node.Pos()), e.Err)
		}
	}
	want := runFixture(t, buildFixture(t, map[string][]byte{"p.go": src.Bytes(), "p_test.go": driver}))
	got := runFixture(t, buildFixture(t, map[string][]byte{"p.go": out, "p_test.go": driver, "gremlins_schemata.go": helperFile(t, h, "p", testPrefix)}))
	wantLines, gotLines := strings.Split(string(want), "\n"), strings.Split(string(got), "\n")
	if len(wantLines) < 2*len(orderCases) || len(gotLines) != len(wantLines) {
		t.Fatalf("the schema printed\n%s\nthe original printed\n%s", got, want)
	}
	for i, line := range wantLines {
		if gotLines[i] != line {
			t.Errorf("the schema printed %q, the original %q, before %q", gotLines[i], line, wantLines[min(i+1, len(wantLines)-1)])
		}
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

// viable drops the mutants the engine's TypeViability rejects and returns them.
// The engine asks it only about some mutants, and with --mutant about none:
// TestRewritePackageDropsWhatDoesNotCompile hands over the others. The
// fixture's source is written as name.go in a module of its own for it.
func viable(t *testing.T, name string, gomod, src []byte, fset *token.FileSet, sites []schemata.Site, plain []plainMutant) ([]schemata.Site, []plainMutant, []plainMutant) {
	t.Helper()
	dir := writeModule(t, map[string][]byte{"go.mod": gomod, name + ".go": src})
	v := engine.NewTypeViability(dir, "")
	dropped := map[int]bool{}
	var kept, gone []plainMutant
	for _, p := range plain {
		to, ok := engine.TokenMutation(p.mt, p.tok)
		if !ok {
			t.Fatalf("engine has no %s mutation for %s", p.mt, p.tok)
		}
		pos := fset.Position(p.pos)
		pos.Filename = name + ".go"
		if !v.Viable(pos, to) {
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
	refused   []schemata.SiteError
	schemaBin string
	origBin   string
	gomod     []byte
}

// renderFixture renders every site of the mutators mts in testdata/<name>
// -- name.go, driven by name_test.go -- and builds the schema and the
// original binary. A site may be refused only when allowRefused is set; its
// mutants are then left out of fx.plain, as the engine runs them alone.
func renderFixture(t *testing.T, name string, mts []mutator.Type, allowRefused bool) *stmtFixture {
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
	sites, plain := discoverFor(f, mts)
	sites, fx.plain, fx.gone = viable(t, name, gomod, src, fx.fset, sites, plain)
	sites = schemata.GroupConstantSites(fx.fset, info, []*ast.File{f}, sites)

	prefix := schemata.ChoosePrefix([]*ast.File{f, df})
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fx.fset, fx.fset.File(f.Pos()), src, sites, schemata.NewRewriter(info, []*ast.File{f}, prefix, h))
	for _, e := range errs {
		if !allowRefused || !errors.Is(e.Err, schemata.ErrUnsupported) {
			t.Errorf("site at %s not rewritten: %v", fx.fset.Position(e.Site.Node.Pos()), e.Err)
		}
		fx.refused = append(fx.refused, e)
		fx.plain = slices.DeleteFunc(fx.plain, func(p plainMutant) bool {
			return slices.ContainsFunc(e.Site.Muts, func(m schemata.Mutant) bool { return m.ID == p.id })
		})
	}
	if t.Failed() {
		t.FailNow()
	}
	if got, want := funcLines(t, out), funcLines(t, src); !maps.Equal(got, want) {
		t.Fatalf("rewrite has functions at lines %v, original %v", got, want)
	}
	fx.schemaBin = buildFixture(t, map[string][]byte{
		"go.mod": gomod, name + ".go": out, name + "_test.go": driver, "gremlins_schemata.go": helperFile(t, h, name, prefix),
	})
	fx.origBin = buildFixture(t, map[string][]byte{"go.mod": gomod, name + ".go": src, name + "_test.go": driver})

	return fx
}

// funcLines maps the end of each function of src to the line a stack trace
// would give it.
func funcLines(t *testing.T, src []byte) map[string]int {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	lines := map[string]int{}
	for i, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			lines[fmt.Sprint(i, fn.Name.Name)] = fset.Position(fn.End()).Line
		}
	}

	return lines
}

// runBehave is the subtest per run: with no mutant the schema must print
// what the original does, containing each line of mustPrint; under each
// mutant id it must print what the plain mutant prints.
func (fx *stmtFixture) runBehave(t *testing.T, mustPrint []string) {
	t.Helper()
	origOut := runFixture(t, fx.origBin)
	t.Run("id0", func(t *testing.T) {
		t.Parallel()
		want := runFixture(t, fx.origBin)
		for _, line := range mustPrint {
			if !bytes.Contains(want, []byte(line)) {
				t.Errorf("original output lacks %q:\n%s", line, want)
			}
		}
		got, reached := runSchema(t, fx.schemaBin, 0)
		if !bytes.Equal(got, want) {
			t.Errorf("schema without a mutant printed\n%s\nthe original printed\n%s", got, want)
		}
		checkReach(t, 0, reached, got, want)
	})
	for _, p := range fx.plain {
		name := fmt.Sprintf("id%d_%s_%s_line%d", p.id, p.mt, p.tok, fx.fset.Position(p.pos).Line)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := map[string][]byte{
				"go.mod": fx.gomod, fx.name + ".go": plainSource(t, fx.src, fx.fset, p), fx.name + "_test.go": fx.driver,
			}
			want := runFixture(t, buildFixture(t, files))
			got, reached := runSchema(t, fx.schemaBin, p.id)
			if !bytes.Equal(got, want) {
				t.Errorf("schema with mutant %d printed\n%s\nthe plain mutant printed\n%s", p.id, got, want)
			}
			checkReach(t, p.id, reached, got, origOut)
		})
	}
}

// TestStmtFormsBehave is TestFormsBehave for the statement forms: every
// site of testdata/stmt, of every mutator with a form, rendered into one
// schema binary that must print, under each mutant id, exactly what the plain
// token mutant prints.
func TestStmtFormsBehave(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	fx := renderFixture(t, "stmt", stmtMutators, false)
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
	skipBuilds(t)
	t.Parallel()
	fx := renderFixture(t, "loopctrl", []mutator.Type{mutator.InvertLoopControl}, false)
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

// TestConstantsBehave renders testdata/constant, whose sites are in constants,
// with every expression mutator. Only the sites whose value the compiler needs
// outside any function are refused, and a constant shift count, which has no
// type of its own.
func TestConstantsBehave(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	fx := renderFixture(t, "constant", formsMutators, true)
	checkRefused(t, fx, []string{"* line 21", "- line 23", "ILLEGAL line 89"})
	fx.runBehave(t, []string{
		"Group: []interface {}{19}\n", "Rune: []interface {}{98, 3, 0x61}\n", "TypeOnly: []interface {}{3, 0x6}\n",
		"PanicsShort: panic: runtime error: index out of range [2] with length 1\n",
	})
}

// TestCompileTimeBehave renders testdata/compiletime, whose sites are in
// constants the compiler needs, with every expression mutator: under each
// mutant id a function must behave, down to its line numbers and its caller,
// as the plain mutant's does. Only sites outside any function body are refused.
func TestCompileTimeBehave(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	fx := renderFixture(t, "compiletime", formsMutators, true)
	checkRefused(t, fx, []string{"+ line 10", "* line 12", "+ line 14"})
	fx.runBehave(t, []string{
		"Init: 5\n", "Recovered: boom4\n", "Lines: [-9 144 TestPrint 147]\n", "LineAfter: 153\n", "NoResult: [2 2]\n",
		"Reuse: [100 deferred 5]\n", "Tight: 4\n",
	})
}

// TestUntypedOperandsBehave renders testdata/untyped, whose sites take an
// untyped operand's type from their context, with the default mutators: the
// schema must not compute in int. Nothing is refused.
func TestUntypedOperandsBehave(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	fx := renderFixture(t, "untyped", []mutator.Type{mutator.ArithmeticBase, mutator.InvertNegatives}, true)
	checkRefused(t, fx, nil)
	fx.runBehave(t, []string{
		"Mask: [7 18446744073709551615]\n", "Third: [1 0]\n", "Neg: -32\n", "Typed: 13\n", "Len: 5\n",
	})
}

// checkRefused requires fx's refused sites to be want, each "token line n".
func checkRefused(t *testing.T, fx *stmtFixture, want []string) {
	t.Helper()
	var refused []string
	for _, e := range fx.refused {
		refused = append(refused, fmt.Sprintf("%s line %d", e.Site.Tok, fx.fset.Position(e.Site.Node.Pos()).Line))
	}
	if !slices.Equal(refused, want) {
		t.Errorf("refused %v, want %v", refused, want)
	}
}

// skipBuilds skips a test that builds and runs Go programs under -short.
func skipBuilds(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and runs Go programs")
	}
}
