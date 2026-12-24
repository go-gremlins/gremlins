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
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestExecutorAppliesTheMutantThroughAnOverlay(t *testing.T) {
	t.Run("passes the mutant's overlay to go test, in the module", func(t *testing.T) {
		viperSet(map[string]any{configuration.UnleashDryRunKey: false})
		defer viperReset()
		overlayDir := t.TempDir()
		wdDealer := &dealerStub{fnGet: func(string) (string, error) { return overlayDir, nil }}
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "pkg"), 0o750); err != nil {
			t.Fatal(err)
		}
		mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "pkg"}
		holder := &commandHolder{}
		mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
			engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)))
		overlay := filepath.Join(overlayDir, "overlay.json")
		mut := &mutantStub{
			status:  mutator.Runnable,
			mutType: mutator.ConditionalsBoundary,
			pkg:     "example.com/pkg",
			overlay: overlay,
		}
		outCh := make(chan mutator.Mutator, 1)
		wg := sync.WaitGroup{}
		wg.Add(1)
		mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
		wg.Wait()
		gotDir := holder.cmd.Dir

		if !mut.applyCalled {
			t.Errorf("expected apply to be called")
		}
		wantDir := filepath.Join(root, "pkg")
		if gotDir != wantDir || mut.Workdir() != wantDir {
			t.Errorf("want go test and the mutant in the module's %s, got %s and %s", wantDir, gotDir, mut.Workdir())
		}
		if !strings.Contains(strings.Join(holder.args, " "), "-overlay "+overlay+" ") {
			t.Errorf("want -overlay %s, got %v", overlay, holder.args)
		}
		// os/exec passes the last of duplicate keys. An inherited PWD naming
		// another directory makes the go command resolve symlinks in its
		// working directory (macOS's /var), and the overlay keys stop matching.
		pwd := ""
		for _, v := range holder.cmd.Env {
			if strings.HasPrefix(v, "PWD=") {
				pwd = v
			}
		}
		if pwd != "PWD="+wantDir {
			t.Errorf("want PWD=%s, got %q", wantDir, pwd)
		}
		if got := (<-outCh).Status(); got != mutator.Lived {
			t.Errorf("got %s, want %s", got, mutator.Lived)
		}
	})

	t.Run("a mutant that cannot be applied is ERRORED, and reported", func(t *testing.T) {
		viperSet(map[string]any{configuration.UnleashDryRunKey: false})
		defer viperReset()
		wdDealer := newWdDealerStub(t)
		mod := gomodule.GoModule{Name: "example.com", Root: t.TempDir(), CallingDir: "."}
		holder := &commandHolder{}
		mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
			engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)))
		mut := &mutantStub{
			status:        mutator.Runnable,
			mutType:       mutator.ConditionalsBoundary,
			pkg:           "example.com",
			hasApplyError: true,
		}
		outCh := make(chan mutator.Mutator, 1)
		wg := sync.WaitGroup{}
		wg.Add(1)
		mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
		wg.Wait()

		select {
		case got := <-outCh:
			if got.Status() != mutator.Errored || got.Outcome().Reason != mutator.ReasonApplyFailed {
				t.Errorf("got %s for %q, want %s for %s", got.Status(), got.Outcome().Reason, mutator.Errored, mutator.ReasonApplyFailed)
			}
		default:
			t.Fatal("the mutant was dropped from the results")
		}
		if holder.cmd != nil {
			t.Errorf("go test ran on a mutant that was not applied: %v", holder.args)
		}
	})
}

func TestExecutorPanicsWithoutAWorkerDirectory(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: false})
	defer viperReset()
	logged := &bytes.Buffer{}
	log.Init(logged, logged)
	defer log.Reset()
	wdDealer := &dealerStub{fnGet: func(string) (string, error) { return "", errors.New("no space left") }}
	mod := gomodule.GoModule{Name: "example.com", Root: t.TempDir(), CallingDir: "."}
	mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout, engine.WithExecContext(fakeExecCommandSuccess))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}
	wg := sync.WaitGroup{}
	wg.Add(1)

	defer func() {
		if r := recover(); r == nil || !strings.Contains(fmt.Sprint(r), "no space left") {
			t.Errorf("want a panic naming the error, got %v", r)
		}
		if !strings.Contains(logged.String(), "failed to get working directory for worker test-1") {
			t.Errorf("the log does not name the worker: %q", logged.String())
		}
	}()
	mjd.NewExecutor(mut, make(chan mutator.Mutator, 1), &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
}

type execContext = func(ctx context.Context, name string, args ...string) *exec.Cmd

