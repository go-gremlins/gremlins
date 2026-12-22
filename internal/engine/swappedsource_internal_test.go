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
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// swappedSourceHeader turns a swappedSourceCases expression into a file.
const swappedSourceHeader = "package p\n\nvar _ = "

// swappedSourceCases also seed the fuzz targets.
var swappedSourceCases = []struct {
	name   string
	expr   string
	lastOp string
	mt     mutator.Type
	want   string
}{
	{"lower precedence wraps the expression", "a + b & c", "&", mutator.InvertBitwise, "a + (b | c)"},
	{
		"higher precedence wraps the left operand", "n > 0 || n > 100 || n >= 200 || n <= 300", "||", mutator.InvertLogical,
		"(n > 0 || n > 100 || n >= 200) && n <= 300",
	},
	{"binary operator is not glued to a unary one", "a+-b", "+", mutator.ArithmeticBase, "a- -b"},
	{"unary operator is not glued to a binary one", "a+-b", "-", mutator.InvertNegatives, "a+ +b"},
	{"parenthesized operand is not wrapped again", "(a + b) & c", "&", mutator.InvertBitwise, "((a + b) | c)"},
	{"wraps under a comparison", "x == b & c", "&", mutator.InvertBitwise, "x == (b | c)"},
	{"left operand that binds as tightly is not wrapped", "a*b | c", "|", mutator.InvertBitwise, "a*b & c"},
	{"operator is not glued to a plus right after it", "a-+b", "-", mutator.ArithmeticBase, "a+ +b"},
	{"closes the left operand before the token", "a+b|c", "|", mutator.InvertBitwise, "(a+b)&c"},
	{"wraps the right operand of equal precedence", "a || b && c", "||", mutator.InvertLogical, "a && (b && c)"},
	{"keeps the line break", "a &&\n\tb || c", "&&", mutator.InvertLogical, "(a ||\n\tb) || c"},
}

func TestSwappedSourceIsTheTestedProgram(t *testing.T) {
	for _, tc := range swappedSourceCases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(swappedSourceHeader + tc.expr + "\n")
			m := mutantAt(t, src, tc.mt, len(swappedSourceHeader)+strings.LastIndex(tc.expr, tc.lastOp))

			shown := m.swappedSource(src)

			if want := swappedSourceHeader + tc.want + "\n"; string(shown) != want {
				t.Errorf("want %q, got %q", want, shown)
			}
			sameProgram(t, shown, m.mutatedFile())
		})
	}
}

func mutantAt(t *testing.T, src []byte, mt mutator.Type, offset int) *TokenMutator {
	t.Helper()
	mutants, ok := discoverMutants(t, src)
	if !ok {
		t.Fatalf("%q does not parse", src)
	}
	for _, m := range mutants {
		if m.Type() == mt && m.Position().Offset == offset {
			return m
		}
	}
	t.Fatalf("no %s mutant at offset %d", mt, offset)

	return nil
}

// A mutant run through schemata never applies its change to a file.
func TestTokenChangeWithoutAnOverlay(t *testing.T) {
	src := []byte("package p // π\n//line generated.go:99\nfunc positive(π int) bool { return π > 0 }\n")
	m := mutantAt(t, src, mutator.ConditionalsBoundary, strings.IndexByte(string(src), '>'))
	pos, before, after := m.TokenChange()
	if pos.Filename != fuzzSourcePath || pos.Line != 3 || pos.Column != 38 || before != ">" || after != ">=" {
		t.Errorf("want > to >= at 3:38, got %s to %s at %s", before, after, pos)
	}
}

// The outer addition is visited before the inner one.
func TestTokenChangeOnTheSameLine(t *testing.T) {
	src := []byte("package p\nfunc f(π int) int { return π + π + (π + π) }\n")
	mutants, ok := discoverMutants(t, src)
	if !ok {
		t.Fatal("could not parse the example")
	}
	columns := map[int]bool{30: true, 34: true, 39: true}
	for _, m := range mutants {
		pos, _, _ := m.TokenChange()
		delete(columns, pos.Column)
	}
	if len(columns) != 0 {
		t.Errorf("no mutants at columns %v", columns)
	}
}
