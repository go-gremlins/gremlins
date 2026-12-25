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
	"bytes"
	"context"
	"errors"
	"go/token"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/exclusion"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

const (
	defaultFixture = "testdata/fixtures/gtr_go"
	expectedModule = "example.com"
)

var testCodeData = engine.CodeData{Cov: coveredPosition(defaultFixture).Profile}

func coveredPosition(fixture string) coverage.Result {
	fn := filenameFromFixture(fixture)
	p := coverage.Profile{fn: {{StartLine: 6, EndLine: 7, StartCol: 8, EndCol: 9}}}

	return coverage.Result{Profile: p, Elapsed: 10}
}

func notCoveredPosition(fixture string) coverage.Result {
	fn := filenameFromFixture(fixture)
	p := coverage.Profile{fn: {{StartLine: 9, EndLine: 9, StartCol: 8, EndCol: 9}}}

	return coverage.Result{Profile: p, Elapsed: 10}
}

type mutationsTest struct {
	name       string
	fixture    string
	covResult  coverage.Result
	mutantType mutator.Type
	token      token.Token
	mutStatus  mutator.Status
}

var mutationsTests = []mutationsTest{
	// CONDITIONAL BOUNDARIES
	{
		name:       "it recognizes CONDITIONAL_BOUNDARY with GTR",
		fixture:    "testdata/fixtures/gtr_go",
		mutantType: mutator.ConditionalsBoundary,
		token:      token.GTR,
		covResult:  coveredPosition("testdata/fixtures/gtr_go"),
		mutStatus:  mutator.Runnable,
	},
	{
		name:       "it recognizes CONDITIONAL_BOUNDARY with LSS",
		fixture:    "testdata/fixtures/lss_go",
		mutantType: mutator.ConditionalsBoundary,
		token:      token.LSS,
		covResult:  notCoveredPosition("testdata/fixtures/lss_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes CONDITIONAL_BOUNDARY with LEQ",
		fixture:    "testdata/fixtures/leq_go",
		mutantType: mutator.ConditionalsBoundary,
		token:      token.LEQ,
		covResult:  notCoveredPosition("testdata/fixtures/leq_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes CONDITIONAL_BOUNDARY with GEQ",
		fixture:    "testdata/fixtures/geq_go",
		mutantType: mutator.ConditionalsBoundary,
		token:      token.GEQ,
		covResult:  notCoveredPosition("testdata/fixtures/geq_go"),
		mutStatus:  mutator.NotCovered,
	},
	// INCREMENT_DECREMENT
	{
		name:       "it recognizes INCREMENT_DECREMENT with INC",
		fixture:    "testdata/fixtures/inc_go",
		mutantType: mutator.IncrementDecrement,
		token:      token.INC,
		covResult:  notCoveredPosition("testdata/fixtures/inc_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INCREMENT_DECREMENT with DEC",
		fixture:    "testdata/fixtures/dec_go",
		mutantType: mutator.IncrementDecrement,
		token:      token.DEC,
		covResult:  notCoveredPosition("testdata/fixtures/dec_go"),
		mutStatus:  mutator.NotCovered,
	},
	// CONDITIONAL_NEGATION
	{
		name:       "it recognizes CONDITIONAL_NEGATION with EQL",
		fixture:    "testdata/fixtures/eql_go",
		mutantType: mutator.ConditionalsNegation,
		token:      token.EQL,
		covResult:  notCoveredPosition("testdata/fixtures/eql_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes CONDITIONAL_NEGATION with NEQ",
		fixture:    "testdata/fixtures/neq_go",
		mutantType: mutator.ConditionalsNegation,
		token:      token.NEQ,
		covResult:  notCoveredPosition("testdata/fixtures/neq_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes CONDITIONAL_NEGATION with LEQ",
		fixture:    "testdata/fixtures/leq_go",
		mutantType: mutator.ConditionalsNegation,
		token:      token.LEQ,
		covResult:  notCoveredPosition("testdata/fixtures/leq_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes CONDITIONAL_NEGATION with GTR",
		fixture:    "testdata/fixtures/gtr_go",
		mutantType: mutator.ConditionalsNegation,
		token:      token.GTR,
		covResult:  notCoveredPosition("testdata/fixtures/gtr_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes CONDITIONAL_NEGATION with GEQ",
		fixture:    "testdata/fixtures/geq_go",
		mutantType: mutator.ConditionalsNegation,
		token:      token.GEQ,
		covResult:  notCoveredPosition("testdata/fixtures/geq_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes CONDITIONAL_NEGATION with LSS",
		fixture:    "testdata/fixtures/lss_go",
		mutantType: mutator.ConditionalsNegation,
		token:      token.LSS,
		covResult:  notCoveredPosition("testdata/fixtures/lss_go"),
		mutStatus:  mutator.NotCovered,
	},
	// INVERT_NEGATIVES
	{
		name:       "it recognizes INVERT_NEGATIVE with SUB",
		fixture:    "testdata/fixtures/negative_sub_go",
		mutantType: mutator.InvertNegatives,
		token:      token.SUB,
		covResult:  notCoveredPosition("testdata/fixtures/negative_sub_go"),
		mutStatus:  mutator.NotCovered,
	},
	// ARITHMETIC_BASIC
	{
		name:       "it recognizes ARITHMETIC_BASIC with ADD",
		fixture:    "testdata/fixtures/add_go",
		mutantType: mutator.ArithmeticBase,
		token:      token.ADD,
		covResult:  notCoveredPosition("testdata/fixtures/add_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes ARITHMETIC_BASIC with SUB",
		fixture:    "testdata/fixtures/sub_go",
		mutantType: mutator.ArithmeticBase,
		token:      token.SUB,
		covResult:  notCoveredPosition("testdata/fixtures/sub_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes ARITHMETIC_BASIC with MUL",
		fixture:    "testdata/fixtures/mul_go",
		mutantType: mutator.ArithmeticBase,
		token:      token.MUL,
		covResult:  notCoveredPosition("testdata/fixtures/mul_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes ARITHMETIC_BASIC with QUO",
		fixture:    "testdata/fixtures/quo_go",
		mutantType: mutator.ArithmeticBase,
		token:      token.QUO,
		covResult:  notCoveredPosition("testdata/fixtures/quo_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes ARITHMETIC_BASIC with REM",
		fixture:    "testdata/fixtures/rem_go",
		mutantType: mutator.ArithmeticBase,
		token:      token.REM,
		covResult:  notCoveredPosition("testdata/fixtures/rem_go"),
		mutStatus:  mutator.NotCovered,
	},
	// INVERT_LOGICAL
	{
		name:       "it recognizes INVERT_LOGICAL with LAND",
		fixture:    "testdata/fixtures/land_go",
		mutantType: mutator.InvertLogical,
		token:      token.LAND,
		covResult:  notCoveredPosition("testdata/fixtures/land_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_LOGICAL with LOR",
		fixture:    "testdata/fixtures/lor_go",
		mutantType: mutator.InvertLogical,
		token:      token.LOR,
		covResult:  notCoveredPosition("testdata/fixtures/lor_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_LOOP_CONTROL with CONTINUE",
		fixture:    "testdata/fixtures/loop_continue_go",
		mutantType: mutator.InvertLoopControl,
		token:      token.CONTINUE,
		covResult:  notCoveredPosition("testdata/fixtures/loop_continue_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_LOOP_CONTROL with BREAK",
		fixture:    "testdata/fixtures/loop_break_go",
		mutantType: mutator.InvertLoopControl,
		token:      token.BREAK,
		covResult:  notCoveredPosition("testdata/fixtures/loop_break_go"),
		mutStatus:  mutator.NotCovered,
	},
	// INVERT_ASSIGNMENTS
	{
		name:       "it recognizes INVERT_ASSIGNMENTS with ADD_ASSIGN",
		fixture:    "testdata/fixtures/add_assign_go",
		mutantType: mutator.InvertAssignments,
		token:      token.ADD_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/add_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_ASSIGNMENTS with SUB_ASSIGN",
		fixture:    "testdata/fixtures/sub_assign_go",
		mutantType: mutator.InvertAssignments,
		token:      token.SUB_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/sub_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_ASSIGNMENTS with MUL_ASSIGN",
		fixture:    "testdata/fixtures/mul_assign_go",
		mutantType: mutator.InvertAssignments,
		token:      token.MUL_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/mul_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_ASSIGNMENTS with QUO_ASSIGN",
		fixture:    "testdata/fixtures/quo_assign_go",
		mutantType: mutator.InvertAssignments,
		token:      token.QUO_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/quo_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_ASSIGNMENTS with REM_ASSIGN",
		fixture:    "testdata/fixtures/rem_assign_go",
		mutantType: mutator.InvertAssignments,
		token:      token.REM_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/rem_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	// INVERT_BITWISE
	{
		name:       "it recognizes INVERT_BITWISE with AND",
		fixture:    "testdata/fixtures/and_go",
		mutantType: mutator.InvertBitwise,
		token:      token.AND,
		covResult:  notCoveredPosition("testdata/fixtures/and_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE with OR",
		fixture:    "testdata/fixtures/or_go",
		mutantType: mutator.InvertBitwise,
		token:      token.OR,
		covResult:  notCoveredPosition("testdata/fixtures/or_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE with XOR",
		fixture:    "testdata/fixtures/xor_go",
		mutantType: mutator.InvertBitwise,
		token:      token.XOR,
		covResult:  notCoveredPosition("testdata/fixtures/xor_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE with AND_NOT",
		fixture:    "testdata/fixtures/and_not_go",
		mutantType: mutator.InvertBitwise,
		token:      token.AND_NOT,
		covResult:  notCoveredPosition("testdata/fixtures/and_not_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE with SHL",
		fixture:    "testdata/fixtures/shl_go",
		mutantType: mutator.InvertBitwise,
		token:      token.SHL,
		covResult:  notCoveredPosition("testdata/fixtures/shl_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE with SHR",
		fixture:    "testdata/fixtures/shr_go",
		mutantType: mutator.InvertBitwise,
		token:      token.SHR,
		covResult:  notCoveredPosition("testdata/fixtures/shr_go"),
		mutStatus:  mutator.NotCovered,
	},
	// REMOVE_SELF_ASSIGNMENTS
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with ADD_ASSIGN",
		fixture:    "testdata/fixtures/add_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.ADD_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/add_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with SUB_ASSIGN",
		fixture:    "testdata/fixtures/sub_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.SUB_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/sub_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with MUL_ASSIGN",
		fixture:    "testdata/fixtures/mul_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.MUL_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/mul_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with QUO_ASSIGN",
		fixture:    "testdata/fixtures/quo_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.QUO_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/quo_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with REM_ASSIGN",
		fixture:    "testdata/fixtures/rem_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.REM_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/rem_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with AND_ASSIGN",
		fixture:    "testdata/fixtures/and_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.AND_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/and_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with OR_ASSIGN",
		fixture:    "testdata/fixtures/or_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.OR_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/or_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with XOR_ASSIGN",
		fixture:    "testdata/fixtures/xor_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.XOR_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/xor_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with SHL_ASSIGN",
		fixture:    "testdata/fixtures/shl_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.SHL_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/shl_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with SHR_ASSIGN",
		fixture:    "testdata/fixtures/shr_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.SHR_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/shr_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes REMOVE_SELF_ASSIGNMENTS with AND_NOT_ASSIGN",
		fixture:    "testdata/fixtures/and_not_assign_go",
		mutantType: mutator.RemoveSelfAssignments,
		token:      token.AND_NOT_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/and_not_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	// INVERT_BITWISE_ASSIGNMENTS
	{
		name:       "it recognizes INVERT_BITWISE_ASSIGNMENTS with AND_ASSIGN",
		fixture:    "testdata/fixtures/and_assign_go",
		mutantType: mutator.InvertBitwiseAssignments,
		token:      token.AND_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/and_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE_ASSIGNMENTS with OR_ASSIGN",
		fixture:    "testdata/fixtures/or_assign_go",
		mutantType: mutator.InvertBitwiseAssignments,
		token:      token.OR_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/or_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE_ASSIGNMENTS with XOR_ASSIGN",
		fixture:    "testdata/fixtures/xor_assign_go",
		mutantType: mutator.InvertBitwiseAssignments,
		token:      token.XOR_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/xor_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE_ASSIGNMENTS with AND_NOT_ASSIGN",
		fixture:    "testdata/fixtures/and_not_assign_go",
		mutantType: mutator.InvertBitwiseAssignments,
		token:      token.AND_NOT_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/and_not_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE_ASSIGNMENTS with SHL_ASSIGN",
		fixture:    "testdata/fixtures/shl_assign_go",
		mutantType: mutator.InvertBitwiseAssignments,
		token:      token.SHL_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/shl_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it recognizes INVERT_BITWISE_ASSIGNMENTS with SHR_ASSIGN",
		fixture:    "testdata/fixtures/shr_assign_go",
		mutantType: mutator.InvertBitwiseAssignments,
		token:      token.SHR_ASSIGN,
		covResult:  notCoveredPosition("testdata/fixtures/shr_assign_go"),
		mutStatus:  mutator.NotCovered,
	},
	// Common behaviours
	{
		name:       "it works with recursion",
		fixture:    "testdata/fixtures/geq_land_true_go",
		mutantType: mutator.ConditionalsBoundary,
		token:      token.GEQ,
		covResult:  notCoveredPosition("testdata/fixtures/geq_go"),
		mutStatus:  mutator.NotCovered,
	},
	{
		name:       "it skips illegal tokens",
		fixture:    "testdata/fixtures/illegal_go",
		mutantType: mutator.ConditionalsBoundary,
		token:      token.ILLEGAL,
		covResult:  notCoveredPosition("testdata/fixtures/illegal_go"),
	},
}

// A mutant's file name is relative to the folder the run started in; its
// package is not.
func TestMutantPackageHasTheFolderTheRunStartedIn(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mapFS, mod, c := loadFixture("testdata/fixtures/geq_go", "internal/billing")
	defer c()

	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(mapFS))
	res := mut.Run(context.Background())
	if len(res.Mutants) == 0 {
		t.Fatal("want mutants")
	}
	for _, m := range res.Mutants {
		if want := mod.Name + "/internal/billing"; m.Pkg() != want {
			t.Errorf("want %s in package %s, got %s", m.ID(), want, m.Pkg())
		}
	}
}

func TestMutations(t *testing.T) {
	t.Parallel()
	for _, tc := range mutationsTests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			viperSet(map[string]any{configuration.UnleashDryRunKey: true})
			defer viperReset()

			mapFS, mod, c := loadFixture(tc.fixture, ".")
			defer c()

			mut := engine.New(mod, engine.CodeData{Cov: tc.covResult.Profile}, newJobDealerStub(t), engine.WithDirFs(mapFS))
			res := mut.Run(context.Background())
			got := res.Mutants

			if res.Module != expectedModule {
				t.Errorf("expected module to be %q, got %q", expectedModule, res.Module)
			}
			if res.Root != mod.Root {
				t.Errorf("expected root to be %q, got %q", mod.Root, res.Root)
			}

			if tc.token == token.ILLEGAL {
				if len(got) != 0 {
					t.Errorf("expected no mutator found")
				}

				return
			}

			for _, g := range got {
				if g.Type() == tc.mutantType && g.Status() == tc.mutStatus && g.Pos() > 0 {
					// PASS
					return
				}
			}

			t.Errorf("expected tokenMutations list to contain the found mutation")
			t.Log(got)
		})
	}
}

func TestMutantSkipDisabled(t *testing.T) {
	t.Parallel()
	for _, mt := range mutator.Types {
		mt := mt
		t.Run(mt.String(), func(t *testing.T) {
			t.Parallel()
			mapFS, mod, c := loadFixture(defaultFixture, ".")
			defer c()

			viperSet(map[string]any{
				configuration.UnleashDryRunKey:         true,
				configuration.MutantTypeEnabledKey(mt): false,
			})
			defer viperReset()

			mut := engine.New(mod, testCodeData, newJobDealerStub(t), engine.WithDirFs(mapFS))
			res := mut.Run(context.Background())
			got := res.Mutants

			for _, m := range got {
				if m.Type() == mt {
					t.Fatalf("expected %q not to be in the found tokens", mt)
				}
			}
		})
	}
}

func TestDisablingOneMutantTypeDoesNotDisableOthersForSameToken(t *testing.T) {
	t.Parallel()
	mapFS, mod, c := loadFixture(defaultFixture, ".")
	defer c()

	viperSet(map[string]any{
		configuration.UnleashDryRunKey:                                   true,
		configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary): false,
		configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation): true,
	})
	defer viperReset()

	mut := engine.New(mod, testCodeData, newJobDealerStub(t), engine.WithDirFs(mapFS))
	res := mut.Run(context.Background())

	var hasNegation, hasBoundary bool
	for _, m := range res.Mutants {
		if m.Type() == mutator.ConditionalsNegation {
			hasNegation = true
		} else if m.Type() == mutator.ConditionalsBoundary {
			hasBoundary = true
		}
	}

	if !hasNegation {
		t.Fatal("expected ConditionalsNegation mutants to still be produced")
	}
	if hasBoundary {
		t.Fatal("expected ConditionalsBoundary mutants to be disabled")
	}
}

func TestSkipTestAndNonGoFiles(t *testing.T) {
	t.Parallel()
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)

	sys := fstest.MapFS{
		"file_test.go": {Data: file},
		"folder1/file": {Data: file},
	}
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       ".",
		CallingDir: ".",
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))
	res := mut.Run(context.Background())

	if got := res.Mutants; len(got) != 0 {
		t.Errorf("should not receive results")
	}
}

// A root the walk cannot read is an error, not an empty module.
func TestDiscoverReturnsTheWalkError(t *testing.T) {
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	missing := os.DirFS(filepath.Join(t.TempDir(), "missing"))
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(missing))

	got, err := mut.Discover()
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("want the missing root's error, got %v", err)
	}
	if len(got) != 0 {
		t.Errorf("found %d mutants under a missing root, want none", len(got))
	}
}

func TestSkipsTestdataAndVendorDirs(t *testing.T) {
	t.Parallel()
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)

	// Valid Go files that would yield mutants if walked; they must be skipped
	// because they live under testdata/ and vendor/, under directories whose
	// names start with "." or "_", or in a nested module.
	sys := fstest.MapFS{
		"testdata/file.go":          {Data: file},
		"vendor/example.com/lib.go": {Data: file},
		".cache/file.go":            {Data: file},
		"_examples/file.go":         {Data: file},
		"pkg/.hidden/file.go":       {Data: file},
		"nested/go.mod":             {Data: []byte("module example.com/nested\n\ngo 1.27\n")},
		"nested/file.go":            {Data: file},
	}
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       ".",
		CallingDir: ".",
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))
	res := mut.Run(context.Background())

	if got := res.Mutants; len(got) != 0 {
		t.Errorf("expected files under testdata/, vendor/, dot/underscore dirs and nested modules to be skipped, got %d mutants", len(got))
	}
}

// TestWalksNormalDirs is the positive control for TestSkipsTestdataAndVendorDirs:
// a plain package directory must still be walked, proving the root "." is not
// skipped by the dot/underscore rule.
func TestWalksNormalDirs(t *testing.T) {
	t.Parallel()
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)

	sys := fstest.MapFS{
		"pkg/file.go": {Data: file},
	}
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       ".",
		CallingDir: ".",
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))
	res := mut.Run(context.Background())

	if got := res.Mutants; len(got) == 0 {
		t.Errorf("expected files under a normal directory to be walked, got no mutants")
	}
}

func TestDoesNotPanicOnUnparseableFile(t *testing.T) {
	t.Parallel()
	// Run must skip a file that opens but cannot be read (regression test for
	// SIGSEGV in runOnFile).
	sys := unreadableFS{
		MapFS:   fstest.MapFS{"broken.go": {Data: []byte("package main\n")}},
		failing: "broken.go",
	}
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       ".",
		CallingDir: ".",
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))

	res := mut.Run(context.Background())

	if got := res.Mutants; len(got) != 0 {
		t.Errorf("expected unparseable file to be skipped, got %d mutants", len(got))
	}
}

// unreadableFS wraps a MapFS but returns a file that errors on Read for the
// named path.
type unreadableFS struct {
	fstest.MapFS
	failing string
}

func (u unreadableFS) Open(name string) (fs.File, error) {
	if name == u.failing {
		return unreadableFile{}, nil
	}

	return u.MapFS.Open(name)
}

type unreadableFile struct{}

func (unreadableFile) Stat() (fs.FileInfo, error) { return nil, errors.New("stat failed") }
func (unreadableFile) Read([]byte) (int, error)   { return 0, errors.New("read failed") }
func (unreadableFile) Close() error               { return nil }

func TestSkipNotDiffMutants(t *testing.T) {
	t.Parallel()
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)

	sys := fstest.MapFS{
		"file.go": {Data: file},
	}
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       ".",
		CallingDir: ".",
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()

	codeData := engine.CodeData{Diff: diff.Diff{
		"file.go": nil,
	}}
	mut := engine.New(mod, codeData, newJobDealerStub(t), engine.WithDirFs(sys))
	res := mut.Run(context.Background())

	if got := res.Mutants; len(got) == 0 {
		t.Errorf("should receive mutants")
	}

	for _, mutant := range res.Mutants {
		if mutant.Status() != mutator.Skipped {
			t.Errorf("all mutants should be skipped")
		}
	}
}

// TestReportsADiffThatMatchesNoWalkedFile requires the changed Go files to be
// named when none of them is a file the run walked: the run would otherwise
// skip every mutant and pass without testing anything.
func TestReportsADiffThatMatchesNoWalkedFile(t *testing.T) {
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)
	sys := fstest.MapFS{
		"file.go":                    {Data: file},
		"other_" + otherOS() + ".go": {Data: file},
	}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	changed := []diff.Change{{StartLine: 1, EndLine: 100}}

	testCases := map[string]struct {
		diff diff.Diff
		want []string
	}{
		"no_diff":           {},
		"diff_matches":      {diff: diff.Diff{"file.go": changed, "gone.go": changed}},
		"build_excluded":    {diff: diff.Diff{diff.FileName("other_" + otherOS() + ".go"): changed}},
		"only_tests_change": {diff: diff.Diff{"file_test.go": changed, "README.md": changed}},
		"only_deletions":    {diff: diff.Diff{"pkg/file.go": nil}},
		"no_file_matches":   {diff: diff.Diff{"pkg/file.go": changed, "pkg/b.go": changed, "pkg/b_test.go": changed}, want: []string{"pkg/b.go", "pkg/file.go"}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashDryRunKey: true})
			defer viperReset()
			mut := engine.New(mod, engine.CodeData{Diff: tc.diff}, newJobDealerStub(t), engine.WithDirFs(sys))
			res := mut.Run(context.Background())

			if !slices.Equal(res.DiffUnmatched, tc.want) {
				t.Errorf("DiffUnmatched = %v, want %v", res.DiffUnmatched, tc.want)
			}
		})
	}
}

