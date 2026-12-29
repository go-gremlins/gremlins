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

package schemata_test

import (
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// fixture is a module under testdata/<name> that the behaviour harness runs
// under each of its mutants, with and without schemata: <name>_go is its package, and
// <name>_test_go its TestPrint, which prints what the package does for chosen
// values. Its functions keep no state between calls and end under every mutant.
type fixture struct {
	name string
	// mutators are the types whose mutants the harness runs in the fixture: each
	// must have one that the schema runs.
	mutators []mutator.Type
	// mutants is how many mutants the schema runs in a function, by "Function
	// TYPE", for the functions whose sites are easy to lose.
	mutants map[string]int
	// refused is how many mutants of a function, by "Function TYPE", have a site
	// with no form: they run on the per-mutant runner. Any other refusal fails
	// the harness.
	refused map[string]int
	// prints are lines the original must print, those that show the fixture
	// still exercises what it is there for.
	prints []string
	// silent is how many mutants of a function, by "Function TYPE", TestPrint
	// prints the same for as for the original, because they change nothing it
	// could print. Any other such mutant fails the harness, which would not tell
	// a schemata form that does nothing from a right one.
	silent map[string]int
}

// fixtures are the modules the harness runs. A new mutator's goes here.
var fixtures = []fixture{
	{
		name: "forms",
		mutators: []mutator.Type{
			mutator.ArithmeticBase, mutator.ConditionalsBoundary, mutator.ConditionalsNegation,
			mutator.IncrementDecrement, mutator.InvertNegatives, mutator.InvertBitwise, mutator.InvertLogical,
		},
		// recover still catching, and the side-effecting key evaluated once.
		prints: []string{
			"Recovered: bool(true)", `IncMap: [map[string]int(map[string]int{"k":1}) int(1)]`,
			"Closures: []int([]int{0, 1, 2})", "Order: [bool(false) int(6)]",
		},
		silent: map[string]int{
			// An increment of a nil map panics either way.
			"IncNilMap INCREMENT_DECREMENT": 1,
			// 6 < 3 and 6 <= 3: the call changes x first.
			"Order CONDITIONALS_BOUNDARY": 1,
			// The guard is for the mutants of the loop: the original never reaches it.
			"Closures CONDITIONALS_BOUNDARY": 1,
		},
	},
	{
		name: "stmt",
		// ARITHMETIC_BASE is for the sites nested in others.
		mutators: []mutator.Type{
			mutator.InvertAssignments, mutator.InvertBitwiseAssignments, mutator.RemoveSelfAssignments, mutator.ArithmeticBase,
		},
		// The helper form of a shift whose count is a constant, with its
		// x = count mutant.
		mutants: map[string]int{"SimpleShiftConst REMOVE_SELF_ASSIGNMENTS": 9},
		// x is 1 there: x *= y and x = y are the same.
		silent: map[string]int{"InCase REMOVE_SELF_ASSIGNMENTS": 1},
		// Each side effect once, the label taken, the closures per iteration.
		prints: []string{
			"AddAssignSideEffectLHS: [[]int([]int{1, 4, 3}) int(1)]", "AddAssignSideEffectRHS: [int(6) int(1)]",
			`MapAssignNamedMap: [stmt.counts(stmt.counts{"a":9, "b":9}) int(2)]`, "LabelledAssign: []int([]int{4, 13})",
			"ForPostAddAssign: []int([]int{0, 3, 6, 9})",
			"SimpleShiftConst: [[]uint([]uint{0x30, 0x6, 0x60, 0x6}) map[int]uint(map[int]uint{0:0x30, 1:0x1, 2:0x18}) uint8(0x80) uint8(0x21)]",
		},
	},
	{
		name:     "loopctrl",
		mutators: []mutator.Type{mutator.InvertLoopControl},
		mutants: map[string]int{
			"BreakInSwitchInLoop INVERT_LOOP_CONTROL": 1, "BreakInSelectInLoop INVERT_LOOP_CONTROL": 1,
			"LabelledBreak INVERT_LOOP_CONTROL": 1, "LabelledContinueOuter INVERT_LOOP_CONTROL": 1,
			"RangeOverFuncBreak INVERT_LOOP_CONTROL": 1, "RangeOverFuncContinue INVERT_LOOP_CONTROL": 1,
			// A continue there would not compile.
			"BreakOutsideLoop INVERT_LOOP_CONTROL": 0, "LabelledSwitchBreak INVERT_LOOP_CONTROL": 0,
		},
		prints: []string{
			"BreakInFor: [0 1 2]", "ContinueInFor: [0 2 4]", "BreakInSwitchInLoop: [0 0 10 2 20 3 30]",
			"BreakInSelectInLoop: [0 0 10 2 20]", "LabelledBreak: [0]", "LabelledContinueOuter: [0 10 20]",
			"RangeOverFuncBreak: [0 1 2]", "RangeOverFuncContinue: [1 3]",
		},
	},
	{
		// Sites in constants. Those whose value the compiler needs are refused, and
		// a constant shift count, which has no type of its own.
		name: "constant",
		mutators: []mutator.Type{
			mutator.ArithmeticBase, mutator.ConditionalsBoundary, mutator.ConditionalsNegation,
			mutator.InvertNegatives, mutator.InvertBitwise, mutator.InvertLogical,
		},
		prints: []string{
			"Group: [int(19)]", "Rune: [int32(98) float64(3) uint8(0x61)]", "TypeOnly: [int(3) uintptr(0x6)]",
			"PanicsShort: recovered runtime error: index out of range [2] with length 1",
		},
		refused: map[string]int{
			"doubled ARITHMETIC_BASE": 1, "table ARITHMETIC_BASE": 1, "Shift ARITHMETIC_BASE": 1, "Table ARITHMETIC_BASE": 2,
		},
		silent: map[string]int{
			// Both conditions have an operand that decides them: base > 6 is false.
			"Compare CONDITIONALS_NEGATION": 1, "Compare INVERT_LOGICAL": 1,
			// The operand of len is not evaluated.
			"TypeOnly ARITHMETIC_BASE": 1,
		},
	},
	{
		// Sites that take an untyped operand's type from their context, which the
		// schema must not compute in int. The array length is refused.
		name:     "untyped",
		mutators: []mutator.Type{mutator.ArithmeticBase, mutator.InvertNegatives},
		refused:  map[string]int{"Len ARITHMETIC_BASE": 1},
		prints:   []string{"Mask: [7 18446744073709551615]", "Third: [1 0]", "Neg: -32", "Typed: 13", "Len: 5"},
	},
	{
		// ARITHMETIC_BASE and the others are for the sites nested in a return.
		name: "returns",
		mutators: []mutator.Type{
			mutator.ReturnBool, mutator.ArithmeticBase, mutator.ConditionalsBoundary, mutator.ConditionalsNegation, mutator.InvertLogical,
		},
		mutants: map[string]int{
			// Both constants, but only the other one for a constant.
			"Greater RETURN_BOOL": 2, "Constant RETURN_BOOL": 2, "Bare RETURN_BOOL": 0,
			"Clauses RETURN_BOOL": 10, "Label RETURN_BOOL": 4, "Lines RETURN_BOOL": 2, "Literal RETURN_BOOL": 2,
			"Inside RETURN_BOOL": 4, "Named RETURN_BOOL": 2,
			// Their plain edits don't compile.
			"LastUse RETURN_BOOL": 2, "LastImport RETURN_BOOL": 2, "LastCall RETURN_BOOL": 2,
			"LastLines RETURN_BOOL": 2, "LastGlued RETURN_BOOL": 2, "LastNested RETURN_BOOL": 4,
		},
		silent: map[string]int{
			// Neither a == 1 nor a > 4 holds for 2.
			"Label CONDITIONALS_BOUNDARY": 1,
			// The constant is true.
			"Folded RETURN_BOOL": 1,
		},
		// The deferred change of a named result, and one operand not called.
		prints: []string{"Named: [true false]", "f g f Short: [true false]"},
	},
	{
		// Package variables, which must get their values in the order they have
		// without the helpers.
		name:     "initorder",
		mutators: []mutator.Type{mutator.ArithmeticBase},
		prints:   []string{"Order: [2 5]"},
	},
	{
		// Operands that print their name, in the forms of the mutators above.
		name: "operands",
		mutators: []mutator.Type{
			mutator.ArithmeticBase, mutator.ConditionalsBoundary, mutator.ConditionalsNegation,
			mutator.IncrementDecrement, mutator.InvertAssignments, mutator.InvertBitwise,
			mutator.InvertBitwiseAssignments, mutator.InvertLogical, mutator.InvertLoopControl,
			mutator.InvertNegatives, mutator.RemoveSelfAssignments,
		},
		// Those a helper would evaluate before a call that comes first in the plain
		// source.
		refused: map[string]int{
			"Quotients ARITHMETIC_BASE": 1, "Shifts INVERT_BITWISE": 1, "Mixed ARITHMETIC_BASE": 1,
			"Reads ARITHMETIC_BASE": 4, "Swap ARITHMETIC_BASE": 1, "Swap INVERT_BITWISE": 1,
			"Select ARITHMETIC_BASE": 1, "Compare CONDITIONALS_NEGATION": 1,
		},
		// The lengths are above 0 once their statement has assigned.
		silent: map[string]int{"ShiftEntry CONDITIONALS_BOUNDARY": 2},
		prints: []string{"GuardNil: bool(false)", "Sum: a b c int(7)"},
	},
}

// perMutantOnly holds the mutators with no schemata form, whose mutants always
// run on the per-mutant runner, each with the reason it has none.
var perMutantOnly = map[mutator.Type]string{}

// TestEveryMutatorHasAFixture requires of each mutator type a fixture for the
// harness, which then holds its schemata form to its plain mutant, or an entry
// in perMutantOnly with its reason.
func TestEveryMutatorHasAFixture(t *testing.T) {
	t.Parallel()
	for _, p := range mutatorsUnchecked(mutator.Types, fixtures, perMutantOnly) {
		t.Error(p)
	}
	for _, fx := range fixtures {
		found := map[mutator.Type]bool{}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.Join("testdata", fx.name, fx.name+"_go"), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range discover(fset.File(f.Pos()), f) {
			for _, m := range s.Muts {
				found[m.Type] = true
			}
		}
		for _, mt := range fx.mutators {
			if !found[mt] {
				t.Errorf("fixture %s states %s and has no site of it", fx.name, mt)
			}
		}
	}
}

// TestTheDocsSayWhichRunnersRunAMutator holds the Schemata and Per-mutant columns
// of the mutations page to perMutantOnly.
func TestTheDocsSayWhichRunnersRunAMutator(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("../../docs/docs/usage/mutations/index.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range runnersMisstated(string(page), mutator.Types, perMutantOnly) {
		t.Error(p)
	}
}

// runnersMisstated says what is wrong in page's table of mutators: a row for each
// of types, and no other, must say YES for the per-mutant runner, and for
// schemata unless the type is in perMutant.
func runnersMisstated(page string, types []mutator.Type, perMutant map[mutator.Type]string) []string {
	var problems []string
	want := map[string]string{}
	for _, mt := range types {
		want[mt.String()] = "schemata YES, per-mutant YES"
		if _, ok := perMutant[mt]; ok {
			want[mt.String()] = "schemata NO, per-mutant YES"
		}
	}
	for line := range strings.Lines(page) {
		// | [NAME](page.md) | Default | Schemata | Per-mutant |
		cells := strings.Split(line, "|")
		if len(cells) != 6 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "[") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimSpace(cells[1])[1:], "]")
		name = strings.ReplaceAll(strings.TrimSpace(name), " ", "_")
		got := "schemata " + strings.TrimSpace(cells[3]) + ", per-mutant " + strings.TrimSpace(cells[4])
		switch w, ok := want[name]; {
		case !ok:
			problems = append(problems, "the docs' table has a second row or no mutator for "+name)
		case got != w:
			problems = append(problems, "the docs' table says "+got+" for "+name+", want "+w)
		}
		delete(want, name)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		problems = append(problems, "the docs' table has no row for "+name)
	}

	return problems
}

