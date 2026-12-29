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

package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workdir"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// The rules of what the verdict cache keys, stores and believes are pinned in
// internal/cache. The tests here pin what the executor adds: which runs use
// the cache, what it hands the cache, and the two facts only a real go test
// shows, that -test.testlogfile records what the tests read and that the
// memory profile is written only once that log is complete. Each real run
// drives the engine end to end, and mutation testing repeats them for every
// engine mutant they reach, so they are few; the rest use a fake go test.

// cacheModule has a package a whose tests read a data file outside the
// package, which only the test log ties to the verdict, and a variable,
// leaving Big's CONDITIONALS_BOUNDARY mutant LIVED and killing its
// CONDITIONALS_NEGATION one.
var cacheModule = map[string]string{
	"go.mod":     "module example.com/cachemod\n\ngo 1.21\n",
	"dep/dep.go": "package dep\n\n// Threshold is what a compares against.\nfunc Threshold() int { return 1 }\n",
	"a/a.go": `package a

import "example.com/cachemod/dep"

// Big reports whether x is above the threshold.
func Big(x int) bool { return x > dep.Threshold() }
`,
	"a/a_test.go": `package a

import (
	"os"
	"testing"
)

func TestBig(t *testing.T) {
	if _, err := os.ReadFile("../shared/cases.txt"); err != nil {
		t.Fatal(err)
	}
	_ = os.Getenv("CACHE_PROBE")
	t.TempDir() // reads GOTMPDIR, which every gremlins run sets anew
	if !Big(5) || Big(0) {
		t.Fatal("wrong")
	}
}
`,
	"shared/cases.txt": "1 2\n",
}

const (
	cachePkg       = "example.com/cachemod/a"
	boundaryLived  = "CONDITIONALS_BOUNDARY LIVED"
	negationKilled = "CONDITIONALS_NEGATION KILLED"
)

// cacheRun is what one gremlins run over package a reported.
type cacheRun struct {
	statuses []string
	// goTests counts the go test runs: one per verdict not from the cache.
	goTests int64
	hits    int64
	stores  int64
}

// runWithCache drives the engine over package a with real go test runs.
func runWithCache(t *testing.T, dir, cacheDir string, set map[string]any) cacheRun {
	t.Helper()
	settings := map[string]any{
		configuration.UnleashDryRunKey:   false,
		configuration.UnleashCacheDirKey: cacheDir,
		// Only the two conditionals mutants of Big.
		configuration.MutantTypeEnabledKey(mutator.ArithmeticBase):  false,
		configuration.MutantTypeEnabledKey(mutator.InvertNegatives): false,
		configuration.MutantTypeEnabledKey(mutator.ReturnBool):      false,
	}
	for k, v := range set {
		settings[k] = v
	}
	viperSet(settings)
	defer viperReset()

	var goTests atomic.Int64
	counting := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if len(args) > 0 && args[0] == "test" {
			goTests.Add(1)
		}

		//nolint:gosec // the go command the executor asked for
		return exec.CommandContext(ctx, name, args...)
	}
	mod := gomodule.GoModule{Name: "example.com/cachemod", Root: dir, CallingDir: "a"}
	cov := coverage.Profile{"a.go": {{StartLine: 1, StartCol: 1, EndLine: 1000, EndCol: 1}}}
	jDealer := engine.NewExecutorDealer(t.Context(), mod, workdir.NewCachedDealer(t.TempDir()), time.Second,
		engine.WithExecContext(counting), engine.WithTimeout(2*time.Minute))
	eng := engine.New(mod, engine.CodeData{Cov: cov}, jDealer)
	res := eng.Run(context.Background())

	run := cacheRun{goTests: goTests.Load()}
	run.hits, run.stores, _ = jDealer.CacheStats()
	for _, m := range res.Mutants {
		run.statuses = append(run.statuses, m.Type().String()+" "+m.Status().String())
	}
	slices.Sort(run.statuses)

	return run
}

func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		writeModuleFile(t, dir, name, content)
	}

	return dir
}