// The report lists each changed Go file with its changed lines, and whether the run walked it.
func TestRunListsTheFilesTheDiffChanged(t *testing.T) {
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)
	sys := fstest.MapFS{"file.go": {Data: file}}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fDiff := diff.Diff{
		"file.go":      {{StartLine: 2, EndLine: 4}, {StartLine: 7, EndLine: 7}},
		"gone.go":      {{StartLine: 1, EndLine: 1}},
		"file_test.go": {{StartLine: 1, EndLine: 1}},
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()

	mut := engine.New(mod, engine.CodeData{Diff: fDiff}, newJobDealerStub(t), engine.WithDirFs(sys))
	res := mut.Run(context.Background())

	want := []report.DiffFile{
		{Name: "file.go", Changes: [][2]int{{2, 4}, {7, 7}}, Walked: true},
		{Name: "gone.go", Changes: [][2]int{{1, 1}}},
	}
	if d := cmp.Diff(want, res.DiffFiles); d != "" {
		t.Error(d)
	}
	skipped := 0
	for _, m := range res.Mutants {
		if m.Status() == mutator.Skipped {
			skipped++
			if m.Outcome().Reason != mutator.ReasonNotInDiff {
				t.Errorf("%s: want %s, got %q", m.ID(), mutator.ReasonNotInDiff, m.Outcome().Reason)
			}
		}
	}
	if skipped == 0 {
		t.Error("want a mutant outside the diff")
	}
}

