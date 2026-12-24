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

package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

func TestGetTestArgs(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		buildTags         string
		testExecutionTime time.Duration
		testCPU           int
		integrationMode   bool
		pkg               string
		tests             []string
		want              []string
	}{
		"should_not_include_tags_flag_when_build_tags_are_empty": {
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_include_tags_flag_when_build_tags_are_set": {
			buildTags:         "tag1,tag2",
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-tags", "tag1,tag2", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_pass_the_run_bound_as_the_test_timeout": {
			testExecutionTime: 30 * time.Second,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "30s", "-failfast", "example.com/my/package"},
		},
		"should_not_include_cpu_flag_when_test_cpu_is_zero": {
			testExecutionTime: 10 * time.Second,
			testCPU:           0,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_include_cpu_flag_when_test_cpu_is_nonzero": {
			testExecutionTime: 10 * time.Second,
			testCPU:           4,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "-cpu", "4", "example.com/my/package"},
		},
		"should_use_package_path_when_integration_mode_is_disabled": {
			testExecutionTime: 10 * time.Second,
			integrationMode:   false,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
		"should_use_dot_dot_dot_path_when_integration_mode_is_enabled": {
			testExecutionTime: 10 * time.Second,
			integrationMode:   true,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "./..."},
		},
		"should_include_all_flags_when_all_options_are_configured": {
			buildTags:         "integration",
			testExecutionTime: 10 * time.Second,
			testCPU:           2,
			integrationMode:   true,
			pkg:               "example.com/my/package",
			want:              []string{"test", "-count=1", "-vet=off", "-tags", "integration", "-timeout", "10s", "-failfast", "-cpu", "2", "./..."},
		},
		"should_run_only_the_selected_tests_when_the_map_named_them": {
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			tests:             []string{"TestOne", "TestTwo"},
			want: []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast",
				"-run", "^(TestOne|TestTwo)$", "example.com/my/package"},
		},
		"should_run_the_whole_suite_when_no_test_was_selected": {
			testExecutionTime: 10 * time.Second,
			pkg:               "example.com/my/package",
			tests:             []string{},
			want:              []string{"test", "-count=1", "-vet=off", "-timeout", "10s", "-failfast", "example.com/my/package"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			sut := &mutantExecutor{
				buildTags:         tc.buildTags,
				testExecutionTime: tc.testExecutionTime,
				testCPU:           tc.testCPU,
				integrationMode:   tc.integrationMode,
			}

			if diff := cmp.Diff(tc.want, sut.getTestArgs("", testRun{pkgs: []string{tc.pkg}, tests: tc.tests})); diff != "" {
				t.Errorf("getTestArgs() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGetTestFailedStatus(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		exitCode    int
		buildFailed bool
		failedRun   bool
		want        mutator.Status
	}{
		"a test binary that ran and failed killed the mutant":  {exitCode: 1, failedRun: true, want: mutator.Killed},
		"a package that does not compile is not viable":        {exitCode: 1, buildFailed: true, want: mutator.NotViable},
		"a build failure outweighs a failed test binary":       {exitCode: 1, buildFailed: true, failedRun: true, want: mutator.NotViable},
		"exit 1 with no test binary that failed is no verdict": {exitCode: 1, want: mutator.Errored},
		"exit 2 is not viable":                                 {exitCode: 2, want: mutator.NotViable},
		"a signal-terminated run reached no verdict":           {exitCode: -1, failedRun: true, want: mutator.Errored},
		"any other code lives":                                 {exitCode: 3, failedRun: true, want: mutator.Lived},
		"exit 0 lives":                                         {exitCode: 0, want: mutator.Lived},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := getTestFailedStatus(tc.exitCode, tc.buildFailed, tc.failedRun); got != tc.want {
				t.Errorf("getTestFailedStatus(%d, %v, %v) = %s, want %s", tc.exitCode, tc.buildFailed, tc.failedRun, got, tc.want)
			}
		})
	}
}

