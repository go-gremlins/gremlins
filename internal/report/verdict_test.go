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
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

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
