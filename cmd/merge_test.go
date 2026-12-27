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
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
)

type judgedReport struct {
	Shard       *struct{ Index, Count int } `json:"shard"`
	Verdict     *struct{ Pass bool }        `json:"verdict"`
	Config      map[string]any              `json:"config"`
	Environment map[string]string           `json:"environment"`
	scores
	Files []struct {
		Name      string `json:"file_name"`
		Mutations []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"mutations"`
	} `json:"files"`
}

// scores are the statistics of a report.
type scores struct {
	Efficacy     float64        `json:"test_efficacy"`
	Coverage     float64        `json:"mutations_coverage"`
	Total        int            `json:"mutants_total"`
	Killed       int            `json:"mutants_killed"`
	Lived        int            `json:"mutants_lived"`
	NotViable    int            `json:"mutants_not_viable"`
	NotCovered   int            `json:"mutants_not_covered"`
	Equivalent   int            `json:"mutants_equivalent"`
	TimedOut     int            `json:"mutants_timed_out"`
	RunTimedOut  int            `json:"mutants_run_timed_out"`
	Errored      int            `json:"mutants_errored"`
	Flaky        int            `json:"mutants_flaky"`
	Skipped      int            `json:"mutants_skipped"`
	Runnable     int            `json:"mutants_runnable"`
	MutatorStats map[string]int `json:"mutator_statistics"`
}

// verdicts are the mutants of the report at path with their statuses, sorted.
func (r judgedReport) verdicts() []string {
	var out []string
	for _, f := range r.Files {
		for _, m := range f.Mutations {
			out = append(out, m.ID+" "+m.Status)
		}
	}
	slices.Sort(out)

	return out
}

func readReport(t *testing.T, path string) judgedReport {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}
	var r judgedReport
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}

	return r
}

// gremlins runs the command line args as the binary does, and returns what it
// logged.
func gremlins(t *testing.T, args ...string) (string, error) {
	t.Helper()

	// Away from this module's own configuration file.
	return gremlinsIn(t, t.TempDir(), args...)
}

// gremlinsIn runs the command in dir, whose .gremlins.yaml it reads. A test
// must not pass --config: cobra keeps the hook that reads the file, so every
// later command of the test binary exits once the file is gone.
func gremlinsIn(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	// Gathering coverage changes directory too, which the test's end undoes.
	t.Chdir(dir)
	out := &bytes.Buffer{}
	log.Init(out, out)
	defer log.Reset()
	err := execute(context.Background(), "1.2.3", args)

	return out.String(), err
}

func exitCode(err error) int {
	var exitErr *execution.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}

	return 0
}

// A split run must end as the run would have without --shard, though its merge
// has only the reports.
func TestShardsMergeIntoTheWholeRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := rerunModule(t)
	if err := os.RemoveAll(filepath.Join(root, "calc", "sub")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	unleash := func(name string, args ...string) (string, error) {
		output := filepath.Join(dir, name)
		_, err := gremlins(t, append([]string{"unleash", root, "--threshold-efficacy", "90", "-o", output}, args...)...)

		return output, err
	}

	sarif := func(name string) string { return filepath.Join(dir, name+".sarif") }
	whole, wholeErr := unleash("whole.json", "-o", sarif("whole"))
	if exitCode(wholeErr) != 10 {
		t.Fatalf("want the whole run below its threshold, got %v", wholeErr)
	}
	args := []string{"merge", "-o", filepath.Join(dir, "merged.json"), "-o", sarif("merged")}
	lines := []string{"merge", "-o", sarif("lines")}
	for i := range 2 {
		jsonl := filepath.Join(dir, fmt.Sprintf("%d.jsonl", i+1))
		output, err := unleash(fmt.Sprintf("%d.json", i+1), "-o", jsonl, "--shard", fmt.Sprintf("%d/2", i+1))
		if err != nil {
			t.Fatalf("want the shard to pass, got %v", err)
		}
		r := readReport(t, output)
		if r.Shard == nil || r.Shard.Index != i+1 || r.Shard.Count != 2 || r.Verdict != nil {
			t.Errorf("want the report of shard %d/2 with no verdict, got %+v", i+1, r)
		}
		if r.Total == 0 {
			t.Errorf("want shard %d/2 to hold mutants", i+1)
		}
		args, lines = append(args, output), append(lines, jsonl)
	}

	out, err := gremlins(t, args...)

	if exitCode(err) != 10 {
		t.Errorf("want the merge below the threshold, got %v", err)
	}
	merged := readReport(t, filepath.Join(dir, "merged.json"))
	unsplit := readReport(t, whole)
	if want, got := unsplit.verdicts(), merged.verdicts(); len(want) == 0 || !slices.Equal(want, got) {
		t.Errorf("want the mutants of the whole run\n%q\ngot\n%q", want, got)
	}
	if !reflect.DeepEqual(unsplit.scores, merged.scores) || merged.Killed == 0 || merged.Lived == 0 {
		t.Errorf("want the statistics of the whole run\n%+v\ngot\n%+v", unsplit.scores, merged.scores)
	}
	if merged.Environment["os"] != runtime.GOOS || !reflect.DeepEqual(unsplit.Environment, merged.Environment) {
		t.Errorf("want the environment of the whole run, got %v and %v", unsplit.Environment, merged.Environment)
	}
	if merged.Shard != nil || merged.Verdict == nil || merged.Verdict.Pass || merged.Config[configuration.UnleashShardKey] != "" {
		t.Errorf("want a failed run that is no shard, got %+v", merged)
	}
	if !reflect.DeepEqual(merged.Config[configuration.UnleashOutputKey], []any{"json=" + filepath.Join(dir, "merged.json"), "sarif=" + sarif("merged")}) {
		t.Errorf("want the merge's own outputs, got %v", merged.Config[configuration.UnleashOutputKey])
	}
	if !strings.Contains(out, "LIVED CONDITIONALS_BOUNDARY at calc/calc.go:4:7") || !strings.Contains(out, "Test efficacy:") {
		t.Errorf("want the mutants and the summary, got:\n%s", out)
	}

	if _, err := gremlins(t, lines...); exitCode(err) != 10 {
		t.Errorf("want the merge of the JSON Lines below the threshold, got %v", err)
	}
	want := readFile(t, sarif("whole"))
	if !strings.Contains(want, `"ruleId":"CONDITIONALS_BOUNDARY"`) {
		t.Fatalf("want a survivor in the SARIF report, got %s", want)
	}
	for _, name := range []string{"merged", "lines"} {
		if got := readFile(t, sarif(name)); got != want {
			t.Errorf("%s: want the SARIF report of the whole run\n%s\ngot\n%s", name, want, got)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// A deleted test leaves every mutant where it was, so only the hash of the code
// tells the old report from the new ones.
func TestMergeRefusesAShardOfOlderTests(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := rerunModule(t)
	if err := os.RemoveAll(filepath.Join(root, "calc", "sub")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	args := []string{"merge"}
	for _, share := range []string{"1/2", "2/2"} {
		output := filepath.Join(dir, share[:1]+".json")
		if _, err := gremlins(t, "unleash", filepath.Join(root, "calc"), "--shard", share, "-o", output); err != nil {
			t.Fatal(err)
		}
		args = append(args, output)
		if err := os.Remove(filepath.Join(root, "other", "other_test.go")); err != nil && share == "1/2" {
			t.Fatal(err)
		}
	}

	_, err := gremlins(t, args...)

	if err == nil || !strings.Contains(err.Error(), "the module's code") {
		t.Errorf("want the shards of different code refused, got %v", err)
	}
}

func TestUnleashRefusesAShardNobodyCanMerge(t *testing.T) {
	tests := map[string]struct {
		want string
		args []string
	}{
		"not a shard":   {args: []string{"--shard", "3/2", "-o", "r.json"}, want: `--shard: "3/2" is not a shard`},
		"no report":     {args: []string{"--shard", "1/2"}, want: "--shard needs --output"},
		"a page":        {args: []string{"--shard", "1/2", "-o", "r.html"}, want: "can't write html"},
		"one of two":    {args: []string{"--shard", "1/2", "-o", "r.json", "-o", "m.sarif"}, want: "give -o mutants.sarif to 'gremlins merge'"},
		"with --mutant": {args: []string{"--shard", "1/2", "-o", "r.json", "--mutant", "a.go:F:X#1"}, want: "--shard cannot split the mutants --mutant picks"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := gremlins(t, append([]string{"unleash", t.TempDir()}, tt.args...)...)

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want %q, got %v", tt.want, err)
			}
		})
	}
}

// A dry run only lists its share, so it needs no report.
func TestShardedDryRunNeedsNoOutput(t *testing.T) {
	_, err := gremlins(t, "unleash", t.TempDir(), "--shard", "1/2", "--dry-run")

	if err == nil || !strings.Contains(err.Error(), "not in a Go module") {
		t.Errorf("want the shard accepted, got %v", err)
	}
}

// shardFile writes a report of the only shard of a run, with one LIVED mutant
// and the settings given, and returns its path.
func shardFile(t *testing.T, settings string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "1.json")
	content := `{"schema_version": 1, "go_module": "example.com", "shard": {"index": 1, "count": 1}, "config": {` + settings + `},
		"files": [{"file_name": "a.go", "mutations": [
			{"id": "a.go:F:ARITHMETIC_BASE#1", "type": "ARITHMETIC_BASE", "status": "LIVED", "line": 3, "column": 4}]}]}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestMergeWritesItsOutputs(t *testing.T) {
	report := shardFile(t, `"unleash.output": ["json=/nowhere/1.json"], "unleash.ci-output": "/nowhere/ci", "silent": true`)
	dir := t.TempDir()
	jsonl, ci := filepath.Join(dir, "merged.jsonl"), filepath.Join(dir, "ci")

	out, err := gremlins(t, "merge", report, "-o", jsonl, "--ci-output", ci)
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(jsonl) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}
	mutant, run, _ := strings.Cut(string(data), "\n")
	if !strings.Contains(mutant, `"id":"a.go:F:ARITHMETIC_BASE#1"`) || !strings.Contains(run, `"event":"run"`) {
		t.Errorf("want the mutant and the run, got %s", data)
	}
	if data, _ := os.ReadFile(ci); !strings.Contains(string(data), "mutants-lived=1\n") { //nolint:gosec // the test's own output
		t.Errorf("want the CI output, got %q", data)
	}
	if !strings.Contains(out, "LIVED") {
		t.Errorf("want --silent to be the merge's own, got %q", out)
	}
	if out, _ := gremlins(t, "merge", report, "--silent"); out != "" {
		t.Errorf("want a silent merge, got %q", out)
	}
}

// A workflow uploads the file it finds, so a refused merge must not leave one.
func TestMergeWithoutASARIFResultLeavesNoReport(t *testing.T) {
	stale := filepath.Join(t.TempDir(), "m.sarif")
	if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := gremlins(t, "merge", shardFile(t, ""), "-o", stale)

	if err == nil || !strings.Contains(err.Error(), "no SARIF result for the LIVED mutant a.go:F:ARITHMETIC_BASE#1") {
		t.Errorf("want the mutant named, got %v", err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("want the earlier report removed")
	}
}

func TestARefusedMergeLeavesNoEarlierReport(t *testing.T) {
	merged := shardFile(t, "")
	for name, tt := range map[string]struct{ output, want string }{
		"a page":                  {output: filepath.Join(t.TempDir(), "m.html"), want: "don't hold the replacement of every mutant"},
		"an output it would read": {output: merged, want: "is also one of the reports to merge"},
	} {
		t.Run(name, func(t *testing.T) {
			stale := filepath.Join(t.TempDir(), "m.sarif")
			if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}

			_, err := gremlins(t, "merge", merged, "-o", stale, "-o", tt.output)

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want %q, got %v", tt.want, err)
			}
			if _, err := os.Stat(stale); err == nil {
				t.Error("want the earlier report removed")
			}
			if _, err := os.Stat(merged); err != nil {
				t.Errorf("want the report to merge kept, got %v", err)
			}
		})
	}
}

