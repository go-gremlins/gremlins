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
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// Mirrors of the helper constraints, for checking an operand type against
// them before a call the compiler would reject is emitted.
var (
	integerKinds = []types.BasicKind{
		types.Int, types.Int8, types.Int16, types.Int32, types.Int64,
		types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uint64, types.Uintptr,
	}
	integerConstraint = constraint(integerKinds...)
	numberConstraint  = constraint(append(integerKinds[:len(integerKinds):len(integerKinds)],
		types.Float32, types.Float64, types.Complex64, types.Complex128)...)
	orderedConstraint = constraint(append(integerKinds[:len(integerKinds):len(integerKinds)],
		types.Float32, types.Float64, types.String)...)
)

// constraint is the interface ~k1 | ~k2 | ... over basic kinds.
func constraint(kinds ...types.BasicKind) *types.Interface {
	terms := make([]*types.Term, len(kinds))
	for i, k := range kinds {
		terms[i] = types.NewTerm(true, types.Typ[k])
	}
	it := types.NewInterfaceType(nil, []types.Type{types.NewUnion(terms)})
	it.Complete()

	return it
}

// untypedBuiltins are the builtins whose result is an untyped constant when
// every argument is one.
var untypedBuiltins = map[string]bool{"min": true, "max": true, "real": true, "imag": true, "complex": true}

// floatKinds are the kinds whose arithmetic the compiler may fuse.
var floatKinds = []types.BasicKind{types.Float32, types.Float64, types.Complex64, types.Complex128}

// orderedHelpers names the comparison helper of each ordered operator.
var orderedHelpers = map[token.Token]string{
	token.LSS: "LSS", token.LEQ: "LEQ", token.GTR: "GTR", token.GEQ: "GEQ",
}

// arithHelpers names the ARITHMETIC_BASE helper of each binary operator but
// -, which INVERT_NEGATIVES shares and SUB handles.
var arithHelpers = map[token.Token]string{
	token.ADD: "ADD", token.MUL: "MUL", token.QUO: "QUO", token.REM: "REM",
}

// bitwiseHelpers names the INVERT_BITWISE helper of each bitwise operator.
var bitwiseHelpers = map[token.Token]string{
	token.AND: "AND", token.OR: "OR", token.XOR: "XOR", token.AND_NOT: "ANDNOT",
	token.SHL: "SHL", token.SHR: "SHR",
}

// srcRange is a source range that is not itself a node, passed to inner to read
// the text between and around a site's operands.
type srcRange struct{ pos, end token.Pos }

func (s srcRange) Pos() token.Pos { return s.pos }
func (s srcRange) End() token.Pos { return s.end }

// NewRewriter returns the Rewriter turning each site into a helper call, or a
// switch on the active mutant, that evaluates the operands as the original did.
// info must hold the package's Types, Uses and Scopes. A constant site is refused
// unless GroupConstantSites gathered it.
// The Rewriter is not safe for concurrent use: it records helpers in h and
// builds a parent map of files on its first call.
func NewRewriter(info *types.Info, files []*ast.File, prefix string, h *HelperSet) Rewriter {
	r := &rewriter{info: info, files: files, prefix: prefix, h: h}

	return r.rewrite
}

type rewriter struct {
	info   *types.Info
	files  []*ast.File
	prefix string
	h      *HelperSet

	// parents maps each node of files to its parent, built by the first
	// call of parent.
	parents map[ast.Node]ast.Node
	// exposed holds the local variables a call may change, built by the first
	// call of shared.
	exposed map[types.Object]bool
	// uses counts the uses of each object, as Go counts them, built by the
	// first call of onlyUse.
	uses map[types.Object]int
}

