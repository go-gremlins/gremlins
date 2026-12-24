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

package coverage

import (
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/gomodule"
)

func TestParsePackageList(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		out  string
		want []testPackage
	}{
		"reads the import path, the directory and whether there are tests": {
			out: "example.com\t/src\t2\t0\nexample.com/vm\t/src/vm\t0\t1\n",
			want: []testPackage{
				{importPath: "example.com", dir: "/src", hasTests: true},
				{importPath: "example.com/vm", dir: "/src/vm", hasTests: true},
			},
		},
		// A package with no test files is not an error and not a gap: it has
		// nothing to map, which is a complete answer.
		"a package with no test files of either kind has no tests": {
			out:  "example.com/empty\t/src/empty\t0\t0\n",
			want: []testPackage{{importPath: "example.com/empty", dir: "/src/empty", hasTests: false}},
		},
		"packages come back in a stable order": {
			out: "example.com/vm\t/src/vm\t1\t0\nexample.com\t/src\t1\t0\n",
			want: []testPackage{
				{importPath: "example.com", dir: "/src", hasTests: true},
				{importPath: "example.com/vm", dir: "/src/vm", hasTests: true},
			},
		},
		// go writes build diagnostics to the same stream, and none of them have
		// the shape of a package line.
		"anything that is not a package line is skipped": {
			out: "go: downloading example.com v1.0.0\nexample.com\t/src\t1\t0\n" +
				"# example.com/broken\nexample.com/x\t/src/x\tnot-a-number\t0\n" +
				"example.com/y\t/src/y\t0\tnot-a-number\n",
			want: []testPackage{{importPath: "example.com", dir: "/src", hasTests: true}},
		},
		// A bad count must not end the scan: the lines after it still count.
		"a line with a bad count is skipped, not the end of the list": {
			out: "example.com/x\t/src/x\tnot-a-number\t0\n" +
				"example.com/y\t/src/y\t0\tnot-a-number\n" +
				"example.com\t/src\t1\t0\n",
			want: []testPackage{{importPath: "example.com", dir: "/src", hasTests: true}},
		},
		"no output at all yields no packages": {
			out:  "",
			want: nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := parsePackageList(tc.out)
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(testPackage{})); diff != "" {
				t.Errorf("parsePackageList() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestParseTestNames(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		out  string
		want []string
	}{
		"keeps the names the binary listed": {
			out:  "TestOne\nExampleTwo\nFuzzThree\n",
			want: []string{"TestOne", "ExampleTwo", "FuzzThree"},
		},
		// The binary writes this to the same stream when it is coverage-built
		// but not given a GOCOVERDIR, which is exactly how it is listed here.
		"drops the GOCOVERDIR warning the binary prints while listing": {
			out:  "TestOne\nwarning: GOCOVERDIR not set, no coverage data emitted\n",
			want: []string{"TestOne"},
		},
		"drops anything else that is not a test name": {
			out:  "BenchmarkOne\nTestOne\n--- FAIL: something\n",
			want: []string{"TestOne"},
		},
		"no output at all yields no names": {
			out:  "",
			want: nil,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, parseTestNames(tc.out)); diff != "" {
				t.Errorf("parseTestNames() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTestMapCoverPkg(t *testing.T) {
	t.Parallel()

	const pkg = "example.com/internal/vm"

	// Without --cross-package a test is only ever asked about its own package's
	// code, so instrumenting the rest of the module would record coverage that
	// nothing reads.
	t.Run("covers only the package being mapped", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{}
		if got := c.testMapCoverPkg(pkg); got != pkg {
			t.Errorf("want %s, got %s", pkg, got)
		}
	})

	// With it, the point is to see a test in one package executing a line in
	// another, which only whole-module instrumentation records.
	t.Run("covers the whole module for cross-package", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{crossPackage: true}
		if got := c.testMapCoverPkg(pkg); got != wholeModule {
			t.Errorf("want %s, got %s", wholeModule, got)
		}
	})

	t.Run("honours a configured cover-pkg either way", func(t *testing.T) {
		t.Parallel()

		for _, c := range []*Coverage{{coverPkg: "./internal/..."}, {coverPkg: "./internal/...", crossPackage: true}} {
			if got := c.testMapCoverPkg(pkg); got != "./internal/..." {
				t.Errorf("want ./internal/..., got %s", got)
			}
		}
	})
}

func TestMapScope(t *testing.T) {
	t.Parallel()

	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "internal/vm"}

	t.Run("maps only the scanned path when mutants stay in their package", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{mod: mod}
		if got := c.mapScope(); !slices.Equal(got, []string{"./internal/vm/..."}) {
			t.Errorf("want ./internal/vm/..., got %s", got)
		}
	})

	t.Run("maps every target", func(t *testing.T) {
		t.Parallel()

		targets := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "internal", Targets: []string{"vm", "db"}}
		c := &Coverage{mod: targets}
		if got := c.mapScope(); !slices.Equal(got, []string{"./internal/vm/...", "./internal/db/..."}) {
			t.Errorf("want both targets, got %s", got)
		}
	})

	// A test that kills a cross-package mutant can be anywhere, so a listing
	// narrowed to the scanned path could not see it.
	t.Run("maps the whole module for cross-package", func(t *testing.T) {
		t.Parallel()

		c := &Coverage{mod: mod, crossPackage: true}
		if got := c.mapScope(); !slices.Equal(got, []string{wholeModule}) {
			t.Errorf("want %s, got %s", wholeModule, got)
		}
	})
}

