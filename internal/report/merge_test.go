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

package report_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/report/internal"
	"github.com/go-gremlins/gremlins/internal/shard"
)

// splitMutants is a run's mutants with every field a report keeps, one for
// each shard.
func splitMutants() []mutator.Mutator {
	return []mutator.Mutator{
		stubMutant{
			id: "calc/a.go:F:CONDITIONALS_NEGATION#1", pkg: "example.com/calc", function: "F",
			status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: newPosition("a.go", 3, 10),
			originSnippet: []byte("a\nif x == y {\nb\n"), mutatedSnippet: []byte("a\nif x != y {\nb\n"),
			testsRun: []string{"example.com/calc.TestF"}, killedBy: []string{"example.com/calc.TestF"}, retried: true,
			outcome: mutator.Outcome{Elapsed: 1290 * time.Millisecond, Timeout: 3 * time.Second},
		},
		stubMutant{
			id: "calc/a.go:F:ARITHMETIC_BASE#1", pkg: "example.com/calc", function: "F",
			status: mutator.Lived, mutantType: mutator.ArithmeticBase, position: newPosition("a.go", 4, 12),
			originSnippet: []byte("x + y\n"), mutatedSnippet: []byte("x - y\n"), testsRun: []string{"example.com/calc.TestF"},
		},
		stubMutant{
			id: "calc/b.go:G:ARITHMETIC_BASE#1", pkg: "example.com/calc", function: "G",
			status: mutator.NotCovered, mutantType: mutator.ArithmeticBase, position: newPosition("b.go", 5, 9),
			coverageReason: "outside a function body",
		},
	}
}

// splitRun is the run of splitMutants, or shard i of n of it with the i-th mutant.
func splitRun(i, n int) report.Results {
	r := report.Results{
		Module:          "example.com",
		CallingDir:      "calc",
		Mutants:         splitMutants(),
		Elapsed:         time.Minute,
		Timeout:         10 * time.Second,
		PackageTimeouts: map[string]time.Duration{"example.com/calc": 3 * time.Second},
		TestMap:         &report.TestMapStats{Tests: 3, Mapped: 2, Reused: 1},
		DiffBase:        "main",
		DiffFiles:       []report.DiffFile{{Name: "a.go", Changes: [][2]int{{8, 12}}, Walked: true}, {Name: "gone.go"}},
	}
	if n > 0 {
		r.Shard = shard.Shard{Index: i, Count: n}
		r.MutantsDigest = "digest"
		r.Mutants = r.Mutants[i-1 : i]
	}

	return r
}

