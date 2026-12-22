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

package coverage_test

import (
	"bytes"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/log"
)

// edit rewrites one of the fixture's files, standing for the change under test.
func (h *cacheHarness) edit(rel, content string) {
	h.t.Helper()

	path := filepath.Join(h.pkgRoot, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		h.t.Fatalf("cannot edit the fixture: %v", err)
	}
}

// changedCalc is the build ID an edit to calc gives its test binary.
const changedCalc = "example.com/calc=changed-by-an-edit"

func calcPos(line int) token.Position {
	return token.Position{Filename: "calc/calc.go", Line: line, Column: 1}
}

// buildCalc maps the calc package alone, as a run scoped to it does.
func (h *cacheHarness) buildCalc(helper, buildIDs string) *coverage.TestMap {
	h.t.Helper()

	h.only = "example.com/calc"
	defer func() { h.only = "" }()

	return h.build(helper, buildIDs)
}

func bothCalcTests() []string {
	return []string{"TestDouble", "TestTriple"}
}

func TestAChangeReMapsOnlyTheTestsThatExecutedIt(t *testing.T) {
	h := newCacheHarness(t)

	first := h.buildCalc("TestTestMapHelperProcess", "")
	if got := first.TestsFor(calcPos(tripleEndLine)); len(got) != 0 {
		t.Fatalf("want the line below Triple uncovered before the edit, got %v", got)
	}

	h.edit("calc/calc.go", calcSourceDoubleGrown)
	second := h.buildCalc("TestTestMapHelperProcess", changedCalc)

	if diff := cmp.Diff([]string{"TestDouble"}, h.testsRun()); diff != "" {
		t.Errorf("want only the test that executed the change re-mapped (-want +got):\n%s", diff)
	}
	if want := "(1 reused from the cache)"; !strings.Contains(h.out.String(), want) {
		t.Errorf("want the kept test counted as reused, %q, in:\n%s", want, h.out.String())
	}
	if second.Len() != 2 || !second.Mapped("example.com/calc") {
		t.Errorf("want calc still mapped with 2 tests, got %d", second.Len())
	}
	kept, _ := first.RunTime("example.com/calc", []string{"TestTriple"})
	if got, ok := second.RunTime("example.com/calc", bothCalcTests()); !ok || got <= kept {
		t.Errorf("want the kept test's time and the re-mapped one's, got %s (%t)", got, ok)
	}
	// Triple did not change, but it moved down a line when Double grew.
	want := []coverage.TestID{{Pkg: "example.com/calc", Name: "TestTriple"}}
	if diff := cmp.Diff(want, second.TestsFor(calcPos(tripleEndLine))); diff != "" {
		t.Errorf("the kept mapping was not moved with its code (-want +got):\n%s", diff)
	}

	// The narrowed entry is the next run's starting point.
	h.buildCalc("TestTestMapHelperProcess", changedCalc)
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want the narrowed entry served whole, got %v run", got)
	}
}

func TestAChangeNoTestExecutedReMapsNothing(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	h.edit("calc/calc.go", calcSource+`
func Quadruple(n int) int {
	return n * 4
}
`)
	tm := h.buildCalc("TestTestMapHelperProcess", changedCalc)

	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want nothing re-mapped for a new function nothing calls, got %v", got)
	}
	if tm.Len() != 2 {
		t.Errorf("want the map still complete, got %d tests", tm.Len())
	}
}

// Coverage does not instrument test files, so a test is attributed by name.
func TestAChangedTestReMapsOnlyItself(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	h.edit("calc/triple_test.go", strings.Replace(tripleTestSource, "Triple(2) != 6", "Triple(3) != 9", 1))
	h.buildCalc("TestTestMapHelperProcess", changedCalc)

	if diff := cmp.Diff([]string{"TestTriple"}, h.testsRun()); diff != "" {
		t.Errorf("want only the changed test re-mapped (-want +got):\n%s", diff)
	}
}

func TestANewTestIsMappedAndARemovedOneDropped(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	if err := os.Remove(filepath.Join(h.pkgRoot, "calc", "triple_test.go")); err != nil {
		t.Fatal(err)
	}
	h.edit("calc/double_test.go", doubleTestSource+`
func TestTriple(t *testing.T) {
	if Triple(2) != 6 {
		t.Fail()
	}
}
`)
	tm := h.buildCalc("TestTestMapHelperProcess", changedCalc)

	// Moving a test between files is not a change to it, but losing a file is
	// a change to the shell.
	if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
		t.Errorf("tests run mismatch (-want +got):\n%s", diff)
	}
	if tm.Len() != 2 {
		t.Errorf("want 2 tests, got %d", tm.Len())
	}
}

