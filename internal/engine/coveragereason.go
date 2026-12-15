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

// Reasons a NOT COVERED mutant gives when the coverage profile can't show it ran.
const (
	reasonOutsideFunc = "outside a function body, and no test of its package ran: add a test to the package, or suppress it with //nomutant"
	reasonSwitchCase  = "case conditions have no coverage blocks: one counts as covered once a test selects its clause, a later clause or the default; add that test, or rewrite the switch as if/else"
	reasonLaterExpr   = "a later expression of a case list has no coverage block, and its clause can be selected by an earlier one: it counts as covered once a test reaches a later clause or the default; add that test, or give it a case of its own"
)

// reasonSpan is source whose NOT COVERED mutants share a reason.
type reasonSpan struct {
	reason string
	span
}

// coverageReasons lists the source of file that no coverage block can hold: whatever lies outside
// function bodies, and the case expressions of switches that ran.
func coverageReasons(set *token.FileSet, file *ast.File, cov coverage.Profile) []reasonSpan {
	var spans []reasonSpan
	add := func(reason string, s ...span) {
		for _, sp := range s {
			spans = append(spans, reasonSpan{reason: reason, span: sp})
		}
	}
	add(reasonOutsideFunc, outsideFuncs(file)...)
	ast.Inspect(file, func(node ast.Node) bool {
		var body *ast.BlockStmt
		switch n := node.(type) {
		case *ast.SwitchStmt:
			if cov.IsCovered(set.Position(n.Switch)) {
				body = n.Body
			}
		case *ast.TypeSwitchStmt:
			if cov.IsCovered(set.Position(n.Switch)) {
				body = n.Body
			}
		}
		if body == nil {
			return true
		}
		for _, stmt := range body.List {
			if clause, _ := stmt.(*ast.CaseClause); clause.List != nil {
				add(reasonSwitchCase, evaluated(clause.List[:1])...)
				if len(clause.List) > 1 {
					add(reasonLaterExpr, evaluated(clause.List[1:])...)
				}
			}
		}

		return true
	})

	return spans
}

// outsideFuncs is the source of file outside function bodies: package-level declarations and
// function signatures. Go's coverage profile has no blocks there.
func outsideFuncs(file *ast.File) []span {
	var spans []span
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
			spans = append(spans, span{fn.Pos(), fn.Body.Lbrace})
		} else {
			spans = append(spans, evaluated([]ast.Node{decl})...)
		}
	}

	return spans
}

// coverageReason is the reason of the first span holding pos, empty when none does.
func coverageReason(spans []reasonSpan, pos token.Pos) string {
	for _, s := range spans {
		if inSpans([]span{s.span}, pos) {
			return s.reason
		}
	}

	return ""
}
