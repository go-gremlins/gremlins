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
	"go/scanner"
	"go/token"
	"go/types"
	"strconv"
	"strings"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// A constant can't take a helper call for one of its operators: the compiler
// folds the whole expression exactly, where a call would compute at run time
// in the context's type. So the outermost constant expression is rewritten as
// one, a choice between the original and each mutant, all folded by the
// compiler:
//
//	2*n + 1 -> _gConst(8, _gConst(7, 2*n + 1, ((2)/(n)) + 1), ((2*n)-(1)))

// constMutations mirrors the engine's table for the operators of constant
// expressions, as assignMutations does for op=.
var constMutations = map[mutator.Type]map[token.Token]token.Token{
	mutator.ArithmeticBase: {
		token.ADD: token.SUB, token.SUB: token.ADD, token.MUL: token.QUO, token.QUO: token.MUL, token.REM: token.MUL,
	},
	mutator.ConditionalsBoundary: {
		token.GEQ: token.GTR, token.GTR: token.GEQ, token.LEQ: token.LSS, token.LSS: token.LEQ,
	},
	mutator.ConditionalsNegation: {
		token.EQL: token.NEQ, token.NEQ: token.EQL, token.GEQ: token.LSS,
		token.GTR: token.LEQ, token.LEQ: token.GTR, token.LSS: token.GEQ,
	},
	mutator.InvertNegatives: {token.SUB: token.ADD},
	mutator.InvertBitwise: {
		token.AND: token.OR, token.OR: token.AND, token.XOR: token.AND, token.AND_NOT: token.AND,
		token.SHL: token.SHR, token.SHR: token.SHL,
	},
	mutator.InvertLogical: {token.LAND: token.LOR, token.LOR: token.LAND},
}

func constMutation(mt mutator.Type, tok token.Token) (token.Token, bool) {
	to, ok := constMutations[mt][tok]

	return to, ok
}

// GroupConstantSites returns sites with those inside each outermost constant
// expression gathered into one Site, in the place of the first: its Node is the
// expression, its Members the sites and its Muts all their mutants. A constant
// the compiler needs, such as an array length, is left as it is, to be refused.
// info must hold the Types of files, the package syntax the sites come from.
func GroupConstantSites(info *types.Info, files []*ast.File, sites []Site) []Site {
	r := &rewriter{info: info, files: files}
	out := make([]Site, 0, len(sites))
	at := map[ast.Expr]int{}
	for _, s := range sites {
		c := r.outermostConstant(s.Node)
		if c == nil || r.compileTime(c) != "" {
			out = append(out, s)

			continue
		}
		i, ok := at[c]
		if !ok {
			i = len(out)
			at[c] = i
			out = append(out, Site{Node: c, Tok: token.ILLEGAL})
		}
		out[i].Members = append(out[i].Members, s)
		out[i].Muts = append(out[i].Muts, s.Muts...)
	}

	return out
}

// outermostConstant returns the largest constant expression that the operator
// expression n, or the true or false n, is, or is part of, or nil.
func (r *rewriter) outermostConstant(n ast.Node) ast.Expr {
	switch n := n.(type) {
	case *ast.BinaryExpr, *ast.UnaryExpr:
	case *ast.Ident:
		if !boolLiteral(n) {
			return nil
		}
	default:
		return nil
	}
	var c ast.Expr
	for ok := true; ok; n, ok = r.parent(n) {
		if e, isExpr := n.(ast.Expr); isExpr && r.info.Types[e].Value != nil {
			c = e
		}
	}

	return c
}

// compileTime names the construct around the constant c in which Go accepts
// only a constant, or returns "". A map's key may be any value.
func (r *rewriter) compileTime(c ast.Node) string {
	child := c
	for n, _ := r.parent(c); n != nil; child, n = n, r.parents[n] {
		switch n := n.(type) {
		case *ast.GenDecl:
			if n.Tok == token.CONST {
				return "a const declaration"
			}
		case *ast.ArrayType:
			if n.Len == child {
				return "an array length"
			}
		case *ast.KeyValueExpr:
			if n.Key == child && !r.mapLiteral(r.parents[n]) {
				return "an array or slice index"
			}
		}
	}

	return ""
}

// mapLiteral reports whether n, the parent of a key and its value, is a
// composite literal of a map type.
func (r *rewriter) mapLiteral(n ast.Node) bool {
	lit, _ := n.(*ast.CompositeLit)
	_, ok := r.info.Types[lit].Type.Underlying().(*types.Map)

	return ok
}

// constant rewrites the constant expression s.Node as a choice between it and
// its value under each mutant of s.Members.
func (r *rewriter) constant(s Site, inner func(ast.Node) string) (string, error) {
	c, ok := s.Node.(ast.Expr)
	if !ok {
		return "", fmt.Errorf("%w: %T site", ErrUnsupported, s.Node)
	}
	targ, err := r.constantType(c)
	if err != nil {
		return "", err
	}
	muts, err := constMutants(s)
	if err != nil {
		return "", err
	}
	out := inner(c)
	for _, m := range muts {
		mutated := inner(srcRange{c.Pos(), m.node.Pos()}) + mutatedOperation(m.node, m.to, inner) + inner(srcRange{m.node.End(), c.End()})
		out = r.callAs(targ, "Const", []int{m.id}, out, oneLine(mutated))
	}

	return out, nil
}

