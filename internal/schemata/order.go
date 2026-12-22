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
	"go/constant"
	"go/token"
	"go/types"
	"slices"
)

// Go leaves open whether x*2 in x*2 + f() is evaluated before or after the call
// to f, and gc does the latter: it makes a statement's calls first, in order, and
// computes the rest after them. A helper is a call too. So in MUL(x, 2) + f() it
// reads x before f can change it, QUO(x, y) + f() panics before f runs, and
// s[i] + QUO(x, y) divides by zero where the original's index was out of range.

// inOrder refuses an expression site whose helper would run at another moment
// than the operator does, when that could show.
func (r *rewriter) inOrder(site ast.Expr) error {
	if b, ok := site.(*ast.BinaryExpr); ok && logical(b) {
		return nil
	}
	before, after := r.neighbours(site)
	if slices.ContainsFunc(after, r.hoisted) && r.within(site, r.sensitive) {
		return fmt.Errorf("%w: a later call in the statement comes before the operation", ErrUnsupported)
	}
	mayPanic := func(e ast.Expr) bool { return r.within(e, r.panics) }
	if slices.ContainsFunc(before, mayPanic) && mayPanic(site) {
		return fmt.Errorf("%w: another operation in the statement panics before this one", ErrUnsupported)
	}

	return nil
}

// neighbours returns the expressions evaluated together with site, those written
// before it and those after it.
func (r *rewriter) neighbours(site ast.Expr) ([]ast.Expr, []ast.Expr) {
	var before, after []ast.Expr
	nodes, around := r.evaluatedWith(site)
	seen := false
	for _, n := range nodes {
		ast.Inspect(n, func(n ast.Node) bool {
			e, isExpr := n.(ast.Expr)
			switch {
			case n == site:
				seen = true
			case around[n] || !isExpr:
				return true
			case seen:
				after = append(after, e)
			default:
				before = append(before, e)
			}

			return false
		})
	}

	return before, after
}

// evaluatedWith returns what is evaluated together with e: the part of its
// statement around it, up to a call that takes e's value, or a && or || it is an
// operand of, which gc evaluates among the calls. The second result holds the
// nodes around e.
func (r *rewriter) evaluatedWith(e ast.Expr) ([]ast.Node, map[ast.Node]bool) {
	child := ast.Node(e)
	around := map[ast.Node]bool{}
	for p, _ := r.parent(child); p != nil; child, p = p, r.parents[p] {
		alone := false
		switch p := p.(type) {
		case *ast.CallExpr:
			if r.calls(p) {
				around[p] = true

				return []ast.Node{p}, around
			}
		case *ast.BinaryExpr:
			alone = logical(p)
		case *ast.AssignStmt:
			// The one variable = or := stores to comes last.
			alone = (p.Tok == token.ASSIGN || p.Tok == token.DEFINE) && len(p.Rhs) == 1 && p.Rhs[0] == child
			if !alone {
				return []ast.Node{p}, around
			}
		case *ast.SendStmt:
			return r.comms(p), around
		case *ast.ReturnStmt, *ast.IncDecStmt, *ast.ExprStmt, *ast.ValueSpec:
			return []ast.Node{p}, around
		case ast.Stmt:
			// An if, a for, a switch, a case or a range evaluates the expression alone.
			alone = true
		}
		if alone {
			break
		}
		around[p] = true
	}

	return []ast.Node{child}, around
}

// comms returns the send st or, when it is a case of a select, the sends and
// receives of all the cases: the select evaluates their operands on entry.
func (r *rewriter) comms(st *ast.SendStmt) []ast.Node {
	clause, _ := r.parents[st].(*ast.CommClause)
	if clause == nil || clause.Comm != st {
		return []ast.Node{st}
	}
	var out []ast.Node
	body, _ := r.parents[clause].(*ast.BlockStmt)
	for _, c := range body.List {
		if c, _ := c.(*ast.CommClause); c.Comm != nil {
			out = append(out, c.Comm)
		}
	}

	return out
}

// logical reports whether e is a && or a ||.
func logical(e *ast.BinaryExpr) bool { return e.Op == token.LAND || e.Op == token.LOR }

// hoisted reports whether e holds, outside function literals, a call, a receive,
// or a && or || with an operand that may panic.
func (r *rewriter) hoisted(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			found = found || r.calls(n)
		case *ast.UnaryExpr:
			found = found || n.Op == token.ARROW
		case *ast.BinaryExpr:
			found = found || logical(n) && (r.within(n.X, r.panics) || r.within(n.Y, r.panics))
		}

		return !found
	})

	return found
}

// quietBuiltins change nothing an expression can read.
var quietBuiltins = map[string]bool{
	"cap": true, "complex": true, "imag": true, "len": true, "make": true, "max": true, "min": true, "new": true, "real": true,
}

// calls reports whether c is a call that can do something, and not a conversion
// or a builtin that only computes.
func (r *rewriter) calls(c *ast.CallExpr) bool {
	fun := r.info.Types[c.Fun]
	quiet := fun.IsBuiltin() && quietBuiltins[types.ExprString(ast.Unparen(c.Fun))]

	return !fun.IsType() && !quiet
}

// within reports whether is holds for e or an expression in it, leaving out what
// its calls, && and || evaluate: they keep their order with or without a helper.
func (r *rewriter) within(e ast.Expr, is func(ast.Expr) bool) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			if r.calls(n) {
				return false
			}
		}
		if b, ok := n.(*ast.BinaryExpr); ok && logical(b) {
			return false
		}
		if x, ok := n.(ast.Expr); ok && is(x) {
			found = true
		}

		return !found
	})

	return found
}

