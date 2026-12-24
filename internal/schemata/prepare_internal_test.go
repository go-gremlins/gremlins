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

package schemata

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TestNetFailedChecksTheMutantsOwnPackage holds the mutants of a package
// whose rewritten files failed to write -- BuildAll records that error under
// the package itself -- to the per-mutant path even when their selection
// names only a dependent package that built: no binary compiles them in.
func TestNetFailedChecksTheMutantsOwnPackage(t *testing.T) {
	t.Parallel()
	const writeErr = "schemata: write p/p.go: permission denied"
	testCases := map[string]struct {
		need   map[string][]string
		failed map[string]string
		want   []string
		// red, before and wantRed: the red packages, reasons the mutants
		// already had, and the red package each should name (nil: none).
		red     map[string]bool
		before  []string
		wantRed []string
	}{
		"own_package_write_failed_selection_only_dependent": {
			need:   map[string][]string{"m/p": {"m/dep"}, "m/q": {"m/q"}},
			failed: map[string]string{"m/p": writeErr},
			want:   []string{writeErr, writeErr, ""},
		},
		"selected_package_failed": {
			need:   map[string][]string{"m/p": {"m/dep"}, "m/q": {"m/q"}},
			failed: map[string]string{"m/dep": "build failed"},
			want:   []string{"build failed", "build failed", ""},
		},
		"nothing_failed": {
			need: map[string][]string{"m/p": {"m/dep"}, "m/q": {"m/q"}},
			want: []string{"", "", ""},
		},
		// The red package is the likelier cause, and the one logged.
		"a_red_selected_package_wins_over_an_earlier_build_failure": {
			need:    map[string][]string{"m/p": {"m/dep"}, "m/q": {"m/q"}},
			failed:  map[string]string{"m/p": "build failed", "m/dep": nullFailed + "--- FAIL: TestX"},
			red:     map[string]bool{"m/dep": true},
			want:    []string{nullFailed + "--- FAIL: TestX", nullFailed + "--- FAIL: TestX", ""},
			wantRed: []string{"m/dep", "m/dep", ""},
		},
		"a_red_package_wins_over_a_reason_already_given": {
			need:    map[string][]string{"m/p": {"m/p"}, "m/q": {"m/q"}},
			failed:  map[string]string{"m/q": nullFailed + "boom"},
			red:     map[string]bool{"m/q": true},
			before:  []string{"", "", "schemata: no mutation site"},
			want:    []string{"", "", nullFailed + "boom"},
			wantRed: []string{"", "", "m/q"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &preparer{
				muts:    make([]mutator.Mutator, 3),
				reasons: make([]string, 3),
				red:     make([]string, 3),
				pkgOf:   []string{"m/p", "m/p", "m/q"},
			}
			copy(p.reasons, tc.before)
			p.netFailed(tc.need, tc.failed, tc.red)
			for i, want := range tc.want {
				if p.reasons[i] != want {
					t.Errorf("mutant %d (%s): reason %q, want %q", i, p.pkgOf[i], p.reasons[i], want)
				}
				if wantRed := append(tc.wantRed, "", "", "")[i]; p.red[i] != wantRed {
					t.Errorf("mutant %d (%s): red %q, want %q", i, p.pkgOf[i], p.red[i], wantRed)
				}
			}
		})
	}
}

// TestNetFailedSkipsMutantsWithoutAPackage checks that a mutant whose package
// did not load is left to its own reason, and the mutants after it are still
// netted.
func TestNetFailedSkipsMutantsWithoutAPackage(t *testing.T) {
	t.Parallel()
	p := &preparer{
		muts:    make([]mutator.Mutator, 2),
		reasons: []string{"no package loaded", ""},
		red:     make([]string, 2),
		pkgOf:   []string{"", "m/p"},
	}
	p.netFailed(map[string][]string{"m/p": {"m/p"}}, map[string]string{"m/p": "build failed"}, nil)
	if want := []string{"no package loaded", "build failed"}; !slices.Equal(p.reasons, want) {
		t.Errorf("reasons %q, want %q", p.reasons, want)
	}
}

