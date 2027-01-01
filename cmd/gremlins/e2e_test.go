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

package main_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// equivalentStatuses are the mutants of the equivalent fixture with
// --detect-equivalent: only the one whose own code says all it does is
// EQUIVALENT.
var equivalentStatuses = []string{
	"scale.go:5:11 ARITHMETIC_BASE EQUIVALENT",
	"scale.go:10:11 ARITHMETIC_BASE LIVED",
	"scale.go:15:11 ARITHMETIC_BASE LIVED",
	"opaque/opaque.go:6:16 ARITHMETIC_BASE LIVED",
	"opaque/opaque.go:10:11 ARITHMETIC_BASE LIVED",
	"opaque/opaque.go:18:13 ARITHMETIC_BASE LIVED",
}

// TestUnleashEndToEnd builds the gremlins binary and runs it on the fixture
// modules in testdata, checking every mutant's status and the exit code.
func TestUnleashEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds gremlins and runs it on fixture modules")
	}
	t.Parallel()

	testCases := []struct {
		name     string
		fixture  string
		pkg      string // relative to the module root; empty means "."
		wantLog  string // a line the log must hold, when set
		args     []string
		want     []string
		wantExit int
	}{
		{
			name:    "statuses and mutant coverage threshold",
			fixture: "basic",
			args:    []string{"--threshold-mutant-coverage", "100"},
			want: []string{
				"calc.go:5:7 CONDITIONALS_BOUNDARY LIVED",
				"calc.go:5:7 CONDITIONALS_NEGATION KILLED",
				"calc.go:14:11 ARITHMETIC_BASE NOT COVERED",
				"calc.go:19:11 ARITHMETIC_BASE SKIPPED",
				// Killed only by a test that reads testdata.
				"greet/greet.go:8:11 CONDITIONALS_NEGATION KILLED",
				"greet/greet.go:9:5 REMOVE_SELF_ASSIGNMENTS KILLED",
				// - on strings does not compile, so greet.go:9:26 has no mutant.
			},
			wantExit: 11,
		},
		{
			name:     "one package of the module",
			fixture:  "basic",
			pkg:      "./greet",
			want:     []string{"greet.go:8:11 CONDITIONALS_NEGATION KILLED", "greet.go:9:5 REMOVE_SELF_ASSIGNMENTS KILLED"},
			wantExit: 0,
		},
		{
			name:    "a mutant selected by ID is built even if it does not compile",
			fixture: "basic",
			args:    []string{"--mutant", "greet/greet.go:Greet:ARITHMETIC_BASE#1"},
			// - on strings does not compile.
			want:     []string{"greet/greet.go:9:26 ARITHMETIC_BASE NOT VIABLE"},
			wantExit: 16,
		},
		{
			name:     "integration mode runs every package's tests",
			fixture:  "crosspkg",
			args:     []string{"--integration"},
			want:     []string{"inner/inner.go:5:11 ARITHMETIC_BASE KILLED"},
			wantExit: 0,
		},
		{
			name:     "dependent package tests run with cross-package",
			fixture:  "crosspkg",
			args:     []string{"--coverpkg", "./...", "--cross-package", "--threshold-efficacy", "100"},
			want:     []string{"inner/inner.go:5:11 ARITHMETIC_BASE KILLED"},
			wantExit: 0,
		},
		{
			name:     "dependent package tests do not run without cross-package",
			fixture:  "crosspkg",
			args:     []string{"--coverpkg", "./...", "--threshold-efficacy", "100"},
			want:     []string{"inner/inner.go:5:11 ARITHMETIC_BASE LIVED"},
			wantExit: 10,
		},
		{
			name:    "an infinite loop runs past its timeout",
			fixture: "timeout",
			// Coefficient 1 keeps the wait for the timeout short.
			args: []string{"--timeout-coefficient", "1", "--conditionals-negation=false", "--fail-on", "timed-out"},
			want: []string{
				"drain.go:6:4 INCREMENT_DECREMENT RUN TIMED OUT",
			},
			// The only mutant timed out, so no mutant reached a verdict: that
			// exit code comes before the one --fail-on asks for.
			wantExit: 19,
		},
		{
			name:    "schemata judges the mutants as go test does",
			fixture: "basic",
			args:    []string{"--schemata", "--threshold-mcover", "100"},
			want: []string{
				"calc.go:5:7 CONDITIONALS_BOUNDARY LIVED",
				"calc.go:5:7 CONDITIONALS_NEGATION KILLED",
				"calc.go:14:11 ARITHMETIC_BASE NOT COVERED",
				"calc.go:19:11 ARITHMETIC_BASE SKIPPED",
				// The binary runs in the package's directory, so testdata is there.
				"greet/greet.go:8:11 CONDITIONALS_NEGATION KILLED",
				"greet/greet.go:9:5 REMOVE_SELF_ASSIGNMENTS KILLED",
			},
			wantLog:  "Schemata: 4 mutant(s) ran against the schema build, 0 fell back to one build each",
			wantExit: 11,
		},
		{
			name:     "schemata runs the dependent packages' binaries with cross-package",
			fixture:  "crosspkg",
			args:     []string{"--schemata", "--coverpkg", "./...", "--cross-package", "--threshold-efficacy", "100"},
			want:     []string{"inner/inner.go:5:11 ARITHMETIC_BASE KILLED"},
			wantLog:  "Schemata: 1 mutant(s) ran against the schema build, 0 fell back to one build each",
			wantExit: 0,
		},
		{
			name:     "schemata has no effect in integration mode",
			fixture:  "crosspkg",
			args:     []string{"--schemata", "--coverpkg", "./...", "--integration"},
			want:     []string{"inner/inner.go:5:11 ARITHMETIC_BASE KILLED"},
			wantLog:  "schemata has no effect in integration mode",
			wantExit: 0,
		},
		{
			name:     "schemata builds nothing in a dry run",
			fixture:  "crosspkg",
			args:     []string{"--schemata", "--coverpkg", "./...", "--dry-run"},
			want:     []string{"inner/inner.go:5:11 ARITHMETIC_BASE RUNNABLE"},
			wantLog:  "schemata has no effect in a dry run: nothing is built",
			wantExit: 0,
		},
		{
			name:     "a schema binary runs past its timeout",
			fixture:  "timeout",
			args:     []string{"--schemata", "--timeout-coefficient", "1", "--conditionals-negation=false", "--fail-on", "timed-out"},
			want:     []string{"drain.go:6:4 INCREMENT_DECREMENT RUN TIMED OUT"},
			wantLog:  "Schemata: 1 mutant(s) ran against the schema build, 0 fell back to one build each",
			wantExit: 19,
		},
		{
			name:     "a kill that does not repeat is booked without confirm-kills",
			fixture:  "flaky",
			want:     []string{"flaky.go:4:35 ARITHMETIC_BASE KILLED", "flaky.go:7:35 ARITHMETIC_BASE KILLED"},
			wantExit: 0,
		},
		{
			name:     "confirm-kills reports a kill that does not repeat as flaky",
			fixture:  "flaky",
			args:     []string{"--confirm-kills", "2"},
			want:     []string{"flaky.go:4:35 ARITHMETIC_BASE FLAKY", "flaky.go:7:35 ARITHMETIC_BASE KILLED"},
			wantExit: 12,
		},
		{
			name:     "an empty fail-on lets a flaky mutant pass",
			fixture:  "flaky",
			args:     []string{"--confirm-kills", "2", "--fail-on="},
			want:     []string{"flaky.go:4:35 ARITHMETIC_BASE FLAKY", "flaky.go:7:35 ARITHMETIC_BASE KILLED"},
			wantExit: 0,
		},
		{
			name:     "detect-equivalent leaves the mutants that change no code out of efficacy",
			fixture:  "equivalent",
			args:     []string{"--detect-equivalent"},
			want:     equivalentStatuses,
			wantLog:  "Killed: 0, Lived: 5, Not covered: 0",
			wantExit: 0,
		},
		{
			name:     "detect-equivalent checks the mutants of a schema build",
			fixture:  "equivalent",
			args:     []string{"--detect-equivalent", "--schemata"},
			want:     equivalentStatuses,
			wantExit: 0,
		},
		{
			name:     "a selected mutant that is equivalent is no kill",
			fixture:  "equivalent",
			args:     []string{"--detect-equivalent", "--mutant", "scale.go:Same:ARITHMETIC_BASE#1"},
			want:     []string{"scale.go:5:11 ARITHMETIC_BASE EQUIVALENT"},
			wantExit: 22,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mod := copyFixture(t, tc.fixture)
			out := filepath.Join(t.TempDir(), "results.json")

			args := append([]string{"unleash", "--workers", "2", "--output", out}, tc.args...)
			pkg := tc.pkg
			if pkg == "" {
				pkg = "."
			}
			cmd := exec.Command(gremlinsBin, append(args, pkg)...) //nolint:gosec // the binary this test built
			cmd.Dir = mod
			// The flaky fixture's test fails only until this file exists.
			cmd.Env = append(fixtureEnv(), "FLAKY_MARKER="+filepath.Join(t.TempDir(), "failed-once"))
			var log bytes.Buffer
			cmd.Stdout = &log
			cmd.Stderr = &log
			err := cmd.Run()

			exit := 0
			if exitErr := (*exec.ExitError)(nil); errors.As(err, &exitErr) {
				exit = exitErr.ExitCode()
			} else if err != nil {
				t.Fatalf("running gremlins: %v", err)
			}
			if tc.wantLog != "" && !strings.Contains(log.String(), tc.wantLog) {
				t.Errorf("log lacks %q:\n%s", tc.wantLog, log.String())
			}
			if exit != tc.wantExit {
				t.Errorf("exit code %d, want %d\n%s", exit, tc.wantExit, log.String())
			}

			got := mutantStatuses(t, out)
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tc.want))
			if !slices.Equal(got, want) {
				t.Errorf("mutants:\n got %q\nwant %q\n%s", got, want, log.String())
			}

			assertSameTree(t, filepath.Join("testdata", tc.fixture), mod)
		})
	}
}

