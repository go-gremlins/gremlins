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
	noReason    = ""
)

func TestNotCoveredMutantsSayWhyNoTestCanCoverThem(t *testing.T) {
	// The first switch ran and took its first case; nothing else ran.
	ran := stmts(reasonSrc, "switch {", `return "big"`)
	mutants := reasonMutants(t, reasonSrc, ran)

	tests := []struct {
		mark   mark
		status mutator.Status
		reason string
	}{
		{mark{"10 + 5", "+"}, mutator.NotCovered, outsideFunc},
		{mark{"2 * 2", "*"}, mutator.NotCovered, outsideFunc},
		{mark{"2 * 3", "*"}, mutator.NotCovered, outsideFunc},
		{mark{"1 + 1", "+"}, mutator.NotCovered, outsideFunc},
		// A function literal's body has blocks of its own: running it covers it.
		{mark{"a + 1", "+"}, mutator.NotCovered, noReason},
		{mark{"n > 10", ">"}, mutator.Runnable, noReason},
		{mark{"n < -10", "<"}, mutator.NotCovered, switchCase},
		// A switch that never ran needs a test that runs it.
		{mark{"n != 0", "!="}, mutator.NotCovered, noReason},
		{mark{"n - 1", "-"}, mutator.NotCovered, noReason},
		{mark{"3 - 1", "-"}, mutator.NotCovered, outsideFunc},
	}
	for _, tc := range tests {
		line, col := position(reasonSrc, tc.mark.expr, tc.mark.op)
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

	mutants := map[string][]mutator.Mutator{}
	for _, m := range mut.Run(context.Background()).Mutants {
		at := fmt.Sprintf("%d:%d", m.Position().Line, m.Position().Column)
		mutants[at] = append(mutants[at], m)
	}

	return mutants
}
