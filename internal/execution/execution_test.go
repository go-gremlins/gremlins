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

package execution_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/execution"
)

func TestExitErr(t *testing.T) {
	testCases := []struct {
		name         string
		wantExitMsg  string
		errorType    execution.ErrorType
		wantExitCode int
	}{
		{
			name:         "efficacy-threshold",
			errorType:    execution.EfficacyThreshold,
			wantExitMsg:  "below efficacy-threshold",
			wantExitCode: 10,
		},
		{
			name:         "coverage-threshold",
			errorType:    execution.MutantCoverageThreshold,
			wantExitMsg:  "below mutant coverage-threshold",
			wantExitCode: 11,
		},
		{
			name:         "fail-on-status",
			errorType:    execution.FailOnStatus,
			wantExitMsg:  "mutants in a --fail-on status",
			wantExitCode: 12,
		},
		{
			name:         "mutant-lived",
			errorType:    execution.MutantLived,
			wantExitMsg:  "a mutant lived",
			wantExitCode: 13,
		},
		{
			name:         "mutant-not-covered",
			errorType:    execution.MutantNotCovered,
			wantExitMsg:  "a mutant is not covered",
			wantExitCode: 14,
		},
		{
			name:         "mutant-timed-out",
			errorType:    execution.MutantTimedOut,
			wantExitMsg:  "a mutant timed out",
			wantExitCode: 15,
		},
		{
			name:         "mutant-not-viable",
			errorType:    execution.MutantNotViable,
			wantExitMsg:  "a mutant is not viable",
			wantExitCode: 16,
		},
		{
			name:         "mutant-errored",
			errorType:    execution.MutantErrored,
			wantExitMsg:  "a mutant errored",
			wantExitCode: 17,
		},
		{
			name:         "no-verdict",
			errorType:    execution.NoVerdict,
			wantExitMsg:  "no mutant reached a verdict",
			wantExitCode: 19,
		},
		{
			name:         "diff-matched-no-file",
			errorType:    execution.DiffMatchedNoFile,
			wantExitMsg:  "the diff matched no file",
			wantExitCode: 20,
		},
		{
			name:         "mutant-flaky",
			errorType:    execution.MutantFlaky,
			wantExitMsg:  "a mutant's kill did not repeat",
			wantExitCode: 21,
		},
		{
			name:         "mutant-equivalent",
			errorType:    execution.MutantEquivalent,
			wantExitMsg:  "a mutant is equivalent to the original",
			wantExitCode: 22,
		},
		{
			name:         "mutant-skipped",
			errorType:    execution.MutantSkipped,
			wantExitMsg:  "a mutant was skipped",
			wantExitCode: 18,
		},
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			err := execution.NewExitErr(tc.errorType)

			exitCode := err.ExitCode()
			exitMessage := err.Error()

			if exitCode != tc.wantExitCode {
				t.Errorf("want %d, got %d", tc.wantExitCode, exitCode)
			}
			if exitMessage != tc.wantExitMsg {
				t.Errorf("want %q, got %q", tc.wantExitMsg, exitMessage)
			}
		})
	}
}

func TestExplainListsEveryCodeInOrder(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(execution.Explain(), "\n"), "\n")

	if len(lines) != 13 {
		t.Fatalf("got %d lines, want 13:\n%s", len(lines), execution.Explain())
	}
	if want := "   10  test efficacy is below --threshold-efficacy, or a package's is below its threshold"; lines[0] != want {
		t.Errorf("first line: got %q, want %q", lines[0], want)
	}
	if !strings.HasPrefix(lines[len(lines)-1], "   22  ") {
		t.Errorf("last line: got %q, want code 22", lines[len(lines)-1])
	}
	previous := 0
	for _, l := range lines {
		code, err := strconv.Atoi(strings.TrimSpace(l[:5]))
		if err != nil {
			t.Fatalf("line %q has no code: %v", l, err)
		}
		if code <= previous {
			t.Errorf("code %d comes after %d, want ascending", code, previous)
		}
		previous = code
	}
}