// TestNullCheck checks the null run of every binary, in its package's
// directory: a pass, a pass on the retry, a red test, a run that could not
// start and a package outside the module, each followed by the rest.
func TestNullCheck(t *testing.T) {
	t.Parallel()
	root := filepath.Join(string(filepath.Separator), "m")
	p := &preparer{mod: gomodule.GoModule{Name: "m", Root: root}}
	b := &Build{Binaries: map[string]string{
		"a.example/x": "x.test", "m/flaky": "flaky.test", "m/nostart": "nostart.test", "m/ok": "ok.test", "m/red": "red.test",
	}}
	calls := map[string]int{}
	nullRun := func(_ *Build, bin, dir string) error {
		calls[bin]++
		if want := filepath.Join(root, strings.TrimSuffix(bin, ".test")); dir != want {
			return fmt.Errorf("%s run in %s, want %s", bin, dir, want)
		}
		switch {
		case bin == "nostart.test":
			return fmt.Errorf("%w: no overlay", ErrNoNullRun)
		case bin == "red.test", bin == "flaky.test" && calls[bin] == 1:
			return errors.New("--- FAIL: TestX\nmore")
		}

		return nil
	}
	failed, red := map[string]string{}, map[string]bool{}
	if err := p.nullCheck(context.Background(), b, failed, red, nullRun); err != nil {
		t.Fatal(err)
	}
	wantFailed := map[string]string{
		"a.example/x": "schemata: a.example/x is not a package of module m",
		"m/nostart":   "schemata: no null run: no overlay",
		"m/red":       nullFailed + "--- FAIL: TestX",
	}
	if !maps.Equal(failed, wantFailed) {
		t.Errorf("failed %q, want %q", failed, wantFailed)
	}
	if !maps.Equal(red, map[string]bool{"m/red": true}) {
		t.Errorf("red %v, want only m/red", red)
	}
	wantCalls := map[string]int{"flaky.test": 2, "nostart.test": 2, "ok.test": 1, "red.test": 2}
	if !maps.Equal(calls, wantCalls) {
		t.Errorf("null runs %v, want %v", calls, wantCalls)
	}
}

