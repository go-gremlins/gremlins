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

// These tests build and run Go programs. The gremlins self-check runs a
// package's tests once per mutant, so .gremlins.yaml leaves them out.

package schemata_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestPrepare is not parallel: it captures the process-wide log.
func TestPrepare(t *testing.T) {
	mod := prepareModule(t)
	in := streamMutants(t, mod)
	workDir := t.TempDir()
	runs := &nullRuns{fail: func(pkgDir string, call int) error {
		switch filepath.Base(pkgDir) {
		case "a":
			if call == 1 {
				return errors.New("flaky once")
			}
		case "c":
			return errors.New("boom first line\nsecond line")
		}

		return nil
	}}

	var out, eOut bytes.Buffer
	log.Init(&out, &eOut)
	defer log.Reset()

	before := gomodule.TakeSnapshot(mod.Root)
	plan, err := schemata.Prepare(context.Background(), mod, workDir, "", in, ownPackage, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkBuiltInModule(t, mod, before, plan)
	checkAccounting(t, in, plan)

	g := byPkg(plan)
	placed, netted, reasons := g.placed, g.netted, g.reasons
	a, b, c := prepareMod+"/a", prepareMod+"/b", prepareMod+"/c"
	if got := strings.Join(placed[a], ","); got != "ARITHMETIC_BASE,FLIP_BOOLEANS,FLIP_BOOLEANS" {
		t.Errorf("placed in a = %s, want ARITHMETIC_BASE and Bump's two FLIP_BOOLEANS (retried null run passes)", got)
	}
	if got := strings.Join(netted[a], ","); got != "INVERT_ASSIGNMENTS,REMOVE_SELF_ASSIGNMENTS" {
		t.Errorf("netted in a = %s, want the unsupported += mutants", got)
	}
	for _, r := range reasons[a] {
		if !strings.Contains(r, schemata.ErrUnsupported.Error()) {
			t.Errorf("a's netted reason %q does not name the unsupported site", r)
		}
	}
	if got := strings.Join(placed[b], ","); got != "INVERT_NEGATIVES,ARITHMETIC_BASE" {
		t.Errorf("placed in b = %s, want both mutants of its '-' (its test reads the original source)", got)
	}
	if len(placed[c]) != 0 || len(netted[c]) != 2 {
		t.Errorf("c: placed %v netted %v, want both mutants netted", placed[c], netted[c])
	}
	for _, r := range reasons[c] {
		if r != "null-mutant run failed: boom first line" {
			t.Errorf("c's netted reason = %q", r)
		}
	}

	// One null run per built binary, in the original package directory; a
	// second only after a failure.
	for _, tc := range []struct {
		dir   string
		calls int
	}{{"a", 2}, {"b", 1}, {"c", 2}} {
		dir := filepath.Join(mod.Root, tc.dir)
		if runs.calls[dir] != tc.calls {
			t.Errorf("null runs in %s = %d, want %d", dir, runs.calls[dir], tc.calls)
		}
	}
	for _, p := range []string{a, b, c} {
		bin, ok := plan.Build.Binaries[p]
		if !ok {
			t.Fatalf("no binary for %s", p)
		}
		if !strings.HasPrefix(bin, workDir) || !strings.HasPrefix(plan.Build.Src, workDir) {
			t.Errorf("build output %s / %s is outside workDir %s", bin, plan.Build.Src, workDir)
		}
		// The null run gets the build, for the overlay its go commands need.
		got := runs.builds[bin]
		if got == nil || got.Dir != plan.Build.Dir || got.Src != plan.Build.Src || got.Binaries[p] != bin || !slices.Equal(got.Rewritten, plan.Build.Rewritten) {
			t.Errorf("null run of %s was handed build %+v, want %+v", p, got, plan.Build)
		}
	}
	checkBesideRewrittenFails(t, mod, plan, b)

	if !strings.Contains(out.String(), "schemata: built 3 packages in ") {
		t.Errorf("info log lacks the build line:\n%s", out.String())
	}
	if !strings.Contains(out.String(), fmt.Sprintf("schemata: %d mutants placed, %d netted", len(plan.Placed), len(plan.Netted))) {
		t.Errorf("info log lacks the counts:\n%s", out.String())
	}
	checkPlacedLogged(t, out.String(), plan)
	checkNettedLogged(t, out.String(), eOut.String(), plan)
}

// checkNettedLogged requires a line for each netted mutant, in info alone when
// its site is unsupported, which --silent hides, and in errs alone otherwise.
func checkNettedLogged(t *testing.T, info, errs string, plan schemata.Plan) {
	t.Helper()
	for _, n := range plan.Netted {
		want, other := errs, info
		if strings.HasPrefix(n.Reason, schemata.ErrUnsupported.Error()) {
			want, other = other, want
		}
		line := nettedLine(n, n.Reason)
		if !strings.Contains(want, line) || strings.Contains(other, line) {
			t.Errorf("%q is not in its log alone\ninfo:\n%s\nerror:\n%s", line, info, errs)
		}
	}
}

func TestPrepareNets(t *testing.T) {
	t.Parallel()
	a, b := prepareMod+"/a", prepareMod+"/b"
	testCases := map[string]struct {
		testPkgs func(string) []string
		mutate   func([]mutator.Mutator) []mutator.Mutator
		// wantNetted maps a package to a substring every netted reason of
		// it contains; its placeable mutants must all be netted.
		wantNetted map[string]string
		wantPlaced []string
	}{
		"a mutant whose test package fails to build": {
			testPkgs: func(p string) []string {
				if p == a {
					return []string{p, prepareMod + "/nosuch"}
				}

				return []string{p}
			},
			wantNetted: map[string]string{a: "nosuch"},
			wantPlaced: []string{b},
		},
		"a mutant at no operator of the loaded source": {
			mutate: func(in []mutator.Mutator) []mutator.Mutator {
				for i, m := range in {
					if m.Pkg() == b {
						in[i] = movedMutant{Mutator: m, line: 999}
					}
				}

				return in
			},
			wantNetted: map[string]string{b: "no mutation site"},
			wantPlaced: []string{a},
		},
		// Only that package's mutants are netted: the other's are placed.
		"a mutant in a directory outside the module root": {
			mutate: func(in []mutator.Mutator) []mutator.Mutator {
				outside := filepath.Join(os.TempDir(), "gremlins-outside-the-module", "x.go")
				for i, m := range in {
					if m.Pkg() == b {
						in[i] = movedMutant{Mutator: m, file: outside}
					}
				}

				return in
			},
			wantNetted: map[string]string{b: "is not under the module root"},
			wantPlaced: []string{a},
		},
		"a mutant whose import path is not its directory's": {
			mutate: func(in []mutator.Mutator) []mutator.Mutator {
				for i, m := range in {
					if m.Pkg() == b {
						in[i] = movedMutant{Mutator: m, pkg: prepareMod + "/elsewhere"}
					}
				}

				return in
			},
			wantNetted: map[string]string{prepareMod + "/elsewhere": "elsewhere"},
			wantPlaced: []string{a},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mod := prepareModule(t)
			in := streamMutants(t, mod)
			var kept []mutator.Mutator
			for _, m := range in {
				if m.Pkg() != prepareMod+"/c" && m.Type() != mutator.InvertAssignments && m.Type() != mutator.RemoveSelfAssignments {
					kept = append(kept, m)
				}
			}
			if tc.mutate != nil {
				kept = tc.mutate(kept)
			}
			testPkgs := tc.testPkgs
			if testPkgs == nil {
				testPkgs = ownPackage
			}
			runs := &nullRuns{}
			plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", kept, testPkgs, 2*time.Minute, 0, runs.run)
			if err != nil {
				t.Fatal(err)
			}
			checkAccounting(t, kept, plan)
			g := byPkg(plan)
			placed, netted, reasons := g.placed, g.netted, g.reasons
			for p, want := range tc.wantNetted {
				if len(placed[p]) != 0 || len(netted[p]) == 0 {
					t.Errorf("%s: placed %v netted %v, want all netted", p, placed[p], netted[p])
				}
				for _, r := range reasons[p] {
					if !strings.Contains(r, want) {
						t.Errorf("%s netted with %q, want it to contain %q", p, r, want)
					}
				}
			}
			for _, p := range tc.wantPlaced {
				if len(netted[p]) != 0 || len(placed[p]) == 0 {
					t.Errorf("%s: placed %v netted %v (%v), want all placed", p, placed[p], netted[p], reasons[p])
				}
			}
		})
	}
}

