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
	"encoding/json"
	"fmt"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// The fixture is the shape that makes cross-package selection worth having: the
// clamp on vm.go:7 is executed only by a test in the root package, and the vm
// package's own test never reaches it.
const (
	clampedLine   = 7
	uncoveredLine = 20
)

// pkgDirsEnv carries the fixture's package directories, which must exist, to
// the helper process that fakes `go list`.
const pkgDirsEnv = "GREMLINS_TEST_PKG_ROOT"

// buildIDsEnv lets a test decide what `go tool buildid` reports for each
// package, which is how it controls whether the cache hits.
const buildIDsEnv = "GREMLINS_TEST_BUILD_IDS"

// invocationLogEnv names a file the helper logs its commands to, which tells a
// cache hit from a rebuild.
const invocationLogEnv = "GREMLINS_TEST_INVOCATION_LOG"

// listOnlyEnv narrows the faked `go list` to one package, as a scoped run sees it.
const listOnlyEnv = "GREMLINS_TEST_LIST_ONLY"

// concurrencyDirEnv names a directory each test run marks itself running in for
// a moment, appending to <dir>/peaks how many runs it saw at once. failOnceEnv
// and skipOnceEnv name a test whose first run fails or skips, as one sharing a
// resource with the tests beside it might, and whose later runs pass.
// extraTestEnv adds a third test to the root package.
const (
	concurrencyDirEnv = "GREMLINS_TEST_CONCURRENCY_DIR"
	failOnceEnv       = "GREMLINS_TEST_FAIL_ONCE"
	skipOnceEnv       = "GREMLINS_TEST_SKIP_ONCE"
	extraTestEnv      = "GREMLINS_TEST_EXTRA_TEST"
	// goFlagsEnv is what the fake `go env` reports as GOFLAGS.
	goFlagsEnv = "GREMLINS_TEST_GOFLAGS"
	// editOnCompileEnv is "file|old|new": an edit the fake compile makes to a
	// fixture file, as a developer saving during a run would.
	editOnCompileEnv = "GREMLINS_TEST_EDIT_ON_COMPILE"
)

func fixtureRoot(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	for _, d := range []string{"root", "vm", "empty", "calc"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o750); err != nil {
			t.Fatalf("cannot create the fixture directory: %v", err)
		}
	}
	writeFixture(t, filepath.Join(root, "vm", "vm.go"), vmSource)
	writeFixture(t, filepath.Join(root, "calc", "calc.go"), calcSource)
	writeFixture(t, filepath.Join(root, "calc", "double_test.go"), doubleTestSource)
	writeFixture(t, filepath.Join(root, "calc", "triple_test.go"), tripleTestSource)

	return root
}

func writeFixture(t *testing.T, path, content string) {
	t.Helper()

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("cannot write the fixture source: %v", err)
	}
}

// vmSource is the vm package, which calc's tests link.
const vmSource = `package vm

func Size(v []int) int {
	return len(v)
}
`

// The calc package is the fixture for re-mapping only the tests a change
// reaches. Its profiles name only its own file, as a run without
// --cross-package records them.
const (
	// calcSource declares Double over lines 3-5 and Triple over lines 7-9.
	calcSource = `package calc

func Double(n int) int {
	return n * 2
}

func Triple(n int) int {
	return n * 3
}
`
	// calcSourceDoubleGrown adds a line to Double, which pushes Triple down by
	// one without changing it.
	calcSourceDoubleGrown = `package calc

func Double(n int) int {
	m := n
	return m * 2
}

func Triple(n int) int {
	return n * 3
}
`
	doubleTestSource = `package calc

import "testing"

func TestDouble(t *testing.T) {
	if Double(2) != 4 {
		t.Fail()
	}
}
`
	tripleTestSource = `package calc

import "testing"

func TestTriple(t *testing.T) {
	if Triple(2) != 6 {
		t.Fail()
	}
}
`
	profileDouble = "mode: set\n" +
		"example.com/calc/calc.go:3.24,5.2 1 1\n" +
		"example.com/calc/calc.go:7.24,9.2 1 0\n"
	profileTriple = "mode: set\n" +
		"example.com/calc/calc.go:7.24,9.2 1 1\n"
)

// tripleEndLine is Triple's last line once Double has grown, which a kept
// mapping covers only if it was moved with its code.
const tripleEndLine = 10