func TestMergeWritesSeveralOutputs(t *testing.T) {
	dir := t.TempDir()
	outputs := []string{filepath.Join(dir, "m.json"), filepath.Join(dir, "m.jsonl")}

	if _, err := gremlins(t, "merge", shardFile(t, ""), "-o", outputs[0], "-o", outputs[1]); err != nil {
		t.Fatal(err)
	}

	for _, path := range outputs {
		data, err := os.ReadFile(path) //nolint:gosec // the test's own output
		if err != nil || !strings.Contains(string(data), "a.go:F:ARITHMETIC_BASE#1") {
			t.Errorf("want the mutant in %s, got %v and %q", path, err, data)
		}
	}
}

func TestMergeKeepsStdoutForTheReport(t *testing.T) {
	report := shardFile(t, "")
	t.Chdir(t.TempDir())
	viper.Reset()
	t.Cleanup(viper.Reset)
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	log.Init(out, errOut)
	defer log.Reset()
	if err := runMerge([]string{report}, mergeOutput{outputs: []string{"m.json", "-"}}); err != nil {
		t.Fatal(err)
	}

	if out.Len() != 0 || !strings.Contains(errOut.String(), "LIVED") {
		t.Errorf("want the log on the standard error, got %q and %q", out, errOut)
	}
}