// outputScannerCases are samples of go test output with the verdicts they
// must give, shared by TestOutputScanner and the scanner fuzz seeds.
var outputScannerCases = map[string]struct {
	output      string
	failedRun   bool
	buildFailed bool
	signalled   bool
	toolKilled  bool
	killedBy    []string
}{
	"a failing test": {
		output:    "--- FAIL: TestX (0.00s)\n    x_test.go:9: boom\nFAIL\nFAIL\texample.com/pkg\t0.005s\nFAIL\n",
		failedRun: true,
		killedBy:  []string{"example.com/pkg.TestX"},
	},
	"a failing subtest names its top-level test": {
		output: "--- FAIL: TestX (0.00s)\n    --- FAIL: TestX/case_1 (0.00s)\n        x_test.go:9: boom\n" +
			"FAIL\nFAIL\texample.com/pkg\t0.005s\nFAIL\n",
		failedRun: true,
		killedBy:  []string{"example.com/pkg.TestX"},
	},
	"failing tests in two packages": {
		output: "--- FAIL: TestX (0.00s)\nFAIL\nFAIL\texample.com/a\t0.005s\n" +
			"--- FAIL: TestY (0.00s)\n--- FAIL: TestZ (0.01s)\nFAIL\nFAIL\texample.com/b\t0.005s\nFAIL\n",
		failedRun: true,
		killedBy:  []string{"example.com/a.TestX", "example.com/b.TestY", "example.com/b.TestZ"},
	},
	"a test binary that exited 1 without output": {
		output:    "exit status 1\nFAIL\texample.com/pkg\t0.006s\nFAIL\n",
		failedRun: true,
	},
	"a panic": {
		output:    "panic: boom\n\ngoroutine 7 [running]:\nexit status 2\nFAIL\texample.com/pkg\t0.013s\nFAIL\n",
		failedRun: true,
	},
	"one failing package among several": {
		output:    "ok  \texample.com/a\t0.004s\n--- FAIL: TestX (0.00s)\nFAIL\nFAIL\texample.com/b\t0.005s\nFAIL\n",
		failedRun: true,
		killedBy:  []string{"example.com/b.TestX"},
	},
	"Windows line endings": {
		output:    "--- FAIL: TestX (0.00s)\r\nFAIL\r\nFAIL\texample.com/pkg\t0.005s\r\nFAIL\r\n",
		failedRun: true,
		killedBy:  []string{"example.com/pkg.TestX"},
	},
	"a test binary killed by a signal": {
		output:    "signal: killed\nFAIL\toomtest\t2.991s\nFAIL\n",
		signalled: true,
	},
	"a test binary that segfaulted": {
		output:    "signal: segmentation fault\nFAIL\texample.com/pkg\t0.004s\nFAIL\n",
		signalled: true,
	},
	"a signalled test binary, Windows line endings": {
		output:    "signal: killed\r\nFAIL\texample.com/pkg\t2.991s\r\nFAIL\r\n",
		signalled: true,
	},
	"a signalled package beside a failing one": {
		output: "signal: killed\nFAIL\texample.com/a\t2.991s\n--- FAIL: TestX (0.00s)\nFAIL\n" +
			"FAIL\texample.com/b\t0.005s\nFAIL\n",
		failedRun: true,
		signalled: true,
		killedBy:  []string{"example.com/b.TestX"},
	},
	"a test that failed before its binary was signalled": {
		output:    "--- FAIL: TestX (0.00s)\nsignal: killed\nFAIL\texample.com/pkg\t2.991s\nFAIL\n",
		signalled: true,
	},
	"a signal line that is not right before FAIL": {
		output:    "signal: killed\n--- FAIL: TestX (0.00s)\nFAIL\texample.com/pkg\t0.005s\nFAIL\n",
		failedRun: true,
		killedBy:  []string{"example.com/pkg.TestX"},
	},
	"a test that prints a signal line and passes": {
		output: "signal: killed\nok  \texample.com/pkg\t0.005s\n",
	},
	"a build failure": {
		output: "# example.com/pkg [example.com/pkg.test]\n./x.go:5:2: undefined: missing\n" +
			"FAIL\texample.com/pkg [build failed]\nFAIL\n",
		buildFailed: true,
	},
	"a compiler killed by a signal": {
		output: "example.com/pkg: /usr/local/go/pkg/tool/linux_amd64/compile: signal: killed\n" +
			"FAIL\texample.com/pkg [build failed]\nFAIL\n",
		buildFailed: true,
		toolKilled:  true,
	},
	"a linker that dumped core": {
		output: "example.com/pkg.test: /usr/local/go/pkg/tool/linux_amd64/link: signal: segmentation fault (core dumped)\n" +
			"FAIL\texample.com/pkg [build failed]\nFAIL\n",
		buildFailed: true,
		toolKilled:  true,
	},
	// A test's own output is indented; go's line for a build tool starts at column 0.
	"a failing test that reports a signalled subprocess, beside a build failure": {
		output: "# example.com/a\n./x.go:5:2: undefined: missing\nFAIL\texample.com/a [build failed]\n" +
			"--- FAIL: TestRun (0.01s)\n    x_test.go:12: run: signal: killed\nFAIL\nFAIL\texample.com/b\t0.012s\nFAIL\n",
		failedRun:   true,
		buildFailed: true,
		killedBy:    []string{"example.com/b.TestRun"},
	},
	"a compile error that mentions a signal": {
		output: "# example.com/pkg\n./x.go:5:2: undefined: signal\n./x.go:6:2: signal declared and not used\n" +
			"FAIL\texample.com/pkg [build failed]\nFAIL\n",
		buildFailed: true,
	},
	"a missing GOTMPDIR": {
		output: "go: creating work dir: stat /nonexistent: no such file or directory\n",
	},
	"a package that cannot be loaded": {
		output: "# example.com/pkg\nx.go:2:8: cannot find module providing package example.com/x\n" +
			"FAIL\texample.com/pkg [setup failed]\nFAIL\n",
	},
	"the final FAIL alone": {
		output: "FAIL\n",
	},
	"a FAIL line that does not end": {
		output: "FAIL\texample.com/pkg\t0.005s",
	},
}