func buildMap(t *testing.T, helper string, opts ...coverage.Option) *coverage.TestMap {
	t.Helper()

	return buildMapEnv(t, helper, "", nil, opts...)
}

// buildMapEnv is buildMap with an invocation log and extra environment for the
// fake go and the test binaries it stands in for.
func buildMapEnv(t *testing.T, helper, logPath string, env []string, opts ...coverage.Option) *coverage.TestMap {
	t.Helper()

	tm, _ := buildMapLogged(t, helper, logPath, env, opts...)

	return tm
}

// buildMapLogged is buildMapEnv that also returns what the map logged.
func buildMapLogged(t *testing.T, helper, logPath string, env []string, opts ...coverage.Option) (*coverage.TestMap, string) {
	t.Helper()

	out := &bytes.Buffer{}
	log.Reset() // Init keeps an earlier logger, which would take this one's lines
	log.Init(out, out)
	t.Cleanup(log.Reset)

	root := fixtureRoot(t)
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	// Every test gets its own cache directory: the real one belongs to whoever
	// is running the suite, and a shared one would let one test answer another.
	cov := coverage.NewWithCmd(fakeGoCommandWith(helper, root, "", logPath, "", env...), t.TempDir(), mod,
		append([]coverage.Option{coverage.WithTestMapCacheDir(t.TempDir())}, opts...)...)

	tm, err := cov.BuildTestMap()
	if err != nil {
		t.Fatalf("BuildTestMap() error: %v", err)
	}

	return tm, out.String()
}

