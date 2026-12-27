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
	"encoding/json"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

const (
	rootPkg         = "example.com"
	rangeAscending  = "TestRangeAscending"
	rangeDescending = "TestRangeDescending"
	rangeExtra      = "TestRangeExtra"
	helperProcess   = "TestTestMapHelperProcess"
)

// The default, and 0, run half as many tests at once as there are CPUs, at
// least one: a test that fails or skips beside others is re-run alone, so
// running them side by side cannot change the map.
func TestMapWorkersDefaultsToHalfTheCPUs(t *testing.T) {
	t.Cleanup(func() { viper.Set(configuration.UnleashTestMapWorkersKey, nil) })
	want := max(runtime.NumCPU()/2, 1)
	for _, n := range []any{nil, 0} {
		viper.Set(configuration.UnleashTestMapWorkersKey, n)
		c := coverage.NewWithCmd(exec.Command, t.TempDir(), gomodule.GoModule{})
		if got := coverage.MapWorkersOf(c); got != want {
			t.Errorf("test-map-workers %v: want %d, got %d", n, want, got)
		}
	}
}

func TestMapWorkersIsReadFromTheConfiguration(t *testing.T) {
	t.Cleanup(func() { viper.Set(configuration.UnleashTestMapWorkersKey, nil) })
	viper.Set(configuration.UnleashTestMapWorkersKey, 4)
	c := coverage.NewWithCmd(exec.Command, t.TempDir(), gomodule.GoModule{})
	if got := coverage.MapWorkersOf(c); got != 4 {
		t.Errorf("want 4, got %d", got)
	}
}

// Below zero is one, never "as many as there are tests".
func TestMapWorkersBelowZeroIsOne(t *testing.T) {
	t.Cleanup(func() { viper.Set(configuration.UnleashTestMapWorkersKey, nil) })
	viper.Set(configuration.UnleashTestMapWorkersKey, -3)
	c := coverage.NewWithCmd(exec.Command, t.TempDir(), gomodule.GoModule{})
	if got := coverage.MapWorkersOf(c); got != 1 {
		t.Errorf("test-map-workers -3: want 1, got %d", got)
	}
	for _, n := range []int{0, -3} {
		c = coverage.NewWithCmd(exec.Command, t.TempDir(), gomodule.GoModule{}, coverage.WithMapWorkers(n))
		if got := coverage.MapWorkersOf(c); got != 1 {
			t.Errorf("WithMapWorkers(%d): want 1, got %d", n, got)
		}
	}
}

// logLines is the invocation log, a line per entry.
func logLines(t *testing.T, path string) []string {
	t.Helper()

	data, err := os.ReadFile(path) //nolint:gosec // G304: the test's own temp file
	if err != nil {
		t.Fatalf("cannot read the invocation log: %v", err)
	}
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}

	return lines
}

// countRuns is how many times the helper process ran the test name.
func countRuns(t *testing.T, logPath, name string) int {
	t.Helper()

	n := 0
	for _, l := range logLines(t, logPath) {
		if l == "run "+name {
			n++
		}
	}

	return n
}

// Two tests running at once must never share a profile file: one would read
// the other's coverage, and the map would credit it without a word.
func TestEveryMappedTestWritesItsOwnProfile(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	tm := buildMapEnv(t, helperProcess, logPath, nil, coverage.WithMapWorkers(2))
	if tm.Len() != 3 {
		t.Fatalf("want 3 tests mapped, got %d", tm.Len())
	}
	seen := map[string]bool{}
	for _, line := range logLines(t, logPath) {
		p, ok := strings.CutPrefix(line, "profile ")
		if !ok {
			continue
		}
		if seen[p] {
			t.Errorf("profile %s written by two tests", p)
		}
		seen[p] = true
		if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
			t.Errorf("profile directory of %s was left behind", p)
		}
	}
	if len(seen) != 3 {
		t.Errorf("want 3 distinct profiles, got %d", len(seen))
	}
}

// maxPeak is the most runs any one run saw going at once.
func maxPeak(t *testing.T, dir string) int {
	t.Helper()

	peak := 0
	for _, l := range logLines(t, filepath.Join(dir, "peaks")) {
		n, err := strconv.Atoi(l)
		if err != nil {
			t.Fatalf("bad peak %q", l)
		}
		peak = max(peak, n)
	}

	return peak
}

// N workers run a binary's tests at once, and never more than N: the root
// package holds three tests here, one more than the workers.
func TestMapWorkersRunTestsConcurrently(t *testing.T) {
	dir := t.TempDir()
	buildMapEnv(t, helperProcess, "",
		[]string{concurrencyDirEnv + "=" + dir, extraTestEnv + "=1"}, coverage.WithMapWorkers(2))
	if peak := maxPeak(t, dir); peak != 2 {
		t.Errorf("want 2 tests running at once, saw %d", peak)
	}
}

