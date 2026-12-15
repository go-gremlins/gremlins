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

package engine

import (
	"time"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// Progress receives what a run reports while it runs. Its methods are
// called from several goroutines at once.
type Progress interface {
	// Found is called when a RUNNABLE mutant will be tested.
	Found(m mutator.Mutator)
	// Judged is called when a mutant has its final verdict.
	Judged(m mutator.Mutator)
	// TestStarted is called when a go test run for m begins; deadline is how
	// long that run may take.
	TestStarted(m mutator.Mutator, deadline time.Duration)
	// TestFinished is called when the run TestStarted announced ends.
	TestFinished(m mutator.Mutator)
}

type noProgress struct{}

func (noProgress) Found(mutator.Mutator)                      {}
func (noProgress) Judged(mutator.Mutator)                     {}
func (noProgress) TestStarted(mutator.Mutator, time.Duration) {}
func (noProgress) TestFinished(mutator.Mutator)               {}

// WithTestRunProgress makes the executors report each go test run to p.
// Verdicts served from the cache run no go test, so they report nothing.
func WithTestRunProgress(p Progress) ExecutorDealerOption {
	return func(m MutantExecutorDealer) MutantExecutorDealer {
		m.progress = p

		return m
	}
}
