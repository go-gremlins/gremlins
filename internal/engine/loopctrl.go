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
)

// tailBranches returns the unlabelled `continue` and `break` statements that end a switch or
// select case with nothing after them in the body of the loop node. Inverting one of them only
// changes whether the switch or the loop iteration is left, and both start the next iteration.
func tailBranches(node ast.Node) []ast.Node {
	var body *ast.BlockStmt
	switch n := node.(type) {
	case *ast.ForStmt:
		body = n.Body
	case *ast.RangeStmt:
		body = n.Body
	default:
		return nil
	}

	return tails(body, false)
}

// tails walks the statements that end stmt; inCase tells whether stmt ends a switch or select
// case.
func tails(stmt ast.Stmt, inCase bool) []ast.Node {
	switch s := stmt.(type) {
	case *ast.BranchStmt:
		if inCase && s.Label == nil && (s.Tok == token.BREAK || s.Tok == token.CONTINUE) {
			return []ast.Node{s}
		}
	case *ast.BlockStmt:
		return lastTails(s.List, inCase)
	case *ast.LabeledStmt:
		return tails(s.Stmt, inCase)
	case *ast.IfStmt:
		return append(tails(s.Body, inCase), tails(s.Else, inCase)...)
	case *ast.SwitchStmt:
		return caseTails(s.Body)
	case *ast.TypeSwitchStmt:
		return caseTails(s.Body)
	case *ast.SelectStmt:
		return caseTails(s.Body)
	}

	return nil
}

func caseTails(body *ast.BlockStmt) []ast.Node {
	var nodes []ast.Node
	for _, clause := range body.List {
		switch c := clause.(type) {
		case *ast.CaseClause:
			nodes = append(nodes, lastTails(c.Body, true)...)
		case *ast.CommClause:
			nodes = append(nodes, lastTails(c.Body, true)...)
		}
	}

	return nodes
}

func lastTails(list []ast.Stmt, inCase bool) []ast.Node {
	if len(list) == 0 {
		return nil
	}

	return tails(list[len(list)-1], inCase)
}
