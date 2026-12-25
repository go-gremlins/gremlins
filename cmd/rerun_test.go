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

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// rerunModule is a module whose test kills Clamp's CONDITIONALS_NEGATION mutant
// but not its CONDITIONALS_BOUNDARY one, and never calls IsBig. The nested
// package's test fails, so a rerun that ran it would kill every mutant.
func rerunModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":               "module example.com\n\ngo 1.21\n",
		"calc/calc.go":         "package calc\n\nfunc Clamp(n int) int {\n\tif n < 0 {\n\t\treturn 0\n\t}\n\n\treturn n\n}\n\nfunc IsBig(n int) bool { return n > 100 }\n",
		"calc/calc_test.go":    "package calc\n\nimport \"testing\"\n\nfunc TestClamp(t *testing.T) {\n\tif Clamp(-1) != 0 || Clamp(5) != 5 {\n\t\tt.Fail()\n\t}\n}\n",
		"other/other.go":       "package other\n\nfunc Pos(n int) bool { return n > 0 }\n",
		"other/other_test.go":  "package other\n\nimport \"testing\"\n\nfunc TestPos(t *testing.T) {\n\tif !Pos(1) || Pos(0) {\n\t\tt.Fail()\n\t}\n}\n",
		"calc/sub/sub.go":      "package sub\n\nfunc Neg(n int) bool { return n < 0 }\n",
		"calc/sub/doc.go":      "// Package sub has a failing test.\npackage sub\n",
		"calc/sub/sub_test.go": "package sub\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Fail() }\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestUnleashRerunsOneMutantByID(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := rerunModule(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Gathering coverage changes into the module root.
	t.Cleanup(func() { _ = os.Chdir(wd) })
	testCases := map[string]struct {
		id         string
		diff       string
		dryRun     bool
		selection  bool
		exclude    []string
		wantCode   int
		wantErr    string
		wantLine   string
		wantTested int
	}{
		"a killed mutant exits 0": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1",
			wantLine: "KILLED CONDITIONALS_NEGATION at calc/calc.go:4:7 [calc/calc.go:Clamp:CONDITIONALS_NEGATION#1]",
		},
		// The module is no git repository, so a run that reads the diff fails.
		"--diff is ignored": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1",
			diff:     "main",
			wantLine: "KILLED CONDITIONALS_NEGATION at calc/calc.go:4:7",
		},
		"a lived mutant, by a unique prefix, fails the run": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_B",
			wantCode: 13,
			wantLine: "LIVED CONDITIONALS_BOUNDARY at calc/calc.go:4:7 [calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1]",
		},
		"a mutant no test reaches is LIVED, not NOT COVERED": {
			id:       "calc/calc.go:IsBig:CONDITIONALS_NEGATION#1",
			wantCode: 13,
			wantLine: "LIVED CONDITIONALS_NEGATION at calc/calc.go:11:35",
		},
		"several IDs in several packages": {
			id:         "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1, other/other.go:Pos:CONDITIONALS_NEGATION#1",
			wantLine:   "KILLED CONDITIONALS_NEGATION at other/other.go:3:",
			wantTested: 2,
		},
		"several IDs exit by the most urgent status": {
			id:         "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1,calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1",
			wantCode:   13,
			wantLine:   "LIVED CONDITIONALS_BOUNDARY at calc/calc.go:4:7",
			wantTested: 2,
		},
		"one unknown ID among several is an error": {
			id:      "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1,calc/calc.go:Gone",
			wantErr: `no mutant matches "calc/calc.go:Gone"`,
		},
		"the test map answers that no test reaches a mutant": {
			id:        "calc/calc.go:IsBig:CONDITIONALS_NEGATION#1",
			selection: true,
			wantCode:  14,
			wantLine:  "NOT COVERED CONDITIONALS_NEGATION at calc/calc.go:11:35",
		},
		"the test map runs the tests that reach a mutant": {
			id:        "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1",
			selection: true,
			wantLine:  "KILLED CONDITIONALS_NEGATION at calc/calc.go:4:7",
		},
		// Its package's test fails, so the map cannot say what reaches the mutant.
		"a package the test map could not map is tested": {
			id:        "calc/sub/sub.go:Neg:CONDITIONALS_NEGATION#1",
			selection: true,
			wantLine:  "KILLED CONDITIONALS_NEGATION at calc/sub/sub.go:3:",
		},
		"a dry run reports the mutant without a verdict": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1",
			dryRun:   true,
			wantLine: "RUNNABLE CONDITIONALS_BOUNDARY at calc/calc.go:4:7",
		},
		"invalid exclusion rules are an error": {
			id:      "calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1",
			exclude: []string{"("},
			wantErr: "error parsing regexp",
		},
		"a --mutant with no ID in it is an error": {
			id:      " , ",
			wantErr: "names no mutant",
		},
		"an unknown ID is an error": {
			id:      "calc/calc.go:Clamp:INVERT_LOGICAL#1",
			wantErr: `no mutant matches "calc/calc.go:Clamp:INVERT_LOGICAL#1"`,
		},
		"an ambiguous prefix is an error": {
			id:      "calc/calc.go:Clamp",
			wantErr: "matches 2 mutants",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashMutantKey, tc.id)
			viper.Set(configuration.UnleashDiffRef, tc.diff)
			viper.Set(configuration.UnleashDryRunKey, tc.dryRun)
			viper.Set(configuration.UnleashExcludeFiles, tc.exclude)
			viper.Set(configuration.UnleashTestSelectionKey, tc.selection)
			// One map worker, so the log has no "tests at a time" line to
			// miscount as a tested mutant.
			viper.Set(configuration.UnleashTestMapWorkersKey, 1)
			if tc.selection {
				// A fresh test map cache, keeping Go's build cache where it was.
				gocache, err := exec.Command("go", "env", "GOCACHE").Output()
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("GOCACHE", strings.TrimSpace(string(gocache)))
				t.Setenv("XDG_CACHE_HOME", t.TempDir())
			}
			viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary), true)
			viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
			defer viper.Reset()
			out := &bytes.Buffer{}
			log.Init(out, io.Discard)
			defer log.Reset()

			err := runUnleash(context.Background())(nil, []string{root})

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want an error containing %q, got %v", tc.wantErr, err)
				}

				return
			}
			code := 0
			var exitErr *execution.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatalf("unexpected error: %v\n%s", err, out)
			}
			if code != tc.wantCode {
				t.Errorf("want exit code %d, got %d\n%s", tc.wantCode, code, out)
			}
			if got, want := strings.Count(out.String(), " at "), max(tc.wantTested, 1); got != want {
				t.Errorf("want %d mutants tested, got %d\n%s", want, got, out)
			}
			if strings.Contains(out.String(), "Gathering coverage") {
				t.Errorf("a single mutant needs no coverage run\n%s", out)
			}
			if !strings.Contains(out.String(), tc.wantLine) {
				t.Errorf("want %q in\n%s", tc.wantLine, out)
			}
		})
	}
}