func TestOneMapWorkerRunsTestsOneAtATime(t *testing.T) {
	dir := t.TempDir()
	buildMapEnv(t, helperProcess, "", []string{concurrencyDirEnv + "=" + dir, extraTestEnv + "=1"}, coverage.WithMapWorkers(1))
	if peak := maxPeak(t, dir); peak != 1 {
		t.Errorf("want 1 test running at once, saw %d", peak)
	}
}

// cacheFiles is every cache file a map writes, decoded.
func cacheFiles(t *testing.T, opts ...coverage.Option) map[string]map[string]any {
	t.Helper()

	dir := t.TempDir()
	buildMapEnv(t, helperProcess, "", []string{extraTestEnv + "=1"}, append(opts, coverage.WithTestMapCacheDir(dir))...)
	out := map[string]map[string]any{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // G304: the test's own temp dir
		if err != nil {
			return err
		}
		var entry map[string]any
		if err := json.Unmarshal(data, &entry); err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		out[filepath.ToSlash(rel)] = entry

		return nil
	})
	if err != nil {
		t.Fatalf("cannot read the cache: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("the map wrote no cache")
	}

	return out
}

// Any number of workers gives the same map: no test is credited with
// another's profile. Only the tests' times, measured anew each run, differ.
func TestMapWorkersWriteTheSameCache(t *testing.T) {
	serial := cacheFiles(t)
	parallel := cacheFiles(t, coverage.WithMapWorkers(4))
	for _, files := range []map[string]map[string]any{serial, parallel} {
		for _, entry := range files {
			times, _ := entry["times"].(map[string]any)
			for name := range times {
				times[name] = "measured"
			}
		}
	}
	if diff := cmp.Diff(serial, parallel); diff != "" {
		t.Errorf("cache differs (-serial +parallel):\n%s", diff)
	}
}

// A test that fails beside others is re-run alone, and its alone run is what
// is recorded.
func TestAFailureBesideOtherTestsIsRerunAlone(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	tm := buildMapEnv(t, helperProcess, logPath, []string{failOnceEnv + "=" + rangeAscending}, coverage.WithMapWorkers(2))
	if !tm.Mapped(rootPkg) {
		t.Fatal("want the package mapped from the alone re-run")
	}
	if n := countRuns(t, logPath, rangeAscending); n != 2 {
		t.Errorf("want %s run twice, got %d", rangeAscending, n)
	}
	if got := tm.Len(); got != 3 {
		t.Errorf("want 3 tests mapped, got %d", got)
	}
}

// One worker re-runs nothing: a failure leaves the package unmapped.
func TestOneMapWorkerDoesNotRerunAFailure(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	tm := buildMapEnv(t, helperProcess, logPath, []string{failOnceEnv + "=" + rangeAscending}, coverage.WithMapWorkers(1))
	if tm.Mapped(rootPkg) {
		t.Error("want the package unmapped")
	}
	if n := countRuns(t, logPath, rangeAscending); n != 1 {
		t.Errorf("want one run, got %d", n)
	}
}

// A test that fails alone too still gives its package up.
func TestAFailureThatRepeatsAloneLeavesThePackageUnmapped(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcessFailingTest", coverage.WithMapWorkers(2))
	if tm.Mapped(rootPkg) {
		t.Error("want the package unmapped")
	}
	if !tm.Mapped("example.com/vm") {
		t.Error("want the other package still mapped")
	}
}

// A skip beside other tests may be their doing (a busy port, a database it
// could not get), and it records a near-empty mapping: it is re-run alone.
func TestASkipBesideOtherTestsIsRerunAlone(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	tm := buildMapEnv(t, helperProcess, logPath, []string{skipOnceEnv + "=" + rangeDescending}, coverage.WithMapWorkers(2))
	if n := countRuns(t, logPath, rangeDescending); n != 2 {
		t.Errorf("want %s run twice, got %d", rangeDescending, n)
	}
	pos := token.Position{Filename: "vm/vm.go", Line: clampedLine, Column: 3}
	want := []coverage.TestID{{Pkg: rootPkg, Name: rangeDescending}}
	if diff := cmp.Diff(want, tm.TestsFor(pos)); diff != "" {
		t.Errorf("want the alone run's mapping (-want +got):\n%s", diff)
	}
}