func TestMutatorTestExecution(t *testing.T) {
	testCases := []struct {
		testResult    execContext
		name          string
		mutantStatus  mutator.Status
		wantMutStatus mutator.Status
		wantReason    mutator.Reason
		wantKilledBy  []string
		// wantLog is what the log must say of a run with no verdict; a run
		// with one must not log "reached no verdict" at all.
		wantLog string
	}{
		{
			name:          "it skips NOT_COVERED",
			testResult:    fakeExecCommandSuccess,
			mutantStatus:  mutator.NotCovered,
			wantMutStatus: mutator.NotCovered,
		},
		{
			name:          "if tests pass then mutation is LIVED",
			testResult:    fakeExecCommandSuccess,
			mutantStatus:  mutator.Runnable,
			wantMutStatus: mutator.Lived,
		},
		{
			name:          "if tests fails then mutation is KILLED",
			testResult:    fakeExecCommandTestsFailure,
			mutantStatus:  mutator.Runnable,
			wantMutStatus: mutator.Killed,
			wantKilledBy:  []string{"example.com.TestX"},
		},
		{
			name:          "if build fails then mutation is BUILD FAILED",
			testResult:    fakeExecCommandBuildFailure,
			mutantStatus:  mutator.Runnable,
			wantMutStatus: mutator.NotViable,
			wantReason:    mutator.ReasonBuildFailed,
		},
		{
			// go test exits 1 for a package that does not compile (#321).
			name:          "if go test reports [build failed] then mutation is NOT VIABLE",
			testResult:    fakeExecCommandGoBuildFailure,
			mutantStatus:  mutator.Runnable,
			wantMutStatus: mutator.NotViable,
			wantReason:    mutator.ReasonBuildFailed,
		},
		{
			// go exits 1 here as it does for a failing test, but no test ran.
			name:          "if go fails before any test runs then mutation is ERRORED",
			testResult:    fakeExecCommandGoFailure,
			mutantStatus:  mutator.Runnable,
			wantMutStatus: mutator.Errored,
			wantReason:    mutator.ReasonNoFailingTest,
			wantLog:       "reached no verdict: go test exited 1, but no test binary ran and failed; its output began: go: creating work dir",
		},
		{
			// The build failed because the compiler was killed, say for memory,
			// not because the mutant does not compile.
			name:          "if a build tool was signalled then mutation is ERRORED",
			testResult:    fakeExecCommandSignalledBuildTool,
			mutantStatus:  mutator.Runnable,
			wantMutStatus: mutator.Errored,
			wantReason:    mutator.ReasonSignal,
			wantLog:       "reached no verdict: a build tool was terminated by a signal; its output began: example.com: /go/pkg/tool/compile: signal: killed",
		},
		{
			// go exits 1 here as it does for a failing test, but the binary was killed.
			name:          "if the test binary was signalled then mutation is ERRORED",
			testResult:    fakeExecCommandSignalledTestBinary,
			mutantStatus:  mutator.Runnable,
			wantMutStatus: mutator.Errored,
			wantReason:    mutator.ReasonSignal,
			wantLog:       "reached no verdict: the test binary was terminated by a signal",
		},
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashDryRunKey: false})
			defer viperReset()
			logged := &bytes.Buffer{}
			log.Init(logged, logged)
			defer log.Reset()
			wdDealer := newWdDealerStub(t)
			holder := &commandHolder{}
			mod := gomodule.GoModule{
				Name:       "example.com",
				Root:       ".",
				CallingDir: ".",
			}
			mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
				engine.WithExecContext(fakeExecCommandWithHolder(holder, tc.testResult)),
			)
			mut := &mutantStub{
				status:  tc.mutantStatus,
				mutType: mutator.ConditionalsBoundary,
				pkg:     "example.com",
			}
			outCh := make(chan mutator.Mutator)
			wg := sync.WaitGroup{}
			wg.Add(1)
			executor := mjd.NewExecutor(mut, outCh, &wg)
			w := &workerpool.Worker{
				Name: "test",
				ID:   1,
			}

			var got mutator.Mutator
			mutex := sync.RWMutex{}
			go func() {
				mutex.Lock()
				defer mutex.Unlock()
				got = <-outCh
				close(outCh)
			}()
			executor.Start(w)
			wg.Wait()

			mutex.RLock()
			defer mutex.RUnlock()

			if got.Status() != tc.wantMutStatus {
				t.Errorf("expected mutation to be %v, but got: %v", tc.wantMutStatus, got.Status())
			}
			if r := got.Outcome().Reason; r != tc.wantReason {
				t.Errorf("want reason %q, got %q", tc.wantReason, r)
			}
			if run := tc.mutantStatus == mutator.Runnable; run != (got.Outcome().Timeout == expectedTimeout*engine.DefaultTimeoutCoefficient) {
				t.Errorf("want the timeout recorded only for a run, got %s", got.Outcome().Timeout)
			}
			if diff := cmp.Diff(tc.wantKilledBy, got.KilledBy()); diff != "" {
				t.Errorf("KilledBy() mismatch (-want +got):\n%s", diff)
			}
			switch {
			case tc.wantLog != "" && !strings.Contains(logged.String(), tc.wantLog):
				t.Errorf("the log does not say %q:\n%s", tc.wantLog, logged.String())
			case tc.wantLog == "" && strings.Contains(logged.String(), "reached no verdict"):
				t.Errorf("a run with a verdict logged no verdict:\n%s", logged.String())
			}
			if tc.mutantStatus != mutator.NotCovered {
				goTmpDirEnv := fmt.Sprintf("GOTMPDIR=%s", wdDealer.WorkDir())
				// os/exec passes the last of duplicate keys; an earlier
				// GOTMPDIR is the inherited one.
				actualGoTmpDir := ""
				for _, v := range holder.cmd.Env {
					if strings.HasPrefix(v, "GOTMPDIR=") {
						actualGoTmpDir = v
					}
				}
				if goTmpDirEnv != actualGoTmpDir {
					t.Errorf("expected GOTMPDIR to be %s, got %s", goTmpDirEnv, actualGoTmpDir)
				}
			}
		})
	}
}

const expectedTimeout = 10 * time.Second

type commandHolder struct {
	cmd     *exec.Cmd
	command string
	args    []string
	timeout time.Duration
	m       sync.Mutex
}