func TestUnleashFailsOnADiffItCannotRead(t *testing.T) {
	root := rerunModule(t)
	viper.Set(configuration.UnleashDiffRef, "main")
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{root})
	if err == nil || !strings.Contains(err.Error(), "needs a git or jj repository") {
		t.Errorf("want the no-repository error, got %v", err)
	}
}

func TestMutantTimeout(t *testing.T) {
	if got := mutantTimeout(); got != 5*time.Minute {
		t.Errorf("want 5m by default, got %s", got)
	}
	viper.Set(configuration.UnleashTimeoutMinKey, "30s")
	defer viper.Reset()
	if got := mutantTimeout(); got != 30*time.Second {
		t.Errorf("want --timeout-min, got %s", got)
	}
	viper.Set(configuration.UnleashTimeoutMaxKey, "1m")
	if got := mutantTimeout(); got != 30*time.Second {
		t.Errorf("want --timeout-min under a higher --timeout-max, got %s", got)
	}
	viper.Set(configuration.UnleashTimeoutMinKey, nil)
	viper.Set(configuration.UnleashTimeoutMaxKey, "2m")
	if got := mutantTimeout(); got != 2*time.Minute {
		t.Errorf("want --timeout-max under the 5m default, got %s", got)
	}
}

func TestUnleashFindsTheMutantOutsideThePackagesGiven(t *testing.T) {
	root := rerunModule(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	viper.Set(configuration.UnleashMutantKey, "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1")
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	defer viper.Reset()
	log.Init(io.Discard, io.Discard)
	defer log.Reset()

	err = runUnleash(context.Background())(nil, []string{filepath.Join(root, "calc", "sub"), filepath.Join(root, "other")})
	if err != nil {
		t.Errorf("want the mutant found and killed, got %v", err)
	}
}

func TestUnleashWithoutMutantStillUsesCoverage(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":       "module example.com\n\ngo 1.21\n",
		"calc.go":      "package calc\n\nfunc Neg(n int) bool { return n < 0 }\n\nfunc Big(n int) bool { return n > 100 }\n",
		"calc_test.go": "package calc\n\nimport \"testing\"\n\nfunc TestNeg(t *testing.T) {\n\tif !Neg(-1) || Neg(1) {\n\t\tt.Fail()\n\t}\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	defer viper.Reset()
	out := &bytes.Buffer{}
	log.Init(out, io.Discard)
	defer log.Reset()

	if err := runUnleash(context.Background())(nil, []string{root}); err != nil {
		t.Fatalf("unexpected error: %v\n%s", err, out)
	}
	for _, want := range []string{"KILLED CONDITIONALS_NEGATION at calc.go:3:", "NOT COVERED CONDITIONALS_NEGATION at calc.go:5:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in\n%s", want, out)
		}
	}
}