// writeReport writes the report of results to a new file named name, and
// fails unless the run passed.
func writeReport(t *testing.T, results report.Results, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	stream := openStream(t, path, "")
	for _, m := range results.Mutants {
		stream.Mutant(m)
	}
	results.Stream = stream
	if _, err := doLogged(t, results); err != nil {
		t.Fatalf("want the shard to pass, got %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}

	return path
}

// The merged report must say what the run would have said without --shard.
func TestMergedShardsReportTheWholeRun(t *testing.T) {
	for _, name := range []string{"report.json", "report.jsonl"} {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			viper.Set(configuration.UnleashThresholdEfficacyKey, 80)
			paths := []string{
				writeReport(t, splitRun(3, 3), name),
				writeReport(t, splitRun(1, 3), name),
				writeReport(t, splitRun(2, 3), name),
			}

			merged, settings, err := report.Merge(paths)
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(settings[configuration.UnleashThresholdEfficacyKey]); got != "80" {
				t.Errorf("want the settings of the shards, got threshold %s", got)
			}

			got, gotErr := reportJSON(t, merged)
			want, wantErr := reportJSON(t, splitRun(0, 0))
			var exitErr *execution.ExitError
			if !errors.As(gotErr, &exitErr) || exitErr.ExitCode() != 10 || gotErr.Error() != wantErr.Error() {
				t.Errorf("want the exit of the whole run, %v, got %v", wantErr, gotErr)
			}
			if diff := cmp.Diff(want, got, cmpopts.SortSlices(sortOutputFile)); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// A shard sees too little to be judged: the merge is.
func TestShardIsNotHeldToTheThresholds(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashThresholdEfficacyKey, 80)
	results := splitRun(2, 3)

	out, err := doLogged(t, results)
	if err != nil {
		t.Errorf("want the shard to pass, got %v", err)
	}
	if !strings.Contains(out, "Shard 2/3: 'gremlins merge' checks the thresholds") {
		t.Errorf("want to be told who checks the thresholds, got:\n%s", out)
	}

	viper.Set(configuration.UnleashDryRunKey, true)
	if out, _ := doLogged(t, results); strings.Contains(out, "gremlins merge") {
		t.Errorf("want a dry run to say nothing about thresholds, got:\n%s", out)
	}
}

func TestMergeTakesTheSlowestShard(t *testing.T) {
	defer viper.Reset()
	fast, slow := splitRun(1, 2), splitRun(2, 2)
	slow.Elapsed, slow.Timeout = 2*time.Minute, 20*time.Second
	slow.PackageTimeouts = map[string]time.Duration{"example.com/calc": 6 * time.Second, "example.com/other": time.Second}
	slow.BaselineUnverified = "no fingerprint"

	got, _, err := report.Merge([]string{writeReport(t, slow, "slow.json"), writeReport(t, fast, "fast.json")})
	if err != nil {
		t.Fatal(err)
	}

	if got.Elapsed != 2*time.Minute || got.Timeout != 20*time.Second {
		t.Errorf("want 2m and 20s, got %s and %s", got.Elapsed, got.Timeout)
	}
	if diff := cmp.Diff(slow.PackageTimeouts, got.PackageTimeouts); diff != "" {
		t.Error(diff)
	}
	if got.BaselineUnverified != "no fingerprint" {
		t.Errorf("want the baseline not verified, got %q", got.BaselineUnverified)
	}
}

func TestMergeHoldsPackagesToTheirThresholds(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashThresholdPackagesKey, map[string]any{"example.com/calc": map[string]any{"efficacy": 90}})
	merged, settings, err := report.Merge([]string{writeReport(t, splitRun(1, 2), "1.json"), writeReport(t, splitRun(2, 2), "2.json")})
	if err != nil {
		t.Fatal(err)
	}
	settings[configuration.UnleashOutputKey] = ""
	configuration.Replace(settings)

	out, err := doLogged(t, merged)

	if err == nil || !strings.Contains(out, "example.com/calc: efficacy 50.00% (1/2)") {
		t.Errorf("want the package below its threshold, got %v and:\n%s", err, out)
	}
}

func TestMergeOfADiffThatMatchedNoFile(t *testing.T) {
	defer viper.Reset()
	results := splitRun(1, 1)
	results.Mutants = nil
	results.DiffFiles = []report.DiffFile{{Name: "gone.go"}}

	merged, _, err := report.Merge([]string{writeReport(t, results, "1.json")})
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff([]string{"gone.go"}, merged.DiffUnmatched); diff != "" {
		t.Error(diff)
	}
}

func TestMergedMutantsAreLogged(t *testing.T) {
	defer viper.Reset()
	path := writeReport(t, func() report.Results {
		r := splitRun(0, 0)
		r.Shard = shard.Shard{Index: 1, Count: 1}

		return r
	}(), "1.json")
	merged, _, err := report.Merge([]string{path})
	if err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	log.Init(out, out)
	defer log.Reset()
	viper.Set(configuration.UnleashOutputDiffStatusesKey, "l")
	logger := report.NewLogger()
	for _, m := range merged.Mutants {
		logger.Mutant(m)
	}

	for _, want := range []string{
		"KILLED CONDITIONALS_NEGATION at a.go:10:3 [calc/a.go:F:CONDITIONALS_NEGATION#1]\n",
		"LIVED ARITHMETIC_BASE at a.go:12:4 [calc/a.go:F:ARITHMETIC_BASE#1]\n",
		"not caught by: example.com/calc.TestF\n",
		"-x + y\n",
		"+x - y\n",
		"outside a function body\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
}

// Merging anything but every shard of one run would pass on mutants nobody tested.
func TestMergeRefusesWhatIsNotOneWholeRun(t *testing.T) {
	defer viper.Reset()
	shardOf := func(i, n int) func(*testing.T) string {
		return func(t *testing.T) string {
			t.Helper()

			return writeReport(t, splitRun(i, n), "shard.json")
		}
	}
	first := shardOf(1, 2)
	second := func(change func(*report.Results)) func(*testing.T) string {
		return func(t *testing.T) string {
			t.Helper()
			r := splitRun(2, 2)
			change(&r)

			return writeReport(t, r, "2.json")
		}
	}
	raw := func(content string) func(*testing.T) string {
		return func(t *testing.T) string {
			t.Helper()
			path := filepath.Join(t.TempDir(), "2.json")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}

			return path
		}
	}
	tests := map[string]struct {
		second func(*testing.T) string
		want   string
	}{
		"another split":  {shardOf(3, 3), "one is of 2 shards, the other of 3"},
		"a shard twice":  {first, "are both shard 1/2"},
		"another module": {second(func(r *report.Results) { r.Module = "example.org" }), "the modules example.com and example.org"},
		"other code":     {second(func(r *report.Results) { r.MutantsDigest = "other" }), "did not find the same mutants"},
		"another diff":   {second(func(r *report.Results) { r.DiffBase = "HEAD" }), "--diff did not find the same changes"},
		"a run that was not split": {
			second(func(r *report.Results) { r.Shard = shard.Shard{} }), "not the report of a --shard run",
		},
		"a file that is not there": {func(*testing.T) string { return "missing.json" }, "missing.json"},
		"not JSON":                 {raw("no"), "not a Gremlins report"},
		"another JSON":             {raw(`{"files": 3}`), "not a Gremlins report"},
		"no settings":              {raw(`{"schema_version": 1, "shard": {"index": 2, "count": 2}}`), "not the report of a --shard run"},
		"another schema":           {raw(`{"schema_version": 99}`), "schema_version 99"},
		"an interrupted stream":    {raw(`{"event": "mutant"}` + "\n"), "interrupted"},
		"a line cut short":         {raw(`{"event": "mutant"}` + "\n" + `{"event"`), "not a Gremlins report"},
		"a line of another shape":  {raw(`{"event": "mutant", "line": "x"}`), "not a Gremlins report"},
		"a run line of another shape": {
			raw(`{"event": "run", "schema_version": "x"}`), "not a Gremlins report",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			viper.Reset()

			_, _, err := report.Merge([]string{first(t), tt.second(t)})

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want an error with %q, got %v", tt.want, err)
			}
		})
	}
}

