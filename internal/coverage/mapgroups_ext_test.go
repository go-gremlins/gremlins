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
	"go/token"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

// rootGroup is the -test.run of the root package's two tests in one process.
const rootGroup = "(?:" + rangeDescending + "|" + rangeAscending + ")"

func clampedPos() token.Position {
	return token.Position{Filename: "vm/vm.go", Line: clampedLine, Column: 3}
}

func TestMapGroupsIsReadAndNeverNegative(t *testing.T) {
	t.Cleanup(func() { viper.Set(configuration.UnleashTestMapGroupsKey, nil) })
	for in, want := range map[int]int{-3: 0, 0: 0, 64: 64} {
		viper.Set(configuration.UnleashTestMapGroupsKey, in)
		c := coverage.NewWithCmd(exec.Command, t.TempDir(), gomodule.GoModule{})
		if got := coverage.MapGroupsOf(c); got != want {
			t.Errorf("test-map-groups %d: want %d, got %d", in, want, got)
		}
		viper.Set(configuration.UnleashTestMapGroupsKey, 7)
		c = coverage.NewWithCmd(exec.Command, t.TempDir(), gomodule.GoModule{}, coverage.WithMapGroups(in))
		if got := coverage.MapGroupsOf(c); got != want {
			t.Errorf("WithMapGroups(%d): want %d, got %d", in, want, got)
		}
	}
}

// Three tests in at most two processes: neighbours share one, and a group is
// no larger than it must be. More groups than tests is one test each.
func TestMapGroupsBoundTheProcessesOfAPackage(t *testing.T) {
	for groups, want := range map[int]map[string]int{
		1: {"(?:" + rangeDescending + "|" + rangeAscending + "|" + rangeExtra + ")": 1},
		2: {rootGroup: 1, rangeExtra: 1, rangeDescending: 0, rangeAscending: 0},
		3: {rootGroup: 0, rangeExtra: 1, rangeDescending: 1, rangeAscending: 1},
		9: {rootGroup: 0, rangeExtra: 1, rangeDescending: 1, rangeAscending: 1},
	} {
		logPath := filepath.Join(t.TempDir(), "invocations")
		tm := buildMapEnv(t, helperProcess, logPath, []string{extraTestEnv + "=1"},
			coverage.WithMapGroups(groups), coverage.WithMapWorkers(1))
		for run, n := range want {
			if got := countLines(t, logPath, "run", run); got != n {
				t.Errorf("%d groups: %s: want %d runs, got %d", groups, run, n, got)
			}
		}
		if got := tm.Len(); got != 4 {
			t.Errorf("%d groups: want 4 tests mapped, got %d", groups, got)
		}
	}
}

// A line one test of a group reaches selects the whole group: more tests than
// the mutant needs, never fewer.
func TestAGroupIsSelectedWhole(t *testing.T) {
	alone := buildMap(t, helperProcess)
	if diff := cmp.Diff([]coverage.TestID{{Pkg: rootPkg, Name: rangeDescending}}, alone.TestsFor(clampedPos())); diff != "" {
		t.Fatalf("alone (-want +got):\n%s", diff)
	}
	grouped := buildMap(t, helperProcess, coverage.WithMapGroups(1))
	want := []coverage.TestID{{Pkg: rootPkg, Name: rangeAscending}, {Pkg: rootPkg, Name: rangeDescending}}
	if diff := cmp.Diff(want, grouped.TestsFor(clampedPos())); diff != "" {
		t.Errorf("grouped (-want +got):\n%s", diff)
	}
}

// A failed group says nothing of its tests, so each is judged on its own.
func TestAGroupThatFailsIsSplit(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	tm := buildMapEnv(t, helperProcess, logPath, []string{failOnceEnv + "=" + rangeDescending},
		coverage.WithMapGroups(1), coverage.WithMapWorkers(1))
	for _, run := range []string{rootGroup, rangeDescending, rangeAscending} {
		if n := countLines(t, logPath, "run", run); n != 1 {
			t.Errorf("%s: want one run, got %d", run, n)
		}
	}
	want := []coverage.TestID{{Pkg: rootPkg, Name: rangeDescending}}
	if diff := cmp.Diff(want, tm.TestsFor(clampedPos())); diff != "" {
		t.Errorf("want each test's own mapping (-want +got):\n%s", diff)
	}
}