func TestCacheKeyChangesWithWhatItCovers(t *testing.T) {
	t.Parallel()

	base := cacheKey("./...", "")

	// Both of these change what a profile means, across every package at once:
	// the coverage scope decides which packages appear in it, and the build tags
	// decide which files exist at all.
	if cacheKey("./internal/...", "") == base {
		t.Error("a different coverage scope must not share a cache")
	}
	if cacheKey("./...", "integration") == base {
		t.Error("different build tags must not share a cache")
	}
	if cacheKey("./...", "") != base {
		t.Error("the same inputs must give the same key")
	}
}

func TestLoadCachedPackageMissesRatherThanAnswersWrong(t *testing.T) {
	t.Parallel()

	entry := cachedPackage{Version: cacheVersion, ImportPath: "p", BuildID: "id", Tests: map[string]Profile{
		"TestOne": {"a.go": {{StartLine: 1, StartCol: 2, EndLine: 3, EndCol: 4}}},
	}}

	t.Run("a saved package round-trips", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		if err := entry.save(dir); err != nil {
			t.Fatalf("save() error: %v", err)
		}

		got, ok := loadCachedPackage(dir, "p")
		if !ok {
			t.Fatal("want a hit")
		}
		if diff := cmp.Diff(entry, got); diff != "" {
			t.Errorf("cache round-trip mismatch (-want +got):\n%s", diff)
		}
	})

	// Each of these costs a re-map, which is what happens without a cache.
	unusable := map[string]struct {
		content string
		write   bool
	}{
		"a file that is not there":      {write: false},
		"a file that is not json":       {write: true, content: "{not json"},
		"a file from another version":   {write: true, content: `{"version":999,"import_path":"p","tests":{}}`},
		"a file naming another package": {write: true, content: `{"version":3,"import_path":"q","tests":{}}`},
		"a file with no tests map":      {write: true, content: `{"version":3,"import_path":"p"}`},
	}
	for name, tc := range unusable {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			if tc.write {
				if err := os.WriteFile(cacheFilePath(dir, "p"), []byte(tc.content), 0o600); err != nil {
					t.Fatalf("cannot write the case: %v", err)
				}
			}

			if _, ok := loadCachedPackage(dir, "p"); ok {
				t.Error("want a miss")
			}
		})
	}
}

func TestCacheFilesAreOnePerPackage(t *testing.T) {
	t.Parallel()

	if cacheFilePath("d", "example.com/a") == cacheFilePath("d", "example.com/b") {
		t.Error("two packages must not share a file")
	}
	if filepath.Dir(cacheFilePath("d", "example.com/a")) != "d" {
		t.Error("the import path must not add directories")
	}
}

