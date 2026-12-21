//go:build !gremlins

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

// The test here waits out the backstop's grace. The gremlins self-check runs
// a package's tests once per mutant, so .gremlins.yaml leaves it out.

package engine

import (
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TestSchemaRunPastTheBackstopTimedOut checks that a binary that outlives its
// own -test.timeout is killed by the backstop, and the mutant TIMED OUT.
func TestSchemaRunPastTheBackstopTimedOut(t *testing.T) {
	setFake(t, "sleep")
	s, _ := newTestSchemaExecutor(t, &fakeSchemaBinary{})
	s.legacy.testExecutionTime = time.Millisecond
	got := s.runOne("", nil, binaryRun{pkg: "example.com/a", bin: "a.test", dir: t.TempDir()})
	if got.status != mutator.TimedOut || got.outcome.Reason != mutator.ReasonTimeout {
		t.Errorf("got %s (reason %q), want TIMED OUT", got.status, got.outcome.Reason)
	}
}
