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

	"github.com/go-gremlins/gremlins/internal/coverage"
)

// funcLitGaps lists the source of file that sits between and after the function literals of a
// statement, up to the end of the statement's header, when the coverage profile shows that
// statement ran. Go's profile ends a statement's block at its first literal's body, gives each
// literal body blocks of its own, and opens the next block at the next statement, so those gaps
// are in no block although they run whenever the statement does.
func funcLitGaps(set *token.FileSet, file *ast.File, cov coverage.Profile) []span {
	var spans []span
	ast.Inspect(file, func(node ast.Node) bool {
		parts, end, ok := header(node)
		if !ok {
			return true
		}
		lits := funcLits(parts)
		if len(lits) == 0 || !cov.IsCovered(set.Position(lits[0].Pos())) {
			return true
		}
		for i, lit := range lits[:len(lits)-1] {
			spans = append(spans, span{lit.End(), lits[i+1].Pos()})
		}
		spans = append(spans, span{lits[len(lits)-1].End(), end})

		return true
	})

	return spans
}

// header returns the parts of a statement that share its coverage block, and where that block
// would end without function literals: the body's brace for a compound statement, the
// statement's end otherwise.
func header(node ast.Node) ([]ast.Node, token.Pos, bool) {
	switch s := node.(type) {
	case *ast.IfStmt:
		return []ast.Node{s.Init, s.Cond}, s.Body.Lbrace, true
	case *ast.ForStmt:
		return []ast.Node{s.Init, s.Cond, s.Post}, s.Body.Lbrace, true
	case *ast.RangeStmt:
		return []ast.Node{s.Key, s.Value, s.X}, s.Body.Lbrace, true
	case *ast.SwitchStmt:
		return []ast.Node{s.Init, s.Tag}, s.Body.Lbrace, true
	case *ast.TypeSwitchStmt:
		return []ast.Node{s.Init, s.Assign}, s.Body.Lbrace, true
	case *ast.AssignStmt, *ast.ExprStmt, *ast.ReturnStmt, *ast.DeclStmt,
		*ast.SendStmt, *ast.IncDecStmt, *ast.GoStmt, *ast.DeferStmt:
		return []ast.Node{s}, s.End(), true
	}

	return nil, token.NoPos, false
}

// funcLits lists, in source order, the function literals in parts that are not inside another
// literal: a nested literal belongs to a statement of its own.
func funcLits(parts []ast.Node) []*ast.FuncLit {
	var lits []*ast.FuncLit
	for _, part := range parts {
		if part == nil {
			continue
		}
		ast.Inspect(part, func(node ast.Node) bool {
			lit, ok := node.(*ast.FuncLit)
			if ok {
				lits = append(lits, lit)
			}

			return !ok
		})
	}

	return lits
}