// TestFailOnWithoutTheFlag checks the exit code when --fail-on isn't passed: an
// ERRORED mutant fails the run, and an empty list in the configuration lets a
// FLAKY one pass.
func TestFailOnWithoutTheFlag(t *testing.T) {
	if testing.Short() {
		t.Skip("builds gremlins and runs it on fixture modules")
	}
	t.Parallel()

	for _, tc := range []struct {
		name, fixture, config, status string
		args                          []string
		wantExit                      int
	}{
		{name: "the default", fixture: "every", args: []string{"--schemata"}, status: " ERRORED", wantExit: 12},
		{
			name: "an empty list in the configuration", fixture: "flaky", args: []string{"--confirm-kills", "2"},
			config: "unleash:\n  fail-on: \"\"\n", status: " FLAKY", wantExit: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			config := filepath.Join(dir, "gremlins.yaml")
			if err := os.WriteFile(config, []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(dir, "results.json")
			args := append([]string{"unleash", "--workers", "2", "--config", config, "--output", out}, tc.args...)
			cmd := exec.Command(gremlinsBin, append(args, ".")...) //nolint:gosec // the binary this test built
			cmd.Dir = copyFixture(t, tc.fixture)
			cmd.Env = append(fixtureEnv(), "FLAKY_MARKER="+filepath.Join(dir, "failed-once"))
			log, _ := cmd.CombinedOutput()

			if exit := cmd.ProcessState.ExitCode(); exit != tc.wantExit {
				t.Errorf("exit code %d, want %d\n%s", exit, tc.wantExit, log)
			}
			if got := mutantStatuses(t, out); !slices.ContainsFunc(got, func(m string) bool { return strings.HasSuffix(m, tc.status) }) {
				t.Errorf("no mutant is%s: %q", tc.status, got)
			}
		})
	}
}

