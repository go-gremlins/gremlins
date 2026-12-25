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
	"context"
	"errors"
	"fmt"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/cache"
	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine/workdir"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/procgroup"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// ExecutorDealer is the initializer for new workerpool.Executor.
type ExecutorDealer interface {
	NewExecutor(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor
}

// MutantExecutorDealer is a ExecutorDealer for the initialisation of a mutantExecutor.
//
// By default, it sets uses exec.Command to perform the tests on the source
// code. This can be overridden, for example in tests.
//
// The apply and rollback functions are wrappers around the TokenMutator apply and
// rollback. These can be overridden with nop functions in tests. Not an
// ideal setup. In the future we can think of a better way to handle this.
type MutantExecutorDealer struct {
	runCtx               context.Context //nolint:containedctx // the run the dealer serves
	wdDealer             workdir.Dealer
	cache                *cache.Cache
	execContext          execContext
	dependents           DependentFinder
	testMap              TestSelector
	mod                  gomodule.GoModule
	pkgElapsed           map[string]time.Duration
	pkgTimeouts          map[string]time.Duration
	firstTimeouts        map[string]time.Duration
	rule                 timeoutRule
	pkgFloor             time.Duration
	firstFloor           time.Duration
	buildTags            string
	testExecutionTime    time.Duration
	compileAllowance     time.Duration
	testMemoryLimit      uint64
	dryRun               bool
	integrationMode      bool
	fixedTimeout         bool
	shortFirstRuns       bool
	partialCoverage      bool
	testCPU              int
	confirmKills         int
	equivalence          *equivalence
	progress             Progress
	prepare              prepareFunc
	tally                *schemaTally
	testFlags            []string
	schemataBuildTimeout time.Duration
	schemata             bool
}

// ExecutorDealerOption is the defining option for the initialisation of a ExecutorDealer.
type ExecutorDealerOption func(j MutantExecutorDealer) MutantExecutorDealer

// WithExecContext overrides the default exec.Command with a custom executor.
func WithExecContext(c execContext) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.execContext = c

		return m
	}
}

// WithTimeout sets each mutant's timeout, in place of the ones derived from
// the coverage run.
func WithTimeout(d time.Duration) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.testExecutionTime = d
		m.fixedTimeout = true

		return m
	}
}

// WithPartialCoverage says that the coverage run took only some packages'
// tests. Its time is then no measure of the whole suite's, so the whole run's
// timeout doesn't go below the floor of a package's.
func WithPartialCoverage() ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.partialCoverage = true

		return m
	}
}

// WithPackageElapsed derives a mutant's timeout from the test run times, keyed
// by import path, of the packages whose tests judge it, in place of the whole
// coverage run's time, at least MinPackageTimeout, or --timeout-min when set,
// and at most the whole run's timeout. A mutant judged by a package with no
// time keeps the whole run's timeout, and so does every mutant in integration
// mode.
func WithPackageElapsed(elapsed map[string]time.Duration) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.pkgElapsed = elapsed

		return m
	}
}

// DependentFinder answers which packages depend on a package, through their
// code or their tests.
type DependentFinder interface {
	Dependents(pkg string) []string
}

// WithDependents makes each mutant run the tests of the packages that depend
// on its package too, not only its own.
func WithDependents(d DependentFinder) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.dependents = d

		return m
	}
}

// TestSelector says which tests execute a position, and whether a package's
// tests are known in full.
type TestSelector interface {
	Mapped(pkg string) bool
	TestsFor(pos token.Position) []coverage.TestID
	// RunTime is how long the named tests of pkg took, added up, if known.
	RunTime(pkg string, names []string) (time.Duration, bool)
}

// WithTestSelection makes each mutant run only the tests the selector says
// execute its line, instead of whole suites.
func WithTestSelection(sel TestSelector) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.testMap = sel

		return m
	}
}

