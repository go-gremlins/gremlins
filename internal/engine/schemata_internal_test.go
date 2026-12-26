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
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine/workdir"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestQueuePopReturnsAWaitingMutantWhileTheWalkGoesOn comes first in the
// package's tests: a pop that hangs would hang every later test that runs
// the engine, and this one bounds its wait.
func TestQueuePopReturnsAWaitingMutantWhileTheWalkGoesOn(t *testing.T) {
	q := &mutantQueue{cond: sync.NewCond(&sync.Mutex{})}
	q.push(schemaTestMutant(t))
	got := make(chan bool, 1)
	go func() {
		_, more := q.pop()
		got <- more
	}()
	// Bounded, so that a pop that waits for the walk to end fails here
	// instead of hanging the test.
	select {
	case more := <-got:
		if !more {
			t.Error("pop reported the queue closed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pop waited for the walk to end with a mutant ready")
	}
	q.close()
}

// schemaFakeEnv tells the test binary, run as a fake schema binary, what to
// do: see TestSchemaFakeBinary.
const schemaFakeEnv = "GREMLINS_SCHEMA_FAKE"

// TestSchemaFakeBinary is the fake schema test binary the tests below run,
// doing what schemaFakeEnv says: pass or fail, print go test's timeout
// marker, or kill itself. A mode ending in -if-mutant applies only to mutant 7
// (and, when asked, with the build's overlay or in package b); otherwise the
// binary passes. It reports mutant 7 reached, unless the mode has -unreached,
// or -unreached-in-b and the package is b. With -unrecorded it says that it
// could not record that; with -same too, that it could not add a difference to
// the file it made. The mutant makes a difference there, unless the mode
// has -same, or -same-in-b and the package is b.
func TestSchemaFakeBinary(_ *testing.T) {
	mode := os.Getenv(schemaFakeEnv)
	if mode == "" {
		return
	}
	overlayOK := os.Getenv("GREMLINS_FAKE_OVERLAY") == "" || strings.HasSuffix(lastOverlay(os.Getenv("GOFLAGS")), "overlay.json")
	wd, _ := os.Getwd()
	note := []byte("differs")
	if strings.Contains(mode, "-same") && (!strings.Contains(mode, "-same-in-b") || filepath.Base(wd) == "b") {
		note = nil
	}
	mode = strings.Replace(strings.Replace(mode, "-same-in-b", "", 1), "-same", "", 1)
	unreached := strings.Contains(mode, "-unreached") && (!strings.Contains(mode, "-unreached-in-b") || filepath.Base(wd) == "b")
	mode = strings.Replace(strings.Replace(mode, "-unreached-in-b", "", 1), "-unreached", "", 1)
	if strings.Contains(mode, "-unrecorded") {
		_, _ = fmt.Fprintln(os.Stderr, schemata.ReachNotRecorded+"open reached: no such file or directory")
		mode, unreached = strings.Replace(mode, "-unrecorded", "", 1), note != nil
	}
	if reach := os.Getenv("GREMLINS_REACHED"); reach != "" && !unreached && os.Getenv("GREMLINS_MUTANT") == "7" {
		_ = os.WriteFile(reach, note, 0o600) //nolint:gosec // G703: the reach file the test named
	}
	inB := !strings.Contains(mode, "-in-b") || filepath.Base(wd) == "b"
	mode = strings.Replace(mode, "-in-b", "", 1)
	if strings.HasSuffix(mode, "-if-mutant") && (os.Getenv("GREMLINS_MUTANT") != "7" || !overlayOK || !inB) {
		os.Exit(0)
	}
	switch strings.TrimSuffix(mode, "-if-mutant") {
	case "pass":
		os.Exit(0)
	case "fail":
		_, _ = fmt.Fprintln(os.Stdout, "--- FAIL: TestX (0.00s)")
		os.Exit(1)
	case "timeout":
		_, _ = fmt.Fprintln(os.Stdout, "panic: test timed out after 1s")
		os.Exit(2)
	case "panic":
		_, _ = fmt.Fprintln(os.Stderr, "panic: boom")
		os.Exit(2)
	case "badid":
		// What the schema's init prints for a GREMLINS_MUTANT it refuses.
		_, _ = fmt.Fprintln(os.Stderr, "panic: "+schemata.BadMutantPanic+`"x" is not a mutant ID`)
		os.Exit(2)
	case "orphan":
		// Leaves a child holding the output open, and passes.
		child := exec.Command(os.Args[0], "-test.run=^TestSchemaFakeBinary$") //nolint:gosec // the test binary itself
		child.Env = append(os.Environ(), schemaFakeEnv+"=sleep")
		child.Stdout = os.Stdout
		_ = child.Start()
		os.Exit(0)
	case "sleep":
		// Past the backstop, and short enough that a run nothing ends fails
		// its test before the test's own timeout.
		time.Sleep(20 * time.Second)
		os.Exit(0)
	case "signal":
		p, _ := os.FindProcess(os.Getpid())
		_ = p.Kill()
		time.Sleep(time.Minute)
	}
	os.Exit(3)
}

// lastOverlay is the overlay the go command uses from flags: the last one, so
// that an overlay inherited from the environment doesn't count.
func lastOverlay(flags string) string {
	var path string
	for f := range strings.FieldsSeq(flags) {
		if v, ok := strings.CutPrefix(f, "-overlay="); ok {
			path = v
		}
	}

	return path
}

// fakeSchemaBinary runs the test binary as the schema binary, recording the
// command line it was asked for and where.
type fakeSchemaBinary struct {
	mu   sync.Mutex
	args [][]string
	// left is how long each run had before its context's deadline.
	left []time.Duration
}

func (f *fakeSchemaBinary) execContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	f.mu.Lock()
	f.args = append(f.args, append([]string{name}, args...))
	if d, ok := ctx.Deadline(); ok {
		f.left = append(f.left, time.Until(d))
	}
	f.mu.Unlock()

	return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSchemaFakeBinary$") //nolint:gosec // the test binary itself
}

// setFake makes every fake binary run behave as mode.
func setFake(t *testing.T, mode string) {
	t.Helper()
	t.Setenv(schemaFakeEnv, mode)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	// Without it a coverage binary adds a warning to the fake's output.
	t.Setenv("GOCOVERDIR", t.TempDir())
}