// With coverage on, the go command builds the original of an overlaid file, and
// every mutant would live. GOFLAGS can turn it on for the runs of the mutants.
func TestUnleashWithCoverageInGOFLAGS(t *testing.T) {
	want := []string{"greet.go:8:11 CONDITIONALS_NEGATION KILLED", "greet.go:9:5 REMOVE_SELF_ASSIGNMENTS KILLED"}
	for name, goflags := range map[string]string{
		"cover":        "-cover",
		"covermode":    "-covermode=atomic",
		"coverpkg":     "-coverpkg=./...",
		"coverprofile": "-coverprofile=" + filepath.Join(t.TempDir(), "cover.out"),
	} {
		for _, runner := range []string{"--schemata=false", "--schemata"} {
			t.Run(name+runner, func(t *testing.T) {
				t.Parallel()
				out := filepath.Join(t.TempDir(), "results.json")
				cmd := exec.Command(gremlinsBin, "unleash", "--workers", "2", "--output", out, runner, "./greet") //nolint:gosec // the binary this test built
				cmd.Dir = copyFixture(t, "basic")
				cmd.Env = append(fixtureEnv(), "GOFLAGS="+goflags)
				log, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("running gremlins: %v\n%s", err, log)
				}
				// A schema build that fails leaves its mutants to the other runner.
				if runner == "--schemata" && !strings.Contains(string(log), "2 mutants placed, 0 netted") {
					t.Errorf("the schema build doesn't hold both mutants:\n%s", log)
				}
				got := mutantStatuses(t, out)
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("mutants:\n got %q\nwant %q", got, want)
				}
			})
		}
	}
}