func (r *rewriter) rewrite(s Site, inner func(ast.Node) string) (string, error) {
	if len(s.Muts) == 0 {
		return "", fmt.Errorf("%w: site has no mutants", ErrUnsupported)
	}
	if len(s.Members) > 0 {
		return r.constant(s, inner)
	}
	if id, ok := s.Node.(*ast.Ident); ok {
		return r.flipBoolean(s, id, inner)
	}
	if r.inConstant(s.Node) {
		return "", fmt.Errorf("%w: %s inside a constant expression", ErrUnsupported, s.Tok)
	}
	switch n := s.Node.(type) {
	case *ast.BinaryExpr:
		if err := checkTok(s, n.Op); err != nil {
			return "", err
		}
		// The | of a type union is a BinaryExpr too, but no value.
		if !r.info.Types[n].IsValue() {
			return "", fmt.Errorf("%w: %s not in a value expression", ErrUnsupported, n.Op)
		}
		if r.info.Types[n].Value != nil {
			return "", fmt.Errorf("%w: constant %s", ErrUnsupported, n.Op)
		}
		if err := r.inOrder(n); err != nil {
			return "", err
		}

		return r.binary(s, n, inner)
	case *ast.UnaryExpr:
		if err := checkTok(s, n.Op); err != nil {
			return "", err
		}
		if r.info.Types[n].Value != nil {
			return "", fmt.Errorf("%w: constant %s", ErrUnsupported, n.Op)
		}
		if err := r.inOrder(n); err != nil {
			return "", err
		}

		return r.unary(s, n, inner)
	case *ast.IncDecStmt:
		if err := checkTok(s, n.Tok); err != nil {
			return "", err
		}

		return r.incDec(s, n, inner)
	case *ast.AssignStmt:
		if err := checkTok(s, n.Tok); err != nil {
			return "", err
		}

		return r.assign(s, n, inner)
	case *ast.BranchStmt:
		if err := checkTok(s, n.Tok); err != nil {
			return "", err
		}

		return r.branch(s, n)
	}

	return "", fmt.Errorf("%w: %T site", ErrUnsupported, s.Node)
}

// checkTok refuses a site whose token is not its node's.
func checkTok(s Site, op token.Token) error {
	if s.Tok != op {
		return fmt.Errorf("%w: site token %s is not the node's %s", ErrUnsupported, s.Tok, op)
	}

	return nil
}

// ids returns the site's mutant ids in the order of types, 0 for a type
// that is absent. Any mutant of another type, a repeated type, or an ID
// below 1 (0 is how a helper hears "absent") is refused.
func ids(s Site, mts ...mutator.Type) ([]int, error) {
	out := make([]int, len(mts))
	for _, m := range s.Muts {
		i := -1
		for j, mt := range mts {
			if mt == m.Type {
				i = j
			}
		}
		switch {
		case m.ID < 1:
			return nil, fmt.Errorf("%w: mutant ID %d, but IDs start at 1", ErrUnsupported, m.ID)
		case i < 0:
			return nil, fmt.Errorf("%w: no form for %s at %s", ErrUnsupported, m.Type, s.Tok)
		case out[i] != 0:
			return nil, fmt.Errorf("%w: %s twice at one site", ErrUnsupported, m.Type)
		}
		out[i] = m.ID
	}

	return out, nil
}

// call returns prefix+name(ids..., args...) and records the helper. An
// argument that starts on a new line follows its comma directly.
func (r *rewriter) call(name string, ids []int, args ...string) string {
	return r.callAs("", name, ids, args...)
}

// callAs is call with the helper instantiated with the type targ, unless it is
// "".
func (r *rewriter) callAs(targ, name string, ids []int, args ...string) string {
	r.h.Use(name)
	if targ != "" {
		targ = "[" + targ + "]"
	}
	parts := make([]string, 0, len(ids)+len(args))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(id))
	}
	parts = append(parts, args...)
	var b strings.Builder
	b.WriteString(r.prefix + name + targ + "(")
	for i, p := range parts {
		switch {
		case i == 0:
		case strings.HasPrefix(p, "\n"):
			b.WriteString(",")
		default:
			b.WriteString(", ")
		}
		b.WriteString(p)
	}
	b.WriteString(")")

	return b.String()
}