func otherOS() string {
	if runtime.GOOS == "windows" {
		return "linux"
	}

	return "windows"
}

// TestSkipsFilesTheBuildExcludes requires no mutants from files the go
// command would not compile on this platform, by file name or //go:build
// line; a file built only with a tag is mutated when --tags names it.
func TestSkipsFilesTheBuildExcludes(t *testing.T) {
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)
	otherOS, otherArch := "windows", "s390x"
	if runtime.GOOS == otherOS {
		otherOS = "linux"
	}
	if runtime.GOARCH == otherArch {
		otherArch = "amd64"
	}
	constrained := func(expr string) *fstest.MapFile {
		return &fstest.MapFile{Data: append([]byte("//go:build "+expr+"\n\n"), file...)}
	}
	sys := fstest.MapFS{
		"built.go":                          {Data: file},
		"thisos_" + runtime.GOOS + ".go":    {Data: file},
		"otheros_" + otherOS + ".go":        {Data: file},
		"otherarch_" + otherArch + ".go":    {Data: file},
		"_underscore.go":                    {Data: file},
		"nested/otheros_" + otherOS + ".go": {Data: file},
		"constrained_other.go":              constrained(otherOS),
		"constrained_this.go":               constrained(runtime.GOOS),
		"tagged.go":                         constrained("gremlinstag"),
	}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}

	testCases := map[string]struct {
		tags    string
		goFlags string
		want    []string
	}{
		"no_tags":                      {want: []string{"built.go", "constrained_this.go", "thisos_" + runtime.GOOS + ".go"}},
		"with_tags":                    {tags: "other,gremlinstag", want: []string{"built.go", "constrained_this.go", "tagged.go", "thisos_" + runtime.GOOS + ".go"}},
		"tags from GOFLAGS":            {goFlags: "-tags=other,gremlinstag", want: []string{"built.go", "constrained_this.go", "tagged.go", "thisos_" + runtime.GOOS + ".go"}},
		"the last tags of GOFLAGS win": {goFlags: "-tags=gremlinstag --tags=other", want: []string{"built.go", "constrained_this.go", "thisos_" + runtime.GOOS + ".go"}},
		"--tags wins over GOFLAGS":     {tags: "other", goFlags: "-tags=gremlinstag", want: []string{"built.go", "constrained_this.go", "thisos_" + runtime.GOOS + ".go"}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashDryRunKey: true, configuration.UnleashTagsKey: tc.tags})
			defer viperReset()
			t.Setenv("GOFLAGS", tc.goFlags)
			mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))
			res := mut.Run(context.Background())

			var got []string
			for _, m := range res.Mutants {
				if name := m.Position().Filename; !slices.Contains(got, name) {
					got = append(got, name)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("mutated files = %s, want %s", strings.Join(got, ", "), strings.Join(tc.want, ", "))
			}
		})
	}
}

