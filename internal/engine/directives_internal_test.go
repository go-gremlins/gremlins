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
	"go/token"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

func parseSrc(t *testing.T, src string) (*token.FileSet, *ast.File) {
	t.Helper()
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "src.go", src, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	return set, file
}

func TestBuildDirectiveIndex_EndOfLine_Untyped(t *testing.T) {
	t.Parallel()

	src := `package p

func F() int {
	a := 1 + 2 //nomutant:all
	return a
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "+")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
		t.Errorf("expected ArithmeticBase on line %d to be suppressed", pos.Line)
	}
	if _, ok := idx.suppression(pos, mutator.InvertBitwise); !ok {
		t.Errorf("expected InvertBitwise on line %d to be suppressed (untyped directive applies to all)", pos.Line)
	}

	posReturn := positionOf(t, set, src, "return")
	if _, ok := idx.suppression(posReturn, mutator.ArithmeticBase); ok {
		t.Errorf("did not expect line %d to be suppressed", posReturn.Line)
	}
}

func TestBuildDirectiveIndex_EndOfLine_TypedFilter(t *testing.T) {
	t.Parallel()

	src := `package p

func F() int {
	a := 1 + 2 //nomutant:arithmetic-base
	return a
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "+")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
		t.Errorf("expected ArithmeticBase to be suppressed by typed filter")
	}
	if _, ok := idx.suppression(pos, mutator.InvertBitwise); ok {
		t.Errorf("did NOT expect InvertBitwise to be suppressed (not in typed filter)")
	}
}

func TestBuildDirectiveIndex_BlockScope_Function(t *testing.T) {
	t.Parallel()

	src := `package p

//nomutant:all
func F() int {
	a := 1 + 2
	b := a * 3
	return b
}

func G() int {
	return 1 + 2
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	for _, tok := range []string{"+", "*"} {
		pos := positionOf(t, set, src, tok)
		if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
			t.Errorf("expected token %q at line %d to be suppressed (inside block-scoped F)", tok, pos.Line)
		}
	}

	posG := positionOfNth(t, set, src, "+", 2)
	if _, ok := idx.suppression(posG, mutator.ArithmeticBase); ok {
		t.Errorf("did NOT expect token at line %d (inside G) to be suppressed", posG.Line)
	}
}

func TestBuildDirectiveIndex_BlockScope_SingleStatement(t *testing.T) {
	t.Parallel()

	src := `package p

func F() int {
	//nomutant:all
	a := 1 + 2
	b := 3 * 4
	return a + b
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	posPlus := positionOfNth(t, set, src, "+", 1)
	if _, ok := idx.suppression(posPlus, mutator.ArithmeticBase); !ok {
		t.Errorf("expected first '+' at line %d to be suppressed by single-stmt block scope", posPlus.Line)
	}

	posMul := positionOf(t, set, src, "*")
	if _, ok := idx.suppression(posMul, mutator.ArithmeticBase); ok {
		t.Errorf("did NOT expect '*' at line %d to be suppressed (block scope is single stmt)", posMul.Line)
	}
}

func TestBuildDirectiveIndex_FileScope(t *testing.T) {
	t.Parallel()

	src := `//nomutant:all
package p

func F() int {
	a := 1 + 2
	return a * 3
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	for _, tok := range []string{"+", "*"} {
		pos := positionOf(t, set, src, tok)
		for _, mt := range mutator.Types {
			if _, ok := idx.suppression(pos, mt); !ok {
				t.Errorf("expected %s at line %d to be suppressed by file-scope directive", mt, pos.Line)
			}
		}
	}
}

// TestBuildDirectiveIndex_PackageLineIsFileScope reads a directive at the end
// of the package clause's own line as one for the whole file.
func TestBuildDirectiveIndex_PackageLineIsFileScope(t *testing.T) {
	t.Parallel()

	src := `package p //nomutant:all

func F() int {
	return 1 + 2
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "+")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
		t.Errorf("%q at line %d must be suppressed by the package line's directive", "+", pos.Line)
	}
}