func TestBuildTestMap(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcess")

	t.Run("maps every test of every package", func(t *testing.T) {
		if got := tm.Len(); got != 3 {
			t.Errorf("want 3 tests mapped, got %d", got)
		}
	})

	t.Run("finds the test in another package that executes the line", func(t *testing.T) {
		pos := token.Position{Filename: "vm/vm.go", Line: clampedLine, Column: 3}

		want := []coverage.TestID{{Pkg: "example.com", Name: "TestRangeDescending"}}
		if diff := cmp.Diff(want, tm.TestsFor(pos)); diff != "" {
			t.Errorf("TestsFor() mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("orders the tests by package, then name", func(t *testing.T) {
		pos := token.Position{Filename: "vm/vm.go", Line: 5, Column: 3}

		want := []coverage.TestID{
			{Pkg: "example.com", Name: "TestRangeAscending"},
			{Pkg: "example.com", Name: "TestRangeDescending"},
			{Pkg: "example.com/vm", Name: "TestSizeAscending"},
		}
		if diff := cmp.Diff(want, tm.TestsFor(pos)); diff != "" {
			t.Errorf("TestsFor() mismatch (-want +got):\n%s", diff)
		}
		if got := want[2].String(); got != "example.com/vm.TestSizeAscending" {
			t.Errorf("String() = %q", got)
		}
	})

	t.Run("does not select a test that never executes the line", func(t *testing.T) {
		pos := token.Position{Filename: "vm/vm.go", Line: uncoveredLine, Column: 3}

		if got := tm.TestsFor(pos); len(got) != 0 {
			t.Errorf("want no tests, got %v", got)
		}
	})

	t.Run("the union holds what any test executed, once", func(t *testing.T) {
		union := tm.Union()

		if !union.IsCovered(token.Position{Filename: "vm/vm.go", Line: clampedLine, Column: 3}) {
			t.Error("expected the union to cover the line only one test executes")
		}
		if got := len(union["vm/vm.go"]); got != 2 {
			t.Errorf("want the two distinct blocks of vm.go, got %d", got)
		}
	})

	t.Run("a package whose tests all mapped can be selected from", func(t *testing.T) {
		if !tm.Mapped("example.com") || !tm.Mapped("example.com/vm") {
			t.Error("expected both packages to be mapped")
		}
	})

	// Nothing to map is a complete answer, not a missing one — and saying so is
	// what lets a mutant there be judged by covering tests in other packages.
	t.Run("a package with no test files is mapped by having no tests", func(t *testing.T) {
		if !tm.Mapped("example.com/empty") {
			t.Error("expected a package with no test files to report as mapped")
		}
	})

	t.Run("a package that was never listed is not mapped", func(t *testing.T) {
		if tm.Mapped("example.com/absent") {
			t.Error("expected an unknown package to report as unmapped")
		}
	})

	t.Run("knows how long each test took, added up", func(t *testing.T) {
		asc, okAsc := tm.RunTime("example.com", []string{"TestRangeAscending"})
		desc, okDesc := tm.RunTime("example.com", []string{"TestRangeDescending"})
		both, ok := tm.RunTime("example.com", []string{"TestRangeAscending", "TestRangeDescending"})
		if !okAsc || !okDesc || !ok || asc <= 0 || desc <= 0 || both != asc+desc {
			t.Errorf("got %s (%t) + %s (%t) = %s (%t), want two times and their sum", asc, okAsc, desc, okDesc, both, ok)
		}
	})

	t.Run("a name the package has no test of adds nothing", func(t *testing.T) {
		if got, ok := tm.RunTime("example.com/vm", []string{"TestRangeAscending"}); !ok || got != 0 {
			t.Errorf("got %s (%t), want 0 (true)", got, ok)
		}
		alone, _ := tm.RunTime("example.com", []string{"TestRangeAscending"})
		if got, ok := tm.RunTime("example.com", []string{"TestAbsent", "TestRangeAscending"}); !ok || got != alone {
			t.Errorf("got %s (%t), want the other test's %s (true)", got, ok, alone)
		}
	})

	t.Run("a package that was not mapped has no time", func(t *testing.T) {
		if _, ok := tm.RunTime("example.com/absent", []string{"TestRangeAscending"}); ok {
			t.Error("want no time for an unmapped package")
		}
	})
}

func TestBuildTestMapLeavesAPackageUnmappedWhenATestCannotBeRun(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcessFailingTest")

	// Half a package is worse than none of it: what is missing from the map is
	// exactly what selection would silently skip, so the package must fall back
	// to its whole suite.
	if tm.Mapped("example.com") {
		t.Error("expected the package holding the unrunnable test to be unmapped")
	}
	if !tm.Mapped("example.com/vm") {
		t.Error("expected the other package to still be mapped")
	}
	if got := tm.Len(); got != 1 {
		t.Errorf("want only the mapped package's single test, got %d", got)
	}
}

// Each mapping run gets go test's default timeout, so a hanging test fails
// rather than stalls the map.
func TestBuildTestMapRunsEachTestWithATimeout(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	buildMapEnv(t, "TestTestMapHelperProcess", logPath, nil)

	n := 0
	for _, l := range logLines(t, logPath) {
		if timeout, ok := strings.CutPrefix(l, "timeout "); ok {
			n++
			if timeout != "10m0s" {
				t.Errorf("want -test.timeout 10m0s, got %q", timeout)
			}
		}
	}
	if n != 3 {
		t.Errorf("want a timeout on each of the 3 runs, got %d", n)
	}
}

// A binary with no build ID is reported, and one with an ID is not.
func TestBuildTestMapLogsAMissingBuildID(t *testing.T) {
	const want = "cannot identify the test binary of"

	if _, out := buildMapLogged(t, "TestTestMapHelperProcessNoBuildID", "", nil); !strings.Contains(out, want) {
		t.Errorf("want %q in the log, got:\n%s", want, out)
	}
	if _, out := buildMapLogged(t, "TestTestMapHelperProcess", "", nil); strings.Contains(out, want) {
		t.Errorf("want no %q in the log, got:\n%s", want, out)
	}
}

// Every test that cannot be mapped is reported, not only the first.
func TestBuildTestMapLogsEveryTestItCannotMap(t *testing.T) {
	_, out := buildMapLogged(t, "TestTestMapHelperProcessTwoFailingTests", "", nil)

	for _, name := range []string{"TestRangeAscending", "TestRangeDescending"} {
		if want := "cannot map example.com." + name; !strings.Contains(out, want) {
			t.Errorf("want %q in the log, got:\n%s", want, out)
		}
	}
}

func TestBuildTestMapLeavesAPackageUnmappedWhenItsTestsCannotCompile(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcessCompileFailure")

	if tm.Mapped("example.com") {
		t.Error("expected the package whose tests do not compile to be unmapped")
	}
	if !tm.Mapped("example.com/vm") {
		t.Error("expected the other package to still be mapped")
	}
}

func TestBuildTestMapLeavesAPackageUnmappedWhenItsTestsCannotBeListed(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcessUnlistableTests")

	if tm.Mapped("example.com") {
		t.Error("expected the package whose tests cannot be listed to be unmapped")
	}
	if !tm.Mapped("example.com/vm") {
		t.Error("expected the other package to still be mapped")
	}
}

func TestBuildTestMapLeavesAPackageUnmappedWhenATestWritesNoProfile(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcessMissingProfile")

	if tm.Mapped("example.com") {
		t.Error("expected the package with a test that wrote no profile to be unmapped")
	}
}

func TestBuildTestMapPassesTheBuildTags(t *testing.T) {
	viper.Set(configuration.UnleashTagsKey, "integration")
	defer viper.Reset()

	tm := buildMap(t, "TestTestMapHelperProcessRequiresTags")

	if !tm.Mapped("example.com") || !tm.Mapped("example.com/vm") {
		t.Error("expected both packages to be mapped with the build tags")
	}
}

func TestBuildTestMapFailsWhenThePackagesCannotBeListed(t *testing.T) {
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	defer log.Reset()

	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	cov := coverage.NewWithCmd(
		fakeGoCommand("TestTestMapHelperProcessListFailure", fixtureRoot(t)), t.TempDir(), mod,
		coverage.WithTestMapCacheDir(t.TempDir()))

	if _, err := cov.BuildTestMap(); err == nil {
		t.Error("expected an error when the packages cannot be listed")
	}
}

const (
	// TestRangeDescending is the only test that reaches the clamp.
	profileRangeDescending = "mode: set\n" +
		"example.com/root.go:6.26,6.50 1 1\n" +
		"example.com/vm/vm.go:4.29,6.15 2 1\n" +
		"example.com/vm/vm.go:6.15,8.3 1 1\n"
	profileRangeAscending = "mode: set\n" +
		"example.com/root.go:6.26,6.50 1 1\n" +
		"example.com/vm/vm.go:4.29,6.15 2 1\n"
	profileSizeAscending = "mode: set\n" +
		"example.com/vm/vm.go:4.29,6.15 2 1\n"
)

func fakeGoCommand(helper, pkgRoot string) func(command string, args ...string) *exec.Cmd {
	return fakeGoCommandWith(helper, pkgRoot, "", "", "")
}

func fakeGoCommandWith(helper, pkgRoot, buildIDs, logPath, listOnly string, extraEnv ...string) func(command string, args ...string) *exec.Cmd {
	return func(command string, args ...string) *exec.Cmd {
		cs := []string{"-test.run=" + helper, "--", command}
		cs = append(cs, args...)
		// #nosec G204 G702 - We are in tests, we don't care
		cmd := exec.Command(os.Args[0], cs...)
		cmd.Env = []string{
			"GO_TEST_PROCESS=1",
			// Skip ThreadSanitizer's one-second exit sleep: the builder starts
			// hundreds of these fake processes under -race.
			"GORACE=atexit_sleep_ms=0",
			pkgDirsEnv + "=" + pkgRoot,
			buildIDsEnv + "=" + buildIDs,
			invocationLogEnv + "=" + logPath,
			listOnlyEnv + "=" + listOnly,
		}
		cmd.Env = append(cmd.Env, extraEnv...)

		return cmd
	}
}

// TestTestMapHelperProcess stands in for the go command and for the test
// binaries it compiles: it answers `go list`, pretends to compile, lists the
// tests of the binary it is impersonating, and writes the profile a per-test
// coverage run would produce.
func TestTestMapHelperProcess(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{})
}

func TestTestMapHelperProcessFailingTest(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{failingTests: []string{"TestRangeAscending"}})
}

