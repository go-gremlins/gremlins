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
	"context"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

const idSource = `package calc

type Acc struct{ n int }

func (a *Acc) Add(x int) bool {
	a.n += x
	return a.n > 10 && x > 0
}

func Max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var limit = 1 + 2
`

// mutantIDs runs discovery over src, placed at path in a module rooted at ".",
// from the calling directory dir, and returns the IDs found, sorted.
func mutantIDs(t *testing.T, dir, path, src string) []string {
	t.Helper()
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: dir}
	fsys := fstest.MapFS{path: {Data: []byte(src)}}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(fsys))
	res := mut.Run(context.Background())
	ids := make([]string, 0, len(res.Mutants))
	for _, m := range res.Mutants {
		ids = append(ids, m.ID())
	}
	slices.Sort(ids)

	return ids
}

func TestMutantIDFormat(t *testing.T) {
	got := mutantIDs(t, ".", "calc/calc.go", idSource)
	want := []string{
		"calc/calc.go:Acc.Add:CONDITIONALS_BOUNDARY#1",
		"calc/calc.go:Acc.Add:CONDITIONALS_BOUNDARY#2",
		"calc/calc.go:Acc.Add:CONDITIONALS_NEGATION#1",
		"calc/calc.go:Acc.Add:CONDITIONALS_NEGATION#2",
		"calc/calc.go:Acc.Add:INVERT_ASSIGNMENTS#1",
		"calc/calc.go:Acc.Add:INVERT_LOGICAL#1",
		"calc/calc.go:Acc.Add:REMOVE_SELF_ASSIGNMENTS#1",
		"calc/calc.go:Max:CONDITIONALS_BOUNDARY#1",
		"calc/calc.go:Max:CONDITIONALS_NEGATION#1",
		"calc/calc.go:limit:ARITHMETIC_BASE#1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func TestMutantIDStableAcrossRuns(t *testing.T) {
	first := mutantIDs(t, ".", "calc/calc.go", idSource)
	second := mutantIDs(t, ".", "calc/calc.go", idSource)
	if !slices.Equal(first, second) {
		t.Errorf("IDs changed between runs:\n%q\n%q", first, second)
	}
}

func TestMutantIDIsRelativeToTheModuleRoot(t *testing.T) {
	fromRoot := mutantIDs(t, ".", "calc/calc.go", idSource)
	fromPkg := mutantIDs(t, "calc", "calc.go", idSource)
	if !slices.Equal(fromRoot, fromPkg) {
		t.Errorf("IDs depend on the calling directory:\n%q\n%q", fromRoot, fromPkg)
	}
}

func TestMutantIDSurvivesEditsElsewhereInTheFile(t *testing.T) {
	before := mutantIDs(t, ".", "calc/calc.go", idSource)
	// Lines move, and a new function with mutants of the same types appears above.
	edited := `package calc

// Min is new.
func Min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

type Acc struct{ n int }

func (a *Acc) Add(x int) bool {
	a.n += x
	return a.n > 10 && x > 0
}

func Max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var limit = 1 + 2
`
	after := mutantIDs(t, ".", "calc/calc.go", edited)
	for _, id := range before {
		if !slices.Contains(after, id) {
			t.Errorf("%s disappeared after an unrelated edit", id)
		}
	}
}

func TestMutantIDDistinctForEveryMutant(t *testing.T) {
	// One token, x > 0, carries both a CONDITIONALS_BOUNDARY and a CONDITIONALS_NEGATION
	// mutant, and two init functions share a name.
	src := idSource + `
func init() { _ = limit > 1 }

func init() { _ = limit > 2 }
`
	ids := mutantIDs(t, ".", "calc/calc.go", src)
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("duplicate ID %s", id)
		}
		seen[id] = true
	}
}

func TestMutantIDNamesTheDeclaration(t *testing.T) {
	src := `package calc

import "strings"

const N = 4

func (p (*Paren)) Inc() int { return p.n + 1 }

type Stack[T any] struct{ items []T }

func (s *Stack[T]) Grow() int { return len(s.items) + 1 }

func (p Pair[K, V]) Sum() int { return p.a + p.b }

var (
	a = N + 1
	b = N + 2
)

type Buf [N + 1]byte
`
	got := mutantIDs(t, ".", "calc.go", src)
	want := []string{
		"calc.go:Buf:ARITHMETIC_BASE#1",
		"calc.go:Pair.Sum:ARITHMETIC_BASE#1",
		"calc.go:Paren.Inc:ARITHMETIC_BASE#1",
		"calc.go:Stack.Grow:ARITHMETIC_BASE#1",
		"calc.go:a:ARITHMETIC_BASE#1",
		"calc.go:b:ARITHMETIC_BASE#1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func TestMutantIDOfAReceiverWithoutATypeName(t *testing.T) {
	// Go rejects a slice receiver, but the parser keeps the method, so its mutants still get an ID.
	got := mutantIDs(t, ".", "calc.go", "package calc\n\nfunc (s []int) Bad() int { return 1 + 2 }\n")
	if want := []string{"calc.go:.Bad:ARITHMETIC_BASE#1"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