// TestBuildDirectiveIndex_EndOfLine_OutermostOfNestedStatements ends an if
// and the return inside it on one line: the directive there covers the
// outer one, the if, from its first line.
func TestBuildDirectiveIndex_EndOfLine_OutermostOfNestedStatements(t *testing.T) {
	t.Parallel()

	src := `package p

func F(a, b int) int {
	if a > b {
		return a - b } //nomutant:all
	return 0
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, ">")
	if _, ok := idx.suppression(pos, mutator.ConditionalsBoundary); !ok {
		t.Errorf("%q on line %d must be suppressed: the if it belongs to ends on the directive's line", ">", pos.Line)
	}
}

func TestBuildDirectiveIndex_FileScope_Typed(t *testing.T) {
	t.Parallel()

	src := `//nomutant:arithmetic-base
package p

func F() int {
	return 1 + 2
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "+")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
		t.Errorf("expected ArithmeticBase to be suppressed by typed file-scope directive")
	}
	if _, ok := idx.suppression(pos, mutator.InvertBitwise); ok {
		t.Errorf("did NOT expect InvertBitwise to be suppressed (not listed in typed file-scope directive)")
	}
}

func TestBuildDirectiveIndex_Malformed(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"empty_typed_filter": `package p

func F() int {
	return 1 + 2 //nomutant:
}
`,
		"unknown_type": `package p

func F() int {
	return 1 + 2 //nomutant:bogus-type
}
`,
	}

	for name, src := range cases {
		src := src
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			set, file := parseSrc(t, src)
			idx := buildDirectiveIndex(set, file) // must not panic

			pos := positionOf(t, set, src, "+")
			if _, ok := idx.suppression(pos, mutator.ArithmeticBase); ok {
				t.Errorf("did NOT expect malformed directive to suppress mutants")
			}
		})
	}
}

func TestDirectiveIndex_NilReceiverIsSafe(t *testing.T) {
	t.Parallel()

	// A nil index must answer "not suppressed" without panicking. The
	// engine relies on this so it can call suppression unconditionally
	// even when no index has been built (currently never happens, but
	// the guard is cheap and protects future call sites).
	var idx *directiveIndex
	if _, ok := idx.suppression(token.Position{Line: 1}, mutator.ArithmeticBase); ok {
		t.Errorf("nil directiveIndex must suppress nothing")
	}
}

