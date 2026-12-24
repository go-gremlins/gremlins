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
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

type popped struct {
	m    mutator.Mutator
	more bool
}

// popWithin pops in the background and fails the test, rather than hang it,
// when no answer comes in time.
func popWithin(t *testing.T, q *mutantQueue, d time.Duration) (popped, bool) {
	t.Helper()
	got := make(chan popped, 1)
	go func() {
		m, more := q.pop()
		got <- popped{m, more}
	}()
	select {
	case p := <-got:
		return p, true
	case <-time.After(d):
		return popped{}, false
	}
}

func TestMutantQueueKeepsOrderAndEndsOnceDrained(t *testing.T) {
	t.Parallel()
	q := &mutantQueue{ready: make(chan struct{}, 1)}
	a, b := &TokenMutator{id: "a"}, &TokenMutator{id: "b"}
	q.push(a)
	q.push(b)
	q.close()
	for _, want := range []mutator.Mutator{a, b} {
		p, ok := popWithin(t, q, 5*time.Second)
		if !ok || !p.more || p.m != want {
			t.Fatalf("pop = %v, %v (answered %v), want %v", p.m, p.more, ok, want)
		}
	}
	if p, ok := popWithin(t, q, 5*time.Second); !ok || p.more {
		t.Fatalf("pop of a closed, drained queue = %v (answered %v), want false", p.more, ok)
	}
}

func TestMutantQueueWaitsForAPush(t *testing.T) {
	t.Parallel()
	q := &mutantQueue{ready: make(chan struct{}, 1)}
	got := make(chan popped, 1)
	go func() {
		m, more := q.pop()
		got <- popped{m, more}
	}()
	select {
	case p := <-got:
		t.Fatalf("pop of an empty open queue returned %v, %v", p.m, p.more)
	case <-time.After(50 * time.Millisecond):
	}
	a := &TokenMutator{id: "a"}
	q.push(a)
	select {
	case p := <-got:
		if !p.more || p.m != a {
			t.Fatalf("pop = %v, %v, want the pushed mutant", p.m, p.more)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pop did not wake for a push")
	}
	q.close()
	if p, ok := popWithin(t, q, 5*time.Second); !ok || p.more {
		t.Fatalf("pop after close = %v (answered %v), want false", p.more, ok)
	}
}
