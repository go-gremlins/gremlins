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
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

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
