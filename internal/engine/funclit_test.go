package engine_test

import (
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// shapes holds code that Go's coverage profile leaves outside every block: a statement's block
// ends at the body of its first function literal, and the next one opens at the next statement.
const shapes = `package example

func run(f func() error) error                     { return f() }
func three(f func() int, n int, g func() int) int { return f() + n + g() }

func Shapes(a, b int, fail bool) int {
	if err := run(func() error {
		if fail {
			return nil
		}
		return nil
	}); err != nil && a > b {
		return 1
	}
	x := three(func() int {
		return a
	}, a-b, func() int {
		return b
	}) + a*b
	s := struct{ f func(); n int }{f: func() {
		x++
	}, n: a % b}
	for i := 0; i < three(func() int {
		return a
	}, 0, func() int {
		return b
	}) && i != b; i++ {
		x--
	}
	m := map[int]int{}
	m[three(func() int {
		return a
	}, 0, func() int {
		return b
	})+b]++
	return x + s.n
}
`

const (
	ifHeader     = "if err := run(func() error {"
	assignHeader = "x := three(func() int {"
	structHeader = "s := struct{ f func(); n int }{f: func() {"
	forHeader    = "for i := 0; i < three(func() int {"
	incDecHeader = "m[three(func() int {"
)

var (
	errNotNil = mark{"err != nil", "!="}
	aAboveB   = mark{"a > b", ">"}
	aTimesB   = mark{"a*b", "*"}
	aMinusB   = mark{"a-b", "-"}
	aModB     = mark{"a % b", "%"}
	increment = mark{"x++", "++"}
	iNotB     = mark{"i != b", "!="}
	forPost   = mark{"i++", "++"}
	keyPlus   = mark{"})+b", "+"}
	keyIncr   = mark{"+b]++", "++"}
)

func TestFuncLitGapCoverage(t *testing.T) {
	t.Parallel()
	tests := []caseCoverageTest{
		{
			name:    "an if condition after a literal reads covered when the if ran",
			ran:     stmts(shapes, ifHeader),
			covered: []mark{errNotNil, aAboveB},
		},
		{
			name:    "an expression after the last literal reads covered",
			ran:     stmts(shapes, assignHeader),
			covered: []mark{aTimesB},
		},
		{
			name:    "an argument between two literals reads covered",
			ran:     stmts(shapes, assignHeader),
			covered: []mark{aMinusB},
		},
		{
			name:    "a composite-literal field after a literal reads covered",
			ran:     stmts(shapes, structHeader),
			covered: []mark{aModB},
		},
		{
			name:    "a for condition and post after literals read covered when the for ran",
			ran:     stmts(shapes, forHeader),
			covered: []mark{iNotB, forPost},
		},
		{
			name:    "an increment after a literal reads covered",
			ran:     stmts(shapes, incDecHeader),
			covered: []mark{keyPlus, keyIncr},
		},
		{
			name:   "a statement that never ran leaves its gaps unread",
			unread: []mark{errNotNil, aTimesB, aModB},
		},
		{
			name:    "a literal body keeps its own coverage",
			ran:     stmts(shapes, structHeader),
			covered: []mark{aModB},
			unread:  []mark{increment},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			statuses := caseMutantStatuses(t, shapes, tc.ran)

			for _, m := range tc.covered {
				assertCaseStatus(t, statuses, shapes, m, mutator.Runnable)
			}
			for _, m := range tc.unread {
				assertCaseStatus(t, statuses, shapes, m, mutator.NotCovered)
			}
		})
	}
}
