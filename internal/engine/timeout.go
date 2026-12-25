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

package engine

import (
	"maps"
	"slices"
	"time"
)

// DefaultTimeoutCoefficient is the default multiplier for the timeout length
// of each test run.
const DefaultTimeoutCoefficient = 5

// DefaultCompileAllowance is how long a mutant's test command may take over
// the bound on its test run, to build the tests.
const DefaultCompileAllowance = 2 * time.Minute

// MinPackageTimeout is the floor under a timeout derived from one package's
// test time: a mutant in a fast suite can still wait on a fixed delay, such as
// a time.After, before a test fails it. It never raises a timeout above the
// whole run's.
const MinPackageTimeout = 60 * time.Second

// FirstRunPackageTimeout replaces MinPackageTimeout on a mutant's first run
// when a TIMED OUT mutant is run again, which gets MinPackageTimeout.
const FirstRunPackageTimeout = 10 * time.Second

// packageTimeouts turns each package's test time into its mutants' timeout,
// at least floor and at most the whole run's.
func packageTimeouts(elapsed map[string]time.Duration, rule timeoutRule, floor, whole time.Duration) map[string]time.Duration {
	timeouts := make(map[string]time.Duration, len(elapsed))
	for pkg, d := range elapsed {
		// A time of zero is a package with no tests, which runs no test
		// binary, so it needs no timeout.
		if d > 0 {
			d = min(max(rule.timeout(d), floor), whole)
		}
		timeouts[pkg] = d
	}

	return timeouts
}

// ShortenFirstRuns gives a mutant's first run the floor FirstRunPackageTimeout
// in place of MinPackageTimeout, for a run that tests each TIMED OUT mutant
// again with the full timeout.
func (m *MutantExecutorDealer) ShortenFirstRuns() {
	m.shortFirstRuns = true
}

// untimedDependents lists, sorted, the packages that depend on a package of the
// coverage run but were not in it, so have no test time of their own.
func untimedDependents(d DependentFinder, elapsed map[string]time.Duration) []string {
	if d == nil {
		return nil
	}
	untimed := make(map[string]struct{})
	for pkg := range elapsed {
		for _, dep := range d.Dependents(pkg) {
			if _, ok := elapsed[dep]; !ok {
				untimed[dep] = struct{}{}
			}
		}
	}

	return slices.Sorted(maps.Keys(untimed))
}

// timeoutRule turns the time a test run took in the coverage run into the
// timeout of a mutant's.
type timeoutRule struct {
	coefficient int
	floor       time.Duration
	ceiling     time.Duration
}

func (r timeoutRule) timeout(elapsed time.Duration) time.Duration {
	// Use a minimum of 1 second for timeout calculation to prevent
	// unreasonably short timeouts when coverage runs very quickly
	timeout := max(elapsed, time.Second) * time.Duration(r.coefficient)
	// A floor under the product, since mutants often hit fixed waits the
	// baseline never pays. Zero leaves the timeout as it was.
	timeout = max(timeout, r.floor)
	// A ceiling over it all, so a runaway mutant is stopped however slow the
	// suite is. Zero means none.
	if r.ceiling > 0 {
		timeout = min(timeout, r.ceiling)
	}

	return timeout
}

// Timeout returns how long each mutant's tests are allowed.
func (m *MutantExecutorDealer) Timeout() time.Duration {
	return m.testExecutionTime
}

// PackageTimeouts returns how long the tests of each package with a time of its
// own are allowed, keyed by import path: none under --mutant or in integration
// mode, where the whole run's timeout holds for every mutant.
func (m *MutantExecutorDealer) PackageTimeouts() map[string]time.Duration {
	timeouts := maps.Clone(m.pkgTimeouts)
	// A package with no tests runs none, so nothing bounds them.
	maps.DeleteFunc(timeouts, func(_ string, d time.Duration) bool { return d == 0 })

	return timeouts
}

// timeout bounds the test run of sel: the longest timeout of its packages,
// since go test applies one -timeout to each package's test binary, or the
// whole run's when any of them has none. It also says how many of those
// binaries a deadline must leave room for, since -p can queue them: one for
// the whole run's timeout, which already covers every package, and otherwise
// one per package with tests.
func (m *mutantExecutor) timeout(sel testRun) (time.Duration, int) {
	var timeout time.Duration
	binaries := 0
	for _, pkg := range sel.pkgs {
		d, ok := m.pkgTimeouts[pkg]
		if !ok {
			return m.testExecutionTime, 1
		}
		if d > 0 {
			timeout = max(timeout, m.selectedTimeout(pkg, sel.tests, d))
			binaries++
		}
	}
	if binaries == 0 {
		// Only packages without tests: nothing runs, so any bound will do.
		return m.testExecutionTime, 1
	}

	return timeout, binaries
}

// selectedTimeout narrows pkg's timeout d to the time the tests selected from
// it took in the map, with the same rule and floor, when the map knows it.
func (m *mutantExecutor) selectedTimeout(pkg string, tests []string, d time.Duration) time.Duration {
	if len(tests) == 0 || m.testMap == nil {
		return d
	}
	t, ok := m.testMap.RunTime(pkg, tests)
	if !ok {
		return d
	}

	return min(max(m.rule.timeout(t), m.floor), d)
}