func writeModuleFile(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestTheVerdictCacheWithRealTests stores a LIVED, never the KILLED beside
// it, serves the LIVED again without its tests, and runs them again once a
// file only the test log names has changed.
func TestTheVerdictCacheWithRealTests(t *testing.T) {
	dir := writeModule(t, cacheModule)
	cacheDir := t.TempDir()
	t.Setenv("CACHE_PROBE", "one")
	want := []string{boundaryLived, negationKilled}

	if got := runWithCache(t, dir, cacheDir, nil); !slices.Equal(got.statuses, want) || got.goTests != 2 || got.stores != 1 {
		t.Fatalf("cold run: %+v, want %v from 2 go test runs, the LIVED stored", got, want)
	}
	if got := runWithCache(t, dir, cacheDir, nil); !slices.Equal(got.statuses, want) || got.goTests != 1 || got.hits != 1 {
		t.Fatalf("repeat: %+v, want the LIVED from the cache", got)
	}
	writeModuleFile(t, dir, "shared/cases.txt", "1 2 3\n")
	if got := runWithCache(t, dir, cacheDir, nil); got.goTests != 2 || got.hits != 0 {
		t.Fatalf("after the data file changed: %+v, want both mutants run again", got)
	}
}

// TestALivedWhoseLogIsIncompleteIsNotStored: go test passes when a TestMain
// never runs the tests, but no memory profile proves the log complete.
func TestALivedWhoseLogIsIncompleteIsNotStored(t *testing.T) {
	files := map[string]string{}
	for k, v := range cacheModule {
		files[k] = v
	}
	files["a/a_test.go"] = "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\t_ = Big(1)\n\tos.Exit(0)\n}\n"
	dir := writeModule(t, files)

	got := runWithCache(t, dir, t.TempDir(), map[string]any{
		configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation): false,
	})

	if !slices.Equal(got.statuses, []string{boundaryLived}) || got.goTests != 1 || got.stores != 0 {
		t.Fatalf("got %+v, want one LIVED, not stored", got)
	}
}

// fakeGoTest stands in for go test. It writes the test log the executor asks
// for, listing reads, and a memory profile of seal; it fails while fails is
// above zero, and passes after.
type fakeGoTest struct {
	seal  string
	reads []string
	args  [][]string
	fails int
	m     sync.Mutex
}

func (f *fakeGoTest) exec(ctx context.Context, name string, args ...string) *exec.Cmd {
	f.m.Lock()
	defer f.m.Unlock()
	f.args = append(f.args, args)
	for _, a := range args {
		if p, ok := strings.CutPrefix(a, "-test.testlogfile="); ok {
			content := strings.Join(append([]string{"# test log"}, f.reads...), "\n") + "\n"
			_ = os.WriteFile(p, []byte(content), 0o600)
		}
		if p, ok := strings.CutPrefix(a, "-test.memprofile="); ok {
			_ = os.WriteFile(p, []byte(f.seal), 0o600)
		}
	}
	helper := "TestCoverageProcessSuccess"
	if f.fails > 0 {
		f.fails--
		helper = "TestProcessTestsFailure"
	}

	return getCmd(ctx, []string{"-test.run=" + helper, "--", name})
}

// failNext makes the next n runs fail.
func (f *fakeGoTest) failNext(n int) {
	f.m.Lock()
	defer f.m.Unlock()
	f.fails = n
}

// runs reports how many go test runs there were, and how many of them were
// handed a test log.
func (f *fakeGoTest) runs() (int, int) {
	f.m.Lock()
	defer f.m.Unlock()
	logged := 0
	for _, a := range f.args {
		if slices.ContainsFunc(a, func(s string) bool { return strings.HasPrefix(s, "-test.testlogfile=") }) {
			logged++
		}
	}

	return len(f.args), logged
}

// fakeCache is an executor dealer with a fake go test over a module laid out
// like cacheModule, and the overlay of a mutant of package a.
type fakeCache struct {
	dealer  *engine.MutantExecutorDealer
	overlay string
}

