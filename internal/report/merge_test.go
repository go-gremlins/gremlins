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
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
			outcome: mutator.Outcome{Reason: mutator.ReasonNoDifference},
		},
		stubMutant{
			id: "calc/b.go:G:ARITHMETIC_BASE#1", pkg: "example.com/calc", function: "G",
			status: mutator.NotCovered, mutantType: mutator.ArithmeticBase, position: newPosition("b.go", 5, 9),
			coverageReason: "outside a function body",
		},
	}
}

// environment is that of splitRun, with a change.
func environment(change func(*report.Environment)) *report.Environment {
	e := &report.Environment{OS: "linux", Arch: "amd64", Go: "go1.27.5", Gremlins: "v0.11.0", CgoEnabled: "1"}
	change(e)

	return e
}

// splitRun is the run of splitMutants, or shard i of n of it with the i-th mutant.
func splitRun(i, n int) report.Results {
	r := report.Results{
		Module:          "example.com",
		Environment:     environment(func(*report.Environment) {}),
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
		r.Digest = "digest"
		r.Mutants = r.Mutants[i-1 : i]
	}

	return r
}

// writeReport writes the report of results to a new file named name, and
// fails unless the run passed.
func writeReport(t *testing.T, results report.Results, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	stream := openStream(t, path)
	for _, m := range results.Mutants {
		stream.Mutant(m)
	}
	results.Stream = stream
	if _, err := doLogged(t, results); err != nil {
		t.Fatalf("want the shard to pass, got %v", err)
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

			merged, settings, err := report.Merge(paths, nil)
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

	got, _, err := report.Merge([]string{writeReport(t, slow, "slow.json"), writeReport(t, fast, "fast.json")}, nil)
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
	merged, settings, err := report.Merge([]string{writeReport(t, splitRun(1, 2), "1.json"), writeReport(t, splitRun(2, 2), "2.json")}, nil)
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

	merged, _, err := report.Merge([]string{writeReport(t, results, "1.json")}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff([]string{"gone.go"}, merged.DiffUnmatched); diff != "" {
		t.Error(diff)
	}

	// An empty SARIF report would close every alert.
	output := filepath.Join(t.TempDir(), "m.sarif")
	viper.Set(configuration.UnleashOutputKey, output)
	_, _ = doLogged(t, merged)
	if _, err := os.Stat(output); err == nil {
		t.Error("want no SARIF report")
	}
}

func TestMergedMutantsAreLogged(t *testing.T) {
	defer viper.Reset()
	path := writeReport(t, func() report.Results {
		r := splitRun(0, 0)
		r.Shard = shard.Shard{Index: 1, Count: 1}

		return r
	}(), "1.json")
	merged, _, err := report.Merge([]string{path}, nil)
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
		"its tests ran this code, but only with values that give the same result either way\n",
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
		"other code":     {second(func(r *report.Results) { r.Digest = "other" }), "the module's code or the paths to test are not the same"},
		"another Go": {
			second(func(r *report.Results) {
				r.Environment = environment(func(e *report.Environment) { e.Go = "go1.26.1" })
			}),
			`one ran on linux/amd64 with go1.27.5, Gremlins v0.11.0, GOFLAGS="" and CGO_ENABLED=1, the other on linux/amd64 with go1.26.1,`,
		},
		"another GOFLAGS": {
			second(func(r *report.Results) {
				r.Environment = environment(func(e *report.Environment) { e.GoFlags = "-short" })
			}),
			`GOFLAGS="-short"`,
		},
		"another CGO_ENABLED": {
			second(func(r *report.Results) {
				r.Environment = environment(func(e *report.Environment) { e.CgoEnabled = "0" })
			}),
			"CGO_ENABLED=0",
		},
		"no environment": {second(func(r *report.Results) { r.Environment = nil }), "the other on an unknown system"},
		"a setting it does not know": {
			raw(`{"schema_version": 1, "shard": {"index": 2, "count": 2}, "config": {"unleash.newer": 1}}`), "the setting unleash.newer, which",
		},
		"another diff": {second(func(r *report.Results) { r.DiffBase = "HEAD" }), "--diff did not find the same changes"},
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

			_, _, err := report.Merge([]string{first(t), tt.second(t)}, nil)

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want an error with %q, got %v", tt.want, err)
			}
		})
	}
}

