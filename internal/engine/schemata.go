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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
// against its test binaries, one whose selected tests fail with no mutant
// switched on is ERRORED, and every other mutant goes through go test, as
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
	if err != nil {
		log.Errorf("schemata: %v; every mutant runs through go test\n", err)

		return goTest
	}
	// The binaries run in package directories, where a relative root
	// (`gremlins unleash ./pkg`) would mean something else.
	mod := m.mod
	mod.Root = root
	targets := m.schemaTargets(mod, runnable)
	overlays := &overlayCache{}
	plan, err := m.prepare(ctx, mod, workDir, m.buildTags, runnable, targets.testPkgs, m.compileAllowance, m.schemataBuildTimeout,
		m.schemaNullRun(ctx, root, workDir, overlays, targets))
	if err != nil {
		// Only the run ending stops Prepare early; the executors see it too.
		return goTest
	}

	ids := make(map[mutator.Mutator]int, len(plan.Placed))
	for _, p := range plan.Placed {
		ids[p.Mutator] = p.ID
	}
	red := map[mutator.Mutator]string{}
	for _, e := range plan.Netted {
		if e.Red != "" {
			red[e.Mutator] = e.Red
		}
	}
	build := &plan.Build

	return func(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
		legacy, _ := m.NewExecutor(mut, outCh, wg).(*mutantExecutor)
		if id, ok := ids[mut]; ok {
			return &schemaExecutor{legacy: legacy, build: build, overlays: overlays, root: root, id: id, tally: tally}
		}
		// A failing test would "kill" the mutant on the per-mutant path. A
		// mutant netted for another mutant's selection of the red package
		// selects only packages that passed.
		if pkg, ok := red[mut]; ok {
			if sel, _ := legacy.selection(mut.Pkg()); slices.Contains(sel.pkgs, pkg) {
				tally.record(mut, pathRed)

				return erroredExecutor{legacy}
			}
		}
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
	// pathRed booked the mutant ERRORED: tests it selects fail without it.
	pathRed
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
	line := fmt.Sprintf("Schemata: %d mutant(s) ran against the schema build, %d fell back to one build each",
		counts[pathSchema], counts[pathGoTest])
	if n := counts[pathRed]; n > 0 {
		line += fmt.Sprintf(", %d ERRORED by tests that fail without a mutant", n)
	}

	return line
}

// testable reports whether a mutant with status s is about to be tested: a
// first run, or the retry of one that timed out.
func testable(s mutator.Status) bool {
	return s == mutator.Runnable || s == mutator.TimedOut || s == mutator.RunTimedOut
}

// erroredExecutor records its mutant as ERRORED without running anything:
// tests of a package it selects fail with no mutant switched on.
type erroredExecutor struct {
	*mutantExecutor
}