// Both runners leave out the tests that GOFLAGS leaves out, here the only one
// that kills the mutant, and run the one that its -tags brings in.
func TestUnleashWithTestFlagsInGOFLAGS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the gremlins binary")
	}
	for goflags, status := range map[string]string{
		"":                    "KILLED",
		"-short":              "LIVED",
		"-skip=TestSlow":      "LIVED",
		"-short -tags=tagged": "KILLED",
		"-run=TestRuns":       "LIVED",
		"-run=TestSlow":       "KILLED",
	} {
		for _, runner := range []string{"--schemata=false", "--schemata"} {
			t.Run(goflags+runner, func(t *testing.T) {
				t.Parallel()
				out := filepath.Join(t.TempDir(), "results.json")
				cmd := exec.Command(gremlinsBin, "unleash", "--output", out, runner, ".") //nolint:gosec // the binary this test built
				cmd.Dir = copyFixture(t, "testflags")
				cmd.Env = append(fixtureEnv(), "GOFLAGS="+goflags)
				log, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("running gremlins: %v\n%s", err, log)
				}
				if runner == "--schemata" && !strings.Contains(string(log), "1 mutant(s) ran against the schema build") {
					t.Errorf("the mutant didn't run against the schema build:\n%s", log)
				}
				if got, want := mutantStatuses(t, out), []string{"sum.go:5:11 ARITHMETIC_BASE " + status}; !slices.Equal(got, want) {
					t.Errorf("mutants:\n got %q\nwant %q", got, want)
				}
			})
		}
	}
}

// A test that reaches the mutant only under the flags in GOFLAGS is selected
// for it, also when the test map of a run without them is cached.
func TestUnleashMapsTheTestsWithTheFlagsInGOFLAGS(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the gremlins binary")
	}
	for _, runner := range []string{"--schemata=false", "--schemata"} {
		t.Run(runner, func(t *testing.T) {
			t.Parallel()
			dir, cache := copyFixture(t, "mapflags"), t.TempDir()
			for _, tc := range []struct{ goflags, status string }{
				{goflags: "", status: "LIVED"},
				{goflags: "-short", status: "KILLED"},
				{goflags: "-skip=TestQuick/slow", status: "KILLED"},
				{goflags: "", status: "LIVED"},
			} {
				out := filepath.Join(t.TempDir(), "results.json")
				cmd := exec.Command(gremlinsBin, "unleash", "--test-map-dir", cache, "--output", out, runner, ".") //nolint:gosec // the binary this test built
				cmd.Dir = dir
				cmd.Env = append(fixtureEnv(), "GOFLAGS="+tc.goflags)
				log, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("running gremlins: %v\n%s", err, log)
				}
				if got, want := mutantStatuses(t, out), []string{"sum.go:5:11 ARITHMETIC_BASE " + tc.status}; !slices.Equal(got, want) {
					t.Errorf("GOFLAGS=%q: mutants:\n got %q\nwant %q", tc.goflags, got, want)
				}
			}
		})
	}
}

func TestDetectEquivalentWithCoverageInGOFLAGS(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "results.json")
	cmd := exec.Command(gremlinsBin, "unleash", "--workers", "2", "--output", out, "--detect-equivalent", ".") //nolint:gosec // the binary this test built
	cmd.Dir = copyFixture(t, "equivalent")
	cmd.Env = append(fixtureEnv(), "GOFLAGS=-cover")
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("running gremlins: %v\n%s", err, log)
	}
	got := mutantStatuses(t, out)
	slices.Sort(got)
	if !slices.Equal(got, slices.Sorted(slices.Values(equivalentStatuses))) {
		t.Errorf("mutants:\n got %q\nwant %q", got, equivalentStatuses)
	}
}

