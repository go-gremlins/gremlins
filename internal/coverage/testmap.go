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
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-gremlins/gremlins/internal/log"
)

// TestID identifies one top-level test function by the package that declares it
// and its name.
type TestID struct {
	Pkg  string
	Name string
}

// String returns the test in the "package.TestName" form used in reports.
func (t TestID) String() string {
	return t.Pkg + "." + t.Name
}

// TestMap records what each test executed. Go's profile does not attribute
// blocks to tests, so it is built by running each test on its own.
type TestMap struct {
	profiles map[TestID]Profile
	mapped   map[string]struct{}
}

// Len returns the number of tests in the map.
func (t *TestMap) Len() int {
	return len(t.profiles)
}

// Mapped reports whether all the tests of a package were mapped. Callers run
// the whole suite of a package that was not.
func (t *TestMap) Mapped(pkg string) bool {
	_, ok := t.mapped[pkg]

	return ok
}

// TestsFor returns the tests that executed pos, ordered by package and name.
func (t *TestMap) TestsFor(pos token.Position) []TestID {
	var found []TestID
	for id, profile := range t.profiles {
		if profile.IsCovered(pos) {
			found = append(found, id)
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].Pkg != found[j].Pkg {
			return found[i].Pkg < found[j].Pkg
		}

		return found[i].Name < found[j].Name
	})

	return found
}

// Union returns a Profile holding every block any test executed, including
// lines only other packages' tests reach.
func (t *TestMap) Union() Profile {
	profiles := make([]Profile, 0, len(t.profiles))
	for _, p := range t.profiles {
		profiles = append(profiles, p)
	}

	return Merge(profiles...)
}

// listPattern selects what -run executes; benchmarks cannot kill a mutant.
const listPattern = "^(Test|Example|Fuzz)"

var testNameRe = regexp.MustCompile(`^(?:Test|Example|Fuzz)[\p{L}\p{N}_]*$`)

// testPackage is a package to map and the test binary compiled for it.
type testPackage struct {
	importPath string
	dir        string
	hasTests   bool
	binary     string
}

// BuildTestMap compiles each package's test binary once and runs each of its
// tests on its own. A package whose tests cannot all be mapped is left out.
func (c *Coverage) BuildTestMap() (*TestMap, error) {
	start := time.Now()
	_ = os.Chdir(c.mod.Root)

	pkgs, err := c.listPackages()
	if err != nil {
		return nil, err
	}

	key := cacheKey(c.cacheScope(), c.buildTags)
	path, pathErr := c.cachePath()
	cache := &mapCache{Version: cacheVersion, Key: key, Packages: map[string]cachedPackage{}}
	if pathErr == nil {
		cache = loadCache(path, key)
	}
	// Rebuilt from this run, so packages that went away drop out.
	next := &mapCache{Version: cacheVersion, Key: key, Packages: map[string]cachedPackage{}}

	tm := &TestMap{
		profiles: make(map[TestID]Profile),
		mapped:   make(map[string]struct{}),
	}

	log.Infof("Mapping the tests of %d packages to the code they execute...\n", len(pkgs))

	done, reused := 0, 0
	for _, pkg := range pkgs {
		// No tests is a complete answer: other packages' tests may still cover it.
		if !pkg.hasTests {
			tm.mapped[pkg.importPath] = struct{}{}

			continue
		}
		res := c.mapPackage(&pkg, tm, cache, next)
		done += res.tests
		if res.cached {
			reused += res.tests
		}
		if res.mapped {
			tm.mapped[pkg.importPath] = struct{}{}
		}
	}
	if pathErr == nil {
		if err := next.save(path); err != nil {
			log.Errorf("cannot write the test map cache: %v\n", err)
		}
	}
	log.Infof("Mapped %d of %d tests in %s (%d reused from the cache)\n", tm.Len(), done, time.Since(start), reused)

	return tm, nil
}

// mapResult is what became of one package's tests.
type mapResult struct {
	tests  int
	cached bool
	mapped bool
}

// mapPackage maps a package's tests, unless the cache holds a mapping made from
// a binary with the same build ID.
func (c *Coverage) mapPackage(pkg *testPackage, tm *TestMap, cache, next *mapCache) mapResult {
	binary, err := c.compileTests(pkg.importPath)
	if err != nil {
		log.Errorf("cannot compile the tests of %s, so it will run its whole suite: %v\n", pkg.importPath, err)

		return mapResult{}
	}
	pkg.binary = binary
	defer func() {
		_ = os.Remove(binary)
	}()

	// Without a build ID the mapping is made but not cached.
	id, err := c.buildID(binary)
	if err != nil {
		log.Errorf("cannot identify the test binary of %s, so its mapping will not be cached: %v\n",
			pkg.importPath, err)
	}
	if id != "" {
		if entry, ok := cache.Packages[pkg.importPath]; ok && entry.BuildID == id {
			for name, profile := range c.fromCache(entry.Tests) {
				tm.profiles[TestID{Pkg: pkg.importPath, Name: name}] = profile
			}
			next.Packages[pkg.importPath] = entry

			return mapResult{tests: len(entry.Tests), cached: true, mapped: true}
		}
	}

	names, err := c.listTests(pkg)
	if err != nil {
		log.Errorf("cannot list the tests of %s, so it will run its whole suite: %v\n", pkg.importPath, err)

		return mapResult{}
	}

	complete := true
	mapped := make(map[string]Profile, len(names))
	for _, name := range names {
		profile, err := c.profileForTest(pkg, name)
		if err != nil {
			log.Errorf("cannot map %s.%s, so %s will run its whole suite: %v\n",
				pkg.importPath, name, pkg.importPath, err)
			complete = false

			continue
		}
		mapped[name] = profile
	}
	// Selecting from half a package would skip the other half.
	if !complete {
		return mapResult{tests: len(names)}
	}
	for name, profile := range mapped {
		tm.profiles[TestID{Pkg: pkg.importPath, Name: name}] = profile
	}
	if id != "" {
		next.Packages[pkg.importPath] = cachedPackage{BuildID: id, Tests: c.toCache(mapped)}
	}

	return mapResult{tests: len(names), mapped: true}
}

