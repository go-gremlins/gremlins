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

package report_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/hectane/go-acl"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

var fakePosition = newPosition("aFolder/aFile.go", 3, 12)

func TestReport(t *testing.T) {
	const (
		testingLine  = "Mutation testing completed in 2 minutes 22 seconds\n"
		coverageLine = "Mutator coverage: 0.00% (0/0)\n"
	)

	nrTestCases := []struct {
		name    string
		mutants []mutator.Mutator
		want    string
	}{
		{
			name: "reports findings in normal run",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotViable, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
				stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				testingLine +
				"Killed: 1, Lived: 1, Not covered: 1\n" +
				"Timed out: 1, Run timed out: 0, Not viable: 1, Skipped: 1, Errored: 0\n" +
				"Test efficacy: 50.00% (1/2)\n" +
				"Mutator coverage: 66.67% (2/3)\n",
		},
		{
			name: "reports findings with no coverage",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				testingLine +
				"Killed: 0, Lived: 0, Not covered: 1\n" +
				"Timed out: 0, Run timed out: 0, Not viable: 0, Skipped: 0, Errored: 0\n" +
				"Test efficacy: 0.00% (0/0)\n" +
				"Mutator coverage: 0.00% (0/1)\n" +
				"No mutant was tested.\n",
		},
		{
			name: "reports findings with timeouts",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
				stubMutant{status: mutator.RunTimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				testingLine +
				"Killed: 0, Lived: 0, Not covered: 0\n" +
				"Timed out: 2, Run timed out: 1, Not viable: 0, Skipped: 0, Errored: 0\n" +
				"Test efficacy: 0.00% (0/0)\n" +
				coverageLine,
		},
		{
			name: "an errored mutant is counted apart and left out of both denominators",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Errored, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				testingLine +
				"Killed: 1, Lived: 1, Not covered: 0\n" +
				"Timed out: 0, Run timed out: 0, Not viable: 0, Skipped: 0, Errored: 1\n" +
				"Test efficacy: 50.00% (1/2)\n" +
				"Mutator coverage: 100.00% (2/2)\n",
		},
		{
			name: "a flaky mutant is counted apart and left out of both denominators",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Flaky, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
			},
			want: "\n" +
				testingLine +
				"Killed: 1, Lived: 1, Not covered: 0\n" +
				"Timed out: 0, Run timed out: 0, Not viable: 0, Skipped: 0, Errored: 0, Flaky: 1\n" +
				"Test efficacy: 50.00% (1/2)\n" +
				"Mutator coverage: 100.00% (2/2)\n",
		},
		{
			name: "an equivalent mutant is left out of efficacy and counts as covered",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Equivalent, mutantType: mutator.ArithmeticBase, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Flaky, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
			},
			want: "\n" +
				testingLine +
				"Killed: 1, Lived: 0, Not covered: 1\n" +
				"Timed out: 0, Run timed out: 0, Not viable: 0, Skipped: 0, Errored: 0, Flaky: 1, Equivalent: 1\n" +
				"Test efficacy: 100.00% (1/1)\n" +
				"Mutator coverage: 66.67% (2/3)\n",
		},
		{
			name:    "says nothing was tested if no result",
			mutants: []mutator.Mutator{},
			want: "\n" +
				"No mutants in scope: nothing was tested.\n",
		},
	}
	for _, tc := range nrTestCases {
		t.Run(tc.name, func(t *testing.T) {
			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			data := report.Results{
				Mutants: tc.mutants,
				Elapsed: (2 * time.Minute) + (22 * time.Second) + (123 * time.Millisecond),
			}

			_ = report.Do(data)

			got := out.String()

			if !cmp.Equal(got, tc.want) {
				t.Error(cmp.Diff(tc.want, got))
			}
		})
	}

	drTestCases := []struct {
		name    string
		mutants []mutator.Mutator
		want    string
	}{
		{
			name: "reports findings in dry-run",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.Runnable, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Runnable, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				"Dry run completed in 2 minutes 22 seconds\n" +
				"Runnable: 2, Not covered: 1\n" +
				"Mutator coverage: 66.67% (2/3)\n",
		},
		{
			name: "reports coverage zero in dry-run with timeout",
			mutants: []mutator.Mutator{
				stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			},
			want: "\n" +
				// Limit the time reporting to the first two units (millis are excluded)
				"Dry run completed in 2 minutes 22 seconds\n" +
				"Runnable: 0, Not covered: 0\n" +
				coverageLine,
		},
	}
	for _, tc := range drTestCases {
		t.Run(tc.name, func(t *testing.T) {
			viper.Set(configuration.UnleashDryRunKey, true)
			defer viper.Reset()

			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			data := report.Results{
				Mutants: tc.mutants,
				Elapsed: (2 * time.Minute) + (22 * time.Second) + (123 * time.Millisecond),
			}

			_ = report.Do(data)

			got := out.String()

			if !cmp.Equal(got, tc.want) {
				t.Error(cmp.Diff(tc.want, got))
			}
		})
	}
}

func newPosition(filename string, col, line int) token.Position {
	return token.Position{
		Filename: filename,
		Offset:   0,
		Line:     line,
		Column:   col,
	}
}

func TestAssessment(t *testing.T) {
	testCases := []struct {
		value       any
		name        string
		confKey     string
		expectError bool
	}{
		// Efficacy-threshold as float64
		{
			name:        "efficacy < efficacy-threshold float64",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       float64(51),
			expectError: true,
		},
		{
			name:        "efficacy == efficacy-threshold float64",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       float64(50),
			expectError: false,
		},
		{
			name:        "efficacy > efficacy-threshold float64",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       float64(49),
			expectError: false,
		},
		{
			name:        "efficacy-threshold == 0 float64",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       float64(0),
			expectError: false,
		},
		// Efficacy-threshold as int
		{
			name:        "efficacy < efficacy-threshold int",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       51,
			expectError: true,
		},
		{
			name:        "efficacy == efficacy-threshold int",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       50,
			expectError: false,
		},
		{
			name:        "efficacy > efficacy-threshold int",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       49,
			expectError: false,
		},
		{
			name:        "efficacy-threshold == 0 int",
			confKey:     configuration.UnleashThresholdEfficacyKey,
			value:       0,
			expectError: false,
		},
		// Mutator coverage-threshold as float64
		{
			name:        "coverage < coverage-threshold float64",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       float64(51),
			expectError: true,
		},
		{
			name:        "coverage == coverage-threshold float64",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       float64(50),
			expectError: false,
		},
		{
			name:        "coverage > coverage-threshold float64",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       float64(49),
			expectError: false,
		},
		{
			name:        "coverage-threshold == 0 float64",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       float64(0),
			expectError: false,
		},
		// Mutator coverage-threshold as int
		{
			name:        "coverage < coverage-threshold int",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       51,
			expectError: true,
		},
		{
			name:        "coverage == coverage-threshold int",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       50,
			expectError: false,
		},
		{
			name:        "coverage > coverage-threshold int",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       49,
			expectError: false,
		},
		{
			name:        "coverage-threshold == 0 int",
			confKey:     configuration.UnleashThresholdMCoverageKey,
			value:       0,
			expectError: false,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			log.Init(&bytes.Buffer{}, &bytes.Buffer{})
			defer log.Reset()

			viper.Set(tc.confKey, tc.value)
			defer viper.Reset()

			// Always 50%
			mutants := []mutator.Mutator{
				stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			}
			data := report.Results{
				Mutants: mutants,
				Elapsed: 1 * time.Minute,
			}

			err := report.Do(data)

			if tc.expectError && err == nil {
				t.Fatal("expected an error")
			}
			if !tc.expectError {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}

				return
			}
			var exitErr *execution.ExitError
			if errors.As(err, &exitErr) {
				if exitErr.ExitCode() == 0 {
					t.Errorf("expected exit code to be different from 0, got %d", exitErr.ExitCode())
				}
			} else {
				t.Errorf("expected err to be ExitError")
			}
		})
	}
}

