/*
 * Copyright 2022 The Gremlins Authors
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

// NodeToken is the reference to the actualToken that will be mutated during
// the mutation testing.
type NodeToken struct {
	tok *token.Token
	// expr is the binary expression the token is the operator of, nil for
	// other nodes: the shown source needs it to keep the tested grouping.
	expr *ast.BinaryExpr
	// ident is the true or false the node stands for, nil for other nodes.
	ident  *ast.Ident
	TokPos token.Pos
	TokEnd token.Pos
	unary  bool
	// sub is read once here: workers write mutated tokens into the shared AST
	// while the walk goes on, so fits must not read the token later.
	sub bool
}

// NewTokenNode checks if the ast.Node implementation is supported by
// Gremlins and gets its Tok/Op and relative position.
// It returns false as second parameter if the implementation is not
// supported.
func NewTokenNode(n ast.Node) (*NodeToken, bool) {
	var tok *token.Token
	var pos token.Pos
	var expr *ast.BinaryExpr
	unary := false
	switch n := n.(type) {
	case *ast.AssignStmt:
		tok = &n.Tok
		pos = n.TokPos
	case *ast.BinaryExpr:
		tok = &n.Op
		pos = n.OpPos
		expr = n
	case *ast.BranchStmt:
		tok = &n.Tok
		pos = n.TokPos
	case *ast.IncDecStmt:
		tok = &n.Tok
		pos = n.TokPos
	case *ast.UnaryExpr:
		tok = &n.Op
		pos = n.OpPos
		unary = true
	case *ast.Ident:
		// An identifier the parser resolved to a declaration shadows the predeclared one.
		if n.Obj != nil || (n.Name != trueName && n.Name != falseName) {
			return &NodeToken{}, false
		}

		return &NodeToken{
			tok:    new(token.Token),
			ident:  n,
			TokPos: n.NamePos,
			TokEnd: n.End(),
		}, true
	default:
		return &NodeToken{}, false
	}

	return &NodeToken{
		tok:    tok,
		expr:   expr,
		TokPos: pos,
		TokEnd: pos + token.Pos(len(tok.String())),
		unary:  unary,
		sub:    *tok == token.SUB,
	}, true
}

// Tok returns the reference to the token.Token.
func (n *NodeToken) Tok() token.Token {
	return *n.tok
}

// SetTok sets the token.Token of the tokenNode.
func (n *NodeToken) SetTok(t token.Token) {
	*n.tok = t
}

// fits reports whether mt suits the node: a minus sign is a negation or a
// subtraction, and the mutators of both would turn it into the same plus.
func (n *NodeToken) fits(mt mutator.Type) bool {
	if !n.sub {
		return true
	}

	return (mt == mutator.InvertNegatives) == n.unary
}

// IsUnary reports whether the token was read from a prefix (unary) expression.
func (n *NodeToken) IsUnary() bool {
	return n.unary
}
