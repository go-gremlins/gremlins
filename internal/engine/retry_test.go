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
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// retryDealer times out every mutant's first run and gives its second run
// the status second. It records whether a second run overlapped any other run.
type retryDealer struct {
	runs       map[mutator.Mutator]int
	onFirst    func()
	second     mutator.Status
	mu         sync.Mutex
	running    int
	retrying   bool
	overlapped bool
}

func (d *retryDealer) NewExecutor(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
	return &retryExecutor{d: d, mut: mut, outCh: outCh, wg: wg}
}

type retryExecutor struct {
	d     *retryDealer
	mut   mutator.Mutator
	outCh chan<- mutator.Mutator
	wg    *sync.WaitGroup
}

func (e *retryExecutor) Start(_ *workerpool.Worker) {
	d := e.d
	d.mu.Lock()
	d.runs[e.mut]++
	run := d.runs[e.mut]
	d.running++
	d.retrying = d.retrying || run > 1
	if d.retrying && d.running > 1 {
		d.overlapped = true
	}
	d.mu.Unlock()

	// Long enough for another worker to start a run beside this one.
	time.Sleep(10 * time.Millisecond)
	status := mutator.TimedOut
	if run > 1 {
		status = d.second
	} else if d.onFirst != nil {
		d.onFirst()
	}
	e.mut.SetStatus(status)

	d.mu.Lock()
	d.running--
	d.mu.Unlock()
	e.outCh <- e.mut
	e.wg.Done()
}

const retrySource = `package retry

func A(a, b int) bool { return a > b }

func B(a, b int) bool { return a < b }

func C(a, b int) int { return a + b }
`

func TestTimedOutMutantsRunAgainAlone(t *testing.T) {
	testCases := map[string]struct {
		second      mutator.Status
		want        mutator.Status
		retry       bool
		wantRetried bool
		wantRuns    int
	}{
		"a mutant the second run kills is KILLED": {
			retry: true, second: mutator.Killed, want: mutator.Killed, wantRetried: true, wantRuns: 2,
		},
		"a mutant that times out again is TIMED OUT": {
			retry: true, second: mutator.TimedOut, want: mutator.TimedOut, wantRetried: true, wantRuns: 2,
		},
		"an interrupted second run keeps the first verdict": {
			retry: true, second: mutator.Skipped, want: mutator.TimedOut, wantRuns: 2,
		},
		"with retries off a mutant runs once": {
			second: mutator.Killed, want: mutator.TimedOut, wantRuns: 1,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{
				configuration.UnleashWorkersKey:       4,
				configuration.UnleashRetryTimedOutKey: tc.retry,
			})
			defer viperReset()

			d := &retryDealer{runs: map[mutator.Mutator]int{}, second: tc.second}
			res := retryEngine(d).Run(context.Background())

			if len(res.Mutants) < 2 {
				t.Fatalf("want several mutants, got %d", len(res.Mutants))
			}
			for _, m := range res.Mutants {
				if m.Status() != tc.want || m.Retried() != tc.wantRetried || d.runs[m] != tc.wantRuns {
					t.Errorf("%s: got %s, retried %t, %d runs; want %s, retried %t, %d runs",
						m.Position(), m.Status(), m.Retried(), d.runs[m], tc.want, tc.wantRetried, tc.wantRuns)
				}
			}
			if d.overlapped {
				t.Error("a second run overlapped another run")
			}
		})
	}
}

func TestTimedOutMutantsAreNotRunAgainOnceTheRunIsCancelled(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashWorkersKey:       4,
		configuration.UnleashRetryTimedOutKey: true,
	})
	defer viperReset()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &retryDealer{runs: map[mutator.Mutator]int{}, second: mutator.Killed, onFirst: cancel}
	res := retryEngine(d).Run(ctx)

	if len(res.Mutants) == 0 {
		t.Fatal("want the mutants tested before the cancel")
	}
	for _, m := range res.Mutants {
		if m.Status() != mutator.TimedOut || m.Retried() || d.runs[m] != 1 {
			t.Errorf("%s: got %s, retried %t, %d runs; want TIMED OUT from one run",
				m.Position(), m.Status(), m.Retried(), d.runs[m])
		}
	}
}

func retryEngine(d *retryDealer) *engine.Engine {
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	sys := fstest.MapFS{"retry.go": {Data: []byte(retrySource)}}
	e := engine.New(mod, engine.CodeData{}, d, engine.WithDirFs(sys))

	return &e
}
