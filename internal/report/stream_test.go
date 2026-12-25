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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

func TestOutputFormat(t *testing.T) {
	tests := []struct {
		name, output, format, want, wantErr string
	}{
		{name: "JSON by default", output: "report.json", want: "json"},
		{name: "any other extension is JSON", output: "report.out", want: "json"},
		{name: "stdout is JSON", output: report.Stdout, want: "json"},
		{name: "the extension selects JSON Lines", output: "dir/report.jsonl", want: "jsonl"},
		{name: "the flag selects JSON Lines on stdout", output: report.Stdout, format: "jsonl", want: "jsonl"},
		{name: "the flag wins over the extension", output: "report.jsonl", format: "json", want: "json"},
		{name: "the extension selects HTML", output: "report.html", want: "html"},
		{name: "so does its short form", output: "report.htm", want: "html"},
		{name: "the flag selects HTML", output: report.Stdout, format: "html", want: "html"},
		{name: "the extension selects SARIF", output: "report.sarif", want: "sarif"},
		{name: "the flag selects SARIF", output: report.Stdout, format: "sarif", want: "sarif"},
		{name: "the flag selects mutation-testing-elements", output: "report.json", format: "elements", want: "elements"},
		{name: "an unknown format", output: "report.json", format: "xml", wantErr: `--output-format: unknown format "xml", want json, jsonl, elements, html or sarif`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer viper.Reset()
			viper.Set(configuration.UnleashOutputKey, tt.output)
			viper.Set(configuration.UnleashOutputFormatKey, tt.format)

			got, err := report.OutputFormat()

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("want an error with %q, got %v", tt.wantErr, err)
				}

				return
			}
			if err != nil || got != tt.want {
				t.Errorf("want %s, got %s and %v", tt.want, got, err)
			}
		})
	}
}

func openStream(t *testing.T, output, format string) *report.Stream {
	t.Helper()
	t.Chdir(t.TempDir()) // for a relative output, which a broken Stream may write
	viper.Set(configuration.UnleashOutputKey, output)
	viper.Set(configuration.UnleashOutputFormatKey, format)
	s, err := report.NewStream()
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// lines decodes each line on its own, as a reader of JSON Lines does.
func lines(t *testing.T, out string) []map[string]any {
	t.Helper()
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("want every line ended, got %q", out)
	}
	var got []map[string]any
	for l := range strings.Lines(out) {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("want a JSON object on each line, got %q: %v", l, err)
		}
		got = append(got, m)
	}

	return got
}

// An orchestrator acts on a mutant before the run ends, so its line is there
// as soon as it is judged.
func TestStreamWritesEachMutantAsItFinishesAndThenTheRun(t *testing.T) {
	defer viper.Reset()
	out := &bytes.Buffer{}
	defer report.SetStdout(out)()
	stream := openStream(t, report.Stdout, "jsonl")
	killed := stubMutant{id: "a.go:F:CONDITIONALS_NEGATION#1", status: mutator.Killed, mutantType: mutator.ConditionalsNegation, position: newPosition("a.go", 10, 3)}
	lived := stubMutant{id: "b.go:G:ARITHMETIC_BASE#1", status: mutator.Lived, mutantType: mutator.ArithmeticBase, position: newPosition("b.go", 20, 8)}

	stream.Mutant(killed)
	first := lines(t, out.String())
	if len(first) != 1 {
		t.Fatalf("want the first mutant written before the run ends, got %d lines", len(first))
	}
	stream.Mutant(lived)
	results := report.Results{Module: "example.com", Mutants: []mutator.Mutator{killed, lived}, Stream: stream}
	if _, err := doLogged(t, results); err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Errorf("want nothing to close on stdout, got %v", err)
	}

	got := lines(t, out.String())
	if len(got) != 3 {
		t.Fatalf("want two mutants and the run, got %d lines", len(got))
	}
	for i, want := range []map[string]any{
		{"event": "mutant", "file_name": "a.go", "id": killed.id, "status": "KILLED", "type": "CONDITIONALS_NEGATION", "line": float64(3)},
		{"event": "mutant", "file_name": "b.go", "id": lived.id, "status": "LIVED", "type": "ARITHMETIC_BASE", "line": float64(8)},
		{"event": "run", "go_module": "example.com", "mutants_killed": float64(1), "mutants_lived": float64(1), "schema_version": float64(internal.SchemaVersion)},
	} {
		for k, v := range want {
			if diff := cmp.Diff(v, got[i][k]); diff != "" {
				t.Errorf("line %d, %s: %s", i+1, k, diff)
			}
		}
	}
	if _, ok := got[2]["files"]; ok {
		t.Error("want no files on the run's line: its mutants have their own")
	}
	if v, ok := got[2]["verdict"].(map[string]any); !ok || v["pass"] != true {
		t.Errorf("want the verdict on the run's line, got %v", got[2]["verdict"])
	}
}

func TestStreamToAFileReplacesWhatItHeld(t *testing.T) {
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.jsonl")
	if err := os.WriteFile(output, []byte("an older and much longer report\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stream := openStream(t, output, "")
	stream.Mutant(stubMutant{status: mutator.Lived, position: fakePosition})
	if _, err := doLogged(t, report.Results{Stream: stream}); err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); !errors.Is(err, os.ErrClosed) {
		t.Errorf("want the report to have closed the file, got %v", err)
	}

	data, err := os.ReadFile(output) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}
	if got := lines(t, string(data)); len(got) != 2 {
		t.Errorf("want the mutant and the run, got %s", data)
	}
}