// A killed mutant must not hide a report that could not be written: a later
// CI step would read a missing or stale file.
func TestUnleashMutantFailsWhenTheOutputCannotBeWritten(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := rerunModule(t)
	// Only writing the report finds that the link's target cannot be made.
	output := filepath.Join(t.TempDir(), "report.json")
	if err := os.Symlink(filepath.Join(t.TempDir(), "no", "report.json"), output); err != nil {
		t.Skipf("cannot make a link here: %v", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	viper.Set(configuration.UnleashMutantKey, "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1")
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	viper.Set(configuration.UnleashOutputKey, output)
	defer viper.Reset()
	log.Init(io.Discard, io.Discard)
	defer log.Reset()

	err = runUnleash(context.Background())(nil, []string{root})
	if err == nil || !strings.Contains(err.Error(), "impossible to write the --output file") {
		t.Errorf("want the --output write error, got %v", err)
	}
}

// The report says how long the mutant's tests ran, what they were allowed and
// what the test map holds, so an agent can tell a slow mutant from a stuck one.
func TestUnleashReportCarriesTheRunsTimingAndTestMap(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := rerunModule(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	gocache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOCACHE", strings.TrimSpace(string(gocache)))
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	output := filepath.Join(t.TempDir(), "report.json")
	viper.Set(configuration.UnleashMutantKey, "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1")
	viper.Set(configuration.UnleashTestSelectionKey, true)
	viper.Set(configuration.UnleashTimeoutMinKey, "90s")
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	viper.Set(configuration.UnleashOutputKey, output)
	defer viper.Reset()
	out := &bytes.Buffer{}
	log.Init(out, io.Discard)
	defer log.Reset()

	if err := runUnleash(context.Background())(nil, []string{root}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(output) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		BaselineVerified *bool   `json:"baseline_verified"`
		Timeout          float64 `json:"timeout"`
		TestMap          struct {
			Tests int `json:"tests"`
		} `json:"test_map"`
		Files []struct {
			Mutations []struct {
				Elapsed     float64 `json:"elapsed"`
				TimeoutUsed float64 `json:"timeout_used"`
			} `json:"mutations"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.BaselineVerified == nil || *got.BaselineVerified {
		t.Errorf("want baseline_verified false for --mutant, got %s", data)
	}
	if !strings.Contains(out.String(), "Baseline: not verified, --mutant skips the coverage run") {
		t.Errorf("want an unverified baseline for --mutant, got %s", out)
	}
	if got.Timeout != 90 || got.TestMap.Tests == 0 {
		t.Errorf("want a 90s timeout and a test map, got %s", data)
	}
	if m := got.Files[0].Mutations[0]; m.Elapsed <= 0 || m.TimeoutUsed != 90 {
		t.Errorf("want the mutant's run time and its 90s timeout, got %s", data)
	}
}

// Under --diff the report names the base and the changed files the run walked.
func TestUnleashReportCarriesTheDiff(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := committedRerunModule(t)
	src := "package other\n\nfunc Pos(n int) bool { return n >= 1 }\n"
	if err := os.WriteFile(filepath.Join(root, "other", "other.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "report.json")
	viper.Set(configuration.UnleashDiffRef, "HEAD")
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary), true)
	viper.Set(configuration.UnleashOutputKey, output)
	defer viper.Reset()
	log.Init(io.Discard, io.Discard)
	defer log.Reset()

	// The nested calc package's test fails by design, but the diff doesn't touch it.
	if err := runUnleash(context.Background())(nil, []string{root}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(output) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Timeout float64 `json:"timeout"`
		Verdict struct {
			MatchedFiles int `json:"matched_files"`
		} `json:"verdict"`
		Diff struct {
			Base  string `json:"base"`
			Files []struct {
				Name string `json:"file_name"`
			} `json:"files"`
		} `json:"diff"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Diff.Base != "HEAD" || len(got.Diff.Files) != 1 || got.Diff.Files[0].Name != "other/other.go" || got.Verdict.MatchedFiles != 1 {
		t.Errorf("want the diff against HEAD changing other/other.go, got %s", data)
	}
	// The coverage run took one package, so its time doesn't cap the timeout.
	if got.Timeout < engine.MinPackageTimeout.Seconds() {
		t.Errorf("want a timeout of at least %s, got %gs", engine.MinPackageTimeout, got.Timeout)
	}
}

// committedRerunModule is rerunModule in a git repository of its own.
func committedRerunModule(t *testing.T) string {
	t.Helper()
	root := rerunModule(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "base"},
	} {
		cmd := exec.Command("git", args...) //nolint:gosec // fixed git commands of the test
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	return root
}

// A change that holds no mutant can still break its package's tests, so they
// run: the nested calc package's test fails by design.
func TestUnleashDiffRunsTheTestsOfAnyChange(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	for name, change := range map[string]func(dir string) error{
		"a new test file": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "more_test.go"), []byte("package sub\n"), 0o600)
		},
		"a deleted file": func(dir string) error {
			return os.Remove(filepath.Join(dir, "doc.go"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := committedRerunModule(t)
			if err := change(filepath.Join(root, "calc", "sub")); err != nil {
				t.Fatal(err)
			}
			viper.Set(configuration.UnleashDiffRef, "HEAD")
			defer viper.Reset()
			log.Init(io.Discard, io.Discard)
			defer log.Reset()

			err := runUnleash(context.Background())(nil, []string{root})

			var baseline *coverage.BaselineError
			if !errors.As(err, &baseline) {
				t.Errorf("want the failing test to stop the run, got %v", err)
			}
		})
	}
}

// unleashReport runs gremlins on target with its report at a file named name,
// and returns the report's raw bytes with the run's error.
func unleashReport(t *testing.T, target, name string) ([]byte, error) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	output := filepath.Join(t.TempDir(), name)
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary), true)
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	viper.Set(configuration.UnleashOutputKey, output)
	log.Init(io.Discard, io.Discard)
	defer log.Reset()

	runErr := runUnleash(context.Background())(nil, []string{target})
	data, err := os.ReadFile(output) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatalf("want a report, got %v after %v", err, runErr)
	}

	return data, runErr
}

