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
	"cmp"
	"fmt"
	"go/token"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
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
	// times is how long each test's mapping run took, where known.
	times  map[TestID]time.Duration
	mapped map[string]struct{}
	// tests is how many tests mapping tried, reused how many came from the cache.
	tests, reused int
}

// Len returns the number of tests in the map.
func (t *TestMap) Len() int {
	return len(t.profiles)
}

// Stats returns how many tests mapping tried, and how many of them came
// from the cache.
func (t *TestMap) Stats() (int, int) {
	return t.tests, t.reused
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
	slices.SortFunc(found, func(a, b TestID) int {
		return cmp.Or(strings.Compare(a.Pkg, b.Pkg), strings.Compare(a.Name, b.Name))
	})

	return found
}

// RunTime is how long the named tests of pkg took in their mapping runs, added
// up. A name pkg has no test of adds nothing. It is false when pkg was not
// mapped or one of its tests has no time, such as one from an older cache.
func (t *TestMap) RunTime(pkg string, names []string) (time.Duration, bool) {
	if !t.Mapped(pkg) {
		return 0, false
	}
	var total time.Duration
	for _, name := range names {
		id := TestID{Pkg: pkg, Name: name}
		if _, ok := t.profiles[id]; !ok {
			continue
		}
		d, ok := t.times[id]
		if !ok {
			return 0, false
		}
		total += d
	}

	return total, true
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
	if c.mapScoped {
		pkgs = slices.DeleteFunc(pkgs, func(p testPackage) bool { return !c.mapOnly[p.importPath] })
	}
	for _, pkg := range pkgs {
		if pkg.hasTests {
			c.mapTargets = append(c.mapTargets, pkg.importPath)
		}
	}

	// Without a cache directory the map is still built, just not remembered.
	cacheDir, err := c.cacheDirPath(cacheKey(c.cacheScope(), c.buildTags))
	if err != nil {
		cacheDir = ""
	}

	tm := &TestMap{
		profiles: make(map[TestID]Profile),
		times:    make(map[TestID]time.Duration),
		mapped:   make(map[string]struct{}),
	}

	log.Infof("Mapping the tests of %d packages to the code they execute...\n", len(pkgs))
	if c.mapGroups > 0 {
		log.Infof("Running a package's tests in at most %d groups, %d at a time\n", c.mapGroups, c.mapWorkers)
	} else if c.mapWorkers > 1 {
		log.Infof("Running up to %d of a package's tests at a time\n", c.mapWorkers)
	}

	done, reused := 0, 0
	for _, pkg := range pkgs {
		// No tests is a complete answer: other packages' tests may still cover it.
		if !pkg.hasTests {
			tm.mapped[pkg.importPath] = struct{}{}

			continue
		}
		res := c.mapPackage(&pkg, tm, cacheDir)
		done += res.tests
		reused += res.reused
		if res.mapped {
			tm.mapped[pkg.importPath] = struct{}{}
		}
	}
	log.Infof("Mapped %d of %d tests in %s (%d reused from the cache)\n", tm.Len(), done, time.Since(start), reused)
	tm.tests, tm.reused = done, reused

	return tm, nil
}

// mapResult is what became of one package's tests, and how many came from the
// cache.
type mapResult struct {
	tests  int
	reused int
	mapped bool
}

