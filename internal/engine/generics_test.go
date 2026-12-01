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
	"testing"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TestGenericUnionConstraintsAreNotMutated pins #252: a `|` that unions types in a constraint is
// not a bitwise OR, so it must not become an INVERT_BITWISE mutant, while value-level operators in
// the same file, including one inside an interface method signature, are still mutated.
func TestGenericUnionConstraintsAreNotMutated(t *testing.T) {
	t.Parallel()

	const fixture = "testdata/fixtures/generic_union_go"
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:                            true,
		configuration.MutantTypeEnabledKey(mutator.InvertBitwise): true,
	})
	defer viperReset()

	mapFS, mod, c := loadFixture(fixture, ".")
	defer c()

	cov := fullyCovered(fixture)
	mut := engine.New(mod, engine.CodeData{Cov: cov.Profile}, newJobDealerStub(t), engine.WithDirFs(mapFS))
	res := mut.Run(context.Background())

	hasMutant := func(line int, mt mutator.Type) bool {
		for _, m := range res.Mutants {
			if m.Position().Line == line && m.Type() == mt {
				return true
			}
		}

		return false
	}

	for _, line := range []int{4, 7, 11, 26} {
		if hasMutant(line, mutator.InvertBitwise) {
			t.Errorf("line %d is a type union, want no %s mutant; got %v", line, mutator.InvertBitwise, summarize(res.Mutants))
		}
	}
	wants := []struct {
		mType mutator.Type
		line  int
	}{
		{line: 8, mType: mutator.ArithmeticBase},
		{line: 22, mType: mutator.InvertBitwise},
		{line: 27, mType: mutator.InvertBitwise},
	}
	for _, w := range wants {
		if !hasMutant(w.line, w.mType) {
			t.Errorf("want a %s mutant on line %d; got %v", w.mType, w.line, summarize(res.Mutants))
		}
	}
}