func TestBuildDirectiveIndex_TypedFilterWithEmptyEntries(t *testing.T) {
	t.Parallel()

	// Doubled commas / leading commas leave empty strings in the comma-
	// split type list. Each empty entry should be skipped silently and
	// the surrounding valid types still parsed.
	src := `package p

func F() int {
	return 1 + 2 //nomutant:arithmetic-base,,invert-bitwise
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "+")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
		t.Errorf("expected ArithmeticBase to be suppressed (valid type before doubled comma)")
	}
	if _, ok := idx.suppression(pos, mutator.InvertBitwise); !ok {
		t.Errorf("expected InvertBitwise to be suppressed (valid type after doubled comma)")
	}
	if _, ok := idx.suppression(pos, mutator.ConditionalsBoundary); ok {
		t.Errorf("did NOT expect ConditionalsBoundary to be suppressed (not in filter)")
	}
}

func TestBuildDirectiveIndex_NestedBlocks_Additive(t *testing.T) {
	t.Parallel()

	// Outer block-scope on the func suppresses InvertBitwise everywhere
	// inside F. Inner block-scope on the assignment additionally suppresses
	// ArithmeticBase on that statement only.
	src := `package p

//nomutant:invert-bitwise
func F() int {
	//nomutant:arithmetic-base
	a := 1 + 2
	b := 3 + 4
	return a + b
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	// Position of the first '+' (inside the inner block-scope). Both the
	// outer and the inner directive cover this position.
	posInner := positionOfNth(t, set, src, "+", 1)
	if _, ok := idx.suppression(posInner, mutator.ArithmeticBase); !ok {
		t.Errorf("inner block must suppress ArithmeticBase on its own statement")
	}
	if _, ok := idx.suppression(posInner, mutator.InvertBitwise); !ok {
		t.Errorf("outer block must STILL suppress InvertBitwise inside the inner block (additive)")
	}

	// Position of the second '+' (outside the inner block, still inside outer).
	posOuter := positionOfNth(t, set, src, "+", 2)
	if _, ok := idx.suppression(posOuter, mutator.ArithmeticBase); ok {
		t.Errorf("inner block should NOT suppress ArithmeticBase outside its range")
	}
	if _, ok := idx.suppression(posOuter, mutator.InvertBitwise); !ok {
		t.Errorf("outer block must suppress InvertBitwise outside inner block too")
	}
}

func TestBuildDirectiveIndex_TypedFilterNonApplicableType(t *testing.T) {
	t.Parallel()

	src := `package p

func F() int {
	return 1 + 2 //nomutant:invert-bitwise
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "+")
	if _, ok := idx.suppression(pos, mutator.InvertBitwise); !ok {
		t.Errorf("expected InvertBitwise to be suppressed (it is in the typed filter, even if not applicable to '+')")
	}
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); ok {
		t.Errorf("did NOT expect ArithmeticBase to be suppressed (not in typed filter)")
	}
}

// positionOf returns the token.Position of the first occurrence of needle in src.
func positionOf(t *testing.T, set *token.FileSet, src, needle string) token.Position {
	t.Helper()

	return positionOfNth(t, set, src, needle, 1)
}

// positionOfNth returns the position of the n-th (1-based) occurrence of needle
// in src, mapping a byte offset back to a token.Position via the FileSet's
// single registered file.
func positionOfNth(t *testing.T, set *token.FileSet, src, needle string, n int) token.Position {
	t.Helper()
	if n < 1 {
		t.Fatalf("n must be >= 1, got %d", n)
	}
	idx := -1
	rest := src
	consumed := 0
	for i := 0; i < n; i++ {
		off := strings.Index(rest, needle)
		if off < 0 {
			t.Fatalf("could not find occurrence %d of %q in source", n, needle)
		}
		idx = consumed + off
		consumed = idx + len(needle)
		rest = src[consumed:]
	}

	var pos token.Position
	set.Iterate(func(f *token.File) bool {
		pos = f.Position(f.Pos(idx))

		return false
	})

	return pos
}

// TestParseDirective_TrailingReason checks a directive may carry a reason
// after it, which may contain commas.
func TestParseDirective_TrailingReason(t *testing.T) {
	cases := []struct {
		name    string
		comment string
		wantAll bool
		want    []mutator.Type
	}{
		{
			name:    "all, no reason",
			comment: "//nomutant:all",
			wantAll: true,
		},
		{
			name:    "all with reason",
			comment: "//nomutant:all equivalent mutant: the branch cannot be reached",
			wantAll: true,
		},
		{
			name:    "all with punctuated reason",
			comment: "//nomutant:all — equivalent mutant, cleanup is a no-op",
			wantAll: true,
		},
		{
			name:    "typed, no reason",
			comment: "//nomutant:conditionals-negation",
			want:    []mutator.Type{mutator.ConditionalsNegation},
		},
		{
			name:    "typed with reason",
			comment: "//nomutant:conditionals-negation inverting this loops forever",
			want:    []mutator.Type{mutator.ConditionalsNegation},
		},
		{
			name:    "typed with reason containing commas",
			comment: "//nomutant:conditionals-negation a reason with, several, commas",
			want:    []mutator.Type{mutator.ConditionalsNegation},
		},
		{
			name:    "multi-type, no reason",
			comment: "//nomutant:conditionals-negation,arithmetic-base",
			want:    []mutator.Type{mutator.ConditionalsNegation, mutator.ArithmeticBase},
		},
		{
			name:    "multi-type with spaces and a reason",
			comment: "//nomutant:conditionals-negation, arithmetic-base both are equivalent",
			want:    []mutator.Type{mutator.ConditionalsNegation, mutator.ArithmeticBase},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, file := parseSrc(t, "package p\n\nvar x = 1 "+tc.comment+"\n")
			var c *ast.Comment
			for _, cg := range file.Comments {
				for _, cc := range cg.List {
					if strings.HasPrefix(cc.Text, "//nomutant") {
						c = cc
					}
				}
			}
			if c == nil {
				t.Fatal("no directive comment parsed out of the source")
			}
			scope, ok := parseDirective(set, c)
			if !ok {
				t.Fatalf("parseDirective returned ok=false for %q", tc.comment)
			}
			if tc.wantAll {
				if !scope.all {
					t.Errorf("scope.all = false, want true for %q", tc.comment)
				}

				return
			}
			if scope.all {
				t.Fatalf("scope.all = true, want a typed scope for %q", tc.comment)
			}
			if len(scope.types) != len(tc.want) {
				t.Fatalf("got %d types, want %d for %q", len(scope.types), len(tc.want), tc.comment)
			}
			for _, mt := range tc.want {
				if _, found := scope.types[mt]; !found {
					t.Errorf("type %v missing for %q", mt, tc.comment)
				}
			}
		})
	}
}

// TestParseDirective_NotADirective guards the other direction: admitting a
// trailing reason must not turn every comment that merely starts with the
// prefix into a suppression.
func TestParseDirective_NotADirective(t *testing.T) {
	for _, comment := range []string{
		"//nomutantsomething",
		"//nomutants are not a thing",
		"// this comment mentions //nomutant in passing",
	} {
		set, file := parseSrc(t, "package p\n\nvar x = 1 "+comment+"\n")
		var c *ast.Comment
		for _, cg := range file.Comments {
			for _, cc := range cg.List {
				c = cc
			}
		}
		if c == nil {
			t.Fatalf("no comment parsed for %q", comment)
		}
		if _, ok := parseDirective(set, c); ok {
			t.Errorf("parseDirective accepted %q as a directive", comment)
		}
	}
}

// captureLog returns what fn logs as errors. The logger is a global
// singleton, so callers must not run in parallel.
func captureLog(t *testing.T, fn func()) string {
	t.Helper()
	var out, eOut bytes.Buffer
	log.Reset()
	log.Init(&out, &eOut)
	defer log.Reset()
	fn()

	return eOut.String()
}

// gofmt treats a bare //nomutant above package or func as a doc comment and
// rewrites it to "// nomutant"; the colon form must survive and still work.
func TestBuildDirectiveIndex_SurvivesGofmt(t *testing.T) {
	t.Parallel()

	src := `//nomutant:all
package p

func F() int {
	return 1 + 2
}
`
	srcFunc := `package p

// F adds.
//
//nomutant:all
func F() int {
	return 1 + 2
}

func G() int {
	return 3 + 4
}
`
	for name, in := range map[string]string{"file": src, "func": srcFunc} {
		formatted, err := format.Source([]byte(in))
		if err != nil {
			t.Fatalf("%s: format: %v", name, err)
		}
		if string(formatted) != in {
			t.Fatalf("%s: gofmt changed the source:\n%s", name, formatted)
		}
		set, file := parseSrc(t, string(formatted))
		idx := buildDirectiveIndex(set, file)

		pos := positionOf(t, set, string(formatted), "+")
		for _, mt := range mutator.Types {
			if _, ok := idx.suppression(pos, mt); !ok {
				t.Errorf("%s: %s not suppressed after gofmt", name, mt)
			}
		}
		if name == "func" {
			posG := positionOfNth(t, set, string(formatted), "+", 2)
			if _, ok := idx.suppression(posG, mutator.ArithmeticBase); ok {
				t.Errorf("func: G must not be suppressed")
			}
		}
	}
}

func TestBuildDirectiveIndex_ClosingBraceIsEndOfLine(t *testing.T) {
	t.Parallel()

	src := `package p

func F(a, b int) int {
	if a > b {
		a = a - 1
	} //nomutant:all
	return a + b
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "a + b")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); ok {
		t.Errorf("'} //nomutant:all' must not suppress the next statement (line %d)", pos.Line)
	}
	// It ends the if statement, so it covers it.
	pos = positionOf(t, set, src, ">")
	if _, ok := idx.suppression(pos, mutator.ConditionalsBoundary); !ok {
		t.Errorf("'} //nomutant:all' must cover the if statement it ends (line %d)", pos.Line)
	}
}

