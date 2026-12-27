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

package coverage_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/coverage"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

type commandHolder struct {
	events []struct {
		command string
		args    []string
	}
}

func TestCoverageRun(t *testing.T) {
	testCases := []struct {
		name     string
		callPath string
		wantPath string
		targets  []string
		intMode  bool
	}{
		{
			name:     "several targets, normal mode",
			callPath: "test",
			targets:  []string{"a", "b"},
			wantPath: "./test/a/... ./test/b/...",
		},
		{
			name:     "several targets, integration mode",
			callPath: "test",
			targets:  []string{"a", "b"},
			wantPath: "./...",
			intMode:  true,
		},
		{
			name:     "from root, normal mode",
			callPath: ".",
			wantPath: "./...",
			intMode:  false,
		},
		{
			name:     "from folder, normal mode",
			callPath: "test/pkg",
			wantPath: "./test/pkg/...",
			intMode:  false,
		},
		{
			name:     "from root, integration mode",
			callPath: ".",
			wantPath: "./...",
			intMode:  true,
		},
		{
			name:     "from folder, integration mode",
			callPath: "test/dir",
			wantPath: "./...",
			intMode:  true,
		},
	}
	coverpkg := "./internal/log,./pkg/..."
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			viper.Set(configuration.UnleashTagsKey, "tag1 tag2")
			viper.Set(configuration.UnleashCoverPkgKey, coverpkg)
			viper.Set(configuration.UnleashIntegrationMode, tc.intMode)
			defer viper.Reset()

			wantWorkdir := "workdir"
			wantFilename := "coverage"
			wantFilePath := wantWorkdir + "/" + wantFilename
			holder := &commandHolder{}
			mod := gomodule.GoModule{
				Name:       "example.com",
				Root:       ".",
				CallingDir: tc.callPath,
				Targets:    tc.targets,
			}
			cov := coverage.NewWithCmd(fakeExecCommandSuccess(holder), wantWorkdir, mod)

			_, _ = cov.Run()

			firstWant := "go mod download"
			secondWant := fmt.Sprintf("go test -count=1 -json=false -v=false -tags tag1 tag2 -coverpkg %s -cover -coverprofile %v %s",
				coverpkg, wantFilePath, tc.wantPath)

			if len(holder.events) != 2 {
				t.Fatal("expected two commands to be executed")
			}
			firstGot := fmt.Sprintf("go %v", strings.Join(holder.events[0].args, " "))
			secondGot := fmt.Sprintf("go %v", strings.Join(holder.events[1].args, " "))

			if !cmp.Equal(firstGot, firstWant) {
				t.Error(cmp.Diff(firstGot, firstWant))
			}
			if !cmp.Equal(secondGot, secondWant) {
				t.Error(cmp.Diff(secondGot, secondWant))
			}
		})
	}
}

// Integration mode runs the whole module's tests for each mutant, so its
// coverage run counts the lines of every package, not just the tested one's.
func TestCoverageMeasuresTheWholeModuleInIntegrationMode(t *testing.T) {
	for name, tc := range map[string]struct {
		coverPkg, want string
		intMode        bool
	}{
		"integration mode":                {intMode: true, want: "-coverpkg ./... -cover"},
		"integration mode and --coverpkg": {intMode: true, coverPkg: "./pkg/...", want: "-coverpkg ./pkg/... -cover"},
		"normal mode":                     {want: "-v=false -cover"},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashCoverPkgKey, tc.coverPkg)
			viper.Set(configuration.UnleashIntegrationMode, tc.intMode)
			defer viper.Reset()
			holder := &commandHolder{}
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}

			_, _ = coverage.NewWithCmd(fakeExecCommandSuccess(holder), "workdir", mod).Run()

			if len(holder.events) != 2 {
				t.Fatalf("want two commands, got %d", len(holder.events))
			}
			if got := strings.Join(holder.events[1].args, " "); !strings.Contains(got, tc.want) {
				t.Errorf("want %q in %q", tc.want, got)
			}
		})
	}
}

