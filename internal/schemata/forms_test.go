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
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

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
const extSource = "package ext\n\ntype B bool\n\nconst T B = true\n\ntype hidden bool\n\nfunc Hidden() hidden { return false }\n"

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
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Instances:  map[*ast.Ident]types.Instance{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Scopes:     map[ast.Node]*types.Scope{},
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
		"add_complex":     {src: "func f(a, b complex64) complex64 { return a + b }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, a, b)"},
		"neg_complex":     {src: "type c complex128\nfunc f(x c) c { return -x }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzNEG(1, 0, x)"},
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
		"generic_mul_num": {src: "func f[T ~int | ~float64](a, b T) T { return a * b }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point *"},
		"const_binary":    {src: "const c = 2\nfunc f() int { return c * 3 }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzConst[int](1, c * 3, ((c) / (3)))"},
		"const_unary":     {src: "func f(x int) int { return x * -1 }", tok: token.SUB, muts: []mutator.Type{ab, in}, want: "_zzConst[int](2, _zzConst[int](1, -1, (+(1))), (+(1)))"},
		// A helper returns plain bool: a named bool context converts it to the
		// type the comparison took, which a conversion already does.
		"named_bool_conv":             {src: "type nb bool\nfunc f(a, b string) nb { return nb(a == b) }", tok: token.EQL, muts: []mutator.Type{cn}, want: "_zzXor(1, a == b)"},
		"named_bool_conv_lss":         {src: "type nb bool\nfunc f(a, b int) any { return nb((a < b)) }", tok: token.LSS, muts: []mutator.Type{cb}, want: "_zzLSS(1, 0, a, b)"},
		"named_bool_param":            {src: "func f[P ~bool](a, b int) P { return a != b }", tok: token.NEQ, muts: []mutator.Type{cn}, want: "P(_zzXor(1, a != b))"},
		"named_bool_local":            {src: "func f(a, b int) any { type lb bool; var x lb = a > b; return x }", tok: token.GTR, muts: []mutator.Type{cn}, want: "lb(_zzGTR(0, 1, a, b))"},
		"named_bool_alias":            {src: "type nb bool\ntype al = nb\nfunc f(a, b int) al { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "al(_zzXor(1, a == b))"},
		"named_bool_shadowed":         {src: "type nb bool\nfunc f(a, b int) nb { nb := 0; _ = nb; return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, refusal: "not nameable"},
		"named_bool_generic":          {src: "type nb[T any] bool\nfunc f(a, b int) nb[int] { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, refusal: "type arguments"},
		"named_bool_no_files":         {src: "type nb bool\nfunc f(a, b int) nb { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, noFiles: true, refusal: "no scope holds the site"},
		"named_bool_ordered":          {src: "type nb bool\nfunc f(a, b int) nb { return a < b }", tok: token.LSS, muts: []mutator.Type{cn}, want: "nb(_zzLSS(0, 1, a, b))"},
		"named_bool_imported":         {src: "import \"example.com/ext\"\nfunc f(a, b int) ext.B { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "ext.B(_zzXor(1, a == b))"},
		"named_bool_import_renamed":   {src: "import (\n\t\"strings\"\n\te \"example.com/ext\"\n)\nvar _ = strings.ToUpper\nfunc f(a, b int) e.B { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "e.B(_zzXor(1, a == b))"},
		"named_bool_import_not_first": {src: "import (\n\t\"strings\"\n\tz \"example.com/ext\"\n)\nvar _ = strings.ToUpper\nfunc f(a, b int) z.B { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "z.B(_zzXor(1, a == b))"},
		"named_bool_unexported":       {src: "import \"example.com/ext\"\nfunc f(a, b int) any { x := ext.Hidden(); x = a == b; return x }", tok: token.EQL, muts: []mutator.Type{cn}, refusal: "not nameable"},
		"add_untyped_right":           {src: "func f(a int) int { return a + 3 }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, a, 3)"},
		"add_untyped_left":            {src: "func f(a int) int { return 3 + a }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, 3, a)"},
		"add_operand_no_type":         {src: "func f(a, b int) int { return a + b }", tok: token.ADD, muts: []mutator.Type{ab}, untype: "b", refusal: "without type information"},
		"named_bool_import_shadow":    {src: "import \"example.com/ext\"\nfunc f(a, b int) ext.B { ext := 0; _ = ext; return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, refusal: "not nameable"},
		"named_bool_alias_shadow":     {src: "type nb bool\ntype al = nb\nfunc f(a, b int) al { al := 0; _ = al; return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "nb(_zzXor(1, a == b))"},
		"named_bool_no_scopes":        {src: "type nb bool\nfunc f(a, b int) nb { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, noScopes: true, refusal: "no Scopes"},
		"lss_shadowed":                {src: "type nb bool\nfunc f(a, b int) nb { nb := 0; _ = nb; return a < b }", tok: token.LSS, muts: []mutator.Type{cn}, refusal: "not nameable"},
		"eql_wrong_mutator":           {src: "func f(a, b int) bool { return a == b }", tok: token.EQL, muts: []mutator.Type{ab}, refusal: "no form"},
		"lss_wrong_mutator":           {src: "func f(a, b int) bool { return a < b }", tok: token.LSS, muts: []mutator.Type{ab}, refusal: "no form"},
		"sub_wrong_mutator":           {src: "func f(a, b int) int { return a - b }", tok: token.SUB, muts: []mutator.Type{cn}, refusal: "no form"},
		"neg_wrong_mutator":           {src: "func f(a int) int { return -a }", tok: token.SUB, muts: []mutator.Type{cn}, refusal: "no form"},
		"inc_wrong_mutator":           {src: "func f(a int) { a++ }", tok: token.INC, muts: []mutator.Type{ab}, refusal: "no form"},
		"unary_not":                   {src: "func f(a bool) bool { return !a }", tok: token.NOT, muts: []mutator.Type{ab}, refusal: "unary !"},
		"inc_tok_mismatch":            {src: "func f(a int) { a++ }", tok: token.INC, siteTok: token.DEC, muts: []mutator.Type{id}, refusal: "site token"},
		"assign_tok_mismatch":         {src: "func f(a int) { a += 1 }", tok: token.ADD_ASSIGN, siteTok: token.SUB_ASSIGN, muts: []mutator.Type{mutator.InvertAssignments}, refusal: "site token"},
		"branch_tok_mismatch":         {src: "func f() { for { break } }", tok: token.BREAK, siteTok: token.CONTINUE, muts: []mutator.Type{mutator.InvertLoopControl}, refusal: "site token"},
		"assign_define":               {src: "func f() int { a := 1; return a }", tok: token.DEFINE, muts: []mutator.Type{mutator.InvertAssignments}, refusal: "assignment :="},
		"neg_tok_mismatch":            {src: "func f(a int) int { return -a }", tok: token.SUB, siteTok: token.ADD, muts: []mutator.Type{ab}, refusal: "site token"},
		"add_no_types":                {src: "func f(a, b int) int { return a + b }", tok: token.ADD, muts: []mutator.Type{ab}, noTypes: true, refusal: "without type information"},
		"no_types_element":            {src: "func g() int { return 1 }\nfunc f(a []int) int { return a[0] + 1 - g() }", tok: token.ADD, muts: []mutator.Type{ab}, noTypes: true, refusal: "type information"},
		"shl_no_types":                {src: "func f(a, b int) int { return a << b }", tok: token.SHL, muts: []mutator.Type{mutator.InvertBitwise}, noTypes: true, refusal: "without type information"},
		"inc_no_types":                {src: "func f(a int) { a++ }", tok: token.INC, muts: []mutator.Type{id}, noTypes: true, refusal: "without type information"},
		"assign_no_types":             {src: "func f(a int) { a += 1 }", tok: token.ADD_ASSIGN, muts: []mutator.Type{mutator.InvertAssignments}, noTypes: true, refusal: "without type information"},
		"named_bool_xor":              {src: "type nb bool\nfunc f(a, b int) nb { return a == b }", tok: token.EQL, muts: []mutator.Type{cn}, want: "nb(_zzXor(1, a == b))"},
		"generic_map_nested":          {src: "type MapC interface{ ~map[string]int }\nfunc f[M interface{ MapC }](m M) { m[\"a\"]++ }", tok: token.INC, muts: []mutator.Type{id}},
		"generic_map_inc":             {src: "func f[M ~map[string]int](m M) { m[\"a\"]++ }", tok: token.INC, muts: []mutator.Type{id}},
		"foreign_mutator":             {src: "func f(a, b int) int { return a + b }", tok: token.ADD, muts: []mutator.Type{mutator.InvertBitwise}},
		"duplicate_mutator":           {src: "func f(a, b int) bool { return a < b }", tok: token.LSS, muts: []mutator.Type{cn, cn}},
		"no_mutants":                  {src: "func f(a, b int) bool { return a < b }", tok: token.LSS},
		"tok_mismatch":                {src: "func f(a, b int) bool { return a < b }", tok: token.LSS, siteTok: token.GTR, muts: []mutator.Type{cn}},
		"assign_operand_no_type":      {src: "func f(a, b int) { a += b }", tok: token.ADD_ASSIGN, muts: []mutator.Type{mutator.InvertAssignments}, untype: "b", refusal: "without type information"},
		"assign_stmt":                 {src: "func f(a int) { a += 1 }", tok: token.ADD_ASSIGN, muts: []mutator.Type{mutator.InvertAssignments}, want: "switch _zzActive { case 1: _zzReached(); a -= 1; default: a += 1 }"},
		// The checker types 1<<n by its context; as a helper argument it
		// would be int.
		"sub_untyped_shift":       {src: "func f(n uint) uint64 { var m uint64 = 1<<n - 1; return m }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB[uint64](1, 0, 1<<n, 1)"},
		"quo_untyped_const_shift": {src: "const k = 1\nfunc f(n uint) uint8 { return k<<n / 3 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzQUO[uint8](1, k<<n, 3)"},
		"quo_qualified_shift":     {src: "import \"math\"\nfunc f(n uint) uint64 { return math.MaxInt8<<n / 3 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzQUO[uint64](1, math.MaxInt8<<n, 3)"},
		"sub_untyped_sum_shift":   {src: "func f(n uint) uint64 { return (1<<n + 2) - 1 }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB[uint64](1, 0, (1<<n + 2), 1)"},
		"sub_neg_const_shift":     {src: "func f(n uint) int64 { return -1<<n - 1 }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB[int64](1, 0, -1<<n, 1)"},
		"neg_untyped_shift":       {src: "func f(n uint) int64 { return -(1 << n) }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzNEG[int64](1, 0, (1 << n))"},
		"quo_field_shift":         {src: "type s struct{ k uint8 }\nfunc f(n uint, v s) uint8 { return v.k<<n / 3 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzQUO(1, v.k<<n, 3)"},
		"quo_var_shift":           {src: "func f(n uint, k uint8) uint8 { return k<<n / 3 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzQUO(1, k<<n, 3)"},
		"sub_xor_untyped_shift":   {src: "func f(n uint) uint64 { return ^(1 << n) - 1 }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB[uint64](1, 0, ^(1 << n), 1)"},
		"quo_typed_const_shift":   {src: "const k uint8 = 1\nfunc f(n uint) uint8 { return k<<n / 3 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzQUO(1, k<<n, 3)"},
		"sub_shift_typed_right":   {src: "func f(n uint, x uint64) uint64 { return 1<<n - x }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB(1, 0, 1<<n, x)"},
		"sub_sum_typed_inside":    {src: "func f(n uint, x uint64) uint64 { return (1<<n + x) - 1 }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB(1, 0, (1<<n + x), 1)"},
		"neg_typed_operand":       {src: "func f(x int64) int64 { return -(x << 1) }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzNEG(1, 0, (x << 1))"},
		// x*y + z may compile to one fused multiply-add, rounding once;
		// through helpers it would round twice.
		// It fuses inside a helper only once the helper is inlined, which
		// -gcflags=-l or a body past the inlining budget prevents.
		"add_float_of_mul":        {src: "func f(x, y, z float64) float64 { return x*y + z }", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "floating-point + of a * the compiler may fuse"},
		"add_float_of_mul_right":  {src: "func f(x, y, z float64) float64 { return z + (x * y) }", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "floating-point + of a *"},
		"sub_float_of_neg_mul":    {src: "func f(x, y, z float32) float32 { return z - -(x * y) }", tok: token.SUB, muts: []mutator.Type{ab}, refusal: "floating-point - of a *"},
		"add_float_of_pos_mul":    {src: "func f(x, y, z float64) float64 { return z + +(x * y) }", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "floating-point + of a *"},
		"sub_float_neg_pos_mul":   {src: "func f(x, y, z float64) float64 { return z - -+(x * y) }", tok: token.SUB, muts: []mutator.Type{ab}, refusal: "floating-point - of a *"},
		"neg_float_of_pos_mul":    {src: "func f(x, y float64) float64 { return -+(x * y) }", tok: token.SUB, muts: []mutator.Type{ab}, refusal: "unary - of a floating-point *"},
		"add_generic_of_mul":      {src: "func f[T ~int | ~float64](a, b, c T) T { return a*b + c }", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "floating-point + of a *"},
		"add_float_of_quo":        {src: "func f(x, y, z float64) float64 { return x/y + z }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, x/y, z)"},
		"sub_float_of_neg":        {src: "func f(x, z float64) float64 { return z - -x }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB(1, 0, z, -x)"},
		"mul_in_float_add":        {src: "func f(x, y, z float64) float64 { return z + (x * y) }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point * outside a conversion"},
		"mul_in_neg_in_float_sub": {src: "func f(x, y, z float64) float64 { return z - -(x * y) }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point * outside a conversion"},
		"neg_float_of_mul":        {src: "func f(x, y float64) float64 { return -(x * y) }", tok: token.SUB, muts: []mutator.Type{ab}, refusal: "unary - of a floating-point *"},
		"add_generic_float_mul":   {src: "func f[T ~int | ~float64](a, b, c T) T { return a*b + c }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point *"},
		"add_complex_of_mul":      {src: "func f(a, b, c complex128) complex128 { return a*b + c }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point *"},
		"mul_float_assign_op":     {src: "func f(x, y, z float64) float64 { z += x * y; return z }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point *"},
		"mul_float_define":        {src: "func f(x, y, z float64) float64 { t := x * y; return t + z }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point *"},
		"mul_float_converted":     {src: "func f(x, y, z float64) float64 { return float64((x * y)) + z }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzMUL(1, x, y)"},
		"mul_float_named_conv":    {src: "type t float32\nfunc f(x, y float32) t { return t(x * y) }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzMUL(1, x, y)"},
		"mul_float_call_arg":      {src: "func g(float64) float64 { return 0 }\nfunc f(x, y float64) float64 { return g(x * y) }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point *"},
		"mul_int_generic":         {src: "func f[T ~int | ~uint](a, b T) T { return a * b }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzMUL(1, a, b)"},
		// min of untyped constants is an untyped constant; len has a type.
		"sub_min_untyped":        {src: "func f(n uint) uint64 { var m uint64 = 1<<n - min(1, 2); return m }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB[uint64](1, 0, 1<<n, min(1, 2))"},
		"sub_complex_untyped":    {src: "func f(n uint) float64 { return real(1i) - imag(complex(1, 2)) / float64(n) }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB(1, 0, real(1i), imag(complex(1, 2)) / float64(n))"},
		"sub_min_typed":          {src: "func f(n uint, k uint64) uint64 { return 1<<n - min(k, 2) }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB(1, 0, 1<<n, min(k, 2))"},
		"sub_len_typed":          {src: "func f(n uint) int { return 1<<n - len(\"ab\") }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB(1, 0, 1<<n, len(\"ab\"))"},
		"sub_method_call":        {src: "type s struct{}\nfunc (s) min(a, b int) int { return a }\nfunc f(n uint, v s) int { return 1<<n - v.min(1, 2) }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzSUB(1, 0, 1<<n, v.min(1, 2))"},
		"add_float_converted":    {src: "func f(x, y, z float64) float64 { return float64(x*y) + z }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, float64(x*y), z)"},
		"add_int_of_mul":         {src: "func f(x, y, z int) int { return x*y + z }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, x*y, z)"},
		"add_generic_int_of_mul": {src: "func f[T ~int | ~uint](a, b, c T) T { return a*b + c }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzADD(1, a*b, c)"},
		"mul_float_in_quo":       {src: "func f(x, y, z float64) float64 { return x * y / z }", tok: token.MUL, muts: []mutator.Type{ab}, refusal: "floating-point *"},
		"neg_float_alone":        {src: "func f(x, y float64) float64 { return -(x / y) }", tok: token.SUB, muts: []mutator.Type{ab}, want: "_zzNEG(1, 0, (x / y))"},
		"add_in_array_len":       {src: "func f(rows [3][4]int, i int) int { var b [len(rows[i+1])]byte; return len(b) }", tok: token.ADD, muts: []mutator.Type{ab}, want: "if _zzActive == 1 { _zzReached(); /*line :3:36*/ var b [len(rows[((i) - (1))])]byte; return len(b)  }; /*line :3:36*/"},
		"add_in_array_len_var":   {src: "var rows [3][4]int\nvar i int\nvar b [len(rows[i+1])]byte", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "inside a constant expression"},
		"nested_outer":           {src: "func f(a, b, c int) bool { return a+b < c }", tok: token.LSS, muts: []mutator.Type{cb}, want: "_zzLSS(1, 0, a+b, c)"},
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
	// untype drops info.Types of each identifier with this name.
	untype string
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
		"shl_untyped_left_foreign_ctx": {src: "import \"time\"\nfunc f(n uint) time.Duration { return 1 << n }", tok: token.SHL, muts: []mutator.Type{ib}, want: "_zzSHL[time.Duration](1, 1, n)"},
		"shl_untyped_left_alias_ctx":   {src: "type w = uint64\nfunc f(n uint) w { return 1 << n }", tok: token.SHL, muts: []mutator.Type{ib}, want: "_zzSHL[uint64](1, 1, n)"},
		"shl_untyped_left_shadowed":    {src: "func f(n uint) (r int64) { int64 := 1; _ = int64; r = 1 << n; return }", tok: token.SHL, muts: []mutator.Type{ib}, refusal: "int64 is shadowed"},
		"shl_untyped_left_no_scopes":   {src: "func f(n uint) int64 { return 1 << n }", tok: token.SHL, muts: []mutator.Type{ib}, noScopes: true, refusal: "no Scopes"},
		"shl_untyped_left_named_ctx":   {src: "type m uint16\nfunc f(n uint) m { return 1 << n }", tok: token.SHL, muts: []mutator.Type{ib}, want: "_zzSHL[m](1, 1, n)"},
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
		"shl_count_no_type":     {src: "func f(a, b int) int { return a << b }", tok: token.SHL, muts: []mutator.Type{ib}, untype: "b", refusal: "without type information"},
		"land_named_nested_lor": {src: "type nb bool\nfunc f(a, b, c nb) nb { return a && (b || c) }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, a) && _zzXor(1, (b || c)))"},
		"land_named_receive":    {src: "type nb bool\nfunc f(a nb, c chan nb) nb { return a && <-c }", tok: token.LAND, muts: []mutator.Type{il}, want: "_zzXor(1, _zzXor(1, a) && _zzXor(1, <-c))"},
		"land_named_not_const":  {src: "type nb bool\nfunc f(a nb) nb { return a && !true }", tok: token.LAND, muts: []mutator.Type{il}, refusal: "may be untyped"},
		"shl_wrong_mutator":     {src: "func f(a, b int) int { return a << b }", tok: token.SHL, muts: []mutator.Type{cn}, refusal: "no form"},
		"land_wrong_mutator":    {src: "func f(a, b bool) bool { return a && b }", tok: token.LAND, muts: []mutator.Type{cn}, refusal: "no form"},
		"land_named_untyped":    {src: "type nb bool\nfunc f(a nb) nb { return a && true }", tok: token.LAND, muts: []mutator.Type{il}},
		"lor_named_comparisons": {src: "type nb bool\nfunc f(i, j int) nb { return i == 1 || j == 2 }", tok: token.LOR, muts: []mutator.Type{il}},
	}
	runRewriterCases(t, cases)
}

// TestNewRewriterConstants checks the text a constant becomes.
func TestNewRewriterConstants(t *testing.T) {
	t.Parallel()
	ab := mutator.ArithmeticBase
	cn := mutator.ConditionalsNegation
	ib := mutator.InvertBitwise
	body := func(size int) string {
		return "const c = 1 + 2; return `" + strings.Repeat("a", size-len("const c = 1 + 2; return ``")) + "`"
	}
	runRewriterCases(t, map[string]rewriterCase{
		"typed":            {src: "import \"time\"\nfunc f() time.Duration { return 2 * time.Second }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzConst(1, 2 * time.Second, ((2) / (time.Second)))"},
		"context":          {src: "func f() uint8 { return 6 / 2 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzConst[uint8](1, 6 / 2, ((6) * (2)))"},
		"alias":            {src: "type a = int8\nfunc f() a { return 6 / 2 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzConst[int8](1, 6 / 2, ((6) * (2)))"},
		"foreign_context":  {src: "import \"time\"\nfunc f() time.Duration { return 6 / 2 }", tok: token.QUO, muts: []mutator.Type{ab}, want: "_zzConst[time.Duration](1, 6 / 2, ((6) * (2)))"},
		"keeps_grouping":   {src: "func f() int { return 1 + 6&3 }", tok: token.AND, muts: []mutator.Type{ib}, want: "_zzConst[int](1, 1 + 6&3, 1 + ((6) | (3)))"},
		"whole_expression": {src: "func f(x int) int { return x - (2 + (3 * 4)) }", tok: token.MUL, muts: []mutator.Type{ab}, want: "_zzConst[int](1, (2 + (3 * 4)), (2 + (((3) / (4)))))"},
		"bool":             {src: "func f() bool { return 1 == 2 }", tok: token.EQL, muts: []mutator.Type{cn}, want: "_zzConst(1, 1 == 2, ((1) != (2)))"},
		"named_bool":       {src: "type nb bool\nfunc f() nb { return 1 == 2 }", tok: token.EQL, muts: []mutator.Type{cn}, want: "_zzConst[nb](1, 1 == 2, ((1) != (2)))"},
		"lines":            {src: "func f() int {\n\treturn 1 + // c\n\t\tlen(`a\n\"`)\n}", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzConst(1, 1 + // c\n\t\tlen(`a\n\"`), ( ( 1 ) - ( len ( \"a\\n\\\"\" ) ) ))"},
		"map_key":          {src: "var m = map[int]int{1 + 2: 3}", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzConst[int](1, 1 + 2, ((1) - (2)))"},
		"in_len":           {src: "func f(x int) int { return len([1]int{x + 1}) }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzConst(1, len([1]int{x + 1}), len([1]int{((x) - (1))}))"},
		"statement_in_len": {src: "func f(x int) int { return len([1]func(){func() { x++ }}) }", tok: token.INC, muts: []mutator.Type{mutator.IncrementDecrement}, refusal: "inside a constant"},
		"local_const":      {src: "func f(x int) int { const c = 1 + 2; return x * c }", tok: token.ADD, muts: []mutator.Type{ab}, want: "if _zzActive == 1 { _zzReached(); /*line :3:20*/ const c = ((1) - (2)); return x * c  }; /*line :3:20*/"},
		"local_length":     {src: "func f() {\n\tvar a [-1 + 2]int\n\t_ = a // end\n}", tok: token.ADD, muts: []mutator.Type{ab}, want: "if _zzActive == 1 { _zzReached(); /*line :3:11*/\n\tvar a [((-1) - (2))]int\n\t_ = a // end\n; return }; /*line :3:11*/"},
		"local_const_id":   {src: "func f() { const c = 1 + 2 }", tok: token.ADD, muts: []mutator.Type{mutator.ConditionalsBoundary}, refusal: "no form for"},
		"line_directive":   {src: "func f() {\n//line x.y:7\nconst c = 1 + 2\n}", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "constant +"},
		"line_directive_2": {src: "func f() { const c = /*line x.y:7:1*/ 1 + 2 }", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "constant +"},
		"big_body":         {src: "func f() string {" + body(256<<10+1) + "}", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "1 copies of a function body"},
		"largest_body":     {src: "func f() string {" + body(256<<10) + "}", tok: token.ADD, muts: []mutator.Type{ab}, want: "if _zzActive == 1 { _zzReached(); /*line :3:18*/" + strings.Replace(body(256<<10), "1 + 2", "((1) - (2))", 1) + " }; /*line :3:18*/"},
		"local_lines":      {src: "func f() {\n\tconst c = 1 +\n\t\t(2 +\n\t\t\t3)\n}", tok: token.ADD, muts: []mutator.Type{ab}, want: "if _zzActive == 1 { _zzReached(); /*line :3:11*/\n\tconst c = (\n(1) - ((2 +\n\t\t\t3)))\n; return }; /*line :3:11*/"},
		"param_length":     {src: "func f(a [1 + 2]int) {}", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "constant +"},
		"slice_value":      {src: "func f() []int { return []int{0: 1 + 2} }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzConst[int](1, 1 + 2, ((1) - (2)))"},
		"map_key_call":     {src: "func f(g func(int) int) any { return map[int]int{g(1 + 2): 0} }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzConst[int](1, 1 + 2, ((1) - (2)))"},
		"any_conversion":   {src: "func f() any { return any(1 + 2) }", tok: token.ADD, muts: []mutator.Type{ab}, want: "_zzConst[int](1, 1 + 2, ((1) - (2)))"},
		"const_decl":       {src: "const c = 1 + 2", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "constant +"},
		"array_length":     {src: "var a [1 + 2]int", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "constant +"},
		"slice_index":      {src: "var a = []int{1 + 2: 3}", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "constant +"},
		"type_parameter":   {src: "func f[T ~float32]() T { return T((0.5 + 2)) }", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "type parameter"},
		"shadowed":         {src: "func f() (r int8) { int8 := 1; _ = int8; r = 1 + 2; return }", tok: token.ADD, muts: []mutator.Type{ab}, refusal: "int8 is shadowed"},
		"wrong_mutator":    {src: "func f() int { return 1 + 2 }", tok: token.ADD, muts: []mutator.Type{cn}, refusal: "no form"},
	})
}

// TestGroupConstantSites gathers the sites of one constant into the place of
// its first, those of constants the compiler needs by function body, and leaves
// the others.
func TestGroupConstantSites(t *testing.T) {
	t.Parallel()
	src := []byte("package p\n\nfunc f(x int) (int, int) { return x + (2*3 - 1), x - 4/2 }\n\nconst c = 1 + 2\n\n" +
		"func g() {\n\tconst a = 1 + 2\n\tvar b [2 * 3]int\n\t_, _ = b, func() { const d = 5 % 3 }\n\t_ = []int{3 - 1: 0}\n}\n")
	fset := token.NewFileSet()
	f, info := typeCheck(t, fset, "p.go", src)
	var got []string
	for _, s := range discoverGrouped(fset, f, info) {
		got = append(got, fmt.Sprintf("%s %d %d", s.Tok, len(s.Members), len(s.Muts)))
	}
	if want := []string{"+ 0 1", "ILLEGAL 2 3", "- 0 2", "ILLEGAL 1 1", "+ 0 1", "ILLEGAL 3 4", "ILLEGAL 1 1"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestRenderCopiesBeforeATouchingStatement checks that the copies of a body
// whose first statement touches its brace go before that statement's site, and
// not inside it.
func TestRenderCopiesBeforeATouchingStatement(t *testing.T) {
	t.Parallel()
	src := []byte("package p\n\nfunc f(x int) int {x++; const n = 1 + 1; return x + n}\n")
	fset := token.NewFileSet()
	f, info := typeCheck(t, fset, "p.go", src)
	rw := schemata.NewRewriter(info, []*ast.File{f}, testPrefix, &schemata.HelperSet{})
	out, errs := schemata.Render(fset, fset.File(f.Pos()), src, discoverGrouped(fset, f, info), rw)
	if len(errs) > 0 {
		t.Errorf("not placed: %v", errs)
	}
	if want := "func f(x int) int {if _zzActive == "; !strings.Contains(string(out), want) {
		t.Errorf("got %s, want %q in it", out, want)
	}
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
			for e := range info.Types {
				if id, ok := e.(*ast.Ident); ok && id.Name == tc.untype {
					delete(info.Types, e)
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
			site = schemata.GroupConstantSites(fset, info, files, []schemata.Site{site})[0]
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

// TestNewRewriterRefusesMutantIDZero refuses a site with a mutant whose ID
// the helpers would read as "no mutant": it could never run.
func TestNewRewriterRefusesMutantIDZero(t *testing.T) {
	t.Parallel()
	for name, sum := range map[string]string{"variables": "a + b", "constant": "2 + 3"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := []byte("package p\n\nfunc f(a, b int) int { return " + sum + " }\n")
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, "p.go", src)
			sites := discoverGrouped(fset, f, info)
			for _, s := range slices.Concat(sites, sites[0].Members) {
				for i := range s.Muts {
					s.Muts[i].ID = 0
				}
			}
			rw := schemata.NewRewriter(info, []*ast.File{f}, testPrefix, &schemata.HelperSet{})
			_, err := rw(sites[0], func(n ast.Node) string {
				return string(src[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])
			})
			if !errors.Is(err, schemata.ErrUnsupported) || !strings.Contains(err.Error(), "IDs start at 1") {
				t.Errorf("got %v, want ErrUnsupported naming the ID rule", err)
			}
		})
	}
}

func TestNewRewriterRefusesOtherNodes(t *testing.T) {
	t.Parallel()
	site := schemata.Site{Node: &ast.Ident{Name: "x"}, Tok: token.ADD, Muts: []schemata.Mutant{{ID: 1, Type: mutator.ArithmeticBase}}}
	statement := schemata.Site{Node: &ast.EmptyStmt{}, Muts: site.Muts, Members: []schemata.Site{site}}
	rw := schemata.NewRewriter(newInfo(), nil, testPrefix, &schemata.HelperSet{})
	for _, s := range []schemata.Site{site, statement} {
		if _, err := rw(s, func(ast.Node) string { return "" }); !errors.Is(err, schemata.ErrUnsupported) {
			t.Errorf("%T: got %v, want ErrUnsupported", s.Node, err)
		}
	}
}

// TestNewRewriterAfterKeyword renders a site that follows its keyword with
// no space between them (#595, found by FuzzSchemaTypeChecks): the helper
// call must not fuse with the keyword, so the schema still type-checks.
func TestNewRewriterAfterKeyword(t *testing.T) {
	t.Parallel()
	src := []byte("package A\nfunc X2z() {\na :=1\n  if+a !=000{ }} ")
	fset := token.NewFileSet()
	f, info := typeCheck(t, fset, "p.go", src)
	sites := discoverGrouped(fset, f, info)
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fset, fset.File(f.Pos()), src, sites, schemata.NewRewriter(info, []*ast.File{f}, testPrefix, h))
	if len(errs) != 0 {
		t.Fatalf("SiteErrors: %v", errs)
	}
	if !strings.Contains(string(out), "if "+testPrefix) {
		t.Errorf("the helper call is not kept apart from if:\n%s", out)
	}
	files := map[string][]byte{"p.go": out, "helpers.go": helperFile(t, h, "A", testPrefix)}
	if _, _, err := checkPackage(token.NewFileSet(), files); err != nil {
		t.Errorf("schema does not type-check: %v\n%s", err, out)
	}
}
