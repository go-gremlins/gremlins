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

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// recordingProgress keeps what a run reports, for the tests to read.
type recordingProgress struct {
	found    []mutator.Mutator
	judged   []mutator.Mutator
	verdicts []mutator.Status
	starts   []time.Duration
	finished int
	m        sync.Mutex
}

func (r *recordingProgress) Found(m mutator.Mutator) {
	r.m.Lock()
	defer r.m.Unlock()
	r.found = append(r.found, m)
}

func (r *recordingProgress) Judged(m mutator.Mutator) {
	r.m.Lock()
	defer r.m.Unlock()
	r.judged = append(r.judged, m)
	r.verdicts = append(r.verdicts, m.Status())
}

// counts returns how many mutants were found and how many judged.
func (r *recordingProgress) counts() (int, int) {
	r.m.Lock()
	defer r.m.Unlock()

	return len(r.found), len(r.judged)
}

func (r *recordingProgress) TestStarted(_ mutator.Mutator, deadline time.Duration) {
	r.m.Lock()
	defer r.m.Unlock()
	r.starts = append(r.starts, deadline)
}

func (r *recordingProgress) TestFinished(mutator.Mutator) {
	r.m.Lock()
	defer r.m.Unlock()
	r.finished++
}

// Each rerun of --confirm-kills is its own go test run with its own deadline,
// so what a view shows as elapsed never accumulates across them.
func TestEachGoTestRunIsReportedWithItsDeadline(t *testing.T) {
	rec := &recordingProgress{}
	fake := &fakeGoTest{seal: "x"}
	c := newFakeCache(t, fake, fakeCacheSetup{
		set: map[string]any{configuration.UnleashConfirmKillsKey: 2},
		opts: []engine.ExecutorDealerOption{
			engine.WithTimeout(time.Minute),
			engine.WithTestRunProgress(rec),
		},
	})
	fake.failNext(3)

	if got := c.judge(cachePkg); got != mutator.Killed {
		t.Fatalf("got %s, want KILLED", got)
	}

	deadline := time.Minute + engine.DefaultCompileAllowance
	if diff := cmp.Diff([]time.Duration{deadline, deadline, deadline}, rec.starts); diff != "" {
		t.Errorf("starts mismatch (-want +got):\n%s", diff)
	}
	if rec.finished != 3 {
		t.Errorf("got %d finished runs, want 3", rec.finished)
	}
}

// blockingDealer's executors hold their worker until release is closed, then
// kill their mutant.
type blockingDealer struct {
	release chan struct{}
}

func (d blockingDealer) NewExecutor(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor {
	return blockingExecutor{release: d.release, mut: mut, outCh: outCh, wg: wg}
}

type blockingExecutor struct {
	mut     mutator.Mutator
	release chan struct{}
	outCh   chan<- mutator.Mutator
	wg      *sync.WaitGroup
}

func (e blockingExecutor) Start(_ *workerpool.Worker) {
	<-e.release
	e.mut.SetStatus(mutator.Killed)
	e.outCh <- e.mut
	e.wg.Done()
}

// retrySourceCovered covers every line of retrySource.
var retrySourceCovered = coverage.Profile{"retry.go": {{StartLine: 1, StartCol: 1, EndLine: 1000, EndCol: 1}}}

func progressEngine(d engine.ExecutorDealer, cov coverage.Profile, rec *recordingProgress) *engine.Engine {
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	sys := fstest.MapFS{"retry.go": {Data: []byte(retrySource)}}
	e := engine.New(mod, engine.CodeData{Cov: cov}, d, engine.WithDirFs(sys),
		engine.WithViability(nil), engine.WithProgress(rec))

	return &e
}

// A progress total is only useful early if the walk does not wait on the
// workers to hand it the next mutant.
func TestTheWalkFindsEveryMutantBeforeAnyIsJudged(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashWorkersKey: 1})
	defer viperReset()

	const want = 9 // the RUNNABLE mutants of retrySource, four of them RETURN_BOOL
	rec := &recordingProgress{}
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		progressEngine(blockingDealer{release: release}, retrySourceCovered, rec).Run(context.Background())
	}()

	found, judged := rec.counts()
	for deadline := time.Now().Add(5 * time.Second); found < want && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		found, judged = rec.counts()
	}
	close(release)
	<-done

	if found != want || judged != 0 {
		t.Errorf("got %d found and %d judged before any test ran, want %d found and none judged", found, judged, want)
	}
}

func TestAHeldTimedOutMutantIsJudgedOnlyAfterItsRetry(t *testing.T) {
	viperSet(map[string]any{
		configuration.UnleashWorkersKey:       4,
		configuration.UnleashRetryTimedOutKey: true,
	})
	defer viperReset()

	rec := &recordingProgress{}
	d := &retryDealer{runs: map[mutator.Mutator]int{}, first: mutator.TimedOut, second: mutator.Killed}
	res := progressEngine(d, retrySourceCovered, rec).Run(context.Background())

	times := map[mutator.Mutator]int{}
	for _, m := range rec.judged {
		times[m]++
	}
	for _, m := range res.Mutants {
		if times[m] != 1 {
			t.Errorf("%s judged %d times, want once", m.Position(), times[m])
		}
	}
	if len(rec.judged) != len(res.Mutants) {
		t.Errorf("got %d judged, want %d", len(rec.judged), len(res.Mutants))
	}
	for _, s := range rec.verdicts {
		if s != mutator.Killed {
			t.Errorf("judged as %s, want KILLED", s)
		}
	}
}

func TestOnlyRunnableMutantsAreFound(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashWorkersKey: 1})
	defer viperReset()

	rec := &recordingProgress{}
	d := &retryDealer{runs: map[mutator.Mutator]int{}, first: mutator.Killed}
	progressEngine(d, coverage.Profile{}, rec).Run(context.Background())

	if found, judged := rec.counts(); found != 0 || judged == 0 {
		t.Errorf("got %d found and %d judged, want none found and some judged", found, judged)
	}
}
