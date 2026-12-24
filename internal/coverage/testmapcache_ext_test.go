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
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// cacheHarness runs the map builder repeatedly against one cache directory and
// records which tests each run executed, which is what tells a hit from a rebuild.
type cacheHarness struct {
	t        *testing.T
	cacheDir string
	pkgRoot  string
	logPath  string
	// workDir is where the builds run, the module's root; empty stays put.
	workDir string
	// out holds what every build logged.
	out *bytes.Buffer
	// only scopes the next build to one package; empty maps the whole module.
	only string
	// env is extra environment for the fake go.
	env []string
}

func newCacheHarness(t *testing.T) *cacheHarness {
	t.Helper()

	out := &bytes.Buffer{}
	log.Reset() // Init keeps an earlier logger, which would take this one's lines
	log.Init(out, out)
	t.Cleanup(log.Reset)

	return &cacheHarness{
		t:        t,
		out:      out,
		cacheDir: t.TempDir(),
		pkgRoot:  fixtureRoot(t),
		logPath:  filepath.Join(t.TempDir(), "invocations.log"),
	}
}

// build maps the module once. buildIDs decides what `go tool buildid` reports,
// as "pkg=id" pairs; an unlisted package keeps a stable default.
func (h *cacheHarness) build(helper, buildIDs string) *coverage.TestMap {
	h.t.Helper()

	return h.buildIn(".", helper, buildIDs)
}

// buildWith is build with extra options.
func (h *cacheHarness) buildWith(helper, buildIDs string, opts ...coverage.Option) *coverage.TestMap {
	h.t.Helper()

	return h.buildIn(".", helper, buildIDs, opts...)
}

// buildIn maps the module as a run pointed at callingDir would.
func (h *cacheHarness) buildIn(callingDir, helper, buildIDs string, opts ...coverage.Option) *coverage.TestMap {
	h.t.Helper()

	if h.workDir != "" {
		// Not t.Chdir: checkouts take turns within a test.
		was, err := os.Getwd()
		if err != nil {
			h.t.Fatal(err)
		}
		if err := os.Chdir(h.workDir); err != nil {
			h.t.Fatal(err)
		}
		defer func() { _ = os.Chdir(was) }()
	}
	_ = os.Remove(h.logPath)
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: callingDir}
	cov := coverage.NewWithCmd(
		fakeGoCommandWith(helper, h.pkgRoot, buildIDs, h.logPath, h.only, h.env...),
		h.t.TempDir(), mod,
		append([]coverage.Option{coverage.WithTestMapCacheDir(h.cacheDir)}, opts...)...)

	tm, err := cov.BuildTestMap()
	if err != nil {
		h.t.Fatalf("BuildTestMap() error: %v", err)
	}

	return tm
}

// compiled returns the packages whose tests the last build compiled, sorted.
func (h *cacheHarness) compiled() []string {
	h.t.Helper()

	return h.logged("compile ")
}

// testsRun returns the tests the last build actually executed, sorted.
func (h *cacheHarness) testsRun() []string {
	h.t.Helper()

	return h.logged("run ")
}

// logged returns what the last build logged under prefix, sorted.
func (h *cacheHarness) logged(prefix string) []string {
	h.t.Helper()

	data, err := os.ReadFile(h.logPath)
	if err != nil {
		return nil
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if name, ok := strings.CutPrefix(line, prefix); ok {
			got = append(got, name)
		}
	}
	sort.Strings(got)

	return got
}

// cacheFile is the file holding importPath's mapping, found by its content so
// the test does not restate the layout.
func (h *cacheHarness) cacheFile(importPath string) string {
	h.t.Helper()

	var found string
	_ = filepath.Walk(h.cacheDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}
		var entry struct {
			ImportPath string `json:"import_path"`
		}
		data, readErr := os.ReadFile(path) //nolint:gosec // G304: a directory this test created
		if readErr == nil && json.Unmarshal(data, &entry) == nil && entry.ImportPath == importPath {
			found = path
		}

		return nil
	})
	if found == "" {
		h.t.Fatalf("no cache file was written for %s", importPath)
	}

	return found
}

