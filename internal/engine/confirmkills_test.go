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

package engine_test

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// fakeExecSequence runs the calls' commands from cmds in turn, repeating the
// last, and counts the calls.
func fakeExecSequence(calls *atomic.Int32, cmds ...execContext) execContext {
	return func(ctx context.Context, command string, args ...string) *exec.Cmd {
		i := int(calls.Add(1)) - 1

		return cmds[min(i, len(cmds)-1)](ctx, command, args...)
	}
}

func TestConfirmKills(t *testing.T) {
	fail, pass := fakeExecCommandTestsFailure, fakeExecCommandSuccess
	testCases := []struct {
		name      string
		wantLog   string
		runs      []execContext
		confirm   int
		want      mutator.Status
		wantCalls int32
	}{
		{
			name:      "off, a kill is booked after one run",
			runs:      []execContext{fail, pass},
			want:      mutator.Killed,
			wantCalls: 1,
		},
		{
			name:      "a kill that repeats every time is KILLED",
			confirm:   2,
			runs:      []execContext{fail},
			want:      mutator.Killed,
			wantCalls: 3,
		},
		{
			name:      "a rerun that passes makes the mutant FLAKY",
			confirm:   2,
			runs:      []execContext{fail, pass},
			want:      mutator.Flaky,
			wantCalls: 2,
			wantLog:   "was KILLED, then LIVED on rerun 1 of 2",
		},
		{
			name:      "the last rerun counts too",
			confirm:   2,
			runs:      []execContext{fail, fail, pass},
			want:      mutator.Flaky,
			wantCalls: 3,
			wantLog:   "was KILLED, then LIVED on rerun 2 of 2",
		},
		{
			name:      "a rerun with no verdict keeps its own status",
			confirm:   2,
			runs:      []execContext{fail, fakeExecCommandCannotStart},
			want:      mutator.Errored,
			wantCalls: 2,
			wantLog:   "was KILLED, then ERRORED on rerun 1 of 2",
		},
		{
			name:      "a mutant that lived is not run again",
			confirm:   2,
			runs:      []execContext{pass, fail},
			want:      mutator.Lived,
			wantCalls: 1,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashDryRunKey:       false,
				configuration.UnleashConfirmKillsKey: tc.confirm,
			})
			defer viperReset()
			logged := &bytes.Buffer{}
			log.Init(logged, logged)
			defer log.Reset()

			var calls atomic.Int32
			mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
			mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), expectedTimeout,
				engine.WithExecContext(fakeExecSequence(&calls, tc.runs...)))
			mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}
			outCh := make(chan mutator.Mutator, 1)
			wg := sync.WaitGroup{}
			wg.Add(1)
			mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
			wg.Wait()

			got := <-outCh
			if got.Status() != tc.want {
				t.Errorf("want %v, got %v", tc.want, got.Status())
			}
			// Only a confirmed kill names the test that failed.
			if killedBy := got.KilledBy(); (len(killedBy) > 0) != (tc.want == mutator.Killed) {
				t.Errorf("a %v mutant has KilledBy() = %v", tc.want, killedBy)
			}
			if got := calls.Load(); got != tc.wantCalls {
				t.Errorf("want %d test runs, got %d", tc.wantCalls, got)
			}
			if tc.wantLog != "" && !strings.Contains(logged.String(), tc.wantLog) {
				t.Errorf("the log does not say %q:\n%s", tc.wantLog, logged.String())
			}
			if tc.wantLog == "" && strings.Contains(logged.String(), "on rerun") {
				t.Errorf("unexpected rerun log:\n%s", logged.String())
			}
		})
	}
}

// A confirmed kill's elapsed covers its reruns, not only the first run.
func TestConfirmKillsElapsedCountsTheReruns(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:       false,
		configuration.UnleashConfirmKillsKey: 2,
	})
	defer viperReset()
	const pause = 100 * time.Millisecond
	slowFail := func(ctx context.Context, command string, args ...string) *exec.Cmd {
		time.Sleep(pause)

		return fakeExecCommandTestsFailure(ctx, command, args...)
	}

	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	mjd := engine.NewExecutorDealer(t.Context(), mod, newWdDealerStub(t), expectedTimeout,
		engine.WithExecContext(slowFail))
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ConditionalsBoundary, pkg: "example.com"}
	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "test", ID: 1})
	wg.Wait()

	got := <-outCh
	if got.Status() != mutator.Killed {
		t.Fatalf("want KILLED, got %v", got.Status())
	}
	// The first run and two reruns each paused.
	if e := got.Outcome().Elapsed; e < 3*pause {
		t.Errorf("want elapsed to cover all three runs (at least %v), got %v", 3*pause, e)
	}
}
