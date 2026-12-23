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
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Build IDs differ between checkouts even for the same code, since a binary
// records where it was built.
const (
	calcBuiltHere  = "example.com/calc=built-here"
	calcBuiltThere = "example.com/calc=built-there"
)

// elsewhere is a second checkout of h's module, sharing its cache directory.
// Its module root is the working directory it has its builds run in.
func (h *cacheHarness) elsewhere() *cacheHarness {
	h.t.Helper()

	other := *h
	other.pkgRoot = fixtureRoot(h.t)
	other.workDir = h.t.TempDir()

	return &other
}

func (h *cacheHarness) wantRun(want ...string) {
	h.t.Helper()

	if got := h.testsRun(); !slices.Equal(got, want) {
		h.t.Errorf("want %v run, got %v", want, got)
	}
}

func TestASecondCheckoutIsServedTheFirstOnesMap(t *testing.T) {
	here := newCacheHarness(t)
	there := here.elsewhere()

	first := here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	second := there.buildCalc("TestTestMapHelperProcess", calcBuiltThere)

	if got := there.compiled(); len(got) != 0 {
		t.Errorf("want nothing compiled, got %v", got)
	}
	there.wantRun()
	if len(first.TestsFor(calcPos(4))) == 0 || !slices.Equal(first.TestsFor(calcPos(4)), second.TestsFor(calcPos(4))) {
		t.Errorf("want the same tests selected, got %v and %v", first.TestsFor(calcPos(4)), second.TestsFor(calcPos(4)))
	}

	// The second checkout keeps the map when the first one moves on.
	here.edit("calc/testdata/in.txt", "changed\n")
	here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	here.wantRun(bothCalcTests()...)
	there.buildCalc("TestTestMapHelperProcess", calcBuiltThere)
	there.wantRun()
}

func TestASecondCheckoutReMapsOnlyWhatDiffers(t *testing.T) {
	here := newCacheHarness(t)
	there := here.elsewhere()

	here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	there.edit("calc/calc.go", calcSourceDoubleGrown)
	there.buildCalc("TestTestMapHelperProcess", calcBuiltThere)

	there.wantRun("TestDouble")
}

func TestASecondCheckoutWithOtherTestDataReMapsThePackage(t *testing.T) {
	here := newCacheHarness(t)
	there := here.elsewhere()

	here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	there.edit("calc/testdata/in.txt", "other\n")
	there.buildCalc("TestTestMapHelperProcess", calcBuiltThere)

	there.wantRun(bothCalcTests()...)
}

// A checkout brought up to date takes the map of one that already was.
func TestAnOutOfDateMapGivesWayToAnotherCheckoutsCurrentOne(t *testing.T) {
	here := newCacheHarness(t)
	there := here.elsewhere()

	there.edit("calc/calc.go", calcSourceDoubleGrown)
	there.buildCalc("TestTestMapHelperProcess", calcBuiltThere)
	// The later map is this checkout's own, which has testdata of its own.
	here.edit("calc/testdata/in.txt", "old\n")
	here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	here.wantRun(bothCalcTests()...)
	if err := os.RemoveAll(filepath.Join(here.pkgRoot, "calc", "testdata")); err != nil {
		t.Fatal(err)
	}
	here.edit("calc/calc.go", calcSourceDoubleGrown)
	here.buildCalc("TestTestMapHelperProcess", changedCalc)

	if got := here.compiled(); len(got) != 0 {
		t.Errorf("want nothing compiled, got %v", got)
	}
}

// With no map of the current code anywhere, a checkout narrows from its own,
// which is likelier to be close.
func TestAnOutOfDateMapIsNotReplacedByAnotherOutOfDateOne(t *testing.T) {
	here := newCacheHarness(t)
	there := here.elsewhere()

	here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	there.edit("calc/calc.go", strings.Replace(strings.Replace(calcSource, "n * 2", "n + n", 1), "n * 3", "n + n + n", 1))
	there.buildCalc("TestTestMapHelperProcess", calcBuiltThere)
	here.edit("calc/calc.go", calcSourceDoubleGrown)
	here.buildCalc("TestTestMapHelperProcess", changedCalc)

	here.wantRun("TestDouble")
}

func TestTheLatestOfTheOtherCheckoutsIsTaken(t *testing.T) {
	stale := newCacheHarness(t)
	current, here := stale.elsewhere(), stale.elsewhere()

	stale.edit("calc/testdata/in.txt", "old\n")
	stale.buildCalc("TestTestMapHelperProcess", calcBuiltThere)
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale.cacheFile("example.com/calc"), hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}
	current.buildCalc("TestTestMapHelperProcess", calcBuiltThere)
	here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)

	here.wantRun()
}

func TestAMapThatCannotBeKeptIsStillServed(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions, which root ignores")
	}
	here := newCacheHarness(t)
	there := here.elsewhere()

	here.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	checkouts := filepath.Dir(filepath.Dir(here.cacheFile("example.com/calc")))
	if err := os.Chmod(checkouts, 0o500); err != nil { //nolint:gosec // G302: a read-only directory, so the write fails
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(checkouts, 0o750) }) //nolint:gosec // G302: restores a directory for cleanup
	there.buildCalc("TestTestMapHelperProcess", calcBuiltThere)

	there.wantRun()
	if want := "cannot write the test map cache for example.com/calc"; !strings.Contains(there.out.String(), want) {
		t.Errorf("want %q in the log, got:\n%s", want, there.out)
	}
}