func TestBuildDirectiveIndex_EndOfLine_CoversMultiLineStatement(t *testing.T) {
	t.Parallel()

	src := `package p

func F(a, b int) int {
	c := max(
		a+1,
		b-1,
	) //nomutant:all
	return c * 2
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	for _, tok := range []string{"a+1", "b-1"} {
		pos := positionOf(t, set, src, tok)
		if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
			t.Errorf("%q on line %d must be suppressed by the statement's end-of-line directive", tok, pos.Line)
		}
	}
	pos := positionOf(t, set, src, "c * 2")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); ok {
		t.Errorf("the next statement (line %d) must not be suppressed", pos.Line)
	}
}

func TestBuildDirectiveIndex_DanglingDirectiveWarns(t *testing.T) {
	cases := map[string]string{
		"blank line": `package p

func F() int {
	a := 1 + 2
	//nomutant:all

	return a
}
`,
		"closing brace": `package p

func F() int {
	a := 1 + 2
	//nomutant:all
}
`,
		"another comment": `package p

//nomutant:all
// F adds.
func F() int {
	return 1 + 2
}
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			var idx *directiveIndex
			var set *token.FileSet
			logged := captureLog(t, func() {
				var file *ast.File
				set, file = parseSrc(t, src)
				idx = buildDirectiveIndex(set, file)
			})
			if !strings.Contains(logged, "src.go:") || !strings.Contains(logged, "applies to nothing") {
				t.Errorf("want a warning naming the position, got %q", logged)
			}
			pos := positionOf(t, set, src, "+")
			if _, ok := idx.suppression(pos, mutator.ArithmeticBase); ok {
				t.Errorf("a dangling directive must not suppress line %d", pos.Line)
			}
		})
	}
}

