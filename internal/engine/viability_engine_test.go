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
	"go/token"
	"os"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// recordingViability judges nothing viable, and records the files it was asked about.
type recordingViability struct {
	asked map[string]bool
	mu    sync.Mutex
}

func (r *recordingViability) Viable(pos token.Position, _ token.Token) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked[pos.Filename] = true

	return false
}

func (r *recordingViability) ViableEdits(file string, _ []mutator.Edit) bool {
	return r.Viable(token.Position{Filename: file}, token.ILLEGAL)
}

// viabilityRun runs the engine over two copies of the add fixture with a
// recordingViability, and returns the mutants and the files it was asked about.
func viabilityRun(t *testing.T, codeData engine.CodeData, opts ...engine.Option) ([]mutator.Mutator, map[string]bool) {
	t.Helper()
	src, err := os.ReadFile("testdata/fixtures/add_go")
	if err != nil {
		t.Fatal(err)
	}
	sys := fstest.MapFS{"changed.go": {Data: src}, "unchanged.go": {Data: src}}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()

	via := &recordingViability{asked: map[string]bool{}}
	opts = append([]engine.Option{engine.WithDirFs(sys), engine.WithViability(via)}, opts...)
	mut := engine.New(mod, codeData, newJobDealerStub(t), opts...)

	return mut.Run(context.Background()).Mutants, via.asked
}

// Outside a --diff every mutant is skipped, so whether it compiles is not
// asked: each answer type-checks a whole package.
func TestADiffRunAsksViabilityOnlyInsideTheDiff(t *testing.T) {
	t.Parallel()
	codeData := engine.CodeData{Diff: diff.Diff{"changed.go": {{StartLine: 1, EndLine: 100}}}}
	mutants, asked := viabilityRun(t, codeData)

	if d := cmp.Diff(map[string]bool{"changed.go": true}, asked); d != "" {
		t.Errorf("want viability asked about the diff only (-want +got):\n%s", d)
	}
	if len(mutants) == 0 {
		t.Fatal("want the mutants outside the diff reported")
	}
	for _, m := range mutants {
		if m.Position().Filename == "changed.go" {
			t.Errorf("want a non-viable mutant in the diff dropped, got %s at %s", m.Status(), m.Position())
		}
		if m.Status() != mutator.Skipped {
			t.Errorf("want %s at %s skipped, got %s", m.Type(), m.Position(), m.Status())
		}
	}
}

// A mutant selected by ID is built whatever the check would say, so the ID
// --mutant resolved always names a mutant.
func TestAMutantSelectedByIDIsNotAskedAboutViability(t *testing.T) {
	t.Parallel()
	id := "changed.go:main:ARITHMETIC_BASE#1"
	mutants, asked := viabilityRun(t, engine.CodeData{}, engine.WithMutantIDs(id))

	if len(asked) != 0 {
		t.Errorf("want no viability question, asked about %v", asked)
	}
	if len(mutants) != 1 || mutants[0].ID() != id {
		t.Errorf("want only %s, got %s", id, describe(mutants))
	}
}

// Only a mutation that can stop the code compiling is checked: a comparison
// swapped for another is defined on the same operands, so it costs no
// type-check.
func TestAMutationThatAlwaysCompilesIsNotAskedAboutViability(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("testdata/fixtures/geq_go")
	if err != nil {
		t.Fatal(err)
	}
	sys := fstest.MapFS{"geq.go": {Data: src}}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()

	via := &recordingViability{asked: map[string]bool{}}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys), engine.WithViability(via))
	mutants := mut.Run(context.Background()).Mutants

	if len(mutants) == 0 || len(via.asked) != 0 {
		t.Errorf("want the comparison mutants kept unasked, got %d mutants, asked about %v", len(mutants), via.asked)
	}
}