func TestAssessmentErroredMutants(t *testing.T) {
	// An errored mutant is left out of both scores and does not fail the run by
	// itself: the thresholds decide.
	testCases := []struct {
		name      string
		threshold float64
		wantCode  int
	}{
		{name: "passes when the thresholds are met", threshold: 40},
		{name: "fails on the thresholds when they are not met", threshold: 100, wantCode: 10},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			log.Init(&bytes.Buffer{}, &bytes.Buffer{})
			defer log.Reset()

			viper.Set(configuration.UnleashThresholdEfficacyKey, tc.threshold)
			viper.Set(configuration.UnleashThresholdMCoverageKey, float64(40))
			defer viper.Reset()

			data := report.Results{
				Mutants: []mutator.Mutator{
					stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
					stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
					stubMutant{status: mutator.Errored, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
				},
				Elapsed: 1 * time.Minute,
			}

			err := report.Do(data)

			if tc.wantCode == 0 {
				if err != nil {
					t.Errorf("expected no error, got %v", err)
				}

				return
			}
			var exitErr *execution.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("expected an ExitError, got %v", err)
			}
			if exitErr.ExitCode() != tc.wantCode {
				t.Errorf("want exit code %d, got %d", tc.wantCode, exitErr.ExitCode())
			}
		})
	}
}

func TestAssessmentFailOn(t *testing.T) {
	testCases := []struct {
		name      string
		failOn    string
		status    mutator.Status
		threshold float64
		wantCode  int
	}{
		{name: "an errored mutant passes without --fail-on", status: mutator.Errored},
		{name: "an errored mutant fails with --fail-on errored", failOn: "errored", status: mutator.Errored, wantCode: 12},
		{name: "a timed-out mutant fails with --fail-on timed-out", failOn: "timed-out", status: mutator.TimedOut, wantCode: 12},
		{name: "a timed-out mutant passes with --fail-on errored", failOn: "errored", status: mutator.TimedOut},
		{name: "a run-timed-out mutant fails with --fail-on timed-out", failOn: "timed-out", status: mutator.RunTimedOut, wantCode: 12},
		{name: "both values are accepted together", failOn: "errored, timed-out", status: mutator.TimedOut, wantCode: 12},
		{name: "a threshold failure comes first", failOn: "errored", status: mutator.Errored, threshold: 100, wantCode: 10},
		{name: "a flaky mutant passes without --fail-on", status: mutator.Flaky},
		{name: "a flaky mutant fails with --fail-on flaky", failOn: "flaky", status: mutator.Flaky, wantCode: 12},
		{name: "a flaky mutant passes with --fail-on errored", failOn: "errored", status: mutator.Flaky},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			log.Init(&bytes.Buffer{}, &bytes.Buffer{})
			defer log.Reset()

			viper.Set(configuration.UnleashFailOnKey, tc.failOn)
			viper.Set(configuration.UnleashThresholdEfficacyKey, tc.threshold)
			defer viper.Reset()

			data := report.Results{
				Mutants: []mutator.Mutator{
					stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
					stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsNegation, position: fakePosition},
					stubMutant{status: tc.status, mutantType: mutator.ConditionalsBoundary, position: fakePosition},
				},
				Elapsed: 1 * time.Minute,
			}

			err := report.Do(data)

			if tc.wantCode == 0 {
				if err != nil {
					t.Errorf("expected no error, got %v", err)
				}

				return
			}
			var exitErr *execution.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("expected an ExitError, got %v", err)
			}
			if exitErr.ExitCode() != tc.wantCode {
				t.Errorf("want exit code %d, got %d", tc.wantCode, exitErr.ExitCode())
			}
		})
	}
}

func TestAssessmentNoVerdict(t *testing.T) {
	// A run whose mutants all time out, error or do not build judged nothing,
	// so it must not pass, whatever --fail-on says.
	testCases := []struct {
		name      string
		statuses  []mutator.Status
		threshold float64
		wantCode  int
	}{
		{name: "every mutant timed out", statuses: []mutator.Status{mutator.TimedOut, mutator.TimedOut}, wantCode: 19},
		{name: "every mutant's run timed out", statuses: []mutator.Status{mutator.RunTimedOut}, wantCode: 19},
		{name: "every mutant timed out or errored", statuses: []mutator.Status{mutator.TimedOut, mutator.Errored, mutator.Skipped, mutator.NotCovered}, wantCode: 19},
		{name: "every mutant not viable", statuses: []mutator.Status{mutator.NotViable, mutator.NotViable}, wantCode: 19},
		{name: "not viable mixed with no verdict", statuses: []mutator.Status{mutator.NotViable, mutator.TimedOut, mutator.NotCovered}, wantCode: 19},
		{name: "one killed mutant among not viable is a verdict", statuses: []mutator.Status{mutator.Killed, mutator.NotViable}},
		{name: "no verdict comes before a threshold", statuses: []mutator.Status{mutator.Errored}, threshold: 50, wantCode: 19},
		{name: "every mutant flaky", statuses: []mutator.Status{mutator.Flaky, mutator.TimedOut}, wantCode: 19},
		{name: "one killed mutant is a verdict", statuses: []mutator.Status{mutator.Killed, mutator.TimedOut}},
		{name: "one equivalent mutant is a verdict", statuses: []mutator.Status{mutator.Equivalent, mutator.TimedOut}, threshold: 50},
		{name: "one lived mutant is a verdict", statuses: []mutator.Status{mutator.Lived, mutator.Errored}},
		{name: "nothing tested is not a missing verdict", statuses: []mutator.Status{mutator.Skipped, mutator.NotCovered}},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			log.Init(&bytes.Buffer{}, &bytes.Buffer{})
			defer log.Reset()

			viper.Set(configuration.UnleashThresholdEfficacyKey, tc.threshold)
			defer viper.Reset()

			data := report.Results{Elapsed: 1 * time.Minute}
			for _, st := range tc.statuses {
				data.Mutants = append(data.Mutants, stubMutant{status: st, mutantType: mutator.ConditionalsNegation, position: fakePosition})
			}

			assertExitCode(t, report.Do(data), tc.wantCode)
		})
	}
}

