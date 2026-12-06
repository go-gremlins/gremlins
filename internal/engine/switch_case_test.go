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

package engine_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

const switchFile = "switch.go"

// mark names one operator inside one case expression of a test source.
type mark struct{ expr, op string }

// aboveTen and belowMinusTen are the marks several test sources share.
var (
	aboveTen      = mark{"n > 10", ">"}
	belowMinusTen = mark{"n < -10", "<"}
)

type caseCoverageTest struct {
	name string
	src  string
	// ran lists the blocks a coverage run reports as executed. Go's coverage profile opens a
	// case clause's block at its body, after the case expression.
	ran     []coverage.Block
	covered []mark
	unread  []mark
}

func caseCoverageTests() []caseCoverageTest {
	every := `package example

func Switch(n int) string {
	switch {
	case n > 10:
		return "big"
	case n > 0:
		return "small"
	}
	return "none"
}
`
	pair := `package example

func Pair(n int) string {
	switch {
	case n > 10, n < -10:
		return "far"
	}
	return "near"
}
`
	later := `package example

func Later(n int) string {
	switch {
	case n > 10, n < -10:
		return "far"
	case n != 0:
		return "near"
	}
	return "zero"
}
`
	byDefault := `package example

func Default(n int) string {
	switch {
	default:
		return "other"
	case n > 10, n < -10:
		return "far"
	}
}
`
	empty := `package example

func Empty(r rune) bool {
	switch {
	case r >= 'a', r == '-':
	default:
		return false
	}
	return true
}
`
	through := `package example

func Through(n int) string {
	switch {
	case n > 10:
		fallthrough
	case n > 0:
		return "positive"
	}
	return "none"
}
`
	unmatched := `package example

func None(n int) string {
	switch {
	case n > 10:
		return "big"
	}
	return "none"
}
`
	tagged := `package example

func Tag(n, a, b int) string {
	switch n {
	case a + b:
		return "sum"
	case a * b:
		return "product"
	}
	return "none"
}
`
	labelled := `package example

func Labelled(x int) int {
	n := 0
	switch {
	case x > 0:
		n++
		goto L
	L:
		fallthrough
	case x < 5:
		n += 10
	}
	return n
}
`
	padded := `package example

func Padded(x int) int {
	n := 0
	switch {
	case x > 0:
		fallthrough; ;
	case x < 5:
		n += 10
	}
	return n
}
`
	pastThrough := `package example

func Past(n int) string {
	switch {
	case n > 10:
		fallthrough
	case n > 0:
		return "positive"
	case n != -1:
		return "other"
	}
	return "minus one"
}
`
	typed := `package example

func Typed(v any) string {
	switch v.(type) {
	case [2 + 1]int:
		return "three"
	case [2 * 2]int:
		return "four"
	}
	return "other"
}
`
	literal := `package example

func Literal(n int, call func(func() bool) bool) string {
	switch {
	case call(func() bool {
		return n > 10
	}) && n != 0:
		return "yes"
	}
	return "no"
}
`
	negated := `package example

func Negated(n, a int) string {
	switch n {
	case -a:
		return "negated"
	}
	return "none"
}
`

	return []caseCoverageTest{
		{
			name:    "a tagless switch whose every clause ran reads each case covered",
			src:     every,
			ran:     stmts(every, `return "big"`, `return "small"`, `return "none"`),
			covered: []mark{aboveTen, {"n > 0", ">"}},
		},
		{
			name:    "a clause entered through its first expression leaves the next unread",
			src:     pair,
			ran:     stmts(pair, `return "far"`, `return "near"`),
			covered: []mark{aboveTen},
			unread:  []mark{belowMinusTen},
		},
		{
			name:    "a later clause that ran proves every expression above it",
			src:     later,
			ran:     stmts(later, `return "near"`),
			covered: []mark{aboveTen, belowMinusTen, {"n != 0", "!="}},
		},
		{
			name:    "a default that ran proves every case, wherever it sits",
			src:     byDefault,
			ran:     stmts(byDefault, `return "other"`),
			covered: []mark{aboveTen, belowMinusTen},
		},
		{
			name:    "an empty clause body that ran proves its first expression",
			src:     empty,
			ran:     append(stmts(empty, `return true`), emptyBody(empty, `case r >= 'a', r == '-':`)),
			covered: []mark{{"r >= 'a'", ">="}},
			unread:  []mark{{"r == '-'", "=="}},
		},
		{
			name:    "a body entered through fallthrough proves nothing, its own list still does",
			src:     through,
			ran:     stmts(through, `fallthrough`, `return "positive"`, `return "none"`),
			covered: []mark{aboveTen},
			unread:  []mark{{"n > 0", ">"}},
		},
		{
			name:    "a clause after a fallthrough proves every expression above it",
			src:     pastThrough,
			ran:     stmts(pastThrough, `return "other"`),
			covered: []mark{aboveTen, {"n > 0", ">"}, {"n != -1", "!="}},
		},
		{
			name:    "a labelled fallthrough is a fallthrough",
			src:     labelled,
			ran:     stmts(labelled, `n++`, `fallthrough`, `n += 10`, `return n`),
			covered: []mark{{"x > 0", ">"}},
			unread:  []mark{{"x < 5", "<"}},
		},
		{
			name:    "a fallthrough followed by empty statements is a fallthrough",
			src:     padded,
			ran:     stmts(padded, `fallthrough`, `n += 10`, `return n`),
			covered: []mark{{"x > 0", ">"}},
			unread:  []mark{{"x < 5", "<"}},
		},
		{
			name:    "a function literal in a case keeps its body's own coverage",
			src:     literal,
			ran:     stmts(literal, `return "yes"`),
			covered: []mark{{"}) && n != 0", "&&"}, {"n != 0", "!="}},
			unread:  []mark{aboveTen},
		},
		{
			name:    "a type switch reads its case lists the same way",
			src:     typed,
			ran:     stmts(typed, `return "four"`),
			covered: []mark{{"2 + 1", "+"}, {"2 * 2", "*"}},
		},
		{
			name:   "a switch that matched nothing and has no default stays unread",
			src:    unmatched,
			ran:    stmts(unmatched, `return "none"`),
			unread: []mark{aboveTen},
		},
		{
			name:    "a tag switch reads its case expressions the same way",
			src:     tagged,
			ran:     stmts(tagged, `return "product"`),
			covered: []mark{{"a + b", "+"}, {"a * b", "*"}},
		},
		{
			// The operator is the expression's first byte: the span the
			// clause proves starts at it, not after it.
			name:    "a case expression that starts with its operator is covered from its first byte",
			src:     negated,
			ran:     stmts(negated, `return "negated"`),
			covered: []mark{{"-a", "-"}},
		},
	}
}

