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
	"fmt"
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

// The maps of checkouts in a new directory each time don't pile up, and equal
// ones take the space of one.
func TestOldCheckoutsMapsAreForgotten(t *testing.T) {
	first := newCacheHarness(t)
	first.buildCalc("TestTestMapHelperProcess", calcBuiltHere)
	file := first.cacheFile("example.com/calc")
	checkouts := filepath.Dir(filepath.Dir(file))
	for i := range 12 {
		mapped := time.Now().Add(-time.Duration(i+1) * time.Hour)
		old := filepath.Join(checkouts, fmt.Sprintf("old%02d", i), filepath.Base(file))
		if err := os.MkdirAll(filepath.Dir(old), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(old, mapped, mapped); err != nil {
			t.Fatal(err)
		}
	}
	// A directory that also holds another package's map stays.
	other := filepath.Join(checkouts, "old11", "other.json")
	if err := os.WriteFile(other, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	left := func() []string {
		t.Helper()
		files, err := filepath.Glob(filepath.Join(checkouts, "old*", filepath.Base(file)))
		if err != nil {
			t.Fatal(err)
		}
		for i, f := range files {
			files[i] = filepath.Base(filepath.Dir(f))
		}

		return files
	}

	// Beside the second checkout, the first one's map is the latest.
	second := first.elsewhere()
	second.buildCalc("TestTestMapHelperProcess", calcBuiltThere)
	second.wantRun()
	want := []string{"old00", "old01", "old02", "old03", "old04", "old05", "old06", "old07", "old08"}
	if got := left(); !slices.Equal(got, want) {
		t.Errorf("after a shared map, kept %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(checkouts, "old10")); !os.IsNotExist(err) {
		t.Errorf("want the empty directory gone, got %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("want the other package's map kept, got %v", err)
	}
	files, err := filepath.Glob(filepath.Join(checkouts, "*", filepath.Base(file)))
	if err != nil {
		t.Fatal(err)
	}
	var sameAsFirst int
	for _, f := range files {
		if sameFile(t, file, f) {
			sameAsFirst++
		}
	}
	if sameAsFirst != 2 {
		t.Errorf("want one file for the two checkouts, got it %d times", sameAsFirst)
	}

	third := first.elsewhere()
	third.edit("calc/testdata/in.txt", "new\n")
	third.buildCalc("TestTestMapHelperProcess", calcBuiltThere)
	if got := left(); !slices.Equal(got, want[:8]) {
		t.Errorf("after a new map, kept %v, want %v", got, want[:8])
	}
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	infoA, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}

	return os.SameFile(infoA, infoB)
}
