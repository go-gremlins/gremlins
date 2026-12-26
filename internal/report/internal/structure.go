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

// Package internal provides data structures for the Gremlins JSON output format.
package internal

// SchemaVersion is the version of the JSON report. It goes up when a field is
// removed, renamed or changes meaning, or when an existing value of a field
// such as type or status is removed or renamed. Added fields and values keep
// it. From 1.0 on it goes up only in a major release. The rule for readers is
// in docs/docs/stability.md.
const SchemaVersion = 1

// OutputResult is the data structure for the Gremlins file output format.
type OutputResult struct {
	SchemaVersion      int          `json:"schema_version"`
	GoModule           string       `json:"go_module"`
	Files              []OutputFile `json:"files"`
	TestEfficacy       float64      `json:"test_efficacy"`
	MutationsCoverage  float64      `json:"mutations_coverage"`
	MutantsTotal       int          `json:"mutants_total"`
	MutantsKilled      int          `json:"mutants_killed"`
	MutantsLived       int          `json:"mutants_lived"`
	MutantsNotViable   int          `json:"mutants_not_viable"`
	MutantsNotCovered  int          `json:"mutants_not_covered"`
	MutantsTimedOut    int          `json:"mutants_timed_out"`
	MutantsRunTimedOut int          `json:"mutants_run_timed_out"`
	MutantsErrored     int          `json:"mutants_errored"`
	MutantsFlaky       int          `json:"mutants_flaky"`
	MutantsEquivalent  int          `json:"mutants_equivalent"`
	MutantsSkipped     int          `json:"mutants_skipped"`
	MutantsRunnable    int          `json:"mutants_runnable"`
	ElapsedTime        float64      `json:"elapsed_time"`
	MutatorStatistics  MutatorType  `json:"mutator_statistics"`
	BaselineVerified   bool         `json:"baseline_verified"`

	Baseline Baseline `json:"baseline"`
	// Verdict is left out of the report of a shard, which is not judged, unless
	// the shard itself failed.
	Verdict *Verdict `json:"verdict,omitempty"`
	// Diff is set under --diff, TestMap under --test-selection.
	Diff    *Diff          `json:"diff,omitempty"`
	TestMap *TestMap       `json:"test_map,omitempty"`
	Config  map[string]any `json:"config"`
	// Environment is what the run tested with.
	Environment *Environment `json:"environment,omitempty"`
	// Timeout is how long, in seconds, each mutant's tests were allowed.
	Timeout float64 `json:"timeout,omitempty"`
	// PackageTimeouts is how long, in seconds, the tests of each package timed
	// by the coverage run were allowed, keyed by import path.
	PackageTimeouts map[string]float64 `json:"package_timeouts,omitempty"`
	// Shard is set under --shard.
	Shard *Shard `json:"shard,omitempty"`
}

// Shard is which share of a run's mutants a report holds.
type Shard struct {
	Index int `json:"index"`
	Count int `json:"count"`
	// Digest is the same in every shard of a run: it covers the module's code
	// and the mutants of all of them.
	Digest string `json:"digest,omitempty"`
	// SARIF is the SARIF result of each LIVED mutant, by the mutant's ID, for a
	// merge to write without the code. It is there also when it is empty: a
	// report without it comes from a Gremlins that could not write it.
	SARIF map[string]any `json:"sarif"`
}

// Environment is the platform and the versions a run tested with.
type Environment struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Go       string `json:"go"`
	Gremlins string `json:"gremlins"`
	// GoFlags and CgoEnabled are GOFLAGS and CGO_ENABLED, which can change what
	// the tests do.
	GoFlags    string `json:"goflags"`
	CgoEnabled string `json:"cgo_enabled"`
}

// The Status values of a Baseline.
const (
	BaselinePassed      = "passed"
	BaselineFailed      = "failed"
	BaselineNotVerified = "not_verified"
)

// Baseline is whether the unmutated suite passed; Reason says why when it
// failed or when nothing showed it passing.
type Baseline struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// The Event values of the lines of a JSON Lines report.
const (
	EventMutant = "mutant"
	EventRun    = "run"
)

// MutantLine is the line of a JSON Lines report written when a mutant gets its
// final status: a Mutation, with the file that holds it.
type MutantLine struct {
	Event    string `json:"event"`
	Filename string `json:"file_name"`
	Mutation
}