// mapPackage maps a package's tests, except those the cache holds and the
// change since cannot have reached. A package nothing has changed under is
// served from the cache without compiling. An empty cacheDir means no cache.
func (c *Coverage) mapPackage(pkg *testPackage, tm *TestMap, cacheDir string) mapResult {
	// Read before compiling, so an edit made meanwhile reads as a change next run.
	source := c.sourceOf(pkg)
	testData, testDataOK := testDataOf(pkg.dir)
	if !testDataOK {
		log.Errorf("cannot read the testdata of %s, so all its tests will be re-mapped\n", pkg.importPath)
	}
	var cached cachedPackage
	hit := false
	if cacheDir != "" {
		cached, hit = loadCachedPackage(cacheDir, pkg.importPath)
	}
	// A test can read its testdata as it runs, so a change there can reach any test.
	hit = hit && testDataOK && cached.TestData == testData
	if hit && unchanged(cached, source) {
		return c.serveCached(tm, pkg.importPath, cached)
	}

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
	hit = hit && id != ""
	if hit && cached.BuildID == id {
		// The same binary under another print (a file it is not built from)
		// means the stored print is out of date: store this one, so the next
		// run needs no compile. A print that could not be read is not stored.
		if source.Shell != "" {
			cached.Source = source
			if err := cached.save(cacheDir); err != nil {
				log.Errorf("cannot write the test map cache for %s: %v\n", pkg.importPath, err)
			}
		}

		return c.serveCached(tm, pkg.importPath, cached)
	}

	names, err := c.listTests(pkg)
	if err != nil {
		log.Errorf("cannot list the tests of %s, so it will run its whole suite: %v\n", pkg.importPath, err)

		return mapResult{}
	}

	var kept map[string]Profile
	if hit {
		kept = c.reusableFrom(cached, source)
	}
	var toRun []string
	for _, name := range names {
		if _, ok := kept[name]; !ok {
			toRun = append(toRun, name)
		}
	}

	complete, reused := true, 0
	mapped := make(map[string]Profile, len(names))
	times := make(map[string]time.Duration, len(names))
	results := c.runTests(pkg, toRun)
	// Read in the listed order, not the order the runs finished in.
	for _, name := range names {
		if profile, ok := kept[name]; ok {
			mapped[name] = profile
			if d, ok := cached.Times[name]; ok {
				times[name] = d
			}
			reused++

			continue
		}
		r := results[name]
		// A package already lost is not worth the re-runs.
		if complete {
			r = c.aloneIfBent(pkg, name, r)
		}
		if r.err != nil {
			log.Errorf("cannot map %s.%s, so %s will run its whole suite: %v\n",
				pkg.importPath, name, pkg.importPath, r.err)
			complete = false

			continue
		}
		mapped[name] = r.profile
		times[name] = r.elapsed
	}
	// Selecting from half a package would skip the other half.
	if !complete {
		return mapResult{tests: len(names)}
	}
	for name, profile := range mapped {
		tm.profiles[TestID{Pkg: pkg.importPath, Name: name}] = profile
	}
	tm.addTimes(pkg.importPath, times)
	if id != "" && cacheDir != "" && testDataOK {
		entry := cachedPackage{
			Version: cacheVersion, ImportPath: pkg.importPath, BuildID: id,
			Source: source, Tests: c.toCache(mapped), TestData: testData, Times: times,
		}
		if err := entry.save(cacheDir); err != nil {
			log.Errorf("cannot write the test map cache for %s: %v\n", pkg.importPath, err)
		}
	}

	return mapResult{tests: len(names), reused: reused, mapped: true}
}

// unchanged reports whether a cached entry can be served without compiling the
// package's tests: its source print, positions included, and its build inputs
// equal the ones it was mapped under. The binary would then differ from the one
// the entry was mapped from only in what neither print sees: a toolchain edited
// in place under the same GOVERSION, a module cache dependency edited in place
// (-modcacherw), the files a GOFLAGS -overlay names (only its text is hashed),
// or the flags compileTests passes, which change only with cacheVersion. A print that could not be read (see sourceOf)
// is a change.
func unchanged(cached cachedPackage, now sourcePrint) bool {
	was := cached.Source

	return cached.BuildID != "" && now.Shell != "" &&
		was.Shell == now.Shell && was.Inputs == now.Inputs && maps.Equal(was.Decls, now.Decls)
}

// serveCached puts every mapping of a cached entry in the map.
func (c *Coverage) serveCached(tm *TestMap, importPath string, cached cachedPackage) mapResult {
	for name, profile := range c.fromCache(cached.Tests) {
		tm.profiles[TestID{Pkg: importPath, Name: name}] = profile
	}

	tm.addTimes(importPath, cached.Times)

	return mapResult{tests: len(cached.Tests), reused: len(cached.Tests), mapped: true}
}

func (t *TestMap) addTimes(pkg string, times map[string]time.Duration) {
	for name, d := range times {
		t.times[TestID{Pkg: pkg, Name: name}] = d
	}
}

// sourceOf is the package's source print, empty when it cannot be read or a
// profile also holds other packages' lines.
func (c *Coverage) sourceOf(pkg *testPackage) sourcePrint {
	if c.testMapCoverPkg(pkg.importPath) != pkg.importPath {
		return sourcePrint{}
	}
	source, ok := c.sourcePrintOf(pkg)
	if ok {
		source.Inputs, ok = c.buildInputsOf(pkg)
	}
	if !ok {
		log.Errorf("cannot read what %s is built from, so a change to it will re-map all its tests\n", pkg.importPath)

		return sourcePrint{}
	}

	return source
}

// reusableFrom returns the cached mappings the change since cannot have
// reached, named as this run names files.
func (c *Coverage) reusableFrom(cached cachedPackage, now sourcePrint) map[string]Profile {
	kept, ok := reusable(cached, now)
	if !ok {
		return nil
	}

	return c.fromCache(kept)
}

// testRun is what one test's mapping run executed, or why it could not be
// mapped. skipped is known only beside other tests or in a group, where the run
// is verbose.
type testRun struct {
	profile Profile
	err     error
	elapsed time.Duration
	skipped bool
}

func (c *Coverage) runTest(pkg *testPackage, name string) testRun {
	r, _ := c.profileOf(pkg, name)

	return r
}