func TestPrepareWithNothingToPlace(t *testing.T) {
	t.Parallel()
	runs := &nullRuns{}
	plan, err := schemata.Prepare(context.Background(), prepareModule(t), t.TempDir(), "", nil, ownPackage, time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Placed) != 0 || len(plan.Netted) != 0 || len(plan.Build.Binaries) != 0 || len(runs.calls) != 0 {
		t.Errorf("empty input gave %+v and %d null runs", plan, len(runs.calls))
	}
}

func TestPrepareStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	mod := prepareModule(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runs := &nullRuns{}
	if _, err := schemata.Prepare(ctx, mod, t.TempDir(), "", streamMutants(t, mod), ownPackage, time.Minute, 0, runs.run); !errors.Is(err, context.Canceled) {
		t.Errorf("Prepare on a cancelled context: err = %v, want context.Canceled", err)
	}
}

// TestPrepareBuildSet checks that Prepare builds exactly the packages the
// mutants select: an unselected package of a mutant is not built, a mutant
// whose selection is empty is netted, and a selected package with no test
// files is no failure -- its run passes without reach -- and no binary.
func TestPrepareBuildSet(t *testing.T) {
	t.Parallel()
	mod := prepareModule(t)
	b, c, d := prepareMod+"/b", prepareMod+"/c", prepareMod+"/d"
	var in []mutator.Mutator
	for _, m := range streamMutants(t, mod) {
		if m.Pkg() == b || m.Pkg() == c || m.Pkg() == d {
			in = append(in, m)
		}
	}
	testPkgs := func(p string) []string {
		switch p {
		case b:
			return nil
		case c:
			return []string{c, d}
		default:
			return []string{prepareMod + "/a"}
		}
	}
	runs := &nullRuns{}
	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", in, testPkgs, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	g := byPkg(plan)
	if len(g.placed[b]) != 0 || len(g.netted[b]) == 0 {
		t.Errorf("b: placed %v netted %v, want all netted", g.placed[b], g.netted[b])
	}
	for _, r := range g.reasons[b] {
		if r != "no test package selected" {
			t.Errorf("b netted with %q, want %q", r, "no test package selected")
		}
	}
	for _, p := range []string{c, d} {
		if len(g.netted[p]) != 0 || len(g.placed[p]) == 0 {
			t.Errorf("%s: placed %v netted %v (%v), want all placed", p, g.placed[p], g.netted[p], g.reasons[p])
		}
	}
	got := slices.Sorted(maps.Keys(plan.Build.Binaries))
	if want := []string{prepareMod + "/a", c}; !slices.Equal(got, want) {
		t.Errorf("binaries for %v, want %v: only the selected packages with tests", got, want)
	}
	if !plan.Build.NoTests[d] || len(plan.Build.NoTests) != 1 {
		t.Errorf("NoTests = %v, want d alone", plan.Build.NoTests)
	}

	// With every mutant's selection empty, nothing is built at all.
	var onlyB []mutator.Mutator
	for _, m := range in {
		if m.Pkg() == b {
			onlyB = append(onlyB, m)
		}
	}
	plan, err = schemata.Prepare(context.Background(), mod, t.TempDir(), "", onlyB, testPkgs, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, onlyB, plan)
	if len(plan.Placed) != 0 || plan.Build.Dir != "" {
		t.Errorf("placed %d, build in %q; want nothing placed and nothing built", len(plan.Placed), plan.Build.Dir)
	}
}