// Only the tests that skipped are run again, even with one worker: another test
// of its group may have made it skip.
func TestASkipInAGroupIsRerunAlone(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	tm := buildMapEnv(t, helperProcess, logPath,
		[]string{extraTestEnv + "=1", skipOnceEnv + "=" + rangeDescending + "," + rangeExtra},
		coverage.WithMapGroups(1), coverage.WithMapWorkers(1))
	for run, want := range map[string]int{rangeDescending: 1, rangeAscending: 0, rangeExtra: 1} {
		if n := countLines(t, logPath, "run", run); n != want {
			t.Errorf("%s: want %d runs, got %d", run, want, n)
		}
	}
	want := []coverage.TestID{{Pkg: rootPkg, Name: rangeDescending}}
	if diff := cmp.Diff(want, tm.TestsFor(clampedPos())); diff != "" {
		t.Errorf("want the skipped test's own mapping (-want +got):\n%s", diff)
	}
}

// A test that fails alone too still gives its package up, and only that one.
func TestAGroupsRealFailureLeavesThePackageUnmapped(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcessFailingTest", coverage.WithMapGroups(1))
	if tm.Mapped(rootPkg) {
		t.Error("want the package unmapped")
	}
	if !tm.Mapped("example.com/vm") {
		t.Error("want the other package still mapped")
	}
}

// A map of groups says less than one of each test alone, so neither is served
// to a run that asked for the other; any number of groups can share one.
func TestGroupedMapsAreCachedApart(t *testing.T) {
	dir := t.TempDir()
	reused := func(groups int) int {
		tm := buildMap(t, helperProcess, coverage.WithTestMapCacheDir(dir), coverage.WithMapGroups(groups))
		_, n := tm.Stats()

		return n
	}
	for _, step := range []struct{ groups, want int }{{64, 0}, {0, 0}, {0, 3}, {64, 3}, {2, 3}} {
		if got := reused(step.groups); got != step.want {
			t.Errorf("%d groups: want %d tests reused, got %d", step.groups, step.want, got)
		}
	}
}

// A mutant's timeout is made from its tests' times, so a group's time is
// shared among its tests rather than counted once for each.
func TestAGroupsTimeIsSharedAmongItsTests(t *testing.T) {
	start := time.Now()
	// The concurrency directory holds each run for a while.
	tm := buildMapEnv(t, helperProcess, "", []string{extraTestEnv + "=1", concurrencyDirEnv + "=" + t.TempDir()},
		coverage.WithMapGroups(1))
	wall := time.Since(start)
	all, ok := tm.RunTime(rootPkg, []string{rangeDescending, rangeAscending, rangeExtra})
	if !ok || all < 10*time.Millisecond || all > wall {
		t.Errorf("want the group's time, within the %s the map took, got %s", wall, all)
	}
	first, ok1 := tm.RunTime(rootPkg, []string{rangeDescending})
	both, ok2 := tm.RunTime(rootPkg, []string{rangeDescending, rangeAscending})
	if !ok1 || !ok2 || first <= 0 || both != 2*first {
		t.Errorf("want both tests to take twice one's share, got %s and %s", first, both)
	}
}

func TestMapGroupsAreLogged(t *testing.T) {
	const line = "Running a package's tests in at most 2 groups"
	for groups, want := range map[int]bool{0: false, 2: true} {
		_, out := buildMapLogged(t, helperProcess, "", nil, coverage.WithMapGroups(groups))
		if got := strings.Contains(out, line); got != want {
			t.Errorf("%d groups: logged %v, want %v:\n%s", groups, got, want, out)
		}
	}
}