func TestCoverageWithPackagesScansOnlyThosePackages(t *testing.T) {
	// The module root is listed as it is, wherever it falls among the others.
	testCases := map[string]struct {
		packages []string
		want     string
	}{
		"the root last":  {packages: []string{"test/pkg", "."}, want: "./test/pkg ."},
		"the root first": {packages: []string{".", "test/pkg"}, want: ". ./test/pkg"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			holder := &commandHolder{}
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			cov := coverage.NewWithCmd(fakeExecCommandSuccess(holder), "workdir", mod, coverage.WithPackages(tc.packages...))

			_, _ = cov.Run()

			args := holder.events[len(holder.events)-1].args
			if got := strings.Join(args[len(args)-2:], " "); got != tc.want {
				t.Errorf("want %q, got %q", tc.want, got)
			}
		})
	}
}

// goListOf is what go list answers of two packages with tests.
const goListOf = "example.com/a\t/src/a\t1\t0\nexample.com/b\t/src/b\t0\t1\n"

func TestCoverageOfTheChangedPackages(t *testing.T) {
	// gone was deleted by the changes, so go list doesn't name it.
	changed := []string{"example.com/b", "example.com/gone"}
	testCases := map[string]struct {
		settings   map[string]any
		callingDir string
		want       []string
	}{
		"only their tests run":                          {want: []string{"example.com/b"}},
		"all tests run with cover packages":             {settings: map[string]any{configuration.UnleashCoverPkgKey: "./..."}, want: []string{"./..."}},
		"all tests run in integration mode":             {settings: map[string]any{configuration.UnleashIntegrationMode: true}, want: []string{"./..."}},
		"all tests run for a profile that is saved":     {settings: map[string]any{configuration.UnleashCoverageProfileOutKey: "out"}, want: []string{"./..."}},
		"a dependent outside the scanned path is found": {settings: map[string]any{configuration.UnleashCrossPackageKey: true}, callingDir: "a", want: []string{"example.com/b"}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			for k, v := range tc.settings {
				viper.Set(k, v)
			}
			holder := &commandHolder{}
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			if tc.callingDir != "" {
				mod.CallingDir = tc.callingDir
			}
			cov := coverage.NewWithCmd(listing(holder, goListOf), "workdir", mod, coverage.WithCoverageOf(changed...))

			_, _ = cov.Run()

			args := holder.events[len(holder.events)-1].args
			i := slices.Index(args, "workdir/coverage")
			if args[0] != "test" || !slices.Equal(args[i+1:], tc.want) {
				t.Errorf("want go test on %v, got %v", tc.want, args)
			}
		})
	}
}

func TestCoverageOfChangesWithoutTestsRunsNone(t *testing.T) {
	const list = goListOf + "example.com/untested\t/src/untested\t0\t0\n"
	for name, tc := range map[string]struct {
		want    string
		changed []string
	}{
		"no package":            {want: "the changes are in no package, so no test ran"},
		"one that is gone":      {changed: []string{"example.com/gone"}, want: "the changes are in no package, so no test ran"},
		"one that has no tests": {changed: []string{"example.com/untested"}, want: "the changed packages have no tests, so no test ran"},
	} {
		t.Run(name, func(t *testing.T) {
			holder := &commandHolder{}
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			cov := coverage.NewWithCmd(listing(holder, list), "workdir", mod, coverage.WithCoverageOf(tc.changed...))

			got, err := cov.Run()

			if err != nil || got.BaselineUnverified != tc.want || len(got.Profile) != 0 {
				t.Errorf("want an empty result with the baseline unverified as %q, got %+v, %v", tc.want, got, err)
			}
			for _, e := range holder.events {
				if e.args[0] == "test" {
					t.Errorf("want no test run, got go %v", e.args)
				}
			}
		})
	}
}

// go test names the package that go list fails on, and its failure is reported.
func TestCoverageOfTheChangedPackagesWithoutGoList(t *testing.T) {
	holder := &commandHolder{}
	fail := fakeExecCommandFailure(0)
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	cov := coverage.NewWithCmd(func(command string, args ...string) *exec.Cmd {
		if args[0] == "list" {
			return fail(command, args...)
		}

		return fakeExecCommandSuccess(holder)(command, args...)
	}, filepath.Join("testdata", "valid"), mod, coverage.WithCoverageOf("example.com/a"))

	got, err := cov.Run()
	if err != nil {
		t.Fatal(err)
	}

	if args := holder.events[len(holder.events)-1].args; args[0] != "test" || args[len(args)-1] != "./..." {
		t.Errorf("want go test on ./..., got %v", args)
	}
	if got.Partial {
		t.Error("want a whole coverage run")
	}
}

