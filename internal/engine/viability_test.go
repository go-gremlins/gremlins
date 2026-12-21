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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// operatorZoo is a compilable package using every operator Gremlins maps, and
// every shape in which a mapped mutation does not compile. The `// illegal:`
// and `// legal:` markers on its lines are read back by zooSites.
const operatorZoo = `package zoo

type point struct{ x, y int }

func Address(i int) *int      { return &i }
func Composite() *point       { return &point{x: 1, y: 2} }
func Complement(u uint) uint  { return ^u }
func Negate(i int) int        { return -i }
func Identity(i int) int      { return +i }
func Receive(c chan int) int  { return <-c }
func Negation(b bool) bool    { return !b }
func And(a, b int) int        { return a & b }
func Or(a, b int) int         { return a | b }
func Xor(a, b int) int        { return a ^ b }
func AndNot(a, b int) int     { return a &^ b }
func Shl(a int) int           { return a << 1 }
func Shr(a int) int           { return a >> 1 }
func Add(a, b int) int        { return a + b }
func Sub(a, b int) int        { return a - b }
func Mul(a, b int) int        { return a * b }
func Quo(a, b int) int        { return a / b }
func Rem(a, b int) int        { return a % b }
func Greater(a, b int) bool   { return a > b }
func Equal(a, b int) bool     { return a == b }
func Both(a, b bool) bool     { return a && b }  // legal: INVERT_LOGICAL

// Go defines + on strings and nothing else on them.
func Join(a, b string) string     { return a + "-" + b } // illegal: ARITHMETIC_BASE
func AppendTo(a, b string) string { a += b; return a }   // illegal: INVERT_ASSIGNMENTS  legal: REMOVE_SELF_ASSIGNMENTS

// 7 / 24 is the constant 0, and it is the division below that does not compile.
const hoursPerWeek = 7 * 24 // illegal: ARITHMETIC_BASE

func Weeks(hours int) int { return hours / hoursPerWeek } // legal: ARITHMETIC_BASE

// A for with no break is a terminating statement; one with a break is not.
func FirstPositive(xs []int) int {
	i := 0
	for {
		if xs[i] <= 0 { // legal: CONDITIONALS_BOUNDARY
			i++ // legal: INCREMENT_DECREMENT
			continue // illegal: INVERT_LOOP_CONTROL
		}

		return xs[i]
	}
}

// A continue outside a loop does not compile.
func Classify(a int) string {
	switch a {
	case 1:
		break // illegal: INVERT_LOOP_CONTROL
	}

	return "one"
}

func Assigns(a int) int {
	a += 1
	a -= 1
	a *= 2
	a /= 2
	a %= 2
	a &= 3
	a |= 3
	a ^= 3
	a &^= 3
	a <<= 1
	a >>= 1
	a++
	a--

	for {
		if a > 0 {
			break
		}

		continue
	}

	return a
}
`

const zooModule = "example.com"

// zooSite is a mutator type at a line of operatorZoo.
type zooSite struct {
	line  int
	mType string
}

func (s zooSite) String() string {
	return fmt.Sprintf("%s at line %d", s.mType, s.line)
}

// zooSites returns the sites operatorZoo's `// <marker>:` comments name.
func zooSites(marker string) map[zooSite]bool {
	sites := make(map[zooSite]bool)
	for i, line := range strings.Split(operatorZoo, "\n") {
		_, comment, found := strings.Cut(line, "// ")
		if !found {
			continue
		}
		for _, claim := range strings.Split(comment, "  ") {
			name, types, ok := strings.Cut(claim, ": ")
			if !ok || name != marker {
				continue
			}
			for _, mType := range strings.Fields(types) {
				sites[zooSite{line: i + 1, mType: mType}] = true
			}
		}
	}

	return sites
}

