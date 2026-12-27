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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

// Whoever reads the report relies on its fields, their order and which of them
// are left out when they are 0, so a change of any byte is deliberate.
func TestReportJSONBytes(t *testing.T) {
	testCases := map[string][]mutator.Mutator{
		"every_type_and_status": mutantsOfEveryTypeAndStatus(),
		"no_mutants":            nil,
	}
	for name, mutants := range testCases {
		t.Run(name, func(t *testing.T) {
			golden := "testdata/json_bytes_" + name + ".json"
			want, err := os.ReadFile(golden) //nolint:gosec // the test's own files
			if err != nil {
				t.Fatal(err)
			}

			got := reportBytes(t, report.Results{Module: "example.com", Mutants: mutants, Elapsed: time.Minute, Timeout: time.Second})

			// Git may check the file out with CRLF.
			if want = bytes.TrimSpace(want); !bytes.Equal(got, want) {
				t.Errorf("the report changed; if that is meant, put this in %s:\n%s", golden, got)
			}
		})
	}
}

// mutantsOfEveryTypeAndStatus holds the first type and the first status once,
// the second twice and so on, so that two swapped counts can't look right.
func mutantsOfEveryTypeAndStatus() []mutator.Mutator {
	var mutants []mutator.Mutator
	for i, mt := range mutator.Types {
		for range i + 1 {
			mutants = append(mutants, stubMutant{status: mutator.Killed, mutantType: mt, position: fakePosition})
		}
	}
	for i, st := range mutator.Statuses {
		for range i + 1 {
			mutants = append(mutants, stubMutant{status: st, mutantType: mutator.ArithmeticBase, position: fakePosition})
		}
	}

	return mutants
}

// reportBytes is the JSON report of results without its config, which holds
// every setting there is; TestReportCarriesTheRunsInputs checks it.
func reportBytes(t *testing.T, results report.Results) []byte {
	t.Helper()
	defer viper.Reset()
	viper.Set(configuration.UnleashOutputKey, report.Stdout)
	out := &bytes.Buffer{}
	defer report.SetStdout(out)()
	if _, err := doLogged(t, results); err != nil {
		t.Fatal(err)
	}

	var parts struct {
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(out.Bytes(), &parts); err != nil {
		t.Fatal(err)
	}

	return bytes.TrimSpace(bytes.Replace(out.Bytes(), parts.Config, []byte("{}"), 1))
}

// The other outputs name each count too.
func TestReportNamesEveryCount(t *testing.T) {
	defer viper.Reset()
	path := filepath.Join(t.TempDir(), "ci")
	viper.Set(configuration.UnleashCIOutputKey, path)

	gotLog, err := doLogged(t, report.Results{Mutants: mutantsOfEveryTypeAndStatus(), Elapsed: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	gotCI, err := os.ReadFile(path) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}

	wantLog := "\n" +
		"Mutation testing completed in 1 minute\n" +
		"Killed: 83, Lived: 4, Not covered: 1\n" +
		"Timed out: 7, Run timed out: 9, Not viable: 6, Skipped: 3, Errored: 8, Flaky: 10, Equivalent: 11\n" +
		"Test efficacy: 95.40% (83/87)\n" +
		"Mutator coverage: 98.99% (98/99)\n"
	if diff := cmp.Diff(wantLog, gotLog); diff != "" {
		t.Errorf("log mismatch (-want +got):\n%s", diff)
	}
	wantCI := "test-efficacy=95.40\n" +
		"mutations-coverage=98.99\n" +
		"mutants-total=144\n" +
		"mutants-killed=83\n" +
		"mutants-lived=4\n" +
		"mutants-not-covered=1\n" +
		"mutants-not-viable=6\n" +
		"mutants-timed-out=7\n" +
		"mutants-run-timed-out=9\n" +
		"mutants-errored=8\n" +
		"mutants-flaky=10\n" +
		"mutants-equivalent=11\n" +
		"mutants-skipped=3\n" +
		"mutants-runnable=2\n"
	if diff := cmp.Diff(wantCI, string(gotCI)); diff != "" {
		t.Errorf("--ci-output mismatch (-want +got):\n%s", diff)
	}
}