// NewExecutorDealer initialises a MutantExecutorDealer. Cancelling ctx stops
// the tests of the mutants still running, which are then SKIPPED.
func NewExecutorDealer(ctx context.Context, mod gomodule.GoModule, wdd workdir.Dealer, elapsed time.Duration, opts ...ExecutorDealerOption) *MutantExecutorDealer {
	buildTags := configuration.Get[string](configuration.UnleashTagsKey)
	dryRun := configuration.Get[bool](configuration.UnleashDryRunKey)
	integrationMode := configuration.Get[bool](configuration.UnleashIntegrationMode)
	testCPU := configuration.Get[int](configuration.UnleashTestCPUKey)
	tCoefficient := configuration.Get[int](configuration.UnleashTimeoutCoefficientKey)

	coefficient := DefaultTimeoutCoefficient
	if tCoefficient != 0 {
		coefficient = tCoefficient
	}

	if testCPU > 1 && integrationMode {
		testCPU /= 2
	}

	// runUnleash has already rejected a value it cannot read.
	floor, _ := configuration.GetDuration(configuration.UnleashTimeoutMinKey)
	ceiling, _ := configuration.GetDuration(configuration.UnleashTimeoutMaxKey)
	rule := timeoutRule{coefficient: coefficient, floor: floor, ceiling: ceiling}

	// runUnleash has already rejected a value it cannot read.
	allowance, _ := configuration.GetDuration(configuration.UnleashCompileAllowanceKey)
	if allowance <= 0 {
		allowance = DefaultCompileAllowance
	}

	// runUnleash has already rejected a value it cannot read.
	memoryLimit, _ := TestMemoryLimit()

	// runUnleash has already rejected a value it cannot read.
	schemataBuildTimeout, _ := configuration.GetDuration(configuration.UnleashSchemataBuildTimeoutKey)

	jd := MutantExecutorDealer{
		runCtx:               ctx,
		mod:                  mod,
		wdDealer:             wdd,
		buildTags:            buildTags,
		dryRun:               dryRun,
		integrationMode:      integrationMode,
		testCPU:              testCPU,
		testExecutionTime:    rule.timeout(elapsed),
		compileAllowance:     allowance,
		testMemoryLimit:      memoryLimit,
		confirmKills:         configuration.Get[int](configuration.UnleashConfirmKillsKey),
		execContext:          exec.CommandContext,
		progress:             noProgress{},
		schemata:             configuration.Get[bool](configuration.UnleashSchemataKey),
		schemataBuildTimeout: schemataBuildTimeout,
		prepare:              schemata.Prepare,
	}
	if !dryRun {
		jd.cache = newCache(mod, wdd, buildTags, testCPU, integrationMode)
	}

	for _, opt := range opts {
		jd = opt(jd)
	}
	if configuration.Get[bool](configuration.UnleashDetectEquivalentKey) {
		jd.equivalence = newEquivalence(jd)
	}
	// Integration mode runs every package's tests, so only the whole run's
	// time fits it.
	if !jd.fixedTimeout && !integrationMode {
		// A --timeout-min replaces the floor, lower or higher.
		jd.rule, jd.pkgFloor, jd.firstFloor = rule, MinPackageTimeout, FirstRunPackageTimeout
		if floor > 0 {
			jd.pkgFloor, jd.firstFloor = floor, floor
		}
		if jd.partialCoverage {
			jd.testExecutionTime = max(jd.testExecutionTime, jd.pkgFloor)
			if ceiling > 0 {
				jd.testExecutionTime = min(jd.testExecutionTime, ceiling)
			}
		}
		jd.pkgTimeouts = packageTimeouts(jd.pkgElapsed, rule, jd.pkgFloor, jd.testExecutionTime)
		jd.firstTimeouts = packageTimeouts(jd.pkgElapsed, rule, jd.firstFloor, jd.testExecutionTime)
		if untimed := untimedDependents(jd.dependents, jd.pkgElapsed); len(untimed) > 0 {
			log.Infof("%d package(s) outside the coverage run depend on packages in it, so a mutant that runs the tests of one uses the whole run's timeout: %s\n",
				len(untimed), strings.Join(untimed, ", "))
		}
	}

	return &jd
}

