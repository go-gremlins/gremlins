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
	"path/filepath"
	"slices"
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

func (r *recordingViability) ViableEdits(file string, _ []mutator.Edit) (bool, bool) {
	return r.Viable(token.Position{Filename: file}, token.ILLEGAL), true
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

// A returned bool that is the last use of a variable or an import stays in the
// mutant, which would not compile without it, whether the run tests every
// mutant or one selected by ID. Elsewhere the constant stands alone.
func TestAReturnedLastUseStaysInTheMutant(t *testing.T) {
	const src = "package a\n\nimport \"strings\"\n\nfunc Has(m map[string]int) bool {\n\t_, ok := m[\"a\"]\n\treturn ok\n}\n\n" +
		"func Pre(s string) bool {\n\treturn strings.HasPrefix(s, \"a\")\n}\n\nfunc Pos(n int) bool {\n\treturn n > 0\n}\n"
	root := t.TempDir()
	for name, content := range map[string]string{"go.mod": "module example.com/a\n\ngo 1.22\n", "a.go": src} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true, configuration.MutantTypeEnabledKey(mutator.ReturnBool): true})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com/a", Root: root, CallingDir: "."}
	want := map[string]string{
		"a.go:Has:RETURN_BOOL#1": "true || (ok)",
		"a.go:Has:RETURN_BOOL#2": "false && (ok)",
		"a.go:Pre:RETURN_BOOL#1": `true || (strings.HasPrefix(s, "a"))`,
		"a.go:Pre:RETURN_BOOL#2": `false && (strings.HasPrefix(s, "a"))`,
		"a.go:Pos:RETURN_BOOL#1": "true",
		"a.go:Pos:RETURN_BOOL#2": "false",
	}
	changes := func(opts ...engine.Option) map[string]string {
		got := map[string]string{}
		mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), opts...)
		for _, m := range mut.Run(context.Background()).Mutants {
			if m.Type() == mutator.ReturnBool {
				got[m.ID()] = m.Change().Text
			}
		}

		return got
	}

	if d := cmp.Diff(want, changes()); d != "" {
		t.Errorf("changes (-want +got):\n%s", d)
	}
	for id, text := range want {
		if d := cmp.Diff(map[string]string{id: text}, changes(engine.WithMutantIDs(id))); d != "" {
			t.Errorf("change of %s selected by ID (-want +got):\n%s", id, d)
		}
	}
}

// returnMutants runs the engine over src, the only file of a package, and
// returns its RETURN_BOOL mutants.
func returnMutants(t *testing.T, src string, codeData engine.CodeData) []mutator.Mutator {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{"go.mod": "module example.com/a\n\ngo 1.22\n", "a.go": src} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mut := engine.New(gomodule.GoModule{Name: "example.com/a", Root: root, CallingDir: "."}, codeData, newJobDealerStub(t))

	return slices.DeleteFunc(mut.Run(context.Background()).Mutants, func(m mutator.Mutator) bool { return m.Type() != mutator.ReturnBool })
}

// In a package that can't be type-checked the plain edit might not compile, and
// the other form always does.
func TestAReturnThatCannotBeCheckedKeepsItsExpression(t *testing.T) {
	src := "package a\n\nimport \"example.com/missing\"\n\nfunc F(n int) bool {\n\treturn missing.F(n)\n}\n"
	var got []string
	for _, m := range returnMutants(t, src, engine.CodeData{}) {
		got = append(got, m.Change().Text)
	}
	slices.Sort(got)
	if d := cmp.Diff([]string{"false && (missing.F(n))", "true || (missing.F(n))"}, got); d != "" {
		t.Errorf("changes (-want +got):\n%s", d)
	}
}

// A mutant of a return is in the diff when any line it replaces changed.
func TestADiffHoldsAMultiLineReturn(t *testing.T) {
	const plain = "package a\n\nfunc F(a, b, c bool) bool {\n\treturn a &&\n\t\tb &&\n\t\tc\n}\n"
	// The compiler gives the return line 40 of a.go, and the next lines go on from there.
	const directive = "package a\n\nfunc F(a, b, c bool) bool {\n//line a.go:40\n\treturn a &&\n\t\tb &&\n\t\tc\n}\n"
	for name, tc := range map[string]struct {
		src  string
		line int
		want mutator.Status
	}{
		"before":               {plain, 3, mutator.Skipped},
		"first line":           {plain, 4, mutator.NotCovered},
		"middle line":          {plain, 5, mutator.NotCovered},
		"last line":            {plain, 6, mutator.NotCovered},
		"after":                {plain, 7, mutator.Skipped},
		"//line, last line":    {directive, 42, mutator.NotCovered},
		"//line, one past end": {directive, 43, mutator.Skipped},
	} {
		t.Run(name, func(t *testing.T) {
			mutants := returnMutants(t, tc.src, engine.CodeData{Diff: diff.Diff{"a.go": {{StartLine: tc.line, EndLine: tc.line}}}})
			if len(mutants) != 2 {
				t.Fatalf("want 2 mutants, got %d", len(mutants))
			}
			for _, m := range mutants {
				if m.Status() != tc.want {
					t.Errorf("%s is %s, want %s", m.ID(), m.Status(), tc.want)
				}
			}
		})
	}
}