// schemaTestMutant is a RUNNABLE mutant at the > of a one-line package.
func schemaTestMutant(t *testing.T) *TokenMutator {
	t.Helper()
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, "a.go", "package a\n\nfunc F(a, b int) bool { return a > b }\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	var be *ast.BinaryExpr
	ast.Inspect(f, func(n ast.Node) bool {
		if b, ok := n.(*ast.BinaryExpr); ok {
			be = b
		}

		return be == nil
	})
	n, _ := NewTokenNode(be)
	m := NewTokenMutant("example.com/a", set, f, n)
	m.SetType(mutator.ConditionalsBoundary)
	m.SetStatus(mutator.Runnable)

	return m
}

// newTestSchemaExecutor is a schema executor for a mutant of example.com/a,
// whose binaries the fake runs.
func newTestSchemaExecutor(t *testing.T, fake *fakeSchemaBinary) (*schemaExecutor, chan mutator.Mutator) {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	outCh := make(chan mutator.Mutator, 1)
	wg := &sync.WaitGroup{}
	wg.Add(1)
	legacy := &mutantExecutor{
		runCtx:            t.Context(),
		mutant:            schemaTestMutant(t),
		outCh:             outCh,
		wg:                wg,
		wdDealer:          workdir.NewCachedDealer(t.TempDir()),
		execContext:       fake.execContext,
		module:            gomodule.GoModule{Name: "example.com", Root: root},
		testExecutionTime: 3 * time.Second,
		progress:          noProgress{},
	}
	build := &schemata.Build{
		Dir: root, Src: t.TempDir(), Rewritten: []string{"a/a.go"},
		Binaries: map[string]string{"example.com/a": "a.test"}, NoTests: map[string]bool{"example.com/empty": true},
		Overlay: filepath.Join(t.TempDir(), "overlay.json"),
	}

	return &schemaExecutor{legacy: legacy, build: build, root: root, id: 7}, outCh
}

func TestSchemaRunVerdicts(t *testing.T) {
	testCases := map[string]struct {
		mode   string
		want   mutator.Status
		reason mutator.Reason
	}{
		"a pass lived":                                    {mode: "pass", want: mutator.Lived},
		"a failure with the mutant on killed":             {mode: "fail-if-mutant", want: mutator.Killed},
		"the binary's own timeout is RUN TIMED OUT":       {mode: "timeout", want: mutator.RunTimedOut, reason: mutator.ReasonTimeout},
		"an exit code no test gives is still a kill":      {mode: "other", want: mutator.Killed},
		"a binary ended by a signal reached no verdict":   {mode: "signal", want: mutator.Errored, reason: mutator.ReasonSignal},
		"a pass whose child holds the output still lived": {mode: "orphan", want: mutator.Lived},
		"a refused mutant ID is no kill":                  {mode: "badid", want: mutator.Errored, reason: mutator.ReasonStartFailed},
		"a pass that never reached it is NOT COVERED":     {mode: "pass-unreached", want: mutator.NotCovered, reason: mutator.ReasonNotReached},
		"a failure that never reached it is no kill":      {mode: "fail-unreached", want: mutator.Errored, reason: mutator.ReasonNotReached},
		"a pass where it made no difference lived":        {mode: "pass-same", want: mutator.Lived, reason: mutator.ReasonNoDifference},
		"a difference it could not record is one":         {mode: "pass-same-unrecorded", want: mutator.Lived},
		"a failure where it made none is still a kill":    {mode: "fail-same", want: mutator.Killed},
		"a pass that could not record its reach lived":    {mode: "pass-unrecorded", want: mutator.Lived},
		"a failure that could not record it is a kill":    {mode: "fail-unrecorded", want: mutator.Killed},
		"a timeout that never reached it is a timeout":    {mode: "timeout-unreached", want: mutator.RunTimedOut, reason: mutator.ReasonTimeout},
		"a refused mutant ID is refused without reach":    {mode: "badid-unreached", want: mutator.Errored, reason: mutator.ReasonStartFailed},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			if tc.mode == "signal" && runtime.GOOS == "windows" {
				t.Skip("a killed process exits 1 on Windows")
			}
			setFake(t, tc.mode)
			fake := &fakeSchemaBinary{}
			s, _ := newTestSchemaExecutor(t, fake)
			got := s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
			if got.status != tc.want || got.outcome.Reason != tc.reason {
				t.Errorf("got %s (reason %q), want %s (reason %q)", got.status, got.outcome.Reason, tc.want, tc.reason)
			}
		})
	}
}

func TestSchemaRunOfABinaryThatCannotStartHasNoVerdict(t *testing.T) {
	setFake(t, "pass")
	s, _ := newTestSchemaExecutor(t, &fakeSchemaBinary{})
	missing := filepath.Join(t.TempDir(), "missing")
	got := s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: missing})
	if got.status != mutator.Errored || got.outcome.Reason != mutator.ReasonStartFailed {
		t.Errorf("got %s (reason %q), want ERRORED for a run that did not start", got.status, got.outcome.Reason)
	}
}

func TestSchemaRunNamesTheTestsThatFailedWithoutReachingTheMutant(t *testing.T) {
	var out, eOut bytes.Buffer
	log.Init(&out, &eOut)
	defer log.Reset()
	for mode, want := range map[string]string{"fail-unreached": "example.com/a.TestX", "panic-unreached": "panic: boom"} {
		eOut.Reset()
		setFake(t, mode)
		s, _ := newTestSchemaExecutor(t, &fakeSchemaBinary{})
		got := s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
		if got.outcome.Detail != want || s.legacy.mutant.KilledBy() != nil {
			t.Errorf("%s: detail %q, killed by %q; want %q and no kill", mode, got.outcome.Detail, s.legacy.mutant.KilledBy(), want)
		}
		if line := "failed without reaching the mutant: " + want; !strings.Contains(eOut.String(), line) {
			t.Errorf("%s: log lacks %q:\n%s", mode, line, eOut.String())
		}
	}
}

func TestSchemaRunLeavesNoReachFile(t *testing.T) {
	setFake(t, "pass")
	s, _ := newTestSchemaExecutor(t, &fakeSchemaBinary{})
	s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
	if left, err := os.ReadDir(s.legacy.wdDealer.WorkDir()); err != nil || len(left) != 0 {
		t.Errorf("the run left %v (%v)", left, err)
	}
}

