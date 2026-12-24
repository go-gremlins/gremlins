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
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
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
		"calc/calc.go:Acc.Add:RETURN_BOOL#1",
		"calc/calc.go:Acc.Add:RETURN_BOOL#2",
		"calc/calc.go:Max:CONDITIONALS_BOUNDARY#1",
		"calc/calc.go:Max:CONDITIONALS_NEGATION#1",
		"calc/calc.go:limit:ARITHMETIC_BASE#1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

// The report carries the function and package on their own, so an agent need not parse the ID.
func TestMutantFunctionAndPackage(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fsys := fstest.MapFS{"calc/calc.go": {Data: []byte(idSource)}}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(fsys))
	res := mut.Run(context.Background())
	if len(res.Mutants) == 0 {
		t.Fatal("want mutants")
	}
	for _, m := range res.Mutants {
		if want := strings.Split(m.ID(), ":")[1]; m.Function() != want {
			t.Errorf("%s: want function %q, got %q", m.ID(), want, m.Function())
		}
		if m.Pkg() != "example.com/calc" {
			t.Errorf("%s: want package example.com/calc, got %q", m.ID(), m.Pkg())
		}
		if m.Outcome() != (mutator.Outcome{}) {
			t.Errorf("%s: want no outcome without a reason to skip it, got %+v", m.ID(), m.Outcome())
		}
	}
}

func TestEveryMutantKnowsItsSource(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fsys := fstest.MapFS{"calc/calc.go": {Data: []byte(idSource)}}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(fsys))
	res := mut.Run(context.Background())
	if len(res.Mutants) == 0 {
		t.Fatal("want mutants")
	}
	for _, m := range res.Mutants {
		c := m.Change()
		if string(c.Source) != idSource {
			t.Fatalf("%s: want the file's content, got %q", m.ID(), c.Source)
		}
		if c.Text == idSource[c.From:c.To] {
			t.Errorf("%s: changes nothing", m.ID())
		}
	}
}

// A mutant a directive suppresses carries the directive's note.
func TestSuppressedMutantCarriesTheDirectiveNote(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	src := "package calc\n\nfunc Max(a, b int) bool {\n\treturn a > b //nomutant:all checked by the caller\n}\n"
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fsys := fstest.MapFS{"calc/calc.go": {Data: []byte(src)}}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(fsys))
	res := mut.Run(context.Background())
	if len(res.Mutants) == 0 {
		t.Fatal("want mutants")
	}
	for _, m := range res.Mutants {
		want := mutator.Outcome{Reason: mutator.ReasonSuppressed, Detail: "checked by the caller"}
		if m.Status() != mutator.Skipped || m.Outcome() != want {
			t.Errorf("%s: want SKIPPED with %+v, got %s with %+v", m.ID(), want, m.Status(), m.Outcome())
		}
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

func TestWithMutantIDRunsOnlyThatMutant(t *testing.T) {
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "calc"}
	fsys := fstest.MapFS{
		"calc.go":       {Data: []byte(idSource)},
		"other.go":      {Data: []byte("package calc\n\nfunc Max(a, b int) bool { return a > b }\n")},
		"sub/nested.go": {Data: []byte("package sub\n\nfunc Max(a, b int) bool { return a > b }\n")},
	}
	want := "calc/calc.go:Max:CONDITIONALS_BOUNDARY#1"
	jds := newJobDealerStub(t)
	mut := engine.New(mod, engine.CodeData{}, jds, engine.WithDirFs(fsys), engine.WithMutantIDs(want))
	res := mut.Run(context.Background())

	if len(res.Mutants) != 1 || res.Mutants[0].ID() != want {
		ids := make([]string, 0, len(res.Mutants))
		for _, m := range res.Mutants {
			ids = append(ids, m.ID())
		}
		t.Errorf("want only %s, got %q", want, ids)
	}
}

func TestWithMutantIDRunsTheMutantWithoutCoverage(t *testing.T) {
	viperSet(map[string]any{})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	src := "package calc\n\nfunc Max(a, b int) bool { return a > b }\n\n//nomutant:all\nfunc Min(a, b int) bool { return a < b }\n"
	fsys := fstest.MapFS{"calc.go": {Data: []byte(src)}}
	testCases := map[string]mutator.Status{
		"calc.go:Max:CONDITIONALS_BOUNDARY#1": mutator.Runnable,
		"calc.go:Min:CONDITIONALS_BOUNDARY#1": mutator.Skipped,
	}
	for id, want := range testCases {
		mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(fsys), engine.WithMutantIDs(id))
		res := mut.Run(context.Background())
		if len(res.Mutants) != 1 || res.Mutants[0].Status() != want {
			t.Errorf("%s: want one %s mutant, got %v", id, want, res.Mutants)
		}
	}
}