func TestMutatorRun(t *testing.T) {
	testCases := []struct {
		name               string
		pkg                string
		callDir            string
		tags               string
		wantPath           string
		timeoutCoefficient int
		timeoutMin         time.Duration
		wantBound          time.Duration
		timeoutMax         time.Duration
		intMode            bool
	}{
		{
			name:     "normal mode",
			intMode:  false,
			pkg:      "example.com/my/package",
			callDir:  "test/dir",
			tags:     "tag1,t1g2",
			wantPath: "example.com/my/package",
		},
		{
			name:     "integration mode",
			intMode:  true,
			pkg:      "example.com/my/package",
			callDir:  "test/dir",
			tags:     "tag1,t1g2",
			wantPath: "./...",
		},
		{
			name:               "it can override timeout coefficient",
			timeoutCoefficient: 4,
			pkg:                "example.com/my/package",
			callDir:            "test/dir",
			tags:               "tag1,t1g2",
			wantPath:           "example.com/my/package",
		},
		{
			// The floor is under the product, not under the baseline: a
			// suite fast enough that coefficient x elapsed is shorter
			// than any mutant can finish in would otherwise report
			// timeouts for mutants that terminate.
			name:               "a timeout-min raises a bound the coefficient made too tight",
			timeoutCoefficient: 1,
			timeoutMin:         90 * time.Second,
			wantBound:          90 * time.Second,
			pkg:                "example.com/my/package",
			callDir:            "test/dir",
			tags:               "tag1,t1g2",
			wantPath:           "example.com/my/package",
		},
		{
			// And it is a floor, not an override: a coefficient that
			// already produces a longer bound keeps it.
			name:               "a timeout-min below the coefficient's bound changes nothing",
			timeoutCoefficient: 4,
			timeoutMin:         time.Nanosecond,
			pkg:                "example.com/my/package",
			callDir:            "test/dir",
			tags:               "tag1,t1g2",
			wantPath:           "example.com/my/package",
		},
		{
			// A slow suite must not give a runaway mutant all the time
			// the coefficient allows.
			name:               "a timeout-max lowers a bound the coefficient made too loose",
			timeoutCoefficient: 4,
			timeoutMax:         30 * time.Second,
			wantBound:          30 * time.Second,
			pkg:                "example.com/my/package",
			callDir:            "test/dir",
			tags:               "tag1,t1g2",
			wantPath:           "example.com/my/package",
		},
		{
			name:               "a timeout-max above the coefficient's bound changes nothing",
			timeoutCoefficient: 4,
			timeoutMax:         time.Hour,
			pkg:                "example.com/my/package",
			callDir:            "test/dir",
			tags:               "tag1,t1g2",
			wantPath:           "example.com/my/package",
		},
		{
			name:               "a timeout-max equal to the floor keeps the floor",
			timeoutCoefficient: 1,
			timeoutMin:         90 * time.Second,
			timeoutMax:         90 * time.Second,
			wantBound:          90 * time.Second,
			pkg:                "example.com/my/package",
			callDir:            "test/dir",
			tags:               "tag1,t1g2",
			wantPath:           "example.com/my/package",
		},
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			settings := map[string]any{
				configuration.UnleashIntegrationMode: tc.intMode,
				configuration.UnleashTagsKey:         tc.tags,
			}
			if tc.timeoutCoefficient != 0 {
				settings[configuration.UnleashTimeoutCoefficientKey] = tc.timeoutCoefficient
			}
			if tc.timeoutMin != 0 {
				settings[configuration.UnleashTimeoutMinKey] = tc.timeoutMin
			}
			if tc.timeoutMax != 0 {
				settings[configuration.UnleashTimeoutMaxKey] = tc.timeoutMax
			}
			viperSet(settings)
			defer viperReset()

			mod := gomodule.GoModule{
				Name:       "example.com",
				Root:       ".",
				CallingDir: tc.callDir,
			}
			wdDealer := newWdDealerStub(t)
			holder := &commandHolder{}
			mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
				engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)))
			mut := &mutantStub{
				status:  mutator.Runnable,
				mutType: mutator.ConditionalsBoundary,
				pkg:     tc.pkg,
			}
			outCh := make(chan mutator.Mutator)
			wg := sync.WaitGroup{}
			wg.Add(1)
			executor := mjd.NewExecutor(mut, outCh, &wg)
			w := &workerpool.Worker{
				Name: "test",
				ID:   1,
			}
			go func() {
				<-outCh
				close(outCh)
			}()
			executor.Start(w)
			wg.Wait()

			wantTimeout := expectedTimeout * engine.DefaultTimeoutCoefficient
			if tc.timeoutCoefficient != 0 {
				wantTimeout = expectedTimeout * time.Duration(tc.timeoutCoefficient)
			}
			if tc.wantBound != 0 {
				wantTimeout = tc.wantBound
			}
			want := fmt.Sprintf("go test -count=1 -vet=off -tags %s -timeout %s -failfast %s", tc.tags, wantTimeout, tc.wantPath)
			got := fmt.Sprintf("go %v", strings.Join(holder.args, " "))

			if !cmp.Equal(got, want) {
				t.Errorf("\n+ %s\n- %s\n", got, want)
			}

			timeoutDifference := absTimeDiff(holder.timeout, wantTimeout+engine.DefaultCompileAllowance)
			diffThreshold := 5 * time.Second
			if timeoutDifference > diffThreshold {
				t.Errorf("expected timeout to be within %s from the set timeout, got %s", diffThreshold, timeoutDifference)
			}
		})
	}
}

// dependentsStub stands in for the import graph.
type dependentsStub map[string][]string

func (d dependentsStub) Dependents(pkg string) []string { return d[pkg] }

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