func TestSchemaRunWithoutAPlaceForItsReachFileHasNoVerdict(t *testing.T) {
	setFake(t, "pass")
	fake := &fakeSchemaBinary{}
	s, _ := newTestSchemaExecutor(t, fake)
	if err := os.RemoveAll(s.legacy.wdDealer.WorkDir()); err != nil {
		t.Fatal(err)
	}
	got := s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
	if got.status != mutator.Errored || got.outcome.Reason != mutator.ReasonStartFailed || len(fake.args) != 0 {
		t.Errorf("got %s (reason %q) after %d runs, want ERRORED before any", got.status, got.outcome.Reason, len(fake.args))
	}
}

func TestRunTimeout(t *testing.T) {
	m := &mutantExecutor{
		testExecutionTime: time.Hour,
		pkgTimeouts:       map[string]time.Duration{"a": time.Minute, "none": 0},
		testMap:           timedMap{took: 10 * time.Second},
		rule:              timeoutRule{coefficient: 2},
	}
	for _, tc := range []struct {
		pkg   string
		tests []string
		want  time.Duration
	}{
		{pkg: "a", want: time.Minute},
		{pkg: "a", tests: []string{"TestA"}, want: 20 * time.Second},
		{pkg: "none", tests: []string{"TestA"}, want: time.Hour},
		{pkg: "unknown", tests: []string{"TestA"}, want: time.Hour},
	} {
		if got := m.runTimeout(tc.pkg, tc.tests); got != tc.want {
			t.Errorf("%s %v: got %s, want %s", tc.pkg, tc.tests, got, tc.want)
		}
	}
}

// Under --mutant one fixed timeout holds, whatever the map says of the tests.
func TestFixedTimeoutHoldsForSchemaRuns(t *testing.T) {
	d := NewExecutorDealer(t.Context(), gomodule.GoModule{Root: "."}, workdir.NewCachedDealer(t.TempDir()), 0,
		WithTimeout(5*time.Minute), WithTestSelection(timedMap{took: time.Second}))
	ex, _ := d.NewExecutor(schemaTestMutant(t), nil, nil).(*mutantExecutor)
	if got := ex.runTimeout("example.com/a", []string{"TestA"}); got != 5*time.Minute {
		t.Errorf("got %s, want 5m0s", got)
	}
}

func TestSchemaRunOfAnInterruptedRunIsSkipped(t *testing.T) {
	setFake(t, "fail")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s, _ := newTestSchemaExecutor(t, &fakeSchemaBinary{})
	s.legacy.runCtx = ctx
	got := s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
	if got.status != mutator.Skipped {
		t.Errorf("got %s, want SKIPPED", got.status)
	}
}

func TestSchemaRunPassesTheMutantTheOverlayAndTheBounds(t *testing.T) {
	setFake(t, "pass")
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GREMLINS_MUTANT", "99")
	fake := &fakeSchemaBinary{}
	s, _ := newTestSchemaExecutor(t, fake)
	s.legacy.pkgTimeouts = map[string]time.Duration{"example.com/a": 2 * time.Second}
	s.legacy.testCPU = 2
	dir := t.TempDir()
	s.runOne("/ov.json", []string{"TestA", "TestB"}, binaryRun{pkg: "example.com/a", bin: "a.test", dir: dir})

	wantArgs := []string{"a.test", "-test.count=1", "-test.timeout", "2s", "-test.failfast", "-test.paniconexit0",
		"-test.run", "^(TestA|TestB)$", "-test.cpu", "2"}
	if !slices.Equal(fake.args[0], wantArgs) {
		t.Errorf("args %q, want %q", fake.args[0], wantArgs)
	}
	if got := binaryEnv("/w", dir, "/ov.json"); !slices.Contains(got, "GOFLAGS=-mod=mod -overlay=/ov.json -coverpkg= -coverprofile= -cover=false") ||
		!slices.Contains(got, "GOTMPDIR=/w") || !slices.Contains(got, "PWD="+dir) || slices.Contains(got, "GREMLINS_MUTANT=99") {
		t.Errorf("binaryEnv kept the inherited mutant or lacks the overlay, GOTMPDIR or PWD: %q", got)
	}
}

func TestBinaryEnvStripsTheInheritedMutant(t *testing.T) {
	t.Setenv("GREMLINS_MUTANT", "3")
	t.Setenv("GREMLINS_REACHED", "/r")
	t.Setenv("GOFLAGS", "")
	env := binaryEnv("/w", "/d", "/o.json")
	// Only the variables a schema binary reads: whoever runs the tests may set
	// others, such as GREMLINS_CACHE_DIR.
	for _, kv := range env {
		if strings.HasPrefix(kv, "GREMLINS_MUTANT=") || strings.HasPrefix(kv, "GREMLINS_REACHED=") {
			t.Errorf("binaryEnv kept %s", kv)
		}
	}
	if !slices.Contains(env, "GOFLAGS=-overlay=/o.json -coverpkg= -coverprofile= -cover=false") {
		t.Errorf("binaryEnv has no overlay GOFLAGS: %q", env)
	}
}

func TestCombineRuns(t *testing.T) {
	// Each run's outcome names its status, so the test can tell whose it got.
	r := func(s mutator.Status) runResult {
		return runResult{status: s, outcome: mutator.Outcome{Reason: mutator.Reason(s.String())}}
	}
	testCases := map[string]struct {
		runs []runResult
		want mutator.Status
	}{
		"no runs":                                     {want: mutator.NotCovered},
		"no run reached the mutant":                   {runs: []runResult{r(mutator.NotCovered), r(mutator.NotCovered)}, want: mutator.NotCovered},
		"one run reached the mutant":                  {runs: []runResult{r(mutator.NotCovered), r(mutator.Lived)}, want: mutator.Lived},
		"every run passed":                            {runs: []runResult{r(mutator.Lived), r(mutator.Lived)}, want: mutator.Lived},
		"no verdict beats a pass":                     {runs: []runResult{r(mutator.Lived), r(mutator.Errored)}, want: mutator.Errored},
		"the backstop beats no verdict":               {runs: []runResult{r(mutator.Errored), r(mutator.TimedOut)}, want: mutator.TimedOut},
		"the binary's own timeout beats the backstop": {runs: []runResult{r(mutator.TimedOut), r(mutator.RunTimedOut)}, want: mutator.RunTimedOut},
		"a kill beats it all":                         {runs: []runResult{r(mutator.RunTimedOut), r(mutator.Errored), r(mutator.Killed), r(mutator.Lived)}, want: mutator.Killed},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got, outcome := combineRuns(tc.runs)
			if got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			// The outcome is the chosen run's own.
			if want := mutator.Reason(got.String()); len(tc.runs) > 0 && outcome.Reason != want {
				t.Errorf("got the outcome %q, want the %s run's", outcome.Reason, got)
			}
		})
	}
}