func TestMergeNamesTheMissingShards(t *testing.T) {
	defer viper.Reset()

	_, _, err := report.Merge([]string{writeReport(t, splitRun(2, 3), "2.json")})

	if err == nil || !strings.Contains(err.Error(), "missing the report of shard 1/3, 3/3") {
		t.Errorf("want the missing shards named, got %v", err)
	}
}

func TestMergeRefusesShardsJudgedByOtherSettings(t *testing.T) {
	defer viper.Reset()
	for key, value := range map[string]any{
		configuration.UnleashDryRunKey:              true,
		configuration.UnleashThresholdEfficacyKey:   80,
		configuration.UnleashThresholdMCoverageKey:  80,
		configuration.UnleashThresholdMinMutantsKey: 5,
		configuration.UnleashThresholdPackagesKey:   map[string]any{"example.com": nil},
		configuration.UnleashFailOnKey:              "errored",
	} {
		viper.Reset()
		first := writeReport(t, splitRun(1, 2), "1.json")
		viper.Set(key, value)

		_, _, err := report.Merge([]string{first, writeReport(t, splitRun(2, 2), "2.json")})

		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("want %s named, got %v", key, err)
		}
	}
}

func TestMergeRefusesAShardWithoutABaseline(t *testing.T) {
	defer viper.Reset()
	path := filepath.Join(t.TempDir(), "1.json")
	viper.Set(configuration.UnleashOutputKey, path)
	_ = report.BaselineFailed(splitRun(1, 1), errors.New("exit status 1"))

	_, _, err := report.Merge([]string{path})

	if err == nil || !strings.Contains(err.Error(), "unmutated tests failed: exit status 1") {
		t.Errorf("want the failed baseline named, got %v", err)
	}
}

func TestMergeRefusesAMutantItDoesNotKnow(t *testing.T) {
	defer viper.Reset()
	for old, unknown := range map[string]string{`"KILLED"`: `"EATEN"`, `"CONDITIONALS_NEGATION"`: `"NEWER_TYPE"`} {
		path := writeReport(t, splitRun(1, 1), "1.json")
		data, err := os.ReadFile(path) //nolint:gosec // the test's own output
		if err != nil {
			t.Fatal(err)
		}
		//nolint:gosec // the test's own output
		if err := os.WriteFile(path, bytes.Replace(data, []byte(old), []byte(unknown), 1), 0o600); err != nil {
			t.Fatal(err)
		}

		_, _, err = report.Merge([]string{path})

		if err == nil || !strings.Contains(err.Error(), unknown) {
			t.Errorf("want %s refused, got %v", unknown, err)
		}
	}
}

func TestReportSaysWhichShardItIs(t *testing.T) {
	defer viper.Reset()
	got, err := reportJSON(t, splitRun(2, 3))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(&internal.Shard{Index: 2, Count: 3, MutantsDigest: "digest"}, got.Shard); diff != "" {
		t.Error(diff)
	}

	whole, _ := reportJSON(t, splitRun(0, 0))
	data, _ := json.Marshal(whole)
	if bytes.Contains(data, []byte(`"shard"`)) {
		t.Error("want no shard on a run that is not split")
	}
}
