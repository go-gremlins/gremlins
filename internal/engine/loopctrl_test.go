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
	"slices"
	"testing"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TestInvertLoopControlSkipsTailBranches checks that a `continue` or `break` that ends a switch or
// select case, with nothing after it in the loop body, gets no mutant: swapping one for the other
// starts the next iteration either way. Every other branch statement still gets one.
func TestInvertLoopControlSkipsTailBranches(t *testing.T) {
	t.Parallel()

	const fixture = "testdata/fixtures/loopctrl_tail_go"
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:                                true,
		configuration.MutantTypeEnabledKey(mutator.InvertLoopControl): true,
	})
	defer viperReset()

	mapFS, mod, c := loadFixture(fixture, ".")
	defer c()

	cov := fullyCovered(fixture)
	mut := engine.New(mod, engine.CodeData{Cov: cov.Profile}, newJobDealerStub(t), engine.WithDirFs(mapFS))
	res := mut.Run(context.Background())

	var got []int
	for _, m := range res.Mutants {
		if m.Type() == mutator.InvertLoopControl {
			got = append(got, m.Position().Line)
		}
	}
	slices.Sort(got)

	// 27 and 49: labelled. 41: a statement follows the switch. 54: no switch. 67: the continue
	// ends a loop of its own. 75 and 95: a statement follows the if or the switch.
	want := []int{27, 41, 49, 54, 67, 75, 95}
	if !slices.Equal(got, want) {
		t.Errorf("want %s mutants on lines %v, got %v", mutator.InvertLoopControl, want, got)
	}
}