// deadlineProgress records the deadlines of the test runs it is told of.
type deadlineProgress struct {
	noProgress
	deadlines []time.Duration
}

func (p *deadlineProgress) TestStarted(_ mutator.Mutator, deadline time.Duration) {
	p.deadlines = append(p.deadlines, deadline)
}

func TestSchemaExecutorJudgesThePlacedMutant(t *testing.T) {
	setFake(t, "fail-if-mutant")
	t.Setenv("GREMLINS_FAKE_OVERLAY", "1")
	fake := &fakeSchemaBinary{}
	s, outCh := newTestSchemaExecutor(t, fake)
	progress := &deadlineProgress{}
	s.legacy.progress = progress
	// A selected package without tests has no run.
	s.legacy.dependents = dependentsFunc(func(string) []string { return []string{"example.com/empty"} })
	s.legacy.confirmKills = 1
	s.Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.Killed || !slices.Equal(got.KilledBy(), []string{"example.com/a.TestX"}) {
		t.Errorf("got %s by %q, want KILLED by example.com/a.TestX", got.Status(), got.KilledBy())
	}
	// The run and the one --confirm-kills adds, both of the one binary.
	if len(fake.args) != 2 || fake.args[0][0] != "a.test" || fake.args[1][0] != "a.test" {
		t.Errorf("runs %q, want a.test twice", fake.args)
	}
	// Each run may take its package's timeout and the backstop's grace.
	want := 3*time.Second + schemaBackstopGrace
	if !slices.Equal(progress.deadlines, []time.Duration{want, want}) {
		t.Errorf("deadlines %v, want %s twice", progress.deadlines, want)
	}
	if want := filepath.Join(s.root, s.legacy.module.CallingDir); s.legacy.mutant.Workdir() != want {
		t.Errorf("workdir %s, want %s", s.legacy.mutant.Workdir(), want)
	}
}

// twoPackageExecutor is a schema executor whose mutant selects example.com/a
// and example.com/b, each with a binary.
func twoPackageExecutor(t *testing.T, fake *fakeSchemaBinary) (*schemaExecutor, chan mutator.Mutator) {
	t.Helper()
	s, outCh := newTestSchemaExecutor(t, fake)
	s.build.Binaries["example.com/b"] = "b.test"
	s.legacy.dependents = dependentsFunc(func(string) []string { return []string{"example.com/b"} })
	if err := os.Mkdir(filepath.Join(s.root, "b"), 0o700); err != nil {
		t.Fatal(err)
	}

	return s, outCh
}

func TestSchemaExecutorStopsAtTheFirstKill(t *testing.T) {
	setFake(t, "fail")
	fake := &fakeSchemaBinary{}
	s, outCh := twoPackageExecutor(t, fake)
	progress := &deadlineProgress{}
	s.legacy.progress = progress
	s.Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.Killed || len(fake.args) != 1 {
		t.Errorf("got %s after %d runs, want KILLED after a.test alone", got.Status(), len(fake.args))
	}
	// Room for both packages' runs, though the kill ended it after one.
	if want := 2 * (3*time.Second + schemaBackstopGrace); !slices.Equal(progress.deadlines, []time.Duration{want}) {
		t.Errorf("deadlines %v, want %s", progress.deadlines, want)
	}
}

func TestSchemaExecutorLivesWhenEveryPackagePasses(t *testing.T) {
	setFake(t, "pass")
	fake := &fakeSchemaBinary{}
	s, outCh := twoPackageExecutor(t, fake)
	s.legacy.mutant.SetKilledBy([]string{"example.com/a.TestOld"})
	s.Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.Lived || len(fake.args) != 2 || got.KilledBy() != nil {
		t.Errorf("got %s by %q after %d runs, want LIVED by none after both", got.Status(), got.KilledBy(), len(fake.args))
	}
}

func TestSchemaExecutorLivesWhenOnePackageReachesTheMutant(t *testing.T) {
	for mode, want := range map[string]mutator.Status{"pass-unreached-in-b": mutator.Lived, "pass-unreached": mutator.NotCovered} {
		setFake(t, mode)
		s, outCh := twoPackageExecutor(t, &fakeSchemaBinary{})
		s.Start(workerpool.NewWorker(1, "w"))

		if got := <-outCh; got.Status() != want {
			t.Errorf("%s: got %s, want %s", mode, got.Status(), want)
		}
	}
}

// A difference in one package's run is a difference: only a mutant that made
// none anywhere says so.
func TestSchemaExecutorSaysAMutantMadeNoDifference(t *testing.T) {
	for mode, want := range map[string]mutator.Reason{
		"pass-same-in-b": "", "pass-same": mutator.ReasonNoDifference, "pass-same-unreached-in-b": mutator.ReasonNoDifference,
	} {
		setFake(t, mode)
		s, outCh := twoPackageExecutor(t, &fakeSchemaBinary{})
		s.Start(workerpool.NewWorker(1, "w"))

		if got := <-outCh; got.Status() != mutator.Lived || got.Outcome().Reason != want {
			t.Errorf("%s: got %s (reason %q), want LIVED (reason %q)", mode, got.Status(), got.Outcome().Reason, want)
		}
	}
}

func TestSchemaExecutorRerunWithoutADifferenceIsFlakyForNoReason(t *testing.T) {
	setFake(t, "fail")
	fake := &fakeSchemaBinary{}
	s, outCh := newTestSchemaExecutor(t, fake)
	s.legacy.confirmKills = 1
	s.legacy.execContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if len(fake.args) == 1 {
			t.Setenv(schemaFakeEnv, "pass-same")
		}

		return fake.execContext(ctx, name, args...)
	}
	s.Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.Flaky || got.Outcome().Reason != "" {
		t.Errorf("got %s (reason %q), want FLAKY without one", got.Status(), got.Outcome().Reason)
	}
}

// TestSchemaExecutorRerunThatPassesWithoutReachIsFlaky confirms a kill with a
// rerun that passes and never reaches the mutant: the kill did not repeat.
func TestSchemaExecutorRerunThatPassesWithoutReachIsFlaky(t *testing.T) {
	setFake(t, "fail")
	fake := &fakeSchemaBinary{}
	s, outCh := newTestSchemaExecutor(t, fake)
	s.legacy.confirmKills = 1
	s.legacy.execContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if len(fake.args) == 1 {
			t.Setenv(schemaFakeEnv, "pass-unreached")
		}

		return fake.execContext(ctx, name, args...)
	}
	s.Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.Flaky || len(fake.args) != 2 {
		t.Errorf("got %s after %d runs, want FLAKY after 2", got.Status(), len(fake.args))
	}
}

