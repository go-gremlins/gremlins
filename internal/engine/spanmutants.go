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

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// spanMutation replaces the source from start to end with text: a mutation no
// swap of one operator token can make, such as a returned expression made a
// constant.
type spanMutation struct {
	text  string
	mt    mutator.Type
	start token.Pos
	end   token.Pos
}

// spanMutations returns the span mutants node holds.
func spanMutations(node ast.Node) []spanMutation {
	switch n := node.(type) {
	case *ast.FuncDecl:
		return boolReturns(n.Type, n.Body)
	case *ast.FuncLit:
		return boolReturns(n.Type, n.Body)
	default:
		return nil
	}
}

// boolReturns makes each expression a function whose one result is a bool
// returns into true, and into false, unless it already is that constant.
func boolReturns(fn *ast.FuncType, body *ast.BlockStmt) []spanMutation {
	if body == nil || !returnsOneBool(fn) {
		return nil
	}
	var mutations []spanMutation
	ast.Inspect(body, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.FuncLit:
			// Its returns are its own, and mutations visits it.
			return false
		case *ast.ReturnStmt:
			// A bare return of a named result has no expression to replace.
			if len(n.Results) != 1 {
				return false
			}
			expr := n.Results[0]
			for _, constant := range []string{"true", "false"} {
				if id, ok := expr.(*ast.Ident); ok && id.Name == constant {
					continue
				}
				mutations = append(mutations, spanMutation{
					mt: mutator.ReturnBool, start: expr.Pos(), end: expr.End(), text: constant,
				})
			}

			return false
		}

		return true
	})

	return mutations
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
