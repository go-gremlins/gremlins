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

// Package mutator provides mutation types, statuses, and interfaces for mutation testing.
package mutator

import (
	"go/token"
	"time"
)

// Status represents the status of a given TokenMutant.
//
//   - NotCovered means that a TokenMutant has been identified, but is not covered
//     by tests.
//   - Runnable means that a TokenMutant has been identified and is covered by tests,
//     which means it can be executed.
//   - Lived means that the TokenMutant has been tested, but the tests did pass, which
//     means the test suite is not effective in catching it.
//   - Killed means that the TokenMutant has been tested and the tests failed, which
//     means they are effective in covering this regression.
//   - Errored means that the test run for the TokenMutant reached no verdict at
//     all — the test command was terminated by a signal rather than exiting on
//     its own — so the mutant was neither killed nor did it survive.
//   - TimedOut means that the deadline over the whole test command, compile
//     included, expired, so which phase used it up is unknown.
//   - RunTimedOut means that the test binary itself reported that the tests
//     ran past their -timeout: they started, and did not finish.
//   - Flaky means that the tests killed the TokenMutant, but a rerun of them
//     with --confirm-kills passed.
//   - Equivalent means that the TokenMutant lived, and --detect-equivalent found
//     that it compiles to the same code as the original, so no test can kill it.
type Status int

// Currently supported MutantStatus.
const (
	NotCovered Status = iota
	Runnable
	Skipped
	Lived
	Killed
	NotViable
	TimedOut
	Errored
	RunTimedOut
	Flaky
	Equivalent
)

// Statuses allows to iterate over Status.
var Statuses = []Status{
	NotCovered,
	Runnable,
	Skipped,
	Lived,
	Killed,
	NotViable,
	TimedOut,
	Errored,
	RunTimedOut,
	Flaky,
	Equivalent,
}

func (ms Status) String() string {
	switch ms {
	case NotCovered:
		return "NOT COVERED"
	case Runnable:
		return "RUNNABLE"
	case Skipped:
		return "SKIPPED"
	case Lived:
		return "LIVED"
	case Killed:
		return "KILLED"
	case NotViable:
		return "NOT VIABLE"
	case TimedOut:
		return "TIMED OUT"
	case Errored:
		return "ERRORED"
	case RunTimedOut:
		return "RUN TIMED OUT"
	case Flaky:
		return "FLAKY"
	case Equivalent:
		return "EQUIVALENT"
	default:
		panic("this should not happen")
	}
}

// Reason says why a mutant ended in its status when the status alone does not.
type Reason string

// The reasons a mutant reached no verdict, or was not run.
const (
	ReasonTimeout       Reason = "timeout"
	ReasonMemoryLimit   Reason = "memory_limit"
	ReasonSignal        Reason = "signal"
	ReasonBuildFailed   Reason = "build_failed"
	ReasonNoFailingTest Reason = "no_failing_test"
	ReasonStartFailed   Reason = "start_failed"
	ReasonApplyFailed   Reason = "apply_failed"
	ReasonSuppressed    Reason = "suppressed"
	ReasonExcludedCall  Reason = "excluded_call"
	ReasonNotInDiff     Reason = "not_in_diff"
	ReasonCached        Reason = "cached"
	ReasonNotReached    Reason = "not_reached"
)

// Outcome is what testing a mutant found besides its status.
type Outcome struct {
	Reason Reason
	// Detail is free text: the directive's note, the excluded function, the signal, the output's first line.
	Detail string
	// Elapsed is how long its test run took, Timeout how long it was allowed.
	Elapsed time.Duration
	Timeout time.Duration
}

// Type represents the category of the TokenMutant.
//
// A single token.Token can be mutated in various ways depending on the
// specific mutation being tested.
// For example `<` can be mutated to `<=` in case of ConditionalsBoundary
// or `>=` in case of ConditionalsNegation.
type Type int

// The currently supported Type in Gremlins.
const (
	ArithmeticBase Type = iota
	ConditionalsBoundary
	ConditionalsNegation
	IncrementDecrement
	InvertAssignments
	InvertBitwise
	InvertBitwiseAssignments
	InvertLogical
	InvertLoopControl
	InvertNegatives
	RemoveSelfAssignments
	ReturnBool
)

// Types allows to iterate over Type.
var Types = []Type{
	ArithmeticBase,
	ConditionalsBoundary,
	ConditionalsNegation,
	InvertAssignments,
	InvertBitwise,
	InvertBitwiseAssignments,
	IncrementDecrement,
	InvertLogical,
	InvertLoopControl,
	InvertNegatives,
	RemoveSelfAssignments,
	ReturnBool,
}

// typeInfo describes a Type.
type typeInfo struct {
	name        string
	onByDefault bool
}

