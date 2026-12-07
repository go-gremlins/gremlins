//go:build !windows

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
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// A test command terminated by a signal never reached a verdict: the mutant was
// neither killed by the tests nor did it survive them. Reporting it as LIVED
// sends the reader after a missing test that does not exist, and reporting it as
// KILLED would pass the gate on a run that measured nothing.
func TestSignalTerminatedRunIsErrored(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: false})
	defer viperReset()

	wdDealer := newWdDealerStub(t)
	mod := gomodule.GoModule{
		Name:       "example.com",
		Root:       ".",
		CallingDir: ".",
	}
	mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, expectedTimeout,
		engine.WithExecContext(fakeExecCommandSignalKilled))
	mut := &mutantStub{
		status:  mutator.Runnable,
		mutType: mutator.ConditionalsBoundary,
		pkg:     "example.com",
	}

	outCh := make(chan mutator.Mutator)
	wg := sync.WaitGroup{}
	wg.Add(1)
	executor := mjd.NewExecutor(mut, outCh, &wg)
	w := &workerpool.Worker{Name: "test", ID: 1}
	var got mutator.Mutator
	mutex := sync.RWMutex{}
	go func() {
		mutex.Lock()
		defer mutex.Unlock()
		got = <-outCh
		close(outCh)
	}()
	executor.Start(w)
	wg.Wait()

	mutex.RLock()
	defer mutex.RUnlock()

	if got.Status() != mutator.Errored {
		t.Errorf("want %s, got %s", mutator.Errored, got.Status())
	}
	if o := got.Outcome(); o.Reason != mutator.ReasonSignal || !strings.Contains(o.Detail, "signal") {
		t.Errorf("want the signal as the reason, got %+v", o)
	}
}

func fakeExecCommandSignalKilled(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessSignalKilled", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

func TestProcessSignalKilled(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
}

// A test that passes but leaves a process holding its output open LIVED: the
// executor stops draining the output soon after the test exits, well within
// the timeout, instead of waiting for that process.
func TestRunThatLeavesAProcessHoldingItsOutputLived(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: false})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), time.Second,
		engine.WithExecContext(fakeExecCommandLeavesAChild), engine.WithTimeout(15*time.Second))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	start := time.Now()
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	if got := mut.Status(); got != mutator.Lived {
		t.Errorf("want %s, got %s", mutator.Lived, got)
	}
	// The sleeper holds the output for ten seconds; the executor stops
	// draining it two seconds after the test exits.
	if took := time.Since(start); took > 8*time.Second {
		t.Errorf("took %s: the executor waited for the process holding its output", took)
	}
}

func fakeExecCommandLeavesAChild(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestProcessLeavesAChild", "--", command}
	cs = append(cs, args...)

	return getCmd(ctx, cs)
}

// TestProcessLeavesAChild starts a sleeper on its own stdout and exits 0.
func TestProcessLeavesAChild(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	// #nosec G204 G702 - We are in tests, we don't care
	child := exec.Command(os.Args[0], "-test.run=TestProcessHoldsItsOutput")
	child.Env = os.Environ()
	child.Stdout = os.Stdout
	if err := child.Start(); err != nil {
		os.Exit(2) // skipcq: RVV-A0003
	}
	os.Exit(0) // skipcq: RVV-A0003
}

// TestProcessHoldsItsOutput is the sleeper: long enough that waiting for it
// shows, short enough that a run which waits still ends as a failed test
// rather than a timeout.
func TestProcessHoldsItsOutput(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	time.Sleep(10 * time.Second)
}