func TestCachePathIsOutsideTheModule(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	c := &Coverage{cacheDir: dir, mod: gomodule.GoModule{Name: "example.com", Root: "."}}

	path, err := c.cacheDirPath("k")
	if err != nil {
		t.Fatalf("cacheDirPath() error: %v", err)
	}
	if !strings.HasPrefix(path, dir) {
		t.Errorf("want the cache under %s, got %s", dir, path)
	}

	// Two checkouts of the same module must not share a map: the same code at
	// two paths can still map differently, and the second would inherit it.
	other := &Coverage{cacheDir: dir, mod: gomodule.GoModule{Name: "example.com", Root: t.TempDir()}}
	otherPath, err := other.cacheDirPath("k")
	if err != nil {
		t.Fatalf("cacheDirPath() error: %v", err)
	}
	if path == otherPath {
		t.Error("two checkouts of the same module must not share a cache")
	}
	if keyed, _ := c.cacheDirPath("other"); keyed == path {
		t.Error("two cache keys must not share a directory")
	}
}

// Without a cache directory of its own the map goes under the user's cache.
func TestCachePathDefaultsToTheUserCacheDir(t *testing.T) {
	base := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", base)
	t.Setenv("HOME", base)
	t.Setenv("LocalAppData", base)
	c := &Coverage{mod: gomodule.GoModule{Name: "example.com", Root: "."}}

	path, err := c.cacheDirPath("k")
	if err != nil {
		t.Fatalf("cacheDirPath() error: %v", err)
	}
	if !strings.HasPrefix(path, base) {
		t.Errorf("want the cache under %s, got %s", base, path)
	}
}

// A relative root names the same checkout as its absolute path.
func TestCachePathDoesNotDependOnHowTheRootIsWritten(t *testing.T) {
	t.Parallel()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rel := &Coverage{cacheDir: dir, mod: gomodule.GoModule{Name: "example.com", Root: "."}}
	abs := &Coverage{cacheDir: dir, mod: gomodule.GoModule{Name: "example.com", Root: wd}}

	relPath, _ := rel.cacheDirPath("k")
	absPath, _ := abs.cacheDirPath("k")
	if relPath != absPath {
		t.Errorf("want one cache for one checkout, got %s and %s", relPath, absPath)
	}
}

func TestTestsForOrdersByPackageBeforeName(t *testing.T) {
	t.Parallel()

	// The names sort the other way round from the packages, so ordering by name
	// alone gives the wrong answer whatever order the map yields them in.
	covered := Profile{"a.go": {{StartLine: 1, EndLine: 10}}}
	tm := &TestMap{profiles: map[TestID]Profile{
		{Pkg: "example.com/b", Name: "TestA"}: covered,
		{Pkg: "example.com/a", Name: "TestB"}: covered,
	}}

	want := []TestID{{Pkg: "example.com/a", Name: "TestB"}, {Pkg: "example.com/b", Name: "TestA"}}
	if diff := cmp.Diff(want, tm.TestsFor(token.Position{Filename: "a.go", Line: 5})); diff != "" {
		t.Errorf("TestsFor() mismatch (-want +got):\n%s", diff)
	}
}

// The scope of a map without groups stays what it was, so one already cached is
// still found.
func TestCacheScopeMarksAGroupedMap(t *testing.T) {
	for _, tc := range []struct {
		coverPkg string
		groups   int
		want     string
	}{
		{want: perPackageScope},
		{groups: 2, want: perPackageScope + groupedScope},
		{coverPkg: "./a", want: "./a"},
		{coverPkg: "./a", groups: 2, want: "./a" + groupedScope},
	} {
		c := &Coverage{coverPkg: tc.coverPkg, mapGroups: tc.groups}
		if got := c.cacheScope(); got != tc.want {
			t.Errorf("%+v: got %q", tc, got)
		}
	}
}
