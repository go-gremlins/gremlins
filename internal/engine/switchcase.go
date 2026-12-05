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

// span is the extent of source a coverage run proves was evaluated although no block holds it.
type span struct{ from, to token.Pos }

// evaluatedCases lists the case expressions of file the coverage profile proves were evaluated.
// Go's profile opens a clause's block at its body, so the bodies that ran stand in for the cases.
func evaluatedCases(set *token.FileSet, file *ast.File, cov coverage.Profile) []span {
	var spans []span
	ast.Inspect(file, func(node ast.Node) bool {
		if sw, ok := node.(*ast.SwitchStmt); ok {
			spans = append(spans, switchEvaluatedCases(set, sw, cov)...)
		}

		return true
	})

	return spans
}

// switchEvaluatedCases proves a clause's first expression by its own body, and every expression
// of a clause by a later clause's body or the default's; a switch holding fallthrough proves none.
func switchEvaluatedCases(set *token.FileSet, sw *ast.SwitchStmt, cov coverage.Profile) []span {
	var cases []*ast.CaseClause
	var ran []bool
	last := -1
	for _, stmt := range sw.Body.List {
		clause, _ := stmt.(*ast.CaseClause) // a switch body holds only case clauses
		if fallsThrough(clause) {
			return nil
		}
		if clause.List == nil {
			if bodyRan(set, clause, cov) {
				last = len(sw.Body.List)
			}

			continue
		}
		cases = append(cases, clause)
		ran = append(ran, bodyRan(set, clause, cov))
		if ran[len(ran)-1] {
			last = max(last, len(cases)-1)
		}
	}

	var spans []span
	for i, clause := range cases {
		switch {
		case i < last:
			spans = append(spans, span{clause.List[0].Pos(), clause.List[len(clause.List)-1].End()})
		case ran[i]:
			spans = append(spans, span{clause.List[0].Pos(), clause.List[0].End()})
		}
	}

	return spans
}

// bodyRan reads whether a clause's body ran: its block starts at the first statement, or just
// after the colon when the body is empty.
func bodyRan(set *token.FileSet, clause *ast.CaseClause, cov coverage.Profile) bool {
	start := clause.Colon + 1
	if len(clause.Body) > 0 {
		start = clause.Body[0].Pos()
	}

	return cov.IsCovered(set.Position(start))
}

func fallsThrough(clause *ast.CaseClause) bool {
	if len(clause.Body) == 0 {
		return false
	}
	branch, ok := clause.Body[len(clause.Body)-1].(*ast.BranchStmt)

	return ok && branch.Tok == token.FALLTHROUGH
}

func inSpans(spans []span, pos token.Pos) bool {
	for _, s := range spans {
		if pos < s.from {
			continue
		}
		//nomutant:conditionals-boundary a case expression's End is "," or ":", never an operator
		if pos < s.to {
			return true
		}
	}

	return false
}
