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
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"testing"
)

// FuzzMutantsStayValid checks every mutant of any Go file: it tests the one
// token change it names, shows that program, and leaves the tree as it was.
func FuzzMutantsStayValid(f *testing.F) {
	addGoSeeds(f)
	f.Add([]byte("package A\nfunc A(){{+0!=0}}\nfunc()A(){func()%0}"))
	f.Add([]byte("package A\nfunc()A(){!func()%0}"))
	f.Fuzz(func(t *testing.T, src []byte) {
		mutants, ok := discoverMutants(t, src)
		if !ok {
			t.Skip()
		}
		var original string
		if len(mutants) > 0 {
			original = printed(mutants[0])
		}
		ids := make(map[string]bool, len(mutants))
		for _, m := range mutants {
			checkMutant(t, src, original, m)
			if ids[m.ID()] {
				t.Errorf("ID %s is not unique", m.ID())
			}
			ids[m.ID()] = true
		}
	})
}

// checkMutant fails t unless m's token sits where m says in src, the program m
// tests is original with that token, and only it, turned into its mutation,
// the source shown for m is that program, and testing m leaves the tree
// printing as original.
func checkMutant(t *testing.T, src []byte, original string, m *TokenMutator) {
	t.Helper()
	tok := m.tokenNode.Tok()
	if got := string(src[m.Position().Offset:m.EndPosition().Offset]); got != tok.String() {
		t.Fatalf("%s mutant at %s spans %q, not %q", m.Type(), m.Position(), got, tok)
	}
	tested := m.mutatedFile()
	if after := printed(m); after != original {
		t.Fatalf("%s mutant at %s left the tree changed:\n%s", m.Type(), m.Position(), after)
	}
	if endsInType(m.tokenNode.expr) {
		return
	}
	if _, err := parser.ParseFile(token.NewFileSet(), "p.go", tested, 0); err != nil {
		t.Fatalf("%s mutant at %s does not parse: %v\n%s", m.Type(), m.Position(), err, tested)
	}
	// Against the printed original, not src: the printer drops a trailing
	// comma before a closing parenthesis on the same line, and the like.
	checkOneTokenChanged(t, tokensNoParens([]byte(original)), tokensNoParens(tested), tok, tokenMutations[m.Type()][tok])
	sameProgram(t, m.swappedSource(src), tested)
}

// endsInType reports whether an operand of expr ends in a type literal, which
// only code that can't type-check reaches: the printed operator may then be
// read as part of the type, as func() * 0 is.
func endsInType(expr *ast.BinaryExpr) bool {
	if expr == nil {
		return false
	}

	return isTypeLiteral(rightmostLeaf(expr.X)) || isTypeLiteral(rightmostLeaf(expr.Y))
}

func rightmostLeaf(e ast.Expr) ast.Expr {
	for {
		switch n := e.(type) {
		case *ast.UnaryExpr:
			e = n.X
		case *ast.StarExpr:
			e = n.X
		case *ast.BinaryExpr:
			e = n.Y
		case *ast.ParenExpr:
			e = n.X
		default:
			return e
		}
	}
}

func isTypeLiteral(e ast.Expr) bool {
	switch e.(type) {
	case *ast.FuncType, *ast.ChanType, *ast.ArrayType, *ast.MapType, *ast.StructType, *ast.InterfaceType:
		return true
	default:
		return false
	}
}

// checkOneTokenChanged fails t unless tested is orig with one token, from,
// turned into to.
func checkOneTokenChanged(t *testing.T, orig, tested []token.Token, from, to token.Token) {
	t.Helper()
	if len(orig) != len(tested) {
		t.Fatalf("%d tokens became %d", len(orig), len(tested))
	}
	var changed []int
	for i := range orig {
		if orig[i] != tested[i] {
			changed = append(changed, i)
		}
	}
	if len(changed) != 1 {
		t.Fatalf("want one token changed, got %d at %v", len(changed), changed)
	}
	if i := changed[0]; orig[i] != from || tested[i] != to {
		t.Fatalf("want %s turned into %s, got %s into %s", from, to, orig[i], tested[i])
	}
}

// tokensNoParens returns the tokens of src without its parentheses, which the
// printer adds where the mutated operator would group differently.
func tokensNoParens(src []byte) []token.Token {
	var s scanner.Scanner
	fset := token.NewFileSet()
	s.Init(fset.AddFile("p.go", -1, len(src)), src, nil, 0)
	var toks []token.Token
	for {
		_, tok, _ := s.Scan()
		if tok == token.EOF {
			return toks
		}
		if tok != token.LPAREN && tok != token.RPAREN {
			toks = append(toks, tok)
		}
	}
}

// printed is m's file as the printer shows it.
func printed(m *TokenMutator) string {
	var b bytes.Buffer
	// The printer fails only on its writer, and a bytes.Buffer never does.
	_ = printer.Fprint(&b, m.fs, m.file)

	return b.String()
}