func TestCoverageOfTheChangedPackagesWithCoverPkgInGOFLAGS(t *testing.T) {
	for goflags, want := range map[string]string{"-coverpkg=./...": "./...", "-count=1": "example.com/b"} {
		t.Run(goflags, func(t *testing.T) {
			holder := &commandHolder{}
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			cov := coverage.NewWithCmd(func(command string, args ...string) *exec.Cmd {
				cmd := listing(holder, goListOf)(command, args...)
				if args[0] == "env" {
					cmd.Env = append(cmd.Env, "GO_TEST_PROCESS_OUTPUT="+goflags)
				}

				return cmd
			}, "workdir", mod, coverage.WithCoverageOf("example.com/b"))

			_, _ = cov.Run()

			if args := holder.events[len(holder.events)-1].args; args[0] != "test" || args[len(args)-1] != want {
				t.Errorf("want go test on %s, got %v", want, args)
			}
		})
	}
}

// A narrowed run says so, even beside a package that has no tests.
func TestCoverageOfTheChangedPackagesIsPartial(t *testing.T) {
	holder := &commandHolder{}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	cov := coverage.NewWithCmd(listing(holder, goListOf+"example.com/untested\t/src/untested\t0\t0\n"),
		filepath.Join("testdata", "valid"), mod, coverage.WithCoverageOf("example.com/a", "example.com/untested"))

	got, err := cov.Run()

	if err != nil || !got.Partial || got.BaselineUnverified != "" {
		t.Errorf("want a partial, verified run, got %+v, %v", got, err)
	}
}

// listing is a go whose go list prints the lines of out under the patterns it
// is given: ./... or ./<directory>/...
func listing(holder *commandHolder, out string) execContext {
	return func(command string, args ...string) *exec.Cmd {
		cmd := fakeExecCommandSuccess(holder)(command, args...)
		if args[0] == "list" {
			var listed strings.Builder
			for line := range strings.Lines(out) {
				pkg, _, _ := strings.Cut(line, "\t")
				if slices.ContainsFunc(args, func(arg string) bool {
					dir, ok := strings.CutSuffix(arg, "/...")

					return ok && (dir == "." || strings.HasPrefix(pkg+"/", "example.com/"+strings.TrimPrefix(dir, "./")+"/"))
				}) {
					listed.WriteString(line)
				}
			}
			cmd.Env = append(cmd.Env, "GO_TEST_PROCESS_OUTPUT="+listed.String())
		}

		return cmd
	}
}

func TestCoverageWithoutProfileRunsNoTests(t *testing.T) {
	holder := &commandHolder{}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "pkg"}
	cov := coverage.NewWithCmd(fakeExecCommandSuccess(holder), "workdir", mod, coverage.WithoutProfile())

	got, err := cov.Run()
	if err != nil {
		t.Fatal(err)
	}
	if len(holder.events) != 1 || strings.Join(holder.events[0].args, " ") != "mod download" {
		t.Errorf("want only go mod download, got %v", holder.events)
	}
	if len(got.Profile) != 0 || got.Elapsed != 0 {
		t.Errorf("want an empty result, got %v", got)
	}
}