// What is not an attributable declaration changes the whole package: a line no
// block holds can still change what the tests reaching its use site do.
func TestAChangeThatCannotBeAttributedReMapsThePackage(t *testing.T) {
	testCases := map[string]struct {
		file    string
		content string
	}{
		"a package-level constant": {"calc/calc.go", calcSource + "\nconst factor = 2\n"},
		"an added import": {"calc/triple_test.go", strings.Replace(tripleTestSource,
			`import "testing"`, "import (\n\t\"testing\"\n\t_ \"example.com/vm\"\n)", 1)},
		"a helper in a test file": {"calc/triple_test.go", tripleTestSource + `
func want(t *testing.T, got, expected int) {
	if got != expected {
		t.Fail()
	}
}
`},
		"a test another declaration calls": {"calc/triple_test.go", tripleTestSource + `
func TestTwice(t *testing.T) {
	TestTriple(t)
}
`},
		"an added method": {"calc/calc.go", calcSource + `
type counter int

func (c counter) String() string {
	return "counter"
}
`},
		"an added init": {"calc/calc.go", calcSource + "\nfunc init() {}\n"},
		"an added TestMain": {"calc/triple_test.go", tripleTestSource + `
func TestMain(m *testing.M) {
	m.Run()
}
`},
		"a file that does not parse": {"calc/broken.go", "package calc\n\nfunc {\n"},
		"a file that is not Go":      {"calc/notes.txt", "a\n"},
		"an embedded file":           {"calc/data/answer.txt", "42\n"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)
			// An embedded file below the package, which only the build sees.
			h.edit("calc/data/answer.txt", "41\n")
			h.buildCalc("TestTestMapHelperProcess", "")

			// Double changes as well, so there is always something to narrow on.
			h.edit("calc/calc.go", calcSourceDoubleGrown)
			if tc.file == "calc/calc.go" {
				tc.content = strings.Replace(tc.content, calcSource, calcSourceDoubleGrown, 1)
			}
			h.edit(tc.file, tc.content)
			h.buildCalc("TestTestMapHelperProcess", changedCalc)

			if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
				t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
			}
		})
	}
}

// A method or init that was there and changed or went away reaches past its own
// lines, as an added one does.
func TestAChangedOrRemovedInitOrMethodReMapsThePackage(t *testing.T) {
	const withExtras = calcSource + `
type counter int

func (c counter) String() string {
	return "counter"
}

func init() {}
`
	testCases := map[string]string{
		"a changed init":   strings.Replace(withExtras, "func init() {}", "func init() { _ = 1 }", 1),
		"a removed init":   strings.Replace(withExtras, "func init() {}", "", 1),
		"a removed method": strings.Replace(withExtras, "func (c counter) String() string {\n\treturn \"counter\"\n}", "", 1),
	}
	for name, content := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)
			h.edit("calc/calc.go", withExtras)
			h.buildCalc("TestTestMapHelperProcess", "")

			h.edit("calc/calc.go", content)
			h.buildCalc("TestTestMapHelperProcess", changedCalc)

			if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
				t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
			}
		})
	}
}

// Changing a method's body reaches only the tests that executed it.
func TestAChangedMethodReMapsOnlyTheTestsThatExecutedIt(t *testing.T) {
	h := newCacheHarness(t)
	withMethod := calcSource + `
type counter int

func (c counter) String() string {
	return "counter"
}
`
	h.edit("calc/calc.go", withMethod)
	h.buildCalc("TestTestMapHelperProcess", "")

	h.edit("calc/calc.go", strings.Replace(withMethod, `"counter"`, `"a counter"`, 1))
	h.buildCalc("TestTestMapHelperProcess", changedCalc)

	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want nothing re-mapped for a method no test executed, got %v", got)
	}
}

// A dependency's lines are in no profile of this package, so a change there
// keeps nothing, even beside a change the package's own map could narrow on.
func TestAChangeUnderneathAChangedPackageReMapsAllOfIt(t *testing.T) {
	testCases := map[string]func(h *cacheHarness){
		"a dependency's source": func(h *cacheHarness) {
			h.edit("vm/vm.go", vmSource+"\nfunc Extra() {}\n")
		},
		"the build environment": func(h *cacheHarness) {
			h.env = []string{goFlagsEnv + "=-tags=other"}
		},
	}
	for name, change := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)
			h.buildCalc("TestTestMapHelperProcess", "")

			h.edit("calc/calc.go", calcSourceDoubleGrown)
			change(h)
			h.buildCalc("TestTestMapHelperProcess", changedCalc)

			if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
				t.Errorf("want the package re-mapped whole (-want +got):\n%s", diff)
			}
		})
	}
}

// A change to a package the tests link, and nothing else, re-maps the whole
// package: its lines are in no profile here, so nothing can be narrowed.
func TestAChangeOutsideThePackageReMapsAllOfIt(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	h.edit("vm/vm.go", vmSource+"\nfunc Extra() {}\n")
	h.buildCalc("TestTestMapHelperProcess", changedCalc)

	if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
		t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
	}
}