// TestPrepareLogsShortReasons nets twopkgs' mutants with long reasons -- a
// null run of bad failing with a first line past 200 bytes, a build failing
// with many lines for ok -- and requires each mutant's log line to carry the
// reason's first line, cut to 200 bytes, and the full reason to be logged
// once per package.
//
// It is not parallel: it captures the process-wide log.
func TestPrepareLogsShortReasons(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("testdata", "twopkgs"))
	if err != nil {
		t.Fatal(err)
	}
	mod := gomodule.GoModule{Name: "twopkgs", Root: root, CallingDir: "."}
	in := streamMutants(t, mod)
	bad, ok := "twopkgs/bad", "twopkgs/ok"
	long := strings.Repeat("é", 150) // 300 bytes, two to a rune
	runs := &nullRuns{fail: func(pkgDir string, _ int) error {
		if filepath.Base(pkgDir) == "bad" {
			return errors.New(long + "\nsecond line")
		}

		return nil
	}}
	testPkgs := func(p string) []string {
		if p == ok {
			return []string{ok, "twopkgs/nosuch"}
		}

		return []string{p}
	}

	var out, eOut bytes.Buffer
	log.Init(&out, &eOut)
	defer log.Reset()
	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", in, testPkgs, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	g := byPkg(plan)
	for _, p := range []string{bad, ok} {
		if len(g.placed[p]) != 0 || len(g.netted[p]) < 1 {
			t.Fatalf("%s: placed %v netted %v, want all netted", p, g.placed[p], g.netted[p])
		}
	}
	if r := g.reasons[bad][0]; r != "null-mutant run failed: "+long {
		t.Errorf("bad's reason = %q, want the null run's first line whole", r)
	}
	if r := g.reasons[ok][0]; !strings.Contains(r, "\n") {
		t.Errorf("ok's reason %q is one line: the build failure proves nothing", r)
	}
	logged := eOut.String()
	for _, n := range plan.Netted {
		short, _, _ := strings.Cut(n.Reason, "\n")
		if len(short) > 200 {
			short = short[:200]
			for !utf8.ValidString(short) {
				short = short[:len(short)-1]
			}
		}
		line := nettedLine(n, short)
		if !strings.Contains(logged, line) {
			t.Errorf("error log lacks %q", line)
		}
	}
	// A red null run is a warning, a failed build an error.
	for p, level := range map[string]string{bad: "WARNING", ok: "ERROR"} {
		full := fmt.Sprintf("%s: schemata: in full, for %s: %s\n", level, p, g.reasons[p][0])
		if c := strings.Count(logged, full); c != 1 {
			t.Errorf("full reason of %s logged %d times, want once:\n%s", p, c, logged)
		}
	}
	// The build output past the first line is in the full reason alone.
	_, rest, _ := strings.Cut(g.reasons[ok][0], "\n")
	if c := strings.Count(logged, rest); c != 1 {
		t.Errorf("ok's build output logged %d times, want once", c)
	}
}