// TestOutputScanner pins the evidence that classifies go test's exit 1: go's
// "FAIL\t<pkg>\t<seconds>s" line for a test binary that ran and failed, and
// its "FAIL\t<pkg> [build failed]" line for a package that does not compile,
// and a "signal: …" line right before the FAIL line for a signalled test binary.
func TestOutputScanner(t *testing.T) {
	t.Parallel()

	for name, tc := range outputScannerCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Every split point, as the pipe chunks wherever it likes.
			for i := 0; i <= len(tc.output); i++ {
				sut := &outputScanner{}
				mustWrite(t, sut, tc.output[:i])
				mustWrite(t, sut, tc.output[i:])
				if got := sut.sawFailedTestRun(); got != tc.failedRun {
					t.Fatalf("split at %d: sawFailedTestRun() = %v, want %v", i, got, tc.failedRun)
				}
				if got := sut.sawBuildFailure(); got != tc.buildFailed {
					t.Fatalf("split at %d: sawBuildFailure() = %v, want %v", i, got, tc.buildFailed)
				}
				if got := sut.sawSignalledTestBinary(); got != tc.signalled {
					t.Fatalf("split at %d: sawSignalledTestBinary() = %v, want %v", i, got, tc.signalled)
				}
				if got := sut.sawSignalledBuildTool(); got != tc.toolKilled {
					t.Fatalf("split at %d: sawSignalledBuildTool() = %v, want %v", i, got, tc.toolKilled)
				}
				if diff := cmp.Diff(tc.killedBy, sut.failedTests()); diff != "" {
					t.Fatalf("split at %d: failedTests() mismatch (-want +got):\n%s", i, diff)
				}
			}
		})
	}
}

// TestOutputScannerBoundsALine keeps a line to maxScannedLine bytes in all,
// across writes, and still reads a FAIL line exactly that long: only a longer
// one is cut, and a cut line is never evidence.
func TestOutputScannerBoundsALine(t *testing.T) {
	t.Parallel()

	t.Run("a long line is bounded and still ends", func(t *testing.T) {
		t.Parallel()
		sut := &outputScanner{}
		mustWrite(t, sut, strings.Repeat("x", 64*1024)+"\n")
		if len(sut.line) > maxScannedLine {
			t.Fatalf("kept %d bytes of a line, want at most %d", len(sut.line), maxScannedLine)
		}
		mustWrite(t, sut, "FAIL\texample.com/pkg\t0.005s\n")
		if !sut.sawFailedTestRun() {
			t.Fatal("a FAIL line after a long line went unnoticed")
		}
	})
	t.Run("pieces", func(t *testing.T) {
		t.Parallel()
		sut := &outputScanner{}
		mustWrite(t, sut, strings.Repeat("x", 10))
		mustWrite(t, sut, strings.Repeat("y", maxScannedLine)+"\n")
		if got := len(sut.outputHead()); got != maxScannedLine {
			t.Errorf("kept %d bytes of the line, want %d", got, maxScannedLine)
		}
	})
	t.Run("exactly the bound", func(t *testing.T) {
		t.Parallel()
		const head, tail = "FAIL\texample.com/", "\t0.005s"
		line := head + strings.Repeat("p", maxScannedLine-len(head)-len(tail)) + tail
		sut := &outputScanner{}
		mustWrite(t, sut, line+"\n")
		if !sut.sawFailedTestRun() {
			t.Errorf("a FAIL line of %d bytes went unnoticed", len(line))
		}
	})
	t.Run("a cut line is not a signal line", func(t *testing.T) {
		t.Parallel()
		sut := &outputScanner{}
		mustWrite(t, sut, "signal: "+strings.Repeat("x", maxScannedLine)+"\nFAIL\texample.com/pkg\t0.005s\n")
		if sut.sawSignalledTestBinary() {
			t.Error("a cut line was read as a signal line")
		}
	})
	t.Run("one byte over the bound", func(t *testing.T) {
		t.Parallel()
		const head, tail = "FAIL\texample.com/", "\t0.005s"
		line := head + strings.Repeat("p", maxScannedLine+1-len(head)-len(tail)) + tail
		sut := &outputScanner{}
		mustWrite(t, sut, line+"\n")
		if sut.sawFailedTestRun() {
			t.Errorf("a cut FAIL line of %d bytes was read as a test result", len(line))
		}
	})
}