var typeInfos = map[Type]typeInfo{
	ArithmeticBase:           {name: "ARITHMETIC_BASE", onByDefault: true},
	ConditionalsBoundary:     {name: "CONDITIONALS_BOUNDARY", onByDefault: true},
	ConditionalsNegation:     {name: "CONDITIONALS_NEGATION", onByDefault: true},
	IncrementDecrement:       {name: "INCREMENT_DECREMENT", onByDefault: true},
	InvertAssignments:        {name: "INVERT_ASSIGNMENTS", onByDefault: true},
	InvertBitwise:            {name: "INVERT_BITWISE", onByDefault: true},
	InvertBitwiseAssignments: {name: "INVERT_BITWISE_ASSIGNMENTS", onByDefault: true},
	InvertLogical:            {name: "INVERT_LOGICAL", onByDefault: true},
	InvertLoopControl:        {name: "INVERT_LOOP_CONTROL", onByDefault: true},
	InvertNegatives:          {name: "INVERT_NEGATIVES", onByDefault: true},
	RemoveSelfAssignments:    {name: "REMOVE_SELF_ASSIGNMENTS", onByDefault: true},
	ReturnBool:               {name: "RETURN_BOOL"},
}

func (mt Type) String() string {
	info, ok := typeInfos[mt]
	if !ok {
		panic("this should not happen")
	}

	return info.name
}

// EnabledByDefault reports whether mutants of the type are made when no
// setting says otherwise.
func (mt Type) EnabledByDefault() bool {
	return typeInfos[mt].onByDefault
}

// RenamedType is the old name of a mutator type, which still works as input
// until 2.0: as a flag, a config key, in a //nomutant directive and in a
// mutant ID.
type RenamedType struct {
	Old  string
	Type Type
}

// RenamedTypes lists the old names of the mutator types.
var RenamedTypes = []RenamedType{
	{Old: "INVERT_BWASSIGN", Type: InvertBitwiseAssignments},
	{Old: "INVERT_LOOPCTRL", Type: InvertLoopControl},
}

// Change is the edit a Mutator makes to its source file: Text takes the place
// of Source[From:To].
type Change struct {
	// File is the file that is changed, whatever a //line directive in it
	// says. Like the name in a Position, it is relative to the directory the
	// run started in.
	File string
	Text string
	// Source is the file as it was when the Mutator was found.
	Source   []byte
	From, To int
	// Old and New are the operator before and after, without the parentheses
	// Text can hold. They are ILLEGAL when the change isn't one of an operator.
	Old, New token.Token
}

// Mutator represents a possible mutation of the source code.
type Mutator interface {
	// ID returns the mutant's stable ID: path:function:TYPE#n, with the path
	// relative to the module root and n counting that type in the function.
	ID() string

	// Function returns the declaration that holds the mutant: Type.Method for
	// a method, else the declared name.
	Function() string

	// Type returns the Type of the Mutator.
	Type() Type

	// SetType sets the Type of the Mutator.
	SetType(mt Type)

	// Status returns the Status of the Mutator.
	Status() Status

	// SetStatus sets the Status of the Mutator.
	SetStatus(s Status)

	// Position returns the token.Position for the Mutator.
	// token.Position consumes more space than token.Pos, and in the future
	// we can consider a refactoring to remove its use and only use Mutator.Pos.
	Position() token.Position

	// EndPosition returns the token.Position where the mutated token, or the
	// mutated part of a statement, ends.
	EndPosition() token.Position

	// Pos returns the token.Pos of the Mutator.
	Pos() token.Pos

	// Edits returns the source edits that make the mutant of a statement in the
	// schema, which keeps the original statement beside it. They are in source
	// order, and nil for the mutant that swaps the token at Position.
	Edits() []Edit

	// Pkg returns the package where the Mutator is fount.
	Pkg() string

	// SetWorkdir sets the directory that holds the source code the Mutator
	// mutates.
	SetWorkdir(p string)

	// Workdir returns the directory that holds the source code the Mutator
	// mutates.
	Workdir() string

	// Apply writes the mutated source into dir, leaving the source code
	// untouched, and returns the go command overlay file that lays it over
	// the original.
	Apply(dir string) (string, error)

	// OrigSnippet returns the original code snippet around the mutation point.
	OrigSnippet() []byte

	// MutatedSnippet returns the mutated code snippet around the mutation point.
	MutatedSnippet() []byte

	// Change returns what the Mutator changes in its source file.
	Change() Change

	// TestsRun returns the tests that were run against the Mutator, empty when
	// the whole test suite of its package ran.
	TestsRun() []string

	// SetTestsRun records the tests that were run against the Mutator.
	SetTestsRun(tests []string)

	// KilledBy returns the tests that failed against a KILLED Mutator, as
	// "<import path>.<test name>", empty when no run named one.
	KilledBy() []string

	// SetKilledBy records the tests that failed against the Mutator.
	SetKilledBy(tests []string)

	// Retried reports whether the Mutator's status comes from a second run,
	// after its first run TIMED OUT.
	Retried() bool

	// SetRetried records whether the Mutator's status comes from a second run.
	SetRetried(retried bool)

	// CoverageReason says why the coverage profile can't show a NOT COVERED
	// Mutator as run, and whether a test or a code change fixes it; empty
	// when a test that runs its line would do.
	CoverageReason() string

	// Outcome returns what testing the Mutator found besides its status.
	Outcome() Outcome

	// SetOutcome records what testing the Mutator found besides its status.
	SetOutcome(o Outcome)
}