func TestStreamIsOnlyForJSONLines(t *testing.T) {
	defer viper.Reset()
	for _, tt := range []struct{ output, format string }{{"", "jsonl"}, {"report.json", ""}, {report.Stdout, "json"}} {
		s := openStream(t, tt.output, tt.format)
		if s != nil {
			t.Errorf("%+v: want no stream", tt)
		}
		// A run without one calls it all the same.
		s.Mutant(stubMutant{})
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
}

// A missing report means that the run failed, so there is no file until there
// is a line to write.
func TestStreamOpensItsFileForTheFirstLine(t *testing.T) {
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.jsonl")
	stream := openStream(t, output, "")

	if err := stream.Close(); err != nil {
		t.Errorf("want nothing to close yet, got %v", err)
	}
	if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("want no file yet, got %v", err)
	}
	stream.Mutant(stubMutant{status: mutator.Lived, position: fakePosition})
	if _, err := os.Stat(output); err != nil {
		t.Errorf("want the file with its first line, got %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Error(err)
	}
}

func TestStreamFailsTheRunWhenItsFileCannotBeOpened(t *testing.T) {
	defer viper.Reset()
	stream := openStream(t, filepath.Join(t.TempDir(), "no", "report.jsonl"), "")
	stream.Mutant(stubMutant{status: mutator.Lived, position: fakePosition})

	if _, err := doLogged(t, report.Results{Stream: stream}); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "--output") {
		t.Errorf("want the --output error, got %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Errorf("want nothing to close, got %v", err)
	}
}

func TestNewStreamRefusesAnUnknownFormat(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashOutputKey, "report.jsonl")
	viper.Set(configuration.UnleashOutputFormatKey, "xml")
	if _, err := report.NewStream(); err == nil || !strings.Contains(err.Error(), "--output-format") {
		t.Errorf("want the format refused, got %v", err)
	}
}

type failOnce struct {
	bytes.Buffer
	failed bool
}

func (w *failOnce) Write(p []byte) (int, error) {
	if !w.failed {
		w.failed = true

		return 0, errors.New("disk full")
	}

	return w.Buffer.Write(p)
}

// A report missing a mutant must not end as if it were whole.
func TestStreamFailsTheRunWhenALineCannotBeWritten(t *testing.T) {
	defer viper.Reset()
	out := &failOnce{}
	defer report.SetStdout(out)()
	stream := openStream(t, report.Stdout, "jsonl")
	stream.Mutant(stubMutant{status: mutator.Lived, position: fakePosition})

	_, err := doLogged(t, report.Results{Stream: stream})

	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("want the write error, got %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("want nothing after the line that failed, got %s", out)
	}
}

type failOnClose struct{ bytes.Buffer }

func (*failOnClose) Close() error { return errors.New("quota exceeded") }

// Some file systems only say on close that a write failed.
func TestStreamFailsTheRunWhenItsFileCannotBeClosed(t *testing.T) {
	stream := report.NewStreamTo(&failOnClose{})
	defer viper.Reset()
	viper.Set(configuration.UnleashOutputKey, "report.jsonl")

	_, err := doLogged(t, report.Results{Stream: stream})

	if err == nil || !strings.Contains(err.Error(), "--output") || !strings.Contains(err.Error(), "quota exceeded") {
		t.Errorf("want the close error, got %v", err)
	}
}

func TestReportSaysWhetherTheBaselinePassed(t *testing.T) {
	defer viper.Reset()
	got, err := reportJSON(t, ciOutputResults())
	if err != nil {
		t.Fatal(err)
	}
	if want := (internal.Baseline{Status: "passed"}); got.Baseline != want || !got.BaselineVerified {
		t.Errorf("want %+v and verified, got %+v and %t", want, got.Baseline, got.BaselineVerified)
	}

	results := ciOutputResults()
	results.BaselineUnverified = "no fingerprint"
	got, err = reportJSON(t, results)
	if err != nil {
		t.Fatal(err)
	}
	if want := (internal.Baseline{Status: "not_verified", Reason: "no fingerprint"}); got.Baseline != want || got.BaselineVerified {
		t.Errorf("want %+v and not verified, got %+v and %t", want, got.Baseline, got.BaselineVerified)
	}
}

func TestBaselineFailedWritesAReportThatDoesNotPass(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashOutputKey, report.Stdout)
	out := &bytes.Buffer{}
	defer report.SetStdout(out)()
	cause := errors.New("exit status 1")

	if err := report.BaselineFailed(report.Results{Module: "example.com"}, cause); !errors.Is(err, cause) {
		t.Errorf("want the cause back, got %v", err)
	}

	var got internal.OutputResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if want := (internal.Baseline{Status: "failed", Reason: "exit status 1"}); got.Baseline != want || got.BaselineVerified {
		t.Errorf("want %+v and not verified, got %+v and %t", want, got.Baseline, got.BaselineVerified)
	}
	if diff := cmp.Diff(&internal.Verdict{ExitCode: 1, Reasons: []string{"exit status 1"}}, got.Verdict); diff != "" {
		t.Error(diff)
	}

	defer report.SetStdout(failingWriter{})()
	err := report.BaselineFailed(report.Results{}, cause)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "closed pipe") {
		t.Errorf("want the cause and the write error, got %v", err)
	}
}

func TestReportCarriesEachPackagesTimeout(t *testing.T) {
	defer viper.Reset()
	results := ciOutputResults()
	results.PackageTimeouts = map[string]time.Duration{"example.com/a": 90 * time.Second, "example.com/b": 1500 * time.Millisecond}

	got, err := reportJSON(t, results)
	if err != nil {
		t.Fatal(err)
	}

	if diff := cmp.Diff(map[string]float64{"example.com/a": 90, "example.com/b": 1.5}, got.PackageTimeouts); diff != "" {
		t.Error(diff)
	}
}