func TestBuildDirectiveIndex_FileScope_Accumulates(t *testing.T) {
	t.Parallel()

	src := `//nomutant:arithmetic-base
//nomutant:conditionals-boundary
package p

func F(a, b int) bool {
	return a+1 > b
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "+")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
		t.Errorf("first file-scope directive was dropped")
	}
	if _, ok := idx.suppression(pos, mutator.ConditionalsBoundary); !ok {
		t.Errorf("second file-scope directive was dropped")
	}
	if _, ok := idx.suppression(pos, mutator.InvertNegatives); ok {
		t.Errorf("an unlisted type must not be suppressed")
	}

	srcAll := "//nomutant:arithmetic-base\n//nomutant:all\npackage p\n\nvar x = 1 + 2\n"
	set, file = parseSrc(t, srcAll)
	idx = buildDirectiveIndex(set, file)
	if _, ok := idx.suppression(positionOf(t, set, srcAll, "+"), mutator.InvertNegatives); !ok {
		t.Errorf("a later //nomutant:all must widen the file scope to every type")
	}
}

func TestBuildDirectiveIndex_BareFormWarnsAndSuppressesNothing(t *testing.T) {
	for _, directive := range []string{
		"//nomutant",
		"//nomutant equivalent mutant",
		"// nomutant",
		"// nomutant:arithmetic-base",
	} {
		t.Run(directive, func(t *testing.T) {
			src := "package p\n\nfunc F() int {\n\treturn 1 + 2 " + directive + "\n}\n"
			var idx *directiveIndex
			var set *token.FileSet
			logged := captureLog(t, func() {
				var file *ast.File
				set, file = parseSrc(t, src)
				idx = buildDirectiveIndex(set, file)
			})
			if !strings.Contains(logged, "src.go:4:") || !strings.Contains(logged, "//nomutant:all") {
				t.Errorf("want a warning naming src.go:4 and //nomutant:all, got %q", logged)
			}
			pos := positionOf(t, set, src, "+")
			for _, mt := range mutator.Types {
				if _, ok := idx.suppression(pos, mt); ok {
					t.Errorf("%s suppressed by %q", mt, directive)
				}
			}
		})
	}
}

func TestBuildDirectiveIndex_NoDirectiveSkipsTheWalk(t *testing.T) {
	set, file := parseSrc(t, `package p

// an ordinary comment
func f(a int) int {
	return a + 1 // another one
}
`)

	if idx := buildDirectiveIndex(set, file); idx != nil {
		t.Errorf("a file without a nomutant comment must return a nil index, got %+v", idx)
	}
}

// TestBuildDirectiveIndex_OwnLine_NodeBounds covers the node starting on the
// next line from its first byte up to, but not including, its End.
func TestBuildDirectiveIndex_OwnLine_NodeBounds(t *testing.T) {
	t.Parallel()

	src := `package p

func F(a, b int) int {
	return f(
		//nomutant:all
		-a,
	) + 1 +
		//nomutant:all
		a-b
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "-a")
	if _, ok := idx.suppression(pos, mutator.InvertNegatives); !ok {
		t.Errorf("the node's first byte, %q at line %d, must be suppressed", "-", pos.Line)
	}
	pos = positionOf(t, set, src, "-b")
	if _, ok := idx.suppression(pos, mutator.ArithmeticBase); ok {
		t.Errorf("%q at line %d is past the node a and must not be suppressed", "-", pos.Line)
	}
}

