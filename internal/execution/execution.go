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

// Package execution provides error types and status codes for command execution.
package execution

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ErrorType is the type of the error that can generate a specific exit status.
type ErrorType int

// String produces the human readable sentence for the ErrorType.
func (e ErrorType) String() string {
	switch e {
	case EfficacyThreshold:
		return "below efficacy-threshold"
	case MutantCoverageThreshold:
		return "below mutant coverage-threshold"
	case FailOnStatus:
		return "mutants in a --fail-on status"
	case MutantLived:
		return "a mutant lived"
	case MutantNotCovered:
		return "a mutant is not covered"
	case MutantTimedOut:
		return "a mutant timed out"
	case MutantNotViable:
		return "a mutant is not viable"
	case MutantErrored:
		return "a mutant errored"
	case MutantSkipped:
		return "a mutant was skipped"
	case NoVerdict:
		return "no mutant reached a verdict"
	case DiffMatchedNoFile:
		return "the diff matched no file"
	case MutantFlaky:
		return "a mutant's kill did not repeat"
	case MutantEquivalent:
		return "a mutant is equivalent to the original"
	}
	panic("this should not happen")
}

const (
	// EfficacyThreshold is the error type raised when efficacy is below threshold.
	EfficacyThreshold ErrorType = iota

	// MutantCoverageThreshold is the error type raised when mutant coverage is
	// below threshold.
	MutantCoverageThreshold

	// FailOnStatus is the error type raised when a mutant ends in a status
	// listed in --fail-on.
	FailOnStatus

	// MutantLived is raised when a mutant selected with --mutant LIVED.
	MutantLived
	// MutantNotCovered is raised when a mutant selected with --mutant is NOT COVERED.
	MutantNotCovered
	// MutantTimedOut is raised when a mutant selected with --mutant TIMED OUT.
	MutantTimedOut
	// MutantNotViable is raised when a mutant selected with --mutant is NOT VIABLE.
	MutantNotViable
	// MutantErrored is raised when a mutant selected with --mutant ERRORED.
	MutantErrored
	// MutantSkipped is raised when a mutant selected with --mutant is SKIPPED.
	MutantSkipped

	// NoVerdict is the error type raised when mutants were run but every one
	// ended TIMED OUT, RUN TIMED OUT, ERRORED, NOT VIABLE or FLAKY, so the tests
	// judged none of them.
	NoVerdict

	// DiffMatchedNoFile is the error type raised when --diff changed Go files
	// but none of them is a file the run walked.
	DiffMatchedNoFile

	// MutantFlaky is raised when a mutant selected with --mutant is FLAKY.
	MutantFlaky

	// MutantEquivalent is raised when a mutant selected with --mutant is
	// EQUIVALENT.
	MutantEquivalent
)

var errorMapping = map[ErrorType]int{
	EfficacyThreshold:       10,
	MutantCoverageThreshold: 11,
	FailOnStatus:            12,
	MutantLived:             13,
	MutantNotCovered:        14,
	MutantTimedOut:          15,
	MutantNotViable:         16,
	MutantErrored:           17,
	MutantSkipped:           18,
	NoVerdict:               19,
	DiffMatchedNoFile:       20,
	MutantFlaky:             21,
	MutantEquivalent:        22,
}

// meanings say what each exit code tells a script or an agent, for --help.
var meanings = map[ErrorType]string{
	EfficacyThreshold:       "test efficacy is below --threshold-efficacy, or a package's is below its threshold",
	MutantCoverageThreshold: "mutator coverage is below --threshold-mutant-coverage, or a package's is below its threshold",
	FailOnStatus:            "a mutant ended in a status listed in --fail-on",
	MutantLived:             "--mutant: a mutant LIVED",
	MutantNotCovered:        "--mutant: a mutant is NOT COVERED",
	MutantTimedOut:          "--mutant: a mutant TIMED OUT, or its RUN TIMED OUT",
	MutantNotViable:         "--mutant: a mutant is NOT VIABLE",
	MutantErrored:           "--mutant: a mutant ERRORED",
	MutantSkipped:           "--mutant: a mutant was SKIPPED",
	NoVerdict:               "mutants were run, but every one ended TIMED OUT, RUN TIMED OUT, ERRORED, NOT VIABLE or FLAKY",
	DiffMatchedNoFile:       "--diff changed Go files, but none of them is a file the run walked",
	MutantFlaky:             "--mutant: a mutant is FLAKY",
	MutantEquivalent:        "--mutant: a mutant is EQUIVALENT, so no test can kill it",
}

// Explain lists the exit codes of the error types with their meaning, one
// line each in ascending order of code, for the command's help.
func Explain() string {
	byCode := make(map[int]ErrorType, len(errorMapping))
	for et, code := range errorMapping {
		byCode[code] = et
	}
	var b strings.Builder
	for _, code := range slices.Sorted(maps.Keys(byCode)) {
		fmt.Fprintf(&b, "  %3d  %s\n", code, meanings[byCode[code]])
	}

	return b.String()
}

// ExitError is a special Error that is raised when special conditions require
// Gremlins to exit with a specific errorCode.
// If this error is returned and/or properly wrapped, it will reach the main
// function. In the main, the exitCode will be set as the exit code of the
// execution.
type ExitError struct {
	errorType ErrorType
	exitCode  int
}

// NewExitErr instantiates a new ExitError.
func NewExitErr(et ErrorType) *ExitError {
	exitCode := errorMapping[et]

	return &ExitError{exitCode: exitCode, errorType: et}
}

// Error is the implementation of the Error interface and returns
// the ErrorType human readable message.
func (e *ExitError) Error() string {
	return e.errorType.String()
}

// ExitCode returns the exit code associated with the specific ErrorType.
func (e *ExitError) ExitCode() int {
	return e.exitCode
}