// TestPrepareStopsLoadingWhenCancelled cancels Prepare while it loads and
// type-checks the fixture's packages and requires it to return the
// context's error within two seconds: the loads must honour the context.
func TestPrepareStopsLoadingWhenCancelled(t *testing.T) {
	t.Parallel()
	mod := prepareModule(t)
	in := streamMutants(t, mod)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	runs := &nullRuns{}
	_, err := schemata.Prepare(ctx, mod, t.TempDir(), "", in, ownPackage, time.Minute, 0, runs.run)
	if el := time.Since(start); !errors.Is(err, context.Canceled) || el > 2*time.Second {
		t.Errorf("Prepare cancelled during its loads: err = %v after %s, want context.Canceled within 2s", err, el)
	}
}

// TestPrepareLineDirective holds a mutant whose position a line directive
// moves onto another operator of its own file to the per-mutant path: the
// engine names mutants by adjusted positions, and placing one at the operator
// the adjusted position names would switch the wrong operator.
func TestPrepareLineDirective(t *testing.T) {
	t.Parallel()
	src := "package l\n\nfunc Add(a, b int) int { return a + b }\nfunc Mul(a, b int) int { return a * b }\nfunc Sub(a, b int) int { return a /*line l.go:3:35*/- b }\n"
	dir := writeModule(t, map[string][]byte{
		"l/l.go": []byte(src),
		"l/l_test.go": []byte("package l\n\nimport \"testing\"\n\nfunc TestL(t *testing.T) {\n" +
			"\tif Add(2, 3) != 5 || Mul(2, 3) != 6 || Sub(3, 1) != 2 {\n\t\tt.Error(\"wrong\")\n\t}\n}\n"),
	})
	mod := gomodule.GoModule{Name: "fixture", Root: dir, CallingDir: "."}

	// Mul's and Sub's mutants, not Add's, as when Add is not covered: the
	// directive gives Sub's '-' the position of Add's '+', where
	// ARITHMETIC_BASE has a form; Mul, before the directive, is not moved.
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "l/l.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var in []mutator.Mutator
	ast.Inspect(file, func(n ast.Node) bool {
		node, ok := engine.NewTokenNode(n)
		if !ok || set.PositionFor(node.TokPos, false).Line < 4 {
			return true
		}
		mts, _ := engine.MutantTypesFor(node)
		for _, mt := range mts {
			if mt != mutator.ArithmeticBase {
				// INVERT_NEGATIVES has no form at '+': it would drop the
				// site, hiding the misplacement.
				continue
			}
			m := engine.NewTokenMutant("fixture/l", set, file, node)
			m.SetType(mt)
			m.SetStatus(mutator.Runnable)
			in = append(in, m)
		}

		return true
	})
	if len(in) == 0 {
		t.Fatal("no mutant on Sub's line")
	}
	if len(in) != 2 {
		t.Fatalf("%d mutants, want Mul's and Sub's", len(in))
	}
	if got, want := in[1].Position(), set.PositionFor(file.Pos()+token.Pos(strings.Index(src, "+")), false); got.Line != want.Line || got.Column != want.Column {
		t.Fatalf("Sub's mutant is at %v, want the position of Add's '+' %v: the fixture moves nothing", got, want)
	}

	runs := &nullRuns{}
	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", in, ownPackage, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	if len(plan.Placed) != 1 || plan.Placed[0].Mutator != in[0] {
		for _, p := range plan.Placed {
			t.Errorf("%s at %s placed", p.Mutator.Type(), p.Mutator.Position())
		}
		t.Errorf("want Mul's mutant alone placed: Sub's position names another operator")
	}
	for _, n := range plan.Netted {
		if n.Mutator != in[1] || !strings.Contains(n.Reason, "line directive") {
			t.Errorf("%s at %s netted with %q, want only Sub's, the line directive named", n.Mutator.Type(), n.Mutator.Position(), n.Reason)
		}
	}
}

