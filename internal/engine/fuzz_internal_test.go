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
	"go/format"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// FuzzMutantsStayValid checks every mutant of any Go file: it tests the one
// token change it names, shows that program, and leaves the tree as it was.
func FuzzMutantsStayValid(f *testing.F) {
	addGoSeeds(f)
	// Crashers that pin checkMutant's skip of operands ending in a type.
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

// FuzzMutantIDsSurviveGofmt checks that reformatting a file does not change
// its mutant IDs when build eligibility stays the same, and that no two collide.
func FuzzMutantIDsSurviveGofmt(f *testing.F) {
	addGoSeeds(f)
	f.Fuzz(func(t *testing.T, src []byte) {
		formatted, err := format.Source(src)
		if err != nil {
			t.Skip()
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments); err != nil {
			t.Skip()
		}
		// gofmt breaks a //go:build line that holds a form feed in two.
		if _, err := parser.ParseFile(token.NewFileSet(), "p.go", formatted, parser.ParseComments); err != nil {
			t.Skip()
		}
		before := sortedUniqueIDs(t, src)
		after := sortedUniqueIDs(t, formatted)
		// gofmt can rewrite a malformed build constraint. The engine keeps
		// files with invalid constraints but honors valid ones, so this can
		// change which files it considers without changing any mutant ID.
		if !slices.Equal(before, after) && fuzzSourceBuilds(src) == fuzzSourceBuilds(formatted) {
			t.Errorf("IDs changed by gofmt:\n%v\nbecame\n%v\nfor\n%s", before, after, formatted)
		}
	})
}

// fuzzSourceBuilds checks the same path and build context as discoverMutants.
func fuzzSourceBuilds(src []byte) bool {
	eng := Engine{
		fs:    fstest.MapFS{fuzzSourcePath: {Data: src}},
		build: buildContext(""),
	}

	return eng.builds(fuzzSourcePath)
}

// sortedUniqueIDs returns the IDs of src's mutants, sorted, failing t on a
// duplicate or when src does not parse.
func sortedUniqueIDs(t *testing.T, src []byte) []string {
	t.Helper()
	mutants, ok := discoverMutants(t, src)
	if !ok {
		t.Fatalf("source does not parse:\n%s", src)
	}
	ids := make([]string, 0, len(mutants))
	for _, m := range mutants {
		ids = append(ids, m.ID())
	}
	slices.Sort(ids)
	for i := 1; i < len(ids); i++ {
		if ids[i] == ids[i-1] {
			t.Fatalf("ID %s is not unique in\n%s", ids[i], src)
		}
	}

	return ids
}

// checkMutant fails t unless m's token sits where m says in src, the program m
// tests is original with that token, and only it, turned into its mutation,
// the source shown for m is that program, and testing m leaves the tree
// printing as original. A span mutant's program is its swapped source: the
// printer cannot drop a defer keyword, so mutatedFile tests nothing for it.
func checkMutant(t *testing.T, src []byte, original string, m *TokenMutator) {
	t.Helper()
	tok := m.tokenNode.Tok()
	if got := string(src[m.Position().Offset:m.EndPosition().Offset]); got != tok.String() {
		t.Fatalf("%s mutant at %s spans %q, not %q", m.Type(), m.Position(), got, tok)
	}
	if m.span != nil {
		checkSpanMutant(t, src, original, m, tok)

		return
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

// checkSpanMutant fails t unless m's swapped source is src with its one
// token, the defer keyword, dropped, parses, and testing m leaves the tree
// printing as original.
func checkSpanMutant(t *testing.T, src []byte, original string, m *TokenMutator, tok token.Token) {
	t.Helper()
	swapped := m.swappedSource(src)
	if _, err := parser.ParseFile(token.NewFileSet(), "p.go", swapped, 0); err != nil {
		t.Fatalf("%s mutant at %s does not parse: %v\n%s", m.Type(), m.Position(), err, swapped)
	}
	// The token at m's offset, and no other, is gone from the swapped source.
	var want []token.Token
	var s scanner.Scanner
	fset := token.NewFileSet()
	s.Init(fset.AddFile("p.go", -1, len(src)), src, nil, 0)
	for {
		pos, tk, _ := s.Scan()
		if tk == token.EOF {
			break
		}
		if fset.Position(pos).Offset == m.Position().Offset {
			if tk != tok {
				t.Fatalf("%s mutant at %s drops a %s, want the %s there", m.Type(), m.Position(), tk, tok)
			}

			continue
		}
		if tk != token.LPAREN && tk != token.RPAREN {
			want = append(want, tk)
		}
	}
	if got := tokensNoParens(swapped); !slices.Equal(got, want) {
		t.Fatalf("%s mutant at %s: swapped source tokens %v, want %v", m.Type(), m.Position(), got, want)
	}
	if after := printed(m); after != original {
		t.Fatalf("%s mutant at %s left the tree changed:\n%s", m.Type(), m.Position(), after)
	}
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

// FuzzDirectiveRoundTrip checks that a parsed //nomutant directive survives
// being written out and parsed again.
func FuzzDirectiveRoundTrip(f *testing.F) {
	for _, seed := range []string{
		"//nomutant:all",
		"//nomutant:all equivalent mutant: the branch cannot be reached",
		"//nomutant:all \u2014 equivalent mutant, cleanup is a no-op",
		"//nomutant:conditionals-negation",
		"//nomutant:conditionals-negation inverting this loops forever",
		"//nomutant:conditionals-negation a reason with, several, commas",
		"//nomutant:conditionals-negation,arithmetic-base",
		"//nomutant:conditionals-negation, arithmetic-base both are equivalent",
		"//nomutantsomething",
		"//nomutants are not a thing",
		"//nomutant",
		"//nomutant equivalent mutant",
		"// nomutant",
		"// nomutant:arithmetic-base",
		"//nomutant:arithmetic-base , invert-logical  reason, with commas",
		"//nomutant:all\tnote",
		"//nomutant:,all",
		"//nomutant:unknown-type",
		"//nomutant:",
		"//nomutant:arithmetic-base",
		"//nomutant:arithmetic-base other",
		"//nomutant:arithmetic-base, invert-negatives sums are checked elsewhere",
		"//nomutant:arithmetic-base,,invert-bitwise",
		"//nomutant:bogus-type",
		"//nomutant:bogus-type,arithmetic-base",
		"//nomutant:conditionals-boundary",
		"//nomutant:invert-bitwise",
		"//nomutant:invert-bitwise generated code",
		"//nomutant:invert-bitwise generated;",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		parsed, ok := parseDirective(token.NewFileSet(), &ast.Comment{Text: text})
		if !ok {
			t.Skip()
		}
		rendered := renderDirective(parsed)
		again, ok := parseDirective(token.NewFileSet(), &ast.Comment{Text: rendered})
		if !ok {
			t.Fatalf("%q rendered as %q, which no longer parses", text, rendered)
		}
		if !reflect.DeepEqual(withNonNilTypes(parsed), withNonNilTypes(again)) {
			t.Errorf("%q rendered as %q: got %+v, want %+v", text, rendered, again, parsed)
		}
	})
}

// withNonNilTypes makes a nil and an empty types map compare equal.
func withNonNilTypes(s directiveScope) directiveScope {
	if s.types == nil {
		s.types = map[mutator.Type]struct{}{}
	}

	return s
}

// FuzzOutputScannerSplitInvariant checks that every verdict drawn from go
// test's output is the same however a pipe chunks it.
func FuzzOutputScannerSplitInvariant(f *testing.F) {
	for _, out := range scannerSeedOutputs() {
		for _, cuts := range [][]byte{{1}, {7, 3}, {255}} {
			f.Add([]byte(out), cuts)
		}
	}
	f.Fuzz(func(t *testing.T, out, cuts []byte) {
		whole := &outputScanner{}
		mustWrite(t, whole, string(out))
		chunked := &outputScanner{}
		for _, chunk := range chunksOf(out, cuts) {
			mustWrite(t, chunked, string(chunk))
		}
		if diff := cmp.Diff(stateOf(whole), stateOf(chunked)); diff != "" {
			t.Errorf("chunking changed the verdicts (-whole +chunked):\n%s", diff)
		}
	})
}
