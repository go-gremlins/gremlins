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
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// cacheModule has a package a, whose tests read a data file and a variable
// and leave both of Big's mutants LIVED, the only verdict the cache keeps;
// a dependency of it, dep, with tests of its own; b, which imports a; and
// other, which nothing in a's closure imports.
var cacheModule = map[string]string{
	"go.mod":          "module example.com/cachemod\n\ngo 1.21\n",
	"dep/dep.go":      "package dep\n\n// Threshold is what a compares against.\nfunc Threshold() int { return 1 }\n",
	"dep/dep_test.go": "package dep\n",
	"other/other.go":  "package other\n\n// X is in no closure of a.\nfunc X() int { return 2 }\n",
	"b/b.go":          "package b\n\nimport \"example.com/cachemod/a\"\n\n// Two is big.\nvar Two = a.Big(2)\n",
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
	if _, err := os.ReadFile("testdata/cases.txt"); err != nil {
		t.Fatal(err)
	}
	_ = os.Getenv("CACHE_PROBE")
	_, _ = Big(1), Big(2)
}
`,
	"a/testdata/cases.txt": "1 2\n",
}

const (
	boundaryKilled = "CONDITIONALS_BOUNDARY KILLED"
	boundaryLived  = "CONDITIONALS_BOUNDARY LIVED"
	negationKilled = "CONDITIONALS_NEGATION KILLED"
	negationLived  = "CONDITIONALS_NEGATION LIVED"
)

// cacheRun is what one gremlins run over package a reported.
type cacheRun struct {
	statuses []string
	// goTests counts the go test runs: one per verdict not from the cache.
	goTests int64
	hits    int64
	stores  int64
	cached  bool
}

type cacheSetup struct {
	set    map[string]any
	opts   []engine.ExecutorDealerOption
	dealer workdir.Dealer
	root   string
	name   string
}

func runWithCache(t *testing.T, dir, cacheDir string) cacheRun {
	t.Helper()

	return runCacheSetup(t, dir, cacheDir, cacheSetup{})
}

func runCacheSetup(t *testing.T, dir, cacheDir string, s cacheSetup) cacheRun {
	t.Helper()
	set := map[string]any{
		configuration.UnleashDryRunKey:         false,
		configuration.UnleashCacheDirKey:       cacheDir,
		configuration.UnleashCacheEnvIgnoreKey: "CACHE_IGNORED_*, CACHE_RUN_ID",
		// Only the two conditionals mutants of Big.
		configuration.MutantTypeEnabledKey(mutator.ArithmeticBase):  false,
		configuration.MutantTypeEnabledKey(mutator.InvertNegatives): false,
	}
	for k, v := range s.set {
		set[k] = v
	}
	viperSet(set)
	defer viperReset()

	var goTests atomic.Int64
	counting := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if len(args) > 0 && args[0] == "test" {
			goTests.Add(1)
		}

		//nolint:gosec // the go command the executor asked for
		return exec.CommandContext(ctx, name, args...)
	}
	root, name := dir, "example.com/cachemod"
	if s.root != "" {
		root = s.root
	}
	if s.name != "" {
		name = s.name
	}
	mod := gomodule.GoModule{Name: name, Root: root, CallingDir: "a"}
	cov := coverage.Profile{"a.go": {{StartLine: 1, StartCol: 1, EndLine: 1000, EndCol: 1}}}
	dealer := s.dealer
	if dealer == nil {
		dealer = workdir.NewCachedDealer(t.TempDir())
	}
	opts := append([]engine.ExecutorDealerOption{engine.WithExecContext(counting), engine.WithTimeout(2 * time.Minute)}, s.opts...)
	jDealer := engine.NewExecutorDealer(t.Context(), mod, dealer, time.Second, opts...)
	eng := engine.New(mod, engine.CodeData{Cov: cov}, jDealer)
	res := eng.Run(context.Background())

	run := cacheRun{goTests: goTests.Load()}
	run.hits, run.stores, run.cached = jDealer.CacheStats()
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
	//nolint:gosec // a file of the throwaway module
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	//nolint:gosec // a file of the throwaway module
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	writeModuleFile(t, dir, name, string(b)+text)
}

// TestTheVerdictCacheIsInvalidatedByWhatAVerdictReads runs the same mutants
// again and again, changing one thing between runs, and asserts whether
// gremlins ran the tests again. After a miss, a repeat must come wholly from
// the cache, so the next step's miss is its own.
func TestTheVerdictCacheIsInvalidatedByWhatAVerdictReads(t *testing.T) {
	dir := writeModule(t, cacheModule)
	cacheDir := t.TempDir()
	t.Setenv("CACHE_PROBE", "one")

	first := runWithCache(t, dir, cacheDir)
	if want := []string{boundaryLived, negationLived}; !slices.Equal(first.statuses, want) {
		t.Fatalf("got %v, want %v", first.statuses, want)
	}
	if first.goTests != 2 || first.stores != 2 || first.hits != 0 {
		t.Fatalf("a cold cache must run and store every mutant: %+v", first)
	}
	assertHit := func(t *testing.T, why string) {
		t.Helper()
		got := runWithCache(t, dir, cacheDir)
		if got.goTests != 0 || got.hits != 2 || !slices.Equal(got.statuses, first.statuses) {
			t.Fatalf("%s: expected every verdict from the cache, got %+v", why, got)
		}
	}
	assertMiss := func(t *testing.T, why string) {
		t.Helper()
		got := runWithCache(t, dir, cacheDir)
		if got.goTests != 2 || got.hits != 0 {
			t.Fatalf("%s: expected every mutant to run again, got %+v", why, got)
		}
		assertHit(t, why+", repeated")
	}

	assertHit(t, "nothing changed")
	steps := []struct {
		change func(t *testing.T)
		name   string
		miss   bool
	}{
		{name: "the package's test file", change: func(t *testing.T) { appendTo(t, dir, "a/a_test.go", "\n// edited\n") }, miss: true},
		{name: "a data file the tests read", change: func(t *testing.T) { appendTo(t, dir, "a/testdata/cases.txt", "3\n") }, miss: true},
		{name: "a variable the tests read", change: func(t *testing.T) { t.Setenv("CACHE_PROBE", "two") }, miss: true},
		{name: "a dependency's source", change: func(t *testing.T) { appendTo(t, dir, "dep/dep.go", "\n// edited\n") }, miss: true},
		{name: "go.mod", change: func(t *testing.T) { appendTo(t, dir, "go.mod", "\n// edited\n") }, miss: true},
		{name: "a dependency's test file", change: func(t *testing.T) { appendTo(t, dir, "dep/dep_test.go", "\n// edited\n") }},
		{name: "a package outside the closure", change: func(t *testing.T) { appendTo(t, dir, "other/other.go", "\n// edited\n") }},
		// An initialiser or a TestMain could read it before the log starts.
		{name: "a variable nothing reads", change: func(t *testing.T) { t.Setenv("CACHE_UNREAD", "x") }, miss: true},
		{name: "ignored variables", change: func(t *testing.T) {
			t.Setenv("CACHE_IGNORED_RUN", "x")
			t.Setenv("CACHE_RUN_ID", "7")
		}},
	}
	for _, step := range steps {
		step.change(t)
		if step.miss {
			assertMiss(t, step.name+" changes")
		} else {
			assertHit(t, step.name+" changes")
		}
	}
}

// TestOnlyVerdictsTheCacheCanProveAreStored: a KILLED is never kept, since one
// flaky failure would be served as a kill for good, whether the binary failed
// a test or panicked before closing its test log; a LIVED is.
func TestOnlyVerdictsTheCacheCanProveAreStored(t *testing.T) {
	testCases := []struct {
		name   string
		test   string
		want   []string
		stores int64
	}{
		{
			// The test reads enough variables first that the log's buffer is
			// flushed: the log on disk is a well-formed prefix, and only the
			// missing memory profile keeps it from being stored.
			name: "a KILLED from a panicking test binary",
			test: `package a