// runGroup maps tests in one process and credits each with all the group
// executed, which can only select more tests than a mutant needs. A failed
// group is halved until the tests that failed stand alone, and a test that
// skipped is marked, for aloneIfBent. Each test's time is its share of the run.
func (c *Coverage) runGroup(pkg *testPackage, names []string) map[string]testRun {
	if len(names) == 1 {
		return map[string]testRun{names[0]: c.runTest(pkg, names[0])}
	}
	r, skipped := c.profileOf(pkg, names...)
	if r.err != nil {
		half := len(names) / 2
		results := c.runGroup(pkg, names[:half])
		maps.Copy(results, c.runGroup(pkg, names[half:]))

		return results
	}
	results := make(map[string]testRun, len(names))
	r.elapsed /= time.Duration(len(names))
	for _, name := range names {
		r.skipped = skipped[name]
		results[name] = r
	}

	return results
}

// groupsOf splits a package's tests into what each mapping process runs: one
// test, or with mapGroups at most that many runs of neighbours.
func (c *Coverage) groupsOf(names []string) iter.Seq[[]string] {
	size := 1
	if c.mapGroups > 0 {
		size = max((len(names)+c.mapGroups-1)/c.mapGroups, 1)
	}

	return slices.Chunk(names, size)
}

// runTests runs the named tests, at most mapWorkers groups at a time, each
// group in its own process with its own profile.
func (c *Coverage) runTests(pkg *testPackage, names []string) map[string]testRun {
	results := make(map[string]testRun, len(names))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, c.mapWorkers)
	for group := range c.groupsOf(names) {
		slots <- struct{}{}
		wg.Go(func() {
			got := c.runGroup(pkg, group)
			mu.Lock()
			maps.Copy(results, got)
			mu.Unlock()
			<-slots
		})
	}
	wg.Wait()

	return results
}

// aloneIfBent re-runs alone a test that failed or skipped beside others or in a
// group, so a mapping never comes from a run that shared load (a database,
// memory) bent.
func (c *Coverage) aloneIfBent(pkg *testPackage, name string, r testRun) testRun {
	if !r.skipped && (r.err == nil || c.mapWorkers <= 1) {
		return r
	}
	what := "skipped"
	if r.err != nil {
		what = "failed"
	}
	log.Infof("re-running %s.%s alone: it %s beside other tests\n", pkg.importPath, name, what)

	return c.runTest(pkg, name)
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
	slices.SortFunc(pkgs, func(a, b testPackage) int { return strings.Compare(a.importPath, b.importPath) })

	return pkgs
}

// compileTests builds the package's test binary, instrumented for coverage.
// A change to the flags it passes needs a new cacheVersion: a package served
// without compiling (see unchanged) never sees them.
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

// skipReport matches the line a verbose run prints for a skipped test, and
// captures the test's name without its subtests'.
var skipReport = regexp.MustCompile(`--- SKIP: ([^\s/]+)`)

// profileOf runs the named tests in one process and records what they executed,
// how long the binary ran, and which of them reported a skip, in a subtest
// included. Only beside other tests is it run with -test.v, which a skip report
// needs, so one worker runs a lone test with the command it always ran.
func (c *Coverage) profileOf(pkg *testPackage, names ...string) (testRun, map[string]bool) {
	// Each run gets a fresh directory under the absolute work dir: tests run at
	// once, and one that writes no profile must find none.
	dir, err := os.MkdirTemp(c.mapDir, "testmap-")
	if err != nil {
		return testRun{err: err}, nil
	}
	defer func() {
		_ = os.RemoveAll(dir)
	}()
	file := filepath.Join(dir, "profile.cov")

	// go test's default, so a hanging test cannot stall the map.
	timeout := 10 * time.Minute
	args := []string{
		"-test.run", runPattern(names),
		"-test.timeout", timeout.String(),
		"-test.coverprofile", file,
	}
	if c.mapWorkers > 1 || len(names) > 1 {
		args = append(args, "-test.v")
	}
	cmd := c.cmdContext(pkg.binary, args...)
	cmd.Dir = pkg.dir

	start := time.Now()
	out, err := cmd.CombinedOutput()
	elapsed := time.Since(start)
	if err != nil {
		return testRun{err: fmt.Errorf("%w\n%s", err, out)}, nil
	}
	skipped := map[string]bool{}
	for _, m := range skipReport.FindAllSubmatch(out, -1) {
		skipped[string(m[1])] = true
	}

	f, err := os.Open(file) //nolint:gosec // G304: the path is Gremlins' own working directory
	if err != nil {
		return testRun{err: err}, nil
	}
	defer func(f *os.File) {
		_ = f.Close()
	}(f)

	profile, err := c.parse(f)

	return testRun{profile: profile, err: err, elapsed: elapsed, skipped: len(skipped) > 0}, skipped
}

// runPattern is the -test.run pattern of exactly the named tests.
func runPattern(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = regexp.QuoteMeta(name)
	}
	if len(quoted) == 1 {
		return "^" + quoted[0] + "$"
	}

	return "^(?:" + strings.Join(quoted, "|") + ")$"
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
