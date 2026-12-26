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
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/hectane/go-acl"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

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

func sortMutation(x, y internal.Mutation) bool {
	if x.Line == y.Line {
		return x.Column < y.Column
	}

	return x.Line < y.Line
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