func (e erroredExecutor) Start(_ *workerpool.Worker) {
	defer e.wg.Done()
	e.mutant.SetStatus(mutator.Errored)
	e.outCh <- e.mutant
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

// packageTimeout bounds one run of pkg's test binary: its own timeout when it
// has one, otherwise the whole run's.
func (m *mutantExecutor) packageTimeout(pkg string) time.Duration {
	if d := m.pkgTimeouts[pkg]; d > 0 {
		return d
	}

	return m.testExecutionTime
}

// runTimeout is the -test.timeout of a schema binary running tests of pkg:
// the package's timeout, narrowed to the selected tests' time as the default
// runner narrows it.
func (m *mutantExecutor) runTimeout(pkg string, tests []string) time.Duration {
	return m.selectedTimeout(pkg, tests, m.packageTimeout(pkg))
}

// schemaNullRun is Prepare's null run: each binary runs, with no mutant
// switched on, the tests targets selects in its package, in the package's
// directory, with the overlay, flags and bounds a mutant's run gets.
func (m *MutantExecutorDealer) schemaNullRun(ctx context.Context, root, workDir string, overlays *overlayCache,
	targets schemaTargets,
) schemata.NullRunFunc {
	ex := mutantExecutor{pkgTimeouts: m.pkgTimeouts, testExecutionTime: m.testExecutionTime}

	return func(b *schemata.Build, bin, pkgDir string) error {
		overlay, err := overlays.get(b, root, workDir)
		if err != nil {
			return fmt.Errorf("%s in %s: %w: %w", filepath.Base(bin), pkgDir, schemata.ErrNoNullRun, err)
		}
		pkg := targets.dirs[filepath.Clean(pkgDir)]
		timeout := ex.packageTimeout(pkg)
		runCtx, cancel := context.WithTimeout(ctx, timeout+schemaBackstopGrace)
		defer cancel()
		cmd := m.execContext(runCtx, bin, testBinaryArgs(timeout, m.testCPU, targets.tests[pkg])...)
		cmd.Dir = pkgDir
		cmd.Env = binaryEnv(m.wdDealer.WorkDir(), pkgDir, overlay)
		out := &outputScanner{}
		cmd.Stdout = out
		cmd.Stderr = out
		cmd.WaitDelay = 2 * time.Second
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
		}

		return fmt.Errorf("%s in %s: %w; its output began: %s", filepath.Base(bin), pkgDir, err, out.outputHead())
	}
}

// binaryEnv is the environment of a schema binary run in dir with no mutant
// switched on: GOTMPDIR and PWD as a mutant's go test gets them, and the
// overlay in GOFLAGS, so that a test running the go command builds what the
// binary was built from.
func binaryEnv(workDir, dir, overlay string) []string {
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GREMLINS_MUTANT=")
	})

	return append(env,
		"GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -overlay="+overlay),
		"GOTMPDIR="+workDir,
		"PWD="+dir,
	)
}

// testBinaryArgs are a schema test binary's flags: the ones the go test of a
// mutant's run passes, in their -test. form, with the -test.paniconexit0 go
// test adds itself.
func testBinaryArgs(timeout time.Duration, cpu int, tests []string) []string {
	args := []string{"-test.count=1", "-test.timeout", timeout.String(), "-test.failfast", "-test.paniconexit0"}
	if len(tests) > 0 {
		args = append(args, "-test.run", "^("+strings.Join(tests, "|")+")$")
	}
	if cpu != 0 {
		args = append(args, "-test.cpu", strconv.Itoa(cpu))
	}

	return args
}

// overlayCache holds the overlay file of a schema build, written once.
type overlayCache struct {
	err  error
	path string
	mu   sync.Mutex
	done bool
}

// get returns the overlay file that points each rewritten file of build, under
// root and under build.Dir, at the build's copy of it, writing it into tmpDir
// the first time. A failure is returned again, not retried.
func (c *overlayCache) get(build *schemata.Build, root, tmpDir string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.done {
		c.path, c.err = writeOverlayFile(build, root, tmpDir)
		c.done = true
	}

	return c.path, c.err
}

// writeOverlayFile writes the overlay file of build into tmpDir. build.Dir is
// in it because the binaries were built there: runtime.Caller in a test names
// a file under it. Both are normally the module root.
func writeOverlayFile(build *schemata.Build, root, tmpDir string) (string, error) {
	replace := make(map[string]string, 2*len(build.Rewritten))
	for _, rel := range build.Rewritten {
		replace[filepath.Join(root, rel)] = filepath.Join(build.Src, rel)
		replace[filepath.Join(build.Dir, rel)] = filepath.Join(build.Src, rel)
	}
	// A map of strings always encodes.
	data, _ := json.Marshal(struct{ Replace map[string]string }{replace}) //nolint:errchkjson // see above
	path := filepath.Join(tmpDir, "overlay.json")
	// GOFLAGS is split on spaces and has no quoting.
	if strings.ContainsAny(path, " \t\n") {
		return "", fmt.Errorf("overlay path %q has whitespace and cannot go in GOFLAGS", path)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("overlay: %w", err)
	}

	return path, nil
}
