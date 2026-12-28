/*
 * Copyright 2022 The Gremlins Authors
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
	"maps"
	"slices"
	"testing"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TestFlipBooleans checks that a true or false literal gets a mutant, and that
// constants, field names, selectors and shadowed identifiers get none.
func TestFlipBooleans(t *testing.T) {
	t.Parallel()

	const fixture = "testdata/fixtures/flipbool_go"
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:                           true,
		configuration.MutantTypeEnabledKey(mutator.FlipBooleans): true,
	})
	defer viperReset()

	mapFS, mod, c := loadFixture(fixture, ".")
	defer c()

	cov := fullyCovered(fixture)
	mut := engine.New(mod, engine.CodeData{Cov: cov.Profile}, newJobDealerStub(t), engine.WithDirFs(mapFS))
	res := mut.Run(context.Background())

	var got []int
	flips := map[int]string{}
	for _, m := range res.Mutants {
		if m.Type() == mutator.FlipBooleans {
			got = append(got, m.Position().Line)
			flips[m.Position().Line] = m.Change().Text
		}
	}
	if wantFlips := map[int]string{18: "true", 23: "false", 27: "true", 34: "false"}; !maps.Equal(flips, wantFlips) {
		t.Errorf("want flipped literals %v, got %v", wantFlips, flips)
	}
	slices.Sort(got)

	// 18: the struct field value. 23: the argument. 27: the false assigned to the
	// shadowing variable; the variable's own uses resolve to it and get none.
	// 34: the only key of a map literal. The two keys of line 33 would repeat
	// each other once flipped, and the key of a named struct literal is a field.
	want := []int{18, 23, 27, 34}
	if !slices.Equal(got, want) {
		t.Errorf("want %s mutants on lines %v, got %v", mutator.FlipBooleans, want, got)
	}
}