const wholeModule = "./..."

// mapScope is the whole module with --cross-package, since a covering test can
// be anywhere, and the scanned path otherwise.
func (c *Coverage) mapScope() []string {
	if c.crossPackage {
		return []string{wholeModule}
	}

	return c.scanPath()
}

// goListFormat lists each package's directory and test file counts.
const goListFormat = `{{.ImportPath}}	{{.Dir}}	{{len .TestGoFiles}}	{{len .XTestGoFiles}}`

func (c *Coverage) listPackages() ([]testPackage, error) {
	args := []string{"list"}
	if c.buildTags != "" {
		args = append(args, "-tags", c.buildTags)
	}
	args = append(args, "-f", goListFormat)
	args = append(args, c.mapScope()...)
	out, err := c.cmdContext("go", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("impossible to list the packages of the module: %w\n%s", err, out)
	}

	return parsePackageList(string(out)), nil
}

// parsePackageList reads `go list -f goListFormat` output, skipping diagnostics.
func parsePackageList(out string) []testPackage {
	var pkgs []testPackage
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			continue
		}
		internal, err := strconv.Atoi(fields[2])
		if err != nil {
			continue
		}
		external, err := strconv.Atoi(fields[3])
		if err != nil {
			continue
		}
		pkgs = append(pkgs, testPackage{
			importPath: fields[0],
			dir:        fields[1],
			hasTests:   internal+external > 0,
		})
	}
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].importPath < pkgs[j].importPath })

	return pkgs
}

// compileTests builds the package's test binary, instrumented for coverage.
func (c *Coverage) compileTests(importPath string) (string, error) {
	binary := filepath.Join(c.workDir, strings.NewReplacer("/", "_", ".", "_").Replace(importPath)+".test")
	args := []string{"test", "-c", "-o", binary}
	if c.buildTags != "" {
		args = append(args, "-tags", c.buildTags)
	}
	args = append(args, "-coverpkg", c.testMapCoverPkg(importPath), importPath)

	if out, err := c.cmdContext("go", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w\n%s", err, out)
	}

	return binary, nil
}

// listTests asks the compiled binary which tests it holds.
func (c *Coverage) listTests(pkg *testPackage) ([]string, error) {
	cmd := c.cmdContext(pkg.binary, "-test.list", listPattern)
	cmd.Dir = pkg.dir

	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%w\n%s", err, out)
	}

	return parseTestNames(string(out)), nil
}

// parseTestNames keeps the test names from `-test.list` output, which also
// carries diagnostics.
func parseTestNames(out string) []string {
	var names []string
	for _, line := range strings.Split(out, "\n") {
		if testNameRe.MatchString(line) {
			names = append(names, line)
		}
	}

	return names
}

// testTimeout matches `go test`'s default, so a hanging test cannot stall the map.
const testTimeout = 10 * time.Minute

func (c *Coverage) profileForTest(pkg *testPackage, name string) (Profile, error) {
	// The binary runs in the package directory, as under `go test`, so the
	// profile path must be absolute.
	file, err := filepath.Abs(filepath.Join(c.workDir, "testmap.cov"))
	if err != nil {
		return nil, err
	}
	// A test that writes no profile must not be credited with the previous one.
	_ = os.Remove(file)

	cmd := c.cmdContext(pkg.binary,
		"-test.run", "^"+regexp.QuoteMeta(name)+"$",
		"-test.timeout", testTimeout.String(),
		"-test.coverprofile", file)
	cmd.Dir = pkg.dir

	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%w\n%s", err, out)
	}

	f, err := os.Open(file) //nolint:gosec // G304: the path is Gremlins' own working directory
	if err != nil {
		return nil, err
	}
	defer func(f *os.File) {
		_ = f.Close()
	}(f)

	return c.parse(f)
}

// testMapCoverPkg is the coverage scope a package's tests are mapped under: the
// whole module with --cross-package, the package itself otherwise.
func (c *Coverage) testMapCoverPkg(importPath string) string {
	if c.coverPkg != "" {
		return c.coverPkg
	}
	if c.crossPackage {
		return wholeModule
	}

	return importPath
}