func TestWithMutantIDsRunsEachOfThem(t *testing.T) {
	viperSet(map[string]any{})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fsys := fstest.MapFS{
		"a/a.go": {Data: []byte("package a\n\nfunc Max(a, b int) bool { return a > b }\n")},
		"b/b.go": {Data: []byte("package b\n\nfunc Max(a, b int) bool { return a > b }\n")},
	}
	want := []string{"a/a.go:Max:CONDITIONALS_BOUNDARY#1", "b/b.go:Max:CONDITIONALS_NEGATION#1"}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(fsys), engine.WithMutantIDs(want...))
	var got []string
	for _, m := range mut.Run(context.Background()).Mutants {
		got = append(got, m.ID())
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestWithMutantIDsFollowsTheCoverageItIsGiven(t *testing.T) {
	viperSet(map[string]any{})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fsys := fstest.MapFS{"calc.go": {Data: []byte("package calc\n\nfunc Max(a, b int) bool { return a > b }\n")}}
	codeData := engine.CodeData{Cov: coverage.Profile{}}
	mut := engine.New(mod, codeData, newJobDealerStub(t), engine.WithDirFs(fsys), engine.WithMutantIDs("calc.go:Max:CONDITIONALS_BOUNDARY#1"))
	res := mut.Run(context.Background())

	if len(res.Mutants) != 1 || res.Mutants[0].Status() != mutator.NotCovered {
		t.Errorf("want one NOT COVERED mutant, got %v", res.Mutants)
	}
}

func TestDiscoverListsEveryMutant(t *testing.T) {
	want := mutantIDs(t, ".", "calc/calc.go", idSource)
	viperSet(map[string]any{})
	defer viperReset()
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	fsys := fstest.MapFS{"calc/calc.go": {Data: []byte(idSource)}}
	mut := engine.New(mod, engine.CodeData{}, nil, engine.WithDirFs(fsys))

	found, err := mut.Discover()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range found {
		got = append(got, m.ID())
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func TestMatchMutantID(t *testing.T) {
	ids := []string{
		"a.go:F:CONDITIONALS_BOUNDARY#1",
		"a.go:F:CONDITIONALS_BOUNDARY#10",
		"a.go:F:CONDITIONALS_NEGATION#1",
		"b.go:G:INVERT_LOGICAL#1",
	}
	for i := 1; i <= 5; i++ {
		ids = append(ids, fmt.Sprintf("m.go:F:INVERT_LOGICAL#%d", i), fmt.Sprintf("n.go:F:INVERT_LOGICAL#%d", i))
	}
	ids = append(ids, "n.go:F:INVERT_LOGICAL#6")
	testCases := map[string]struct {
		prefix  string
		want    string
		wantErr string
		wantEnd bool // wantErr ends the message
	}{
		"an exact ID":                                  {prefix: "a.go:F:CONDITIONALS_NEGATION#1", want: "a.go:F:CONDITIONALS_NEGATION#1"},
		"an exact ID that prefixes another":            {prefix: "a.go:F:CONDITIONALS_BOUNDARY#1", want: "a.go:F:CONDITIONALS_BOUNDARY#1"},
		"a unique prefix":                              {prefix: "b.go", want: "b.go:G:INVERT_LOGICAL#1"},
		"an ambiguous prefix names the match":          {prefix: "a.go:F:CONDITIONALS_B", wantErr: "matches 2 mutants: a.go:F:CONDITIONALS_BOUNDARY#1, a.go:F:CONDITIONALS_BOUNDARY#10"},
		"five matches are all listed":                  {prefix: "m.go", wantErr: "m.go:F:INVERT_LOGICAL#4, m.go:F:INVERT_LOGICAL#5", wantEnd: true},
		"more than five end the list with an ellipsis": {prefix: "n.go", wantErr: "n.go:F:INVERT_LOGICAL#5, ..."},
		"an unknown ID":                                {prefix: "c.go:H:INVERT_LOGICAL#1", wantErr: `no mutant matches "c.go:H:INVERT_LOGICAL#1"`},
		"an empty ID":                                  {prefix: "", wantErr: "no mutant matches"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got, err := engine.MatchMutantID(ids, tc.prefix)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want an error containing %q, got %v", tc.wantErr, err)
				}
				if tc.wantEnd && !strings.HasSuffix(err.Error(), tc.wantErr) {
					t.Errorf("want the error to end with %q, got %v", tc.wantErr, err)
				}

				return
			}
			if err != nil || got != tc.want {
				t.Errorf("want %q, got %q (%v)", tc.want, got, err)
			}
		})
	}
}

// An ID, or a prefix, written with a mutator's old name still works until 2.0.
func TestCurrentMutantID(t *testing.T) {
	const bw = "INVERT_BWASSIGN in --mutant is deprecated, use INVERT_BITWISE_ASSIGNMENTS"
	testCases := map[string]struct {
		id, want, warning string
	}{
		"an old ID":                         {id: "m.go:F:INVERT_BWASSIGN#2", want: "m.go:F:INVERT_BITWISE_ASSIGNMENTS#2", warning: bw},
		"an old ID of a method":             {id: "m.go:T.F:INVERT_BWASSIGN#1", want: "m.go:T.F:INVERT_BITWISE_ASSIGNMENTS#1", warning: bw},
		"a prefix ending in the old name":   {id: "m.go:F:INVERT_LOOPCTRL", want: "m.go:F:INVERT_LOOP_CONTROL", warning: "INVERT_LOOPCTRL in --mutant is deprecated, use INVERT_LOOP_CONTROL"},
		"a current ID":                      {id: "m.go:F:INVERT_LOOP_CONTROL#1", want: "m.go:F:INVERT_LOOP_CONTROL#1"},
		"part of an old name":               {id: "m.go:F:INVERT_BW", want: "m.go:F:INVERT_BW"},
		"a function named after an old one": {id: "m.go:INVERT_BWASSIGN", want: "m.go:INVERT_BWASSIGN"},
		"a file":                            {id: "m.go", want: "m.go"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got, warning := engine.CurrentMutantID(tc.id)

			if got != tc.want || warning != tc.warning {
				t.Errorf("want %q with warning %q, got %q with %q", tc.want, tc.warning, got, warning)
			}
		})
	}
}
