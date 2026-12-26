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
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"os"
	"slices"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// errNotViable drops a mutant that does not compile on its own.
var errNotViable = errors.New("schemata: the mutant does not compile")

// dropNotViable takes the mutants out of sites that the compiler rejects and
// the schema would not: Go computes and checks a constant, as in x / (4&1),
// a[len(a)+1] or two equal cases, but not the result of a helper call. And Go
// refuses an unused variable, as n = 1 can leave n, but the schema keeps the
// n += 1 that uses it. The engine does not ask about every one. The per-mutant
// runner finds such a mutant NOT VIABLE. A mutant is checked by type-checking
// pkg with its operator changed, until ctx ends.
func dropNotViable(ctx context.Context, pkg *packages.Package, sites []Site) ([]Site, []SiteError) {
	imports := importMap{}
	for _, p := range pkg.Types.Imports() {
		imports[p.Path()] = p
	}
	// No GoVersion: a wrong one could reject legal source.
	conf := types.Config{Importer: imports, Sizes: pkg.TypesSizes}

	return dropFailing(pkg.TypesInfo, pkg.Syntax, sites, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := conf.Check(pkg.PkgPath, pkg.Fset, pkg.Syntax, nil)

		return err
	})
}

// dropFailing takes the mutants out of sites for which check fails while their
// operator is changed in the syntax files. It asks only about those whose error
// the schema would hide.
func dropFailing(info *types.Info, files []*ast.File, sites []Site, check func() error) ([]Site, []SiteError) {
	r := &rewriter{info: info, files: files}
	var kept []Site
	var dropped []SiteError
	for _, s := range sites {
		if id, ok := s.Node.(*ast.Ident); ok {
			s, errs := r.dropFailingFlip(s, id, check)
			dropped = append(dropped, errs...)
			if len(s.Muts) > 0 {
				kept = append(kept, s)
			}

			continue
		}
		op := r.checkedOperator(s.Node)
		if op == nil {
			kept = append(kept, s)

			continue
		}
		var muts []Mutant
		for _, m := range s.Muts {
			to, ok := constMutation(m.Type, s.Tok)
			if !ok {
				to, ok = assignMutation(m.Type, s.Tok)
			}
			if ok {
				*op = to
				err := check()
				*op = s.Tok
				if err != nil {
					alone := Site{Node: s.Node, Tok: s.Tok, Muts: []Mutant{m}}
					dropped = append(dropped, SiteError{Site: alone, Err: fmt.Errorf("%w: %w", errNotViable, err)})

					continue
				}
			}
			muts = append(muts, m)
		}
		if len(muts) > 0 {
			s.Muts = muts
			kept = append(kept, s)
		}
	}

	return kept, dropped
}

// dropFailingFlip is dropFailing for a true or false: with the other one in its
// place, a key of a map literal can repeat another, which Go refuses for
// constants and the schema hides. Go accepts a repeated boolean case.
func (r *rewriter) dropFailingFlip(s Site, id *ast.Ident, check func() error) (Site, []SiteError) {
	if !boolLiteral(id) || !r.repeatable(id) {
		return s, nil
	}
	var muts []Mutant
	var dropped []SiteError
	for _, m := range s.Muts {
		if m.Type != mutator.FlipBooleans {
			muts = append(muts, m)

			continue
		}
		name := id.Name
		id.Name = flippedBool(name)
		err := check()
		id.Name = name
		if err != nil {
			alone := Site{Node: s.Node, Tok: s.Tok, Muts: []Mutant{m}}
			dropped = append(dropped, SiteError{Site: alone, Err: fmt.Errorf("%w: %w", errNotViable, err)})

			continue
		}
		muts = append(muts, m)
	}
	s.Muts = muts

	return s, dropped
}

// repeatable reports whether the constant id lies in is a key of a map literal,
// where Go refuses a repeated constant.
func (r *rewriter) repeatable(id *ast.Ident) bool {
	c := r.outermostConstant(id)
	if c == nil {
		return false
	}
	kv, ok := r.nonParenParent(c).(*ast.KeyValueExpr)

	return ok && ast.Unparen(kv.Key) == ast.Unparen(c) && r.mapLiteral(r.parents[kv])
}

// checkedOperator returns the operator of n when the compiler checks the value
// of a mutant there and the schema hides it, or nil: n is in a constant or is a
// multiplication by a constant 0.
func (r *rewriter) checkedOperator(n ast.Node) *token.Token {
	inConst := r.outermostConstant(n) != nil
	switch n := n.(type) {
	case *ast.UnaryExpr:
		if inConst {
			return &n.Op
		}
	case *ast.BinaryExpr:
		if y := r.info.Types[n.Y].Value; inConst || n.Op == token.MUL && y != nil && constant.Sign(y) == 0 {
			return &n.Op
		}
	case *ast.AssignStmt:
		// In a block the schema shows a constant's error, but the whole site is dropped for it.
		if r.constantAssign(n) || r.onlyUse(n) {
			return &n.Tok
		}
	}

	return nil
}

// constantAssign reports whether a mutant of the op= statement n can fail for the
// value of its constant operand: a /= 0 from a *= 0, or a = 300 from a <<= 300,
// which overflows an int8.
func (r *rewriter) constantAssign(n *ast.AssignStmt) bool {
	y := r.info.Types[n.Rhs[0]].Value
	if y == nil {
		return false
	}
	switch n.Tok { //nolint:exhaustive // no other op= has a mutant that fails for a value
	case token.MUL_ASSIGN:
		return constant.Sign(y) == 0
	case token.SHL_ASSIGN, token.SHR_ASSIGN:
		// Every integer type holds a smaller count.
		return constant.Compare(constant.ToInt(y), token.GTR, constant.MakeInt64(math.MaxInt8))
	}

	return false
}

// onlyUse reports whether the op= statement n is the one use of a local variable,
// which = in its place would leave unused. Go accepts an unused parameter or result.
func (r *rewriter) onlyUse(n *ast.AssignStmt) bool {
	id, ok := ast.Unparen(n.Lhs[0]).(*ast.Ident)
	if !ok {
		return false
	}
	v, ok := r.info.Uses[id].(*types.Var)
	if !ok || v.Kind() != types.LocalVar {
		return false
	}
	if r.uses == nil {
		r.uses = map[types.Object]int{}
		for id, obj := range r.info.Uses {
			if !r.assigned(id) {
				r.uses[obj]++
			}
		}
	}

	return r.uses[v] == 1
}

// assigned reports whether id is only assigned to, by =, := or a range clause: Go
// does not count that as a use.
func (r *rewriter) assigned(id *ast.Ident) bool {
	isID := func(x ast.Expr) bool { return ast.Unparen(x) == id }
	switch p := r.nonParenParent(id).(type) {
	case *ast.AssignStmt:
		return (p.Tok == token.ASSIGN || p.Tok == token.DEFINE) && slices.ContainsFunc(p.Lhs, isID)
	case *ast.RangeStmt:
		return !isID(p.X)
	}

	return false
}

// importMap imports the packages a loaded package already has.
type importMap map[string]*types.Package

// Import implements types.Importer.
func (m importMap) Import(path string) (*types.Package, error) {
	if p := m[path]; p != nil {
		return p, nil
	}

	return nil, os.ErrNotExist
}