func TestSchemaExecutorKillsWhenALaterPackageFails(t *testing.T) {
	setFake(t, "fail-in-b-if-mutant")
	fake := &fakeSchemaBinary{}
	s, outCh := twoPackageExecutor(t, fake)
	s.Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.Killed || len(fake.args) != 2 || !slices.Equal(got.KilledBy(), []string{"example.com/b.TestX"}) {
		t.Errorf("got %s by %q after %d runs, want KILLED by example.com/b.TestX", got.Status(), got.KilledBy(), len(fake.args))
	}
}

func TestSchemaExecutorFallsBackToGoTest(t *testing.T) {
	setFake(t, "pass")
	fake := &fakeSchemaBinary{}
	s, outCh := newTestSchemaExecutor(t, fake)
	// No binary was built for a package the mutant selects.
	s.legacy.dependents = dependentsFunc(func(string) []string { return []string{"example.com/b"} })
	s.Start(workerpool.NewWorker(1, "w"))
	s.legacy.wg.Wait()

	// go test's executor then applies the mutant, which this fake module
	// has no source for: it runs nothing either, and says why.
	got := <-outCh
	if got.Status() != mutator.Errored || got.Outcome().Reason != mutator.ReasonApplyFailed {
		t.Errorf("got %s (reason %q), want go test's ERRORED for the source it cannot apply", got.Status(), got.Outcome().Reason)
	}
	if len(outCh) != 0 || len(fake.args) != 0 {
		t.Errorf("%d more results and runs %q, want one result and no schema binary", len(outCh), fake.args)
	}
}

func TestSchemaRunIsBoundedPastItsOwnTimeout(t *testing.T) {
	setFake(t, "pass")
	fake := &fakeSchemaBinary{}
	s, _ := newTestSchemaExecutor(t, fake)
	s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
	// The run's own -test.timeout is 3s; the backstop kills it 5s later.
	if len(fake.left) != 1 || fake.left[0] <= 7*time.Second || fake.left[0] > 8*time.Second {
		t.Errorf("runs had %v before their deadline, want one with 8s", fake.left)
	}
}

func TestSchemaExecutorLeavesAMutantThatIsNotRunnable(t *testing.T) {
	fake := &fakeSchemaBinary{}
	s, outCh := newTestSchemaExecutor(t, fake)
	s.legacy.mutant.SetStatus(mutator.NotCovered)
	s.Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.NotCovered || len(fake.args) != 0 {
		t.Errorf("got %s after %d runs, want NOT COVERED and none", got.Status(), len(fake.args))
	}
}

type dependentsFunc func(pkg string) []string

func (f dependentsFunc) Dependents(pkg string) []string { return f(pkg) }

func TestOverlayFlag(t *testing.T) {
	for path, want := range map[string]string{
		"/w/o.json":         "-overlay=/w/o.json",
		"/a b/o.json":       "'-overlay=/a b/o.json'",
		"/a\tb/o.json":      "'-overlay=/a\tb/o.json'",
		"/it's/o.json":      `"-overlay=/it's/o.json"`,
		`/say "a b"/o.json`: `'-overlay=/say "a b"/o.json'`,
		`/it's "x"/o.json`:  "",
	} {
		got, err := overlayFlag(path)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("overlayFlag(%q) = %q, %v; want %q", path, got, err, want)
		}
	}
}

type testMapStub map[string][]coverage.TestID

func (s testMapStub) Mapped(pkg string) bool {
	_, ok := s[pkg]

	return ok
}

func (s testMapStub) TestsFor(_ token.Position) []coverage.TestID { return s["example.com/a"] }

func (testMapStub) RunTime(string, []string) (time.Duration, bool) { return 0, false }

func TestSchemaTargets(t *testing.T) {
	mod := gomodule.GoModule{Name: "example.com", Root: "/m"}
	d := &MutantExecutorDealer{
		mod:        mod,
		dependents: dependentsFunc(func(string) []string { return []string{"example.com/b"} }),
		testMap: testMapStub{"example.com/a": {
			{Pkg: "example.com/a", Name: "TestA"}, {Pkg: "example.com/b", Name: "TestB"}, {Pkg: "example.com/a", Name: "TestA"},
		}},
	}
	got := d.schemaTargets(mod, []mutator.Mutator{schemaTestMutant(t), schemaTestMutant(t)})

	if pkgs := got.testPkgs("example.com/a"); !slices.Equal(pkgs, []string{"example.com/a", "example.com/b"}) {
		t.Errorf("testPkgs %q", pkgs)
	}
	// -run applies to every package, so each gets every name.
	if tests := got.tests["example.com/b"]; !slices.Equal(tests, []string{"TestA", "TestB"}) {
		t.Errorf("tests of b %q", tests)
	}
	if pkg := got.dirs[filepath.Join("/m", "b")]; pkg != "example.com/b" {
		t.Errorf("dir of b names %q", pkg)
	}

	d.testMap = nil
	if got := d.schemaTargets(mod, []mutator.Mutator{schemaTestMutant(t)}); got.tests["example.com/a"] != nil {
		t.Errorf("whole suite gave tests %q, want nil", got.tests["example.com/a"])
	}
}

