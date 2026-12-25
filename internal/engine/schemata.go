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
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/procgroup"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// schemaBackstopGrace is how far past -test.timeout a schema binary's run is
// killed. The binary is already built, so only its run needs bounding; the
// grace lets the binary's own timeout fire first and say so.
const schemaBackstopGrace = 5 * time.Second

// binaryWaitDelay bounds how long a schema binary that ended may hold its
// output open through a child it started.
const binaryWaitDelay = 2 * time.Second

// prepareFunc has the signature of schemata.Prepare, which the tests replace.
type prepareFunc func(ctx context.Context, mod gomodule.GoModule, workDir, tags string, runnable []mutator.Mutator,
	testPkgs func(pkg string) []string, allowance, buildTimeout time.Duration, nullRun schemata.NullRunFunc,
) (schemata.Plan, error)

// newExecutorFunc makes the executor of one mutant.
type newExecutorFunc = func(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor

// schemaDealer is an ExecutorDealer that can run mutants against a schema
// build, which needs every mutant of the run before any of them runs.
type schemaDealer interface {
	schemataOn() bool
	schemaExecutors(ctx context.Context, all []mutator.Mutator) newExecutorFunc
	// schemaSummary is the line that ends the run's log: how its mutants
	// were tested. Empty when nothing was built.
	schemaSummary() string
}

func (m *MutantExecutorDealer) schemataOn() bool {
	return m.schemata
}

// schemaExecutors builds the run's RUNNABLE mutants into one schema build and
// returns the executors that judge them: a mutant placed in the build runs
// against its test binaries, and every other mutant goes through go test, as
// without --schemata.
func (m *MutantExecutorDealer) schemaExecutors(ctx context.Context, all []mutator.Mutator) newExecutorFunc {
	var runnable []mutator.Mutator
	for _, mut := range all {
		if mut.Status() == mutator.Runnable {
			runnable = append(runnable, mut)
		}
	}
	switch {
	case len(runnable) == 0:
		return m.NewExecutor
	case m.dryRun:
		log.Infoln("schemata has no effect in a dry run: nothing is built")

		return m.NewExecutor
	case m.integrationMode:
		log.Infoln("schemata has no effect in integration mode: every mutant runs the whole module")

		return m.NewExecutor
	}
	tally := &schemaTally{paths: map[mutator.Mutator]schemaPath{}}
	m.tally = tally
	goTest := func(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
		tally.record(mut, pathGoTest)

		return m.NewExecutor(mut, outCh, wg)
	}
	root, err := filepath.Abs(m.mod.Root)
	var workDir string
	if err == nil {
		workDir, err = os.MkdirTemp(m.wdDealer.WorkDir(), "schemata-*")
	}
	if err == nil {
		workDir, err = filepath.Abs(workDir)
	}
	if err == nil {
		// The overlay file goes in a directory under workDir whose name
		// has no space or quote, so workDir decides whether GOFLAGS can
		// name it.
		_, err = overlayFlag(workDir)
	}
	if err == nil {
		m.testFlags, err = goTestFlags(root)
	}
	if err != nil {
		log.Errorf("schemata: %v; every mutant runs through go test\n", err)

		return goTest
	}
	// The binaries run in package directories, where a relative root
	// (`gremlins unleash ./pkg`) would mean something else.
	mod := m.mod
	mod.Root = root
	targets := m.schemaTargets(mod, runnable)
	plan, err := m.prepare(ctx, mod, workDir, m.buildTags, runnable, targets.testPkgs, m.compileAllowance, m.schemataBuildTimeout,
		m.schemaNullRun(ctx, targets))
	if err != nil {
		// Only the run ending stops Prepare early; the executors see it too.
		return goTest
	}

	ids := make(map[mutator.Mutator]int, len(plan.Placed))
	for _, p := range plan.Placed {
		ids[p.Mutator] = p.ID
	}
	build := &plan.Build

	return func(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
		legacy, _ := m.NewExecutor(mut, outCh, wg).(*mutantExecutor)
		if id, ok := ids[mut]; ok {
			return &schemaExecutor{legacy: legacy, build: build, root: root, id: id, tally: tally, testFlags: m.testFlags}
		}
		// Netted, for whatever reason -- a red null run included: the
		// coverage run saw the tests pass, so the schema build is what
		// differs -- the mutant runs once on the default runner.
		tally.record(mut, pathGoTest)

		return legacy
	}
}

func (m *MutantExecutorDealer) schemaSummary() string {
	return m.tally.summary()
}

// schemaPath is how a --schemata run tested one mutant.
type schemaPath int

const (
	// pathSchema ran the mutant against the schema build.
	pathSchema schemaPath = iota
	// pathGoTest fell back to go test, one build for the mutant.
	pathGoTest
)

// schemaTally records how each mutant of a --schemata run was tested; a
// retry's path replaces the first run's.
type schemaTally struct {
	paths map[mutator.Mutator]schemaPath
	mu    sync.Mutex
}

// record notes the path of mut, if it is to be tested.
func (t *schemaTally) record(mut mutator.Mutator, p schemaPath) {
	if t == nil || !testable(mut.Status()) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paths[mut] = p
}

// summary counts the mutants of each path, or is empty without a tally.
func (t *schemaTally) summary() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	counts := map[schemaPath]int{}
	for _, p := range t.paths {
		counts[p]++
	}

	return fmt.Sprintf("Schemata: %d mutant(s) ran against the schema build, %d fell back to one build each",
		counts[pathSchema], counts[pathGoTest])
}