import (
	"fmt"
	"os"
	"testing"
)

func TestBig(t *testing.T) {
	for i := 0; i < 2000; i++ {
		_ = os.Getenv(fmt.Sprintf("CACHE_FILL_%d", i))
	}
	if Big(1) || !Big(2) {
		panic("wrong")
	}
}
`,
			want: []string{boundaryKilled, negationKilled},
		},
		{
			// go test passes without a test log the binary completed, so
			// nothing proves what the tests read.
			name: "a LIVED from a TestMain that never runs the tests",
			test: "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestMain(m *testing.M) {\n\t_ = Big(1)\n\tos.Exit(0)\n}\n",
			want: []string{boundaryLived, negationLived},
		},
		{
			name: "a KILLED from a failing test",
			test: "package a\n\nimport \"testing\"\n\nfunc TestBig(t *testing.T) {\n\tif Big(1) || !Big(2) {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n",
			want: []string{boundaryKilled, negationKilled},
		},
		{
			name:   "a LIVED beside a KILLED",
			test:   "package a\n\nimport \"testing\"\n\nfunc TestBig(t *testing.T) {\n\tif !Big(5) || Big(0) {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n",
			want:   []string{boundaryLived, negationKilled},
			stores: 1,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			files := maps(cacheModule)
			files["a/a_test.go"] = tc.test
			dir := writeModule(t, files)
			cacheDir := t.TempDir()
			for i := range 2 {
				got := runWithCache(t, dir, cacheDir)
				if !slices.Equal(got.statuses, tc.want) {
					t.Fatalf("run %d: got %v, want %v", i, got.statuses, tc.want)
				}
				wantStores, wantHits := tc.stores, int64(0)
				if i == 1 {
					wantStores, wantHits = 0, tc.stores
				}
				if got.stores != wantStores || got.hits != wantHits {
					t.Fatalf("run %d: %+v, want stores %d hits %d", i, got, wantStores, wantHits)
				}
			}
		})
	}
}

func maps(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}

	return out
}

// TestInputsOutsideTheTestLogStillInvalidate covers reads the test log
// alone does not tie to the module: a TestMain reading before the log starts,
// a fixture outside the module, a missing flag file, and a module reached
// through a symbolic link. Each case is LIVED on a loose expectation and
// KILLED on a strict one, so a stale entry would report LIVED after the change.
// Only the LIVED is stored; the KILLED beside it runs every time.
func TestInputsOutsideTheTestLogStillInvalidate(t *testing.T) {
	const strictBody = `
