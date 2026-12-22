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

package schemata_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// twoPkgsModule is the twopkgs fixture as the engine sees it.
func twoPkgsModule(t *testing.T) gomodule.GoModule {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("testdata", "twopkgs"))
	if err != nil {
		t.Fatal(err)
	}

	return gomodule.GoModule{Name: "twopkgs", Root: root, CallingDir: "."}
}

// fakeBuilds is a build seam that records how often each package was built,
// and how many builds ran at once, and answers each call through answer.
type fakeBuilds struct {
	mu         sync.Mutex
	calls      map[string]int
	running    int
	maxRunning map[int]int // by call number: the most builds running at once
	answer     func(ctx context.Context, pkg string, call int) error
	realOnNil  bool
}

func (f *fakeBuilds) build(ctx context.Context, dir, goTmp, overlay, bin, tags, pkg string, procs int) error {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
		f.maxRunning = map[int]int{}
	}
	f.calls[pkg]++
	call := f.calls[pkg]
	f.running++
	f.maxRunning[call] = max(f.maxRunning[call], f.running)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
	}()
	if err := f.answer(ctx, pkg, call); err != nil || !f.realOnNil {
		return err
	}

	return schemata.BuildTest(ctx, dir, goTmp, overlay, bin, tags, pkg, procs)
}

func (f *fakeBuilds) callsOf(pkg string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.calls[pkg]
}

// slowFor waits d, as a build that takes d would, or returns the context's
// error the way buildTest does when the context ends first.
func slowFor(ctx context.Context, pkg string, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return fmt.Errorf("schemata: build %s: %w", pkg, ctx.Err())
	}
}

// TestBuildAllRetriesACutOffBuild fails each package's first build the way a
// build cut off at the deadline, or killed by a signal or by the memory
// limit, fails, and requires the package rebuilt once and its binary kept.
func TestBuildAllRetriesACutOffBuild(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	cutOff := map[string]error{
		"deadline": fmt.Errorf("schemata: build x: %w", context.DeadlineExceeded),
		"signal":   errors.New("schemata: build x: exit status 1\ngo build x: /go/pkg/tool/compile: signal: killed"),
		"oom":      errors.New("schemata: build x: exit status 2\nfatal error: runtime: out of memory"),
	}
	for name, first := range cutOff {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const pkg = "twopkgs/ok"
			f := &fakeBuilds{realOnNil: true, answer: func(_ context.Context, _ string, call int) error {
				if call == 1 {
					return first
				}

				return nil
			}}
			b, errs := schemata.BuildAllWith(context.Background(), mod.Root, t.TempDir(), "", nil, []string{pkg}, time.Minute, f.build)
			if errs[pkg] != nil || b.Binaries[pkg] == "" {
				t.Errorf("binary %q, error %v; want the retry to build it", b.Binaries[pkg], errs[pkg])
			}
			if c := f.callsOf(pkg); c != 2 {
				t.Errorf("built %d times, want 2", c)
			}
		})
	}
}

// TestBuildAllDoesNotRetryACompileError fails a build with the compiler's
// report of an error in the source, which a second build cannot change, and
// requires it built once and reported as not compiling.
func TestBuildAllDoesNotRetryACompileError(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	const pkg = "twopkgs/ok"
	f := &fakeBuilds{answer: func(context.Context, string, int) error {
		return errors.New("schemata: build twopkgs/ok: exit status 1\n# twopkgs/ok\n./ok.go:4:40: undefined: x")
	}}
	_, errs := schemata.BuildAllWith(context.Background(), mod.Root, t.TempDir(), "", nil, []string{pkg}, time.Minute, f.build)
	if c := f.callsOf(pkg); c != 1 {
		t.Errorf("built %d times, want once", c)
	}
	first, _, _ := strings.Cut(fmt.Sprint(errs[pkg]), "\n")
	if !strings.Contains(first, "does not compile") {
		t.Errorf("first line %q, want it to say the package does not compile", first)
	}
	if !strings.Contains(fmt.Sprint(errs[pkg]), "undefined: x") {
		t.Errorf("error %v lost the compiler's output", errs[pkg])
	}
}

