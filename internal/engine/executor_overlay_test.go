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
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

const overlaySource = `package calc

func Add(a, b int) int { return a + b }
func Sub(a, b int) int { return a - b }
`

// overlayKillTest kills any mutant of Add or Sub.
const overlayKillTest = `package calc

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("Add")
	}
}

func TestSub(t *testing.T) {
	if Sub(3, 2) != 1 {
		t.Fatal("Sub")
	}
}
`

// overlayReadTest reads the package's testdata and its own source, which a
// mutant run must leave where they are.
const overlayReadTest = `package calc

import (
	"os"
	"strings"
	"testing"
)

func TestReadsItsFiles(t *testing.T) {
	data, err := os.ReadFile("testdata/input.txt")
	if err != nil || string(data) != "fixture\n" {
		t.Fatalf("testdata: %q, %v", data, err)
	}
	src, err := os.ReadFile("calc.go")
	if err != nil || !strings.Contains(string(src), "a + b") {
		t.Fatalf("source: %v", err)
	}
}
`

// overlayModule writes the calc module into a new directory and returns the
// directory and the mutants of calc.go's binary expressions.
func overlayModule(t *testing.T, kill bool) (string, []*engine.TokenMutator) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":             "module example.com/calc\n\ngo 1.21\n",
		"calc.go":            overlaySource,
		"files_test.go":      overlayReadTest,
		"testdata/input.txt": "fixture\n",
	}
	if kill {
		files["calc_test.go"] = overlayKillTest
	}
	for name, src := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	set := token.NewFileSet()
	f, err := parser.ParseFile(set, "calc.go", overlaySource, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var muts []*engine.TokenMutator
	ast.Inspect(f, func(n ast.Node) bool {
		if b, ok := n.(*ast.BinaryExpr); ok {
			tn, _ := engine.NewTokenNode(b)
			m := engine.NewTokenMutant("example.com/calc", set, f, tn)
			m.SetType(mutator.ArithmeticBase)
			m.SetStatus(mutator.Runnable)
			muts = append(muts, m)
		}

		return true
	})

	return dir, muts
}

// runMutants runs each mutant on its own worker, all at once, with the module
// at dir, and returns their statuses in order.
func runMutants(t *testing.T, dir string, muts []*engine.TokenMutator) []mutator.Status {
	t.Helper()
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:             false,
		configuration.UnleashTimeoutCoefficientKey: 60,
	})
	defer viperReset()

	mod := gomodule.GoModule{Name: "example.com/calc", Root: dir, CallingDir: "."}
	mjd := engine.NewExecutorDealer(mod, newWdDealerStub(t), time.Second)
	outCh := make(chan mutator.Mutator, len(muts))
	var wg sync.WaitGroup
	for i, m := range muts {
		wg.Add(1)
		go mjd.NewExecutor(m, outCh, &wg).Start(&workerpool.Worker{Name: "overlay", ID: i})
	}
	wg.Wait()
	close(outCh)

	statuses := make([]mutator.Status, len(muts))
	for i, m := range muts {
		statuses[i] = m.Status()
	}

	return statuses
}

func assertSourceUntouched(t *testing.T, dir string) {
	t.Helper()
	//nolint:gosec // test code reading the module it wrote
	got, err := os.ReadFile(filepath.Join(dir, "calc.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != overlaySource {
		t.Errorf("the source on disk changed:\n%s", got)
	}
}

// TestExecutorTestsTheMutantThroughAnOverlay runs go test on two mutants of
// one file at once: each is seen and killed, and the file on disk never
// changes, so no rollback has anything to restore.
func TestExecutorTestsTheMutantThroughAnOverlay(t *testing.T) {
	dir, muts := overlayModule(t, true)

	got := runMutants(t, dir, muts)

	for i, s := range got {
		if s != mutator.Killed {
			t.Errorf("mutant %d at %s: got %s, want %s", i, muts[i].Position(), s, mutator.Killed)
		}
	}
	assertSourceUntouched(t, dir)
}

// TestExecutorOverlayLetsAPackageReadItsOwnFiles runs a mutant no test
// catches: the package's tests, reading its testdata and its own source from
// the module, still pass, so it lives.
func TestExecutorOverlayLetsAPackageReadItsOwnFiles(t *testing.T) {
	dir, muts := overlayModule(t, false)

	got := runMutants(t, dir, muts[:1])

	if got[0] != mutator.Lived {
		t.Errorf("got %s, want %s", got[0], mutator.Lived)
	}
	assertSourceUntouched(t, dir)
}

// TestExecutorOverlayMatchesThroughASymlink reaches the module through a
// symlink, as macOS's /var is one to /private/var: the go command must see
// the overlay's keys under the same path it reads the module from.
func TestExecutorOverlayMatchesThroughASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir, muts := overlayModule(t, true)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}

	got := runMutants(t, link, muts[:1])

	if got[0] != mutator.Killed {
		t.Errorf("got %s, want %s", got[0], mutator.Killed)
	}
}