func TestBig(t *testing.T) {
	if !Big(5) {
		t.Fatal("5 is big")
	}
	if strict() && Big(1) {
		t.Fatal("1 is not big")
	}
}
`
	flag := filepath.Join(t.TempDir(), "flag")
	t.Setenv("CACHE_FLAG", flag)
	fixture := filepath.Join(t.TempDir(), "fixture")
	writeModuleFile(t, filepath.Dir(fixture), filepath.Base(fixture), "loose\n")
	t.Setenv("CACHE_FIXTURE", fixture)
	const readWant = `package a

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func strict() bool {
	p, _ := filepath.Abs("want.txt")
	b, _ := os.ReadFile(p)

	return strings.TrimSpace(string(b)) == "strict"
}
`
	testCases := []struct {
		tighten func(t *testing.T, dir string)
		name    string
		test    string
		linked  bool
	}{
		{
			name: "a TestMain reads a file of a subdirectory of its package",
			test: `package a

import (
	"os"
	"strings"
	"testing"
)

var mode string

func strict() bool { return mode == "strict" }

func TestMain(m *testing.M) {
	b, _ := os.ReadFile("fixtures/want")
	mode = strings.TrimSpace(string(b))
	os.Exit(m.Run())
}
` + strictBody,
			tighten: func(t *testing.T, dir string) { writeModuleFile(t, dir, "a/fixtures/want", "strict\n") },
		},
		{
			name: "a TestMain reads a variable",
			test: `package a

import (
	"os"
	"testing"
)

var mode string

func strict() bool { return mode == "strict" }

func TestMain(m *testing.M) {
	mode = os.Getenv("CACHE_MODE")
	os.Exit(m.Run())
}
` + strictBody,
			tighten: func(t *testing.T, _ string) { t.Setenv("CACHE_MODE", "strict") },
		},
		{
			name: "a test reads a fixture outside the module",
			test: `package a

