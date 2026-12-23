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
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/procgroup"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// schemaExecutor judges one mutant by running the schema build's test
// binaries with it switched on, instead of mutating the source and running
// go test. The binaries run in the module's own package directories, as go
// test does, and nothing is written into the module. It holds the go test
// executor for its configuration and selection, and as the fallback for a
// mutant it cannot run.
type schemaExecutor struct {
	legacy *mutantExecutor
	build  *schemata.Build
	tally  *schemaTally
	root   string
	id     int
	// stopAtFirstFailure ends a binary's run once a test fails: see runOne.
	stopAtFirstFailure bool
}

// errFirstFailure ends the run of a binary whose verdict is in.
var errFirstFailure = errors.New("a test failed")

// goBadMutantID starts what a schema binary prints when it refuses the
// GREMLINS_MUTANT it was given.
var goBadMutantID = []byte("panic: " + schemata.BadMutantPanic)

// goReachNotRecorded starts what a schema binary prints when its mutant's code
// ran and it could not create the file that says so.
var goReachNotRecorded = []byte(schemata.ReachNotRecorded)

// binaryRun is one selected package's test binary and where it runs.
type binaryRun struct {
	pkg, bin, dir string
}

// Start is the workerpool.Executor entry point.
func (s *schemaExecutor) Start(w *workerpool.Worker) {
	m := s.legacy
	if !testable(m.mutant.Status()) || m.dryRun || m.runCtx.Err() != nil {
		m.Start(w)

		return
	}
	m.mutant.SetWorkdir(filepath.Join(s.root, m.module.CallingDir))
	sel := m.selectTests(m.mutant.Pkg())
	runs, err := s.plan(sel)
	if err != nil {
		log.Errorf("mutant at %s runs through go test instead of the schema binaries: %v\n", m.mutant.Position(), err)
		s.tally.record(m.mutant, pathGoTest)
		m.Start(w)

		return
	}
	s.tally.record(m.mutant, pathSchema)
	defer m.wg.Done()
	all := func() (mutator.Status, mutator.Outcome) {
		return s.runAll(s.build.Overlay, sel.tests, runs)
	}
	rerun := func() (mutator.Status, mutator.Outcome) {
		status, outcome := all()
		if status == mutator.NotCovered {
			// The run it repeats reached the mutant: this is a pass.
			return mutator.Lived, mutator.Outcome{}
		}

		return status, outcome
	}
	status, outcome := m.confirmKill(sel, all, rerun)
	// A rerun that did not confirm the kill leaves the names of the first run.
	if status != mutator.Killed {
		m.mutant.SetKilledBy(nil)
	}
	m.mutant.SetStatus(m.settle(status))
	m.mutant.SetOutcome(outcome)
	m.outCh <- m.mutant
}

// plan resolves each selected package to its binary and directory. A package
// without test files has no run, as go test passes it. Any other package it
// cannot resolve fails the plan: running the others alone could miss the test
// that kills the mutant.
func (s *schemaExecutor) plan(sel testRun) ([]binaryRun, error) {
	mod := s.legacy.module
	mod.Root = s.root
	runs := make([]binaryRun, 0, len(sel.pkgs))
	for _, pkg := range sel.pkgs {
		if s.build.NoTests[pkg] {
			continue
		}
		bin, ok := s.build.Binaries[pkg]
		if !ok {
			return nil, fmt.Errorf("no schema test binary for %s", pkg)
		}
		dir, ok := mod.PackageDir(pkg)
		if !ok {
			return nil, fmt.Errorf("%s is not a package of module %s", pkg, mod.Name)
		}
		runs = append(runs, binaryRun{pkg: pkg, bin: bin, dir: dir})
	}

	return runs, nil
}

// runAll runs each package's binary in turn and combines their verdicts. An
// interrupted run is SKIPPED.
func (s *schemaExecutor) runAll(overlay string, tests []string, runs []binaryRun) (mutator.Status, mutator.Outcome) {
	m := s.legacy
	var deadline time.Duration
	for _, r := range runs {
		deadline += m.runTimeout(r.pkg, tests) + schemaBackstopGrace
	}
	m.progress.TestStarted(m.mutant, deadline)
	defer m.progress.TestFinished(m.mutant)

	results := make([]runResult, 0, len(runs))
	for _, r := range runs {
		res := s.runOne(overlay, tests, r)
		// A kill is the verdict, whatever the other packages' runs would
		// say: one go test over them all is KILLED by any failing test.
		if res.status == mutator.Skipped || res.status == mutator.Killed {
			return res.status, res.outcome
		}
		results = append(results, res)
	}

	return combineRuns(results)
}

// runResult is one package run's verdict and why.
type runResult struct {
	outcome mutator.Outcome
	status  mutator.Status
}

// combineRuns is the verdict over the package runs, read as one go test over
// the same packages is: a kill first, then a binary's own timeout, then the
// backstop, then an ERRORED run; otherwise the mutant LIVED if any run
// reached it, and is NOT COVERED if none did, or if there were no runs.
func combineRuns(results []runResult) (mutator.Status, mutator.Outcome) {
	if len(results) == 0 {
		return mutator.NotCovered, mutator.Outcome{Reason: mutator.ReasonNotReached}
	}
	r := slices.MaxFunc(results, func(a, b runResult) int { return cmp.Compare(a.rank(), b.rank()) })

	return r.status, r.outcome
}

// rank orders run results for combineRuns, higher first.
func (r runResult) rank() int {
	switch r.status {
	case mutator.Killed:
		return 7
	case mutator.RunTimedOut:
		return 6
	case mutator.TimedOut:
		return 5
	case mutator.Errored:
		return 4
	case mutator.Lived:
		return 1
	case mutator.NotCovered, mutator.Runnable, mutator.Skipped, mutator.NotViable, mutator.Flaky, mutator.Equivalent:
		return 0
	default:
		return 0
	}
}

