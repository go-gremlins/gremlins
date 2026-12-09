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
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// recordingProgress keeps what a run reports, for the tests to read.
type recordingProgress struct {
	found    []mutator.Mutator
	judged   []mutator.Mutator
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