import (
	"os"
	"strings"
	"testing"
)

func strict() bool {
	b, _ := os.ReadFile(os.Getenv("CACHE_FIXTURE"))

	return strings.TrimSpace(string(b)) == "strict"
}
` + strictBody,
			tighten: func(t *testing.T, _ string) {
				writeModuleFile(t, filepath.Dir(fixture), filepath.Base(fixture), "strict\n")
			},
		},
		{
			name: "a test checks that a flag file does not exist",
			test: `package a

import (
	"os"
	"testing"
)

func strict() bool {
	_, err := os.Stat(os.Getenv("CACHE_FLAG"))

	return err == nil
}
` + strictBody,
			tighten: func(t *testing.T, _ string) { writeModuleFile(t, filepath.Dir(flag), filepath.Base(flag), "") },
		},
		{
			name:    "a test reads by absolute path in a module reached through a link",
			test:    readWant + strictBody,
			tighten: func(t *testing.T, dir string) { writeModuleFile(t, dir, "a/want.txt", "strict\n") },
			linked:  true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.linked && runtime.GOOS == "windows" {
				t.Skip("symlinks need privileges on Windows")
			}
			files := maps(cacheModule)
			files["a/a_test.go"] = tc.test
			files["a/want.txt"] = "loose\n"
			files["a/fixtures/want"] = "loose\n"
			dir := writeModule(t, files)
			cacheDir := t.TempDir()
			setup := cacheSetup{}
			if tc.linked {
				setup.root = filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(dir, setup.root); err != nil {
					t.Fatal(err)
				}
			}
			run := func() cacheRun { return runCacheSetup(t, dir, cacheDir, setup) }

			loose := []string{boundaryLived, negationKilled}
			if got := run(); !slices.Equal(got.statuses, loose) || got.stores != 1 {
				t.Fatalf("cold run: %+v, want %v, the LIVED stored", got, loose)
			}
			if got := run(); got.hits != 1 || got.goTests != 1 {
				t.Fatalf("repeat: %+v, want the LIVED from the cache", got)
			}
			tc.tighten(t, dir)
			if got := run(); !slices.Equal(got.statuses, []string{boundaryKilled, negationKilled}) {
				t.Fatalf("after the change: %v", got.statuses)
			}
		})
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
	dir := writeModule(t, cacheModule)
	file := filepath.Join(t.TempDir(), "file")
	writeModuleFile(t, filepath.Dir(file), filepath.Base(file), "")
	testCases := []struct {
		setup     func(t *testing.T, cacheDir string) cacheSetup
		name      string
		wantLog   string
		cached    bool
		wantTests int64
	}{
		{
			name: "no cache dir",
			setup: func(*testing.T, string) cacheSetup {
				return cacheSetup{set: map[string]any{configuration.UnleashCacheDirKey: ""}}
			},
			wantTests: 2,
		},
		{
			name: "a dry run",
			setup: func(*testing.T, string) cacheSetup {
				return cacheSetup{set: map[string]any{configuration.UnleashDryRunKey: true}}
			},
		},
		{
			name: "integration mode",
			setup: func(*testing.T, string) cacheSetup {
				return cacheSetup{set: map[string]any{configuration.UnleashIntegrationMode: true}}
			},
			wantLog:   "not used in integration mode",
			wantTests: 2,
		},
		{
			name: "a cache that cannot be opened",
			setup: func(*testing.T, string) cacheSetup {
				return cacheSetup{set: map[string]any{configuration.UnleashCacheDirKey: filepath.Join(file, "cache")}}
			},
			wantLog:   "verdict cache disabled",
			wantTests: 2,
		},
		{
			name: "tests in several packages",
			setup: func(*testing.T, string) cacheSetup {
				return cacheSetup{opts: []engine.ExecutorDealerOption{engine.WithDependents(dependentsStub{"example.com/cachemod/a": {"example.com/cachemod/b"}})}}
			},
			cached:    true,
			wantTests: 2,
		},
		{
			name:      "a package go list cannot find",
			setup:     func(*testing.T, string) cacheSetup { return cacheSetup{name: "example.com/elsewhere"} },
			wantLog:   "is tested without it",
			cached:    true,
			wantTests: 2,
		},
		{
			name:      "no place for the test log",
			setup:     func(t *testing.T, _ string) cacheSetup { return cacheSetup{dealer: missingWorkDir{t}} },
			wantLog:   "is tested without it",
			cached:    true,
			wantTests: 2,
		},
		{
			name: "a cache that cannot be written",
			setup: func(t *testing.T, cacheDir string) cacheSetup {
				// Every entry's directory is taken by a file.
				for _, c := range "0123456789abcdef" {
					for _, d := range "0123456789abcdef" {
						writeModuleFile(t, cacheDir, string(c)+string(d), "")
					}
				}

				return cacheSetup{}
			},
			wantLog:   "cannot store",
			cached:    true,
			wantTests: 2,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cacheDir := t.TempDir()
			out := &lockedBuffer{}
			log.Init(out, out)
			defer log.Reset()
			setup := tc.setup(t, cacheDir)

			got := runCacheSetup(t, dir, cacheDir, setup)

			if got.cached != tc.cached || got.goTests != tc.wantTests || got.hits != 0 || got.stores != 0 {
				t.Errorf("got %+v, want cached %v and %d test runs, nothing reused or stored", got, tc.cached, tc.wantTests)
			}
			if !strings.Contains(out.String(), tc.wantLog) {
				t.Errorf("log %q does not say %q", out.String(), tc.wantLog)
			}
		})
	}
}

// With the cache on, --confirm-kills still reruns a KILLED mutant, so a kill
// that does not repeat is FLAKY, and only the LIVED verdict is kept.
func TestConfirmKillsRunsWithTheCache(t *testing.T) {
	files := maps(cacheModule)
	files["a/a_test.go"] = `package a