func TestAssessmentNothingTested(t *testing.T) {
	// A --diff run that touches no mutant skips every one: with no score,
	// the thresholds must not fail it.
	testCases := []struct {
		name     string
		statuses []mutator.Status
		wantCode int
	}{
		{name: "every mutant skipped", statuses: []mutator.Status{mutator.Skipped, mutator.Skipped}},
		{name: "not covered mutants fail the coverage threshold", statuses: []mutator.Status{mutator.Skipped, mutator.NotCovered}, wantCode: 11},
		{name: "a tested mutant is scored", statuses: []mutator.Status{mutator.Skipped, mutator.Lived}, wantCode: 10},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			log.Init(&bytes.Buffer{}, &bytes.Buffer{})
			defer log.Reset()

			viper.Set(configuration.UnleashThresholdEfficacyKey, 90)
			viper.Set(configuration.UnleashThresholdMCoverageKey, 90)
			defer viper.Reset()

			data := report.Results{Elapsed: 1 * time.Minute}
			for _, st := range tc.statuses {
				data.Mutants = append(data.Mutants, stubMutant{status: st, mutantType: mutator.ConditionalsNegation, position: fakePosition})
			}

			assertExitCode(t, report.Do(data), tc.wantCode)
		})
	}
}

func TestAssessmentDiffMatchedNoFile(t *testing.T) {
	out := &bytes.Buffer{}
	eOut := &bytes.Buffer{}
	log.Init(out, eOut)
	defer log.Reset()

	data := report.Results{
		Mutants: []mutator.Mutator{
			stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsNegation, position: fakePosition},
		},
		DiffUnmatched: []string{"pkg/a.go", "pkg/b.go"},
		Elapsed:       1 * time.Minute,
	}

	assertExitCode(t, report.Do(data), 20)
	for _, name := range data.DiffUnmatched {
		if !strings.Contains(eOut.String(), name) {
			t.Errorf("want %s named in the error output, got %q", name, eOut.String())
		}
	}
}

func TestReportSaysWhenNothingWasTested(t *testing.T) {
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	data := report.Results{
		Mutants: []mutator.Mutator{
			stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsNegation, position: fakePosition},
			stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition},
		},
		Elapsed: 1 * time.Minute,
	}

	if err := report.Do(data); err != nil {
		t.Errorf("expected no error, got %v", err)
	}
	if want := "No mutant was tested.\n"; !strings.HasSuffix(out.String(), want) {
		t.Errorf("want the report to end with %q, got %q", want, out.String())
	}
}

// TestReportCountsEveryTestedMutant checks that each tested status counts on its own: one killed
// mutant beside one of each other tested status is not "nothing tested".
func TestReportCountsEveryTestedMutant(t *testing.T) {
	for _, st := range []mutator.Status{mutator.Lived, mutator.TimedOut, mutator.RunTimedOut, mutator.Errored, mutator.NotViable, mutator.Flaky, mutator.Equivalent} {
		t.Run(st.String(), func(t *testing.T) {
			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			data := report.Results{
				Mutants: []mutator.Mutator{
					stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
					stubMutant{status: st, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				},
				Elapsed: 1 * time.Minute,
			}

			_ = report.Do(data)

			if strings.Contains(out.String(), "No mutant was tested.") {
				t.Errorf("want no \"No mutant was tested.\", got %q", out.String())
			}
		})
	}
}

func assertExitCode(t *testing.T, err error, want int) {
	t.Helper()
	if want == 0 {
		if err != nil {
			t.Errorf("expected no error, got %v", err)
		}

		return
	}
	var exitErr *execution.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected an ExitError with code %d, got %v", want, err)
	}
	if exitErr.ExitCode() != want {
		t.Errorf("want exit code %d, got %d", want, exitErr.ExitCode())
	}
}

func TestFailOnStatuses(t *testing.T) {
	t.Run("rejects an unknown value", func(t *testing.T) {
		viper.Set(configuration.UnleashFailOnKey, "lived")
		defer viper.Reset()

		if _, err := report.FailOnStatuses(); err == nil || !strings.Contains(err.Error(), "fail-on") {
			t.Errorf("expected a fail-on error, got %v", err)
		}
	})
	t.Run("an unknown value fails the assessment", func(t *testing.T) {
		log.Init(&bytes.Buffer{}, &bytes.Buffer{})
		defer log.Reset()
		viper.Set(configuration.UnleashFailOnKey, "lived")
		defer viper.Reset()

		data := report.Results{
			Mutants: []mutator.Mutator{stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition}},
			Elapsed: 1 * time.Minute,
		}
		if err := report.Do(data); err == nil || !strings.Contains(err.Error(), "fail-on") {
			t.Errorf("expected a fail-on error, got %v", err)
		}
	})
	t.Run("empty entries are skipped", func(t *testing.T) {
		viper.Set(configuration.UnleashFailOnKey, " , timed-out,,errored")
		defer viper.Reset()

		got, err := report.FailOnStatuses()
		want := []mutator.Status{mutator.TimedOut, mutator.Errored}
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("got %v, %v; want %v and no error", got, err, want)
		}
	})
	t.Run("an empty value is no statuses", func(t *testing.T) {
		got, err := report.FailOnStatuses()
		if err != nil || len(got) != 0 {
			t.Errorf("got %v, %v; want no statuses and no error", got, err)
		}
	})
}

func TestMutantNoDiff(t *testing.T) {
	t.Run("does not print diff even when snippets are non-empty", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, &bytes.Buffer{})
		defer log.Reset()

		m := stubMutant{
			status:         mutator.Lived,
			mutantType:     mutator.ConditionalsBoundary,
			position:       fakePosition,
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x >= y\n"),
		}
		report.Mutant(m)

		want := "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"
		got := out.String()
		if !cmp.Equal(got, want) {
			t.Error(cmp.Diff(want, got))
		}
	})
}

func TestMutantDiff(t *testing.T) {
	testCases := map[string]struct {
		originSnippet  []byte
		mutatedSnippet []byte
		assertFunc     func(t *testing.T, out, errOut *bytes.Buffer)
	}{
		"should_print_nothing_when_both_snippets_are_empty": {
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for empty snippets, got: %q", out.String())
				}
			},
		},
		"should_print_nothing_when_only_origin_snippet_is_empty": {
			mutatedSnippet: []byte("x >= y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for empty origin snippet, got: %q", out.String())
				}
			},
		},
		"should_print_nothing_when_only_mutated_snippet_is_empty": {
			originSnippet: []byte("x > y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for empty mutated snippet, got: %q", out.String())
				}
			},
		},
		"should_print_nothing_when_snippets_are_identical": {
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x > y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for identical snippets, got: %q", out.String())
				}
			},
		},
		"should_print_diff_when_snippets_differ": {
			originSnippet:  []byte("if x > y {\n  x = 10"),
			mutatedSnippet: []byte("if x >= y {\n  x = 10"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				want := "         -if x > y {\n         +if x >= y {\n            x = 10\n"
				got := out.String()
				if !cmp.Equal(got, want) {
					t.Error(cmp.Diff(want, got))
				}
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			errOut := &bytes.Buffer{}

			log.Init(out, errOut)
			defer log.Reset()

			m := stubMutant{
				status:         mutator.Lived,
				mutantType:     mutator.ConditionalsBoundary,
				position:       fakePosition,
				originSnippet:  tc.originSnippet,
				mutatedSnippet: tc.mutatedSnippet,
			}
			report.MutantDiff(m)

			tc.assertFunc(t, out, errOut)
		})
	}
}