func TestTestMapHelperProcessTwoFailingTests(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{failingTests: []string{"TestRangeAscending", "TestRangeDescending"}})
}

func TestTestMapHelperProcessCompileFailure(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{uncompilablePkg: "example.com"})
}

func TestTestMapHelperProcessListFailure(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	if command(os.Args) == "go" && hasFlag(os.Args, "list") {
		fmt.Fprintln(os.Stderr, "cannot load package")
		os.Exit(1) // skipcq: RVV-A0003
	}
	respondAsGo(t, fault{})
}

func TestTestMapHelperProcessUnlistableTests(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{unlistablePkg: "example.com"})
}

func TestTestMapHelperProcessMissingProfile(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{noProfileTest: "TestRangeAscending"})
}

func TestTestMapHelperProcessNoWorkDir(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{noWorkDir: true})
}

func TestTestMapHelperProcessNoBuildID(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{noBuildID: true})
}

func TestTestMapHelperProcessNoDeps(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{noDeps: true})
}

func TestTestMapHelperProcessNoGoEnv(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{noGoEnv: true})
}

func TestTestMapHelperProcessRequiresTags(t *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	respondAsGo(t, fault{requiredTags: "integration"})
}

// fault is what the fake go gets wrong; the zero value gets nothing wrong.
type fault struct {
	failingTests    []string
	noProfileTest   string
	uncompilablePkg string
	unlistablePkg   string
	// noWorkDir removes Gremlins' work dir once the tests are listed.
	noWorkDir    bool
	requiredTags string
	noBuildID    bool
	noDeps       bool
	noGoEnv      bool
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1) // skipcq: RVV-A0003
}