// TestExcludesFilesByModulePath requires an --exclude-files rule to match the
// path from the module root, whichever package the run is given.
func TestExcludesFilesByModulePath(t *testing.T) {
	file, err := os.ReadFile("testdata/fixtures/geq_go")
	if err != nil {
		t.Fatal(err)
	}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "internal/db"}
	sys := fstest.MapFS{"repo.go": {Data: file}, "gen/query.go": {Data: file}}

	testCases := map[string]struct {
		rule string
		want []string
	}{
		"module_path":       {rule: "^internal/db/gen/", want: []string{"internal/db/repo.go"}},
		"path_from_package": {rule: "^gen/", want: []string{"internal/db/gen/query.go", "internal/db/repo.go"}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashDryRunKey: true, configuration.UnleashExcludeFiles: []string{tc.rule}})
			defer viperReset()
			rules, err := exclusion.New()
			if err != nil {
				t.Fatal(err)
			}
			mut := engine.New(mod, engine.CodeData{Exclusion: rules}, newJobDealerStub(t), engine.WithDirFs(sys))
			res := mut.Run(context.Background())

			var got []string
			for _, m := range res.Mutants {
				if name, _, _ := strings.Cut(m.ID(), ":"); !slices.Contains(got, name) {
					got = append(got, name)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("mutated files = %s, want %s", strings.Join(got, ", "), strings.Join(tc.want, ", "))
			}
		})
	}
}

