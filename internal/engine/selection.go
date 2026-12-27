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
	"github.com/go-gremlins/gremlins/internal/coverage"
)

// packages returns the packages whose tests judge a mutant in pkg: pkg itself
// and, with cross-package testing, the packages that depend on it.
func (m *mutantExecutor) packages(pkg string) []string {
	if m.dependents == nil {
		return []string{pkg}
	}

	return append([]string{pkg}, m.dependents.Dependents(pkg)...)
}

// maxSelectedTests caps how many test names one -run pattern lists.
const maxSelectedTests = 100

// testRun is the one `go test` invocation that judges a mutant. Empty tests
// means whole suites.
type testRun struct {
	pkgs  []string
	tests []string
}

// selectTests narrows the packages' suites to the tests that execute the
// mutated line, and records them on the mutant.
func (m *mutantExecutor) selectTests(pkg string) testRun {
	sel, names := m.selection(pkg)
	if names != nil {
		m.mutant.SetTestsRun(names)
	}

	return sel
}

// selection is the run selectTests picks, with the qualified names of the
// tests it narrows to, nil for whole suites. Whenever the map cannot answer
// confidently, it runs whole suites.
func (m *mutantExecutor) selection(pkg string) (testRun, []string) {
	pkgs := m.packages(pkg)
	wholeSuites := testRun{pkgs: pkgs}
	// A package the map could not see whole may hold the test that kills the mutant.
	if m.testMap == nil || m.integrationMode || !m.testMap.Mapped(pkg) {
		return wholeSuites, nil
	}
	tests := within(m.testMap.TestsFor(m.mutant.Position()), pkgs)
	// A covered mutant with no covering test means the map is incomplete.
	if len(tests) == 0 {
		return wholeSuites, nil
	}

	var sel testRun
	seenPkg := make(map[string]struct{}, len(tests))
	seenName := make(map[string]struct{}, len(tests))
	names := make([]string, 0, len(tests))
	for _, id := range tests {
		if _, ok := seenPkg[id.Pkg]; !ok {
			seenPkg[id.Pkg] = struct{}{}
			sel.pkgs = append(sel.pkgs, id.Pkg)
		}
		// -run applies to every listed package, so a shared name is listed once.
		if _, ok := seenName[id.Name]; !ok {
			seenName[id.Name] = struct{}{}
			sel.tests = append(sel.tests, id.Name)
		}
		names = append(names, id.String())
	}
	// Past this, the -run pattern can exceed Windows' command-line limit, and
	// selection saves little anyway.
	if len(sel.tests) > maxSelectedTests {
		return wholeSuites, nil
	}

	return sel, names
}

// within keeps the tests that live in one of pkgs.
func within(tests []coverage.TestID, pkgs []string) []coverage.TestID {
	in := make(map[string]struct{}, len(pkgs))
	for _, p := range pkgs {
		in[p] = struct{}{}
	}
	var kept []coverage.TestID
	for _, id := range tests {
		if _, ok := in[id.Pkg]; ok {
			kept = append(kept, id)
		}
	}

	return kept
}