// generateZoo writes the zoo into a fresh module, on disk so the default
// Viability can load it, and returns its mutants and the module's directory.
func generateZoo(t *testing.T, opts ...engine.Option) ([]mutator.Mutator, string) {
	t.Helper()

	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module "+zooModule+"\n\ngo 1.25\n")
	writeFile(t, dir, "zoo.go", operatorZoo)

	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()

	mod := gomodule.GoModule{Name: zooModule, Root: dir, CallingDir: "."}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), opts...)
	mutants := mut.Run(context.Background()).Mutants

	if len(mutants) == 0 {
		t.Fatal("the operator zoo produced no mutants at all")
	}
	if out, err := goBuild(dir); err != nil {
		t.Fatalf("the unmutated operator zoo does not compile:\n%s", out)
	}

	return mutants, dir
}

// rejectedByCompiler builds each mutant and returns the sites the compiler
// rejects, with what it said.
func rejectedByCompiler(t *testing.T, mutants []mutator.Mutator, dir string) (map[zooSite]bool, []string) {
	t.Helper()

	rejected := make(map[zooSite]bool)
	var diagnostics []string
	for _, m := range mutants {
		m.SetWorkdir(dir)
		overlay, err := m.Apply(t.TempDir())
		if err != nil {
			t.Fatalf("applying the %s mutant at %s: %v", m.Type(), m.Position(), err)
		}
		out, buildErr := goBuild(dir, "-overlay="+overlay)
		mutated := string(m.MutatedSnippet())
		if buildErr == nil {
			continue
		}
		rejected[zooSite{line: m.Position().Line, mType: m.Type().String()}] = true
		diagnostics = append(diagnostics,
			fmt.Sprintf("%s at %s:\n%s\nmutated source:\n%s", m.Type(), m.Position(), out, mutated))
	}

	return rejected, diagnostics
}

// TestEveryGeneratedMutantCompiles hands each generated mutant to the compiler.
func TestEveryGeneratedMutantCompiles(t *testing.T) {
	t.Parallel()

	mutants, dir := generateZoo(t)
	_, diagnostics := rejectedByCompiler(t, mutants, dir)
	for _, d := range diagnostics {
		t.Errorf("a generated mutant the compiler rejects:\n%s", d)
	}
}

// TestTheViabilityCheckIsWhatKeepsTheZooCompiling shows the test above can
// fail: without the check, the compiler rejects exactly the sites marked illegal.
func TestTheViabilityCheckIsWhatKeepsTheZooCompiling(t *testing.T) {
	t.Parallel()

	mutants, dir := generateZoo(t, engine.WithViability(nil))
	rejected, _ := rejectedByCompiler(t, mutants, dir)

	want := zooSites("illegal")
	if len(want) == 0 {
		t.Fatal("operatorZoo marks no site illegal, so this test asserts nothing")
	}
	for site := range want {
		if !rejected[site] {
			t.Errorf("operatorZoo marks %s illegal, but the compiler accepted it", site)
		}
	}
	for site := range rejected {
		if !want[site] {
			t.Errorf("the compiler rejected %s, which operatorZoo does not mark illegal", site)
		}
	}
}

// TestViabilityKeepsTheLegalMutationsAtTheSameSites checks the check drops
// nothing the compiler accepts, at the very sites where it drops something.
func TestViabilityKeepsTheLegalMutationsAtTheSameSites(t *testing.T) {
	t.Parallel()

	mutants, _ := generateZoo(t)

	generated := make(map[zooSite]bool)
	for _, m := range mutants {
		generated[zooSite{line: m.Position().Line, mType: m.Type().String()}] = true
	}

	want := zooSites("legal")
	if len(want) == 0 {
		t.Fatal("operatorZoo marks no site legal, so this test asserts nothing")
	}
	for site := range want {
		if !generated[site] {
			t.Errorf("the viability check suppressed %s, which the compiler accepts.\ngenerated: %s",
				site, describeSites(generated))
		}
	}
}

func describeSites(sites map[zooSite]bool) string {
	described := make([]string, 0, len(sites))
	for site := range sites {
		described = append(described, site.String())
	}
	sort.Strings(described)

	return strings.Join(described, ", ")
}

func goBuild(dir string, flags ...string) (string, error) {
	//nolint:gosec // the flags are this test's own overlay path
	cmd := exec.Command("go", append(append([]string{"build"}, flags...), "./...")...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()

	return string(out), err
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