// TestAMisstatedRunnerIsReported shows the check of the docs failing for each way
// the table can differ.
func TestAMisstatedRunnerIsReported(t *testing.T) {
	t.Parallel()
	const row = "| [INVERT LOGICAL ](x.md) | YES | YES | YES |\n"
	listed := map[mutator.Type]string{mutator.InvertLogical: "a reason"}
	for name, tc := range map[string]struct {
		page      string
		perMutant map[mutator.Type]string
		want      string
	}{
		"both":                {page: row},
		"per-mutant only":     {page: "| [INVERT_LOGICAL](x.md) | YES | NO | YES |\n", perMutant: listed},
		"wrongly in schemata": {page: row, perMutant: listed, want: "want schemata NO"},
		"wrongly not":         {page: "| [INVERT LOGICAL](x.md) | YES | NO | YES |\n", want: "want schemata YES"},
		"not per-mutant":      {page: "| [INVERT LOGICAL](x.md) | YES | YES | NO |\n", want: "want schemata YES"},
		"no row":              {page: "| MutationType | Default | Schemata | Per-mutant |\n", want: "no row"},
		"twice":               {page: row + row, want: "second row"},
		"unknown":             {page: row + "| [OTHER](x.md) | YES | YES | YES |\n", want: "no mutator for OTHER"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := runnersMisstated(tc.page, []mutator.Type{mutator.InvertLogical}, tc.perMutant)
			if tc.want == "" && len(got) > 0 || tc.want != "" && (len(got) != 1 || !strings.Contains(got[0], tc.want)) {
				t.Errorf("got %q, want one problem with %q", got, tc.want)
			}
		})
	}
}