// With nothing changed under a package, its binary would only be rebuilt to
// learn what the cache already says, so it is not compiled at all: not even a
// moved build ID, which only a toolchain edited in place could still move, is
// asked for.
func TestAnUnchangedPackageIsServedWithoutCompiling(t *testing.T) {
	h := newCacheHarness(t)

	first := h.buildCalc("TestTestMapHelperProcess", "")
	second := h.buildCalc("TestTestMapHelperProcess", changedCalc)

	if got := h.compiled(); len(got) != 0 {
		t.Errorf("want nothing compiled, got %v", got)
	}
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want no test run, got %v", got)
	}
	for _, line := range []int{4, 8} {
		if len(first.TestsFor(calcPos(line))) == 0 {
			t.Fatalf("line %d: want a test mapped to it", line)
		}
		if diff := cmp.Diff(first.TestsFor(calcPos(line)), second.TestsFor(calcPos(line))); diff != "" {
			t.Errorf("line %d: the served map selects other tests (-want +got):\n%s", line, diff)
		}
	}
	if tests, reused := second.Stats(); tests != 2 || reused != 2 {
		t.Errorf("want 2 tests, both reused, got %d and %d", tests, reused)
	}
}

// A change to a file the binary is not built from leaves its build ID alone: the
// entry is served after one compile, and records the new print so the next run
// needs none.
func TestAnEntryServedByBuildIDIsServedWithoutCompilingNextRun(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	h.edit("calc/notes.txt", "a\n")
	h.buildCalc("TestTestMapHelperProcess", "")
	if got := h.compiled(); len(got) != 1 {
		t.Errorf("want calc compiled once to read its build ID, got %v", got)
	}
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want no test run, got %v", got)
	}

	h.buildCalc("TestTestMapHelperProcess", "")
	if got := h.compiled(); len(got) != 0 {
		t.Errorf("want nothing compiled once the print is stored, got %v", got)
	}
}

// A print that could not be read does not replace the stored one, which later
// runs still narrow on.
func TestAnUnreadablePrintIsNotStored(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	h.buildCalc("TestTestMapHelperProcessNoGoEnv", "")
	h.edit("calc/calc.go", calcSourceDoubleGrown)
	h.buildCalc("TestTestMapHelperProcess", changedCalc)

	if diff := cmp.Diff([]string{"TestDouble"}, h.testsRun()); diff != "" {
		t.Errorf("want only the changed function's test re-mapped (-want +got):\n%s", diff)
	}
}

// A print that cannot be stored costs the next run a compile, never this run.
func TestAnEntryServedByBuildIDIsServedWhenItsPrintCannotBeStored(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions, which root ignores")
	}
	h := newCacheHarness(t)

	first := h.buildCalc("TestTestMapHelperProcess", "")
	dir := filepath.Dir(h.cacheFile("example.com/calc"))
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // G302: a read-only directory, so the write fails
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o750) }) //nolint:gosec // G302: restores a directory for cleanup
	h.edit("calc/notes.txt", "a\n")
	second := h.buildCalc("TestTestMapHelperProcess", "")

	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want no test run, got %v", got)
	}
	if first.Len() != second.Len() {
		t.Errorf("want %d tests from the cache, got %d", first.Len(), second.Len())
	}
	if want := "cannot write the test map cache for example.com/calc"; !strings.Contains(h.out.String(), want) {
		t.Errorf("want %q in the log, got:\n%s", want, h.out)
	}
}

// When what the build is made of cannot be read, nothing can be narrowed.
func TestAPackageWhoseInputsCannotBeReadIsReMappedWhole(t *testing.T) {
	for _, helper := range []string{"TestTestMapHelperProcessNoDeps", "TestTestMapHelperProcessNoGoEnv"} {
		t.Run(helper, func(t *testing.T) {
			h := newCacheHarness(t)
			out := &bytes.Buffer{}
			log.Reset()
			log.Init(out, out)

			h.buildCalc(helper, "")
			h.edit("calc/calc.go", calcSourceDoubleGrown)
			h.buildCalc(helper, changedCalc)

			if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
				t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
			}
			if !strings.Contains(out.String(), "cannot read what example.com/calc is built from") {
				t.Errorf("want the reason logged, got:\n%s", out)
			}
		})
	}
}

// Under a wider coverage scope a profile holds other packages' lines, which the
// package's own source says nothing about.
func TestAWiderCoverageScopeIsNeverNarrowed(t *testing.T) {
	testCases := map[string]func(){
		"--cross-package": func() { viper.Set(configuration.UnleashCrossPackageKey, true) },
		"--coverpkg":      func() { viper.Set(configuration.UnleashCoverPkgKey, "./...") },
	}
	for name, set := range testCases {
		t.Run(name, func(t *testing.T) {
			set()
			defer viper.Reset()
			h := newCacheHarness(t)

			h.buildCalc("TestTestMapHelperProcess", "")
			h.edit("calc/calc.go", calcSourceDoubleGrown)
			h.buildCalc("TestTestMapHelperProcess", changedCalc)

			if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
				t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
			}
		})
	}
}