func allTests() []string {
	return []string{"TestRangeAscending", "TestRangeDescending", "TestSizeAscending"}
}

func TestMapCacheReusesUnchangedPackages(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestTestMapHelperProcess", "")
	if diff := cmp.Diff(allTests(), h.testsRun()); diff != "" {
		t.Fatalf("the first build should run every test (-want +got):\n%s", diff)
	}

	second := h.build("TestTestMapHelperProcess", "")

	// Nothing changed, so nothing needed running — and the map is the same map.
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want no test executed on the second build, got %v", got)
	}
	if diff := cmp.Diff(first.Union(), second.Union()); diff != "" {
		t.Errorf("the cached map covers different code (-want +got):\n%s", diff)
	}
	if first.Len() != second.Len() {
		t.Errorf("want %d tests from the cache, got %d", first.Len(), second.Len())
	}
	if !second.Mapped("example.com") || !second.Mapped("example.com/vm") {
		t.Error("a package served from the cache must still report as mapped")
	}
}

// The summary line counts every test, and the ones the cache answered.
func TestMapCacheIsCountedInTheSummary(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestTestMapHelperProcess", "")
	if want := "Mapped 3 of 3 tests in "; !strings.Contains(h.out.String(), want) {
		t.Errorf("want %q in the log, got:\n%s", want, h.out)
	}
	if tests, reused := first.Stats(); tests != 3 || reused != 0 {
		t.Errorf("want 3 tests, none reused, got %d and %d", tests, reused)
	}
	h.out.Reset()
	second := h.build("TestTestMapHelperProcess", "")
	if want := "(3 reused from the cache)"; !strings.Contains(h.out.String(), want) {
		t.Errorf("want %q in the log, got:\n%s", want, h.out)
	}
	if tests, reused := second.Stats(); tests != 3 || reused != 3 {
		t.Errorf("want 3 tests, all reused, got %d and %d", tests, reused)
	}
}

// A change to one package's files re-maps that package and leaves the others
// served from the cache.
func TestMapCacheRemapsOnlyThePackageThatChanged(t *testing.T) {
	h := newCacheHarness(t)

	h.build("TestTestMapHelperProcess", "")
	h.edit("root/notes.txt", "a\n")
	h.build("TestTestMapHelperProcess", "example.com=changed-by-an-edit")

	want := []string{"TestRangeAscending", "TestRangeDescending"}
	if diff := cmp.Diff(want, h.testsRun()); diff != "" {
		t.Errorf("only the changed package should be re-mapped (-want +got):\n%s", diff)
	}
	if got := h.compiled(); !slices.Equal(got, []string{"example.com"}) {
		t.Errorf("want only example.com compiled, got %v", got)
	}
}

func TestMapCacheDoesNotKeepAPackageItCouldNotMapWhole(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestTestMapHelperProcessFailingTest", "")
	if first.Mapped("example.com") {
		t.Fatal("the package with an unrunnable test should not be mapped")
	}

	// Caching a half-mapped package would make the gap permanent, so the next
	// run has to try it again.
	h.build("TestTestMapHelperProcessFailingTest", "")

	if got := h.testsRun(); !contains(got, "TestRangeDescending") {
		t.Errorf("want the unmappable package retried, got %v", got)
	}
}

