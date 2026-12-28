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
	"os"
	"path/filepath"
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

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed pipe") }

func sortOutputFile(x, y internal.OutputFile) bool {
	return x.Filename < y.Filename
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
		reason   mutator.Reason
		mt       mutator.Type
		want     string
	}{
		"a boundary mutant that made no difference says which value is missing": {
			status:   mutator.Lived,
			testsRun: []string{"p.T1"},
			reason:   mutator.ReasonNoDifference,
			want: "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n" +
				"           not caught by: p.T1\n" +
				"           its tests ran this comparison, but never with two equal values\n",
		},
		"another mutant that made no difference says so": {
			status: mutator.Lived,
			reason: mutator.ReasonNoDifference,
			mt:     mutator.InvertBitwise,
			want: "         LIVED INVERT_BITWISE at aFolder/aFile.go:12:3\n" +
				"           its tests ran this code, but only with values that give the same result either way\n",
		},
		"a surviving mutant with another reason does not": {
			status: mutator.Lived,
			reason: mutator.ReasonCached,
			want:   "         LIVED CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n",
		},
		"an equivalent mutant needs no test": {
			status: mutator.Equivalent,
			reason: mutator.ReasonNoDifference,
			want:   "    EQUIVALENT CONDITIONALS_BOUNDARY at aFolder/aFile.go:12:3\n",
		},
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

			mt := tc.mt
			if mt == 0 {
				mt = mutator.ConditionalsBoundary
			}
			report.Mutant(stubMutant{
				status:     tc.status,
				mutantType: mt,
				position:   fakePosition,
				testsRun:   tc.testsRun,
				outcome:    mutator.Outcome{Reason: tc.reason},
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
