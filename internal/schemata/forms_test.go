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
	"context"
	"errors"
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
	"strings"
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

// typeCheck parses name from src into fset and type-checks it alone.
func typeCheck(t *testing.T, fset *token.FileSet, name string, src []byte) (*ast.File, *types.Info) {
	t.Helper()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	info := newInfo()
	conf := types.Config{Importer: fixtureImporter{}}
	if _, err := conf.Check("fixture", fset, []*ast.File{f}, info); err != nil {
		t.Fatal(err)
	}

	return f, info
}

// extSource is example.com/ext, a package whose named types a fixture can import.
const extSource = "package ext\n\ntype B bool\n\nconst T B = true\n"

// fixtureImporter imports example.com/ext from extSource and the rest as usual.
type fixtureImporter struct{}

func (fixtureImporter) Import(path string) (*types.Package, error) {
	if path != "example.com/ext" {
		return importer.Default().Import(path)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "ext.go", extSource, 0)
	if err != nil {
		return nil, err
	}

	return (&types.Config{}).Check(path, fset, []*ast.File{f}, nil)
}

// newInfo returns a types.Info recording what NewRewriter reads.
func newInfo() *types.Info {
	return &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Uses:       map[*ast.Ident]types.Object{},
		Instances:  map[*ast.Ident]types.Instance{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Scopes:     map[ast.Node]*types.Scope{},
	}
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

// TestNewRewriter checks the replacement text of each form, and that every
// shape outside the forms is refused with ErrUnsupported rather than
// rewritten into something that might mean something else.
func TestNewRewriter(t *testing.T) {
	t.Parallel()
	ab := mutator.ArithmeticBase
	cb := mutator.ConditionalsBoundary
	cn := mutator.ConditionalsNegation
	id := mutator.IncrementDecrement
	in := mutator.InvertNegatives
	cases := map[string]rewriterCase{
		"eql":             {src: "func f(a, b int) bool { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "_zzXor(1, a == b)"},
		"neq_iface":       {src: "func f(e error) bool { return e != nil }", tok: token.NEQ, muts: []mutator.Type{cn}, want: "_zzXor(1, e != nil)"},
		"lss_both":        {src: "func f(a, b int) bool { return a < /* c */ b }", tok: token.LSS, muts: []mutator.Type{cb, cn}, want: "_zzLSS(1, 2, a, /* c */ b)"},
		"geq_negation":    {src: "func f(a, b int) bool { return a >= b }", tok: token.GEQ, muts: []mutator.Type{cn}, want: "_zzGEQ(0, 1, a, b)"},
		"gtr_boundary":    {src: "func f(a, b int) bool { return a > b }", tok: token.GTR, muts: []mutator.Type{cb}, want: "_zzGTR(1, 0, a, b)"},
		"leq_untyped":     {src: "type c int\nfunc f(a c) bool { return a <= 3 }", tok: token.LEQ, muts: []mutator.Type{cn, cb}, want: "_zzLEQ(2, 1, a, 3)"},
		"if_condition":    {src: "func f(a, b int) int { if a < b { return 1 }; return 0 }", tok: token.LSS, muts: []mutator.Type{cn}, want: "_zzLSS(0, 1, a, b)"},
		"sub":             {src: "func f(a, b int) int { return a - b }", tok: token.SUB, muts: []mutator.Type{in, ab}, want: "_zzSUB(2, 1, a, b)"},
		"add_multiline":   {src: "func f(a, b int) int {\n\treturn a +\n\t\tb\n}", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, a,\n\t\tb)"},
		"mul_paren":       {src: "func f(a, b, c int) int { return (a + b) * c }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzMUL(1, (a + b), c)"},
		"quo":             {src: "func f(a, b float64) float64 { return a / b }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzQUO(1, a, b)"},
		"rem":             {src: "func f(a, b uint) uint { return a % b }", tok: token.REM, muts: []mutator.Type{ab}, want: "_zzREM(1, a, b)"},
		"neg":             {src: "func f(x int) int { return -x }", tok: token.SUB, muts: []mutator.Type{ab, in}, want: "_zzNEG(1, 2, x)"},
		"neg_unsigned":    {src: "func f(x uint) uint { return - x }", tok: token.SUB, muts: []mutator.Type{in}, want: "_zzNEG(0, 1, x)"},
		"pos":             {src: "func f(x float32) float32 { return +x }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzPOS(1, x)"},
		"inc_ident":       {src: "func f(n int) { n++ }", tok: token.INC, muts: []mutator.Type{id}, want: "_zzIncDec(1, &n, true)"},
		"dec_selector":    {src: "type b struct{ n int8 }\nfunc f(x *b) { x.n-- }", tok: token.DEC, muts: []mutator.Type{id}, want: "_zzIncDec(1, &x.n, false)"},
		"inc_slice":       {src: "func f(s []int, i int) { s[i]++ }", tok: token.INC, muts: []mutator.Type{id}, want: "_zzIncDec(1, &s[i], true)"},
		"inc_deref":       {src: "func f(p *float64) { *p++ }", tok: token.INC, muts: []mutator.Type{id}, want: "_zzIncDec(1, &*p, true)"},
		"inc_for_post":    {src: "func f() { for i := 0; i < 3; i++ {} }", tok: token.INC, muts: []mutator.Type{id}, want: "_zzIncDec(1, &i, true)"},
		"inc_map":         {src: "func f(m map[string]int, k string) { m[k]++ }", tok: token.INC, muts: []mutator.Type{id}, want: "_zzIncDecMap(1, m, k, true)"},
		"dec_map_paren":   {src: "type M map[int]uint\nfunc f(m M) { (m[1])-- }", tok: token.DEC, muts: []mutator.Type{id}, want: "_zzIncDecMap(1, m, 1, false)"},
		"inc_generic_s":   {src: "func f[S ~[]E, E ~int](s S) { s[0]++ }", tok: token.INC, muts: []mutator.Type{id}, want: "_zzIncDec(1, &s[0], true)"},
		"string_add":      {src: "func f(a, b string) string { return a + b }", tok: token.ADD, muts: []mutator.Type{ab}},
		"generic_str_add": {src: "func f[T ~int | ~string](a, b T) T { return a + b }", tok: token.ADD, muts: []mutator.Type{ab}},
		"generic_mul_num": {src: "func f[T ~int | ~float64](a, b T) T { return a * b }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzMUL(1, a, b)"},
		"const_binary":    {src: "const c = 2\nfunc f() int { return c * 3 }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "constant *"},
		"const_unary":     {src: "func f(x int) int { return x * -1 }", tok: token.SUB, muts: []mutator.Type{ab, in}, refusal: "constant -"},
		// A helper returns plain bool: a named bool context converts it to the
		// type the comparison took, which a conversion already does.
		"named_bool_conv":           {src: "type nb bool\nfunc f(a, b string) nb { return nb(a == b) }", tok: token.EQL, muts: []mutator.Type{cn}, want: "_zzXor(1, a == b)"},
		"named_bool_conv_lss":       {src: "type nb bool\nfunc f(a, b int) any { return nb((a < b)) }", tok: token.LSS, muts: []mutator.Type{cb}, want: "_zzLSS(1, 0, a, b)"},
		"named_bool_param":          {src: "func f[P ~bool](a, b int) P { return a != b }", tok: token.NEQ, muts: []mutator.Type{cn}, want: "P(_zzXor(1, a != b))"},
		"named_bool_local":          {src: "func f(a, b int) any { type lb bool; var x lb = a > b; return x }", tok: token.GTR, muts: []mutator.Type{cn}, want: "lb(_zzGTR(0, 1, a, b))"},
		"named_bool_alias":          {src: "type nb bool\ntype al = nb\nfunc f(a, b int) al { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "al(_zzXor(1, a == b))"},
		"named_bool_shadowed":       {src: "type nb bool\nfunc f(a, b int) nb { nb := 0; _ = nb; return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, refusal: "not nameable"},
		"named_bool_generic":        {src: "type nb[T any] bool\nfunc f(a, b int) nb[int] { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, refusal: "type arguments"},
		"named_bool_no_files":       {src: "type nb bool\nfunc f(a, b int) nb { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, noFiles: true, refusal: "no scope holds the site"},
		"named_bool_ordered":        {src: "type nb bool\nfunc f(a, b int) nb { return a < b }", tok: token.LSS, muts: []mutator.Type{cn}, want: "nb(_zzLSS(0, 1, a, b))"},
		"named_bool_imported":       {src: "import \"example.com/ext\"\nfunc f(a, b int) ext.B { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "ext.B(_zzXor(1, a == b))"},
		"named_bool_import_renamed": {src: "import (\n\t\"strings\"\n\te \"example.com/ext\"\n)\nvar _ = strings.ToUpper\nfunc f(a, b int) e.B { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "e.B(_zzXor(1, a == b))"},
		"named_bool_import_shadow":  {src: "import \"example.com/ext\"\nfunc f(a, b int) ext.B { ext := 0; _ = ext; return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, refusal: "not nameable"},
		"named_bool_alias_shadow":   {src: "type nb bool\ntype al = nb\nfunc f(a, b int) al { al := 0; _ = al; return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "nb(_zzXor(1, a == b))"},
		"named_bool_no_scopes":      {src: "type nb bool\nfunc f(a, b int) nb { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, noScopes: true, refusal: "no Scopes"},
		"lss_shadowed":              {src: "type nb bool\nfunc f(a, b int) nb { nb := 0; _ = nb; return a < b }", tok: token.LSS, muts: []mutator.Type{cn}, refusal: "not nameable"},
		"eql_wrong_mutator":         {src: "func f(a, b int) bool { return a == b }", tok: token.EQL, muts: []mutator.Type{ab}, refusal: "no form"},
		"lss_wrong_mutator":         {src: "func f(a, b int) bool { return a < b }", tok: token.LSS, muts: []mutator.Type{ab}, refusal: "no form"},
		"sub_wrong_mutator":         {src: "func f(a, b int) int { return a - b }", tok: token.SUB, muts: []mutator.Type{cn}, refusal: "no form"},
		"neg_wrong_mutator":         {src: "func f(a int) int { return -a }", tok: token.SUB, muts: []mutator.Type{cn}, refusal: "no form"},
		"inc_wrong_mutator":         {src: "func f(a int) { a++ }", tok: token.INC, muts: []mutator.Type{ab}, refusal: "no form"},
		"unary_not":                 {src: "func f(a bool) bool { return !a }", tok: token.NOT, muts: []mutator.Type{ab}, refusal: "unary !"},
		"inc_tok_mismatch":          {src: "func f(a int) { a++ }", tok: token.INC, siteTok: token.DEC, muts: []mutator.Type{id}, refusal: "site token"},
		"assign_tok_mismatch":       {src: "func f(a int) { a += 1 }", tok: token.ADD_ASSIGN, siteTok: token.SUB_ASSIGN, muts: []mutator.Type{mutator.InvertAssignments}, refusal: "site token"},
		"branch_tok_mismatch":       {src: "func f() { for { break } }", tok: token.BREAK, siteTok: token.CONTINUE, muts: []mutator.Type{mutator.InvertLoopCtrl}, refusal: "site token"},
		"assign_define":             {src: "func f() int { a := 1; return a }", tok: token.DEFINE, muts: []mutator.Type{mutator.InvertAssignments}, refusal: "assignment :="},
		"neg_tok_mismatch":          {src: "func f(a int) int { return -a }", tok: token.SUB, siteTok: token.ADD, muts: []mutator.Type{ab}, refusal: "site token"},
		"add_no_types":              {src: "func f(a, b int) int { return a + b }", tok: token.ADD, muts: []mutator.Type{ab}, noTypes: true, refusal: "without type information"},
		"shl_no_types":              {src: "func f(a, b int) int { return a << b }", tok: token.SHL, muts: []mutator.Type{mutator.InvertBitwise}, noTypes: true, refusal: "without type information"},
		"inc_no_types":              {src: "func f(a int) { a++ }", tok: token.INC, muts: []mutator.Type{id}, noTypes: true, refusal: "without type information"},
		"assign_no_types":           {src: "func f(a int) { a += 1 }", tok: token.ADD_ASSIGN, muts: []mutator.Type{mutator.InvertAssignments}, noTypes: true, refusal: "without type information"},
		"named_bool_xor":            {src: "type nb bool\nfunc f(a, b int) nb { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "nb(_zzXor(1, a == b))"},
		"generic_map_nested":        {src: "type MapC interface{ ~map[string]int }\nfunc f[M interface{ MapC }](m M) { m[\"a\"]++ }", tok: token.INC, muts: []mutator.Type{id}},
		"generic_map_inc":           {src: "func f[M ~map[string]int](m M) { m[\"a\"]++ }", tok: token.INC, muts: []mutator.Type{id}},
		"foreign_mutator":           {src: "func f(a, b int) int { return a + b }", tok: token.ADD, muts: []mutator.Type{mutator.InvertBitwise}},
		"duplicate_mutator":         {src: "func f(a, b int) bool { return a < b }", tok: token.LSS, muts: []mutator.Type{cn, cn}},
		"no_mutants":                {src: "func f(a, b int) bool { return a < b }", tok: token.LSS},
		"tok_mismatch":              {src: "func f(a, b int) bool { return a < b }", tok: token.LSS, siteTok: token.GTR, muts: []mutator.Type{cn}},
		"assign_stmt":               {src: "func f(a int) { a += 1 }", tok: token.ADD_ASSIGN, muts: []mutator.Type{mutator.InvertAssignments}, want: "switch _zzActive { case 1: a -= 1; default: a += 1 }"},
		"nested_outer":              {src: "func f(a, b, c int) bool { return a+b < c }", tok: token.LSS, muts: []mutator.Type{cb}, want: "_zzLSS(1, 0, a+b, c)"},
	}
	runRewriterCases(t, cases)
}

// rewriterCase is one row of a NewRewriter table: a site and the replacement
// it must get.
type rewriterCase struct {
	src     string // a file body after "package p"
	tok     token.Token
	siteTok token.Token
	muts    []mutator.Type
	want    string // empty: want ErrUnsupported
	refusal string // with want empty, a text the refusal must contain
	// noScopes drops info.Scopes, which spelling a type needs.
	noScopes bool
	// noTypes drops info.Types of all but the site's own node.
	noTypes bool
	// noFiles gives NewRewriter no files to find a site's context in.
	noFiles bool
}

// TestNewRewriterBitwiseLogical is TestNewRewriter for the INVERT_BITWISE
// and INVERT_LOGICAL forms.
func TestNewRewriterBitwiseLogical(t *testing.T) {
	t.Parallel()
	cn := mutator.ConditionalsNegation
	ib := mutator.InvertBitwise
	il := mutator.InvertLogical
	cases := map[string]rewriterCase{
		"and":                          {src: "func f(a, b int) int { return a & b }", tok: token.AND, muts: []mutator.Type{ib}, want: "_zzAND(1, a, b)"},
		"or_untyped":                   {src: "type m uint16\nfunc f(a m) m { return a | 3 }", tok: token.OR, muts: []mutator.Type{ib}, want: "_zzOR(1, a, 3)"},
		"xor":                          {src: "func f(a, b uint8) uint8 { return a ^ b }", tok: token.XOR, muts: []mutator.Type{ib}, want: "_zzXOR(1, a, b)"},
		"andnot":                       {src: "func f(a, b int) int { return a &^ b }", tok: token.AND_NOT, muts: []mutator.Type{ib}, want: "_zzANDNOT(1, a, b)"},
		"and_generic":                  {src: "func f[T ~int | ~uint8](a, b T) T { return a & b }", tok: token.AND, muts: []mutator.Type{ib}, want: "_zzAND(1, a, b)"},
		"type_union":                   {src: "type u interface{ ~int | ~string }", tok: token.OR, muts: []mutator.Type{ib}},
		"type_param_union":             {src: "func f[T ~int | ~uint](x T) T { return x }", tok: token.OR, muts: []mutator.Type{ib}},
		"and_wrong_mutator":            {src: "func f(a, b int) int { return a & b }", tok: token.AND, muts: []mutator.Type{cn}},
		"shl_mixed":                    {src: "func f(x uint64, n int) uint64 { return x << n }", tok: token.SHL, muts: []mutator.Type{ib}, want: "_zzSHL(1, x, n)"},
		"shr_untyped_count":            {src: "func f(x int8) int8 { return x >> 2 }", tok: token.SHR, muts: []mutator.Type{ib}, want: "_zzSHR(1, x, 2)"},
		"shl_rune_count":               {src: "func f(x int) int { return x << 'a' }", tok: token.SHL, muts: []mutator.Type{ib}, want: "_zzSHL(1, x, 'a')"},
		"shl_float_count":              {src: "func f(x int) int { return x << 2.0 }", tok: token.SHL, muts: []mutator.Type{ib}},
		"shl_untyped_left_int64_ctx":   {src: "func f(n uint) int64 { var x int64 = 1 << n; return x }", tok: token.SHL, muts: []mutator.Type{ib}, want: "_zzSHL[int64](1, 1, n)"},
		"shl_untyped_left_foreign_ctx": {src: "import \"time\"\nfunc f(n uint) time.Duration { return 1 << n }", tok: token.SHL, muts: []mutator.Type{ib}, refusal: "shift of an untyped constant in a time.Duration context"},
		"shl_untyped_left_named_ctx":   {src: "type m uint16\nfunc f(n uint) m { return 1 << n }", tok: token.SHL, muts: []mutator.Type{ib}},
		"land":                         {src: "func f(a, b bool) bool { return a && b }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, a) && _zzXor(1, b))"},
		"lor_multiline":                {src: "func f(a, b bool) bool {\n\treturn a ||\n\t\tb\n}", tok: token.LOR, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, a) || _zzXor(1,\n\t\tb))"},
		"land_comparisons":             {src: "func f(i, j int) bool { return i == 1 && j == 2 }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, i == 1) && _zzXor(1, j == 2))"},
		"land_named_bool":              {src: "type nb bool\nfunc f(a nb, b []nb) nb { return a && !b[0] }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, a) && _zzXor(1, !b[0]))"},
		// An untyped operand would make Xor return bool, which a named
		// bool context rejects.
		"land_named_field":      {src: "type nb bool\ntype s struct{ b nb }\nfunc f(x s, y nb) nb { return x.b && y }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, x.b) && _zzXor(1, y))"},
		"land_named_qualified":  {src: "import \"example.com/ext\"\nfunc f(a ext.B) ext.B { return a && ext.T }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, a) && _zzXor(1, ext.T))"},
		"land_named_call":       {src: "type nb bool\nfunc g() nb { return true }\nfunc f(a nb) nb { return a && g() }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, a) && _zzXor(1, g()))"},
		"land_named_literal":    {src: "type nb bool\nfunc f(a nb) nb { return a && func() nb { return true }() == a }", tok: token.LAND, muts: []mutator.Type{il}},
		"shl_wrong_mutator":     {src: "func f(a, b int) int { return a << b }", tok: token.SHL, muts: []mutator.Type{cn}, refusal: "no form"},
		"land_wrong_mutator":    {src: "func f(a, b bool) bool { return a && b }", tok: token.LAND, muts: []mutator.Type{cn}, refusal: "no form"},
		"land_named_untyped":    {src: "type nb bool\nfunc f(a nb) nb { return a && true }", tok: token.LAND, muts: []mutator.Type{il}},
		"lor_named_comparisons": {src: "type nb bool\nfunc f(i, j int) nb { return i == 1 || j == 2 }", tok: token.LOR, muts: []mutator.Type{il}},
	}
	runRewriterCases(t, cases)
}

// runRewriterCases runs each case's site through NewRewriter.
func runRewriterCases(t *testing.T, cases map[string]rewriterCase) {
	t.Helper()
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := []byte("package p\n\n" + tc.src + "\n")
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, "p.go", src)
			if tc.noScopes {
				info.Scopes = nil
			}
			var node ast.Node
			ast.Inspect(f, func(n ast.Node) bool {
				if tn, ok := engine.NewTokenNode(n); ok && tn.Tok() == tc.tok && node == nil {
					node = n
				}

				return true
			})
			if node == nil {
				t.Fatalf("no node with %s", tc.tok)
			}
			if tc.noTypes {
				e, _ := node.(ast.Expr)
				tv := info.Types[e]
				info.Types = map[ast.Expr]types.TypeAndValue{}
				if e != nil {
					info.Types[e] = tv
				}
			}
			site := schemata.Site{Node: node, Tok: tc.tok}
			if tc.siteTok != token.ILLEGAL {
				site.Tok = tc.siteTok
			}
			for i, mt := range tc.muts {
				site.Muts = append(site.Muts, schemata.Mutant{ID: i + 1, Type: mt})
			}
			inner := func(n ast.Node) string {
				return string(src[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])
			}
			files := []*ast.File{f}
			if tc.noFiles {
				files = nil
			}
			got, err := schemata.NewRewriter(info, files, testPrefix, &schemata.HelperSet{})(site, inner)
			if tc.want == "" {
				if !errors.Is(err, schemata.ErrUnsupported) || !strings.Contains(err.Error(), tc.refusal) {
					t.Errorf("got %q, %v; want ErrUnsupported %q", got, err, tc.refusal)
				}

				return
			}
			if err != nil || got != tc.want {
				t.Errorf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// TestMirrorConstraintsMatchTheHelpers holds each constraint forms.go uses to
// pre-check an operand type against the constraint the generated helper
// declares: a mirror that drifts from its helper would emit calls the
// compiler rejects, or refuse sites the helper accepts.
func TestMirrorConstraintsMatchTheHelpers(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		helper string
		mirror *types.Interface
	}{
		"number":  {helper: "ADD", mirror: schemata.NumberConstraint},
		"integer": {helper: "REM", mirror: schemata.IntegerConstraint},
		"ordered": {helper: "LSS", mirror: schemata.OrderedConstraint},
		"string":  {helper: "ADDAssignStr", mirror: schemata.StringConstraint},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := &schemata.HelperSet{}
			h.Use(tc.helper)
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "helpers.go", helperFile(t, h, "p", testPrefix), 0)
			if err != nil {
				t.Fatal(err)
			}
			pkg, err := (&types.Config{Importer: importer.Default()}).Check("p", fset, []*ast.File{f}, nil)
			if err != nil {
				t.Fatal(err)
			}
			fn, ok := pkg.Scope().Lookup(testPrefix + tc.helper).(*types.Func)
			if !ok {
				t.Fatalf("no function %s%s", testPrefix, tc.helper)
			}
			// The constraint under test is the last type parameter of each helper
			// named above, each of which has only the one.
			sig, ok := fn.Type().(*types.Signature)
			if !ok {
				t.Fatalf("%s is not a function", tc.helper)
			}
			tps := sig.TypeParams()
			got := tps.At(tps.Len() - 1).Constraint().Underlying()
			if !types.Identical(got, tc.mirror) {
				t.Errorf("helper %s constrains %s, forms.go mirrors it as %s", tc.helper, got, tc.mirror)
			}
		})
	}
}

func TestNewRewriterRefusesOtherNodes(t *testing.T) {
	t.Parallel()
	site := schemata.Site{Node: &ast.Ident{Name: "x"}, Tok: token.ADD, Muts: []schemata.Mutant{{ID: 1, Type: mutator.ArithmeticBase}}}
	rw := schemata.NewRewriter(newInfo(), nil, testPrefix, &schemata.HelperSet{})
	if _, err := rw(site, func(ast.Node) string { return "" }); !errors.Is(err, schemata.ErrUnsupported) {
		t.Errorf("got %v, want ErrUnsupported", err)
	}
}