// listPackagesAsGo writes what `go list -f` would, narrowed to one package when
// only is set.
//
//nolint:cyclop,gocognit // it stands in for several commands; splitting it hides the shape
func listPackagesAsGo(root, only string) {
	lines := []struct{ path, dir, counts string }{
		{"example.com", "root", "2\t0"},
		{"example.com/vm", "vm", "1\t0"},
		{"example.com/empty", "empty", "0\t0"},
		{"example.com/calc", "calc", "2\t0"},
	}
	for _, l := range lines {
		// calc is listed only when asked for, so the whole module keeps its shape.
		if (only == "" && l.path != "example.com/calc") || l.path == only {
			fmt.Fprintf(os.Stdout, "%s\t%s\t%s\n", l.path, filepath.Join(root, l.dir), l.counts)
		}
	}
}

func respondAsGo(t *testing.T, f fault) {
	t.Helper()

	cmd := command(os.Args)
	root := os.Getenv(pkgDirsEnv)

	if cmd == "go" && hasFlag(os.Args, "tool") && hasFlag(os.Args, "buildid") {
		if f.noBuildID {
			fail("buildid: no build ID")
		}
		fmt.Fprintln(os.Stdout, buildIDFor(os.Args[len(os.Args)-1]))
		os.Exit(0) // skipcq: RVV-A0003
	}

	if cmd == "go" && f.requiredTags != "" && flagValue(os.Args, "-tags") != f.requiredTags {
		fail("build constraints exclude all Go files")
	}

	if cmd == "go" {
		respondAboutTheBuild(root, f)
	}

	if cmd == "go" && hasFlag(os.Args, "list") {
		listPackagesAsGo(root, os.Getenv(listOnlyEnv))
		os.Exit(0) // skipcq: RVV-A0003
	}

	if cmd == "go" && hasFlag(os.Args, "-c") {
		out := flagValue(os.Args, "-o")
		if f.uncompilablePkg != "" && strings.HasSuffix(out, binaryName(f.uncompilablePkg)) {
			fmt.Fprintln(os.Stderr, "build failed")
			os.Exit(1) // skipcq: RVV-A0003
		}
		editOnCompile(root)
		recordInvocation("compile " + flagValue(os.Args, "-coverpkg"))
		writeOrDie(out, "#!/bin/false\n")
		os.Exit(0) // skipcq: RVV-A0003
	}

	if hasFlag(os.Args, "-test.list") {
		if f.noWorkDir {
			_ = os.RemoveAll(filepath.Dir(cmd)) // #nosec G703 - the work dir of this test's own build
		}
		if f.unlistablePkg != "" && strings.HasSuffix(cmd, binaryName(f.unlistablePkg)) {
			fail("cannot list")
		}
		switch {
		case strings.HasSuffix(cmd, binaryName("example.com/vm")):
			fmt.Fprint(os.Stdout, "TestSizeAscending\nwarning: GOCOVERDIR not set, no coverage data emitted\n")
		case strings.HasSuffix(cmd, binaryName("example.com/calc")):
			fmt.Fprint(os.Stdout, "TestDouble\nTestTriple\n")
		default:
			fmt.Fprint(os.Stdout, "TestRangeDescending\nTestRangeAscending\n")
			if os.Getenv(extraTestEnv) != "" {
				fmt.Fprint(os.Stdout, "TestRangeExtra\n")
			}
		}
		os.Exit(0) // skipcq: RVV-A0003
	}

	run := strings.Trim(flagValue(os.Args, "-test.run"), "^$")
	// A group (--test-map-groups) names its tests as (?:A|B).
	members := strings.Split(strings.TrimSuffix(strings.TrimPrefix(run, "(?:"), ")"), "|")
	recordInvocation("run " + run)
	recordInvocation("profile " + flagValue(os.Args, "-test.coverprofile"))
	recordInvocation("timeout " + flagValue(os.Args, "-test.timeout"))
	if hasFlag(os.Args, "-test.v") {
		recordInvocation("verbose " + run)
	}
	markRunning(run)
	skipped := failOrSkipOnce(root, members)
	if run == f.noProfileTest {
		os.Exit(0) // skipcq: RVV-A0003
	}
	for _, m := range members {
		if slices.Contains(f.failingTests, m) {
			fail("--- FAIL: " + m)
		}
	}
	profiles := map[string]string{
		"TestRangeDescending": profileRangeDescending,
		"TestRangeAscending":  profileRangeAscending,
		"TestSizeAscending":   profileSizeAscending,
		"TestRangeExtra":      profileRangeAscending,
		"TestDouble":          profileDouble,
		"TestTriple":          profileTriple,
	}
	profile := "mode: set\n"
	for _, m := range members {
		one, ok := profiles[m]
		if !ok {
			fail("unexpected -test.run " + run)
		}
		if !slices.Contains(skipped, m) {
			profile += strings.TrimPrefix(one, "mode: set\n")
		}
	}
	writeOrDie(flagValue(os.Args, "-test.coverprofile"), profile)
	os.Exit(0) // skipcq: RVV-A0003
}