// NewExecutor returns a new workerpool.Executor for the given mutator.Mutator.
// It gets an output channel of mutator.Mutator and a sync.WaitGroup. The channel
// will stream the results of the executor, and the wait group will be done when the
// executor is complete.
func (m MutantExecutorDealer) NewExecutor(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
	pkgTimeouts, floor := m.pkgTimeouts, m.pkgFloor
	// A mutant that has already timed out is on its second run.
	if m.shortFirstRuns && mut.Status() != mutator.TimedOut && mut.Status() != mutator.RunTimedOut {
		pkgTimeouts, floor = m.firstTimeouts, m.firstFloor
	}
	mj := mutantExecutor{
		runCtx:            m.runCtx,
		mutant:            mut,
		outCh:             outCh,
		wg:                wg,
		wdDealer:          m.wdDealer,
		module:            m.mod,
		dependents:        m.dependents,
		testMap:           m.testMap,
		dryRun:            m.dryRun,
		integrationMode:   m.integrationMode,
		buildTags:         m.buildTags,
		execContext:       m.execContext,
		testCPU:           m.testCPU,
		testExecutionTime: m.testExecutionTime,
		pkgTimeouts:       pkgTimeouts,
		rule:              m.rule,
		floor:             floor,
		compileAllowance:  m.compileAllowance,
		testMemoryLimit:   m.testMemoryLimit,
		cache:             m.cache,
		confirmKills:      m.confirmKills,
		equivalence:       m.equivalence,
		progress:          m.progress,
	}

	return &mj
}

type execContext = func(ctx context.Context, name string, args ...string) *exec.Cmd

type mutantExecutor struct {
	runCtx            context.Context //nolint:containedctx // the run the executor serves
	mutant            mutator.Mutator
	wdDealer          workdir.Dealer
	cache             *cache.Cache
	outCh             chan<- mutator.Mutator
	wg                *sync.WaitGroup
	execContext       execContext
	dependents        DependentFinder
	testMap           TestSelector
	module            gomodule.GoModule
	pkgTimeouts       map[string]time.Duration
	rule              timeoutRule
	floor             time.Duration
	buildTags         string
	testExecutionTime time.Duration
	compileAllowance  time.Duration
	testMemoryLimit   uint64
	dryRun            bool
	integrationMode   bool
	testCPU           int
	confirmKills      int
	equivalence       *equivalence
	progress          Progress
}

// Start is the implementation of the workerpool.Executor definition and is the
// method responsible for performing the actual mutation testing.
// The executor runs on its mutator.Mutator.
// If it is RUNNABLE, and it is not in dry-run mode, it will apply the mutation,
// run the tests and mark the TokenMutator as either KILLED or LIVED depending
// on the result. If the tests pass, it means the TokenMutator survived, so it
// will be LIVED, if the tests fail, the TokenMutator will be KILLED.
// The timeout of the test is managed outside the run of the test, using
// a context with timeout. This is done because the Go test command doesn't
// make it easy to distinguish failures from timeouts.
func (m *mutantExecutor) Start(w *workerpool.Worker) {
	defer m.wg.Done()

	if m.mutant.Status() == mutator.NotCovered || m.mutant.Status() == mutator.Skipped || m.dryRun {
		m.outCh <- m.mutant

		return
	}
	if m.runCtx.Err() != nil {
		// No report is written for an interrupted run, so it needs no reason.
		m.mutant.SetStatus(mutator.Skipped)
		m.outCh <- m.mutant

		return
	}

	workerName := fmt.Sprintf("%s-%d", w.Name, w.ID)
	overlayDir, err := m.wdDealer.Get(workerName)
	if err != nil {
		log.Errorf("failed to get working directory for worker %s: %v", workerName, err)
		panic(fmt.Sprintf("failed to get working directory for worker %s: %v", workerName, err))
	}

	// The go command runs in the module itself, and the overlay lays the
	// mutated file over the original.
	rootDir, err := filepath.Abs(m.module.Root)
	m.mutant.SetWorkdir(filepath.Join(rootDir, m.module.CallingDir))
	overlay := ""
	if err == nil {
		overlay, err = m.mutant.Apply(overlayDir)
	}
	if err != nil {
		log.Errorf("failed to apply mutation at %s - %s\n\t%v", m.mutant.Position(), m.mutant.Status(), err)
		m.mutant.SetStatus(mutator.Errored)
		m.mutant.SetOutcome(mutator.Outcome{Reason: mutator.ReasonApplyFailed, Detail: err.Error()})
		m.outCh <- m.mutant

		return
	}

	status, outcome := m.judge(rootDir, overlay)
	// A rerun that did not confirm the kill leaves the names of the first run.
	if status != mutator.Killed {
		m.mutant.SetKilledBy(nil)
	}
	m.mutant.SetStatus(m.settle(status))
	m.mutant.SetOutcome(outcome)

	m.outCh <- m.mutant
}

