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
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
	baselineCheck        func(pkg string, tests []string) error
	baselineDone         func()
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

// WithBaseline has a --schemata run show that the unmutated tests pass, when no
// coverage run did. Each test a mutant will run runs once first: in a null run
// of the schema build, or through check, which gets a package and its tests, or
// none for all of them. An error of check ends the run. Then done is called,
// before any mutant runs.
func WithBaseline(check func(pkg string, tests []string) error, done func()) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.baselineCheck, m.baselineDone = check, done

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

// newCache opens the verdict cache when --cache-dir is set. One that cannot
// be opened is reported, and the run goes on without it.
func newCache(mod gomodule.GoModule, wdd workdir.Dealer, buildTags string, testCPU int, integrationMode bool) *cache.Cache {
	dir := configuration.Get[string](configuration.UnleashCacheDirKey)
	if dir == "" {
		return nil
	}
	if integrationMode {
		// The test binaries of ./... would all write the one test log.
		log.Infoln("the verdict cache is not used in integration mode")

		return nil
	}
	c, err := cache.New(cache.Options{
		Dir:       dir,
		ModRoot:   mod.Root,
		Scratch:   wdd.WorkDir(),
		Salt:      configuration.Get[string](configuration.UnleashCacheSaltKey),
		Tags:      buildTags,
		TestCPU:   testCPU,
		Env:       os.Environ(),
		EnvIgnore: cacheEnvIgnore(),
	})
	if err != nil {
		log.Errorf("verdict cache disabled: %v\n", err)

		return nil
	}

	return c
}

// cacheEnvIgnore splits --cache-env-ignore on commas; no variable name has one.
func cacheEnvIgnore() []string {
	var out []string
	for _, p := range strings.Split(configuration.Get[string](configuration.UnleashCacheEnvIgnoreKey), ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}

	return out
}

// CacheStats reports how many verdicts the cache served and stored, and
// whether a cache was in use at all.
func (m *MutantExecutorDealer) CacheStats() (int64, int64, bool) {
	if m.cache == nil {
		return 0, 0, false
	}

	return m.cache.Hits(), m.cache.Stores(), true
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

// testLog is the test log a cached run's binary writes, and the memory
// profile whose presence proves the log complete.
type testLog struct {
	testlog, seal string
}

func newTestLog(dir string) (*testLog, error) {
	l := &testLog{}
	for _, p := range []*string{&l.testlog, &l.seal} {
		f, err := os.CreateTemp(dir, "testlog-*")
		if err != nil {
			l.remove()

			return nil, err
		}
		_ = f.Close()
		*p = f.Name()
	}

	return l, nil
}

func (l *testLog) remove() {
	for _, p := range []string{l.testlog, l.seal} {
		_ = os.Remove(p)
	}
}

// sealed reports whether the binary wrote its memory profile, which testing.M
// does only after it has flushed and closed the test log.
func (l *testLog) sealed() bool {
	info, err := os.Stat(l.seal)

	return err == nil && info.Size() != 0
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

// maxScannedLine bounds how much of one output line outputScanner keeps: go's
// FAIL line is "FAIL", an import path and either a duration or a marker.
const maxScannedLine = 512

// goFailedTestRun is the line go prints for a test binary that ran and did
// not pass: a failing test, a panic, or a binary that exited non-zero.
var goFailedTestRun = regexp.MustCompile(`^FAIL\t\S+\t\d+\.\d+s$`)

// goFailedTest is the line a test binary prints for each test that failed. A
// binary whose -timeout expires prints none for the test it stopped.
var goFailedTest = regexp.MustCompile(`^\s*--- FAIL: `)

// goFailedTopTest starts the line of a failed top-level test; a subtest's is
// indented. The test name follows it, up to " (".
var goFailedTopTest = []byte("--- FAIL: ")

// maxKilledBy caps how many failed tests outputScanner names for one run.
const maxKilledBy = 100

// goSignalPrefix starts the line go prints right before a test binary's FAIL
// line when that binary was terminated by a signal, such as an OOM kill.
var goSignalPrefix = []byte("signal: ")

// goToolSignalled is the line go prints for a build tool, such as the
// compiler or the linker, that was terminated by a signal before it wrote
// anything: "pkg: /path/to/compile: signal: killed". go starts it at column 0;
// a test's own output is indented, so a test that reports a signalled
// subprocess ("    x_test.go:12: run: signal: killed") does not match.
var goToolSignalled = regexp.MustCompile(`^\S.*: signal: [a-z][a-z ()]*$`)

// goPanic starts what a Go program prints when it panics.
var goPanic = []byte("panic: ")

// goRunTimedOut starts what a test binary prints when its -timeout expires.
var goRunTimedOut = []byte("panic: test timed out after ")

// headLines is how many non-blank lines of a run with no verdict the log
// shows: go's "# pkg" header alone doesn't say what failed.
const headLines = 5

// goBuildFailed is the line go prints for a package that does not compile.
var goBuildFailed = regexp.MustCompile(`^FAIL\t\S+ \[build failed\]$`)

// outputScanner is an io.Writer that reads go test's output line by line and
// keeps only what classifies the run, so its memory use is bounded.
type outputScanner struct {
	line        []byte
	head        [][]byte // the first headLines non-blank lines
	mu          sync.Mutex
	overflow    bool
	afterSignal bool // the previous line was go's "signal: …" line
	failedRun   bool
	buildFailed bool
	signalled   bool
	toolKilled  bool
	runTimedOut bool
	failedTest  bool
	badMutantID bool
	reached     bool
	panicked    bool
	// failing holds the top-level tests that failed in the binary whose
	// output is being read, until go's FAIL line names its package.
	failing  []string
	killedBy []string
}

func (s *outputScanner) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := len(p)
	for more := true; more; {
		var chunk []byte
		chunk, p, more = bytes.Cut(p, []byte{'\n'})
		if room := maxScannedLine - len(s.line); len(chunk) > room {
			chunk = chunk[:room]
			s.overflow = true
		}
		s.line = append(s.line, chunk...)
		if more {
			s.endLine()
		}
	}

	return n, nil
}

// endLine judges the line just completed.
func (s *outputScanner) endLine() {
	l := bytes.TrimSuffix(s.line, []byte("\r"))
	if !s.overflow {
		switch {
		case goFailedTestRun.Match(l) && s.afterSignal:
			s.signalled = true
			s.failing = s.failing[:0]
		case goFailedTestRun.Match(l):
			s.failedRun = true
			s.nameFailing(l)
		case goBuildFailed.Match(l):
			s.buildFailed = true
		case bytes.HasPrefix(l, goRunTimedOut):
			s.runTimedOut = true
		case bytes.HasPrefix(l, goBadMutantID):
			s.badMutantID = true
		case bytes.HasPrefix(l, goReachNotRecorded):
			s.reached = true
		case goFailedTest.Match(l):
			s.failedTest = true
			s.noteFailing(l)
		case bytes.HasPrefix(l, goPanic):
			s.panicked = true
		case goToolSignalled.Match(l):
			s.toolKilled = true
		}
	}
	s.afterSignal = !s.overflow && bytes.HasPrefix(l, goSignalPrefix)
	if len(s.head) < headLines && len(bytes.TrimSpace(l)) > 0 {
		s.head = append(s.head, append([]byte(nil), l...))
	}
	s.line = s.line[:0]
	s.overflow = false
}

// noteFailing keeps the name of the top-level test that l says failed.
func (s *outputScanner) noteFailing(l []byte) {
	name, ok := bytes.CutPrefix(l, goFailedTopTest)
	if !ok || len(s.failing)+len(s.killedBy) >= maxKilledBy {
		return
	}
	name, _, _ = bytes.Cut(name, []byte(" ("))
	s.failing = append(s.failing, string(name))
}

// nameFailing qualifies the failed tests kept so far with the package that
// go's FAIL line l names.
func (s *outputScanner) nameFailing(l []byte) {
	pkg := string(bytes.Split(l, []byte{'\t'})[1])
	for _, name := range s.failing {
		s.killedBy = append(s.killedBy, pkg+"."+name)
	}
	s.failing = s.failing[:0]
}

// failedTestsIn names the top-level tests a test binary of pkg, run by
// itself, said failed: it prints no FAIL line naming its package.
func (s *outputScanner) failedTestsIn(pkg string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.failing))
	for _, name := range s.failing {
		names = append(names, pkg+"."+name)
	}

	return names
}