func TestCaseExpressionCoverage(t *testing.T) {
	t.Parallel()
	for _, tc := range caseCoverageTests() {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			statuses := caseMutantStatuses(t, tc.src, tc.ran)

			for _, m := range tc.covered {
				assertCaseStatus(t, statuses, tc.src, m, mutator.Runnable)
			}
			for _, m := range tc.unread {
				assertCaseStatus(t, statuses, tc.src, m, mutator.NotCovered)
			}
		})
	}
}

// caseMutantStatuses runs the engine over src with ran as its coverage and returns the status of
// every mutant, keyed by its "line:column".
func caseMutantStatuses(t *testing.T, src string, ran []coverage.Block) map[string][]mutator.Status {
	t.Helper()
	enabled := map[string]any{configuration.UnleashDryRunKey: true}
	for _, mt := range mutator.Types {
		enabled[configuration.MutantTypeEnabledKey(mt)] = true
	}
	viperSet(enabled)
	defer viperReset()

	mapFS := fstest.MapFS{switchFile: {Data: []byte(src)}}
	mod := gomodule.GoModule{Name: expectedModule, Root: ".", CallingDir: "."}
	cov := coverage.Profile{switchFile: ran}
	mut := engine.New(mod, engine.CodeData{Cov: cov}, newJobDealerStub(t), engine.WithDirFs(mapFS))

	statuses := map[string][]mutator.Status{}
	for _, m := range mut.Run(context.Background()).Mutants {
		at := fmt.Sprintf("%d:%d", m.Position().Line, m.Position().Column)
		statuses[at] = append(statuses[at], m.Status())
	}

	return statuses
}