// TestSchemataMatchesTheDefaultRunner runs a fixture with a site for every
// mutator through both runners and wants the same status at every position,
// but for the mutants a schemata run never reaches.
func TestSchemataMatchesTheDefaultRunner(t *testing.T) {
	if testing.Short() {
		t.Skip("builds gremlins and runs it on a fixture module")
	}
	t.Parallel()
	run := func(extra ...string) ([]string, string) {
		mod := copyFixture(t, "every")
		out := filepath.Join(t.TempDir(), "results.json")
		args := append([]string{"unleash", "--workers", "2", "--test-selection", "--output", out, "--invert-bitwise", "--invert-loop-control", "--flip-booleans",
			// The fixture has a mutant that --schemata reports as ERRORED.
			"--fail-on="}, extra...)
		cmd := exec.Command(gremlinsBin, append(args, ".")...) //nolint:gosec // the binary this test built
		cmd.Dir = mod
		cmd.Env = fixtureEnv()
		var log bytes.Buffer
		cmd.Stdout = &log
		cmd.Stderr = &log
		if err := cmd.Run(); err != nil {
			t.Fatalf("running gremlins %q: %v\n%s", extra, err, log.String())
		}
		got := mutantStatuses(t, out)
		slices.Sort(got)

		return got, log.String()
	}
	want, _ := run()
	got, log := run("--schemata")

	// Package unreached's tests don't run its mutants' code in the schema
	// build, so --schemata says so; every other status is the same.
	reached := slices.Clone(want)
	for i, m := range want {
		if strings.HasPrefix(m, "unreached/") {
			reached[i] = strings.NewReplacer(" LIVED", " NOT COVERED", " KILLED", " ERRORED").Replace(m)
		}
	}
	slices.Sort(reached)
	for _, status := range []string{" LIVED", " KILLED"} {
		if !slices.ContainsFunc(want, func(m string) bool { return strings.HasPrefix(m, "unreached/") && strings.HasSuffix(m, status) }) {
			t.Errorf("no mutant of unreached is%s with the per-mutant runner: %q", status, want)
		}
	}
	if !slices.Equal(got, reached) {
		t.Errorf("--schemata judged\n%q\nwant\n%q", got, reached)
	}
	for _, mt := range mutator.Types {
		if !slices.ContainsFunc(want, func(m string) bool { return strings.Contains(m, " "+mt.String()+" ") }) {
			t.Errorf("the fixture has no %s mutant: %q", mt, want)
		}
	}
	for _, status := range []string{" KILLED", " LIVED", " NOT COVERED", " NOT VIABLE", " RUN TIMED OUT"} {
		if !slices.ContainsFunc(want, func(m string) bool { return strings.HasSuffix(m, status) }) {
			t.Errorf("no mutant is%s: %q", status, want)
		}
	}
	// Package red's null run fails against the schema build, though each of
	// its two mutants selects only one test: both run on the default runner. So
	// does each mutant that doesn't compile.
	tested, fellBack := len(want)-2, 2
	for _, m := range want {
		if strings.HasSuffix(m, " NOT COVERED") {
			tested--
		}
		if strings.HasSuffix(m, " NOT VIABLE") {
			tested--
			fellBack++
		}
	}
	if line := fmt.Sprintf("Schemata: %d mutant(s) ran against the schema build, %d fell back", tested, fellBack); !strings.Contains(log, line) {
		t.Errorf("log lacks %q:\n%s", line, log)
	}
}

// fixtureToolchainVar names a Go toolchain, such as go1.26.12, to test the
// fixture modules with. Gremlins itself is still built with the toolchain
// running these tests. CI sets it to the previous Go release.
const fixtureToolchainVar = "E2E_FIXTURE_GOTOOLCHAIN"

// fixtureEnv is the environment gremlins runs in on a fixture module.
func fixtureEnv() []string {
	env := os.Environ()
	if tc := os.Getenv(fixtureToolchainVar); tc != "" {
		env = append(env, "GOTOOLCHAIN="+tc)
	}

	return env
}