func TestMutantTimeoutFromItsPackages(t *testing.T) {
	const slow, fast, untimed = "example.com/slow", "example.com/fast", "example.com/untimed"
	// The coverage run gives a package with no tests, such as a main package,
	// a time of zero.
	const notests = "example.com/cmd"
	pkgElapsed := map[string]time.Duration{
		slow:    10 * time.Second,
		fast:    2 * time.Second,
		notests: 0,
	}
	const moduleElapsed = 200 * time.Second
	moduleTimeout := moduleElapsed * 12
	testCases := []struct {
		name          string
		pkg           string
		deps          dependentsStub
		opts          []engine.ExecutorDealerOption
		timeoutMax    time.Duration
		moduleElapsed time.Duration
		intMode       bool
		wantTimeout   time.Duration
		// wantRuns is how many timeouts the deadline holds.
		wantRuns    int
		wantUntimed []string
	}{
		{
			name:        "the package's own test time times the coefficient",
			pkg:         slow,
			wantTimeout: 10 * time.Second * 12,
			wantRuns:    1,
		},
		{
			name:        "a fast package gets the floor",
			pkg:         fast,
			wantTimeout: engine.MinPackageTimeout,
			wantRuns:    1,
		},
		{
			name:          "the floor never exceeds the whole run's timeout",
			pkg:           fast,
			moduleElapsed: 3 * time.Second,
			wantTimeout:   3 * time.Second * 12,
			wantRuns:      1,
		},
		{
			name:        "a --timeout-max below the floor still wins",
			pkg:         fast,
			timeoutMax:  30 * time.Second,
			wantTimeout: 30 * time.Second,
			wantRuns:    1,
		},
		{
			name:        "a package the coverage run did not time keeps the whole run's timeout",
			pkg:         untimed,
			wantTimeout: moduleTimeout,
			wantRuns:    1,
		},
		{
			name:        "integration mode runs every package, so it keeps the whole run's timeout",
			pkg:         fast,
			deps:        dependentsStub{fast: {slow}},
			intMode:     true,
			wantTimeout: moduleTimeout,
			wantRuns:    1,
		},
		{
			name:        "tests in several packages get the longest of their timeouts, once per package",
			pkg:         slow,
			deps:        dependentsStub{slow: {fast}},
			wantTimeout: 10 * time.Second * 12,
			wantRuns:    2,
		},
		{
			name:        "a dependent's longer timeout wins over the mutant's package's",
			pkg:         fast,
			deps:        dependentsStub{fast: {slow}},
			wantTimeout: 10 * time.Second * 12,
			wantRuns:    2,
		},
		{
			name:        "a dependent with no tests runs no test binary, so it changes nothing",
			pkg:         fast,
			deps:        dependentsStub{fast: {notests, slow}},
			wantTimeout: 10 * time.Second * 12,
			wantRuns:    2,
		},
		{
			name:        "a run of packages with no tests keeps the whole run's timeout",
			pkg:         notests,
			wantTimeout: moduleTimeout,
			wantRuns:    1,
		},
		{
			name:        "tests in an untimed package keep the whole run's timeout, once",
			pkg:         fast,
			deps:        dependentsStub{fast: {slow, untimed}},
			wantTimeout: moduleTimeout,
			wantRuns:    1,
			wantUntimed: []string{untimed},
		},
		{
			name:        "a set timeout replaces the package's",
			pkg:         fast,
			deps:        dependentsStub{fast: {slow}},
			opts:        []engine.ExecutorDealerOption{engine.WithTimeout(time.Minute)},
			wantTimeout: time.Minute,
			wantRuns:    1,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashIntegrationMode:       tc.intMode,
				configuration.UnleashTimeoutCoefficientKey: 12,
				configuration.UnleashTimeoutMaxKey:         tc.timeoutMax,
			})
			defer viperReset()

			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			holder := &commandHolder{}
			opts := []engine.ExecutorDealerOption{
				engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)),
				engine.WithPackageElapsed(pkgElapsed),
			}
			if tc.deps != nil {
				opts = append(opts, engine.WithDependents(tc.deps))
			}
			elapsed := tc.moduleElapsed
			if elapsed == 0 {
				elapsed = moduleElapsed
			}
			logged := &bytes.Buffer{}
			log.Init(logged, logged)
			defer log.Reset()
			mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), elapsed, append(opts, tc.opts...)...)
			wantLog := ""
			if len(tc.wantUntimed) > 0 {
				wantLog = "1 package(s) outside the coverage run depend on packages in it, so a mutant that runs the tests of one uses the whole run's timeout: " +
					strings.Join(tc.wantUntimed, ", ") + "\n"
			}
			if got := logged.String(); got != wantLog {
				t.Errorf("logged %q, want %q", got, wantLog)
			}
			mut := &mutantStub{
				status:  mutator.Runnable,
				mutType: mutator.ConditionalsBoundary,
				pkg:     tc.pkg,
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

			i := slices.Index(holder.args, "-timeout")
			if i < 0 || i+1 == len(holder.args) || holder.args[i+1] != tc.wantTimeout.String() {
				t.Errorf("expected -timeout %s, got: go %s", tc.wantTimeout, strings.Join(holder.args, " "))
			}
			if got := mut.Outcome().Timeout; got != tc.wantTimeout {
				t.Errorf("recorded a timeout of %s, want the run's %s", got, tc.wantTimeout)
			}
			wantDeadline := tc.wantTimeout*time.Duration(tc.wantRuns) + engine.DefaultCompileAllowance
			if d := absTimeDiff(holder.timeout, wantDeadline); d > 5*time.Second {
				t.Errorf("expected a deadline %s away, got %s", wantDeadline, holder.timeout)
			}
		})
	}
}

