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
	"errors"
	"io"
	"io/fs"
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
)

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