func TestSchemaNullRun(t *testing.T) {
	build := &schemata.Build{Dir: "/b", Src: "/s"}
	dir := t.TempDir()
	targets := schemaTargets{dirs: map[string]string{dir: "example.com/a"}, tests: map[string][]string{"example.com/a": {"TestA"}}}
	newDealer := func(fake *fakeSchemaBinary) *MutantExecutorDealer {
		return &MutantExecutorDealer{
			wdDealer: workdir.NewCachedDealer(t.TempDir()), execContext: fake.execContext, testExecutionTime: 3 * time.Second,
			pkgTimeouts: map[string]time.Duration{"example.com/a": 2 * time.Second},
		}
	}

	t.Run("a pass is no error", func(t *testing.T) {
		setFake(t, "pass")
		fake := &fakeSchemaBinary{}
		run := newDealer(fake).schemaNullRun(t.Context(), targets)
		if err := run(build, "a.test", dir); err != nil {
			t.Fatal(err)
		}
		want := []string{"a.test", "-test.count=1", "-test.timeout", "2s", "-test.failfast", "-test.paniconexit0", "-test.run", "^(TestA)$"}
		if !slices.Equal(fake.args[0], want) {
			t.Errorf("args %q, want %q", fake.args[0], want)
		}
	})
	t.Run("a package whose mutants run its whole suite", func(t *testing.T) {
		setFake(t, "pass")
		fake := &fakeSchemaBinary{}
		whole := schemaTargets{dirs: map[string]string{dir: "example.com/a"}, tests: map[string][]string{}}
		if err := newDealer(fake).schemaNullRun(t.Context(), whole)(build, "a.test", dir); err != nil {
			t.Fatal(err)
		}
		if slices.Contains(fake.args[0], "-test.run") {
			t.Errorf("args %q select tests", fake.args[0])
		}
	})
	t.Run("a pass whose child holds the output is no error", func(t *testing.T) {
		setFake(t, "orphan")
		if err := newDealer(&fakeSchemaBinary{}).schemaNullRun(t.Context(), targets)(build, "a.test", dir); err != nil {
			t.Error(err)
		}
	})
	t.Run("a failure says what failed", func(t *testing.T) {
		setFake(t, "fail")
		run := newDealer(&fakeSchemaBinary{}).schemaNullRun(t.Context(), targets)
		err := run(build, "a.test", dir)
		if err == nil || !strings.Contains(err.Error(), "--- FAIL: TestX") || errors.Is(err, schemata.ErrNoNullRun) {
			t.Errorf("got %v, want the failing test, not ErrNoNullRun", err)
		}
	})
	t.Run("a slow binary is no null run", func(t *testing.T) {
		setFake(t, "timeout")
		err := newDealer(&fakeSchemaBinary{}).schemaNullRun(t.Context(), targets)(build, "a.test", dir)
		if !errors.Is(err, schemata.ErrNoNullRun) {
			t.Errorf("got %v, want ErrNoNullRun: its tests are slow, not red", err)
		}
	})
	// Only a failing test or a panic is red: a crash says nothing about the
	// tests, and the package's mutants run on the default runner.
	for mode, red := range map[string]bool{"panic": true, "other": false, "signal": false, "nostart": false} {
		t.Run("a "+mode+" run", func(t *testing.T) {
			if mode == "signal" && runtime.GOOS == "windows" {
				t.Skip("a killed process exits 1 on Windows")
			}
			setFake(t, mode)
			at := dir
			if mode == "nostart" {
				at = filepath.Join(t.TempDir(), "missing")
			}
			err := newDealer(&fakeSchemaBinary{}).schemaNullRun(t.Context(), targets)(build, "a.test", at)
			if err == nil || errors.Is(err, schemata.ErrNoNullRun) == red {
				t.Errorf("got %v; want red %v", err, red)
			}
		})
	}
}

func TestSchemaExecutorsRouteEachMutant(t *testing.T) {
	placed, red, netted, redElsewhere := schemaTestMutant(t), schemaTestMutant(t), schemaTestMutant(t), schemaTestMutant(t)
	notCovered := schemaTestMutant(t)
	notCovered.SetStatus(mutator.NotCovered)
	var gotRunnable []mutator.Mutator
	var gotBuildTimeout time.Duration
	prepare := func(_ context.Context, mod gomodule.GoModule, workDir, _ string, runnable []mutator.Mutator,
		_ func(string) []string, _, buildTimeout time.Duration, _ schemata.NullRunFunc,
	) (schemata.Plan, error) {
		gotBuildTimeout = buildTimeout
		if !filepath.IsAbs(mod.Root) || !filepath.IsAbs(workDir) {
			t.Errorf("root %s and work dir %s must be absolute", mod.Root, workDir)
		}
		gotRunnable = runnable

		return schemata.Plan{
			Placed: []schemata.Placed{{Mutator: placed, ID: 1}},
			Netted: []schemata.NetEntry{
				{Mutator: red, Red: "example.com/a"}, {Mutator: netted, Reason: "r"},
				// Another mutant of the package selects the red one.
				{Mutator: redElsewhere, Red: "example.com/b"},
			},
		}, nil
	}
	d := &MutantExecutorDealer{
		mod: gomodule.GoModule{Name: "example.com", Root: "."}, wdDealer: workdir.NewCachedDealer(t.TempDir()),
		prepare: prepare, schemata: true, schemataBuildTimeout: 3 * time.Minute,
	}
	newExecutor := d.schemaExecutors(t.Context(), []mutator.Mutator{placed, notCovered, red, netted, redElsewhere})
	if gotBuildTimeout != 3*time.Minute {
		t.Errorf("Prepare got build timeout %s, want --schemata-build-timeout's 3m", gotBuildTimeout)
	}

	if len(gotRunnable) != 4 || slices.Contains(gotRunnable, mutator.Mutator(notCovered)) {
		t.Errorf("Prepare got %d mutants, want the 4 runnable ones", len(gotRunnable))
	}
	wg := &sync.WaitGroup{}
	if _, ok := newExecutor(placed, nil, wg).(*schemaExecutor); !ok {
		t.Error("the placed mutant does not run against the build")
	}
	for _, m := range []mutator.Mutator{red, netted, notCovered, redElsewhere} {
		if _, ok := newExecutor(m, nil, wg).(*mutantExecutor); !ok {
			t.Errorf("a %s mutant does not go through go test", m.Status())
		}
	}

	// The placed mutant is tallied when it runs; the not covered one never.
	want := "Schemata: 0 mutant(s) ran against the schema build, 3 fell back to one build each"
	if got := d.schemaSummary(); got != want {
		t.Errorf("summary %q, want %q", got, want)
	}
}