// TestOutputScannerBoundsFailedTests names at most maxKilledBy failed tests.
func TestOutputScannerBoundsFailedTests(t *testing.T) {
	t.Parallel()

	sut := &outputScanner{}
	for i := range maxKilledBy + 1 {
		mustWrite(t, sut, fmt.Sprintf("--- FAIL: Test%d (0.00s)\n", i))
	}
	mustWrite(t, sut, "FAIL\texample.com/a\t0.005s\n--- FAIL: TestMore (0.00s)\nFAIL\texample.com/b\t0.005s\n")
	got := sut.failedTests()
	if len(got) != maxKilledBy {
		t.Fatalf("named %d failed tests, want %d", len(got), maxKilledBy)
	}
	if want := fmt.Sprintf("example.com/a.Test%d", maxKilledBy-1); got[maxKilledBy-1] != want {
		t.Errorf("last name = %q, want %q", got[maxKilledBy-1], want)
	}
}

// TestOutputScannerReportsEachFramedFailure calls onFailure for what the test
// binary itself reported, not for a line a test printed.
func TestOutputScannerReportsEachFramedFailure(t *testing.T) {
	t.Parallel()

	var calls []bool
	sut := &outputScanner{onFailure: func(reached bool) { calls = append(calls, reached) }}
	mustWrite(t, sut, "\x16=== RUN   TestA\n--- FAIL: TestFake (0.00s)\n\x16--- PASS: TestB (0.00s)\n")
	if len(calls) != 0 {
		t.Fatalf("got %d calls before a test failed", len(calls))
	}
	mustWrite(t, sut, "\x16--- FAIL: TestA/sub/deep (0.00s)\n"+schemata.ReachNotRecorded+"\n\x16--- FAIL: TestA (0.00s)\n")
	if !slices.Equal(calls, []bool{false, true}) {
		t.Errorf("onFailure got %v, want a call before the reach and one after", calls)
	}
	if got, want := sut.failedTestsIn("p"), []string{"p.TestFake", "p.TestA"}; !slices.Equal(got, want) {
		t.Errorf("failed tests %q, want %q", got, want)
	}
}

// TestOutputScannerOutputHead pins what the log says a run with no verdict
// printed.
func TestOutputScannerOutputHead(t *testing.T) {
	t.Parallel()

	for output, want := range map[string]string{
		"":       "(no output)",
		"\n  \n": "(no output)",
		"\ngo: creating work dir: boom\n\nmore\n": "go: creating work dir: boom\n\tmore",
		"go: unfinished":      "go: unfinished",
		"first\r\nsecond\r\n": "first\n\tsecond",
		"# example.com/pkg\nx.go:3:7: undefined: y\nunfinished": "# example.com/pkg\n\tx.go:3:7: undefined: y\n\tunfinished",
		"1\n2\n3\n4\n5\n6\n":        "1\n\t2\n\t3\n\t4\n\t5",
		"1\n2\n3\n4\n5\nunfinished": "1\n\t2\n\t3\n\t4\n\t5",
		"1\n2\n3\n4\nunfinished":    "1\n\t2\n\t3\n\t4\n\tunfinished",
		"\x16=== RUN   TestA\n=== mine\n\x16--- FAIL: TestA (0.00s)\n": "=== mine\n\t--- FAIL: TestA (0.00s)",
	} {
		sut := &outputScanner{}
		mustWrite(t, sut, output)
		if got := sut.outputHead(); got != want {
			t.Errorf("outputHead() after %q = %q, want %q", output, got, want)
		}
	}
}

func mustWrite(t *testing.T, sut *outputScanner, s string) {
	t.Helper()

	if n, err := sut.Write([]byte(s)); err != nil || n != len(s) {
		t.Fatalf("Write(%q) = %d, %v; want %d, nil", s, n, err, len(s))
	}
}