// TestFixtureToolchain fails if the toolchain asked for is not the one the
// fixtures get, so the CI job for it can't pass on another.
func TestFixtureToolchain(t *testing.T) {
	want := os.Getenv(fixtureToolchainVar)
	if want == "" {
		t.Skip(fixtureToolchainVar + " is not set")
	}
	t.Parallel()
	mods, err := filepath.Glob(filepath.Join("testdata", "*", "go.mod"))
	if err != nil || len(mods) == 0 {
		t.Fatalf("no fixture modules: %v", err)
	}
	for _, mod := range mods {
		fixture := filepath.Base(filepath.Dir(mod))
		cmd := exec.Command("go", "env", "GOVERSION")
		cmd.Dir = copyFixture(t, fixture)
		cmd.Env = fixtureEnv()
		// Not CombinedOutput: go reports a toolchain download on stderr.
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go env in %s: %v\n%s", fixture, err, stderr.String())
		}
		if got := strings.TrimSpace(string(out)); got != want {
			t.Errorf("fixture %s is tested with %s, want %s", fixture, got, want)
		}
	}
}

// gremlinsBin is the binary TestMain builds, empty under -short.
var gremlinsBin string

func TestMain(m *testing.M) {
	flag.Parse()
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	if testing.Short() {
		return runWithoutGoFlags(m)
	}
	dir, err := os.MkdirTemp("", "gremlins-e2e-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	gremlinsBin = filepath.Join(dir, "gremlins")
	if runtime.GOOS == "windows" {
		gremlinsBin += ".exe"
	}
	//nolint:gosec // builds into the test's own temporary directory
	if out, err := exec.Command("go", "build", "-buildvcs=false", "-o", gremlinsBin, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building gremlins: %v\n%s", err, out)

		return 1
	}

	return runWithoutGoFlags(m)
}

// runWithoutGoFlags runs the tests with no GOFLAGS: when Gremlins tests itself
// with --schemata, it has an -overlay, which the runs they start would refuse.
// The build of gremlinsBin needs it, to compile the mutated code.
func runWithoutGoFlags(m *testing.M) int {
	_ = os.Unsetenv("GOFLAGS")

	return m.Run()
}

// copyFixture copies a fixture module to a temporary directory, so runs do not
// share a module and nothing is written into the repository. Fixture sources
// end in _go, so that gremlins does not mutate them when it runs on itself.
func copyFixture(t *testing.T, name string) string {
	t.Helper()
	src := filepath.Join("testdata", name)
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o750)
		}
		data, err := os.ReadFile(path) //nolint:gosec // fixture files
		if err != nil {
			return err
		}

		return os.WriteFile(filepath.Join(dst, goName(rel)), data, 0o600) //nolint:gosec // a path inside the test's own temporary directory
	})
	if err != nil {
		t.Fatal(err)
	}

	return dst
}

// goName turns a fixture's name_go back into name.go.
func goName(name string) string {
	if base, ok := strings.CutSuffix(name, "_go"); ok {
		return base + ".go"
	}

	return name
}

// mutantStatuses reads the JSON report as "file:line:col TYPE STATUS" lines.
func mutantStatuses(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // the test's own report file
	if err != nil {
		t.Fatalf("reading the report: %v", err)
	}
	var report struct {
		Files []struct {
			Filename  string `json:"file_name"`
			Mutations []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
				Line   int    `json:"line"`
				Column int    `json:"column"`
			} `json:"mutations"`
		} `json:"files"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decoding the report: %v", err)
	}
	var got []string
	for _, f := range report.Files {
		for _, m := range f.Mutations {
			got = append(got, fmt.Sprintf("%s:%d:%d %s %s", filepath.ToSlash(f.Filename), m.Line, m.Column, m.Type, m.Status))
		}
	}

	return got
}

// assertSameTree fails if gremlins left any file of the module changed,
// added or removed.
func assertSameTree(t *testing.T, want, got string) {
	t.Helper()
	read := func(root string) map[string]string {
		files := map[string]string{}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path) //nolint:gosec // fixture files
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			files[goName(filepath.ToSlash(rel))] = string(data)

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}

		return files
	}
	wantFiles, gotFiles := read(want), read(got)
	for name, data := range gotFiles {
		if w, ok := wantFiles[name]; !ok {
			t.Errorf("gremlins left %s in the module", name)
		} else if w != data {
			t.Errorf("gremlins left %s changed", name)
		}
	}
	for name := range wantFiles {
		if _, ok := gotFiles[name]; !ok {
			t.Errorf("gremlins removed %s from the module", name)
		}
	}
}