// A script must tell a red suite apart from a run that broke, so the report is
// written, says the baseline failed, and does not pass.
func TestUnleashReportsAFailedBaseline(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	for _, name := range []string{"report.json", "report.jsonl"} {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()

			data, err := unleashReport(t, filepath.Join(rerunModule(t), "calc", "sub"), name)

			if err == nil || !strings.Contains(err.Error(), "failed to gather coverage") {
				t.Errorf("want the run to fail on its baseline, got %v", err)
			}
			var got struct {
				GoModule string `json:"go_module"`
				Baseline struct {
					Status string `json:"status"`
					Reason string `json:"reason"`
				} `json:"baseline"`
				Verdict struct {
					Pass     bool `json:"pass"`
					ExitCode int  `json:"exit_code"`
				} `json:"verdict"`
			}
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if got.GoModule != "example.com" || got.Baseline.Status != "failed" || got.Verdict.Pass || got.Verdict.ExitCode != 1 {
				t.Errorf("want a failed baseline and verdict for example.com, got %s", data)
			}
			if !strings.Contains(got.Baseline.Reason, "example.com/calc/sub.TestFails") {
				t.Errorf("want the test that failed in the reason, got %q", got.Baseline.Reason)
			}
		})
	}
}

// A missing report means that the run failed, so one that stops before it tests
// anything leaves none.
func TestUnleashLeavesNoStreamWhenItStopsEarly(t *testing.T) {
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.jsonl")
	viper.Set(configuration.UnleashOutputKey, output)
	log.Init(io.Discard, io.Discard)
	defer log.Reset()

	if err := runUnleash(context.Background())(nil, []string{t.TempDir()}); err == nil || !strings.Contains(err.Error(), "not in a Go module") {
		t.Fatalf("want the run to stop on its path, got %v", err)
	}

	if _, err := os.Stat(output); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("want no report, got %v", err)
	}
}