func TestMutantLog(t *testing.T) {
	out := &bytes.Buffer{}
	defer out.Reset()
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	m := stubMutant{status: mutator.Lived, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.Runnable, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.NotViable, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)
	m = stubMutant{status: mutator.RunTimedOut, mutantType: mutator.ConditionalsBoundary, position: fakePosition}
	report.Mutant(m)

	got := out.String()

	want := "" +
		"         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"        KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"   NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"      RUNNABLE CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"    NOT VIABLE CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"     TIMED OUT CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		"       SKIPPED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
		" RUN TIMED OUT CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n"

	if !cmp.Equal(got, want) {
		t.Error(cmp.Diff(got, want))
	}
}

func TestMutantLogShowsTheID(t *testing.T) {
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()

	report.Mutant(stubMutant{
		id:         "aFolder/aFile.go:f:CONDITIONALS_BOUNDARY#1",
		status:     mutator.Lived,
		mutantType: mutator.ConditionalsBoundary,
		position:   fakePosition,
	})

	want := "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3 [aFolder/aFile.go:f:CONDITIONALS_BOUNDARY#1]\n"
	if got := out.String(); got != want {
		t.Error(cmp.Diff(want, got))
	}
}

func TestReportToFile(t *testing.T) {
	outFile := "findings.json"
	mutants := []mutator.Mutator{
		stubMutant{
			id: "file1.go:f:CONDITIONALS_NEGATION#1", pkg: "example.com/go/module", function: "f",
			status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: newPosition("file1.go", 3, 10),
			originSnippet: []byte("func f(a, b int) {\n\tif a == b {\n\t\treturn\n"), mutatedSnippet: []byte("func f(a, b int) {\n\tif a != b {\n\t\treturn\n"),
			testsRun: []string{"example.com/go/module.TestF"}, killedBy: []string{"example.com/go/module.TestF"}, retried: true,
		},
		stubMutant{status: mutator.Lived, mutantType: mutator.ArithmeticBase, position: newPosition("file1.go", 8, 20)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.IncrementDecrement, position: newPosition("file1.go", 7, 40), coverageReason: "outside a function body"},
		stubMutant{status: mutator.NotViable, mutantType: mutator.InvertAssignments, position: newPosition("file1.go", 8, 10)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.InvertLoopControl, position: newPosition("file2.go", 3, 20)},
		stubMutant{status: mutator.Killed, mutantType: mutator.IncrementDecrement, position: newPosition("file2.go", 17, 44)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsBoundary, position: newPosition("file2.go", 3, 500)},
		stubMutant{status: mutator.Lived, mutantType: mutator.InvertBitwise, position: newPosition("file2.go", 3, 100)},
		stubMutant{status: mutator.Killed, mutantType: mutator.InvertBitwiseAssignments, position: newPosition("file2.go", 4, 10)},
		stubMutant{status: mutator.Lived, mutantType: mutator.InvertLogical, position: newPosition("file2.go", 4, 11)},
		stubMutant{status: mutator.NotViable, mutantType: mutator.InvertNegatives, position: newPosition("file3.go", 4, 200)},
		stubMutant{status: mutator.Killed, mutantType: mutator.RemoveSelfAssignments, position: newPosition("file3.go", 4, 100)},
		stubMutant{status: mutator.NotCovered, mutantType: mutator.RemoveDefer, position: newPosition("file3.go", 4, 300)},
	}
	data := report.Results{
		Module:  "example.com/go/module",
		Mutants: mutants,
		Elapsed: (2 * time.Minute) + (22 * time.Second) + (123 * time.Millisecond),
	}
	f, _ := os.ReadFile("testdata/normal_output.json")
	want := internal.OutputResult{}
	_ = json.Unmarshal(f, &want)

	t.Run("it writes on file when output is set", func(t *testing.T) {
		outDir := t.TempDir()
		output := filepath.Join(outDir, outFile)
		viper.Set(configuration.UnleashOutputKey, output)
		defer viper.Reset()

		if err := report.Do(data); err != nil {
			t.Fatal("error not expected")
		}

		//nolint:gosec // test code reading test output file
		file, err := os.ReadFile(output)
		if err != nil {
			t.Fatal("file not found")
		}

		var got internal.OutputResult
		err = json.Unmarshal(file, &got)
		if err != nil {
			t.Fatal("impossible to unmarshal results")
		}

		// The config holds this process's settings; TestReportCarriesTheEffectiveConfig checks it.
		noConfig := cmpopts.IgnoreFields(internal.OutputResult{}, "Config")
		if !cmp.Equal(got, want, cmpopts.SortSlices(sortOutputFile), cmpopts.SortSlices(sortMutation), noConfig) {
			t.Error(cmp.Diff(got, want, noConfig))
		}
	})

	t.Run("it doesn't write on file when output isn't set", func(t *testing.T) {
		outDir := t.TempDir()
		output := filepath.Join(outDir, outFile)

		if err := report.Do(data); err != nil {
			t.Fatal("error not expected")
		}

		//nolint:gosec // test code reading test output
		_, err := os.ReadFile(output)
		if err == nil {
			t.Errorf("expected file not found")
		}
	})

	// A CI step after the run reads the file, so a run that cannot write it must fail.
	t.Run("it reports an error when the file is not writeable", func(t *testing.T) {
		outDir, cl := notWriteableDir(t)
		defer cl()
		output := filepath.Join(outDir, outFile)
		viper.Set(configuration.UnleashOutputKey, output)
		defer viper.Reset()

		if err := report.Do(data); err == nil {
			t.Fatal("expected an error")
		}

		//nolint:gosec // test code reading test output
		_, err := os.ReadFile(output)
		if err == nil {
			t.Errorf("expected file not found")
		}
	})
}

// An agent pipes the report, so "-" writes it to standard output and nowhere else.
func TestReportToStdout(t *testing.T) {
	defer viper.Reset()
	t.Chdir(t.TempDir())
	viper.Set(configuration.UnleashOutputKey, report.Stdout)
	viper.Set(configuration.UnleashCIOutputKey, "github_output")
	out := &bytes.Buffer{}
	defer report.SetStdout(out)()

	if _, err := doLogged(t, ciOutputResults()); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	var got internal.OutputResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("want the JSON report on stdout, got %q: %v", out.String(), err)
	}
	if got.SchemaVersion != internal.SchemaVersion {
		t.Errorf("want schema_version %d, got %d", internal.SchemaVersion, got.SchemaVersion)
	}
	if _, err := os.Stat("-"); err == nil {
		t.Error("want no file named -")
	}
	ci, err := os.ReadFile("github_output")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ci), "report=") {
		t.Errorf("want no report key when the report went to stdout, got %q", ci)
	}
}