func TestStopsOnCancel(t *testing.T) {
	mapFS, mod, c := loadFixture(defaultFixture, ".")
	defer c()

	mut := engine.New(mod, testCodeData, newJobDealerStub(t), engine.WithDirFs(mapFS))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := mut.Run(ctx)

	if len(res.Mutants) > 0 {
		t.Errorf("expected to receive no mutants, got %d", len(res.Mutants))
	}
}

func TestPackageDiscovery(t *testing.T) {
	testCases := []struct {
		name     string
		fromPkg  string
		wantPath string
		intMode  bool
	}{
		{
			name:     "from root, normal mode",
			fromPkg:  ".",
			intMode:  false,
			wantPath: "example.com",
		},
		{
			name:     "from subpackage, normal mode",
			fromPkg:  "testdata/main/fixture",
			intMode:  false,
			wantPath: "example.com/testdata/main/fixture",
		},
		{
			// The fixture is `package main`: the import path is still the file's directory.
			name:     "a main package under cmd",
			fromPkg:  "cmd/app",
			intMode:  false,
			wantPath: "example.com/cmd/app",
		},
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashIntegrationMode: tc.intMode,
				configuration.UnleashTagsKey:         "tag1 tag2",
			})
			defer viperReset()
			mapFS, mod, c := loadFixture(defaultFixture, tc.fromPkg)
			defer c()

			jds := newJobDealerStub(t)
			mut := engine.New(mod, testCodeData, jds, engine.WithDirFs(mapFS))

			_ = mut.Run(context.Background())

			got := jds.gotMutants[0].Pkg()

			if got != tc.wantPath {
				t.Errorf("want %q, got %q", tc.wantPath, got)
			}
		})
	}
}