func TestFirstRunTimeoutWhenTimedOutMutantsRunAgain(t *testing.T) {
	const pkg = "example.com/quick"
	testCases := []struct {
		name        string
		first       mutator.Status
		timeoutMin  time.Duration
		shorten     bool
		wantTimeout time.Duration
	}{
		{
			name:        "without a second run, the first keeps the floor",
			first:       mutator.Runnable,
			wantTimeout: engine.MinPackageTimeout,
		},
		{
			name:        "a first run gets the shorter floor",
			first:       mutator.Runnable,
			shorten:     true,
			wantTimeout: engine.FirstRunPackageTimeout,
		},
		{
			name:        "the run after a TIMED OUT keeps the floor",
			first:       mutator.TimedOut,
			shorten:     true,
			wantTimeout: engine.MinPackageTimeout,
		},
		{
			name:        "the run after a RUN TIMED OUT keeps the floor",
			first:       mutator.RunTimedOut,
			shorten:     true,
			wantTimeout: engine.MinPackageTimeout,
		},
		{
			name:        "a --timeout-min below the floor replaces it",
			first:       mutator.TimedOut,
			timeoutMin:  7 * time.Second,
			shorten:     true,
			wantTimeout: 7 * time.Second,
		},
		{
			name:        "a --timeout-min is the floor of a first run too",
			first:       mutator.Runnable,
			timeoutMin:  90 * time.Second,
			shorten:     true,
			wantTimeout: 90 * time.Second,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashTimeoutMinKey: tc.timeoutMin})
			defer viperReset()

			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			holder := &commandHolder{}
			mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), time.Hour,
				engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)),
				engine.WithPackageElapsed(map[string]time.Duration{pkg: time.Second}))
			if tc.shorten {
				mjd.ShortenFirstRuns()
			}
			mut := &mutantStub{status: tc.first, mutType: mutator.ConditionalsBoundary, pkg: pkg}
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

			i := slices.Index(holder.args, "-timeout")
			if i < 0 || i+1 == len(holder.args) || holder.args[i+1] != tc.wantTimeout.String() {
				t.Errorf("expected -timeout %s, got: go %s", tc.wantTimeout, strings.Join(holder.args, " "))
			}
			// The report's timeout_used is the run's own, first or second.
			if got := mut.Outcome().Timeout; got != tc.wantTimeout {
				t.Errorf("outcome timeout = %s, want %s", got, tc.wantTimeout)
			}
		})
	}
}

func TestCPU(t *testing.T) {
	testCases := []struct {
		name        string
		testCPU     int
		wantTestCPU int
		intMode     bool
		cpuPresent  bool
	}{
		{
			name:       "default normal mode doesn't set CPU",
			cpuPresent: false,
		},
		{
			name:       "default integration mode doesn't set CPU",
			intMode:    true,
			cpuPresent: false,
		},
		{
			name:        "normal mode can override CPU",
			testCPU:     1,
			wantTestCPU: 1,
			cpuPresent:  true,
		},
		{
			name:        "integration mode overrides CPU to half",
			intMode:     true,
			testCPU:     2,
			wantTestCPU: 1,
			cpuPresent:  true,
		},
		{
			name:        "integration mode halves a larger CPU override",
			intMode:     true,
			testCPU:     8,
			wantTestCPU: 4,
			cpuPresent:  true,
		},
		{
			name:        "integration mode keeps at least one CPU",
			intMode:     true,
			testCPU:     1,
			wantTestCPU: 1,
			cpuPresent:  true,
		},
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashIntegrationMode: tc.intMode,
				configuration.UnleashTestCPUKey:      tc.testCPU,
			})
			defer viperReset()

			mod := gomodule.GoModule{
				Name:       "example.com",
				Root:       ".",
				CallingDir: ".",
			}
			wdDealer := newWdDealerStub(t)
			holder := &commandHolder{}
			mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
				engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)))
			mut := &mutantStub{
				status:  mutator.Runnable,
				mutType: mutator.ConditionalsBoundary,
				pkg:     "test",
			}
			outCh := make(chan mutator.Mutator)
			wg := sync.WaitGroup{}
			wg.Add(1)
			executor := mjd.NewExecutor(mut, outCh, &wg)
			w := &workerpool.Worker{
				Name: "test",
				ID:   1,
			}
			go func() {
				<-outCh
				close(outCh)
			}()
			executor.Start(w)
			wg.Wait()

			for _, arg := range holder.args {
				if !tc.cpuPresent && strings.Contains(arg, "-cpu") {
					t.Fatalf("didn't expect to have -cpu flag")
				}
				if !tc.cpuPresent {
					return
				}
				got := fmt.Sprintf("go %v", strings.Join(holder.args, " "))
				cpuFlag := fmt.Sprintf("-cpu %d", tc.wantTestCPU)
				if strings.Contains(got, cpuFlag) {
					// PASS
					return
				}
				t.Fatalf("want flag %q, got args %s", cpuFlag, holder.args)
			}

		})
	}
}

func absTimeDiff(a, b time.Duration) time.Duration {
	if a > b {
		return a - b
	}

	return b - a
}

func TestCoverageProcessSuccess(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	os.Exit(0) // skipcq: RVV-A0003
}