// failedTests names the top-level tests that failed, as "<import path>.<test
// name>", in the order go reported them.
func (s *outputScanner) failedTests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]string(nil), s.killedBy...)
}

// sawFailedTestRun reports whether go said a test binary it ran failed.
func (s *outputScanner) sawFailedTestRun() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.failedRun
}

// sawRunTimeout reports whether a test binary said its tests ran past -timeout.
func (s *outputScanner) sawRunTimeout() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.runTimedOut
}

// sawBadMutantID reports whether a schema binary refused its mutant ID.
func (s *outputScanner) sawBadMutantID() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.badMutantID
}

// sawReached reports whether a schema binary said that it reached its mutant
// but could not record it.
func (s *outputScanner) sawReached() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.reached
}

// sawFailedTest reports whether a test binary said one of its tests failed.
func (s *outputScanner) sawFailedTest() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.failedTest
}

// sawPanic reports whether a test binary panicked, other than at its
// -timeout or on a refused mutant ID.
func (s *outputScanner) sawPanic() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.panicked
}

// sawBuildFailure reports whether go said a package did not compile.
func (s *outputScanner) sawBuildFailure() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.buildFailed
}

// sawSignalledBuildTool reports whether go said a build tool was terminated by
// a signal. The build then fails for the machine, not for the mutant.
func (s *outputScanner) sawSignalledBuildTool() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.toolKilled
}

// sawSignalledTestBinary reports whether go said a test binary it ran was
// terminated by a signal. go exits 1 for that too, so it is no kill.
func (s *outputScanner) sawSignalledTestBinary() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.signalled
}

// outputHead is the first headLines non-blank lines of the output, counting an
// unfinished last line, for the log of a run with no verdict. Lines after the
// first are indented on lines of their own.
func (s *outputScanner) outputHead() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	lines := s.head
	if len(lines) < headLines && len(bytes.TrimSpace(s.line)) > 0 {
		lines = append(lines[:len(lines):len(lines)], s.line)
	}
	if len(lines) == 0 {
		return "(no output)"
	}

	return string(bytes.Join(lines, []byte("\n\t")))
}