// TestBuildAllNetsAKilledBuildThatFailsAgain kills a package's build both
// times and requires the error's first line to say it was killed.
func TestBuildAllNetsAKilledBuildThatFailsAgain(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	const pkg = "twopkgs/ok"
	f := &fakeBuilds{answer: func(context.Context, string, int) error {
		return errors.New("schemata: build twopkgs/ok: exit status 1\ncompile: signal: killed")
	}}
	_, errs := schemata.BuildAllWith(context.Background(), mod.Root, t.TempDir(), "", nil, []string{pkg}, time.Minute, f.build)
	if c := f.callsOf(pkg); c != 2 {
		t.Errorf("built %d times, want 2", c)
	}
	first, _, _ := strings.Cut(fmt.Sprint(errs[pkg]), "\n")
	if !strings.Contains(first, "killed") || !strings.Contains(first, "retry") {
		t.Errorf("first line %q, want it to say the build was killed after a retry", first)
	}
}

// TestBuildAllRetriesAtHalfParallelism cuts off the first build of more
// packages than GOMAXPROCS, and requires the retries to run at most half
// as many at once as the first builds may.
func TestBuildAllRetriesAtHalfParallelism(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	var pkgs []string
	for i := range 2 * runtime.GOMAXPROCS(0) {
		pkgs = append(pkgs, fmt.Sprintf("twopkgs/p%d", i))
	}
	f := &fakeBuilds{answer: func(ctx context.Context, pkg string, call int) error {
		_ = slowFor(ctx, pkg, 20*time.Millisecond)
		if call == 1 {
			return context.DeadlineExceeded
		}

		return errors.New("exit status 1\nno such package")
	}}
	schemata.BuildAllWith(context.Background(), mod.Root, t.TempDir(), "", nil, pkgs, time.Minute, f.build)
	if got, want := f.maxRunning[2], max(1, runtime.GOMAXPROCS(0)/2); got > want {
		t.Errorf("%d retries ran at once, want at most %d", got, want)
	}
	for _, p := range pkgs {
		if c := f.callsOf(p); c != 2 {
			t.Errorf("%s built %d times, want 2", p, c)
		}
	}
}

// TestBuildAllBuildsAsManyAtOnceAsGOMAXPROCS lowers GOMAXPROCS and requires
// the builds to follow it rather than the machine's CPU count: each build is
// a go command running compilers of its own, and a run told to use fewer
// CPUs -- by GOMAXPROCS, or by a container's CPU limit, which sets it -- is
// usually one with less memory too. Not parallel: GOMAXPROCS is global.
//
//nolint:paralleltest // it changes GOMAXPROCS for the whole binary
func TestBuildAllBuildsAsManyAtOnceAsGOMAXPROCS(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	mod := twoPkgsModule(t)
	var pkgs []string
	for i := range 8 {
		pkgs = append(pkgs, fmt.Sprintf("twopkgs/p%d", i))
	}
	f := &fakeBuilds{answer: func(ctx context.Context, pkg string, _ int) error {
		_ = slowFor(ctx, pkg, 20*time.Millisecond)

		return errors.New("exit status 1\nno such package")
	}}
	schemata.BuildAllWith(context.Background(), mod.Root, t.TempDir(), "", nil, pkgs, time.Minute, f.build)
	if got := f.maxRunning[1]; got != 2 {
		t.Errorf("%d builds ran at once, want 2 (GOMAXPROCS)", got)
	}
}

// TestBuildAllDoesNotRetryWhenTheRunEnds cancels the run while the first
// builds run, and requires no retry: nothing it built could be used.
func TestBuildAllDoesNotRetryWhenTheRunEnds(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	const pkg = "twopkgs/ok"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeBuilds{answer: func(context.Context, string, int) error {
		cancel()

		return fmt.Errorf("schemata: build %s: %w", pkg, context.Canceled)
	}}
	_, errs := schemata.BuildAllWith(ctx, mod.Root, t.TempDir(), "", nil, []string{pkg}, time.Minute, f.build)
	if c := f.callsOf(pkg); c != 1 {
		t.Errorf("built %d times, want once", c)
	}
	if !errors.Is(errs[pkg], context.Canceled) {
		t.Errorf("error %v, want the run's cancellation", errs[pkg])
	}
}