// TestProcessTestsFailure prints what go test prints for a failing test and
// exits 1 as go does.
func TestProcessTestsFailure(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stdout, "--- FAIL: TestX (0.00s)\n    x_test.go:9: boom\nFAIL\nFAIL\texample.com\t0.005s\nFAIL\n")
	os.Exit(1) // skipcq: RVV-A0003
}

// TestProcessGoBuildFailure is go test on a package that does not compile:
// exit 1, as for a failing test.
func TestProcessGoBuildFailure(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stderr, "# example.com [example.com.test]\n./x.go:5:35: invalid operation: operator - not defined on \"n\"\n")
	fmt.Fprint(os.Stdout, "FAIL\texample.com [build failed]\nFAIL\n")
	os.Exit(1) // skipcq: RVV-A0003
}

// TestProcessGoFailure is go failing before any test runs: exit 1, no test
// binary.
func TestProcessGoFailure(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stderr, "go: creating work dir: stat /nonexistent: no such file or directory\n")
	os.Exit(1) // skipcq: RVV-A0003
}

func TestProcessSignalledTestBinary(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stdout, "signal: killed\nFAIL\texample.com\t2.991s\nFAIL\n")
	os.Exit(1) // skipcq: RVV-A0003
}

// TestProcessSignalledBuildTool is go test whose compiler was killed before it
// printed anything, as an out-of-memory kill does.
func TestProcessSignalledBuildTool(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stderr, "example.com: /go/pkg/tool/compile: signal: killed\n")
	fmt.Fprint(os.Stdout, "FAIL\texample.com [build failed]\nFAIL\n")
	os.Exit(1) // skipcq: RVV-A0003
}

func TestProcessBuildFailure(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	os.Exit(2) // skipcq: RVV-A0003
}

func TestMutatorRunInTheCorrectFolder(t *testing.T) {
	t.Run("mutation should run in the correct folder", func(t *testing.T) {
		callingDir := "test/dir"
		mod := gomodule.GoModule{
			Name:       "example.com",
			Root:       ".",
			CallingDir: callingDir,
		}
		wdDealer := newWdDealerStub(t)
		holder := &commandHolder{}
		mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
			engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)))
		mut := &mutantStub{
			status:  mutator.Runnable,
			mutType: mutator.ConditionalsBoundary,
			pkg:     "example.com/my/package",
		}
		outCh := make(chan mutator.Mutator)
		wg := sync.WaitGroup{}
		wg.Add(1)
		executor := mjd.NewExecutor(mut, outCh, &wg)
		w := &workerpool.Worker{
			Name: "test",
			ID:   1,
		}
		go func() {
			<-outCh
			close(outCh)
		}()
		executor.Start(w)
		wg.Wait()

		if mut.Workdir() != holder.cmd.Dir {
			t.Errorf("expected working dir to be %s, got %s", holder.cmd.Dir, mut.Workdir())
		}
	})
	t.Run("integration mode: mutation should run in the module root folder", func(t *testing.T) {
		viperSet(map[string]any{
			configuration.UnleashIntegrationMode: true,
		})
		defer viperReset()
		callingDir := "test/dir"
		mod := gomodule.GoModule{
			Name:       "example.com",
			Root:       ".",
			CallingDir: callingDir,
		}
		wantRootDir, err := filepath.Abs(".")
		if err != nil {
			t.Fatal(err)
		}
		wdDealer := newWdDealerStub(t)

		holder := &commandHolder{}
		mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
			engine.WithExecContext(fakeExecCommandSuccessWithHolder(holder)))
		mut := &mutantStub{
			status:  mutator.Runnable,
			mutType: mutator.ConditionalsBoundary,
			pkg:     "example.com/my/package",
		}
		outCh := make(chan mutator.Mutator)
		wg := sync.WaitGroup{}
		wg.Add(1)
		executor := mjd.NewExecutor(mut, outCh, &wg)
		w := &workerpool.Worker{
			Name: "test",
			ID:   1,
		}
		go func() {
			<-outCh
			close(outCh)
		}()
		executor.Start(w)
		wg.Wait()

		if wantRootDir != holder.cmd.Dir {
			t.Errorf("expected working dir to be %q, got %q", wantRootDir, holder.cmd.Dir)
		}
	})
}

func fakeExecCommandSuccess(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestCoverageProcessSuccess", "--", command}
	cs = append(cs, args...)
	// #nosec G204 G702 - We are in tests, we don't care
	cmd := exec.CommandContext(ctx, os.Args[0], cs...)
	// ThreadSanitizer sleeps for a second on the way out of every
	// race-instrumented process, so that a race in a thread still finishing is
	// still reported. A helper process is a stand-in that prints a fixed answer
	// and exits, and a suite starts many of them; there is nothing here for the
	// sleep to catch, and paying it turns a seconds-long package into a
	// minutes-long one under -race.
	cmd.Env = []string{"GO_TEST_PROCESS=1", "GORACE=atexit_sleep_ms=0"}

	return cmd
}

func fakeExecCommandSuccessWithHolder(got *commandHolder) execContext {
	return func(ctx context.Context, command string, args ...string) *exec.Cmd {
		dl, _ := ctx.Deadline()
		got.m.Lock()
		defer got.m.Unlock()

		cs := []string{"-test.run=TestCoverageProcessSuccess", "--", command}
		cs = append(cs, args...)
		cmd := getCmd(ctx, cs)

		got.cmd = cmd
		got.command = command
		got.args = args
		got.timeout = time.Until(dl)

		return cmd
	}
}