func assertCaseStatus(t *testing.T, statuses map[string][]mutator.Status, src string, m mark, want mutator.Status) {
	t.Helper()
	line, col := position(src, m.expr, m.op)
	at := fmt.Sprintf("%d:%d", line, col)
	got, ok := statuses[at]
	if !ok {
		t.Fatalf("no mutant at %s (%q in %q); mutants: %v", at, m.op, m.expr, statuses)
	}
	for _, s := range got {
		if s != want {
			t.Errorf("%q in %q at %s: got %s, want %s", m.op, m.expr, at, s, want)
		}
	}
}

// position returns the 1-based line and byte column of op inside the first occurrence of expr.
func position(src, expr, op string) (int, int) {
	start := strings.Index(src, expr)
	if start < 0 {
		panic(fmt.Sprintf("%q is not in the source", expr))
	}
	offset := start + strings.Index(expr, op)
	line := strings.Count(src[:offset], "\n") + 1
	col := offset - strings.LastIndex(src[:offset], "\n")

	return line, col
}

// stmts returns the single-line coverage block of each statement, as a coverage run writes it.
func stmts(src string, statements ...string) []coverage.Block {
	blocks := make([]coverage.Block, 0, len(statements))
	for _, s := range statements {
		line, col := position(src, s, s)
		blocks = append(blocks, coverage.Block{StartLine: line, StartCol: col, EndLine: line, EndCol: col + len(s)})
	}

	return blocks
}

// emptyBody returns the zero-length block a coverage run writes just after the colon of a case
// clause with no statements.
func emptyBody(src, clause string) coverage.Block {
	line, col := position(src, clause, clause)
	end := col + len(clause)

	return coverage.Block{StartLine: line, StartCol: end, EndLine: line, EndCol: end}
}

// selectSrc's comm clauses sit between the select's block, which ends at its brace, and each
// clause's block, which opens after its colon.
const selectSrc = `package example

func Select(arr []int, i, a, b int, out chan int, chans []chan int) int {
	select {
	case out <- a + b:
		return 1
	case arr[i+1] = <-chans[i-1]:
		return 2
	case <-chans[i*2]:
	default:
	}
	return 0
}
`

var (
	sendValue   = mark{"a + b", "+"}
	recvTarget  = mark{"arr[i+1]", "+"}
	recvChannel = mark{"chans[i-1]", "-"}
	recvOnly    = mark{"chans[i*2]", "*"}
)

func TestCommClauseCoverage(t *testing.T) {
	t.Parallel()
	testCases := []caseCoverageTest{
		{
			name:    "entering a select evaluates every channel and send value",
			src:     selectSrc,
			ran:     stmts(selectSrc, `select {`, `return 1`),
			covered: []mark{sendValue, recvChannel, recvOnly},
			unread:  []mark{recvTarget},
		},
		{
			name:    "a receive's target is evaluated when its case is chosen",
			src:     selectSrc,
			ran:     stmts(selectSrc, `select {`, `return 2`),
			covered: []mark{sendValue, recvTarget, recvChannel, recvOnly},
		},
		{
			name:   "a select that never ran leaves its clauses unread",
			src:    selectSrc,
			ran:    stmts(selectSrc, `return 0`),
			unread: []mark{sendValue, recvTarget, recvChannel, recvOnly},
		},
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			statuses := caseMutantStatuses(t, tc.src, tc.ran)

			for _, m := range tc.covered {
				assertCaseStatus(t, statuses, tc.src, m, mutator.Runnable)
			}
			for _, m := range tc.unread {
				assertCaseStatus(t, statuses, tc.src, m, mutator.NotCovered)
			}
		})
	}
}