func TestReportWritesEveryOutput(t *testing.T) {
	defer viper.Reset()
	t.Chdir(t.TempDir())
	viper.Set(configuration.UnleashOutputKey, []string{"r.json", "m.sarif", "elements=e.json", "p.html"})

	if _, err := doLogged(t, ciOutputResults()); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"r.json":  `"schema_version":`,
		"m.sarif": `"version":"2.1.0"`,
		"e.json":  `"schemaVersion":`,
		"p.html":  "<!DOCTYPE html>",
	} {
		data, err := os.ReadFile(name) //nolint:gosec // the test's own output
		if err != nil || !strings.Contains(string(data), want) {
			t.Errorf("%s: want %s in it, got %v and %.200q", name, want, err, data)
		}
	}
}

// The mutants have run, so what can be kept of them is.
func TestReportWritesTheOthersWhenOneFails(t *testing.T) {
	defer viper.Reset()
	t.Chdir(t.TempDir())
	viper.Set(configuration.UnleashOutputKey, []string{filepath.Join("missing", "m.sarif"), "r.json"})

	_, err := doLogged(t, ciOutputResults())

	if err == nil || !strings.Contains(err.Error(), "impossible to write the --output file") {
		t.Errorf("want the write error, got %v", err)
	}
	if _, err := os.Stat("r.json"); err != nil {
		t.Errorf("want the other report written, got %v", err)
	}
}

func TestOnlyGremlinsFormatsReportARunThatTestedNothing(t *testing.T) {
	for name, run := range map[string]func() error{
		"red tests":              func() error { return report.BaselineFailed(report.Results{}, errors.New("exit status 1")) },
		"a diff with no matches": func() error { return report.Do(report.Results{DiffUnmatched: []string{"a.go"}}) },
	} {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			t.Chdir(t.TempDir())
			viper.Set(configuration.UnleashOutputKey, []string{"m.sarif", "r.json"})

			if err := run(); err == nil {
				t.Error("want the run to fail")
			}

			if _, err := os.Stat("r.json"); err != nil {
				t.Errorf("want the JSON report, got %v", err)
			}
			if _, err := os.Stat("m.sarif"); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("want no SARIF report, got %v", err)
			}
		})
	}
}