func TestCoverageRunFails(t *testing.T) {
	mod := gomodule.GoModule{
		Name:       "example.com",
		CallingDir: "./...",
	}

	t.Run("failure of: go mod download", func(t *testing.T) {
		cov := coverage.NewWithCmd(fakeExecCommandFailure(0), "workdir", mod)
		_, err := cov.Run()
		if err == nil {
			t.Error("expected run to report an error")
		}
		if _, ok := errors.AsType[*coverage.BaselineError](err); ok {
			t.Errorf("want no word on the baseline before the tests ran, got %v", err)
		}
	})

	// go test also exits 1 for what has nothing to do with the tests, such as
	// inconsistent vendoring, and then names no package.
	t.Run("go test that names nothing that failed", func(t *testing.T) {
		cov := coverage.NewWithCmd(fakeExecCommandFailure(1), "workdir", mod)
		_, err := cov.Run()
		if err == nil || !strings.Contains(err.Error(), "exit status 1") {
			t.Fatalf("want go test to exit 1, got %v", err)
		}
		if _, ok := errors.AsType[*coverage.BaselineError](err); ok {
			t.Errorf("want no word on the baseline, got %v", err)
		}
	})

	t.Run("go test that names what failed", func(t *testing.T) {
		// The run logs go test's output, and a mutation run of this package would
		// take these lines for its own.
		log.Init(io.Discard, io.Discard)
		defer log.Reset()
		failing := func(n int) string {
			var out strings.Builder
			for i := range n {
				fmt.Fprintf(&out, "--- FAIL: Test%d (0.00s)\n", i)
			}

			return out.String() + "FAIL\texample.com/a\t0.01s\n"
		}
		const ten = "example.com/a.Test0, example.com/a.Test1, example.com/a.Test2, example.com/a.Test3, example.com/a.Test4, " +
			"example.com/a.Test5, example.com/a.Test6, example.com/a.Test7, example.com/a.Test8, example.com/a.Test9"
		for _, tt := range []struct{ name, output, want string }{
			{"a test", "--- FAIL: TestA (0.00s)\n    --- FAIL: TestA/sub (0.00s)\n        a_test.go:3: no\nFAIL\nFAIL\texample.com/a\t0.01s\nFAIL\n", "example.com/a.TestA"},
			{
				"tests of several packages",
				"ok  \texample.com/z\t0.01s\n--- FAIL: TestA (0.00s)\n--- FAIL: TestB (0.00s)\nFAIL\nFAIL\texample.com/a\t0.01s\n--- FAIL: TestC (0.00s)\nFAIL\texample.com/c\t0.01s\n",
				"example.com/a.TestA, example.com/a.TestB, example.com/c.TestC",
			},
			{"a package that does not build", "# example.com/b\nb.go:3:1: syntax error\nFAIL\texample.com/b [build failed]\nFAIL\n", "example.com/b [build failed]"},
			{"a package that names no test", "FAIL\texample.com/m\t0.01s\r\nFAIL\r\n", "example.com/m"},
			{"a passing package that prints a failure", "--- FAIL: TestFake (0.00s)\nok  \texample.com/p\t0.01s\nFAIL\texample.com/m\t0.01s\n", "example.com/m"},
			{"as many as it can list", failing(10), ten},
			{"more than it can list", failing(12), ten + " and 2 more"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				fail := fakeExecCommandFailure(1)
				cov := coverage.NewWithCmd(func(command string, args ...string) *exec.Cmd {
					cmd := fail(command, args...)
					if args[0] == "test" {
						cmd.Env = append(cmd.Env, "GO_TEST_PROCESS_OUTPUT="+tt.output)
					}

					return cmd
				}, "workdir", mod)

				_, err := cov.Run()

				red, ok := errors.AsType[*coverage.BaselineError](err)
				if want := "the unmutated tests do not pass: " + tt.want; !ok || red.Error() != want {
					t.Errorf("want %q, got %v", want, err)
				}
				if _, ok := errors.AsType[*exec.ExitError](err); !ok {
					t.Errorf("want go test's own error in it, got %v", err)
				}
			})
		}
	})

	// go test exits 2 when it can't run at all, which is not the suite failing,
	// whatever it has printed by then.
	t.Run("go test that cannot run", func(t *testing.T) {
		log.Init(io.Discard, io.Discard)
		defer log.Reset()
		calls := 0
		cov := coverage.NewWithCmd(func(command string, args ...string) *exec.Cmd {
			calls++
			cmd := fakeExecCommandFailure(calls-2)(command, args...)
			cmd.Env = append(cmd.Env, "GO_TEST_PROCESS_EXIT=2")
			if args[0] == "test" {
				cmd.Env = append(cmd.Env, "GO_TEST_PROCESS_OUTPUT=FAIL\texample.com/m\t0.01s\n")
			}

			return cmd
		}, "workdir", mod)
		_, err := cov.Run()
		if err == nil || !strings.Contains(err.Error(), "exit status 2") {
			t.Fatalf("want go test to exit 2, got %v", err)
		}
		if _, ok := errors.AsType[*coverage.BaselineError](err); ok {
			t.Errorf("want no word on the baseline, got %v", err)
		}
	})
}