func TestSchemaExecutorsPrepareNothingWhenNothingIsBuilt(t *testing.T) {
	testCases := map[string]func(d *MutantExecutorDealer){
		"dry run":          func(d *MutantExecutorDealer) { d.dryRun = true },
		"integration mode": func(d *MutantExecutorDealer) { d.integrationMode = true },
		"Prepare ends":     func(*MutantExecutorDealer) {},
	}
	for name, set := range testCases {
		t.Run(name, func(t *testing.T) {
			calls := 0
			d := &MutantExecutorDealer{
				mod: gomodule.GoModule{Name: "example.com", Root: "."}, wdDealer: workdir.NewCachedDealer(t.TempDir()),
				prepare: func(context.Context, gomodule.GoModule, string, string, []mutator.Mutator, func(string) []string,
					time.Duration, time.Duration, schemata.NullRunFunc,
				) (schemata.Plan, error) {
					calls++

					return schemata.Plan{}, context.Canceled
				},
			}
			set(d)
			m := schemaTestMutant(t)
			var out bytes.Buffer
			log.Reset()
			log.Init(&out, &out)
			defer log.Reset()
			newExecutor := d.schemaExecutors(t.Context(), []mutator.Mutator{m})
			if _, ok := newExecutor(m, nil, &sync.WaitGroup{}).(*mutantExecutor); !ok {
				t.Error("the mutant does not go through go test")
			}
			if wantCalls := map[bool]int{true: 1, false: 0}[name == "Prepare ends"]; calls != wantCalls {
				t.Errorf("Prepare called %d times, want %d", calls, wantCalls)
			}
			// Nothing built is said once, and leaves no summary; a build cut
			// short counts its mutants as fallen back.
			wantLog := map[string]string{"dry run": "no effect in a dry run", "integration mode": "no effect in integration mode", "Prepare ends": ""}[name]
			if !strings.Contains(out.String(), wantLog) {
				t.Errorf("log %q lacks %q", out.String(), wantLog)
			}
			wantSummary := map[bool]string{true: "Schemata: 0 mutant(s) ran against the schema build, 1 fell back to one build each"}[name == "Prepare ends"]
			if got := d.schemaSummary(); got != wantSummary {
				t.Errorf("summary %q, want %q", got, wantSummary)
			}
		})
	}
}

func TestSchemaExecutorsThatCannotPrepareGoThroughGoTest(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, d *MutantExecutorDealer){
		"no work directory": func(t *testing.T, d *MutantExecutorDealer) {
			t.Helper()
			d.wdDealer = workdir.NewCachedDealer(filepath.Join(t.TempDir(), "missing"))
		},
		"no GOFLAGS": func(t *testing.T, _ *MutantExecutorDealer) {
			t.Helper()
			t.Setenv("PATH", t.TempDir())
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := &MutantExecutorDealer{
				mod: gomodule.GoModule{Name: "example.com", Root: "."}, wdDealer: workdir.NewCachedDealer(t.TempDir()),
				prepare: func(context.Context, gomodule.GoModule, string, string, []mutator.Mutator, func(string) []string,
					time.Duration, time.Duration, schemata.NullRunFunc,
				) (schemata.Plan, error) {
					t.Error("Prepare called")

					return schemata.Plan{}, nil
				},
			}
			breakIt(t, d)
			m := schemaTestMutant(t)
			if _, ok := d.schemaExecutors(t.Context(), []mutator.Mutator{m})(m, nil, &sync.WaitGroup{}).(*mutantExecutor); !ok {
				t.Error("the mutant does not go through go test")
			}
		})
	}
}