func TestCIOutputNamesTheReportToRead(t *testing.T) {
	for _, tt := range []struct {
		name, want string
		outputs    []string
	}{
		{name: "JSON over another format", outputs: []string{"m.sarif", "r.json"}, want: "r.json"},
		{name: "the first of JSON and JSON Lines", outputs: []string{"m.sarif", "r.jsonl", "r.json"}, want: "r.jsonl"},
		{name: "the first file without either", outputs: []string{"m.sarif", "p.html"}, want: "m.sarif"},
		{name: "a file over stdout", outputs: []string{"-", "m.sarif"}, want: "m.sarif"},
		{name: "only stdout", outputs: []string{"-"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			defer viper.Reset()
			defer report.SetStdout(io.Discard)()
			abs := workingDir(t)
			viper.Set(configuration.UnleashOutputKey, tt.outputs)
			viper.Set(configuration.UnleashCIOutputKey, "ci")

			if _, err := doLogged(t, ciOutputResults()); err != nil {
				t.Fatal(err)
			}

			data, err := os.ReadFile("ci")
			if err != nil {
				t.Fatal(err)
			}
			_, got, _ := strings.Cut(string(data), "report=")
			want := ""
			if tt.want != "" {
				want = abs(tt.want) + "\n"
			}
			if got != want {
				t.Errorf("want report=%q, got %q", want, got)
			}
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pipe") }

// A reader that went away must fail the run, as an unwritable file does.
func TestReportToStdoutFailsWhenItCannotWrite(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashOutputKey, report.Stdout)
	defer report.SetStdout(failingWriter{})()

	if _, err := doLogged(t, ciOutputResults()); err == nil || !strings.Contains(err.Error(), "closed pipe") {
		t.Errorf("want the write error, got %v", err)
	}
}

func notWriteableDir(t *testing.T) (string, func()) {
	t.Helper()
	tmp := t.TempDir()
	outPath, _ := os.MkdirTemp(tmp, "test-")
	_ = os.Chmod(outPath, 0o000)
	clean := os.Chmod
	if runtime.GOOS == "windows" {
		_ = acl.Chmod(outPath, 0o000)
		clean = acl.Chmod
	}

	return outPath, func() {
		_ = clean(outPath, 0o700)
	}
}

func sortOutputFile(x, y internal.OutputFile) bool {
	return x.Filename < y.Filename
}

func sortMutation(x, y internal.Mutation) bool {
	if x.Line == y.Line {
		return x.Column < y.Column
	}

	return x.Line < y.Line
}

type stubMutant struct {
	id             string
	pkg            string
	function       string
	position       token.Position
	endPosition    token.Position
	status         mutator.Status
	mutantType     mutator.Type
	originSnippet  []byte
	mutatedSnippet []byte
	change         mutator.Change
	testsRun       []string
	killedBy       []string
	retried        bool
	coverageReason string
	outcome        mutator.Outcome
}

func (s stubMutant) ID() string {
	return s.id
}

func (s stubMutant) Function() string {
	return s.function
}

func (s stubMutant) Outcome() mutator.Outcome {
	return s.outcome
}

func (stubMutant) SetOutcome(mutator.Outcome) {}

func (s stubMutant) Type() mutator.Type {
	return s.mutantType
}

func (stubMutant) SetType(_ mutator.Type) {
	panic("implement me")
}

func (s stubMutant) Status() mutator.Status {
	return s.status
}

func (stubMutant) SetStatus(_ mutator.Status) {
	panic("implement me")
}

func (s stubMutant) Position() token.Position {
	return s.position
}

func (s stubMutant) EndPosition() token.Position {
	if s.endPosition.IsValid() {
		return s.endPosition
	}
	p := s.position
	p.Column++

	return p
}

func (stubMutant) Pos() token.Pos {
	return 123
}

func (s stubMutant) Pkg() string {
	return s.pkg
}

func (stubMutant) SetWorkdir(_ string) {
	panic("implement me")
}

func (stubMutant) Workdir() string {
	panic("implement me")
}

func (stubMutant) Apply(_ string) (string, error) {
	panic("implement me")
}

func (s stubMutant) OrigSnippet() []byte {
	return s.originSnippet
}

func (s stubMutant) Change() mutator.Change {
	return s.change
}

func (s stubMutant) MutatedSnippet() []byte {
	return s.mutatedSnippet
}

func (s stubMutant) TestsRun() []string {
	return s.testsRun
}

func (stubMutant) SetTestsRun([]string) {}

func (s stubMutant) KilledBy() []string {
	return s.killedBy
}

func (stubMutant) SetKilledBy([]string) {}

func (s stubMutant) Retried() bool {
	return s.retried
}

func (stubMutant) SetRetried(bool) {}

func (s stubMutant) CoverageReason() string {
	return s.coverageReason
}

func TestMutantLogNamesTheTestsASurvivingMutantSurvived(t *testing.T) {
	testCases := map[string]struct {
		status   mutator.Status
		testsRun []string
		want     string
	}{
		"a surviving mutant says what did not catch it": {
			status:   mutator.Lived,
			testsRun: []string{"example.com.TestRange", "example.com/vm.TestSize"},
			want: "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
				"           not caught by: example.com.TestRange, example.com/vm.TestSize\n",
		},
		// The whole suite ran, so there is no shorter answer than "your tests".
		"nothing is added when the whole suite ran": {
			status: mutator.Lived,
			want:   "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n",
		},
		"a killed mutant needs no account of what caught it": {
			status:   mutator.Killed,
			testsRun: []string{"example.com.TestRange"},
			want:     "        KILLED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n",
		},
		"a list as long as the limit is shown whole": {
			status:   mutator.Lived,
			testsRun: []string{"p.T1", "p.T2", "p.T3", "p.T4", "p.T5"},
			want: "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
				"           not caught by: p.T1, p.T2, p.T3, p.T4, p.T5\n",
		},
		"a long list is cut short and counted": {
			status:   mutator.Lived,
			testsRun: []string{"p.T1", "p.T2", "p.T3", "p.T4", "p.T5", "p.T6", "p.T7"},
			want: "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
				"           not caught by: p.T1, p.T2, p.T3, p.T4, p.T5 (+2 more)\n",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			report.Mutant(stubMutant{
				status:     tc.status,
				mutantType: mutator.ConditionalsBoundary,
				position:   fakePosition,
				testsRun:   tc.testsRun,
			})

			if got := out.String(); got != tc.want {
				t.Errorf("\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestMutantLogSaysWhyAMutantIsNotCovered(t *testing.T) {
	testCases := map[string]struct {
		status mutator.Status
		reason string
		want   string
	}{
		"a NOT COVERED mutant with a reason gives it": {
			status: mutator.NotCovered,
			reason: "outside a function body",
			want: "   NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
				"     outside a function body\n",
		},
		"a NOT COVERED mutant without a reason gives none": {
			status: mutator.NotCovered,
			want:   "   NOT COVERED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n",
		},
		"only a NOT COVERED mutant gives its reason": {
			status: mutator.Lived,
			reason: "outside a function body",
			want:   "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()

			report.Mutant(stubMutant{
				status:         tc.status,
				mutantType:     mutator.ConditionalsBoundary,
				position:       fakePosition,
				coverageReason: tc.reason,
			})

			if got := out.String(); got != tc.want {
				t.Errorf("\n got: %q\nwant: %q", got, tc.want)
			}
		})
	}
}

func TestReportSaysWhenTheBaselineIsNotVerified(t *testing.T) {
	for name, reason := range map[string]string{"verified": "", "not_verified": "the reused coverage profile has no Gremlins fingerprint"} {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			log.Init(out, &bytes.Buffer{})
			defer log.Reset()
			output := filepath.Join(t.TempDir(), "out.json")
			viper.Set(configuration.UnleashOutputKey, output)
			defer viper.Reset()

			data := report.Results{
				Mutants: []mutator.Mutator{
					stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition},
				},
				BaselineUnverified: reason,
				Elapsed:            1 * time.Minute,
			}
			if err := report.Do(data); err != nil {
				t.Fatal(err)
			}

			said := strings.Contains(out.String(), "Baseline: not verified, "+reason)
			if said != (reason != "") {
				t.Errorf("said the baseline is not verified: %v, want %v:\n%s", said, reason != "", out.String())
			}
			//nolint:gosec // test output file
			raw, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			var got internal.OutputResult
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got.BaselineVerified != (reason == "") {
				t.Errorf("baseline_verified = %v, want %v", got.BaselineVerified, reason == "")
			}
		})
	}
}

func ciOutputResults() report.Results {
	stub := func(st mutator.Status) mutator.Mutator {
		return stubMutant{status: st, mutantType: mutator.ConditionalsNegation, position: fakePosition}
	}

	return report.Results{
		Mutants: []mutator.Mutator{
			stub(mutator.Killed), stub(mutator.Killed), stub(mutator.Killed),
			stub(mutator.Lived), stub(mutator.NotViable), stub(mutator.NotCovered),
		},
		Elapsed: 1 * time.Minute,
	}
}

// doLogged runs report.Do and returns what it logged.
func doLogged(t *testing.T, results report.Results) (string, error) {
	t.Helper()
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()
	err := report.Do(results)

	return out.String(), err
}

func TestReportCIOutputAppendsKeyValueLines(t *testing.T) {
	defer viper.Reset()
	wantLog, _ := doLogged(t, ciOutputResults())

	path := filepath.Join(t.TempDir(), "github_output")
	if err := os.WriteFile(path, []byte("existing=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashCIOutputKey, path)

	gotLog, err := doLogged(t, ciOutputResults())
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	got, err := os.ReadFile(path) //nolint:gosec // G304: the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	want := "existing=1\n" +
		"test-efficacy=75.00\n" +
		"mutations-coverage=80.00\n" +
		"mutants-total=6\n" +
		"mutants-killed=3\n" +
		"mutants-lived=1\n" +
		"mutants-not-covered=1\n" +
		"mutants-not-viable=1\n" +
		"mutants-timed-out=0\n" +
		"mutants-run-timed-out=0\n" +
		"mutants-errored=0\n" +
		"mutants-flaky=0\n" +
		"mutants-equivalent=0\n" +
		"mutants-skipped=0\n" +
		"mutants-runnable=0\n"
	if diff := cmp.Diff(want, string(got)); diff != "" {
		t.Errorf("ci output mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantLog, gotLog); diff != "" {
		t.Errorf("--ci-output must not change the log (-want +got):\n%s", diff)
	}
}

func TestReportCIOutputReportKey(t *testing.T) {
	defer viper.Reset()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	viper.Set(configuration.UnleashCIOutputKey, "github_output")
	viper.Set(configuration.UnleashOutputKey, "report.json")

	if _, err := doLogged(t, ciOutputResults()); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "github_output"))
	if err != nil {
		t.Fatal(err)
	}
	want := "report=" + filepath.Join(dir, "report.json") + "\n"
	if !strings.HasSuffix(string(got), want) {
		t.Errorf("want the ci output to end with %q, got %q", want, got)
	}
}

func TestReportCIOutputWrittenWhenThresholdFails(t *testing.T) {
	defer viper.Reset()
	path := filepath.Join(t.TempDir(), "github_output")
	viper.Set(configuration.UnleashCIOutputKey, path)
	viper.Set(configuration.UnleashThresholdEfficacyKey, float64(99))

	_, err := doLogged(t, ciOutputResults())

	assertExitCode(t, err, 10)
	got, err := os.ReadFile(path) //nolint:gosec // G304: the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "test-efficacy=") {
		t.Errorf("want test-efficacy in the ci output, got %q", got)
	}
}

func TestReportCIOutputNotWrittenWithoutMutants(t *testing.T) {
	defer viper.Reset()
	path := filepath.Join(t.TempDir(), "github_output")
	viper.Set(configuration.UnleashCIOutputKey, path)

	if _, err := doLogged(t, report.Results{}); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("want no ci output file, got stat error %v", err)
	}
}

func TestReportCIOutputUnwritable(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashCIOutputKey, filepath.Join(t.TempDir(), "missing", "github_output"))
	output := filepath.Join(t.TempDir(), "report.json")
	viper.Set(configuration.UnleashOutputKey, output)

	_, err := doLogged(t, ciOutputResults())

	if err == nil || !strings.Contains(err.Error(), "--ci-output") {
		t.Errorf("want an error naming --ci-output, got %v", err)
	}
	// The run exits 1, so no report may say it passed.
	if _, serr := os.Stat(output); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("want no report after a failed --ci-output write, got %v", serr)
	}
}

