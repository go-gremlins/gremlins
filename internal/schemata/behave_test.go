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

package schemata_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestSchemaMatchesPlain runs each fixture's own test in the original, in the
// schema with no mutant on, and under each mutant in the schema and in its plain
// build. The schema must print what the other prints, and exit as it does.
func TestSchemaMatchesPlain(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			t.Parallel()
			h := harnessOf(t, fx)
			checkMutants(t, fx, h)
			original := runFixture(t, h.Original)
			if again := runFixture(t, h.Original); !bytes.Equal(again, original) {
				t.Fatalf("the original printed\n%s\nand then\n%s", original, again)
			}
			for _, line := range fx.prints {
				if !bytes.Contains(original, []byte(line+"\n")) {
					t.Errorf("the original does not print %q:\n%s", line, original)
				}
			}
			t.Run("id0", func(t *testing.T) {
				t.Parallel()
				got, reached, _ := runSchema(t, h.Schema, 0)
				if !bytes.Equal(got, original) {
					t.Errorf("the schema without a mutant printed\n%s\nthe original printed\n%s", got, original)
				}
				if reached {
					t.Error("the schema without a mutant reported a site reached")
				}
			})
			silent := make([]bool, len(h.Mutants))
			// The group ends when its parallel tests have.
			t.Run("mutants", func(t *testing.T) {
				for i, m := range h.Mutants {
					t.Run(m.String(), func(t *testing.T) {
						t.Parallel()
						want := runFixture(t, m.Plain)
						silent[i] = bytes.Equal(want, original)
						got, _, differs := runSchema(t, h.Schema, m.ID)
						if !bytes.Equal(got, want) {
							t.Errorf("the schema printed\n%s\nthe plain mutant printed\n%s", got, want)
						}
						if !differs && !bytes.Equal(got, original) {
							t.Error("the mutant changed the output without reporting a difference at its site")
						}
					})
				}
			})
			checkSilent(t, fx, h, silent)
		})
	}
}

// checkMutants requires h to hold the mutants fx says it does, and to refuse
// only the ones fx says it does.
func checkMutants(t *testing.T, fx fixture, h *harness) {
	t.Helper()
	count := map[string]int{}
	for _, m := range h.Mutants {
		count[m.Type.String()]++
		count[m.Function+" "+m.Type.String()]++
	}
	for _, mt := range fx.mutators {
		if count[mt.String()] == 0 {
			t.Errorf("the schema runs no %s mutant: give it a form, or a reason in perMutantOnly", mt)
		}
	}
	for site, want := range fx.mutants {
		if count[site] != want {
			t.Errorf("the schema runs %d mutants of %s, want %d", count[site], site, want)
		}
	}
	if !maps.Equal(h.Refused, fx.refused) {
		t.Errorf("the schema has no form for %v, want %v", h.Refused, fx.refused)
	}
}

// checkSilent requires the mutants of h that print what the original prints,
// which silent marks, to be the ones fx says do.
func checkSilent(t *testing.T, fx fixture, h *harness, silent []bool) {
	t.Helper()
	found := map[string][]string{}
	for i, m := range h.Mutants {
		if silent[i] {
			site := m.Function + " " + m.Type.String()
			found[site] = append(found[site], m.String())
		}
	}
	for site, muts := range found {
		if len(muts) != fx.silent[site] {
			t.Errorf("%d mutants of %s print what the original prints, want %d: "+
				"have TestPrint call it with values that tell them apart, or add them to silent: %v",
				len(muts), site, fx.silent[site], muts)
		}
	}
	for site, want := range fx.silent {
		if len(found[site]) == 0 {
			t.Errorf("no mutant of %s prints what the original prints, want %d", site, want)
		}
	}
}

// runFixture runs TestPrint in the fixture test binary bin and returns its output ending
// in its exit code, which gremlins judges a mutant by: a mutant that panics
// or exits must do so in the schema as in the plain mutant.
func runFixture(t *testing.T, bin string, env ...string) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.run=^TestPrint$", "-test.timeout=20s")
	cmd.Env = append(withoutMutant(), env...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && (ctx.Err() != nil || !errors.As(err, &exit)) {
		t.Fatalf("run %s: %v\n%s", bin, err, out)
	}

	if cmd.ProcessState.ExitCode() == memoryExit || bytes.Contains(out, []byte("panic: test timed out")) {
		t.Fatalf("%s does not end: a fixture's functions must, under every mutant\n%.2000s", bin, out)
	}

	// A panic's stack differs between two builds.
	if i := bytes.Index(out, []byte("\ngoroutine ")); i >= 0 {
		out = out[:i+1]
	}

	return fmt.Appendf(anyPanic(out), "exit code %d\n", cmd.ProcessState.ExitCode())
}