// openRecorder records every name opened in the fs it wraps.
type openRecorder struct {
	fs.FS
	opened []string
}

func (o *openRecorder) Open(name string) (fs.File, error) {
	o.opened = append(o.opened, name)

	return o.FS.Open(name)
}

func TestMutatesOnlyTheTargets(t *testing.T) {
	file, err := os.ReadFile("testdata/fixtures/geq_go")
	if err != nil {
		t.Fatal(err)
	}
	sys := &openRecorder{FS: fstest.MapFS{
		"a/x/f.go":   {Data: file},
		"a/x/s/f.go": {Data: file},
		"a/y/f.go":   {Data: file},
		"b/f.go":     {Data: file},
		"bb/f.go":    {Data: file},
		"f.go":       {Data: file},
	}}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: ".", Targets: []string{filepath.Join("a", "x"), "b"}}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()

	jds := newJobDealerStub(t)
	mut := engine.New(mod, engine.CodeData{}, jds, engine.WithDirFs(sys))
	_ = mut.Run(context.Background())

	var got []string
	for _, m := range jds.gotMutants {
		got = append(got, m.Pkg())
	}
	slices.Sort(got)
	got = slices.Compact(got)
	want := []string{"example.com/a/x", "example.com/a/x/s", "example.com/b"}
	if !slices.Equal(got, want) {
		t.Errorf("mutated %q, want %q", got, want)
	}
	for _, name := range sys.opened {
		if name == "a/y" || name == "bb" {
			t.Errorf("walked into %s, which holds no target", name)
		}
	}
}