func TestSplitRunsRefuseTheFormatsTheyCannotWrite(t *testing.T) {
	const (
		onlyPart       = "a shard has only part of the results"
		noReplacements = "the shards' reports don't hold the replacement of every mutant: write json, jsonl or sarif, or run without --shard"
	)
	for format, want := range map[string]struct{ shard, merge string }{
		"json":  {},
		"jsonl": {},
		"sarif": {shard: "--output sarif=/r: " + onlyPart + ": write json, and give -o mutants.sarif to 'gremlins merge'"},
		"html": {
			shard: "--output html=/r: " + onlyPart + ", and 'gremlins merge' can't write html: write json, or run without --shard",
			merge: "--output html=/r: " + noReplacements,
		},
		"elements": {
			shard: "--output elements=/r: " + onlyPart + ", and 'gremlins merge' can't write elements: write json, or run without --shard",
			merge: "--output elements=/r: " + noReplacements,
		},
	} {
		outputs := []report.Output{{Format: "json", Path: "/r.json"}, {Format: format, Path: "/r"}}
		if got := errorText(report.CheckShardFormat(outputs)); got != want.shard {
			t.Errorf("%s from a shard: want %q, got %q", format, want.shard, got)
		}
		if got := errorText(report.CheckMergeFormat(outputs)); got != want.merge {
			t.Errorf("%s from a merge: want %q, got %q", format, want.merge, got)
		}
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

func TestMergeNamesTheMissingShards(t *testing.T) {
	defer viper.Reset()

	_, _, err := report.Merge([]string{writeReport(t, splitRun(2, 3), "2.json")}, nil)

	if err == nil || !strings.Contains(err.Error(), "missing the report of shard 1/3, 3/3") {
		t.Errorf("want the missing shards named, got %v", err)
	}
}

// Any setting can change a verdict, one that this test does not know included.
func TestMergeRefusesShardsWithOtherSettings(t *testing.T) {
	defer viper.Reset()
	machine := []string{
		configuration.GremlinsSilentKey, configuration.UnleashOutputKey,
		configuration.UnleashCIOutputKey, configuration.UnleashCoverageProfileKey, configuration.UnleashCoverageElapsedKey,
		configuration.UnleashCoverageProfileOutKey, configuration.UnleashWorkersKey, configuration.UnleashTestMapDirKey,
		configuration.UnleashTestMapWorkersKey, configuration.UnleashCacheDirKey, configuration.UnleashShardKey,
	}
	for key := range configuration.Effective() {
		t.Run(key, func(t *testing.T) {
			paths := make([]string, 0, 2)
			for i := range 2 {
				path := filepath.Join(t.TempDir(), "shard.json")
				content := fmt.Sprintf(`{"schema_version": 1, "shard": {"index": %d, "count": 2}, "config": {%q: "%d"}}`, i+1, key, i)
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
				paths = append(paths, path)
			}

			_, _, err := report.Merge(paths, nil)

			if slices.Contains(machine, key) {
				if err != nil {
					t.Errorf("want each machine to have its own, got %v", err)
				}

				return
			}
			if err == nil || !strings.Contains(err.Error(), key+` is "0" in one and "1" in the other`) {
				t.Errorf("want the setting named, got %v", err)
			}
		})
	}
}

// A setting only the second shard has must not go unseen.
func TestMergeRefusesASettingOnlyOneShardHas(t *testing.T) {
	defer viper.Reset()
	first := writeReport(t, splitRun(1, 2), "1.json")
	viper.Set(configuration.UnleashConfirmKillsKey, 2)

	_, _, err := report.Merge([]string{first, writeReport(t, splitRun(2, 2), "2.json")}, nil)

	if err == nil || !strings.Contains(err.Error(), configuration.UnleashConfirmKillsKey) {
		t.Errorf("want %s named, got %v", configuration.UnleashConfirmKillsKey, err)
	}
}

// After //line, a mutant's file name says nothing about its package.
func TestMergeHoldsPackagesWhoseFilesAreRenamedByLine(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashThresholdPackagesKey, map[string]any{"example.com/calc": map[string]any{"efficacy": 90}})
	results := splitRun(2, 2)
	m, _ := results.Mutants[0].(stubMutant)
	m.position = newPosition("/src/parser.y", 4, 12)
	results.Mutants = []mutator.Mutator{m}
	merged, settings, err := report.Merge([]string{writeReport(t, splitRun(1, 2), "1.json"), writeReport(t, results, "2.json")}, nil)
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

// Whoever reads only the verdict must not take a shard for a pass of the run.
func TestShardReportHasAVerdictOnlyWhenItFailed(t *testing.T) {
	defer viper.Reset()
	got, err := reportJSON(t, splitRun(1, 3))
	if err != nil {
		t.Fatal(err)
	}
	if got.Verdict != nil {
		t.Errorf("want no verdict, got %+v", got.Verdict)
	}

	results := splitRun(1, 3)
	results.DiffUnmatched = []string{"gone.go"}
	got, _ = reportJSON(t, results)
	if got.Verdict == nil || got.Verdict.Pass || got.Verdict.ExitCode != 20 {
		t.Errorf("want the verdict of a diff that matched no file, got %+v", got.Verdict)
	}
}

func TestMergeRefusesAShardWithoutABaseline(t *testing.T) {
	defer viper.Reset()
	path := filepath.Join(t.TempDir(), "1.json")
	viper.Set(configuration.UnleashOutputKey, path)
	_ = report.BaselineFailed(splitRun(1, 1), errors.New("exit status 1"))

	_, _, err := report.Merge([]string{path}, nil)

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

		_, _, err = report.Merge([]string{path}, nil)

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
	if s := got.Shard; s == nil || s.Index != 2 || s.Count != 3 || s.Digest != "digest" {
		t.Fatalf("want shard 2/3, got %+v", s)
	}
	if ids := slices.Collect(maps.Keys(got.Shard.SARIF)); !slices.Equal(ids, []string{"calc/a.go:F:ARITHMETIC_BASE#1"}) {
		t.Errorf("want the SARIF result of the survivor, got %q", ids)
	}

	whole, _ := reportJSON(t, splitRun(0, 0))
	data, _ := json.Marshal(whole)
	if bytes.Contains(data, []byte(`"shard"`)) {
		t.Error("want no shard on a run that is not split")
	}
}

// sarifSplit is a run with two survivors, or shard i of 2 of it. The second
// shard holds the first ID, so that merging must sort.
func sarifSplit(t *testing.T, i int) report.Results {
	t.Helper()
	repo := t.TempDir()
	root := filepath.Join(repo, "services", "api")
	for _, dir := range []string{filepath.Join(repo, ".git"), root} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	src := "package calc\n\nfunc F(s string, a int) bool { return s == \"é🐦\" && a >= 1 }\n"
	survivor := func(id, from, to string, old, now token.Token) mutator.Mutator {
		m := changing(src, from, to, stubMutant{
			id: id, status: mutator.Lived, mutantType: mutator.InvertLogical,
			position: token.Position{Filename: "a.go", Offset: strings.Index(src, from), Line: 3, Column: 1},
		})
		m.change.File, m.change.Old, m.change.New = "a.go", old, now

		return m
	}
	mutants := []mutator.Mutator{
		survivor("calc/a.go:F:INVERT_LOGICAL#2", "&&", "||", token.LAND, token.LOR),
		survivor("calc/a.go:F:INVERT_LOGICAL#1", ">=", ">", token.GEQ, token.GTR),
	}
	r := report.Results{Module: "example.com", Root: root, CallingDir: "calc", Mutants: mutants}
	if i > 0 {
		r.Shard, r.Digest, r.Mutants = shard.Shard{Index: i, Count: 2}, "digest", mutants[i-1:i]
	}

	return r
}

var sarifOutput = []report.Output{{Format: "sarif", Path: "/m.sarif"}}

func TestMergedSARIFIsThatOfTheWholeRun(t *testing.T) {
	for _, name := range []string{"report.json", "report.jsonl"} {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			merged, _, err := report.Merge([]string{
				writeReport(t, sarifSplit(t, 1), name), writeReport(t, sarifSplit(t, 2), name),
			}, sarifOutput)
			if err != nil {
				t.Fatal(err)
			}

			want, got := sarifRun(t, sarifSplit(t, 0)), sarifRun(t, merged)

			if results, _ := got["results"].([]any); len(results) != 2 {
				t.Errorf("want 2 results, got %v", results)
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("SARIF of the whole run (-want +merged):\n%s", diff)
			}
		})
	}
}