// testable reports whether a mutant with status s is about to be tested: a
// first run, or the retry of one that timed out.
func testable(s mutator.Status) bool {
	return s == mutator.Runnable || s == mutator.TimedOut || s == mutator.RunTimedOut
}

// schemaTargets is what the executors of a run's mutants will select,
// gathered before any of them runs, so that Prepare builds and null-checks
// exactly that.
type schemaTargets struct {
	// pkgs maps a mutated package to the packages its mutants select.
	pkgs map[string][]string
	// tests maps a selected package to the tests its mutants run there; nil
	// when one of them runs the whole suite.
	tests map[string][]string
	// dirs maps a selected package's directory to the package.
	dirs map[string]string
}

// schemaTargets gathers what the executors of runnable will select, from the
// same selection their selectTests makes.
func (m *MutantExecutorDealer) schemaTargets(mod gomodule.GoModule, runnable []mutator.Mutator) schemaTargets {
	t := schemaTargets{pkgs: map[string][]string{}, tests: map[string][]string{}, dirs: map[string]string{}}
	whole := map[string]bool{}
	for _, mut := range runnable {
		ex, _ := m.NewExecutor(mut, nil, nil).(*mutantExecutor)
		run, _ := ex.selection(mut.Pkg())
		t.pkgs[mut.Pkg()] = append(t.pkgs[mut.Pkg()], run.pkgs...)
		for _, p := range run.pkgs {
			if len(run.tests) == 0 {
				whole[p] = true
			}
			t.tests[p] = append(t.tests[p], run.tests...)
		}
	}
	for pkg, pkgs := range t.pkgs {
		slices.Sort(pkgs)
		t.pkgs[pkg] = slices.Compact(pkgs)
	}
	for pkg, tests := range t.tests {
		if whole[pkg] {
			t.tests[pkg] = nil
		} else {
			slices.Sort(tests)
			t.tests[pkg] = slices.Compact(tests)
		}
		if dir, ok := mod.PackageDir(pkg); ok {
			t.dirs[filepath.Clean(dir)] = pkg
		}
	}

	return t
}

// testPkgs is the packages the mutants of pkg select: Prepare's testPkgs.
func (t schemaTargets) testPkgs(pkg string) []string {
	return t.pkgs[pkg]
}

// runTimeout is the -test.timeout of a schema binary running tests of pkg: the
// one the per-mutant runner gives a run of them.
func (m *mutantExecutor) runTimeout(pkg string, tests []string) time.Duration {
	timeout, _ := m.timeout(testRun{pkgs: []string{pkg}, tests: tests})

	return timeout
}

// schemaNullRun is Prepare's null run: each binary runs, with no mutant
// switched on, the tests targets selects in its package, in the package's
// directory, with the overlay, flags and bounds a mutant's run gets.
func (m *MutantExecutorDealer) schemaNullRun(ctx context.Context, targets schemaTargets) schemata.NullRunFunc {
	// A mutant's first run's bounds: the null run must fit them.
	pkgTimeouts, floor := m.pkgTimeouts, m.pkgFloor
	if m.shortFirstRuns {
		pkgTimeouts, floor = m.firstTimeouts, m.firstFloor
	}
	ex := mutantExecutor{pkgTimeouts: pkgTimeouts, testExecutionTime: m.testExecutionTime, testMap: m.testMap, rule: m.rule, floor: floor}

	return func(b *schemata.Build, bin, pkgDir string) error {
		pkg := targets.dirs[filepath.Clean(pkgDir)]
		// The bound of a mutant's run of the same tests, so that a pass
		// shows the binary fits it.
		timeout := ex.runTimeout(pkg, targets.tests[pkg])
		runCtx, cancel := context.WithTimeout(ctx, timeout+schemaBackstopGrace)
		defer cancel()
		cmd := m.execContext(runCtx, bin, testBinaryArgs(m.testFlags, timeout, m.testCPU, targets.tests[pkg])...)
		cmd.Dir = pkgDir
		cmd.Env = binaryEnv(m.wdDealer.WorkDir(), pkgDir, b.Overlay)
		out := &outputScanner{}
		cmd.Stdout = out
		cmd.Stderr = out
		cmd.WaitDelay = binaryWaitDelay
		procgroup.Setup(cmd)

		used, err := run(runCtx, cmd, m.testMemoryLimit)
		switch {
		case used > 0:
			return fmt.Errorf("%s in %s: %w: ended by --test-memory-limit: it used %d MiB of %d MiB",
				filepath.Base(bin), pkgDir, schemata.ErrNoNullRun, used>>20, m.testMemoryLimit>>20)
		case err == nil:
			return nil
		case errors.Is(runCtx.Err(), context.DeadlineExceeded), out.sawRunTimeout() && !out.sawFailedTest():
			// Slow, not red: the mutants still get the per-mutant path.
			return fmt.Errorf("%s in %s: %w: no verdict within %s", filepath.Base(bin), pkgDir, schemata.ErrNoNullRun, timeout)
		case cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 0:
			// exec.ErrWaitDelay: the binary passed, a child held its output.
			return nil
		case !out.sawFailedTest() && !out.sawPanic():
			// A crash, a signal or a binary that never started says nothing
			// about the tests: only a failing test or a panic is red.
			return fmt.Errorf("%s in %s: %w: %w; its output began: %s", filepath.Base(bin), pkgDir, schemata.ErrNoNullRun, err, out.outputHead())
		}

		return fmt.Errorf("%s in %s: %w; its output began: %s", filepath.Base(bin), pkgDir, err, out.outputHead())
	}
}