// editOnCompile makes the edit editOnCompileEnv asks for, if any.
func editOnCompile(root string) {
	file, edit, ok := strings.Cut(os.Getenv(editOnCompileEnv), "|")
	if !ok {
		return
	}
	old, replacement, _ := strings.Cut(edit, "|")
	path := filepath.Join(root, filepath.FromSlash(file))
	data, err := os.ReadFile(path) // #nosec G304 G703 - the path is this test's own fixture root
	if err != nil {
		fail(err.Error())
	}
	writeOrDie(path, strings.Replace(string(data), old, replacement, 1))
}

// respondAboutTheBuild answers `go list -deps` and `go env`, if asked either.
func respondAboutTheBuild(root string, f fault) {
	if hasFlag(os.Args, "list") && hasFlag(os.Args, "-deps") {
		if f.noDeps {
			fail("cannot list the dependencies")
		}
		listDepsAsGo(root, os.Args)
		os.Exit(0) // skipcq: RVV-A0003
	}
	if hasFlag(os.Args, "env") {
		if f.noGoEnv {
			fail("cannot read the environment")
		}
		// A toolchain and module cache the fixture is not inside.
		fmt.Fprintf(os.Stdout, `{"GOROOT": "/nonexistent/goroot", "GOMODCACHE": "/nonexistent/modcache", "GOVERSION": "go-fixture", "GOFLAGS": %q}`,
			os.Getenv(goFlagsEnv))
		os.Exit(0) // skipcq: RVV-A0003
	}
}

// listDepsAsGo writes what `go list -deps -test -json` would of the packages
// named: each one's test main, and the packages that links, with their
// directories and the files they embed. Go writes its diagnostics to stderr.
func listDepsAsGo(root string, args []string) {
	dirOf := map[string]string{"example.com/vm": "vm", "example.com/calc": "calc"}
	for _, pkg := range args {
		if !strings.HasPrefix(pkg, "example.com") {
			continue
		}
		dir, ok := dirOf[pkg]
		if !ok {
			dir = "root"
		}
		variant := pkg + " [" + pkg + ".test]"
		deps := []string{variant, "testing"}
		if pkg != "example.com/vm" {
			deps = append(deps, "example.com/vm")
		}
		var embeds []string
		// #nosec G703 - the path is this test's own fixture root
		if _, err := os.Stat(filepath.Join(root, dir, "data", "answer.txt")); err == nil {
			embeds = append(embeds, "data/answer.txt")
		}
		enc := json.NewEncoder(os.Stdout)
		_ = enc.Encode(map[string]any{"ImportPath": pkg + ".test", "Deps": deps})
		_ = enc.Encode(map[string]any{"ImportPath": variant, "Dir": filepath.Join(root, dir), "EmbedFiles": embeds})
		_ = enc.Encode(map[string]any{"ImportPath": "example.com/vm", "Dir": filepath.Join(root, "vm")})
		_ = enc.Encode(map[string]any{"ImportPath": "testing", "Dir": "/nonexistent/goroot/src/testing"})
	}
	fmt.Fprintln(os.Stderr, "go: downloading example.com/thing v1.0.0")
}