// A module root the walk couldn't read means nothing was looked at, so the
// run fails instead of reporting no mutants.
func TestAWalkErrorFailsTheRun(t *testing.T) {
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	log.Init(out, errOut)
	defer log.Reset()
	walkErr := errors.New("permission denied")

	err := report.Do(report.Results{WalkErr: walkErr, Elapsed: time.Minute})
	if !errors.Is(err, walkErr) {
		t.Errorf("want the walk error, got %v", err)
	}
	if strings.Contains(out.String(), "Mutation testing completed") {
		t.Errorf("want no report, got %q", out.String())
	}
}

// reportJSON runs the report with --output - and returns the JSON it wrote.
func reportJSON(t *testing.T, results report.Results) (internal.OutputResult, error) {
	t.Helper()
	viper.Set(configuration.UnleashOutputKey, report.Stdout)
	out := &bytes.Buffer{}
	defer report.SetStdout(out)()
	_, err := doLogged(t, results)
	var got internal.OutputResult
	if jerr := json.Unmarshal(out.Bytes(), &got); jerr != nil {
		t.Fatalf("want the JSON report, got %q: %v", out.String(), jerr)
	}

	return got, err
}

func TestReportCarriesWhyAMutantHasItsStatus(t *testing.T) {
	defer viper.Reset()
	mutants := []mutator.Mutator{
		stubMutant{status: mutator.TimedOut, mutantType: mutator.ConditionalsNegation, position: fakePosition,
			outcome: mutator.Outcome{Reason: mutator.ReasonTimeout, Elapsed: 3 * time.Second, Timeout: 2 * time.Second}},
		stubMutant{status: mutator.Skipped, mutantType: mutator.ConditionalsNegation, position: fakePosition,
			outcome: mutator.Outcome{Reason: mutator.ReasonSuppressed, Detail: "checked by the caller"}},
		stubMutant{status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: fakePosition,
			outcome: mutator.Outcome{Elapsed: 1500 * time.Millisecond, Timeout: 2 * time.Second}},
	}

	got, err := reportJSON(t, report.Results{Mutants: mutants, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	want := []internal.Mutation{
		{Reason: "timeout", Elapsed: 3, TimeoutUsed: 2, Status: "TIMED OUT"},
		{Reason: "suppressed", ReasonDetail: "checked by the caller", Status: "SKIPPED"},
		{Elapsed: 1.5, TimeoutUsed: 2, Status: "KILLED"},
	}
	only := cmpopts.IgnoreFields(internal.Mutation{}, "Type", "Line", "Column", "EndLine", "EndColumn")
	if diff := cmp.Diff(want, got.Files[0].Mutations, only); diff != "" {
		t.Error(diff)
	}
	if got.Timeout != 2 {
		t.Errorf("want the run's timeout of 2s, got %v", got.Timeout)
	}
}

func TestReportVerdict(t *testing.T) {
	testCases := map[string]struct {
		results    report.Results
		efficacy   float64
		want       *internal.Verdict
		wantCIFile bool
	}{
		"a passing run": {
			results:    ciOutputResults(),
			want:       &internal.Verdict{Pass: true, Tested: 5, MatchedFiles: 1},
			wantCIFile: true,
		},
		"a run below a threshold says which and exits with its code": {
			results:    ciOutputResults(),
			efficacy:   90,
			want:       &internal.Verdict{Reasons: []string{"below efficacy-threshold"}, ExitCode: 10, Tested: 5, MatchedFiles: 1},
			wantCIFile: true,
		},
		// An empty run still writes the report, so it cannot be mistaken for a missing one.
		"a run with no mutants": {
			want: &internal.Verdict{Pass: true},
		},
		"a diff that matched no file": {
			results: report.Results{DiffUnmatched: []string{"a.go"}},
			want:    &internal.Verdict{Reasons: []string{"the diff matched no file"}, ExitCode: 20},
		},
		// The report and the process agree on a --mutant run's verdict.
		"a --mutant run takes its mutants' verdict": {
			results:    mutantRunResults(mutator.Lived),
			want:       &internal.Verdict{Reasons: []string{"a mutant lived"}, ExitCode: 13, Tested: 1, MatchedFiles: 1},
			wantCIFile: true,
		},
		"a --mutant run's verdict wins over a threshold's": {
			results:    mutantRunResults(mutator.Lived),
			efficacy:   50,
			want:       &internal.Verdict{Reasons: []string{"a mutant lived"}, ExitCode: 13, Tested: 1, MatchedFiles: 1},
			wantCIFile: true,
		},
		"a --mutant run whose mutants were killed passes": {
			results:    mutantRunResults(mutator.Killed, mutator.Killed),
			want:       &internal.Verdict{Pass: true, Tested: 2, MatchedFiles: 1},
			wantCIFile: true,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			t.Chdir(t.TempDir())
			viper.Set(configuration.UnleashThresholdEfficacyKey, tc.efficacy)
			viper.Set(configuration.UnleashCIOutputKey, "github_output")

			got, err := reportJSON(t, tc.results)

			if diff := cmp.Diff(tc.want, got.Verdict); diff != "" {
				t.Error(diff)
			}
			code := 0
			var exitErr *execution.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.want.ExitCode {
				t.Errorf("want the run to exit %d as its verdict says, got %d", tc.want.ExitCode, code)
			}
			if _, err := os.Stat("github_output"); (err == nil) != tc.wantCIFile {
				t.Errorf("want the ci output written: %v, got %v", tc.wantCIFile, err)
			}
		})
	}
}

// mutantRunResults are the results of a --mutant run whose mutants ended in statuses.
func mutantRunResults(statuses ...mutator.Status) report.Results {
	results := report.Results{MutantRun: true, Elapsed: time.Minute}
	for _, st := range statuses {
		results.Mutants = append(results.Mutants, stubMutant{status: st, mutantType: mutator.ConditionalsNegation, position: fakePosition})
	}

	return results
}

// A --mutant run that tested nothing fails with no report, as before.
func TestReportMutantRunThatTestedNothing(t *testing.T) {
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.json")
	viper.Set(configuration.UnleashOutputKey, output)

	_, err := doLogged(t, report.Results{MutantRun: true})

	var exitErr *execution.ExitError
	if err == nil || errors.As(err, &exitErr) {
		t.Errorf("want a plain error, got %v", err)
	}
	if _, serr := os.Stat(output); !errors.Is(serr, os.ErrNotExist) {
		t.Errorf("want no report, got %v", serr)
	}
}

func TestReportCarriesTheRunsInputs(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashWorkersKey, 3)
	results := ciOutputResults()
	results.DiffBase = "origin/main"
	results.DiffFiles = []report.DiffFile{
		{Name: "a.go", Changes: [][2]int{{3, 5}, {9, 9}}, Walked: true},
		{Name: "gen/b.go", Changes: [][2]int{{1, 1}}},
	}
	results.TestMap = &report.TestMapStats{Tests: 12, Mapped: 11, Reused: 4}

	got, err := reportJSON(t, results)
	if err != nil {
		t.Fatal(err)
	}

	wantDiff := &internal.Diff{Base: "origin/main", Files: []internal.DiffFile{
		{Filename: "a.go", Changes: []internal.LineRange{{StartLine: 3, EndLine: 5}, {StartLine: 9, EndLine: 9}}, Walked: true},
		{Filename: "gen/b.go", Changes: []internal.LineRange{{StartLine: 1, EndLine: 1}}},
	}}
	if diff := cmp.Diff(wantDiff, got.Diff); diff != "" {
		t.Error(diff)
	}
	// Under --diff, the changed files the run walked.
	if got.Verdict.MatchedFiles != 1 {
		t.Errorf("want 1 matched file, got %d", got.Verdict.MatchedFiles)
	}
	if diff := cmp.Diff(&internal.TestMap{Tests: 12, Mapped: 11, Reused: 4}, got.TestMap); diff != "" {
		t.Error(diff)
	}
	// JSON numbers decode as float64.
	if w := got.Config[configuration.UnleashWorkersKey]; w != float64(3) {
		t.Errorf("want the config to say 3 workers, got %v", w)
	}
	if _, ok := got.Config[configuration.UnleashMutantKey]; !ok {
		t.Errorf("want the config to list %s", configuration.UnleashMutantKey)
	}
}