type fakeCacheSetup struct {
	set    map[string]any
	wdd    workdir.Dealer
	opts   []engine.ExecutorDealerOption
	modDir string
}

func newFakeCache(t *testing.T, fake *fakeGoTest, s fakeCacheSetup) *fakeCache {
	t.Helper()
	dir := s.modDir
	if dir == "" {
		dir = writeModule(t, cacheModule)
	}
	settings := map[string]any{
		configuration.UnleashDryRunKey:         false,
		configuration.UnleashCacheDirKey:       filepath.Join(t.TempDir(), "cache"),
		configuration.UnleashCacheEnvIgnoreKey: " CACHE_IGNORED_* ,, CACHE_RUN_ID",
	}
	for k, v := range s.set {
		settings[k] = v
	}
	viperSet(settings)
	defer viperReset()

	mutated := filepath.Join(t.TempDir(), "a.go")
	writeModuleFile(t, filepath.Dir(mutated), filepath.Base(mutated), "package a\n")
	overlay, _ := json.Marshal(map[string]any{"Replace": map[string]string{filepath.Join(dir, "a", "a.go"): mutated}})
	overlayPath := filepath.Join(t.TempDir(), "overlay.json")
	writeModuleFile(t, filepath.Dir(overlayPath), filepath.Base(overlayPath), string(overlay))

	wdd := s.wdd
	if wdd == nil {
		wdd = workdir.NewCachedDealer(t.TempDir())
	}
	mod := gomodule.GoModule{Name: "example.com/cachemod", Root: dir, CallingDir: "a"}
	opts := append([]engine.ExecutorDealerOption{engine.WithExecContext(fake.exec)}, s.opts...)

	return &fakeCache{
		dealer:  engine.NewExecutorDealer(t.Context(), mod, wdd, time.Second, opts...),
		overlay: overlayPath,
	}
}

// judge runs one mutant of pkg through an executor and returns its status.
func (c *fakeCache) judge(pkg string) mutator.Status {
	return c.judged(pkg).Status()
}

// judged runs one mutant of pkg through an executor and returns it.
func (c *fakeCache) judged(pkg string) mutator.Mutator {
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: pkg, overlay: c.overlay}
	outCh := make(chan mutator.Mutator, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	c.dealer.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	return <-outCh
}

// TestTheExecutorStoresWhatItsRunProves follows one mutant through the
// cache: what is stored is served without a go test, a run is handed a test
// log only when the cache takes part, and a log is believed complete only
// when the memory profile has content.
func TestTheExecutorStoresWhatItsRunProves(t *testing.T) {
	testCases := []struct {
		name       string
		seal       string
		want       mutator.Status
		fails      int
		confirm    int
		wantRuns   int
		wantLogged int
		stored     bool
	}{
		{name: "a LIVED with a sealed log", seal: "x", want: mutator.Lived, stored: true, wantRuns: 1, wantLogged: 1},
		{name: "a LIVED whose profile is empty", want: mutator.Lived, wantRuns: 2, wantLogged: 2},
		// Without --confirm-kills nothing says the kill would repeat.
		{name: "an unconfirmed KILLED", seal: "x", fails: 1, want: mutator.Killed, wantRuns: 2, wantLogged: 2},
		{
			// The rerun is judged without the cache's log, and a FLAKY is
			// not a verdict to keep.
			name: "a kill that does not repeat", seal: "x", fails: 1, confirm: 1,
			want: mutator.Flaky, wantRuns: 4, wantLogged: 2,
		},
		{
			name: "a kill every rerun confirms", seal: "x", fails: 2, confirm: 1,
			want: mutator.Killed, stored: true, wantRuns: 2, wantLogged: 1,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeGoTest{seal: tc.seal}
			c := newFakeCache(t, fake, fakeCacheSetup{set: map[string]any{configuration.UnleashConfirmKillsKey: tc.confirm}})
			for i := range 2 {
				fake.failNext(tc.fails)
				m := c.judged(cachePkg)
				if got := m.Status(); got != tc.want {
					t.Fatalf("run %d: got %s, want %s", i, got, tc.want)
				}
				// A kill the cache serves names its tests as the run did.
				if tc.want == mutator.Killed && !slices.Equal(m.KilledBy(), []string{"example.com.TestX"}) {
					t.Errorf("run %d: KilledBy() = %v", i, m.KilledBy())
				}
				// A verdict served from the cache says so, and has no run to time.
				want := mutator.Outcome{Timeout: c.dealer.Timeout()}
				if i == 1 && tc.stored {
					want = mutator.Outcome{Reason: mutator.ReasonCached}
				}
				got := m.Outcome()
				got.Elapsed = 0
				if got != want {
					t.Errorf("run %d: got outcome %+v, want %+v", i, got, want)
				}
			}
			hits, stores, cached := c.dealer.CacheStats()
			wantHits, wantStores := int64(0), int64(0)
			if tc.stored {
				wantHits, wantStores = 1, 1
			}
			if !cached || hits != wantHits || stores != wantStores {
				t.Errorf("hits %d, stores %d, cached %v; want %d, %d, true", hits, stores, cached, wantHits, wantStores)
			}
			if runs, logged := fake.runs(); runs != tc.wantRuns || logged != tc.wantLogged {
				t.Errorf("%d go test runs, %d with a test log; want %d and %d", runs, logged, tc.wantRuns, tc.wantLogged)
			}
		})
	}
}

