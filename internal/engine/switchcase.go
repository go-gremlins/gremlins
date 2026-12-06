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

// evaluatedCases lists the case expressions and select operands of file the coverage profile
// proves were evaluated. Go's profile opens a clause's block at its body, so the bodies that ran
// stand in for the cases.
func evaluatedCases(set *token.FileSet, file *ast.File, cov coverage.Profile) []span {
	var spans []span
	ast.Inspect(file, func(node ast.Node) bool {
		switch n := node.(type) {
		case *ast.SwitchStmt:
			spans = append(spans, switchEvaluatedCases(set, n.Body, cov)...)
		case *ast.TypeSwitchStmt:
			spans = append(spans, switchEvaluatedCases(set, n.Body, cov)...)
		case *ast.SelectStmt:
			spans = append(spans, selectEvaluatedComms(set, n, cov)...)
		}

		return true
	})

	return spans
}

// switchEvaluatedCases proves a clause's first expression by its own body, and every expression
// of a clause by a later clause's body or the default's. A body entered through the previous
// clause's fallthrough proves nothing.
func switchEvaluatedCases(set *token.FileSet, body *ast.BlockStmt, cov coverage.Profile) []span {
	var cases []*ast.CaseClause
	var ran []bool
	last := -1
	entered := false
	for _, stmt := range body.List {
		clause, _ := stmt.(*ast.CaseClause) // a switch or type switch body holds only case clauses
		selected := !entered && bodyRan(set, clause.Colon, clause.Body, cov)
		entered = fallsThrough(clause.Body)
		if clause.List == nil {
			if selected {
				last = len(body.List)
			}

			continue
		}
		cases = append(cases, clause)
		ran = append(ran, selected)
		if selected {
			last = max(last, len(cases)-1)
		}
	}

	var spans []span
	for i, clause := range cases {
		switch {
		case i < last:
			spans = append(spans, evaluated(clause.List)...)
		case ran[i]:
			spans = append(spans, evaluated(clause.List[:1])...)
		}
	}

	return spans
}

// selectEvaluatedComms proves every channel operand and send value by the select having run, as
// entering it evaluates them all, and a receive's assignment targets by their own clause's body.
func selectEvaluatedComms(set *token.FileSet, sel *ast.SelectStmt, cov coverage.Profile) []span {
	entered := cov.IsCovered(set.Position(sel.Select))
	var spans []span
	for _, stmt := range sel.Body.List {
		clause, ok := stmt.(*ast.CommClause)
		if !ok || clause.Comm == nil {
			continue
		}
		operands := []ast.Node{clause.Comm}
		if assign, ok := clause.Comm.(*ast.AssignStmt); ok {
			operands = []ast.Node{assign.Rhs[0]}
			if bodyRan(set, clause.Colon, clause.Body, cov) {
				spans = append(spans, evaluated(assign.Lhs)...)
			}
		}
		if entered {
			spans = append(spans, evaluated(operands)...)
		}
	}

	return spans
}

// evaluated is the source of nodes less the bodies of their function literals, which have
// coverage blocks of their own and run only when the literal is called.
func evaluated[N ast.Node](nodes []N) []span {
	var spans []span
	from := nodes[0].Pos()
	for _, node := range nodes {
		ast.Inspect(node, func(n ast.Node) bool {
			lit, ok := n.(*ast.FuncLit)
			if ok {
				spans = append(spans, span{from, lit.Body.Lbrace})
				from = lit.Body.End()
			}

			return !ok
		})
	}

	return append(spans, span{from, nodes[len(nodes)-1].End()})
}

// bodyRan reads whether a clause's body ran: its block starts at the first statement, or just
// after the colon when the body is empty.
func bodyRan(set *token.FileSet, colon token.Pos, body []ast.Stmt, cov coverage.Profile) bool {
	start := colon + 1
	if len(body) > 0 {
		start = body[0].Pos()
	}

	return cov.IsCovered(set.Position(start))
}

// fallsThrough reads whether a clause body's last non-empty statement, labelled or not, is
// fallthrough.
func fallsThrough(body []ast.Stmt) bool {
	for len(body) > 0 {
		if _, ok := body[len(body)-1].(*ast.EmptyStmt); !ok {
			return isFallthrough(body[len(body)-1])
		}
		body = body[:len(body)-1]
	}

	return false
}

func isFallthrough(stmt ast.Stmt) bool {
	switch s := stmt.(type) {
	case *ast.LabeledStmt:
		return isFallthrough(s.Stmt)
	case *ast.BranchStmt:
		return s.Tok == token.FALLTHROUGH
	}

	return false
}

func inSpans(spans []span, pos token.Pos) bool {
	for _, s := range spans {
		if pos < s.from {
			continue
		}
		//nomutant:conditionals-boundary a span ends at ",", ":", "=", ":=" or "{", never an operator
		if pos < s.to {
			return true
		}
	}

	return false
}