// mutatorsUnchecked says what is wrong with each of types that is not either
// in a fixture or in perMutant with a reason.
func mutatorsUnchecked(types []mutator.Type, fxs []fixture, perMutant map[mutator.Type]string) []string {
	var problems []string
	for _, mt := range types {
		covered := slices.ContainsFunc(fxs, func(fx fixture) bool { return slices.Contains(fx.mutators, mt) })
		reason, listed := perMutant[mt]
		switch {
		case !covered && !listed:
			problems = append(problems, mt.String()+" has no fixture, and no reason in perMutantOnly to have none")
		case covered && listed:
			problems = append(problems, mt.String()+" has a fixture, so it cannot be in perMutantOnly")
		case listed && reason == "":
			problems = append(problems, mt.String()+" is in perMutantOnly without a reason")
		}
	}

	return problems
}

// TestAnUncheckedMutatorIsReported shows the completeness check failing for each
// way a mutator can escape it.
func TestAnUncheckedMutatorIsReported(t *testing.T) {
	t.Parallel()
	mt := mutator.InvertLogical
	with := []fixture{{name: "x", mutators: []mutator.Type{mt}}}
	for name, tc := range map[string]struct {
		fixtures  []fixture
		perMutant map[mutator.Type]string
		want      int
	}{
		"fixture":          {fixtures: with},
		"reason":           {perMutant: map[mutator.Type]string{mt: "a reason"}},
		"neither":          {want: 1},
		"both":             {fixtures: with, perMutant: map[mutator.Type]string{mt: "a reason"}, want: 1},
		"no reason":        {perMutant: map[mutator.Type]string{mt: ""}, want: 1},
		"another's reason": {perMutant: map[mutator.Type]string{mutator.InvertBitwise: "a reason"}, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := mutatorsUnchecked([]mutator.Type{mt}, tc.fixtures, tc.perMutant); len(got) != tc.want {
				t.Errorf("got %q, want %d problems", got, tc.want)
			}
		})
	}
}