func (r *rewriter) binary(s Site, e *ast.BinaryExpr, inner func(ast.Node) string) (string, error) {
	switch e.Op { //nolint:exhaustive // only the expression mutators' operators have forms; default refuses the rest
	case token.EQL, token.NEQ:
		id, err := ids(s, mutator.ConditionalsNegation)
		if err != nil {
			return "", err
		}
		conv, err := r.boolResult(e)
		if err != nil {
			return "", err
		}
		// The comparison stays as written, an argument of its own: no
		// operand types to match, and nothing to re-parenthesise.
		return convert(conv, r.call("Xor", id, inner(e))), nil
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		id, err := ids(s, mutator.ConditionalsBoundary, mutator.ConditionalsNegation)
		if err != nil {
			return "", err
		}
		conv, err := r.boolResult(e)
		if err != nil {
			return "", err
		}
		targ, err := r.operands(e, orderedConstraint)
		if err != nil {
			return "", err
		}

		return convert(conv, r.callAs(targ, orderedHelpers[e.Op], id, operandText(e, inner)...)), nil
	case token.SUB:
		id, err := ids(s, mutator.ArithmeticBase, mutator.InvertNegatives)
		if err != nil {
			return "", err
		}
		targ, err := r.operands(e, numberConstraint)
		if err != nil {
			return "", err
		}
		if err := r.fusesInto(e.Op, e, e.X, e.Y); err != nil {
			return "", err
		}

		return r.callAs(targ, "SUB", id, operandText(e, inner)...), nil
	case token.ADD, token.MUL, token.QUO, token.REM:
		id, err := ids(s, mutator.ArithmeticBase)
		if err != nil {
			return "", err
		}
		c := numberConstraint
		if e.Op == token.REM {
			c = integerConstraint
		}
		targ, err := r.operands(e, c)
		if err != nil {
			return "", err
		}
		if err := r.fused(e); err != nil {
			return "", err
		}
		if err := r.fusesInto(e.Op, e, e.X, e.Y); err != nil {
			return "", err
		}

		return r.callAs(targ, arithHelpers[e.Op], id, operandText(e, inner)...), nil
	case token.AND, token.OR, token.XOR, token.AND_NOT:
		id, err := ids(s, mutator.InvertBitwise)
		if err != nil {
			return "", err
		}
		targ, err := r.operands(e, integerConstraint)
		if err != nil {
			return "", err
		}

		return r.callAs(targ, bitwiseHelpers[e.Op], id, operandText(e, inner)...), nil
	case token.SHL, token.SHR:
		id, err := ids(s, mutator.InvertBitwise)
		if err != nil {
			return "", err
		}

		return r.shift(e, id, inner)
	case token.LAND, token.LOR:
		id, err := ids(s, mutator.InvertLogical)
		if err != nil {
			return "", err
		}
		if err := r.logicalOperands(e); err != nil {
			return "", err
		}
		// l && r is Xor(id, Xor(id, l) && Xor(id, r)): with the mutant
		// active, !(!l && !r), which is l || r and, like it, evaluates r
		// only when l is false; and l || r likewise becomes l && r.
		ops := operandText(e, inner)
		x, y := r.call("Xor", id, ops[0]), r.call("Xor", id, ops[1])

		return r.call("Xor", id, x+" "+e.Op.String()+" "+y), nil
	default:
		return "", fmt.Errorf("%w: binary %s", ErrUnsupported, e.Op)
	}
}

