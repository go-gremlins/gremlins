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

package engine_test

import (
	"context"
	"fmt"
	"go/token"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// wantTimeout is the -timeout go is given: the mutant's own bound, which the
// test binary enforces from when it starts.
var wantTimeout = (expectedTimeout * engine.DefaultTimeoutCoefficient).String()

type selectorStub struct {
	tests  []coverage.TestID
	mapped map[string]bool
	// times holds the tests' mapping times; nil knows none.
	times map[coverage.TestID]time.Duration
}

func (s selectorStub) Mapped(pkg string) bool { return s.mapped[pkg] }

func (s selectorStub) RunTime(pkg string, names []string) (time.Duration, bool) {
	if s.times == nil {
		return 0, false
	}
	var total time.Duration
	for _, n := range names {
		total += s.times[coverage.TestID{Pkg: pkg, Name: n}]
	}

	return total, true
}

func (s selectorStub) TestsFor(token.Position) []coverage.TestID { return s.tests }

// commandsHolder records every command the executor issued.
type commandsHolder struct {
	m    sync.Mutex
	args [][]string
}

func (h *commandsHolder) record(args []string) {
	h.m.Lock()
	defer h.m.Unlock()
	h.args = append(h.args, args)
}

func (h *commandsHolder) commands() []string {
	h.m.Lock()
	defer h.m.Unlock()
	cmds := make([]string, 0, len(h.args))
	for _, a := range h.args {
		cmds = append(cmds, "go "+strings.Join(a, " "))
	}

	return cmds
}

func recordingExec(h *commandsHolder) func(ctx context.Context, command string, args ...string) *exec.Cmd {
	return func(ctx context.Context, command string, args ...string) *exec.Cmd {
		h.record(args)

		return fakeExecCommandSuccess(ctx, command, args...)
	}
}

func runWithSelector(t *testing.T, sel engine.TestSelector, intMode bool) (*commandsHolder, mutator.Mutator) {
	t.Helper()

	return runWith(t, sel, intMode, false)
}

func runCrossPackage(t *testing.T, sel engine.TestSelector) (*commandsHolder, mutator.Mutator) {
	t.Helper()

	return runWith(t, sel, false, true)
}

func runWith(t *testing.T, sel engine.TestSelector, intMode, crossPkg bool) (*commandsHolder, mutator.Mutator) {
	t.Helper()

	viperSet(map[string]any{
		configuration.UnleashDryRunKey:       false,
		configuration.UnleashIntegrationMode: intMode,
		configuration.UnleashCrossPackageKey: crossPkg,
	})
	t.Cleanup(viperReset)

	holder := &commandsHolder{}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	opts := []engine.ExecutorDealerOption{engine.WithExecContext(recordingExec(holder))}
	if sel != nil {
		opts = append(opts, engine.WithTestSelection(sel))
	}
	if crossPkg {
		opts = append(opts, engine.WithDependents(dependentsStub{
			"example.com/vm": {"example.com"},
		}))
	}
	mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), expectedTimeout, opts...)
	mut := &mutantStub{
		status:  mutator.Runnable,
		mutType: mutator.ConditionalsBoundary,
		pkg:     "example.com/vm",
	}

	outCh := make(chan mutator.Mutator)
	wg := sync.WaitGroup{}
	wg.Add(1)
	executor := mjd.NewExecutor(mut, outCh, &wg)
	go func() {
		<-outCh
		close(outCh)
	}()
	executor.Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	return holder, mut
}

func TestSelectionRunsOnlyTheTestsThatExecuteTheMutatedLine(t *testing.T) {
	sel := selectorStub{
		mapped: map[string]bool{"example.com/vm": true},
		tests: []coverage.TestID{
			{Pkg: "example.com/vm", Name: "TestSize"},
			{Pkg: "example.com/vm", Name: "TestClamp"},
		},
	}

	holder, _ := runWithSelector(t, sel, false)

	want := []string{"go test -count=1 -vet=off -timeout " + wantTimeout + " -failfast -run ^(TestSize|TestClamp)$ example.com/vm"}
	if diff := cmp.Diff(want, holder.commands()); diff != "" {
		t.Errorf("commands mismatch (-want +got):\n%s", diff)
	}
}