// TestBuildAllKeepsTheRunsErrorWhenItEndsDuringTheRetry cancels the run
// while a retry runs, and requires the run's error, not a timed-out build.
func TestBuildAllKeepsTheRunsErrorWhenItEndsDuringTheRetry(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	const pkg = "twopkgs/ok"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeBuilds{answer: func(_ context.Context, _ string, call int) error {
		if call == 1 {
			return context.DeadlineExceeded
		}
		cancel()

		return fmt.Errorf("schemata: build %s: %w", pkg, context.Canceled)
	}}
	_, errs := schemata.BuildAllWith(ctx, mod.Root, t.TempDir(), "", nil, []string{pkg}, time.Minute, f.build)
	if c := f.callsOf(pkg); c != 2 {
		t.Errorf("built %d times, want 2", c)
	}
	if !errors.Is(errs[pkg], context.Canceled) || strings.Contains(fmt.Sprint(errs[pkg]), "timed out") {
		t.Errorf("error %v, want the run's cancellation as it is", errs[pkg])
	}
}

// TestBuildTimeout derives the bound on the whole schema build: the
// configured value when there is one, otherwise the per-mutant compile
// allowance for each package built, but never under ten minutes.
func TestBuildTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		configured, allowance time.Duration
		pkgs                  int
		want                  time.Duration
	}{
		{0, 2 * time.Minute, 1, 10 * time.Minute},
		{0, 2 * time.Minute, 5, 10 * time.Minute},
		{0, 2 * time.Minute, 6, 12 * time.Minute},
		{0, 2 * time.Minute, 40, 80 * time.Minute},
		{0, time.Millisecond, 3, 10 * time.Minute},
		{3 * time.Minute, 2 * time.Minute, 40, 3 * time.Minute},
		{time.Millisecond, 2 * time.Minute, 1, time.Millisecond},
	} {
		if got := schemata.BuildTimeout(tc.configured, tc.allowance, tc.pkgs); got != tc.want {
			t.Errorf("BuildTimeout(%s, %s, %d) = %s, want %s", tc.configured, tc.allowance, tc.pkgs, got, tc.want)
		}
	}
}

// TestBuildAllTakesARelativeModuleRoot passes the module root relative to the
// working directory, as BuildAll's doc allows, and requires the rewritten
// files, keyed by absolute path, written and laid over the module.
func TestBuildAllTakesARelativeModuleRoot(t *testing.T) {
	mod := twoPkgsModule(t)
	t.Chdir(filepath.Dir(mod.Root))
	const pkg = "twopkgs/ok"
	file := filepath.Join(mod.Root, "ok", "ok.go")
	rewritten := map[string]map[string][]byte{pkg: {file: []byte("package ok\n")}}
	f := &fakeBuilds{answer: func(context.Context, string, int) error { return nil }}

	b, errs := schemata.BuildAllWith(context.Background(), filepath.Base(mod.Root), t.TempDir(), "", rewritten, []string{pkg}, time.Minute, f.build)

	if len(errs) != 0 || len(b.Rewritten) != 1 || b.Rewritten[0] != filepath.Join("ok", "ok.go") {
		t.Errorf("Rewritten = %v, errors %v; want [ok/ok.go] and none", b.Rewritten, errs)
	}
}

// TestBuildAllLaysNoHalfWrittenPackageOver fails the write of a package's
// second rewritten file, and requires none of its files in the overlay: half
// a rewrite would fail the build of every package importing it.
func TestBuildAllLaysNoHalfWrittenPackageOver(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	rewritten := map[string]map[string][]byte{"twopkgs/bad": {
		filepath.Join(mod.Root, "bad", "bad.go"):       []byte("package bad\n"),
		filepath.Join(filepath.Dir(mod.Root), "zz.go"): []byte("package bad\n"), // outside the module
	}}
	f := &fakeBuilds{answer: func(context.Context, string, int) error { return nil }}

	b, errs := schemata.BuildAllWith(context.Background(), mod.Root, t.TempDir(), "", rewritten, []string{"twopkgs/ok"}, time.Minute, f.build)

	if errs["twopkgs/bad"] == nil || len(b.Rewritten) != 0 {
		t.Errorf("Rewritten = %v, error %v; want nothing rewritten and the write's error", b.Rewritten, errs["twopkgs/bad"])
	}
}