func TestGoTestFlags(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(envFile, []byte("GOFLAGS=-short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", envFile)
	for goflags, want := range map[string][]string{
		// go env -w wrote it to GOENV.
		"":                                  {"-test.short"},
		"-mod=mod -tags=short":              nil,
		"-short --skip=TestA -test.short=0": {"-test.short", "-test.skip=TestA", "-test.short=0"},
		`'-skip=Test A' "-run=it's"-short`:  {"-test.skip=Test A", "-test.run=it's", "-test.short"},
		"-bench=. -benchtime=1x -cpu=1,2 -parallel=3 -shuffle=on -v": {
			"-test.bench=.", "-test.benchtime=1x", "-test.cpu=1,2", "-test.parallel=3", "-test.shuffle=on", "-test.v",
		},
		"-count=2 -timeout=1s -failfast=false -json -fuzz=FuzzA -cpuprofile=cpu.out -benchmem": nil,
	} {
		t.Run(goflags, func(t *testing.T) {
			t.Setenv("GOFLAGS", goflags)
			got, err := goTestFlags(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestSchemaBinariesGetTheTestFlagsOfGOFLAGS(t *testing.T) {
	setFake(t, "pass")
	t.Setenv("GOFLAGS", "-mod=mod -short -cpu=4")
	m := schemaTestMutant(t)
	fake := &fakeSchemaBinary{}
	root := t.TempDir()
	dir := filepath.Join(root, "a")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d := &MutantExecutorDealer{
		runCtx: t.Context(), mod: gomodule.GoModule{Name: "example.com", Root: root}, wdDealer: workdir.NewCachedDealer(t.TempDir()),
		execContext: fake.execContext, testExecutionTime: 3 * time.Second, testCPU: 2, progress: noProgress{},
		prepare: func(_ context.Context, _ gomodule.GoModule, _, _ string, _ []mutator.Mutator, _ func(string) []string,
			_, _ time.Duration, nullRun schemata.NullRunFunc,
		) (schemata.Plan, error) {
			build := schemata.Build{Binaries: map[string]string{"example.com/a": "a.test"}, Overlay: "overlay.json"}
			if err := nullRun(&build, "a.test", dir); err != nil {
				t.Error(err)
			}

			return schemata.Plan{Build: build, Placed: []schemata.Placed{{Mutator: m, ID: 7}}}, nil
		},
	}
	outCh := make(chan mutator.Mutator, 1)
	wg := &sync.WaitGroup{}
	wg.Add(1)
	d.schemaExecutors(t.Context(), []mutator.Mutator{m})(m, outCh, wg).Start(workerpool.NewWorker(1, "w"))

	if got := <-outCh; got.Status() != mutator.Lived {
		t.Errorf("got %s, want LIVED", got.Status())
	}
	// Gremlins' own -test.cpu comes after the one in GOFLAGS, and wins.
	want := []string{"a.test", "-test.short", "-test.cpu=4", "-test.count=1", "-test.timeout", "3s", "-test.failfast",
		"-test.paniconexit0", "-test.cpu", "2"}
	if len(fake.args) != 2 {
		t.Fatalf("runs %q, want the null run and the mutant's", fake.args)
	}
	for _, args := range fake.args {
		if !slices.Equal(args, want) {
			t.Errorf("args %q, want %q", args, want)
		}
	}
}

// schemaDealerStub records the mutants it was asked to build for. Its schema
// executors judge every mutant LIVED, its go test ones KILLED.
type schemaDealerStub struct {
	summary string
	built   []mutator.Mutator
	on      bool
}

func (d *schemaDealerStub) schemaSummary() string { return d.summary }

func (d *schemaDealerStub) NewExecutor(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
	return statusExecutor{mut: mut, outCh: outCh, wg: wg, status: mutator.Killed}
}

func (d *schemaDealerStub) schemataOn() bool { return d.on }

func (d *schemaDealerStub) schemaExecutors(_ context.Context, all []mutator.Mutator) newExecutorFunc {
	d.built = all

	return func(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
		return statusExecutor{mut: mut, outCh: outCh, wg: wg, status: mutator.Lived}
	}
}

type statusExecutor struct {
	mut    mutator.Mutator
	outCh  chan<- mutator.Mutator
	wg     *sync.WaitGroup
	status mutator.Status
}

func (e statusExecutor) Start(_ *workerpool.Worker) {
	e.mut.SetStatus(e.status)
	e.outCh <- e.mut
	e.wg.Done()
}

func TestExecuteTestsBuildsEveryMutantFirstUnderSchemata(t *testing.T) {
	testCases := map[string]struct {
		want  mutator.Status
		built int
		on    bool
	}{
		"schemata judges every mutant with its executors": {on: true, want: mutator.Lived, built: 2},
		"without it, nothing is built":                    {on: false, want: mutator.Killed},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			d := &schemaDealerStub{on: tc.on}
			stream := make(chan mutator.Mutator, 2)
			stream <- schemaTestMutant(t)
			stream <- schemaTestMutant(t)
			close(stream)
			mu := Engine{mutantStream: stream, jDealer: d, progress: noProgress{}, logger: report.NewLogger()}
			res := mu.executeTests(t.Context())

			if len(d.built) != tc.built || len(res.Mutants) != 2 {
				t.Fatalf("built %d, judged %d; want %d and 2", len(d.built), len(res.Mutants), tc.built)
			}
			for _, m := range res.Mutants {
				if m.Status() != tc.want {
					t.Errorf("got %s, want %s", m.Status(), tc.want)
				}
			}
		})
	}
}

func TestExecuteTestsUnderSchemataStopsWaitingWhenTheRunEnds(t *testing.T) {
	d := &schemaDealerStub{on: true}
	// The walk never ends.
	mu := Engine{mutantStream: make(chan mutator.Mutator), jDealer: d, progress: noProgress{}, logger: report.NewLogger()}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if res := mu.executeTests(ctx); len(res.Mutants) != 0 || d.built != nil {
		t.Errorf("judged %d and built %d mutants of an interrupted run", len(res.Mutants), len(d.built))
	}
}

// timedMap is a test map that knows the selected tests took took.
type timedMap struct {
	testMapStub

	took time.Duration
}

func (m timedMap) RunTime(string, []string) (time.Duration, bool) { return m.took, true }

func TestSchemaRunTimesTheSelectedTests(t *testing.T) {
	setFake(t, "pass")
	fake := &fakeSchemaBinary{}
	s, _ := newTestSchemaExecutor(t, fake)
	s.legacy.pkgTimeouts = map[string]time.Duration{"example.com/a": time.Minute}
	s.legacy.testMap = timedMap{took: 2 * time.Second}
	s.legacy.rule = timeoutRule{coefficient: 3}
	run := binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()}

	s.runOne("", []string{"TestA"}, run)
	s.legacy.floor = 10 * time.Second
	s.runOne("", []string{"TestA"}, run)
	s.runOne("", nil, run)

	// The selected tests' time by the coefficient, then the floor under it;
	// whole suites keep the package's timeout.
	for i, want := range []string{"6s", "10s", "1m0s"} {
		if got := fake.args[i][3]; got != want {
			t.Errorf("run %d: -test.timeout %s, want %s", i, got, want)
		}
	}
}

func TestExecuteTestsLogsTheSchemataSummary(t *testing.T) {
	for _, summary := range []string{"Schemata: 2 mutant(s) ran", ""} {
		d := &schemaDealerStub{on: true, summary: summary}
		stream := make(chan mutator.Mutator, 1)
		stream <- schemaTestMutant(t)
		close(stream)
		mu := Engine{mutantStream: stream, jDealer: d, progress: noProgress{}, logger: report.NewLogger()}
		var out bytes.Buffer
		log.Reset()
		log.Init(&out, &out)
		mu.executeTests(t.Context())
		log.Reset()

		if summary != "" && !strings.Contains(out.String(), summary+"\n") {
			t.Errorf("log lacks %q:\n%s", summary, out.String())
		}
		if summary == "" && strings.Contains(out.String(), "\n\n") {
			t.Errorf("an empty summary logged an empty line:\n%s", out.String())
		}
	}
}

func TestSchemaTallySummary(t *testing.T) {
	var none *schemaTally
	none.record(schemaTestMutant(t), pathSchema)
	if got := none.summary(); got != "" {
		t.Errorf("no tally summed up as %q", got)
	}

	tally := &schemaTally{paths: map[mutator.Mutator]schemaPath{}}
	placed, retried, fellBack, notCovered := schemaTestMutant(t), schemaTestMutant(t), schemaTestMutant(t), schemaTestMutant(t)
	tally.record(placed, pathSchema)
	tally.record(retried, pathGoTest)
	retried.SetStatus(mutator.RunTimedOut)
	tally.record(retried, pathSchema)
	fellBack.SetStatus(mutator.TimedOut)
	tally.record(fellBack, pathGoTest)
	notCovered.SetStatus(mutator.NotCovered)
	tally.record(notCovered, pathGoTest)
	want := "Schemata: 2 mutant(s) ran against the schema build, 1 fell back to one build each"
	if got := tally.summary(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSchemaExecutorRetriesATimedOutMutantAgainstTheBuild(t *testing.T) {
	for _, status := range []mutator.Status{mutator.TimedOut, mutator.RunTimedOut} {
		setFake(t, "fail-if-mutant")
		fake := &fakeSchemaBinary{}
		s, outCh := newTestSchemaExecutor(t, fake)
		s.tally = &schemaTally{paths: map[mutator.Mutator]schemaPath{}}
		s.legacy.mutant.SetStatus(status)
		s.Start(workerpool.NewWorker(0, "w"))

		if got := <-outCh; got.Status() != mutator.Killed || len(fake.args) != 1 {
			t.Errorf("%s: got %s after %d runs, want KILLED by a.test", status, got.Status(), len(fake.args))
		}
		if p, ok := s.tally.paths[s.legacy.mutant]; !ok || p != pathSchema {
			t.Errorf("%s: tallied as %d (%v), want against the build", status, p, ok)
		}
	}
}