// The same narrowing holds with tests running side by side.
func TestNarrowingWithMapWorkers(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	h.edit("calc/calc.go", calcSourceDoubleGrown)

	h.only = "example.com/calc"
	defer func() { h.only = "" }()
	_ = os.Remove(h.logPath)
	tm := h.buildWith("TestTestMapHelperProcess", changedCalc, coverage.WithMapWorkers(2))

	if diff := cmp.Diff([]string{"TestDouble"}, h.testsRun()); diff != "" {
		t.Errorf("tests run mismatch (-want +got):\n%s", diff)
	}
	if tm.Len() != 2 {
		t.Errorf("want 2 tests, got %d", tm.Len())
	}
}

// An edit saved while the tests compile is not in what was mapped, so it must
// read as a change on the next run.
func TestAnEditDuringTheRunIsAChangeNextRun(t *testing.T) {
	h := newCacheHarness(t)

	h.buildCalc("TestTestMapHelperProcess", "")
	h.edit("calc/calc.go", calcSourceDoubleGrown)
	h.env = []string{editOnCompileEnv + "=calc/calc.go|n * 3|n * 3 * 1"}
	h.buildCalc("TestTestMapHelperProcess", changedCalc)

	h.env = nil
	h.edit("calc/calc.go", strings.Replace(calcSourceDoubleGrown, "n * 3", "n * 3 * 1", 1)+"\nfunc Quadruple(n int) int {\n\treturn n * 4\n}\n")
	h.buildCalc("TestTestMapHelperProcess", "example.com/calc=changed-again")

	if diff := cmp.Diff([]string{"TestTriple"}, h.testsRun()); diff != "" {
		t.Errorf("want the test whose code changed mid-run re-mapped (-want +got):\n%s", diff)
	}
}

// A test can read its testdata as it runs, which no build ID covers, so a change
// there re-maps the whole package, alone or beside an edit the map could narrow.
func TestAChangedTestDataFileReMapsThePackage(t *testing.T) {
	testCases := map[string]struct {
		buildIDs string
		edit     bool
	}{
		"alone":                        {buildIDs: ""},
		"beside an edit to a function": {buildIDs: changedCalc, edit: true},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)
			h.edit("calc/testdata/fuzz/FuzzDouble/seed", "go test fuzz v1\nint(1)\n")
			h.buildCalc("TestTestMapHelperProcess", "")

			if tc.edit {
				h.edit("calc/calc.go", calcSourceDoubleGrown)
			}
			h.edit("calc/testdata/fuzz/FuzzDouble/seed", "go test fuzz v1\nint(2)\n")
			h.buildCalc("TestTestMapHelperProcess", tc.buildIDs)

			if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
				t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
			}

			h.buildCalc("TestTestMapHelperProcess", tc.buildIDs)
			if got := h.testsRun(); len(got) != 0 {
				t.Errorf("want the re-mapped package reused next run, got %v re-run", got)
			}
		})
	}
}

// Testdata that cannot be read cannot be compared, so the package is re-mapped
// whole every run and says why.
func TestUnreadableTestDataReMapsThePackage(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions, which root ignores")
	}
	h := newCacheHarness(t)
	h.edit("calc/testdata/locked/a.txt", "1\n")
	locked := filepath.Join(h.pkgRoot, "calc", "testdata", "locked")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o750) }) //nolint:gosec // G302: restores a directory for cleanup

	h.buildCalc("TestTestMapHelperProcess", "")
	h.buildCalc("TestTestMapHelperProcess", "")

	if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
		t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
	}
	if !strings.Contains(h.out.String(), "cannot read the testdata of example.com/calc") {
		t.Errorf("want the reason logged, got:\n%s", h.out)
	}
}

// Testdata that turns unreadable after a package was mapped without any is a
// change too: it reads as empty, as the absent one did.
func TestTestDataTurnedUnreadableReMapsThePackage(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions, which root ignores")
	}
	h := newCacheHarness(t)
	h.buildCalc("TestTestMapHelperProcess", "")

	h.edit("calc/testdata/locked/a.txt", "1\n")
	locked := filepath.Join(h.pkgRoot, "calc", "testdata", "locked")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o750) }) //nolint:gosec // G302: restores a directory for cleanup
	h.buildCalc("TestTestMapHelperProcess", "")

	if diff := cmp.Diff(bothCalcTests(), h.testsRun()); diff != "" {
		t.Errorf("want the whole package re-mapped (-want +got):\n%s", diff)
	}
}