import (
	"os"
	"testing"
)

func TestBig(t *testing.T) {
	mark := os.Getenv("CACHE_MARK")
	if _, err := os.Stat(mark); err != nil {
		_ = os.WriteFile(mark, nil, 0o600)
		t.Fatal("only the first run fails")
	}
	_ = Big(1)
}
`
	dir := writeModule(t, files)
	t.Setenv("CACHE_MARK", filepath.Join(t.TempDir(), "ran"))
	got := runCacheSetup(t, dir, t.TempDir(), cacheSetup{set: map[string]any{
		configuration.UnleashWorkersKey:      1,
		configuration.UnleashConfirmKillsKey: 1,
	}})

	flaky := slices.ContainsFunc(got.statuses, func(s string) bool { return strings.HasSuffix(s, " FLAKY") })
	if !flaky || got.stores != 1 {
		t.Errorf("want one FLAKY and the LIVED one stored, got %+v", got)
	}
}

// A kill that --confirm-kills saw repeat is kept, so the next run reuses it;
// without the flag a KILLED mutant runs again every time.
func TestAConfirmedKillIsReused(t *testing.T) {
	files := maps(cacheModule)
	files["a/a_test.go"] = "package a\n\nimport \"testing\"\n\nfunc TestBig(t *testing.T) {\n\tif Big(1) || !Big(2) {\n\t\tt.Fatal(\"wrong\")\n\t}\n}\n"
	for name, tc := range map[string]struct {
		confirm int
		stores  int64
	}{
		"confirmed":   {confirm: 1, stores: 2},
		"unconfirmed": {confirm: 0, stores: 0},
	} {
		t.Run(name, func(t *testing.T) {
			dir, cacheDir := writeModule(t, files), t.TempDir()
			setup := cacheSetup{set: map[string]any{configuration.UnleashConfirmKillsKey: tc.confirm}}
			first := runCacheSetup(t, dir, cacheDir, setup)
			if !slices.Equal(first.statuses, []string{boundaryKilled, negationKilled}) || first.stores != tc.stores {
				t.Fatalf("first run: %+v, want both KILLED and %d stored", first, tc.stores)
			}
			if again := runCacheSetup(t, dir, cacheDir, setup); again.hits != tc.stores {
				t.Errorf("second run: %+v, want %d from the cache", again, tc.stores)
			}
		})
	}
}