// One worker keeps a skip: it is what the test does alone.
func TestOneMapWorkerKeepsASkip(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	buildMapEnv(t, helperProcess, logPath, []string{skipOnceEnv + "=" + rangeDescending}, coverage.WithMapWorkers(1))
	if n := countRuns(t, logPath, rangeDescending); n != 1 {
		t.Errorf("want one run, got %d", n)
	}
}

// Once a test has failed alone the package is lost, so the tests after it are
// not re-run: a package whose every test fails would pay for each twice.
func TestNoMoreRerunsOnceThePackageIsLost(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "invocations")
	tm := buildMapEnv(t, "TestTestMapHelperProcessFailingTest", logPath,
		[]string{failOnceEnv + "=" + rangeExtra, extraTestEnv + "=1"}, coverage.WithMapWorkers(4))
	if tm.Mapped(rootPkg) {
		t.Error("want the package unmapped")
	}
	// TestRangeAscending fails alone too; TestRangeExtra, listed after it, is
	// then not re-run.
	if n := countRuns(t, logPath, rangeExtra); n != 1 {
		t.Errorf("want %s run once, got %d", rangeExtra, n)
	}
}

// One worker runs the command it always ran: -test.v changes testing.Verbose()
// and prints every passing test's log, so it is asked for only where a skip
// must be seen, beside other tests.
func TestOnlyConcurrentMappingRunsVerbose(t *testing.T) {
	verbose := func(logPath string) int {
		n := 0
		for _, l := range logLines(t, logPath) {
			if strings.HasPrefix(l, "verbose ") {
				n++
			}
		}

		return n
	}
	serial := filepath.Join(t.TempDir(), "invocations")
	buildMapEnv(t, helperProcess, serial, nil, coverage.WithMapWorkers(1))
	if n := verbose(serial); n != 0 {
		t.Errorf("one worker: want no run with -test.v, got %d", n)
	}
	concurrent := filepath.Join(t.TempDir(), "invocations")
	buildMapEnv(t, helperProcess, concurrent, nil, coverage.WithMapWorkers(2))
	if n := verbose(concurrent); n != 3 {
		t.Errorf("two workers: want every run with -test.v, got %d", n)
	}
}

// The log says how many tests run at once, and only when it is more than one.
func TestMapWorkersAreLoggedAboveOne(t *testing.T) {
	_, serial := buildMapLogged(t, helperProcess, "", nil, coverage.WithMapWorkers(1))
	if strings.Contains(serial, "Running up to") {
		t.Errorf("one worker: want no workers line, got:\n%s", serial)
	}
	_, concurrent := buildMapLogged(t, helperProcess, "", nil, coverage.WithMapWorkers(2))
	if !strings.Contains(concurrent, "Running up to 2 of a package's tests at a time") {
		t.Errorf("two workers: want the workers line, got:\n%s", concurrent)
	}
}

// The log says why a test is re-run alone.
func TestARerunIsLoggedWithItsCause(t *testing.T) {
	cases := map[string]struct{ env, want string }{
		"failed":  {failOnceEnv + "=" + rangeAscending, "re-running example.com.TestRangeAscending alone: it failed beside other tests"},
		"skipped": {skipOnceEnv + "=" + rangeDescending, "re-running example.com.TestRangeDescending alone: it skipped beside other tests"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, out := buildMapLogged(t, helperProcess, "", []string{tc.env}, coverage.WithMapWorkers(2))
			if !strings.Contains(out, tc.want) {
				t.Errorf("want %q in the log, got:\n%s", tc.want, out)
			}
		})
	}
}

// A test whose profile has nowhere to go cannot be mapped, so its package runs
// its whole suite.
func TestATestWithNoProfileDirectoryLeavesThePackageUnmapped(t *testing.T) {
	tm := buildMap(t, "TestTestMapHelperProcessNoWorkDir")
	if tm.Mapped(rootPkg) || tm.Mapped("example.com/vm") {
		t.Error("want both packages unmapped")
	}
}

// The test binaries run in their package directories, so a relative work dir
// must still give them a profile path they can write.
func TestARelativeWorkDirStillMaps(t *testing.T) {
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	t.Cleanup(log.Reset)
	root := fixtureRoot(t)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("work", 0o750); err != nil {
		t.Fatal(err)
	}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	cov := coverage.NewWithCmd(fakeGoCommand(helperProcess, root), "work", mod,
		coverage.WithTestMapCacheDir(t.TempDir()), coverage.WithMapWorkers(2))
	tm, err := cov.BuildTestMap()
	if err != nil {
		t.Fatal(err)
	}
	if !tm.Mapped(rootPkg) || tm.Len() != 3 {
		t.Errorf("want every test mapped, got %d", tm.Len())
	}
}
