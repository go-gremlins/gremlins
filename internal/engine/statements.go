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

package engine

import (
	"go/ast"
	"go/token"
	"slices"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// StatementMutation changes a statement as no swap of one operator token can,
// such as a returned expression made a constant.
type StatementMutation struct {
	// Edits are the change, in source order. Both runners make the mutant from
	// them.
	Edits []mutator.Edit
	// Fallback makes the same mutant for the per-mutant runner where Edits
	// don't type-check, in code that always does. The schema keeps the original
	// statement, so Edits compile there. It is nil when there is no such code.
	Fallback []mutator.Edit
	Type     mutator.Type
	// Pos and End are the stretch of source the mutant is reported at, from the
	// statement's first token to its last edit.
	Pos, End token.Pos
}

// StatementMutations returns the mutations of the statements in root, a node of
// file, by statement.
func StatementMutations(file *token.File, root ast.Node) map[ast.Node][]StatementMutation {
	mutations := map[ast.Node][]StatementMutation{}
	ast.Inspect(root, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncDecl:
			boolReturns(mutations, file, n.Type, n.Body)
		case *ast.FuncLit:
			boolReturns(mutations, file, n.Type, n.Body)
		}

		return true
	})

	return mutations
}

// boolConstant is true or false, with the source that makes Go skip the
// expression after it, up to the closing parenthesis.
type boolConstant struct{ name, skip string }

var boolConstants = []boolConstant{{"true", " || ("}, {"false", " && ("}}

// boolReturns makes each expression a function whose one result is a bool
// returns into true, and into false, unless it already is that constant. Where
// a constant alone would leave a variable or an import unused, the expression
// stays after it, never evaluated: return true || (ok).
func boolReturns(mutations map[ast.Node][]StatementMutation, file *token.File, fn *ast.FuncType, body *ast.BlockStmt) {
	if body == nil || !returnsOneBool(fn) {
		return
	}
	ast.Inspect(body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncLit:
			// Its returns are its own, and StatementMutations visits it.
			return false
		case *ast.ReturnStmt:
			// A bare return of a named result has no expression to replace.
			if len(n.Results) != 1 {
				break
			}
			expr := n.Results[0]
			id, _ := expr.(*ast.Ident)
			returned := func(c boolConstant) bool { return id != nil && id.Name == c.name }
			for _, to := range boolConstants {
				if returned(to) {
					continue
				}
				plain := replaced(file, expr, n.Return, token.RETURN, to.name)
				sm := StatementMutation{Type: mutator.ReturnBool, Pos: n.Pos(), End: expr.End(), Edits: []mutator.Edit{plain}}
				if !slices.ContainsFunc(boolConstants, returned) {
					sm.Fallback = []mutator.Edit{
						{Text: plain.Text + to.skip, From: plain.From, To: plain.From},
						{Text: ")", From: plain.To, To: plain.To},
					}
				}
				mutations[n] = append(mutations[n], sm)
			}
		}

		return true
	})
}

// replaced is the edit of expr into text, with a space where expr followed the
// keyword at pos directly, as in return(x).
func replaced(file *token.File, expr ast.Expr, pos token.Pos, keyword token.Token, text string) mutator.Edit {
	if expr.Pos() == pos+token.Pos(len(keyword.String())) {
		text = " " + text
	}

	return mutator.Edit{Text: text, From: file.Offset(expr.Pos()), To: file.Offset(expr.End())}
}

// returnsOneBool reports whether a function has a single result of the
// predeclared type bool. A named type of bool is not recognised.
func returnsOneBool(fn *ast.FuncType) bool {
	if fn.Results == nil || len(fn.Results.List) != 1 || len(fn.Results.List[0].Names) > 1 {
		return false
	}
	id, ok := fn.Results.List[0].Type.(*ast.Ident)

	return ok && id.Name == "bool"
}