// TestTheExecutorKeysTheEnvironment: the cache sees the environment gremlins
// runs in, less the variables --cache-env-ignore names, and each test run's
// own environment, which holds what the test log says the tests read.
func TestTheExecutorKeysTheEnvironment(t *testing.T) {
	dir := writeModule(t, cacheModule)
	cacheDir := filepath.Join(t.TempDir(), "cache")
	fake := &fakeGoTest{seal: "x", reads: []string{"getenv CACHE_PROBE"}}
	judge := func() {
		t.Helper()
		c := newFakeCache(t, fake, fakeCacheSetup{modDir: dir, set: map[string]any{configuration.UnleashCacheDirKey: cacheDir}})
		if got := c.judge(cachePkg); got != mutator.Lived {
			t.Fatalf("got %s", got)
		}
	}
	steps := []struct {
		change func(t *testing.T)
		name   string
		miss   bool
	}{
		{name: "a cold cache", change: func(*testing.T) {}, miss: true},
		{name: "nothing", change: func(*testing.T) {}},
		{name: "ignored variables", change: func(t *testing.T) {
			t.Setenv("CACHE_IGNORED_RUN", "x")
			t.Setenv("CACHE_RUN_ID", "7")
		}},
		{name: "a variable the tests read", change: func(t *testing.T) { t.Setenv("CACHE_PROBE", "two") }, miss: true},
		// An initialiser or a TestMain could read it before the log starts.
		{name: "any other variable", change: func(t *testing.T) { t.Setenv("CACHE_UNREAD", "x") }, miss: true},
	}
	for _, step := range steps {
		before, _ := fake.runs()
		step.change(t)
		judge()
		if after, _ := fake.runs(); (after > before) != step.miss {
			t.Errorf("%s changed: ran the tests %v, want %v", step.name, after > before, step.miss)
		}
	}
}

// lockedBuffer is a log the workers can write at once.
type lockedBuffer struct {
	b bytes.Buffer
	m sync.Mutex
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.m.Lock()
	defer l.m.Unlock()

	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.m.Lock()
	defer l.m.Unlock()

	return l.b.String()
}

// missingWorkDir hands out working directories, but its own does not exist.
type missingWorkDir struct{ t *testing.T }

func (d missingWorkDir) Get(string) (string, error) { return d.t.TempDir(), nil }
func (missingWorkDir) Clean()                       {}
func (d missingWorkDir) WorkDir() string {
	return filepath.Join(os.TempDir(), "gremlins-missing-workdir")
}