// shift rewrites a non-constant shift. A constant left operand takes its type
// from the context, so the helper is instantiated with it explicitly.
func (r *rewriter) shift(e *ast.BinaryExpr, id []int, inner func(ast.Node) string) (string, error) {
	l, c := r.info.Types[e.X], r.info.Types[e.Y]
	if l.Type == nil || c.Type == nil {
		return "", fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	// An untyped constant count is inferred as its default type: int or
	// rune, both integers; a float (x << 2.0, legal Go) would not be.
	if k := basicKind(c.Type); untyped(c.Type) && k != types.UntypedInt && k != types.UntypedRune {
		return "", fmt.Errorf("%w: shift count of type %v", ErrUnsupported, c.Type)
	} else if !untyped(c.Type) {
		if err := satisfies(c.Type, integerConstraint); err != nil {
			return "", err
		}
	}
	name := bitwiseHelpers[e.Op]
	if l.Value == nil {
		if err := satisfies(l.Type, integerConstraint); err != nil {
			return "", err
		}

		return r.call(name, id, operandText(e, inner)...), nil
	}
	// The context of a constant shift is an integer type, or it would not
	// compile.
	targ, err := r.typeName(r.info.Types[e].Type, e.Pos())
	if err != nil {
		return "", err
	}

	return r.callAs(targ, name, id, operandText(e, inner)...), nil
}

// logicalOperands refuses a && or || in a named-bool context with an operand that
// may be untyped: Xor would return plain bool there.
func (r *rewriter) logicalOperands(e *ast.BinaryExpr) error {
	t := r.info.Types[e].Type
	if t == nil {
		return fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	if types.Identical(t, types.Typ[types.Bool]) || types.Identical(t, types.Typ[types.UntypedBool]) {
		return nil
	}
	if !r.typedBool(e.X) || !r.typedBool(e.Y) {
		return fmt.Errorf("%w: %s of type %v with an operand that may be untyped", ErrUnsupported, e.Op, t)
	}

	return nil
}

// typedBool reports whether the boolean x is certainly typed: a variable, a
// typed constant, a field, a call, an index, a dereference, a type
// assertion, a receive, or ! or a logical operator over such operands.
func (r *rewriter) typedBool(x ast.Expr) bool {
	switch x := ast.Unparen(x).(type) {
	case *ast.Ident:
		return r.typedObject(x)
	case *ast.SelectorExpr:
		if _, ok := r.info.Selections[x]; ok {
			return true
		}

		return r.typedObject(x.Sel)
	case *ast.CallExpr:
		return !r.info.Types[x.Fun].IsBuiltin()
	case *ast.IndexExpr, *ast.StarExpr, *ast.TypeAssertExpr:
		return true
	case *ast.UnaryExpr:
		return x.Op == token.ARROW || x.Op == token.NOT && r.typedBool(x.X)
	case *ast.BinaryExpr:
		return (x.Op == token.LAND || x.Op == token.LOR) && r.typedBool(x.X) && r.typedBool(x.Y)
	}

	return false
}

// typedObject reports whether id names a variable or a typed constant.
func (r *rewriter) typedObject(id *ast.Ident) bool {
	switch obj := r.info.Uses[id].(type) {
	case *types.Var:
		return true
	case *types.Const:
		return !untyped(obj.Type())
	}

	return false
}

// operandText splits e's text at its operator, dropping the spaces around it
// but keeping line breaks and comments.
func operandText(e *ast.BinaryExpr, inner func(ast.Node) string) []string {
	opEnd := e.OpPos + token.Pos(len(e.Op.String()))

	return []string{
		strings.TrimRight(inner(srcRange{e.Pos(), e.OpPos}), " \t"),
		strings.TrimLeft(inner(srcRange{opEnd, e.End()}), " \t"),
	}
}

// boolResult returns the type a comparison's helper call, which returns
// bool, is converted to (see namedBool).
func (r *rewriter) boolResult(e ast.Expr) (string, error) {
	return namedBool(r.info, e, r.nonParenParent(e), r.spellAt(e.Pos()))
}

// nonParenParent returns e's nearest ancestor that is not a parenthesis, or nil.
func (r *rewriter) nonParenParent(e ast.Expr) ast.Node {
	n, _ := r.parent(e)
	for {
		p, paren := n.(*ast.ParenExpr)
		if !paren {
			return n
		}
		n = r.parents[p]
	}
}

// operands refuses a binary site unless both operands have one type, satisfying c,
// for the helper's type parameter. It returns that type when the call must name
// it, or "" when it is inferred.
func (r *rewriter) operands(e *ast.BinaryExpr, c *types.Interface) (string, error) {
	l, rt := r.info.Types[e.X].Type, r.info.Types[e.Y].Type
	if l == nil || rt == nil {
		return "", fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	// Both operands of a site that compiles have one type, unless one is an
	// untyped constant.
	if untyped(l) {
		l = rt
	}
	if err := satisfies(l, c); err != nil {
		return "", err
	}
	// The checker records an untyped operand with the type the context gave
	// it, but as a helper argument it takes its default type: 1<<n - 1 in a
	// uint64 context would become SUB(id, 1<<n, 1), an int.
	if r.untypedInSource(e.X) && r.untypedInSource(e.Y) {
		return r.typeName(l, e.Pos())
	}

	return "", nil
}

// fused refuses a floating-point * the compiler may fuse into a later add as
// one multiply-add that rounds once: x*y + z, z += x*y, and t := x*y used in
// t + z are each one FMADD on arm64, ppc64le, s390x and riscv64. A product
// returned by a helper call rounds on its own, so with no mutant active the
// last bit could differ. Only a conversion, float64(x*y), already forbids
// the fusion. The add or subtract a * flows into is refused by fusesInto.
func (r *rewriter) fused(e *ast.BinaryExpr) error {
	if e.Op != token.MUL || !r.isFloat(e) {
		return nil
	}
	if call, ok := r.nonParenParent(e).(*ast.CallExpr); ok && len(call.Args) == 1 && r.info.Types[call.Fun].IsType() {
		return nil
	}

	return fmt.Errorf("%w: floating-point * outside a conversion, which the compiler may fuse into an add", ErrUnsupported)
}

// fusesInto refuses a floating-point + or - (or += and -=) with a * operand,
// or the negation of one. Through a helper the add fuses with the * only
// once the helper is inlined, which -gcflags=-l or a helper past the
// inlining budget prevents; then the schema rounds twice where the original
// rounds once. A * in a conversion, float64(x*y), never fuses.
func (r *rewriter) fusesInto(op token.Token, e ast.Expr, operands ...ast.Expr) error {
	switch op { //nolint:exhaustive // only an add or subtract fuses with a *
	case token.ADD, token.SUB, token.ADD_ASSIGN, token.SUB_ASSIGN:
	default:
		return nil
	}
	isProduct := func(x ast.Expr) bool { return r.info.Types[x].Value == nil && isMul(x) }
	if !r.isFloat(e) || !slices.ContainsFunc(operands, isProduct) {
		return nil
	}

	return fmt.Errorf("%w: floating-point %s of a * the compiler may fuse", ErrUnsupported, op)
}

// isMul reports whether x is a *, under any parentheses and unary + or -.
func isMul(x ast.Expr) bool {
	x = ast.Unparen(x)
	if u, ok := x.(*ast.UnaryExpr); ok && (u.Op == token.SUB || u.Op == token.ADD) {
		return isMul(u.X)
	}
	b, ok := x.(*ast.BinaryExpr)

	return ok && b.Op == token.MUL
}

// isFloat reports whether e has a floating-point or complex type, or is a
// type parameter that may be one.
func (r *rewriter) isFloat(e ast.Expr) bool {
	t := r.info.Types[e].Type
	if t == nil {
		return false
	}
	if tp, ok := t.(*types.TypeParam); ok {
		c, _ := tp.Constraint().Underlying().(*types.Interface)

		return c != nil && slices.ContainsFunc(floatKinds, func(k types.BasicKind) bool { return types.Satisfies(types.Typ[k], c) })
	}
	b, ok := t.Underlying().(*types.Basic)

	return ok && b.Info()&(types.IsFloat|types.IsComplex) != 0
}

// untypedInSource reports whether x, written as a helper argument, would be
// untyped: an untyped constant, or a non-constant shift of one, alone or in
// arithmetic with other such operands. The checker's recorded type is the
// one the context gave it, so x is read from its source.
func (r *rewriter) untypedInSource(x ast.Expr) bool {
	switch x := ast.Unparen(x).(type) {
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		c, ok := r.info.Uses[x].(*types.Const)

		return ok && untyped(c.Type())
	case *ast.SelectorExpr:
		c, ok := r.info.Uses[x.Sel].(*types.Const)

		return ok && untyped(c.Type())
	case *ast.UnaryExpr:
		// Only + - ^ apply to a number: ! & and <- never reach an untyped
		// numeric operand.
		return r.untypedInSource(x.X)
	case *ast.CallExpr:
		// min, max, real, imag and complex of untyped constants are untyped
		// constants; len, cap and every other call have a type.
		fun, ok := ast.Unparen(x.Fun).(*ast.Ident)
		if b, isBuiltin := r.info.Uses[fun].(*types.Builtin); !ok || !isBuiltin || !untypedBuiltins[b.Name()] {
			return false
		}

		return !slices.ContainsFunc(x.Args, func(a ast.Expr) bool { return !r.untypedInSource(a) })
	case *ast.BinaryExpr:
		switch x.Op { //nolint:exhaustive // only arithmetic keeps an operand untyped
		case token.SHL, token.SHR:
			return r.untypedInSource(x.X)
		case token.ADD, token.SUB, token.MUL, token.QUO, token.REM,
			token.AND, token.OR, token.XOR, token.AND_NOT:
			return r.untypedInSource(x.X) && r.untypedInSource(x.Y)
		}
	}

	return false
}

// inConstant reports whether n lies inside a constant expression, such as
// len of an array, which a helper call would make non-constant.
func (r *rewriter) inConstant(n ast.Node) bool {
	for p, ok := r.parent(n); ok; p, ok = r.parent(p) {
		if e, isExpr := p.(ast.Expr); isExpr && r.info.Types[e].Value != nil {
			return true
		}
	}

	return false
}

func satisfies(t types.Type, c *types.Interface) error {
	if !types.Satisfies(t, c) {
		return fmt.Errorf("%w: operand type %v outside the helper's constraint %v", ErrUnsupported, t, c)
	}

	return nil
}

func basicKind(t types.Type) types.BasicKind {
	if b, ok := t.(*types.Basic); ok {
		return b.Kind()
	}

	return types.Invalid
}

func untyped(t types.Type) bool {
	b, ok := t.(*types.Basic)

	return ok && b.Info()&types.IsUntyped != 0
}

func (r *rewriter) unary(s Site, e *ast.UnaryExpr, inner func(ast.Node) string) (string, error) {
	var name string
	var id []int
	var err error
	switch e.Op { //nolint:exhaustive // only - and + are unary sites; default refuses the rest
	case token.SUB:
		name = "NEG"
		id, err = ids(s, mutator.ArithmeticBase, mutator.InvertNegatives)
	case token.ADD:
		name = "POS"
		id, err = ids(s, mutator.ArithmeticBase)
	default:
		return "", fmt.Errorf("%w: unary %s", ErrUnsupported, e.Op)
	}
	if err != nil {
		return "", err
	}
	t := r.info.Types[e.X].Type
	// An untyped constant operand makes the site constant, refused earlier;
	// a shift of one takes its type from the context (see operands).
	if t == nil {
		return "", fmt.Errorf("%w: unary operand without type information", ErrUnsupported)
	}
	if err := satisfies(t, numberConstraint); err != nil {
		return "", err
	}
	if r.isFloat(e) && isMul(e.X) {
		return "", fmt.Errorf("%w: unary %s of a floating-point * the compiler may fuse", ErrUnsupported, e.Op)
	}
	// The operand with any space after the operator dropped, line breaks and
	// comments kept.
	x := strings.TrimLeft(inner(srcRange{e.OpPos + 1, e.End()}), " \t")

	targ := ""
	if r.untypedInSource(e.X) {
		if targ, err = r.typeName(t, e.Pos()); err != nil {
			return "", err
		}
	}

	return r.callAs(targ, name, id, x), nil
}

// incDec rewrites x++ / x-- as a helper call taking &x, or the map and key for a
// map entry.
func (r *rewriter) incDec(s Site, st *ast.IncDecStmt, inner func(ast.Node) string) (string, error) {
	id, err := ids(s, mutator.IncrementDecrement)
	if err != nil {
		return "", err
	}
	inc := strconv.FormatBool(st.Tok == token.INC)
	t := r.info.Types[st.X].Type
	if t == nil {
		return "", fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	if err := satisfies(t, numberConstraint); err != nil {
		return "", err
	}
	args, onMap, ok := r.target(st.X, inner)
	if !ok {
		return "", fmt.Errorf("%w: %s operand neither addressable nor a map entry", ErrUnsupported, st.Tok)
	}
	name := "IncDec"
	if onMap {
		name = "IncDecMap"
	}

	return r.call(name, id, append(args, inc)...), nil
}

// isMap reports whether x has a map type, refusing a type parameter whose core
// type is a map, which IncDecMap's type arguments cannot be inferred from.
func (r *rewriter) isMap(x ast.Expr) bool {
	t := r.info.Types[x].Type
	if t == nil {
		return false
	}
	if _, ok := t.(*types.TypeParam); ok {
		return false
	}
	_, ok := t.Underlying().(*types.Map)

	return ok
}