// RunLine is the last line of a JSON Lines report: the OutputResult without
// its files, whose mutations have lines of their own.
type RunLine struct {
	Event string `json:"event"`
	// Files hides the field of OutputResult; it is never set.
	Files []OutputFile `json:"files,omitempty"`
	OutputResult
}

// Verdict is whether the run passes, the exit code it ends with and why.
type Verdict struct {
	Reasons      []string `json:"reasons,omitempty"`
	Pass         bool     `json:"pass"`
	ExitCode     int      `json:"exit_code,omitempty"`
	Tested       int      `json:"tested"`
	MatchedFiles int      `json:"matched_files"`
}

// Diff is what --diff compared against and the Go files it changed.
type Diff struct {
	Base  string     `json:"base"`
	Files []DiffFile `json:"files"`
}

// DiffFile is a changed Go file; Walked is false when the run never reached it.
type DiffFile struct {
	Filename string      `json:"file_name"`
	Changes  []LineRange `json:"changes"`
	Walked   bool        `json:"walked"`
}

// LineRange is a run of changed lines, both ends included.
type LineRange struct {
	StartLine int `json:"start_line"`
	EndLine   int `json:"end_line"`
}

// TestMap counts the tests --test-selection mapped, and how many of them
// came from the cache.
type TestMap struct {
	Tests  int `json:"tests"`
	Mapped int `json:"mapped"`
	Reused int `json:"reused"`
}

// OutputFile represents a single file in the OutputResult data structure.
type OutputFile struct {
	Filename  string     `json:"file_name"`
	Mutations []Mutation `json:"mutations"`
}

// Mutation represents a single mutation in the OutputResult data structure.
type Mutation struct {
	ID       string `json:"id,omitempty"`
	Package  string `json:"package,omitempty"`
	Function string `json:"function,omitempty"`
	Type     string `json:"type"`
	Status   string `json:"status"`
	// Original and Mutated are the lines the mutant rewrites, set once it ran.
	Original string   `json:"original,omitempty"`
	Mutated  string   `json:"mutated,omitempty"`
	TestsRun []string `json:"tests_run,omitempty"`
	KilledBy []string `json:"killed_by,omitempty"`
	// Reason says why a mutant has its status when the status alone does not:
	// why it reached no verdict or was not run, or that its KILLED or LIVED
	// came from the verdict cache.
	Reason       string `json:"reason,omitempty"`
	ReasonDetail string `json:"reason_detail,omitempty"`
	// Elapsed and TimeoutUsed are in seconds, set once its tests ran.
	Elapsed     float64 `json:"elapsed,omitempty"`
	TimeoutUsed float64 `json:"timeout_used,omitempty"`
	Line        int     `json:"line"`
	Column      int     `json:"column"`
	EndLine     int     `json:"end_line"`
	EndColumn   int     `json:"end_column"`
	// Retried marks a status that comes from a second run, after the first TIMED OUT.
	Retried bool `json:"retried,omitempty"`

	// CoverageReason says why the profile can't show a NOT COVERED mutant as run,
	// and whether a test or a code change fixes it.
	CoverageReason string `json:"coverage_reason,omitempty"`
}

// MutatorType contains the list of all supported mutator types.
type MutatorType struct {
	ArithmeticBase           int `json:"arithmetic_base,omitempty"`
	ConditionalsNegation     int `json:"conditionals_negation,omitempty"`
	ConditionalsBoundary     int `json:"conditionals_boundary,omitempty"`
	IncrementDecrement       int `json:"increment_decrement,omitempty"`
	InvertAssignments        int `json:"invert_assignments,omitempty"`
	InvertBitwise            int `json:"invert_bitwise,omitempty"`
	InvertBitwiseAssignments int `json:"invert_bitwise_assignments,omitempty"`
	InvertLogical            int `json:"invert_logical,omitempty"`
	InvertLoopControl        int `json:"invert_loop_control,omitempty"`
	InvertNegatives          int `json:"invert_negatives,omitempty"`
	RemoveSelfAssignments    int `json:"remove_self_assignments,omitempty"`
	FlipBooleans             int `json:"flip_booleans,omitempty"`
}