// TestTheVerdictCacheStepsAside covers the runs the cache does not take part
// in, and the failures that leave a mutant to its tests.
func TestTheVerdictCacheStepsAside(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	writeModuleFile(t, filepath.Dir(file), filepath.Base(file), "")
	testCases := []struct {
		setup      func(t *testing.T, cacheDir string) fakeCacheSetup
		name       string
		pkg        string
		wantLog    string
		cached     bool
		wantRuns   int
		wantLogged int
	}{
		{
			name: "no cache dir",
			setup: func(*testing.T, string) fakeCacheSetup {
				return fakeCacheSetup{set: map[string]any{configuration.UnleashCacheDirKey: ""}}
			},
			wantRuns: 1,
		},
		{
			name: "a dry run",
			setup: func(*testing.T, string) fakeCacheSetup {
				return fakeCacheSetup{set: map[string]any{configuration.UnleashDryRunKey: true}}
			},
		},
		{
			name: "integration mode",
			setup: func(*testing.T, string) fakeCacheSetup {
				return fakeCacheSetup{set: map[string]any{configuration.UnleashIntegrationMode: true}}
			},
			wantLog:  "not used in integration mode",
			wantRuns: 1,
		},
		{
			name: "a cache that cannot be opened",
			setup: func(*testing.T, string) fakeCacheSetup {
				return fakeCacheSetup{set: map[string]any{configuration.UnleashCacheDirKey: filepath.Join(file, "cache")}}
			},
			wantLog:  "verdict cache disabled",
			wantRuns: 1,
		},
		{
			name: "tests in several packages",
			setup: func(*testing.T, string) fakeCacheSetup {
				return fakeCacheSetup{opts: []engine.ExecutorDealerOption{engine.WithDependents(dependentsStub{cachePkg: {"example.com/cachemod/b"}})}}
			},
			cached:   true,
			wantRuns: 1,
		},
		{
			name:     "a package go list cannot find",
			setup:    func(*testing.T, string) fakeCacheSetup { return fakeCacheSetup{} },
			pkg:      "example.com/elsewhere",
			wantLog:  "is tested without it",
			cached:   true,
			wantRuns: 1,
		},
		{
			name:     "no place for the test log",
			setup:    func(t *testing.T, _ string) fakeCacheSetup { return fakeCacheSetup{wdd: missingWorkDir{t}} },
			wantLog:  "is tested without it",
			cached:   true,
			wantRuns: 1,
		},
		{
			name: "a cache that cannot be written",
			setup: func(t *testing.T, cacheDir string) fakeCacheSetup {
				// Every entry's directory is taken by a file.
				for _, c := range "0123456789abcdef" {
					for _, d := range "0123456789abcdef" {
						writeModuleFile(t, cacheDir, string(c)+string(d), "")
					}
				}

				return fakeCacheSetup{set: map[string]any{configuration.UnleashCacheDirKey: cacheDir}}
			},
			wantLog:    "cannot store",
			cached:     true,
			wantRuns:   1,
			wantLogged: 1,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			out := &lockedBuffer{}
			log.Init(out, out)
			defer log.Reset()
			fake := &fakeGoTest{seal: "x"}
			c := newFakeCache(t, fake, tc.setup(t, t.TempDir()))
			pkg := tc.pkg
			if pkg == "" {
				pkg = cachePkg
			}

			c.judge(pkg)

			hits, stores, cached := c.dealer.CacheStats()
			if cached != tc.cached || hits != 0 || stores != 0 {
				t.Errorf("hits %d, stores %d, cached %v; want nothing reused or stored, cached %v", hits, stores, cached, tc.cached)
			}
			// A run the cache does not judge has no test log to write.
			if runs, logged := fake.runs(); runs != tc.wantRuns || logged != tc.wantLogged {
				t.Errorf("%d go test runs, %d with a test log; want %d and %d", runs, logged, tc.wantRuns, tc.wantLogged)
			}
			if !strings.Contains(out.String(), tc.wantLog) {
				t.Errorf("log %q does not say %q", out.String(), tc.wantLog)
			}
		})
	}
}
