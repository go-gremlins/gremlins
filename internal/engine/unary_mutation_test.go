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
	"fmt"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestUnaryOperatorsAreNotMutatedAsBinaryOnes(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		fixture  string
		want     mutator.Type
		mutating bool
	}{
		{
			name:     "a prefix & is address-of, not bitwise AND",
			fixture:  "testdata/fixtures/unary_and_go",
			mutating: false,
		},
		{
			name:     "a prefix ^ is complement, not XOR",
			fixture:  "testdata/fixtures/unary_xor_go",
			mutating: false,
		},
		{
			name:     "an infix & is still INVERT_BITWISE",
			fixture:  "testdata/fixtures/and_go",
			want:     mutator.InvertBitwise,
			mutating: true,
		},
		{
			name:     "an infix ^ is still INVERT_BITWISE",
			fixture:  "testdata/fixtures/xor_go",
			want:     mutator.InvertBitwise,
			mutating: true,
		},
		{
			name:     "a prefix - is still INVERT_NEGATIVES",
			fixture:  "testdata/fixtures/negative_sub_go",
			want:     mutator.InvertNegatives,
			mutating: true,
		},
		{
			name:     "a prefix + is still ARITHMETIC_BASE",
			fixture:  "testdata/fixtures/unary_add_go",
			want:     mutator.ArithmeticBase,
			mutating: true,
		},
		{
			name:     "an infix + is still ARITHMETIC_BASE",
			fixture:  "testdata/fixtures/add_go",
			want:     mutator.ArithmeticBase,
			mutating: true,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			viperSet(map[string]any{configuration.UnleashDryRunKey: true})
			defer viperReset()

			mapFS, mod, c := loadFixture(tc.fixture, ".")
			defer c()

			mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(mapFS))
			got := mut.Run(context.Background()).Mutants

			if !tc.mutating {
				if len(got) != 0 {
					t.Fatalf("expected no mutant, got %d: %s", len(got), describe(got))
				}

				return
			}

			for _, g := range got {
				if g.Type() == tc.want {
					return
				}
			}

			t.Fatalf("expected a %s mutant, got %s", tc.want, describe(got))
		})
	}
}

func describe(mutants []mutator.Mutator) string {
	described := make([]string, 0, len(mutants))
	for _, m := range mutants {
		described = append(described, fmt.Sprintf("%s at %s", m.Type(), m.Position()))
	}

	return strings.Join(described, ", ")
}