// runSchema runs the schema binary bin with mutant id switched on, and
// returns its output, whether it reported the mutant's site reached, and
// whether it reported a difference there.
func runSchema(t *testing.T, bin string, id int) ([]byte, bool, bool) {
	t.Helper()
	reach := filepath.Join(t.TempDir(), "reached")
	out := runFixture(t, bin, "GREMLINS_MUTANT="+strconv.Itoa(id), "GREMLINS_REACHED="+reach)
	info, err := os.Stat(reach)

	return out, err == nil, err == nil && info.Size() > 0
}

var panicMessage = regexp.MustCompile(`panic: [^\n|]*`)

// anyPanic returns out without what its panics say. Which of two panics in a
// statement comes first may differ in the schema: see inOrder.
func anyPanic(out []byte) []byte { return panicMessage.ReplaceAll(out, []byte("panic ")) }

// skipBuilds skips a test that builds and runs Go programs under -short.
func skipBuilds(t testing.TB) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and runs Go programs")
	}
}

// TestSchemaKeepsTheOrder runs every order case with and without the schema, no
// mutant on, where a call changes all it can reach. With j at 0 a division
// panics: the calls made before it must be the same.
func TestSchemaKeepsTheOrder(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	src := bytes.NewBufferString(orderDecls)
	var list strings.Builder
	for i, name := range slices.Sorted(maps.Keys(orderCases)) {
		src.WriteString(orderSource(fmt.Sprint("f", i), orderCases[name].body))
		fmt.Fprintf(&list, "\t{%q, f%d},\n", name, i)
	}
	driver := []byte(`package p

import (
	"fmt"
	"testing"
)

func TestPrint(t *testing.T) {
	for _, tc := range cases {
		for _, j := range []int{2, 0} {
			global = 1
			p := &node{x: 3, next: &node{x: 5}}
			xs, bs, rs := make([]int, 20), []byte("x"), []rune("x")
			m, ma := map[string]int{"a": 1}, map[any]int{2: 1}
			c := make(chan int, 99)
			c <- 1
			change = func() {
				p.x++
				p.next.x++
				p.f[0]++
				for i := range xs {
					xs[i]++
				}
				bs[0], rs[0] = 'a', 'a'
				m["a"]++
				m[fmt.Sprint(len(m))] = 1
				c <- 1
			}
			func() {
				defer func() { fmt.Println(tc.name, j, recover() != nil, global, p.x) }()
				r, b := tc.f(p, node{x: 1, next: p}, xs, bs, rs, m, ma, 1, j, 1, 2.5, true, c, 2, 2)
				fmt.Println(r, b, xs, m)
			}()
		}
	}
}

var cases = []struct {
	name string
	f    func(*node, node, []int, []byte, []rune, map[string]int, map[any]int, int, int, uint, float64, bool, chan int, any, any) (int, bool)
}{
` + list.String() + "}\n")
	fset := token.NewFileSet()
	f, info := typeCheck(t, fset, "p.go", src.Bytes())
	h := &schemata.HelperSet{}
	out, errs := schemata.Render(fset, fset.File(f.Pos()), src.Bytes(), discover(f), schemata.NewRewriter(info, []*ast.File{f}, testPrefix, h))
	for _, e := range errs {
		if !errors.Is(e.Err, schemata.ErrUnsupported) {
			t.Errorf("site at %s: %v", fset.Position(e.Site.Node.Pos()), e.Err)
		}
	}
	want := runFixture(t, buildFixture(t, map[string][]byte{"p.go": src.Bytes(), "p_test.go": driver}))
	got := runFixture(t, buildFixture(t, map[string][]byte{"p.go": out, "p_test.go": driver, "gremlins_schemata.go": helperFile(t, h, "p", testPrefix)}))
	wantLines, gotLines := strings.Split(string(want), "\n"), strings.Split(string(got), "\n")
	if len(wantLines) < 2*len(orderCases) || len(gotLines) != len(wantLines) {
		t.Fatalf("the schema printed\n%s\nthe original printed\n%s", got, want)
	}
	for i, line := range wantLines {
		if gotLines[i] != line {
			t.Errorf("the schema printed %q, the original %q, before %q", gotLines[i], line, wantLines[min(i+1, len(wantLines)-1)])
		}
	}
}

// buildFixture writes files as a module and compiles its test binary.
func buildFixture(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := writeModule(t, files)
	bin := filepath.Join(dir, "fixture.test")
	if out, err := goCmd(t, dir, nil, "test", "-c", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	return bin
}