// With --cross-package, a covering test in another package runs too.
func TestSelectionRunsCoveringTestsFromOtherPackages(t *testing.T) {
	sel := selectorStub{
		mapped: map[string]bool{"example.com/vm": true, "example.com": true},
		tests: []coverage.TestID{
			{Pkg: "example.com", Name: "TestRangeDescending"},
			{Pkg: "example.com/vm", Name: "TestSize"},
		},
	}

	holder, mut := runCrossPackage(t, sel)

	// One invocation listing both packages, not one per package: the build is
	// most of what a mutant costs, and `go test` builds them together.
	want := []string{
		"go test -count=1 -vet=off -timeout " + wantTimeout +
			" -failfast -run ^(TestRangeDescending|TestSize)$ example.com example.com/vm",
	}
	if diff := cmp.Diff(want, holder.commands()); diff != "" {
		t.Errorf("commands mismatch (-want +got):\n%s", diff)
	}

	// A surviving mutant has to say what it survived, or the report repeats the
	// mistake package scoping made: a verdict with no account of what produced it.
	wantTests := []string{"example.com.TestRangeDescending", "example.com/vm.TestSize"}
	if diff := cmp.Diff(wantTests, mut.TestsRun()); diff != "" {
		t.Errorf("TestsRun() mismatch (-want +got):\n%s", diff)
	}
}

// A name shared by two packages appears once in the pattern; -run applies to
// every package listed.
func TestSelectionNamesEachTestOnceAcrossPackages(t *testing.T) {
	sel := selectorStub{
		mapped: map[string]bool{"example.com/vm": true, "example.com": true},
		tests: []coverage.TestID{
			{Pkg: "example.com", Name: "TestSize"},
			{Pkg: "example.com/vm", Name: "TestSize"},
		},
	}

	holder, mut := runCrossPackage(t, sel)

	want := []string{
		"go test -count=1 -vet=off -timeout " + wantTimeout + " -failfast -run ^(TestSize)$ example.com example.com/vm",
	}
	if diff := cmp.Diff(want, holder.commands()); diff != "" {
		t.Errorf("commands mismatch (-want +got):\n%s", diff)
	}
	// The report still names both, because both were run against the mutant.
	wantTests := []string{"example.com.TestSize", "example.com/vm.TestSize"}
	if diff := cmp.Diff(wantTests, mut.TestsRun()); diff != "" {
		t.Errorf("TestsRun() mismatch (-want +got):\n%s", diff)
	}
}

// Without --cross-package a mutant is judged by its own package's covering
// tests only.
func TestSelectionKeepsToTheMutatedPackageByDefault(t *testing.T) {
	sel := selectorStub{
		mapped: map[string]bool{"example.com/vm": true, "example.com": true},
		tests: []coverage.TestID{
			{Pkg: "example.com", Name: "TestRangeDescending"},
			{Pkg: "example.com/vm", Name: "TestSize"},
		},
	}

	holder, mut := runWithSelector(t, sel, false)

	want := []string{
		"go test -count=1 -vet=off -timeout " + wantTimeout + " -failfast -run ^(TestSize)$ example.com/vm",
	}
	if diff := cmp.Diff(want, holder.commands()); diff != "" {
		t.Errorf("commands mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"example.com/vm.TestSize"}, mut.TestsRun()); diff != "" {
		t.Errorf("TestsRun() mismatch (-want +got):\n%s", diff)
	}
}

// With no covering test in the mutated package there is nothing to narrow to,
// and reaching into other packages is not this mode's job.
func TestSelectionFallsBackWhenOnlyOtherPackagesCover(t *testing.T) {
	sel := selectorStub{
		mapped: map[string]bool{"example.com/vm": true, "example.com": true},
		tests:  []coverage.TestID{{Pkg: "example.com", Name: "TestRangeDescending"}},
	}

	holder, mut := runWithSelector(t, sel, false)

	want := []string{"go test -count=1 -vet=off -timeout " + wantTimeout + " -failfast example.com/vm"}
	if diff := cmp.Diff(want, holder.commands()); diff != "" {
		t.Errorf("commands mismatch (-want +got):\n%s", diff)
	}
	if got := mut.TestsRun(); len(got) != 0 {
		t.Errorf("want no recorded tests when the whole suite ran, got %v", got)
	}
}

// maxSelectedTests mirrors the executor's cap on a -run pattern.
const maxSelectedTests = 100

func manyTests(n int) []coverage.TestID {
	tests := make([]coverage.TestID, n)
	for i := range tests {
		tests[i] = coverage.TestID{Pkg: "example.com/vm", Name: fmt.Sprintf("Test%d", i)}
	}

	return tests
}

func TestSelectionNamesUpToTheCap(t *testing.T) {
	sel := selectorStub{
		mapped: map[string]bool{"example.com/vm": true},
		tests:  manyTests(maxSelectedTests),
	}

	holder, mut := runWithSelector(t, sel, false)

	if got := len(mut.TestsRun()); got != maxSelectedTests {
		t.Errorf("want %d selected tests, got %d: %v", maxSelectedTests, got, holder.commands())
	}
}

func TestSelectionFallsBackToTheWholeSuite(t *testing.T) {
	wholeSuite := []string{"go test -count=1 -vet=off -timeout " + wantTimeout + " -failfast example.com/vm"}

	testCases := map[string]struct {
		sel     engine.TestSelector
		intMode bool
	}{
		"without a selector at all": {
			sel: nil,
		},
		// What is missing from the map is exactly what selection would skip, so
		// an unmapped package must run everything it has.
		"when the mutated package could not be mapped": {
			sel: selectorStub{
				mapped: map[string]bool{"example.com": true},
				tests:  []coverage.TestID{{Pkg: "example.com", Name: "TestRange"}},
			},
		},
		// A covered mutant with no covering test means the map is incomplete,
		// not that no test exercises the line.
		"when the map names no test for a covered mutant": {
			sel: selectorStub{mapped: map[string]bool{"example.com/vm": true}},
		},
		// A -run pattern with hundreds of names can exceed Windows' command-line
		// limit, and by then selection saves little.
		"when more tests cover the line than a -run pattern should name": {
			sel: selectorStub{
				mapped: map[string]bool{"example.com/vm": true},
				tests:  manyTests(maxSelectedTests + 1),
			},
		},
		"in integration mode, where the run is the whole module anyway": {
			sel: selectorStub{
				mapped: map[string]bool{"example.com/vm": true},
				tests:  []coverage.TestID{{Pkg: "example.com/vm", Name: "TestSize"}},
			},
			intMode: true,
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			holder, mut := runWithSelector(t, tc.sel, tc.intMode)

			want := wholeSuite
			if tc.intMode {
				want = []string{"go test -count=1 -vet=off -timeout " + wantTimeout + " -failfast ./..."}
			}
			if diff := cmp.Diff(want, holder.commands()); diff != "" {
				t.Errorf("commands mismatch (-want +got):\n%s", diff)
			}
			if got := mut.TestsRun(); len(got) != 0 {
				t.Errorf("want no recorded tests when the whole suite ran, got %v", got)
			}
		})
	}
}