func TestMapCacheRebuildsWhenTheFileIsUnusable(t *testing.T) {
	testCases := map[string]func(path string) error{
		"corrupt json": func(path string) error {
			return os.WriteFile(path, []byte("{not json"), 0o600)
		},
		"a file written by another version": func(path string) error {
			return os.WriteFile(path, []byte(`{"version":999,"import_path":"example.com","build_id":"x","tests":{}}`), 0o600)
		},
		"a file naming another package": func(path string) error {
			return os.WriteFile(path, []byte(`{"version":3,"import_path":"example.com/vm","build_id":"x","tests":{}}`), 0o600)
		},
		"no cache file at all": os.Remove,
	}

	for name, corrupt := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)
			h.build("TestTestMapHelperProcess", "")

			if err := corrupt(h.cacheFile("example.com")); err != nil {
				t.Fatalf("cannot set up the case: %v", err)
			}

			tm := h.build("TestTestMapHelperProcess", "")

			// A file that cannot be read costs a re-map of its package, never a
			// wrong map and never a failed run. The other package still hits.
			want := []string{"TestRangeAscending", "TestRangeDescending"}
			if diff := cmp.Diff(want, h.testsRun()); diff != "" {
				t.Errorf("want only the unusable package re-mapped (-want +got):\n%s", diff)
			}
			if tm.Len() != 3 {
				t.Errorf("want the full map after the rebuild, got %d tests", tm.Len())
			}
		})
	}
}

func TestMapCacheSurvivesTheRoundTripExactly(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestTestMapHelperProcess", "")
	second := h.build("TestTestMapHelperProcess", "")

	pos := token.Position{Filename: "vm/vm.go", Line: clampedLine, Column: 3}
	if diff := cmp.Diff(first.TestsFor(pos), second.TestsFor(pos)); diff != "" {
		t.Errorf("the cached map answers differently (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(first.Union(), second.Union()); diff != "" {
		t.Errorf("the cached union differs (-want +got):\n%s", diff)
	}
}

func TestMapCacheKeepsEachTestsTime(t *testing.T) {
	h := newCacheHarness(t)

	first := h.build("TestTestMapHelperProcess", "")
	second := h.build("TestTestMapHelperProcess", "")

	for _, name := range []string{"TestRangeAscending", "TestRangeDescending"} {
		want, _ := first.RunTime("example.com", []string{name})
		got, ok := second.RunTime("example.com", []string{name})
		if !ok || got != want {
			t.Errorf("%s: cached time %s (%t), want %s", name, got, ok, want)
		}
	}
}

// An entry written before times were kept still maps its tests; their mutants
// keep the package's timeout.
func TestMapCacheEntryWithoutTimesHasNoTime(t *testing.T) {
	h := newCacheHarness(t)

	h.build("TestTestMapHelperProcess", "")
	file := h.cacheFile("example.com")
	data, err := os.ReadFile(file) //nolint:gosec // G304: a directory this test created
	if err != nil {
		t.Fatal(err)
	}
	var entry map[string]any
	if err := json.Unmarshal(data, &entry); err != nil {
		t.Fatal(err)
	}
	if _, ok := entry["times"]; !ok {
		t.Fatalf("want times in the cache entry, got %s", data)
	}
	delete(entry, "times")
	data, _ = json.Marshal(entry)
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}

	tm := h.build("TestTestMapHelperProcess", "")
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want the entry reused, got %v run", got)
	}
	if _, ok := tm.RunTime("example.com", []string{"TestRangeAscending"}); ok {
		t.Error("want no time from an entry that has none")
	}
	if _, ok := tm.RunTime("example.com/vm", []string{"TestSizeAscending"}); !ok {
		t.Error("want the time of a package whose entry has one")
	}
}