// constMutant is a mutant inside a constant: the operation node gets the
// operator to.
type constMutant struct {
	node ast.Node
	to   token.Token
	id   int
}

// constMutants returns the mutants of s.Members.
func constMutants(s Site) ([]constMutant, error) {
	var out []constMutant
	for _, m := range s.Members {
		for _, mu := range m.Muts {
			if mu.ID < 1 {
				return nil, fmt.Errorf("%w: mutant ID %d, but IDs start at 1", ErrUnsupported, mu.ID)
			}
			to, ok := constMutation(mu.Type, m.Tok)
			if id, isIdent := m.Node.(*ast.Ident); isIdent {
				// FLIP_BOOLEANS has no operator: mutatedOperation flips the name.
				ok = mu.Type == mutator.FlipBooleans && boolLiteral(id)
			}
			if !ok {
				return nil, fmt.Errorf("%w: no form for %s at %s", ErrUnsupported, mu.Type, m.Tok)
			}
			out = append(out, constMutant{node: m.Node, to: to, id: mu.ID})
		}
	}

	return out, nil
}

// mutatedOperation is the text of n, a unary or binary expression, with the
// operator to. The parentheses keep the operands n has, as the printer of the
// per-mutant runner's file does. A true or false n is the other one.
func mutatedOperation(n ast.Node, to token.Token, inner func(ast.Node) string) string {
	if id, ok := n.(*ast.Ident); ok {
		return flippedBool(id.Name)
	}
	if u, ok := n.(*ast.UnaryExpr); ok {
		return "(" + to.String() + "(" + inner(u.X) + "))"
	}
	b, _ := n.(*ast.BinaryExpr)

	return "((" + inner(b.X) + ") " + to.String() + " (" + inner(b.Y) + "))"
}

// oneLine returns the expression text without its line breaks and comments:
// the original beside it already holds the site's lines.
func oneLine(text string) string {
	if !strings.Contains(text, "\n") {
		return text
	}
	fset := token.NewFileSet()
	var sc scanner.Scanner
	sc.Init(fset.AddFile("", fset.Base(), len(text)), []byte(text), nil, 0)
	var words []string
	for {
		_, tok, lit := sc.Scan()
		switch {
		case tok == token.EOF:
			return strings.TrimSuffix(strings.Join(words, " "), " ;")
		case tok == token.STRING && strings.Contains(lit, "\n"):
			s, _ := strconv.Unquote(lit) // the text type-checked
			lit = strconv.Quote(s)
		case tok == token.SEMICOLON || lit == "":
			lit = tok.String()
		}
		words = append(words, lit)
	}
}

// constantType returns the type to instantiate the helper with for the constant
// c, or "" when it is inferred. An untyped constant takes its type from the
// context, which a helper call would hide.
func (r *rewriter) constantType(c ast.Expr) (string, error) {
	// In T(0.1) the constant is recorded as a float64, but converts to T exactly:
	// through a float64 it would round twice.
	if call, ok := r.nonParenParent(c).(*ast.CallExpr); ok {
		if _, ok := types.Unalias(r.info.Types[call.Fun].Type).(*types.TypeParam); ok && r.info.Types[call.Fun].IsType() {
			return "", fmt.Errorf("%w: constant converted to a type parameter", ErrUnsupported)
		}
	}
	t := r.info.Types[c].Type
	b, ok := t.Underlying().(*types.Basic)
	inferred := !r.untypedInSource(c)
	if ok && b.Info()&types.IsBoolean != 0 {
		// A comparison of typed operands is an untyped bool too.
		inferred = types.Identical(t, types.Typ[types.Bool]) || untyped(t)
	}
	if inferred {
		return "", nil
	}

	return r.typeName(t, c.Pos())
}

// boolLiteral reports whether id is spelled true or false. Whether it is the
// predeclared constant is the engine's to tell: a site is one it mutated.
func boolLiteral(id *ast.Ident) bool {
	return id.Name == trueName || id.Name == falseName
}

// The names of the predeclared boolean constants, which FLIP_BOOLEANS swaps.
const (
	trueName  = "true"
	falseName = "false"
)

// flippedBool is the boolean literal that is not name.
func flippedBool(name string) string {
	if name == trueName {
		return falseName
	}

	return trueName
}

// flipBoolean rewrites a FLIP_BOOLEANS site that GroupConstantSites did not
// gather, as the constant it is.
func (r *rewriter) flipBoolean(s Site, id *ast.Ident, inner func(ast.Node) string) (string, error) {
	if c := r.outermostConstant(id); c != id {
		return "", fmt.Errorf("%w: %s inside a constant expression", ErrUnsupported, id.Name)
	}
	if where := r.compileTime(id); where != "" {
		return "", fmt.Errorf("%w: %s in %s", ErrUnsupported, id.Name, where)
	}

	return r.constant(Site{Node: id, Tok: token.ILLEGAL, Muts: s.Muts, Members: []Site{s}}, inner)
}