// buildIDFor reports the build ID the test chose for the package this binary
// belongs to, defaulting to one derived from the binary itself so that a test
// that does not care still gets a stable answer.
func buildIDFor(binary string) string {
	for _, pair := range strings.Split(os.Getenv(buildIDsEnv), ",") {
		pkg, id, ok := strings.Cut(pair, "=")
		if ok && strings.HasSuffix(binary, binaryName(pkg)) {
			return id
		}
	}

	return "buildid-of-" + filepath.Base(binary)
}

// failOrSkipOnce fails or skips the first run of each test failOnceEnv or
// skipOnceEnv names, comma-separated, leaving a marker in root so its later
// runs pass. It returns the tests this run skipped.
func failOrSkipOnce(root string, members []string) []string {
	first := func(env, what string) []string {
		var tests []string
		for _, m := range members {
			marker := filepath.Join(root, "."+what+"-once-"+m)
			// #nosec G703 - the path is this test's own fixture root
			if _, err := os.Stat(marker); !os.IsNotExist(err) || !slices.Contains(strings.Split(os.Getenv(env), ","), m) {
				continue
			}
			writeOrDie(marker, "")
			tests = append(tests, m)
		}

		return tests
	}
	if failed := first(failOnceEnv, "failed"); len(failed) > 0 {
		fail("--- FAIL: " + failed[0] + " (once)")
	}
	skipped := first(skipOnceEnv, "skipped")
	// As the testing package reports a skip: only under -test.v.
	if hasFlag(os.Args, "-test.v") {
		for _, m := range skipped {
			fmt.Fprintln(os.Stdout, "--- SKIP: "+m+" (0.00s)")
		}
	}

	return skipped
}

// markRunning holds a marker for this run in the concurrency directory long
// enough for runs beside it to see it, and records how many it saw.
func markRunning(run string) {
	dir := os.Getenv(concurrencyDirEnv)
	if dir == "" {
		return
	}
	// A group's names are joined by "|", which Windows allows in no file name.
	mine := filepath.Join(dir, strings.ReplaceAll(run, "|", "+")+".running")
	writeOrDie(mine, "")
	// Sampled for a second, so runs that start a little apart still meet.
	seen := 0
	for range 20 {
		running, _ := filepath.Glob(filepath.Join(dir, "*.running"))
		seen = max(seen, len(running))
		time.Sleep(50 * time.Millisecond)
	}
	// #nosec G304 G703 - the path comes from the environment this test process was given
	f, err := os.OpenFile(filepath.Join(dir, "peaks"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		fmt.Fprintln(f, seen)
		_ = f.Close()
	}
	_ = os.Remove(mine) // #nosec G703 - the marker this process wrote above
}

// recordInvocation appends to the file a test is watching, if it asked for one.
func recordInvocation(line string) {
	path := os.Getenv(invocationLogEnv)
	if path == "" {
		return
	}
	// #nosec G304 G702 G703 - the path comes from the environment this test process was given
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	fmt.Fprintln(f, line)
}

// binaryName mirrors the name the builder gives a package's test binary.
func binaryName(importPath string) string {
	return strings.NewReplacer("/", "_", ".", "_").Replace(importPath) + ".test"
}

func writeOrDie(path, content string) {
	// #nosec G306 G703 - the path comes from the arguments this test process gave itself
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1) // skipcq: RVV-A0003
	}
}

// command returns what the process under test was asked to run, which is the
// argument right after the "--" separator.
func command(args []string) string {
	for i, a := range args {
		if a == "--" && i+1 < len(args) {
			return args[i+1]
		}
	}

	return ""
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}

	return false
}

func flagValue(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}

	return ""
}