// TestBuildDirectiveIndex_OwnLine_FirstOfEqualNodes picks the first of two
// equally wide statements that start on the next line.
func TestBuildDirectiveIndex_OwnLine_FirstOfEqualNodes(t *testing.T) {
	t.Parallel()

	src := `package p

func F(a, b int) {
	//nomutant:all
	x := -a; y := -b
	_, _ = x, y
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "-a")
	if _, ok := idx.suppression(pos, mutator.InvertNegatives); !ok {
		t.Errorf("%q at line %d in the first statement must be suppressed", "-a", pos.Line)
	}
	pos = positionOf(t, set, src, "-b")
	if _, ok := idx.suppression(pos, mutator.InvertNegatives); ok {
		t.Errorf("%q at line %d in the second statement must not be suppressed", "-b", pos.Line)
	}
}

// TestSplitTypeListAndReason_Runes splits at whitespace runes, never at a
// byte inside a multi-byte one (the second byte of "à" is 0xA0).
func TestSplitTypeListAndReason_Runes(t *testing.T) {
	t.Parallel()

	if list, reason := splitTypeListAndReason("à b"); list != "à" || reason != "b" {
		t.Errorf("splitTypeListAndReason(%q) = %q, %q, want %q, %q", "à b", list, reason, "à", "b")
	}
}

// TestBuildDirectiveIndex_OwnLine_WidestNode takes the widest node that
// starts on the next line, not the first one the walk meets there.
func TestBuildDirectiveIndex_OwnLine_WidestNode(t *testing.T) {
	t.Parallel()

	src := `package p

func F(a, b int) int {
	return f(
		//nomutant:all
		a, f(-b),
		-a,
	)
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	pos := positionOf(t, set, src, "-b")
	if _, ok := idx.suppression(pos, mutator.InvertNegatives); !ok {
		t.Errorf("%q at line %d is in the widest node and must be suppressed", "-b", pos.Line)
	}
	pos = positionOf(t, set, src, "-a")
	if _, ok := idx.suppression(pos, mutator.InvertNegatives); ok {
		t.Errorf("%q at line %d is on a later line and must not be suppressed", "-a", pos.Line)
	}
}

// TestBuildDirectiveIndex_KeepsGoingPastABadOne reads the rest of a comment
// group, and the rest of a type list, after a directive or a type it ignores.
func TestBuildDirectiveIndex_KeepsGoingPastABadOne(t *testing.T) {
	cases := map[string]string{
		"dangling directive": `package p

func F() int {
	//nomutant:all
	//nomutant:arithmetic-base
	return 1 + 2
}
`,
		"unknown type": `package p

func F() int {
	return 1 + 2 //nomutant:bogus-type,arithmetic-base
}
`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			var idx *directiveIndex
			var set *token.FileSet
			captureLog(t, func() {
				var file *ast.File
				set, file = parseSrc(t, src)
				idx = buildDirectiveIndex(set, file)
			})
			pos := positionOf(t, set, src, "+")
			if _, ok := idx.suppression(pos, mutator.ArithmeticBase); !ok {
				t.Errorf("the directive after the bad one must suppress line %d", pos.Line)
			}
		})
	}
}