func TestCoverageParsesOutput(t *testing.T) {
	module := "example.com"
	mod := gomodule.GoModule{
		Name:       module,
		CallingDir: "path",
	}
	cov := coverage.NewWithCmd(fakeExecCommandSuccess(nil), "testdata/valid", mod)
	profile := coverage.Profile{
		"file1.go": {
			{
				StartLine: 47,
				StartCol:  2,
				EndLine:   48,
				EndCol:    16,
			},
		},
		"file2.go": {
			{
				StartLine: 52,
				StartCol:  2,
				EndLine:   53,
				EndCol:    16,
			},
		},
	}
	want := coverage.Result{
		Profile: profile,
	}

	got, err := cov.Run()
	if err != nil {
		t.Fatal(err)
	}

	if !cmp.Equal(got.Profile, want.Profile) {
		t.Error(cmp.Diff(got, want))
	}
	if got.Elapsed == 0 {
		t.Errorf("expected elapsed time to be greater than 0")
	}
}

func TestCoverageParsesDirNamedAsModule(t *testing.T) {
	mod := gomodule.GoModule{
		Name:       "example",
		CallingDir: "cmd/example",
	}
	cov := coverage.NewWithCmd(fakeExecCommandSuccess(nil), "testdata/module_dir", mod)
	want := coverage.Profile{
		"main.go": {
			{
				StartLine: 47,
				StartCol:  2,
				EndLine:   48,
				EndCol:    16,
			},
		},
	}

	got, err := cov.Run()
	if err != nil {
		t.Fatal(err)
	}

	if !cmp.Equal(got.Profile, want) {
		t.Error(cmp.Diff(got.Profile, want))
	}
}

func TestCoverageParsesBackslashCallingDirOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("backslash is a path separator only on Windows")
	}
	mod := gomodule.GoModule{
		Name:       "example",
		CallingDir: `cmd\example`,
	}
	cov := coverage.NewWithCmd(fakeExecCommandSuccess(nil), "testdata/nested_dir", mod)
	want := coverage.Profile{
		"sub/main.go": {
			{
				StartLine: 47,
				StartCol:  2,
				EndLine:   48,
				EndCol:    16,
			},
		},
	}

	got, err := cov.Run()
	if err != nil {
		t.Fatal(err)
	}

	if !cmp.Equal(got.Profile, want) {
		t.Error(cmp.Diff(got.Profile, want))
	}
}

func TestCoverageRecordsPackageElapsed(t *testing.T) {
	mod := gomodule.GoModule{Name: "example.com", CallingDir: "."}
	// go1.27 ends no line for an untested package with no statements, here
	// example.com/empty and example.com/empty2, so the next package's line
	// follows on the same line. go test copies a test binary's "coverage:"
	// line onto its package's line, so a passing test can write the rest of
	// it, here lines naming example.com/fake and example.com/slow.
	out := "ok  \texample.com/slow\t12.500s\tcoverage: 61.2% of statements\n" +
		"\texample.com/empty\t\tok  \texample.com\t0.490s\tcoverage: 80.0% of statements\n" +
		"\texample.com/empty2\t\t\texample.com/cmd\t\tcoverage: 0.0% of statements\n" +
		"?   \texample.com/notests\t[no test files]\n" +
		"ok  \texample.com/quick\t0.000s\tcoverage: 10.0% of statements\n" +
		"\texample.com/nocover\t\tcoverage: 0.0% of statements\n" +
		"ok  \texample.com/path\t0.100s\tcoverage: 1% ok  \texample.com/slow\t0.001s \texample.com/fake\t\t\n"
	cov := coverage.NewWithCmd(fakeExecCommandOutput(out), "testdata/valid", mod)
	logged := &bytes.Buffer{}
	log.Init(logged, logged)
	defer log.Reset()

	got, err := cov.Run()
	if err != nil {
		t.Fatal(err)
	}

	// A package with no tests runs no test binary.
	want := map[string]time.Duration{
		"example.com":         490 * time.Millisecond,
		"example.com/slow":    12500 * time.Millisecond,
		"example.com/path":    100 * time.Millisecond,
		"example.com/quick":   time.Millisecond,
		"example.com/empty":   0,
		"example.com/empty2":  0,
		"example.com/cmd":     0,
		"example.com/notests": 0,
		"example.com/nocover": 0,
	}
	if !cmp.Equal(got.PackageElapsed, want) {
		t.Error(cmp.Diff(got.PackageElapsed, want))
	}
	if strings.Contains(logged.String(), "could not be read") {
		t.Errorf("logged a missing time: %q", logged.String())
	}
}