// TestLoadPattern checks the pattern of a directory under the module root,
// and that one outside it has none.
func TestLoadPattern(t *testing.T) {
	t.Parallel()
	root := filepath.Join(string(filepath.Separator), "m", "x")
	cases := map[string]struct {
		root, dir, want string
		ok              bool
	}{
		"the_root":       {root: root, dir: root, want: "./.", ok: true},
		"below":          {root: root, dir: filepath.Join(root, "a", "b"), want: "./a/b", ok: true},
		"the_parent":     {root: root, dir: filepath.Dir(root)},
		"a_sibling":      {root: root, dir: filepath.Join(filepath.Dir(root), "y")},
		"a_dotted_child": {root: root, dir: filepath.Join(root, "..a"), want: "./..a", ok: true},
		"relative_dir":   {root: root, dir: "a"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := loadPattern(tc.root, tc.dir)
			if got != tc.want || ok != tc.ok {
				t.Errorf("loadPattern(%s, %s) = %q, %v; want %q, %v", tc.root, tc.dir, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestShortReason checks the cut of a reason to its first line and at most
// shortReasonLimit bytes, never inside a character.
func TestShortReason(t *testing.T) {
	t.Parallel()
	limit := strings.Repeat("a", shortReasonLimit)
	cases := map[string]struct{ in, want string }{
		"short":                 {in: "boom", want: "boom"},
		"first_line":            {in: "boom\nmore", want: "boom"},
		"at_the_limit":          {in: limit, want: limit},
		"past_the_limit":        {in: limit + "b", want: limit},
		"character_at_the_edge": {in: limit[1:] + "é", want: limit[1:]},
		"character_before_it":   {in: limit[2:] + "é" + "b", want: limit[2:] + "é"},
		"no_character_start":    {in: strings.Repeat("\x80", shortReasonLimit+1), want: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := shortReason(tc.in); got != tc.want {
				t.Errorf("shortReason = %q (%d bytes), want %q (%d bytes)", got, len(got), tc.want, len(tc.want))
			}
		})
	}
}

// fakeMutant is a mutant with only a position, a type and edits.
type fakeMutant struct {
	mutator.Mutator
	pos   token.Position
	typ   mutator.Type
	edits []mutator.Edit
}

func (m fakeMutant) Position() token.Position { return m.pos }
func (m fakeMutant) Type() mutator.Type       { return m.typ }
func (m fakeMutant) Edits() []mutator.Edit    { return m.edits }

// TestSitesKeepsGoingAfterAMutantItCannotPlace checks that a mutant at no
// operator, a mutant moved by a line directive and a second mutant at one
// operator each leave the mutants after them to their own sites.
func TestSitesKeepsGoingAfterAMutantItCannotPlace(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(string(filepath.Separator), "m", "p")
	src := "package p\n\nfunc F(a, b int) int { return a + b /*line p.go:3:5*/- a }\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(dir, "p.go"), src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	opAt := func(op string) token.Position {
		return fset.PositionFor(f.Pos()+token.Pos(strings.Index(src, op)), false)
	}
	plus := opAt("+")
	minus := fset.PositionFor(f.Pos()+token.Pos(strings.Index(src, "-")), true)
	nowhere := plus
	nowhere.Column = 1
	muts := []mutator.Mutator{
		fakeMutant{pos: nowhere, typ: mutator.ArithmeticBase},
		fakeMutant{pos: minus, typ: mutator.ArithmeticBase},
		fakeMutant{pos: plus, typ: mutator.ArithmeticBase},
		fakeMutant{pos: plus, typ: mutator.InvertNegatives},
		fakeMutant{pos: plus, typ: mutator.ConditionalsBoundary},
	}
	if minus.Filename != filepath.Join(dir, "p.go") || minus.Line != 3 || minus.Column != 5 {
		t.Fatalf("the directive moves '-' to %v, want p.go:3:5", minus)
	}
	p := &preparer{mod: gomodule.GoModule{Root: "/"}, muts: muts, reasons: make([]string, len(muts))}
	lp := &packages.Package{Fset: fset, Syntax: []*ast.File{f}}
	sites := p.sites(lp, []int{0, 1, 2, 3, 4})
	if len(sites) != 1 || len(sites[0].Muts) != 3 {
		t.Fatalf("sites %+v, want the + with its three mutants", sites)
	}
	for i, want := range []string{"no mutation site", "line directive", "", "", ""} {
		if !strings.Contains(p.reasons[i], want) || (want == "") != (p.reasons[i] == "") {
			t.Errorf("mutant %d: reason %q, want one naming %q", i, p.reasons[i], want)
		}
	}
}

// TestFallbackLogKeepsErrorsForWhatIsBroken holds an expected fallback to the
// information log, which --silent hides.
func TestFallbackLogKeepsErrorsForWhatIsBroken(t *testing.T) {
	for reason, want := range map[string]string{
		ErrUnsupported.Error() + ": constant +":     "",
		errNotViable.Error() + ": duplicate case 1": "",
		nullFailed + "boom":                         "WARNING: x\n",
		"build of p: exit status 1":                 "ERROR: x\n",
	} {
		t.Run(reason, func(t *testing.T) {
			var out, eOut bytes.Buffer
			log.Init(&out, &eOut)
			defer log.Reset()

			fallbackLog(reason)("x\n")

			if eOut.String() != want || (out.String() == "x\n") != (want == "") {
				t.Errorf("got information %q and errors %q, want errors %q", out.String(), eOut.String(), want)
			}
		})
	}
}
