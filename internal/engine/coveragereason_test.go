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
	"maps"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

const reasonSrc = `package example

const limit = 10 + 5

var table = []int{2 * 2}

type arr [2 * 3]int

var inc = func(a int) int { return a + 1 }

func Sig(a [1 + 1]int) int { return len(a) }

func Switch(n int) string {
	switch {
	case n > 10:
		return "big"
	case n < -10:
		return "small"
	}
	return "none"
}

func Never(n int) string {
	switch {
	case n != 0:
		return "some"
	}
	return "none"
}

func Plain(n int) int {
	return n - 1
}

var after = 3 - 1
`

const (
	outsideFunc = "outside a function body"
	switchCase  = "case conditions"
	laterExpr   = "a later expression of a case list"
	noReason    = ""
)

func TestNotCoveredMutantsSayWhyTheProfileCannotShowTheyRan(t *testing.T) {
	// The first switch ran and took its first case; nothing else ran.
	ran := stmts(reasonSrc, "switch {", `return "big"`)
	mutants := reasonMutants(t, reasonSrc, ran)

	tests := []reasonCase{
		// The package's tests ran, so they ran its package-level declarations too.
		{mark{"10 + 5", "+"}, mutator.Runnable, noReason},
		{mark{"2 * 2", "*"}, mutator.Runnable, noReason},
		{mark{"2 * 3", "*"}, mutator.Runnable, noReason},
		{mark{"1 + 1", "+"}, mutator.Runnable, noReason},
		// A function literal's body has blocks of its own: running it covers it.
		{mark{"a + 1", "+"}, mutator.NotCovered, noReason},
		{mark{"n > 10", ">"}, mutator.Runnable, noReason},
		{mark{"n < -10", "<"}, mutator.NotCovered, switchCase},
		// A switch that never ran needs a test that runs it.
		{mark{"n != 0", "!="}, mutator.NotCovered, noReason},
		{mark{"n - 1", "-"}, mutator.NotCovered, noReason},
		{mark{"3 - 1", "-"}, mutator.Runnable, noReason},
	}
	checkReasons(t, reasonSrc, mutants, tests)
}

// Package-level declarations have no coverage blocks, but they run whenever a
// test binary of their package does: their mutants are tested once the package
// has a test, even one that covers nothing, and are NOT COVERED only without one.
func TestPackageLevelMutantsAreTestedWhenThePackageHasTests(t *testing.T) {
	pkgLevel := []mark{{"10 + 5", "+"}, {"2 * 2", "*"}, {"2 * 3", "*"}, {"1 + 1", "+"}, {"3 - 1", "-"}}
	tests := []struct {
		files  fstest.MapFS
		name   string
		status mutator.Status
		reason string
	}{
		{name: "no test file", status: mutator.NotCovered, reason: outsideFunc},
		{
			name:   "a test file",
			files:  fstest.MapFS{"switch_test.go": {Data: []byte("package example\n")}},
			status: mutator.Runnable,
		},
		{
			name:   "a test file that doesn't build",
			files:  fstest.MapFS{"switch_test.go": {Data: []byte("//go:build ignore\n\npackage example\n")}},
			status: mutator.NotCovered,
			reason: outsideFunc,
		},
		{
			name:   "a test file of another package",
			files:  fstest.MapFS{"other/other_test.go": {Data: []byte("package other\n")}},
			status: mutator.NotCovered,
			reason: outsideFunc,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mutants := reasonMutantsIn(t, reasonSrc, nil, tc.files)
			cases := make([]reasonCase, 0, len(pkgLevel))
			for _, m := range pkgLevel {
				cases = append(cases, reasonCase{m, tc.status, tc.reason})
			}
			checkReasons(t, reasonSrc, mutants, cases)
		})
	}
}

// A package whose code a test ran (one in another package, under -coverpkg,
// say) was initialised, so its package-level mutants are tested too.
func TestPackageLevelMutantsAreTestedWhenThePackageRan(t *testing.T) {
	ran := stmts(reasonSrc, "return n - 1")
	mutants := reasonMutantsIn(t, reasonSrc, map[string][]coverage.Block{"other.go": ran}, nil)

	checkReasons(t, reasonSrc, mutants, []reasonCase{
		{mark{"10 + 5", "+"}, mutator.Runnable, noReason},
		{mark{"3 - 1", "-"}, mutator.Runnable, noReason},
		{mark{"n - 1", "-"}, mutator.NotCovered, noReason},
	})
}

type reasonCase struct {
	mark   mark
	status mutator.Status
	reason string
}