// --workers 0 means one for each CPU, so the report says how many workers the
// run used.
func TestReportSaysHowManyWorkersTheRunUsed(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashWorkersKey, 0)
	results := ciOutputResults()
	results.Workers = 5

	got, err := reportJSON(t, results)
	if err != nil {
		t.Fatal(err)
	}

	if w := got.Config[configuration.UnleashWorkersKey]; w != float64(5) {
		t.Errorf("want the config to say 5 workers, got %v", w)
	}
}

// A run with nothing in scope still writes a whole report: no files, and every
// count present and zero.
func TestReportWithNothingInScopeIsComplete(t *testing.T) {
	got, raw := jsonReport(t)

	if files, ok := raw["files"].([]any); !ok || len(files) != 0 {
		t.Errorf("want files: [], got %#v", raw["files"])
	}
	for _, k := range []string{"mutants_total", "mutants_killed", "mutants_lived", "mutants_not_covered", "mutants_not_viable"} {
		if v, ok := raw[k]; !ok || v != float64(0) {
			t.Errorf("want %s: 0, got %#v", k, v)
		}
	}
	if !got.Verdict.Pass || got.Verdict.Tested != 0 {
		t.Errorf("want a passing verdict that tested nothing, got %+v", got.Verdict)
	}
}

// Without --diff or --test-selection there is nothing to say about either.
func TestReportLeavesOutWhatTheRunDidNotUse(t *testing.T) {
	defer viper.Reset()

	got, err := reportJSON(t, ciOutputResults())
	if err != nil {
		t.Fatal(err)
	}
	if got.Diff != nil || got.TestMap != nil {
		t.Errorf("want no diff and no test map, got %+v and %+v", got.Diff, got.TestMap)
	}
}

// jsonReport runs report.Do with --output set and returns the report, both
// decoded and as raw keys, so a test can tell a zero count from a missing one.
func jsonReport(t *testing.T, mutants ...mutator.Mutator) (internal.OutputResult, map[string]any) {
	t.Helper()
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.json")
	viper.Set(configuration.UnleashOutputKey, output)
	if _, err := doLogged(t, report.Results{Mutants: mutants, Elapsed: time.Minute}); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	data, err := os.ReadFile(output) //nolint:gosec // G304: the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	var got internal.OutputResult
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}

	return got, raw
}

// New code no test reaches yields only NOT COVERED mutants; a total of 0
// would read as "nothing in scope".
func TestReportJSONTotalCountsNotCovered(t *testing.T) {
	stub := stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition}

	got, raw := jsonReport(t, stub, stub, stub)

	if got.MutantsTotal != 3 || got.MutantsNotCovered != 3 {
		t.Errorf("want mutants_total 3 and mutants_not_covered 3, got %d and %d", got.MutantsTotal, got.MutantsNotCovered)
	}
	zero := []string{
		"mutants_killed", "mutants_lived", "mutants_not_viable", "mutants_timed_out", "mutants_run_timed_out",
		"mutants_errored", "mutants_flaky", "mutants_equivalent", "mutants_skipped", "mutants_runnable",
	}
	for _, key := range zero {
		if v, ok := raw[key]; !ok || v != float64(0) {
			t.Errorf("want %s present and 0, got %v (present: %t)", key, v, ok)
		}
	}
}

func TestReportJSONCountsEveryStatus(t *testing.T) {
	mutants := make([]mutator.Mutator, 0, len(mutator.Statuses))
	for _, s := range mutator.Statuses {
		mutants = append(mutants, stubMutant{status: s, mutantType: mutator.ConditionalsNegation, position: fakePosition})
	}

	got, _ := jsonReport(t, mutants...)

	counts := map[string]int{
		"mutants_killed":        got.MutantsKilled,
		"mutants_lived":         got.MutantsLived,
		"mutants_not_viable":    got.MutantsNotViable,
		"mutants_not_covered":   got.MutantsNotCovered,
		"mutants_timed_out":     got.MutantsTimedOut,
		"mutants_run_timed_out": got.MutantsRunTimedOut,
		"mutants_errored":       got.MutantsErrored,
		"mutants_flaky":         got.MutantsFlaky,
		"mutants_equivalent":    got.MutantsEquivalent,
		"mutants_skipped":       got.MutantsSkipped,
		"mutants_runnable":      got.MutantsRunnable,
	}
	if got.MutantsTotal != len(mutator.Statuses) {
		t.Errorf("want mutants_total %d, got %d", len(mutator.Statuses), got.MutantsTotal)
	}
	sum := 0
	for key, n := range counts {
		if n != 1 {
			t.Errorf("want %s 1, got %d", key, n)
		}
		sum += n
	}
	if sum != got.MutantsTotal {
		t.Errorf("the status counts add up to %d, want mutants_total %d", sum, got.MutantsTotal)
	}
}

func TestReportCIOutputTotalCountsNotCovered(t *testing.T) {
	defer viper.Reset()
	path := filepath.Join(t.TempDir(), "github_output")
	viper.Set(configuration.UnleashCIOutputKey, path)
	stub := stubMutant{status: mutator.NotCovered, mutantType: mutator.ConditionalsNegation, position: fakePosition}

	if _, err := doLogged(t, report.Results{Mutants: []mutator.Mutator{stub, stub, stub}, Elapsed: time.Minute}); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	got, err := os.ReadFile(path) //nolint:gosec // G304: the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "mutants-total=3\n") {
		t.Errorf("want mutants-total=3, got:\n%s", got)
	}
}