func fakeExecCommandWithHolder(got *commandHolder, fakeCmd func(ctx context.Context, command string, args ...string) *exec.Cmd) execContext {
	return func(ctx context.Context, command string, args ...string) *exec.Cmd {
		dl, _ := ctx.Deadline()
		got.m.Lock()
		defer got.m.Unlock()

		cmd := fakeCmd(ctx, command, args...)
		got.cmd = cmd
		got.command = command
		got.args = args
		got.timeout = time.Until(dl)

		return cmd
	}
}

func fakeExecCommandTestsFailure(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessTestsFailure", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func fakeExecCommandBuildFailure(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessBuildFailure", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func fakeExecCommandGoBuildFailure(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessGoBuildFailure", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func fakeExecCommandSignalledTestBinary(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessSignalledTestBinary", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func fakeExecCommandSignalledBuildTool(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessSignalledBuildTool", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func fakeExecCommandGoFailure(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessGoFailure", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func getCmd(ctx context.Context, cs []string) *exec.Cmd {
	// #nosec G204 G702 - We are in tests, we don't care
	cmd := exec.CommandContext(ctx, os.Args[0], cs...)
	// ThreadSanitizer sleeps for a second on the way out of every
	// race-instrumented process, so that a race in a thread still finishing is
	// still reported. A helper process is a stand-in that prints a fixed answer
	// and exits, and a suite starts many of them; there is nothing here for the
	// sleep to catch, and paying it turns a seconds-long package into a
	// minutes-long one under -race.
	cmd.Env = []string{"GO_TEST_PROCESS=1", "GORACE=atexit_sleep_ms=0"}

	return cmd
}

// The backstop deadline covers the build too, so when it ends a run nothing
// says which phase used the time: TIMED OUT, not RUN TIMED OUT.
func TestRunPastItsTimeoutIsTimedOut(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:             false,
		configuration.UnleashTimeoutCoefficientKey: 1,
		configuration.UnleashCompileAllowanceKey:   time.Millisecond,
	})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	// A run that went quickly gives each mutant the one-second floor.
	mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), time.Millisecond,
		engine.WithExecContext(fakeExecCommandSleeps))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	if got := mut.Status(); got != mutator.TimedOut {
		t.Errorf("want %s, got %s", mutator.TimedOut, got)
	}
	// The one-second floor, and a run that went on until it.
	if o := mut.Outcome(); o.Reason != mutator.ReasonTimeout || o.Timeout != time.Second || o.Elapsed < time.Second {
		t.Errorf("want a timeout after the 1s it was allowed, got %+v", o)
	}
}

// go test exits 1 when a test binary's -timeout expires, as for a failing
// test; only the binary's own report tells the two apart.
func TestRunTheTestBinaryTimedOutIsRunTimedOut(t *testing.T) {
	for name, tc := range map[string]struct {
		exec execContext
		want mutator.Status
	}{
		"a run past -timeout":                  {exec: fakeExecCommandRunTimedOut, want: mutator.RunTimedOut},
		"a passing run that prints the marker": {exec: fakeExecCommandPrintsTheMarker, want: mutator.Lived},
		"a failed test beside one that hung":   {exec: fakeExecCommandFailsThenTimesOut, want: mutator.Killed},
	} {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashDryRunKey: false})
			defer viperReset()
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), expectedTimeout, engine.WithExecContext(tc.exec))
			mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}

			outCh := make(chan mutator.Mutator, 1)
			wg := sync.WaitGroup{}
			wg.Add(1)
			mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
			wg.Wait()

			if got := (<-outCh).Status(); got != tc.want {
				t.Errorf("want %s, got %s", tc.want, got)
			}
		})
	}
}

func fakeExecCommandRunTimedOut(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessRunTimedOut", "--", command}

	return getCmd(ctx, append(cs, args...))
}

func TestProcessRunTimedOut(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stderr, "panic: test timed out after 10s\n\trunning tests:\n\t\tTestX (10s)\n")
	fmt.Fprint(os.Stdout, "FAIL\texample.com\t10.012s\n")
	os.Exit(1) // skipcq: RVV-A0003
}

func fakeExecCommandFailsThenTimesOut(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessFailsThenTimesOut", "--", command}

	return getCmd(ctx, append(cs, args...))
}

// What go test -failfast prints when one parallel test fails while another hangs.
func TestProcessFailsThenTimesOut(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stdout, "--- FAIL: TestY (0.00s)\n    y_test.go:5: boom\n")
	fmt.Fprint(os.Stderr, "panic: test timed out after 10s\n\trunning tests:\n\t\tTestX (10s)\n")
	fmt.Fprint(os.Stdout, "FAIL\texample.com\t10.012s\n")
	os.Exit(1) // skipcq: RVV-A0003
}

// The backstop can expire while the test binary is still writing its own
// report that the run overran; that report names the phase, so it wins.
func TestRunTimeoutReportBeatsTheBackstop(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:             false,
		configuration.UnleashTimeoutCoefficientKey: 1,
		configuration.UnleashCompileAllowanceKey:   time.Millisecond,
	})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	// A run that went quickly gives each mutant the one-second floor.
	mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), time.Millisecond,
		engine.WithExecContext(fakeExecCommandReportsTimeoutAndHangs))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	if got := (<-outCh).Status(); got != mutator.RunTimedOut {
		t.Errorf("want %s, got %s", mutator.RunTimedOut, got)
	}
}

func fakeExecCommandReportsTimeoutAndHangs(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessReportsTimeoutAndHangs", "--", command}

	return getCmd(ctx, append(cs, args...))
}

func TestProcessReportsTimeoutAndHangs(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stderr, "panic: test timed out after 1s\n\trunning tests:\n\t\tTestX (1s)\n")
	time.Sleep(time.Minute)
}