// A package whose tests passed, but whose time go test did not print in a form
// Gremlins reads, is named before the mutants run.
func TestCoverageNamesPackagesWithUnreadTimes(t *testing.T) {
	mod := gomodule.GoModule{Name: "example.com", CallingDir: "."}
	out := "ok  \texample.com/path\t(cached)\tcoverage: 80.0% of statements\n" +
		"ok  \texample.com/b\t\t\n" +
		"ok  \texample.com/timed\t0.100s\tcoverage: 80.0% of statements\n"
	logged := &bytes.Buffer{}
	log.Init(logged, logged)
	defer log.Reset()

	got, err := coverage.NewWithCmd(fakeExecCommandOutput(out), "testdata/valid", mod).Run()
	if err != nil {
		t.Fatal(err)
	}

	if want := map[string]time.Duration{"example.com/timed": 100 * time.Millisecond}; !cmp.Equal(got.PackageElapsed, want) {
		t.Error(cmp.Diff(got.PackageElapsed, want))
	}
	want := "2 package(s) ran tests, but their test time could not be read, so their mutants use the whole run's timeout: example.com/b, example.com/path\n"
	if !strings.Contains(logged.String(), want) {
		t.Errorf("want %q logged, got %q", want, logged.String())
	}
}

func TestParseOutputFail(t *testing.T) {
	mod := gomodule.GoModule{
		Name:       "example.com",
		CallingDir: "./...",
	}
	cov := coverage.NewWithCmd(fakeExecCommandSuccess(nil), "testdata/invalid", mod)

	if _, err := cov.Run(); err == nil {
		t.Errorf("espected an error")
	}
}

func TestCoverageProcessSuccess(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	_, _ = os.Stdout.WriteString(os.Getenv("GO_TEST_PROCESS_OUTPUT"))
	os.Exit(0) // skipcq: RVV-A0003
}

func TestCoverageProcessFailure(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	_, _ = os.Stdout.WriteString(os.Getenv("GO_TEST_PROCESS_OUTPUT"))
	if os.Getenv("GO_TEST_PROCESS_EXIT") == "2" {
		os.Exit(2) // skipcq: RVV-A0003
	}
	os.Exit(1) // skipcq: RVV-A0003
}

type execContext = func(name string, args ...string) *exec.Cmd

func fakeExecCommandSuccess(got *commandHolder) execContext {
	return func(command string, args ...string) *exec.Cmd {
		if got != nil {
			got.events = append(got.events, struct {
				command string
				args    []string
			}{command: command, args: args})
		}
		cs := []string{"-test.run=TestCoverageProcessSuccess", "--", command}
		cs = append(cs, args...)
		// #nosec G204 G702 - We are in tests, we don't care
		cmd := exec.Command(os.Args[0], cs...)
		// ThreadSanitizer sleeps for a second on the way out of every
		// race-instrumented process, so that a race in a thread still finishing
		// is still reported. A helper process is a fake `go` that prints a fixed
		// answer and exits, and a suite starts many of them; there is nothing
		// here for the sleep to catch, and paying it turns a seconds-long
		// package into a minutes-long one under -race.
		cmd.Env = []string{"GO_TEST_PROCESS=1", "GORACE=atexit_sleep_ms=0"}

		return cmd
	}
}

// fakeExecCommandOutput is fakeExecCommandSuccess printing out.
func fakeExecCommandOutput(out string) execContext {
	return func(command string, args ...string) *exec.Cmd {
		cmd := fakeExecCommandSuccess(nil)(command, args...)
		cmd.Env = append(cmd.Env, "GO_TEST_PROCESS_OUTPUT="+out)

		return cmd
	}
}

func fakeExecCommandFailure(run int) execContext {
	var executed int

	return func(command string, args ...string) *exec.Cmd {
		cs := []string{"-test.run=TestCoverageProcessSuccess", "--", command}
		if executed == run {
			cs = []string{"-test.run=TestCoverageProcessFailure", "--", command}
		}
		cs = append(cs, args...)
		// #nosec G204 G702 - We are in tests, we don't care
		cmd := exec.Command(os.Args[0], cs...)
		// ThreadSanitizer sleeps for a second on the way out of every
		// race-instrumented process, so that a race in a thread still finishing
		// is still reported. A helper process is a fake `go` that prints a fixed
		// answer and exits, and a suite starts many of them; there is nothing
		// here for the sleep to catch, and paying it turns a seconds-long
		// package into a minutes-long one under -race.
		cmd.Env = []string{"GO_TEST_PROCESS=1", "GORACE=atexit_sleep_ms=0"}
		executed++

		return cmd
	}
}