// The report lists a suppressed mutant with the note its directive gives.
func TestDirectiveSuppressionNote(t *testing.T) {
	t.Parallel()

	src := `//nomutant:invert-bitwise generated code
package p

func F(a, b int) int {
	x := a + b //nomutant:arithmetic-base, invert-negatives sums are checked elsewhere
	//nomutant:all
	y := a - b
	return x ^ y
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	for _, tc := range []struct {
		pos  token.Position
		mt   mutator.Type
		want string
	}{
		{positionOf(t, set, src, "+"), mutator.ArithmeticBase, "sums are checked elsewhere"},
		{positionOf(t, set, src, "- b"), mutator.ArithmeticBase, ""},
		{positionOf(t, set, src, "^"), mutator.InvertBitwise, "generated code"},
	} {
		note, ok := idx.suppression(tc.pos, tc.mt)
		if !ok || note != tc.want {
			t.Errorf("%s at line %d: want suppressed with %q, got %v %q", tc.mt, tc.pos.Line, tc.want, ok, note)
		}
	}
	if _, ok := idx.suppression(positionOf(t, set, src, "+"), mutator.InvertLogical); ok {
		t.Error("want a type no directive names left alone")
	}
}

// Each file-level directive keeps its own note, so a mutant gets the note of
// the directive that names its type, with the note's own punctuation intact.
func TestFileDirectivesKeepTheirOwnNotes(t *testing.T) {
	t.Parallel()

	src := `//nomutant:invert-bitwise generated;
//nomutant:arithmetic-base other
package p

func F(a, b int) int {
	return (a + b) ^ b
}
`
	set, file := parseSrc(t, src)
	idx := buildDirectiveIndex(set, file)

	for _, tc := range []struct {
		needle string
		mt     mutator.Type
		want   string
	}{
		{"+", mutator.ArithmeticBase, "other"},
		{"^", mutator.InvertBitwise, "generated;"},
	} {
		note, ok := idx.suppression(positionOf(t, set, src, tc.needle), tc.mt)
		if !ok || note != tc.want {
			t.Errorf("%s: want suppressed with %q, got %v %q", tc.mt, tc.want, ok, note)
		}
	}
	if _, ok := idx.suppression(positionOf(t, set, src, "+"), mutator.InvertLogical); ok {
		t.Error("want a type no file directive names left alone")
	}
}

// A directive keeps working under a mutator's old name until 2.0, with a warning.
func TestBuildDirectiveIndex_OldMutatorName(t *testing.T) {
	src := `package p

func F(a, b int) int {
	a &= b //nomutant:invert-bwassign
	for {
		break //nomutant:invert-loopctrl,arithmetic-base
	}
	return a
}
`
	warned.Clear()
	t.Cleanup(warned.Clear)
	set, file := parseSrc(t, src)
	var idx *directiveIndex
	logged := captureLog(t, func() {
		idx = buildDirectiveIndex(set, file)
		// A --mutant run reads every file twice.
		buildDirectiveIndex(set, file)
	})

	pos := positionOf(t, set, src, "&=")
	if _, ok := idx.suppression(pos, mutator.InvertBitwiseAssignments); !ok {
		t.Errorf("want INVERT_BITWISE_ASSIGNMENTS suppressed on line %d", pos.Line)
	}
	pos = positionOf(t, set, src, "break")
	if _, ok := idx.suppression(pos, mutator.InvertLoopControl); !ok {
		t.Errorf("want INVERT_LOOP_CONTROL suppressed on line %d", pos.Line)
	}
	for _, want := range []string{
		"WARNING: invert-bwassign in the //nomutant directive at src.go:4:9 is deprecated, use invert-bitwise-assignments\n",
		"WARNING: invert-loopctrl in the //nomutant directive at src.go:6:9 is deprecated, use invert-loop-control\n",
	} {
		if n := strings.Count(logged, want); n != 1 {
			t.Errorf("want %q once, got it %d times in:\n%s", want, n, logged)
		}
	}
	if strings.Contains(logged, "unknown") {
		t.Errorf("want no unknown type reported, got:\n%s", logged)
	}
}