// sensitive reports whether e by itself may panic, or reads what a call may
// change.
func (r *rewriter) sensitive(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		return r.shared(e)
	case *ast.IndexExpr:
		return r.isMap(e.X) || r.panics(e)
	}

	return r.panics(e)
}

// panics reports whether e by itself, or a mutant of it, may panic: a memory
// access, an integer division or a * mutated into one, a shift by a signed count,
// a comparison of interfaces, whose values may not be comparable, and the
// conversions and builtins that check their operand.
func (r *rewriter) panics(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.BinaryExpr:
		return r.operatorPanics(e)
	case *ast.SelectorExpr:
		sel := r.info.Selections[e]

		return sel != nil && sel.Indirect()
	case *ast.IndexExpr:
		switch t := typeUnder(r.info.Types[e.X].Type).(type) {
		case *types.Map:
			return holdsAny(t.Key())
		case *types.Signature:
			// The type argument of a generic function.
			return false
		}

		return r.info.Types[e].IsValue()
	case *ast.StarExpr:
		return !r.info.Types[e].IsType()
	case *ast.TypeAssertExpr, *ast.SliceExpr:
		return true
	case *ast.CallExpr:
		if r.info.Types[e.Fun].IsBuiltin() {
			return types.ExprString(ast.Unparen(e.Fun)) == "make"
		}
		// A slice converts to an array, or to a pointer to one, if long enough.
		_, fromSlice := typeUnder(r.info.Types[e.Args[0]].Type).(*types.Slice)
		_, toBasic := typeUnder(r.info.Types[e.Fun].Type).(*types.Basic)
		_, toSlice := typeUnder(r.info.Types[e.Fun].Type).(*types.Slice)

		return fromSlice && !toBasic && !toSlice
	}

	return false
}

func (r *rewriter) operatorPanics(e *ast.BinaryExpr) bool {
	x, y := r.info.Types[e.X], r.info.Types[e.Y]
	switch e.Op { //nolint:exhaustive // the others never panic on their own
	case token.MUL, token.QUO, token.REM:
		return !basicWith(x.Type, types.IsFloat|types.IsComplex) && (y.Value == nil || constant.Sign(y.Value) == 0)
	case token.SHL, token.SHR:
		return y.Value == nil && !basicWith(y.Type, types.IsUnsigned)
	case token.EQL, token.NEQ:
		return !x.IsNil() && !y.IsNil() && (holdsAny(x.Type) || holdsAny(y.Type))
	}

	return false
}

// typeUnder is t's underlying type, or nil without type information.
func typeUnder(t types.Type) types.Type {
	if t == nil {
		return nil
	}

	return t.Underlying()
}

// basicWith reports whether t is a basic type with one of the properties info. A
// type parameter is not: it may be instantiated with another.
func basicWith(t types.Type, info types.BasicInfo) bool {
	b, ok := typeUnder(t).(*types.Basic)

	return ok && b.Info()&info != 0
}

// holdsAny reports whether a value of type t may hold one of any type.
func holdsAny(t types.Type) bool {
	switch typeUnder(t).(type) {
	case *types.Basic, *types.Pointer, *types.Chan:
		return false
	}

	return true
}

// shared reports whether id is a variable that a call could change: a package's,
// or a local one that a pointer or a function literal's assignment reaches.
func (r *rewriter) shared(id *ast.Ident) bool {
	v, ok := r.info.Uses[id].(*types.Var)
	if !ok || v.IsField() {
		return false
	}
	if v.Parent() == v.Pkg().Scope() {
		return true
	}
	if r.exposed == nil {
		r.exposed = map[types.Object]bool{}
		for _, f := range r.files {
			ast.Inspect(f, r.expose)
		}
	}

	return r.exposed[v]
}

// expose records in r.exposed the variable n takes the address of, or assigns in
// a function literal that does not declare it.
func (r *rewriter) expose(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.UnaryExpr:
		if n.Op == token.AND {
			r.exposeRoot(n.X, nil)
		}
	case *ast.SliceExpr:
		// Slicing an array takes its address.
		r.exposeRoot(n.X, nil)
	case *ast.SelectorExpr:
		// So does calling a method with a pointer receiver.
		if sel := r.info.Selections[n]; sel != nil && sel.Kind() == types.MethodVal {
			r.exposeRoot(n.X, nil)
		}
	case *ast.AssignStmt:
		for _, x := range n.Lhs {
			r.exposeRoot(x, n)
		}
	case *ast.IncDecStmt:
		r.exposeRoot(n.X, n)
	case *ast.RangeStmt:
		r.exposeRoot(n.Key, n)
		r.exposeRoot(n.Value, n)
	}

	return true
}

// exposeRoot records the variable x is, or is a part of. When assigned by the
// statement at, it is only if a function literal is between at and its scope.
func (r *rewriter) exposeRoot(x ast.Expr, at ast.Stmt) {
	for {
		switch e := x.(type) {
		case *ast.ParenExpr:
			x = e.X

			continue
		case *ast.SelectorExpr:
			x = e.X

			continue
		case *ast.IndexExpr:
			x = e.X

			continue
		case *ast.Ident:
			v, ok := r.info.Uses[e].(*types.Var)
			if ok && (at == nil || r.inOtherFunc(at, v)) {
				r.exposed[v] = true
			}
		}

		return
	}
}

// inOtherFunc reports whether the innermost function literal around at does not
// declare v.
func (r *rewriter) inOtherFunc(at ast.Node, v *types.Var) bool {
	for p, ok := r.parent(at); ok; p, ok = r.parents[p] {
		if lit, isLit := p.(*ast.FuncLit); isLit {
			for s := v.Parent(); s != nil; s = s.Parent() {
				if s == r.info.Scopes[lit.Type] {
					return false
				}
			}

			return true
		}
	}

	return false
}