func TestMergedSARIFWithoutSurvivors(t *testing.T) {
	defer viper.Reset()
	merged, _, err := report.Merge([]string{writeReport(t, splitRun(1, 1), "1.json")}, sarifOutput)
	if err != nil {
		t.Fatal(err)
	}
	if results, ok := sarifRun(t, merged)["results"].([]any); !ok || len(results) != 0 {
		t.Errorf("want an empty results array, got %v", results)
	}
}

// Code scanning closes the alert of a survivor the report leaves out.
func TestMergeRefusesASurvivorWithoutItsSARIFResult(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.json")
	content := `{"schema_version": 1, "shard": {"index": 1, "count": 1}, "config": {}, "files": [{"file_name": "a.go", "mutations": [
		{"id": "a.go:F:ARITHMETIC_BASE#1", "type": "ARITHMETIC_BASE", "status": "LIVED"}]}]}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err := report.Merge([]string{path}, sarifOutput)
	if err == nil || !strings.Contains(err.Error(), "old.json: ") || !strings.Contains(err.Error(), "a.go:F:ARITHMETIC_BASE#1") {
		t.Errorf("want the report and the mutant named, got %v", err)
	}
	if _, _, err := report.Merge([]string{path}, nil); err != nil {
		t.Errorf("want the other formats merged, got %v", err)
	}
}
