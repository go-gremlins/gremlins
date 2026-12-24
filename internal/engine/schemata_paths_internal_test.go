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

package engine

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/engine/workdir"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestRunResultRank checks the order combineRuns picks a verdict in: a kill,
// the binary's own timeout, the backstop, no verdict, a pass, then the
// statuses no run gives.
func TestRunResultRank(t *testing.T) {
	t.Parallel()
	order := []mutator.Status{mutator.Killed, mutator.RunTimedOut, mutator.TimedOut, mutator.Errored, mutator.Lived}
	for i, s := range order {
		if got, want := (runResult{status: s}).rank(), len(order)-i; got < want {
			t.Errorf("rank of %s = %d, want at least %d", s, got, want)
		}
	}
	for _, s := range []mutator.Status{mutator.NotCovered, mutator.Runnable, mutator.Skipped, mutator.NotViable, mutator.Flaky, mutator.Equivalent, mutator.Status(-1)} {
		if got := (runResult{status: s}).rank(); got != 0 {
			t.Errorf("rank of %s = %d, want 0", s, got)
		}
	}
}

// TestSchemaPlanSkipsOnlyThePackageWithoutTests checks that a package without
// tests has no run, and the ones after it still do.
func TestSchemaPlanSkipsOnlyThePackageWithoutTests(t *testing.T) {
	t.Parallel()
	s := &schemaExecutor{
		legacy: &mutantExecutor{module: gomodule.GoModule{Name: "example.com"}},
		build: &schemata.Build{
			Binaries: map[string]string{"example.com/a": "a.test"}, NoTests: map[string]bool{"example.com/empty": true},
		},
		root: t.TempDir(),
	}
	runs, err := s.plan(testRun{pkgs: []string{"example.com/empty", "example.com/a"}})
	if err != nil || len(runs) != 1 || runs[0].pkg != "example.com/a" {
		t.Errorf("plan = %v, %v; want a run of example.com/a alone", runs, err)
	}
}

// TestSchemaPlanOfAPackageOutsideTheModule checks that a mutant whose test
// package has a binary but is not a package of the module has no plan.
func TestSchemaPlanOfAPackageOutsideTheModule(t *testing.T) {
	t.Parallel()
	s := &schemaExecutor{
		legacy: &mutantExecutor{module: gomodule.GoModule{Name: "example.com"}},
		build:  &schemata.Build{Binaries: map[string]string{"other.org/x": "x.test"}},
		root:   t.TempDir(),
	}
	if runs, err := s.plan(testRun{pkgs: []string{"other.org/x"}}); err == nil || !strings.Contains(err.Error(), "not a package of module example.com") {
		t.Errorf("plan = %v, %v; want other.org/x refused", runs, err)
	}
}

// TestSchemaExecutorsWithNothingRunnable checks that a run with no RUNNABLE
// mutant builds nothing and leaves no summary.
func TestSchemaExecutorsWithNothingRunnable(t *testing.T) {
	t.Parallel()
	d := &MutantExecutorDealer{mod: gomodule.GoModule{Name: "example.com", Root: "."}, wdDealer: workdir.NewCachedDealer(t.TempDir())}
	m := schemaTestMutant(t)
	m.SetStatus(mutator.NotCovered)
	newExecutor, _ := d.schemaExecutors(t.Context(), []mutator.Mutator{m})
	if _, ok := newExecutor(m, nil, &sync.WaitGroup{}).(*mutantExecutor); !ok {
		t.Error("the mutant does not go through go test")
	}
	if got := d.schemaSummary(); got != "" {
		t.Errorf("summary %q, want none", got)
	}
}

// TestSchemaRunsOverTheMemoryLimit checks that a mutant's run, and a null
// run, that go over --test-memory-limit are ended: the mutant is ERRORED with
// the limit as its reason, and the null run says the package has none.
func TestSchemaRunsOverTheMemoryLimit(t *testing.T) {
	if !MemoryLimitEnforced {
		t.Skip("--test-memory-limit is not enforced here")
	}
	setFake(t, "sleep")
	t.Run("mutant", func(t *testing.T) {
		s, _ := newTestSchemaExecutor(t, &fakeSchemaBinary{})
		s.legacy.testMemoryLimit = 1 << 20
		got := s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
		if got.status != mutator.Errored || got.outcome.Reason != mutator.ReasonMemoryLimit {
			t.Errorf("got %s (reason %q), want ERRORED for the memory limit", got.status, got.outcome.Reason)
		}
		assertOverOneMiB(t, got.outcome.Detail)
	})
	t.Run("null_run", func(t *testing.T) {
		dir := t.TempDir()
		fake := &fakeSchemaBinary{}
		d := &MutantExecutorDealer{
			wdDealer: workdir.NewCachedDealer(t.TempDir()), execContext: fake.execContext, testExecutionTime: time.Minute,
			testMemoryLimit: 1 << 20,
		}
		targets := schemaTargets{dirs: map[string]string{dir: "example.com/a"}}
		run := d.schemaNullRun(t.Context(), targets)
		err := run(&schemata.Build{Dir: "/b", Src: "/s"}, "a.test", dir)
		if !errors.Is(err, schemata.ErrNoNullRun) || !strings.Contains(err.Error(), "--test-memory-limit") {
			t.Fatalf("null run = %v, want no null run, ended by the memory limit", err)
		}
		assertOverOneMiB(t, err.Error())
	})
}

// assertOverOneMiB checks the figures of a run ended over a limit of 1 MiB.
func assertOverOneMiB(t *testing.T, msg string) {
	t.Helper()
	m := regexp.MustCompile(`it used (\d+) MiB of 1 MiB`).FindStringSubmatch(msg)
	if m == nil {
		t.Fatalf("no use of 1 MiB in %q", msg)
	}
	if used, err := strconv.Atoi(m[1]); err != nil || used < 1 || used >= 1<<20 {
		t.Errorf("it used %s MiB, want at least 1 MiB and under 1 TiB", m[1])
	}
}

// TestSchemaNullRunTakesAFirstRunsBound checks that with short first runs the
// null run gets the bound of a mutant's first run, not the full one.
func TestSchemaNullRunTakesAFirstRunsBound(t *testing.T) {
	setFake(t, "pass")
	dir := t.TempDir()
	fake := &fakeSchemaBinary{}
	d := &MutantExecutorDealer{
		wdDealer: workdir.NewCachedDealer(t.TempDir()), execContext: fake.execContext, testExecutionTime: time.Minute,
		pkgTimeouts:    map[string]time.Duration{"example.com/a": 4 * time.Second},
		shortFirstRuns: true, firstTimeouts: map[string]time.Duration{"example.com/a": time.Second},
	}
	targets := schemaTargets{dirs: map[string]string{dir: "example.com/a"}}
	if err := d.schemaNullRun(t.Context(), targets)(&schemata.Build{}, "a.test", dir); err != nil {
		t.Fatal(err)
	}
	if len(fake.args) != 1 || !slices.Contains(fake.args[0], "1s") {
		t.Errorf("args %q, want -test.timeout 1s", fake.args)
	}
}