func TestUnleashStreamsJSONLines(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	defer viper.Reset()

	data, err := unleashReport(t, filepath.Join(rerunModule(t), "other"), "report.jsonl")
	if err != nil {
		t.Fatal(err)
	}

	type line struct {
		PackageTimeouts map[string]float64 `json:"package_timeouts"`
		Event           string             `json:"event"`
		Status          string             `json:"status"`
	}
	var got []line
	for l := range strings.Lines(string(data)) {
		var v line
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	if len(got) != 3 || got[0].Event != "mutant" || got[1].Event != "mutant" || got[2].Event != "run" {
		t.Fatalf("want two mutants and the run, got %s", data)
	}
	for _, m := range got[:2] {
		if m.Status != "KILLED" && m.Status != "LIVED" {
			t.Errorf("want each mutant's final status, got %s", m.Status)
		}
	}
	if got[2].PackageTimeouts["example.com/other"] <= 0 {
		t.Errorf("want the timeout of the package, got %v", got[2].PackageTimeouts)
	}
}

func TestUnleashRejectsAnUnknownOutputFormat(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashOutputFormatKey, "xml")

	err := runUnleash(context.Background())(nil, []string{t.TempDir()})

	if err == nil || !strings.Contains(err.Error(), "--output-format") {
		t.Errorf("want --output-format refused before the run, got %v", err)
	}
}

// A mutant's package is where its file is, not where a //line directive points.
func TestSelectMutantsLooksWhereTheFileIs(t *testing.T) {
	root := rerunModule(t)
	src := "package calc\n\n//line grammar/calc.y:3\nfunc Neg(n int) bool { return n < 0 }\n"
	if err := os.WriteFile(filepath.Join(root, "calc", "neg.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	defer viper.Reset()
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}

	_, sel, err := selectMutants(mod, []string{"calc/neg.go:Neg:CONDITIONALS_NEGATION#1"})

	if err != nil || !slices.Equal(sel.dirs, []string{"calc"}) {
		t.Errorf("want calc selected, got %v, %v", sel.dirs, err)
	}
}