// TestPrepareRelativeRoot runs Prepare over a module whose root is relative,
// as gomodule.Init gives it for a relative target: go/packages reports
// absolute directories, which must still find the mutants' packages.
//
// It is not parallel: it changes the working directory.
func TestPrepareRelativeRoot(t *testing.T) {
	t.Chdir(filepath.Join("testdata", "prepare"))
	mod := gomodule.GoModule{Name: prepareMod, Root: ".", CallingDir: "."}
	in := streamMutants(t, mod)
	runs := &nullRuns{}
	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", in, ownPackage, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	if len(plan.Placed) == 0 {
		t.Error("nothing placed under a relative module root")
	}
	for _, n := range plan.Netted {
		if strings.Contains(n.Reason, "no package loaded") {
			t.Errorf("%s at %s netted: %s", n.Mutator.Type(), n.Mutator.Position(), n.Reason)
		}
	}
	for bin, dir := range runs.dirs {
		if !filepath.IsAbs(bin) || !filepath.IsAbs(dir) {
			t.Errorf("null run of %s in %s: want absolute paths", bin, dir)
		}
	}
}

// TestARedNullRunNamesItsTestsAndOverridesOtherReasons fails a's null run every
// time, as a test red with no mutant does. Every mutant of a is then netted for
// that, including the two += mutants that would otherwise be netted as
// unsupported sites: each entry names the red package, and the log names the
// failing test.
//
// It is not parallel: it captures the process-wide log.
func TestARedNullRunNamesItsTestsAndOverridesOtherReasons(t *testing.T) {
	mod := prepareModule(t)
	in := streamMutants(t, mod)
	runs := &nullRuns{fail: func(pkgDir string, _ int) error {
		if filepath.Base(pkgDir) == "a" {
			return errors.New("a.test in a: exit status 1: --- FAIL: TestAdd (0.00s)\n" +
				"--- FAIL: TestAdd (0.00s)\n    --- FAIL: TestAdd/sub (0.00s)\n--- FAIL: TestOther (0.00s)\nFAIL\n")
		}

		return nil
	}}
	var out, eOut bytes.Buffer
	log.Init(&out, &eOut)
	defer log.Reset()

	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", in, ownPackage, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	a := prepareMod + "/a"
	n := 0
	for _, e := range plan.Netted {
		if e.Mutator.Pkg() != a {
			continue
		}
		n++
		if !schemata.NullRunFailed(e.Reason) || e.Red != a {
			t.Errorf("%s at %s: reason %q, red %q; want a null-run reason naming %s",
				e.Mutator.Type(), e.Mutator.Position(), e.Reason, e.Red, a)
		}
	}
	if n != 5 {
		t.Errorf("netted %d of a's mutants, want all 5", n)
	}
	if !strings.Contains(eOut.String(), "--- FAIL: TestAdd") {
		t.Errorf("the log does not name the failing test:\n%s", eOut.String())
	}
	// The per-mutant runner still judges these mutants: a warning, not an error.
	for line := range strings.Lines(eOut.String()) {
		if strings.Contains(line, "fail against the schema build") && !strings.HasPrefix(line, "WARNING: ") {
			t.Errorf("a red null run is not logged as a warning: %s", line)
		}
	}
}