// settle is the status a verdict ends in: a LIVED mutant is EQUIVALENT when
// --detect-equivalent finds that no test could have killed it. It then names
// no tests, which would read as the ones to strengthen.
func (m *mutantExecutor) settle(status mutator.Status) mutator.Status {
	if status == mutator.Lived && m.equivalence.proves(m.runCtx, m.mutant) {
		m.mutant.SetTestsRun(nil)

		return mutator.Equivalent
	}

	return status
}

// judge returns the mutant's verdict, and what its tests found besides: from
// the verdict cache when it holds a valid entry, otherwise from its tests,
// keeping it when the cache may.
func (m *mutantExecutor) judge(rootDir, overlay string) (mutator.Status, mutator.Outcome) {
	sel := m.selectTests(m.mutant.Pkg())
	dir := m.mutant.Workdir()
	if m.integrationMode {
		dir = rootDir
	}
	env := m.testEnv(dir)
	rerun := func() (mutator.Status, mutator.Outcome) {
		status, outcome, _ := m.runTests(dir, env, overlay, sel, nil)

		return status, outcome
	}
	// A run of several test binaries would write one test log over another.
	if m.cache == nil || len(sel.pkgs) != 1 {
		return m.confirmKill(sel, rerun, rerun)
	}
	key, err := m.cache.Key(sel.pkgs[0], sel.tests, overlay)
	if err == nil {
		if v, ok := m.cache.Lookup(key, env); ok {
			m.mutant.SetKilledBy(v.KilledBy)

			return v.Status, mutator.Outcome{Reason: mutator.ReasonCached}
		}
	}
	var logs *testLog
	if err == nil {
		logs, err = newTestLog(m.wdDealer.WorkDir())
	}
	if err != nil {
		log.Errorf("verdict cache: %s is tested without it: %v\n", m.mutant.Position(), err)

		return m.confirmKill(sel, rerun, rerun)
	}
	defer logs.remove()
	started := time.Now()
	var exitedZero bool
	status, outcome := m.confirmKill(sel, func() (mutator.Status, mutator.Outcome) {
		var (
			status  mutator.Status
			outcome mutator.Outcome
		)
		status, outcome, exitedZero = m.runTests(dir, env, overlay, sel, logs)

		return status, outcome
	}, rerun)
	ev := cache.Evidence{
		Testlog: logs.testlog, Env: env, LogComplete: logs.sealed(), ExitedZero: exitedZero, Started: started,
		// confirmKill returns KILLED only when every rerun killed it too.
		Confirmed: m.confirmKills > 0,
		KilledBy:  m.mutant.KilledBy(),
	}
	if _, err := m.cache.Store(key, sel.pkgs[0], status, ev); err != nil {
		log.Errorf("verdict cache: cannot store %s: %v\n", m.mutant.Position(), err)
	}

	return status, outcome
}

// confirmKill runs first, the mutant's tests, and when they kill it runs them
// again with rerun, up to --confirm-kills times. A rerun that passes makes it
// FLAKY; one with no verdict keeps its own status. The outcome is the run's
// whose status is returned, timed from the start of the first, with the
// timeout sel was allowed.
func (m *mutantExecutor) confirmKill(sel testRun, first, rerun func() (mutator.Status, mutator.Outcome)) (mutator.Status, mutator.Outcome) {
	start := time.Now()
	timeout, _ := m.timeout(sel)
	timed := func(status mutator.Status, outcome mutator.Outcome) (mutator.Status, mutator.Outcome) {
		outcome.Elapsed, outcome.Timeout = time.Since(start), timeout

		return status, outcome
	}
	status, outcome := first()
	if status != mutator.Killed {
		return timed(status, outcome)
	}
	// A range has no counter for a mutant to turn into a loop that never ends.
	for i := range m.confirmKills {
		again, againOutcome := rerun()
		if again == mutator.Killed {
			continue
		}
		log.Errorf("mutant at %s was KILLED, then %s on rerun %d of %d\n", m.mutant.Position(), again, i+1, m.confirmKills)
		if again == mutator.Lived {
			return timed(mutator.Flaky, againOutcome)
		}

		return timed(again, againOutcome)
	}

	return timed(status, outcome)
}