func TestTimeoutFromTheSelectedTests(t *testing.T) {
	const vm, cli = "example.com/vm", "example.com/cli"
	fast := coverage.TestID{Pkg: vm, Name: "TestFast"}
	slow := coverage.TestID{Pkg: vm, Name: "TestSlow"}
	cliFast := coverage.TestID{Pkg: cli, Name: "TestFast"}
	times := map[coverage.TestID]time.Duration{fast: 20 * time.Millisecond, slow: 40 * time.Second, cliFast: 15 * time.Second}
	// Each package's suite took 100s, so its timeout is 500s.
	pkgElapsed := map[string]time.Duration{vm: 100 * time.Second, cli: 100 * time.Second}
	testCases := map[string]struct {
		tests       []coverage.TestID
		times       map[coverage.TestID]time.Duration
		deps        dependentsStub
		shorten     bool
		status      mutator.Status
		timeoutMin  time.Duration
		wantTimeout time.Duration
		wantRuns    int
	}{
		"a fast test gets the floor": {
			tests: []coverage.TestID{fast}, times: times, wantTimeout: engine.MinPackageTimeout, wantRuns: 1,
		},
		"a fast test's first run gets the shorter floor": {
			tests: []coverage.TestID{fast}, times: times, shorten: true, wantTimeout: engine.FirstRunPackageTimeout, wantRuns: 1,
		},
		// A --retry-timed-out second run keeps the 60s floor over its tests' time.
		"a timed-out mutant's second run gets the full floor": {
			tests: []coverage.TestID{fast}, times: times, shorten: true, status: mutator.TimedOut, wantTimeout: engine.MinPackageTimeout, wantRuns: 1,
		},
		"a run-timed-out mutant's second run gets its tests' time over the floor": {
			tests: []coverage.TestID{slow}, times: times, shorten: true, status: mutator.RunTimedOut, wantTimeout: 40 * time.Second * 5, wantRuns: 1,
		},
		"a --timeout-min above the floor replaces it": {
			tests: []coverage.TestID{fast}, times: times, timeoutMin: 2 * time.Minute, wantTimeout: 2 * time.Minute, wantRuns: 1,
		},
		"a --timeout-min below the floor replaces it, first run too": {
			tests: []coverage.TestID{fast}, times: times, shorten: true, timeoutMin: 2 * time.Second, wantTimeout: 5 * time.Second, wantRuns: 1,
		},
		// --timeout-min lifts the package's timeout too, so the cap moves with it.
		"a --timeout-min past the package's own timeout applies": {
			tests: []coverage.TestID{fast}, times: times, timeoutMin: 20 * time.Minute, wantTimeout: 20 * time.Minute, wantRuns: 1,
		},
		"the selected tests' times add up": {
			tests: []coverage.TestID{fast, slow}, times: times, wantTimeout: (40*time.Second + 20*time.Millisecond) * 5, wantRuns: 1,
		},
		"a selection the map has no times for keeps the package's timeout": {
			tests: []coverage.TestID{fast}, wantTimeout: 500 * time.Second, wantRuns: 1,
		},
		"whole suites, when no mapped test covers the mutant, keep the package's timeout": {
			times: times, wantTimeout: 500 * time.Second, wantRuns: 1,
		},
		"never more than the package's timeout": {
			tests: []coverage.TestID{slow}, times: map[coverage.TestID]time.Duration{slow: time.Hour}, wantTimeout: 500 * time.Second, wantRuns: 1,
		},
		"each package's binary gets the time of its own selected tests, and the longest wins": {
			tests: []coverage.TestID{fast, cliFast}, times: times, deps: dependentsStub{vm: {cli}},
			wantTimeout: 15 * time.Second * 5, wantRuns: 2,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			settings := map[string]any{configuration.UnleashDryRunKey: false}
			if tc.timeoutMin > 0 {
				settings[configuration.UnleashTimeoutMinKey] = tc.timeoutMin
			}
			viperSet(settings)
			defer viperReset()

			sel := selectorStub{mapped: map[string]bool{vm: true, cli: true}, tests: tc.tests, times: tc.times}
			holder := &commandHolder{}
			opts := []engine.ExecutorDealerOption{
				engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)),
				engine.WithPackageElapsed(pkgElapsed),
				engine.WithTestSelection(sel),
			}
			if tc.deps != nil {
				opts = append(opts, engine.WithDependents(tc.deps))
			}
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), time.Hour, opts...)
			if tc.shorten {
				mjd.ShortenFirstRuns()
			}
			status := tc.status
			if status == 0 {
				status = mutator.Runnable
			}
			mut := &mutantStub{status: status, mutType: mutator.ConditionalsBoundary, pkg: vm}
			outCh := make(chan mutator.Mutator)
			wg := sync.WaitGroup{}
			wg.Add(1)
			executor := mjd.NewExecutor(mut, outCh, &wg)
			go func() {
				<-outCh
				close(outCh)
			}()
			executor.Start(&workerpool.Worker{Name: "test", ID: 1})
			wg.Wait()

			got := "go " + strings.Join(holder.args, " ")
			if !strings.Contains(got, " -timeout "+tc.wantTimeout.String()+" ") {
				t.Errorf("want -timeout %s, got: %s", tc.wantTimeout, got)
			}
			wantDeadline := tc.wantTimeout*time.Duration(tc.wantRuns) + engine.DefaultCompileAllowance
			if d := absTimeDiff(holder.timeout, wantDeadline); d > 5*time.Second {
				t.Errorf("want a deadline %s away, got %s", wantDeadline, holder.timeout)
			}
		})
	}
}