// runOne runs one package's test binary with the mutant switched on and
// classifies the run as the per-mutant runner does, except that a run whose
// tests never reached the mutant says nothing about it: a pass is NOT COVERED
// instead of LIVED, a failure ERRORED instead of KILLED.
//
// -test.failfast starts no test after a failure, but lets the parallel ones
// already running finish. With stopAtFirstFailure the binary is killed instead,
// once the mutant was reached: nothing they could do changes the verdict. Only
// a TestMain that exits 0 after a failure could, which the docs warn of.
func (s *schemaExecutor) runOne(overlay string, tests []string, r binaryRun) runResult {
	m := s.legacy
	pos := m.mutant.Position()

	// A directory of the run's own, outside the module: no other run can
	// report this one's mutant as reached, and no test of the module sees it.
	// It is removed below, so nothing but MkdirTemp may name it: Abs of the
	// empty name a failure returns would be the working directory.
	workDir, _ := filepath.Abs(m.wdDealer.WorkDir())
	reachDir, err := os.MkdirTemp(workDir, "reached-*")
	if err != nil {
		log.Errorf("test run for %s in %s did not start: %v\n", pos, r.pkg, err)

		return runResult{status: mutator.Errored, outcome: mutator.Outcome{Reason: mutator.ReasonStartFailed, Detail: err.Error()}}
	}
	defer func() { _ = os.RemoveAll(reachDir) }()
	reachFile := filepath.Join(reachDir, "reached")

	timeout := m.runTimeout(r.pkg, tests)
	ctx, cancel := context.WithTimeout(m.runCtx, timeout+schemaBackstopGrace)
	defer cancel()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	cmd := m.execContext(ctx, r.bin, testBinaryArgs(timeout, m.testCPU, tests, s.stopAtFirstFailure)...)
	cmd.Dir = r.dir
	cmd.Env = append(binaryEnv(m.wdDealer.WorkDir(), r.dir, overlay),
		"GREMLINS_MUTANT="+strconv.Itoa(s.id),
		"GREMLINS_REACHED="+reachFile,
	)
	out := &outputScanner{}
	if s.stopAtFirstFailure {
		out.onFailure = func(reached bool) {
			if _, err := os.Stat(reachFile); err == nil || reached {
				stop(errFirstFailure)
			}
		}
	}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = binaryWaitDelay
	procgroup.Setup(cmd)

	used, err := run(ctx, cmd, m.testMemoryLimit)
	_, statErr := os.Stat(reachFile)
	reached := statErr == nil || out.sawReached()

	switch {
	case err != nil && m.runCtx.Err() != nil:
		return runResult{status: mutator.Skipped}
	case used > 0:
		detail := fmt.Sprintf("it used %d MiB of %d MiB", used>>20, m.testMemoryLimit>>20)
		log.Errorf("test run for %s ended by --test-memory-limit: %s\n", pos, detail)

		return runResult{status: mutator.Errored, outcome: mutator.Outcome{Reason: mutator.ReasonMemoryLimit, Detail: detail}}
	case errors.Is(context.Cause(ctx), errFirstFailure):
		m.mutant.SetKilledBy(out.failedTestsIn(r.pkg))

		return runResult{status: mutator.Killed}
	case err != nil && out.sawRunTimeout() && !out.sawFailedTest():
		return runResult{status: mutator.RunTimedOut, outcome: mutator.Outcome{Reason: mutator.ReasonTimeout}}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return runResult{status: mutator.TimedOut, outcome: mutator.Outcome{Reason: mutator.ReasonTimeout}}
	case cmd.ProcessState == nil:
		log.Errorf("test run for %s in %s did not start: %v\n", pos, r.pkg, err)

		return runResult{status: mutator.Errored, outcome: mutator.Outcome{Reason: mutator.ReasonStartFailed, Detail: fmt.Sprint(err)}}
	case cmd.ProcessState.ExitCode() < 0: // signalled
		log.Errorf("test run for %s in %s reached no verdict: %v\n", pos, r.pkg, err)

		return runResult{status: mutator.Errored, outcome: mutator.Outcome{Reason: mutator.ReasonSignal, Detail: fmt.Sprint(err)}}
	case out.sawBadMutantID():
		// The schema's init refused the mutant ID gremlins passed: a gremlins
		// bug, which must not read as a kill.
		log.Errorf("test run for %s in %s refused its mutant ID: %s\n", pos, r.pkg, out.outputHead())

		return runResult{status: mutator.Errored, outcome: mutator.Outcome{Reason: mutator.ReasonStartFailed, Detail: out.outputHead()}}
	case cmd.ProcessState.ExitCode() == 0 && reached:
		return runResult{status: mutator.Lived}
	case cmd.ProcessState.ExitCode() == 0:
		return runResult{status: mutator.NotCovered, outcome: mutator.Outcome{Reason: mutator.ReasonNotReached}}
	case !reached:
		detail := strings.Join(out.failedTestsIn(r.pkg), ", ")
		if detail == "" {
			detail = out.outputHead()
		}
		log.Errorf("test run for %s in %s failed without reaching the mutant: %s\n", pos, r.pkg, detail)

		return runResult{status: mutator.Errored, outcome: mutator.Outcome{Reason: mutator.ReasonNotReached, Detail: detail}}
	default:
		m.mutant.SetKilledBy(out.failedTestsIn(r.pkg))

		return runResult{status: mutator.Killed}
	}
}