// TestANullRunThatCouldNotStartIsNotARedTest fails b's null run before its
// binary ran, as a directory outside the module or a failed overlay does:
// nothing is known about b's tests, so its mutants take the per-mutant path,
// never a no-verdict reason.
//
// It is not parallel: it captures the process-wide log.
func TestANullRunThatCouldNotStartIsNotARedTest(t *testing.T) {
	mod := prepareModule(t)
	in := streamMutants(t, mod)
	runs := &nullRuns{fail: func(pkgDir string, _ int) error {
		if filepath.Base(pkgDir) == "b" {
			return fmt.Errorf("b.test in b: %w: overlay: disk full", schemata.ErrNoNullRun)
		}

		return nil
	}}
	var out, eOut bytes.Buffer
	log.Init(&out, &eOut)
	defer log.Reset()

	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", in, ownPackage, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	b := prepareMod + "/b"
	n := 0
	for _, e := range plan.Netted {
		if e.Mutator.Pkg() != b {
			continue
		}
		n++
		if schemata.NullRunFailed(e.Reason) || e.Red != "" || !strings.Contains(e.Reason, "disk full") {
			t.Errorf("%s: reason %q, red %q; want the setup failure, not a red test", e.Mutator.Type(), e.Reason, e.Red)
		}
	}
	if n == 0 {
		t.Error("b's mutants were not netted")
	}
}

// TestPrepareTestsReadOutsideTheModule prepares a module whose test reads a
// file beside the module, not in it, through the path runtime.Caller gives
// its own source file and through a path relative to its package directory.
// Both resolve only in the user's checkout, so the schema binary must be
// built and run there: the null run passes, the mutant switched on fails the
// test on its assertion, not on a missing file, and nothing is written into
// the module.
func TestPrepareTestsReadOutsideTheModule(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	files := map[string]string{
		"mod/go.mod":     "module outside\n\ngo 1.21\n",
		"mod/pkg/add.go": "package pkg\n\nfunc Add(a, b int) int { return a + b }\n",
		"mod/pkg/add_test.go": `package pkg

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAdd(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	for _, path := range []string{
		filepath.Join(filepath.Dir(file), "..", "..", "outside", "sum.txt"),
		filepath.Join("..", "..", "outside", "sum.txt"),
	} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.TrimSpace(string(b)); want != "5" || Add(2, 3) != 5 {
			t.Fatalf("Add(2, 3) = %d, want %s", Add(2, 3), want)
		}
	}
}
`,
		"outside/sum.txt": "5\n",
	}
	for name, content := range files {
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mod := gomodule.GoModule{Name: "outside", Root: filepath.Join(repo, "mod"), CallingDir: "."}
	in := streamMutants(t, mod)
	before := gomodule.TakeSnapshot(mod.Root)
	runs := &nullRuns{}

	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), "", in, ownPackage, 2*time.Minute, 0, runs.run)
	if err != nil {
		t.Fatal(err)
	}
	checkBuiltInModule(t, mod, before, plan)
	if len(plan.Netted) != 0 || len(plan.Placed) != 1 || plan.Placed[0].Mutator.Type() != mutator.ArithmeticBase {
		t.Fatalf("placed %v, netted %v; want the one ARITHMETIC_BASE placed", plan.Placed, plan.Netted)
	}
	pkgDir := filepath.Join(mod.Root, "pkg")
	if runs.calls[pkgDir] != 1 {
		t.Errorf("null runs in %s = %d, want 1", pkgDir, runs.calls[pkgDir])
	}

	cmd := exec.Command(plan.Build.Binaries["outside/pkg"], "-test.count=1") //nolint:gosec // G204: a binary this test built
	cmd.Dir = pkgDir
	cmd.Env = append(slicesWithout(os.Environ(), "GREMLINS_MUTANT="), fmt.Sprintf("GREMLINS_MUTANT=%d", plan.Placed[0].ID))
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "Add(2, 3) = -1, want 5") {
		t.Errorf("the mutant run: %v\n%s\nwant it to fail on Add(2, 3) = -1", err, out)
	}
	if changed := before.Changed(gomodule.TakeSnapshot(mod.Root)); len(changed) != 0 {
		t.Errorf("the mutant run changed the module: %v", changed)
	}
}

