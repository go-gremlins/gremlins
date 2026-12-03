//go:build !gremlins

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

// TestEveryGeneratedMutantCompiles builds Go programs, so .gremlins.yaml leaves it out
// of the self-check, which runs the tests once per mutant.

package engine_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

// operatorZoo is a compilable package using every operator Gremlins maps,
// in prefix and infix position where Go has both.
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
func Both(a, b bool) bool     { return a && b }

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

// TestEveryGeneratedMutantCompiles hands each generated mutant to the compiler.
func TestEveryGeneratedMutantCompiles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module "+zooModule+"\n\ngo 1.25\n")
	writeFile(t, dir, "zoo.go", operatorZoo)

	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()

	mapFS := fstest.MapFS{"zoo.go": {Data: []byte(operatorZoo)}}
	mod := gomodule.GoModule{Name: zooModule, Root: ".", CallingDir: "."}
	mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(mapFS))
	mutants := mut.Run(context.Background()).Mutants

	if len(mutants) == 0 {
		t.Fatal("the operator zoo produced no mutants at all")
	}
	if out, err := goBuild(dir); err != nil {
		t.Fatalf("the unmutated operator zoo does not compile:\n%s", out)
	}

	for _, m := range mutants {
		m.SetWorkdir(dir)
		if err := m.Apply(); err != nil {
			t.Fatalf("applying the %s mutant at %s: %v", m.Type(), m.Position(), err)
		}
		out, buildErr := goBuild(dir)
		mutated := string(m.MutatedSnippet())
		if err := m.Rollback(); err != nil {
			t.Fatalf("rolling back the %s mutant at %s: %v", m.Type(), m.Position(), err)
		}

		if buildErr != nil {
			t.Errorf("%s at %s produced a mutant the compiler rejects:\n%s\nmutated source:\n%s",
				m.Type(), m.Position(), out, mutated)
		}
	}
}

func goBuild(dir string) (string, error) {
	cmd := exec.Command("go", "build", "./...")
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