// The cache outlives a run, so what it records cannot depend on the directory
// the run was pointed at: a map built from the module root serves a run scoped
// to one package, and the other way round.
func TestMapCacheIsSharedByRunsScopedToDifferentDirectories(t *testing.T) {
	testCases := map[string]struct {
		first, second string
		pos           token.Position
	}{
		"a scoped run reads a whole-module map": {
			first: ".", second: "vm",
			pos: token.Position{Filename: "vm.go", Line: clampedLine, Column: 3},
		},
		"a whole-module run reads a scoped map": {
			first: "vm", second: ".",
			pos: token.Position{Filename: "vm/vm.go", Line: clampedLine, Column: 3},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)

			h.buildIn(tc.first, "TestTestMapHelperProcess", "")
			tm := h.buildIn(tc.second, "TestTestMapHelperProcess", "")

			if got := h.testsRun(); len(got) != 0 {
				t.Errorf("want every test served from the cache, got %v run", got)
			}
			// Loading is not enough: the restored map has to answer in the
			// names of the run that reads it.
			want := []coverage.TestID{{Pkg: "example.com", Name: "TestRangeDescending"}}
			if diff := cmp.Diff(want, tm.TestsFor(tc.pos)); diff != "" {
				t.Errorf("TestsFor() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// What a mapping records depends on the -coverpkg its test binary was built
// with, so two runs that instrument differently must not share entries.
func TestMapCacheIsKeyedByTheCoverageScope(t *testing.T) {
	testCases := map[string]struct {
		first, second map[string]any
	}{
		"--cross-package and a per-package map": {
			first:  map[string]any{configuration.UnleashCrossPackageKey: true},
			second: map[string]any{},
		},
		"two --coverpkg values": {
			first:  map[string]any{configuration.UnleashCoverPkgKey: "./vm/..."},
			second: map[string]any{configuration.UnleashCoverPkgKey: "./..."},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			h := newCacheHarness(t)

			for k, v := range tc.first {
				viper.Set(k, v)
			}
			h.build("TestTestMapHelperProcess", "")
			viper.Reset()
			for k, v := range tc.second {
				viper.Set(k, v)
			}
			h.build("TestTestMapHelperProcess", "")

			if diff := cmp.Diff(allTests(), h.testsRun()); diff != "" {
				t.Errorf("want a full rebuild under another coverage scope (-want +got):\n%s", diff)
			}
		})
	}
}

// buildScoped maps only pkg, as a run scoped to the package under edit does.
func (h *cacheHarness) buildScoped(pkg string) *coverage.TestMap {
	h.t.Helper()

	h.only = pkg
	defer func() { h.only = "" }()

	return h.build("TestTestMapHelperProcess", "")
}

// A scoped run maps one package, so its save must not drop the others.
func TestMapCacheKeepsWhatAScopedRunDidNotMap(t *testing.T) {
	h := newCacheHarness(t)

	h.build("TestTestMapHelperProcess", "")
	if got := h.buildScoped("example.com/vm").Len(); got != 1 {
		t.Fatalf("want the scoped run to map its one test, got %d", got)
	}

	h.build("TestTestMapHelperProcess", "")
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want every package still served from the cache, got %v run", got)
	}
}

// Two runs scoped to different packages must both be remembered.
func TestMapCacheKeepsTwoScopedRuns(t *testing.T) {
	h := newCacheHarness(t)

	h.buildScoped("example.com")
	h.buildScoped("example.com/vm")

	h.build("TestTestMapHelperProcess", "")
	if got := h.testsRun(); len(got) != 0 {
		t.Errorf("want both scoped runs kept, got %v run", got)
	}
}

func contains(haystack []string, needle string) bool {
	for _, h := range haystack {
		if h == needle {
			return true
		}
	}

	return false
}

// Without a build ID the map is still made, but nothing can be reused.
func TestMapCacheIsNotUsedWithoutABuildID(t *testing.T) {
	h := newCacheHarness(t)

	for range 2 {
		tm := h.build("TestTestMapHelperProcessNoBuildID", "")
		if !tm.Mapped("example.com") || !tm.Mapped("example.com/vm") {
			t.Fatal("expected both packages to be mapped")
		}
		if diff := cmp.Diff(allTests(), h.testsRun()); diff != "" {
			t.Errorf("tests run mismatch (-want +got):\n%s", diff)
		}
	}
}

// quietCoverage gives the fake go somewhere to write coverage data when this
// suite runs with -cover, so its build ID output carries no warning.
func quietCoverage(t *testing.T) []string {
	t.Helper()

	return []string{"GOCOVERDIR=" + t.TempDir()}
}

// An empty build ID identifies nothing, so it neither reads nor writes the cache.
func TestMapCacheIsNotUsedWithAnEmptyBuildID(t *testing.T) {
	const emptyIDs = "example.com=,example.com/vm="

	t.Run("nothing is written", func(t *testing.T) {
		h := newCacheHarness(t)
		h.env = quietCoverage(t)

		h.build("TestTestMapHelperProcess", emptyIDs)

		var files []string
		_ = filepath.WalkDir(h.cacheDir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, path)
			}

			return err
		})
		if len(files) != 0 {
			t.Errorf("want no cache file, got %v", files)
		}
	})

	t.Run("an entry with an empty build ID is not read", func(t *testing.T) {
		h := newCacheHarness(t)
		h.build("TestTestMapHelperProcess", "")
		path := h.cacheFile("example.com")
		data, err := os.ReadFile(path) //nolint:gosec // G304: a directory this test created
		if err != nil {
			t.Fatal(err)
		}
		var entry map[string]any
		if err := json.Unmarshal(data, &entry); err != nil {
			t.Fatal(err)
		}
		entry["build_id"] = ""
		data, _ = json.Marshal(entry)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}

		h.env = quietCoverage(t)
		h.build("TestTestMapHelperProcess", emptyIDs)

		// The other package's entry is intact and nothing under it changed.
		want := []string{"TestRangeAscending", "TestRangeDescending"}
		if diff := cmp.Diff(want, h.testsRun()); diff != "" {
			t.Errorf("want the package with the emptied entry re-mapped (-want +got):\n%s", diff)
		}
	})
}