func checkReasons(t *testing.T, src string, mutants map[string][]mutator.Mutator, tests []reasonCase) {
	t.Helper()
	for _, tc := range tests {
		line, col := position(src, tc.mark.expr, tc.mark.op)
		got, ok := mutants[fmt.Sprintf("%d:%d", line, col)]
		if !ok {
			t.Fatalf("no mutant at %d:%d (%q in %q)", line, col, tc.mark.op, tc.mark.expr)
		}
		for _, m := range got {
			reason := m.CoverageReason()
			if m.Status() != tc.status || !strings.HasPrefix(reason, tc.reason) || (tc.reason == "") != (reason == "") {
				t.Errorf("%q in %q: got %s %q, want %s with a reason starting %q",
					tc.mark.op, tc.mark.expr, m.Status(), reason, tc.status, tc.reason)
			}
		}
	}
}

// reasonMutants runs the engine over src with ran as its coverage and returns every mutant, keyed
// by its "line:column".
func reasonMutants(t *testing.T, src string, ran []coverage.Block) map[string][]mutator.Mutator {
	t.Helper()

	return reasonMutantsIn(t, src, map[string][]coverage.Block{switchFile: ran}, nil)
}

// reasonMutantsIn is reasonMutants with the coverage of each file given, and more files beside src.
func reasonMutantsIn(t *testing.T, src string, cov coverage.Profile, files fstest.MapFS) map[string][]mutator.Mutator {
	t.Helper()
	enabled := map[string]any{configuration.UnleashDryRunKey: true}
	for _, mt := range mutator.Types {
		enabled[configuration.MutantTypeEnabledKey(mt)] = true
	}
	viperSet(enabled)
	defer viperReset()

	mapFS := fstest.MapFS{switchFile: {Data: []byte(src)}}
	maps.Copy(mapFS, files)
	mod := gomodule.GoModule{Name: expectedModule, Root: ".", CallingDir: "."}
	mut := engine.New(mod, engine.CodeData{Cov: cov}, newJobDealerStub(t), engine.WithDirFs(mapFS))

	mutants := map[string][]mutator.Mutator{}
	for _, m := range mut.Run(context.Background()).Mutants {
		at := fmt.Sprintf("%d:%d", m.Position().Line, m.Position().Column)
		mutants[at] = append(mutants[at], m)
	}

	return mutants
}

const shapesSrc = `package example

func Tagged(n int) string {
	switch n {
	case 1:
		return "one"
	case 2 * 2:
		return "four"
	}
	return "other"
}

func Multi(a, b, m int) string {
	switch m {
	case a, b + 1:
		return "hit"
	}
	return "miss"
}

func Typed(v any, n int) int {
	switch v.(type) {
	case int:
		return n + 1
	}
	return n - 1
}

func Select(c chan int, n int) int {
	select {
	case c <- n * 2:
		return 1
	default:
		return 0
	}
}
`

// The shapes beyond a tagless switch: a tagged switch whose later case never
// ran, a later expression of a case list whose clause ran (only a later clause
// or the default can show it was evaluated), and a select, whose operands are
// credited when it runs and which gets no reason.
func TestNotCoveredReasonsAcrossSwitchShapes(t *testing.T) {
	ran := stmts(shapesSrc, "switch n {", `return "one"`, "switch m {", `return "hit"`, "select {", "return 0")
	mutants := reasonMutants(t, shapesSrc, ran)

	tests := []struct {
		mark   mark
		status mutator.Status
		reason string
	}{
		{mark{"2 * 2", "*"}, mutator.NotCovered, switchCase},
		{mark{"b + 1", "+"}, mutator.NotCovered, laterExpr},
		{mark{"n + 1", "+"}, mutator.NotCovered, noReason},
		{mark{"n * 2", "*"}, mutator.Runnable, noReason},
	}
	for _, tc := range tests {
		line, col := position(shapesSrc, tc.mark.expr, tc.mark.op)
		got, ok := mutants[fmt.Sprintf("%d:%d", line, col)]
		if !ok {
			t.Fatalf("no mutant at %d:%d (%q in %q)", line, col, tc.mark.op, tc.mark.expr)
		}
		for _, m := range got {
			reason := m.CoverageReason()
			if m.Status() != tc.status || !strings.HasPrefix(reason, tc.reason) || (tc.reason == "") != (reason == "") {
				t.Errorf("%q in %q: got %s %q, want %s with a reason starting %q",
					tc.mark.op, tc.mark.expr, m.Status(), reason, tc.status, tc.reason)
			}
		}
	}
}