// testEnv is the environment of a mutant's go test, run in dir.
func (m *mutantExecutor) testEnv(dir string) []string {
	// The inherited PWD names gremlins' directory: without one naming dir, the
	// go command resolves dir's symlinks (macOS's /var) and the overlay's keys
	// no longer match the files it reads.
	return append(os.Environ(), "GOTMPDIR="+m.wdDealer.WorkDir(), "PWD="+dir)
}

// runTests runs sel in dir and returns the mutant's status, why when the
// status does not say it all, and whether go test exited 0. Non-nil logs are
// handed to the test binary.
func (m *mutantExecutor) runTests(dir string, env []string, overlay string, sel testRun, logs *testLog) (mutator.Status, mutator.Outcome, bool) {
	// go test's -timeout bounds the run from when the test binary starts; this
	// deadline is the backstop for a build that never ends, with room for each
	// test binary -p may queue.
	timeout, binaries := m.timeout(sel)
	deadline := timeout*time.Duration(binaries) + m.compileAllowance
	ctx, cancel := context.WithTimeout(m.runCtx, deadline)
	defer cancel()

	args := m.getTestArgs(overlay, sel)
	if logs != nil {
		args = append(args, "-args", "-test.testlogfile="+logs.testlog, "-test.memprofile="+logs.seal)
	}
	cmd := m.execContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Env, env...)

	out := &outputScanner{}
	cmd.Stdout = out
	cmd.Stderr = out
	// Bounds how long Wait may block draining the output of a test that left
	// a process holding it open.
	cmd.WaitDelay = 2 * time.Second

	// Set up process group for killing entire process tree
	procgroup.Setup(cmd)

	m.progress.TestStarted(m.mutant, deadline)
	defer m.progress.TestFinished(m.mutant)
	used, err := run(ctx, cmd, m.testMemoryLimit)

	if err != nil && m.runCtx.Err() != nil {
		// The run was interrupted before the tests reached a verdict.
		return mutator.Skipped, mutator.Outcome{}, false
	}
	if used > 0 {
		detail := fmt.Sprintf("it used %d MiB of %d MiB", used>>20, m.testMemoryLimit>>20)
		log.Errorf("test run for %s ended by --test-memory-limit: %s\n", m.mutant.Position(), detail)

		return mutator.Errored, mutator.Outcome{Reason: mutator.ReasonMemoryLimit, Detail: detail}, false
	}
	// The test binary's own report that the run overran beats the backstop,
	// which may expire while that report is still being written. A test that
	// failed before then is still a kill.
	if err != nil && out.sawRunTimeout() && !out.sawFailedTest() {
		return mutator.RunTimedOut, mutator.Outcome{Reason: mutator.ReasonTimeout}, false
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return mutator.TimedOut, mutator.Outcome{Reason: mutator.ReasonTimeout}, false
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		buildFailed, failedRun := out.sawBuildFailure(), out.sawFailedTestRun()
		status := getTestFailedStatus(code, buildFailed, failedRun)
		var outcome mutator.Outcome
		switch {
		case status == mutator.NotViable && out.sawSignalledBuildTool():
			// An out-of-memory kill of the compiler is no verdict on the mutant.
			status = mutator.Errored
			log.Errorf("test run for %s reached no verdict: a build tool was terminated by a signal;"+
				" its output began: %s\n", m.mutant.Position(), out.outputHead())
			outcome = mutator.Outcome{Reason: mutator.ReasonSignal, Detail: out.outputHead()}
		case status == mutator.NotViable:
			outcome = mutator.Outcome{Reason: mutator.ReasonBuildFailed}
		case status == mutator.Killed:
			m.mutant.SetKilledBy(out.failedTests())
		case status != mutator.Errored:
		case code != 1:
			// No verdict is exit 1 or a signal (a negative code). The error
			// carries the signal name ("signal: killed"), which tells an OOM
			// kill apart from a crash.
			log.Errorf("test run for %s reached no verdict: %v\n", m.mutant.Position(), exitErr)
			outcome = mutator.Outcome{Reason: mutator.ReasonSignal, Detail: exitErr.Error()}
		case out.sawSignalledTestBinary():
			log.Errorf("test run for %s reached no verdict: the test binary was terminated by a signal\n",
				m.mutant.Position())
			outcome = mutator.Outcome{Reason: mutator.ReasonSignal, Detail: "the test binary was terminated by a signal"}
		default:
			log.Errorf("test run for %s reached no verdict: go test exited 1, but no test binary ran and failed;"+
				" its output began: %s\n", m.mutant.Position(), out.outputHead())
			outcome = mutator.Outcome{Reason: mutator.ReasonNoFailingTest, Detail: out.outputHead()}
		}

		return status, outcome, false
	}
	// A run that passed but left a process holding its output is still a pass.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		log.Errorf("test run for %s reached no verdict: the test command could not start: %v\n",
			m.mutant.Position(), err)

		return mutator.Errored, mutator.Outcome{Reason: mutator.ReasonStartFailed, Detail: err.Error()}, false
	}

	return mutator.Lived, mutator.Outcome{}, true
}