// Both outputs may go in directories that don't exist yet.
func TestMergeMakesTheDirectoriesOfItsOutputs(t *testing.T) {
	dir := t.TempDir()
	output, ci := filepath.Join(dir, "out", "r.json"), filepath.Join(dir, "ci", "out.txt")

	if _, err := gremlins(t, "merge", shardFile(t, ""), "-o", output, "--ci-output", ci); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{output, ci} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("want %s written, got %v", path, err)
		}
	}
}

// A link to a file that cannot be made only fails once the report is written.
func TestMergeFailsWhenItCannotWriteTheReport(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "r.jsonl")
	if err := os.Symlink(filepath.Join(dir, "no", "r.jsonl"), link); err != nil {
		t.Skipf("cannot make a link here: %v", err)
	}

	_, err := gremlins(t, "merge", shardFile(t, ""), "-o", link)

	if err == nil || !strings.Contains(err.Error(), "impossible to write the --output report") {
		t.Errorf("want an error writing the report, got %v", err)
	}
}

func TestMergeFails(t *testing.T) {
	report := shardFile(t, `"unleash.fail-on": "nonsense"`)
	dir := t.TempDir()
	stale := filepath.Join(dir, "stale.json")
	if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		want string
		args []string
	}{
		"no report":                     {want: "requires at least 1 arg"},
		"an unknown type":               {args: []string{report, "-o", "xml=r.json"}, want: `unknown type "xml"`},
		"a page":                        {args: []string{report, "-o", filepath.Join(dir, "r.html")}, want: "don't hold the replacement of every mutant"},
		"an output it would read":       {args: []string{report, "-o", report}, want: "is also one of the reports to merge"},
		"a second output it would read": {args: []string{report, "-o", "new.json", "-o", report}, want: "is also one of the reports to merge"},
		"a directory as its output":     {args: []string{report, "-o", dir}, want: "is a directory"},
		"a report it cannot read":       {args: []string{filepath.Join(dir, "missing.json"), "-o", stale}, want: "missing.json"},
		"a setting that means nothing":  {args: []string{report}, want: "--fail-on: unknown status"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := gremlins(t, append([]string{"merge"}, tt.args...)...)

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want %q, got %v", tt.want, err)
			}
		})
	}
	if _, err := os.Stat(stale); err == nil {
		t.Error("want no earlier report left by a merge that failed")
	}
	if _, err := os.Stat(report); err != nil {
		t.Errorf("want the report to merge kept, got %v", err)
	}
}