// TestMutatesAnUntrackedFileUnderDiff runs --diff where the only change is a
// file git does not track yet: the run must not say nothing changed, and it
// must mutate that file.
func TestMutatesAnUntrackedFileUnderDiff(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		//nolint:gosec // G204: the test passes fixed git arguments
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	git("tag", "base")
	if err := os.WriteFile(filepath.Join(repo, "new.go"), []byte("package p\n\nfunc f(a int) bool {\n\treturn a > 1\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	viperSet(map[string]any{configuration.UnleashDryRunKey: true, configuration.UnleashDiffRef: "base"})
	defer viperReset()
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	mod := gomodule.GoModule{Name: expectedModule, Root: repo, CallingDir: "."}
	d, err := diff.New(mod)
	if err != nil {
		t.Fatal(err)
	}
	mut := engine.New(mod, engine.CodeData{Diff: d}, newJobDealerStub(t), engine.WithDirFs(os.DirFS(repo)))
	res := mut.Run(context.Background())

	if strings.Contains(out.String(), "No changes against") {
		t.Errorf("a run with a new file says nothing changed: %q", out.String())
	}
	if len(res.Mutants) == 0 {
		t.Fatal("want mutants from the new file, got none")
	}
	for _, m := range res.Mutants {
		if m.Position().Filename != "new.go" || m.Status() == mutator.Skipped {
			t.Errorf("want a mutant of new.go that is not skipped, got %s %s", m.Position().Filename, m.Status())
		}
	}
}

// A minus sign gets one mutant: both mutators would turn it into a plus.
func TestEachMinusSignGetsOneMutant(t *testing.T) {
	t.Parallel()
	testCases := map[string]struct {
		fixture string
		want    mutator.Type
	}{
		"unary minus":  {fixture: "testdata/fixtures/negative_sub_go", want: mutator.InvertNegatives},
		"binary minus": {fixture: "testdata/fixtures/sub_go", want: mutator.ArithmeticBase},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			viperSet(map[string]any{configuration.UnleashDryRunKey: true})
			defer viperReset()
			mapFS, mod, c := loadFixture(tc.fixture, ".")
			defer c()

			mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(mapFS))
			got := mut.Run(context.Background()).Mutants

			if len(got) != 1 || got[0].Type() != tc.want {
				t.Errorf("expected one %s mutant, got %v", tc.want, got)
			}
		})
	}
}