// TestPrepareBuildsWithTheRunsTags prepares a package whose every file needs
// a build tag: the load, the type-check and the build must each be given it,
// or the package has no files and its mutant is netted.
func TestPrepareBuildsWithTheRunsTags(t *testing.T) {
	t.Parallel()
	prepareTagged(t, "schematag")
}

// TestPrepareBuildsWithTheTagsInGOFLAGS is the same with the tag in GOFLAGS
// alone, which the go command reads as long as it gets no -tags.
func TestPrepareBuildsWithTheTagsInGOFLAGS(t *testing.T) {
	t.Setenv("GOFLAGS", "-tags=schematag")
	prepareTagged(t, "")
}

func prepareTagged(t *testing.T, tags string) {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":          "module tagged\n\ngo 1.21\n",
		"pkg/add.go":      "//go:build schematag\n\npackage pkg\n\nfunc Add(a, b int) int { return a + b }\n",
		"pkg/add_test.go": "//go:build schematag\n\npackage pkg\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(Add(2, 3))\n\t}\n}\n",
	}
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mod := gomodule.GoModule{Name: "tagged", Root: root, CallingDir: "."}
	in := streamMutants(t, mod)

	plan, err := schemata.Prepare(context.Background(), mod, t.TempDir(), tags, in, ownPackage, 2*time.Minute, 0, (&nullRuns{}).run)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Netted) != 0 || len(plan.Placed) != 1 {
		t.Errorf("placed %d, netted %+v; want the one mutant placed", len(plan.Placed), plan.Netted)
	}
	if plan.Build.Binaries["tagged/pkg"] == "" || len(plan.Build.NoTests) != 0 {
		t.Errorf("binaries %v, without tests %v; want tagged/pkg's test binary", plan.Build.Binaries, plan.Build.NoTests)
	}
}

// TestPrepareSlowBuildPlacesEveryMutant builds the twopkgs fixture with each
// package's build taking far longer than the per-mutant compile allowance,
// and requires every mutant placed: the per-mutant allowance bounds a
// mutant's compile, not the one schema build of the whole run.
func TestPrepareSlowBuildPlacesEveryMutant(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	in := streamMutants(t, mod)
	const allowance = 20 * time.Millisecond
	f := &fakeBuilds{realOnNil: true, answer: func(ctx context.Context, pkg string, _ int) error {
		return slowFor(ctx, pkg, 10*allowance)
	}}
	runs := &nullRuns{}
	plan, err := schemata.PrepareWith(context.Background(), mod, t.TempDir(), "", in, ownPackage, allowance, 0, runs.run, f.build)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	if len(plan.Netted) != 0 || len(plan.Placed) != len(in) {
		t.Errorf("placed %d, netted %d (%v); want all %d placed", len(plan.Placed), len(plan.Netted), byPkg(plan).reasons, len(in))
	}
}

// TestPrepareNetsABuildThatTimesOutTwice gives the build of every package a
// bound it cannot finish within, and requires each built twice, its mutants
// netted, and the reason's first line to say the build timed out.
func TestPrepareNetsABuildThatTimesOutTwice(t *testing.T) {
	t.Parallel()
	mod := twoPkgsModule(t)
	in := streamMutants(t, mod)
	f := &fakeBuilds{answer: func(ctx context.Context, pkg string, _ int) error {
		return slowFor(ctx, pkg, time.Hour)
	}}
	runs := &nullRuns{}
	plan, err := schemata.PrepareWith(context.Background(), mod, t.TempDir(), "", in, ownPackage, time.Minute, 50*time.Millisecond, runs.run, f.build)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	if len(plan.Placed) != 0 {
		t.Errorf("placed %d, want none", len(plan.Placed))
	}
	for _, n := range plan.Netted {
		first, _, _ := strings.Cut(n.Reason, "\n")
		if !strings.Contains(first, "timed out") || !strings.Contains(first, "retry") {
			t.Errorf("reason %q, want its first line to say the build timed out after a retry", first)
		}
		if !strings.Contains(n.Reason, context.DeadlineExceeded.Error()) {
			t.Errorf("reason %q lost the build's error", n.Reason)
		}
	}
	for _, pkg := range []string{"twopkgs/ok", "twopkgs/bad"} {
		if c := f.callsOf(pkg); c != 2 {
			t.Errorf("%s built %d times, want 2", pkg, c)
		}
	}
}