func (m *mutantExecutor) getTestArgs(overlay string, sel testRun) []string {
	// A mutant must be judged by tests that actually ran against it, never by a cached
	// result: -count=1 makes the run ineligible for Go's test cache.
	// -vet=off: a mutant is judged by the compiler and the tests, not vet, whose
	// "suspect and" fails the build of every `a == x && a == y` INVERT_LOGICAL makes.
	args := []string{"test", "-count=1", "-vet=off"}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
		args = append(args, schemata.NoCoverage()...)
	}
	if m.buildTags != "" {
		args = append(args, "-tags", m.buildTags)
	}
	timeout, _ := m.timeout(sel)
	args = append(args, "-timeout", timeout.String())
	args = append(args, "-failfast")

	if m.testCPU != 0 {
		args = append(args, "-cpu", fmt.Sprintf("%d", m.testCPU))
	}

	if len(sel.tests) > 0 {
		args = append(args, "-run", "^("+strings.Join(sel.tests, "|")+")$")
	}

	if m.integrationMode {
		return append(args, "./...")
	}

	return append(args, sel.pkgs...)
}

// run runs cmd until it exits or ctx is done. With a memory limit, it also
// ends cmd once its process group uses more than that, and returns what the
// group used then; otherwise it returns 0.
func run(ctx context.Context, cmd *exec.Cmd, memoryLimit uint64) (uint64, error) {
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	procgroup.Track(cmd)

	// Ensure cleanup happens regardless of how we exit
	// cmd.Process is set once Start succeeds.
	defer func() {
		// Always kill the process group to catch any child processes
		// This is safe even if the process already exited
		_ = procgroup.Kill(cmd)
		// Release OS resources
		_ = cmd.Process.Release()
	}()

	watchCtx, stopWatching := context.WithCancel(ctx)
	overLimit := make(chan uint64, 1)
	if memoryLimit > 0 && MemoryLimitEnforced {
		go func() {
			overLimit <- watchMemory(watchCtx, cmd.Process.Pid, memoryLimit, memoryPollInterval,
				processGroups.of, func() { _ = procgroup.Kill(cmd) })
		}()
	} else {
		overLimit <- 0
	}

	// Monitor context cancellation in parallel with process execution
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	var err error
	select {
	case <-ctx.Done():
		// Context cancelled/timed out - kill the entire process group
		// Do this BEFORE the parent process exits to catch children
		_ = procgroup.Kill(cmd)
		// Wait for the process to actually exit
		<-done
		err = ctx.Err()
	case err = <-done:
		// Process completed normally
	}
	stopWatching()

	return <-overLimit, err
}

// getTestFailedStatus maps the exit of the test command to the status of the
// mutant it was testing. go test exits 1 for a failing test, but also for a
// package that does not compile and for anything that stops the go command
// before a test runs, so exit 1 is a kill only when the output shows a test
// binary that ran and failed. A negative exit code is os/exec reporting a
// process terminated by a signal, such as an OOM kill. Neither of those runs
// reached a verdict.
func getTestFailedStatus(exitCode int, buildFailed, failedRun bool) mutator.Status {
	switch {
	case exitCode == 1 && buildFailed, exitCode == 2:
		return mutator.NotViable
	case exitCode == 1 && failedRun:
		return mutator.Killed
	case exitCode == 1, exitCode < 0:
		return mutator.Errored
	default:
		return mutator.Lived
	}
}