// A cache that cannot be written costs the next run a rebuild, never this run.
func TestMapIsBuiltWhenTheCacheCannotBeWritten(t *testing.T) {
	h := newCacheHarness(t)
	h.cacheDir = filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(h.cacheDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if tm := h.build("TestTestMapHelperProcess", ""); tm.Len() != 3 {
		t.Errorf("want 3 tests mapped, got %d", tm.Len())
	}
	if want := "cannot write the test map cache for example.com"; !strings.Contains(h.out.String(), want) {
		t.Errorf("want %q in the log, got:\n%s", want, h.out)
	}
}

// A cache that is written says nothing about it.
func TestMapCacheWriteIsQuiet(t *testing.T) {
	h := newCacheHarness(t)

	h.build("TestTestMapHelperProcess", "")
	if strings.Contains(h.out.String(), "cannot write") {
		t.Errorf("want no write error in the log, got:\n%s", h.out)
	}
}

// With no cache directory at all the map is built and not cached.
func TestMapIsBuiltWithoutACacheDirectory(t *testing.T) {
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	defer log.Reset()
	t.Setenv("HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("LocalAppData", "")

	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	cov := coverage.NewWithCmd(fakeGoCommand("TestTestMapHelperProcess", fixtureRoot(t)), t.TempDir(), mod)
	tm, err := cov.BuildTestMap()
	if err != nil {
		t.Fatal(err)
	}
	if tm.Len() != 3 {
		t.Errorf("want 3 tests mapped, got %d", tm.Len())
	}
}

// A map limited to some packages maps those alone, and leaves the rest
// unmapped, so their mutants run their whole suites.
func TestMapIsLimitedToTheMapPackages(t *testing.T) {
	testCases := map[string]struct {
		only        []string
		wantRun     []string
		wantMapped  []string
		wantMissing []string
	}{
		"one package": {
			only:        []string{"example.com/vm", "example.com/gone"},
			wantRun:     []string{"TestSizeAscending"},
			wantMapped:  []string{"example.com/vm"},
			wantMissing: []string{"example.com", "example.com/empty"},
		},
		"none": {
			wantMissing: []string{"example.com", "example.com/vm", "example.com/empty"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			h := newCacheHarness(t)

			tm := h.buildWith("TestTestMapHelperProcess", "", coverage.WithMapPackages(tc.only...))

			if diff := cmp.Diff(tc.wantRun, h.testsRun()); diff != "" {
				t.Errorf("tests run (-want +got):\n%s", diff)
			}
			for _, pkg := range tc.wantMapped {
				if !tm.Mapped(pkg) {
					t.Errorf("want %s mapped", pkg)
				}
			}
			for _, pkg := range tc.wantMissing {
				if tm.Mapped(pkg) {
					t.Errorf("want %s left unmapped", pkg)
				}
			}
		})
	}
}
