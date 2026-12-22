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
	"fmt"
	"slices"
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

// retryDealer gives every mutant's first run the status first, TIMED OUT
// unless set, and its second run the status second. It records whether a
// second run overlapped any other run.
type retryDealer struct {
	runs       map[mutator.Mutator]int
	onFirst    func()
	first      mutator.Status
	second     mutator.Status
	mu         sync.Mutex
	running    int
	retrying   bool
	overlapped bool
	shortened  bool
}

func (d *retryDealer) ShortenFirstRuns() {
	d.shortened = true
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
	if d.first != mutator.NotCovered {
		status = d.first
	}
	if run > 1 {
		status = d.second
	} else if d.onFirst != nil {
		d.onFirst()
	}
	e.mut.SetStatus(status)
	e.mut.SetOutcome(mutator.Outcome{Detail: fmt.Sprintf("run %d", run)})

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
		first       mutator.Status
		second      mutator.Status
		want        mutator.Status
		retry       bool
		workers     int
		wantRetried bool
		wantRuns    int
	}{
		"a RUN TIMED OUT mutant is run again too": {
			retry: true, first: mutator.RunTimedOut, second: mutator.Killed, want: mutator.Killed, wantRetried: true, wantRuns: 2,
		},
		"an interrupted second run keeps RUN TIMED OUT": {
			retry: true, first: mutator.RunTimedOut, second: mutator.Skipped, want: mutator.RunTimedOut, wantRuns: 2,
		},
		"with one worker nothing ran beside it, so it runs once": {
			retry: true, workers: 1, second: mutator.Killed, want: mutator.TimedOut, wantRuns: 1,
		},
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
			workers := 4
			if tc.workers != 0 {
				workers = tc.workers
			}
			viperSet(map[string]any{
				configuration.UnleashWorkersKey:       workers,
				configuration.UnleashRetryTimedOutKey: tc.retry,
			})
			defer viperReset()

			d := &retryDealer{runs: map[mutator.Mutator]int{}, first: tc.first, second: tc.second}
			res := retryEngine(d).Run(context.Background())

			if len(res.Mutants) < 2 {
				t.Fatalf("want several mutants, got %d", len(res.Mutants))
			}
			if res.Workers != workers {
				t.Errorf("want the results to say %d workers, got %d", workers, res.Workers)
			}
			for _, m := range res.Mutants {
				if m.Status() != tc.want || m.Retried() != tc.wantRetried || d.runs[m] != tc.wantRuns {
					t.Errorf("%s: got %s, retried %t, %d runs; want %s, retried %t, %d runs",
						m.Position(), m.Status(), m.Retried(), d.runs[m], tc.want, tc.wantRetried, tc.wantRuns)
				}
				// The outcome is that of the run whose verdict was kept.
				from := tc.wantRuns
				if !tc.wantRetried {
					from = 1
				}
				if want := fmt.Sprintf("run %d", from); m.Outcome().Detail != want {
					t.Errorf("%s: got the outcome of %q, want that of %q", m.Position(), m.Outcome().Detail, want)
				}
			}
			if d.overlapped {
				t.Error("a second run overlapped another run")
			}
			// Only a run that tests timed-out mutants again may shorten the first.
			if want := tc.wantRuns == 2; d.shortened != want {
				t.Errorf("first runs shortened: %t, want %t", d.shortened, want)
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

// Whoever follows a run acts on a status, so each mutant is handed over once,
// after any second run.
func TestWithJudgedGetsEachMutantOnceWithItsFinalStatus(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashWorkersKey:       4,
		configuration.UnleashRetryTimedOutKey: true,
	})
	defer viperReset()
	got := map[string][]mutator.Status{}

	d := &retryDealer{runs: map[mutator.Mutator]int{}, second: mutator.Killed}
	res := retryEngine(d, engine.WithJudged(func(m mutator.Mutator) {
		got[m.ID()] = append(got[m.ID()], m.Status())
	})).Run(context.Background())

	if len(res.Mutants) == 0 || len(got) != len(res.Mutants) {
		t.Fatalf("want each of the %d mutants, got %d", len(res.Mutants), len(got))
	}
	for id, statuses := range got {
		if !slices.Equal(statuses, []mutator.Status{mutator.Killed}) {
			t.Errorf("%s: want KILLED once, got %v", id, statuses)
		}
	}
}

// A cancelled run gives the mutants it cuts short a status they didn't earn.
func TestWithJudgedGetsNoMutantOnceTheRunIsCancelled(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashWorkersKey:       4,
		configuration.UnleashRetryTimedOutKey: true,
	})
	defer viperReset()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &retryDealer{runs: map[mutator.Mutator]int{}, second: mutator.Killed, onFirst: cancel}

	res := retryEngine(d, engine.WithJudged(func(m mutator.Mutator) {
		t.Errorf("want no mutant after the cancel, got %s %s", m.ID(), m.Status())
	})).Run(ctx)

	if len(res.Mutants) == 0 {
		t.Fatal("want the mutants tested before the cancel")
	}
}

func retryEngine(d *retryDealer, opts ...engine.Option) *engine.Engine {
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	sys := fstest.MapFS{"retry.go": {Data: []byte(retrySource)}}
	e := engine.New(mod, engine.CodeData{}, d, append(opts, engine.WithDirFs(sys))...)

	return &e
}

// A --mutant run tests the one mutant alone, so a second run only repeats it.
func TestATimedOutMutantSelectedByIDRunsOnce(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashWorkersKey:       4,
		configuration.UnleashRetryTimedOutKey: true,
	})
	defer viperReset()

	d := &retryDealer{runs: map[mutator.Mutator]int{}, second: mutator.Killed}
	all := retryEngine(d).Run(context.Background())
	id := all.Mutants[0].ID()

	d = &retryDealer{runs: map[mutator.Mutator]int{}, second: mutator.Killed}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	sys := fstest.MapFS{"retry.go": {Data: []byte(retrySource)}}
	e := engine.New(mod, engine.CodeData{}, d, engine.WithDirFs(sys), engine.WithMutantIDs(id))
	res := e.Run(context.Background())

	if len(res.Mutants) != 1 {
		t.Fatalf("want the one mutant, got %d", len(res.Mutants))
	}
	if m := res.Mutants[0]; m.Status() != mutator.TimedOut || m.Retried() || d.runs[m] != 1 {
		t.Errorf("got %s, retried %t, %d runs; want TIMED OUT from one run", m.Status(), m.Retried(), d.runs[m])
	}
	if d.shortened {
		t.Error("a --mutant run shortened its first run, which nothing runs again")
	}
}