func fakeExecCommandPrintsTheMarker(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessPrintsTheMarker", "--", command}

	return getCmd(ctx, append(cs, args...))
}

func TestProcessPrintsTheMarker(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stdout, "panic: test timed out after 10s\nok\texample.com\t0.012s\n")
	os.Exit(0) // skipcq: RVV-A0003
}

// A mutant whose tests were cut short by an interrupted run was never tested:
// it is SKIPPED, not LIVED, so it counts against neither score.
func TestInterruptedRunSkipsTheMutantsInFlight(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: false})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	runCtx, cancel := context.WithCancel(t.Context())
	mjd := engine.NewExecutorDealer(runCtx, mod, newWdDealerStub(t), time.Minute,
		engine.WithExecContext(fakeExecCommandSleeps))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	time.AfterFunc(200*time.Millisecond, cancel)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	got := <-outCh
	if got.Status() != mutator.Skipped || got.Outcome().Reason != "" {
		t.Errorf("want %s with no reason, got %s for %q", mutator.Skipped, got.Status(), got.Outcome().Reason)
	}
}

// A mutant that reaches a worker after the run was interrupted is not tested.
func TestInterruptedRunStartsNoMoreMutants(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: false})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	runCtx, cancel := context.WithCancel(t.Context())
	cancel()
	got := &commandHolder{}
	mjd := engine.NewExecutorDealer(runCtx, mod, newWdDealerStub(t), expectedTimeout,
		engine.WithExecContext(fakeExecCommandSuccessWithHolder(got)))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	if m := <-outCh; m.Status() != mutator.Skipped || m.Outcome().Reason != "" {
		t.Errorf("want %s with no reason, got %s for %q", mutator.Skipped, m.Status(), m.Outcome().Reason)
	}
	if got.command != "" {
		t.Errorf("want no test run, got %q", got.command)
	}
}

func fakeExecCommandSleeps(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessSleeps", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func TestProcessSleeps(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	time.Sleep(time.Minute)
}

// A test command that never starts reached no verdict: reporting it as LIVED
// would send the reader after a missing test for a run that tested nothing.
func TestTestRunThatCannotStartIsErrored(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: false})
	defer viperReset()

	out := &bytes.Buffer{}
	log.Init(out, out)
	defer log.Reset()

	wdDealer := newWdDealerStub(t)
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
		engine.WithExecContext(fakeExecCommandCannotStart))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	if got := <-outCh; got.Status() != mutator.Errored || got.Outcome().Reason != mutator.ReasonStartFailed {
		t.Errorf("want %s for %s, got %s for %q", mutator.Errored, mutator.ReasonStartFailed, got.Status(), got.Outcome().Reason)
	}
	if !strings.Contains(out.String(), "could not start") {
		t.Errorf("want the start failure logged, got %q", out.String())
	}
}

func fakeExecCommandCannotStart(ctx context.Context, _ string, _ ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "gremlins-test-command-that-does-not-exist")
}

// A coverage run of some packages alone is too short to cap the timeouts.
func TestPartialCoverageKeepsTheTimeoutsFloor(t *testing.T) {
	const pkg = "example.com/fast"
	for _, tc := range []struct {
		name    string
		cfg     map[string]any
		elapsed time.Duration
		want    time.Duration
	}{
		{name: "at least the floor", elapsed: time.Second, want: engine.MinPackageTimeout},
		{name: "timeout-min replaces the floor", elapsed: time.Second, cfg: map[string]any{configuration.UnleashTimeoutMinKey: "20s"}, want: 20 * time.Second},
		{name: "never over timeout-max", elapsed: time.Second, cfg: map[string]any{configuration.UnleashTimeoutMaxKey: "15s"}, want: 15 * time.Second},
		{name: "a longer run keeps its own", elapsed: time.Minute, want: 5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viperSet(tc.cfg)
			defer viperReset()
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			d := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), tc.elapsed,
				engine.WithPartialCoverage(), engine.WithPackageElapsed(map[string]time.Duration{pkg: tc.elapsed}))

			if d.Timeout() != tc.want || d.PackageTimeouts()[pkg] != tc.want {
				t.Errorf("want %s for the run and the package, got %s and %s", tc.want, d.Timeout(), d.PackageTimeouts()[pkg])
			}
		})
	}
}

func TestPackageTimeouts(t *testing.T) {
	elapsed := map[string]time.Duration{"example.com/slow": 30 * time.Second, "example.com/fast": time.Millisecond, "example.com/untested": 0}
	for _, tc := range []struct {
		name string
		want map[string]time.Duration
		opts []engine.ExecutorDealerOption
		cfg  map[string]any
	}{
		{
			// The coefficient is 5, and the fast package gets the floor.
			name: "each tested package has its own",
			want: map[string]time.Duration{"example.com/slow": 150 * time.Second, "example.com/fast": engine.MinPackageTimeout},
		},
		{name: "integration mode has none", cfg: map[string]any{configuration.UnleashIntegrationMode: true}, want: nil},
		{name: "a fixed timeout has none", opts: []engine.ExecutorDealerOption{engine.WithTimeout(time.Minute)}, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viperSet(tc.cfg)
			defer viperReset()
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			d := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), 2*time.Minute,
				append(tc.opts, engine.WithPackageElapsed(elapsed))...)

			if got := d.PackageTimeouts(); !maps.Equal(got, tc.want) {
				t.Errorf("want %v, got %v", tc.want, got)
			}
		})
	}
}