// profileTree returns a module root holding the files testdata/valid/coverage
// names, long enough for its blocks, so the profile matches the tree.
func profileTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Run moves into the module root. Registered after TempDir, so the directory
	// is restored before the root is removed, which Windows needs.
	t.Chdir(wd)
	if err := os.MkdirAll(filepath.Join(root, "path"), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"file1.go", "file2.go"} {
		if err := os.WriteFile(filepath.Join(root, "path", f), []byte(strings.Repeat("\n", 60)), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestCoverageReusesProvidedProfile(t *testing.T) {
	viper.Set(configuration.UnleashCoverageProfileKey, "testdata/valid/coverage")
	viper.Set(configuration.UnleashCoverageElapsedKey, "2m42s")
	defer viper.Reset()

	holder := &commandHolder{}
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       profileTree(t),
		CallingDir: "path",
	}
	cov := coverage.NewWithCmd(fakeExecCommandSuccess(holder), "workdir", mod)

	got, err := cov.Run()
	if err != nil {
		t.Fatal(err)
	}

	want := coverage.Profile{
		"file1.go": {
			{StartLine: 47, StartCol: 2, EndLine: 48, EndCol: 16},
		},
		"file2.go": {
			{StartLine: 52, StartCol: 2, EndLine: 53, EndCol: 16},
		},
	}
	if !cmp.Equal(got.Profile, want) {
		t.Error(cmp.Diff(got.Profile, want))
	}
	if wantElapsed := 2*time.Minute + 42*time.Second; got.Elapsed != wantElapsed {
		t.Errorf("expected elapsed %v, got %v", wantElapsed, got.Elapsed)
	}

	// The whole point of the flag: the test suite must not be run again. Only
	// the module download survives, since the mutant test runs still need it.
	if len(holder.events) != 1 {
		t.Fatalf("expected only 'go mod download' to be executed, got %d commands", len(holder.events))
	}
	if gotCmd := strings.Join(holder.events[0].args, " "); gotCmd != "mod download" {
		t.Errorf("expected 'go mod download', got 'go %s'", gotCmd)
	}
}

func TestCoverageProvidedProfileFails(t *testing.T) {
	testCases := []struct {
		name    string
		profile string
		elapsed string
	}{
		{name: "elapsed not set", profile: "testdata/valid/coverage", elapsed: ""},
		{name: "elapsed not a duration", profile: "testdata/valid/coverage", elapsed: "ages"},
		{name: "elapsed not positive", profile: "testdata/valid/coverage", elapsed: "0s"},
		{name: "profile does not exist", profile: "testdata/valid/not-there", elapsed: "1s"},
		{name: "profile not parseable", profile: "testdata/invalid/coverage", elapsed: "1s"},
	}
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       ".",
		CallingDir: "path",
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			viper.Set(configuration.UnleashCoverageProfileKey, tc.profile)
			viper.Set(configuration.UnleashCoverageElapsedKey, tc.elapsed)
			defer viper.Reset()
			// A tree the profile matches, so each case fails for its own reason.
			mod := mod
			mod.Root = profileTree(t)

			cov := coverage.NewWithCmd(fakeExecCommandSuccess(nil), "workdir", mod)

			if _, err := cov.Run(); err == nil {
				t.Error("expected run to report an error")
			}
		})
	}

	t.Run("go mod download fails", func(t *testing.T) {
		viper.Set(configuration.UnleashCoverageProfileKey, "testdata/valid/coverage")
		viper.Set(configuration.UnleashCoverageElapsedKey, "1s")
		defer viper.Reset()
		mod := mod
		mod.Root = profileTree(t)

		cov := coverage.NewWithCmd(fakeExecCommandFailure(0), "workdir", mod)

		if _, err := cov.Run(); err == nil {
			t.Error("expected run to report an error")
		}
	})
}
