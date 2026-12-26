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
	"fmt"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

const deferEngineSrc = `package example

func F() {
	lock()
	defer unlock()
	defer cleanup()
	work()
}
`

// A covered defer yields one REMOVE_DEFER mutant, reported at the defer
// keyword; an uncovered one is NOT COVERED.
func TestEngineFindsRemoveDeferMutants(t *testing.T) {
	t.Parallel()

	ran := stmts(deferEngineSrc, "defer unlock()")
	mutants := reasonMutants(t, deferEngineSrc, ran)

	line, col := position(deferEngineSrc, "defer unlock()", "defer")
	got, ok := mutants[fmt.Sprintf("%d:%d", line, col)]
	if !ok {
		t.Fatalf("no mutant at the covered defer (%d:%d); got %v", line, col, mutants)
	}
	var defers []mutator.Mutator
	for _, m := range got {
		if m.Type() == mutator.RemoveDefer {
			defers = append(defers, m)
		}
	}
	if len(defers) != 1 {
		t.Fatalf("want exactly one REMOVE_DEFER mutant at the covered defer, got %d", len(defers))
	}
	if defers[0].Status() != mutator.Runnable {
		t.Errorf("covered defer: want RUNNABLE, got %s", defers[0].Status())
	}
	if !strings.HasSuffix(defers[0].ID(), ":F:REMOVE_DEFER#1") {
		t.Errorf("covered defer: want ID ending :F:REMOVE_DEFER#1, got %s", defers[0].ID())
	}

	line, col = position(deferEngineSrc, "defer cleanup()", "defer")
	got, ok = mutants[fmt.Sprintf("%d:%d", line, col)]
	if !ok {
		t.Fatalf("no mutant at the uncovered defer (%d:%d); got %v", line, col, mutants)
	}
	defers = defers[:0]
	for _, m := range got {
		if m.Type() == mutator.RemoveDefer {
			defers = append(defers, m)
		}
	}
	if len(defers) != 1 {
		t.Fatalf("want exactly one REMOVE_DEFER mutant at the uncovered defer, got %d", len(defers))
	}
	if defers[0].Status() != mutator.NotCovered {
		t.Errorf("uncovered defer: want NOT COVERED, got %s", defers[0].Status())
	}
	if !strings.HasSuffix(defers[0].ID(), ":F:REMOVE_DEFER#2") {
		t.Errorf("uncovered defer: want ID ending :F:REMOVE_DEFER#2, got %s", defers[0].ID())
	}
}