// binaryEnv is the environment of a schema binary run in dir with no mutant
// switched on: GOTMPDIR and PWD as a mutant's go test gets them, and the
// overlay in GOFLAGS, so that a test running the go command builds what the
// binary was built from.
func binaryEnv(workDir, dir, overlay string) []string {
	flag, _ := overlayFlag(overlay) // checked before any binary runs
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GREMLINS_MUTANT=") || strings.HasPrefix(kv, "GREMLINS_REACHED=")
	})

	return append(env,
		"GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" "+flag+" "+strings.Join(schemata.NoCoverage(), " ")),
		"GOTMPDIR="+workDir,
		"PWD="+dir,
	)
}

// goFlagsEntry is one flag of GOFLAGS, as the go command splits it: quotes
// hold a whole flag, and nothing inside them is escaped.
var goFlagsEntry = regexp.MustCompile(`'([^']*)'|"([^"]*)"|([^ \t\r\n]+)`)

// passedTestFlags are the flags go test passes on to the test binary that
// change which tests it runs, or how. The others set what the per-mutant runner
// always sets itself, only change the output or write profiles. -fuzz is left
// out too: go test builds another binary for it.
var passedTestFlags = []string{"bench", "benchtime", "cpu", "parallel", "run", "short", "shuffle", "skip", "v"}

// goTestFlags reads, for the module at root, the GOFLAGS that a schema test
// binary needs to run its tests as go test would, in their -test. form. It asks
// the go command, since go env -w can set GOFLAGS too.
func goTestFlags(root string) ([]string, error) {
	cmd := exec.Command("go", "env", "GOFLAGS")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("cannot read GOFLAGS: %w", err)
	}
	var flags []string
	for _, m := range goFlagsEntry.FindAllStringSubmatch(string(out), -1) {
		// The go command takes -short, --short and -test.short.
		flag := strings.TrimPrefix(strings.TrimLeft(m[1]+m[2]+m[3], "-"), "test.")
		if name, _, _ := strings.Cut(flag, "="); slices.Contains(passedTestFlags, name) {
			flags = append(flags, "-test."+flag)
		}
	}

	return flags, nil
}

// testBinaryArgs are a schema test binary's flags: the ones the go test of a
// mutant's run passes, in their -test. form, with the -test.paniconexit0 go
// test adds itself. goFlags, the ones from GOFLAGS, come first, as go test puts
// them: the last of two equal flags wins.
func testBinaryArgs(goFlags []string, timeout time.Duration, cpu int, tests []string) []string {
	args := slices.Concat(goFlags, []string{"-test.count=1", "-test.timeout", timeout.String(), "-test.failfast", "-test.paniconexit0"})
	if len(tests) > 0 {
		args = append(args, "-test.run", "^("+strings.Join(tests, "|")+")$")
	}
	if cpu != 0 {
		args = append(args, "-test.cpu", strconv.Itoa(cpu))
	}

	return args
}

// overlayFlag is the -overlay flag naming path, quoted as the go command
// splits GOFLAGS (go 1.21, the oldest a schema build takes, and later): bare
// without spaces or quotes, otherwise in the quote path does not hold.
func overlayFlag(path string) (string, error) {
	flag := "-overlay=" + path
	if !strings.ContainsAny(flag, " \t\n\r'\"") {
		return flag, nil
	}
	switch {
	case !strings.Contains(flag, "'"):
		return "'" + flag + "'", nil
	case !strings.Contains(flag, `"`):
		return `"` + flag + `"`, nil
	}

	return "", fmt.Errorf("overlay path %q holds both quotes and cannot go in GOFLAGS", path)
}