func TestCrossPackage(t *testing.T) {
	testCases := map[string]struct {
		intMode  bool
		wantPkgs string
	}{
		// The mutant's package and every package that imports it, in one
		// invocation, so a test that lives elsewhere can still kill it.
		"runs the mutated package and its dependents": {
			wantPkgs: "example.com/vm example.com example.com/cli",
		},
		"integration mode already runs the whole module": {
			intMode:  true,
			wantPkgs: "./...",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashIntegrationMode: tc.intMode})
			defer viperReset()

			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			holder := &commandHolder{}
			mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), expectedTimeout,
				engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)),
				engine.WithDependents(dependentsStub{"example.com/vm": {"example.com", "example.com/cli"}}))
			mut := &mutantStub{
				status:  mutator.Runnable,
				mutType: mutator.ConditionalsBoundary,
				pkg:     "example.com/vm",
			}
			outCh := make(chan mutator.Mutator)
			wg := sync.WaitGroup{}
			wg.Add(1)
			executor := mjd.NewExecutor(mut, outCh, &wg)
			go func() {
				<-outCh
				close(outCh)
			}()
			executor.Start(&workerpool.Worker{Name: "test", ID: 1})
			wg.Wait()

			wantTimeout := expectedTimeout * engine.DefaultTimeoutCoefficient
			want := fmt.Sprintf("go test -count=1 -vet=off -timeout %s -failfast %s", wantTimeout, tc.wantPkgs)
			got := "go " + strings.Join(holder.args, " ")
			if got != want {
				t.Errorf("\n+ %s\n- %s\n", got, want)
			}
		})
	}
}
