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

package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

const deferSrc = `package example

func F(mu *Mu, f *File) {
	mu.Lock()
	defer mu.Unlock()
	defer f.Close()
	defer func() {
		n++
	}()
	work()
}
`

func TestSpanMutationsFindEveryDefer(t *testing.T) {
	t.Parallel()

	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "source.go", deferSrc, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}

	var spans []spanMutation
	var defers []*ast.DeferStmt
	ast.Inspect(file, func(node ast.Node) bool {
		if d, ok := node.(*ast.DeferStmt); ok {
			defers = append(defers, d)
		}
		spans = append(spans, spanMutations(node)...)

		return true
	})

	if len(defers) != 3 {
		t.Fatalf("want 3 defer statements, got %d", len(defers))
	}
	if len(spans) != len(defers) {
		t.Fatalf("want one span mutation per defer, got %d spans for %d defers", len(spans), len(defers))
	}
	for i, span := range spans {
		if span.mt != mutator.RemoveDefer {
			t.Errorf("span %d: want type %s, got %s", i, mutator.RemoveDefer, span.mt)
		}
		if span.text != "" {
			t.Errorf("span %d: want empty replacement, got %q", i, span.text)
		}
		if span.start != defers[i].Defer || span.end != defers[i].Defer+token.Pos(len(token.DEFER.String())) {
			t.Errorf("span %d: want %d..%d (the defer keyword), got %d..%d",
				i, defers[i].Defer, defers[i].Defer+token.Pos(len(token.DEFER.String())), span.start, span.end)
		}
	}
}

func TestSpanMutantRunsTheDeferredCallImmediately(t *testing.T) {
	t.Parallel()

	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "source.go"), []byte(deferSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "source.go", deferSrc, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}

	var spans []spanMutation
	ast.Inspect(file, func(node ast.Node) bool {
		spans = append(spans, spanMutations(node)...)

		return true
	})
	if len(spans) != 3 {
		t.Fatalf("want 3 span mutations, got %d", len(spans))
	}

	want := []string{
		`package example

func F(mu *Mu, f *File) {
	mu.Lock()
	mu.Unlock()
	defer f.Close()
	defer func() {
		n++
	}()
	work()
}
`,
		`package example

func F(mu *Mu, f *File) {
	mu.Lock()
	defer mu.Unlock()
	f.Close()
	defer func() {
		n++
	}()
	work()
}
`,
		`package example

func F(mu *Mu, f *File) {
	mu.Lock()
	defer mu.Unlock()
	defer f.Close()
	func() {
		n++
	}()
	work()
}
`,
	}

	for i, span := range spans {
		mut := newSpanMutant("example.com", set, file, span)
		mut.SetWorkdir(srcDir)

		overlayDir := t.TempDir()
		if _, err := mut.Apply(overlayDir); err != nil {
			t.Fatalf("span %d: %v", i, err)
		}

		//nolint:gosec // test code reading the file it wrote
		got, err := os.ReadFile(filepath.Join(overlayDir, "source.go"))
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want[i], string(got)); diff != "" {
			t.Errorf("span %d: mutated file (-want +got):\n%s", i, diff)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "source.go", got, parser.ParseComments); err != nil {
			t.Errorf("span %d: mutated file does not parse: %v", i, err)
		}
		if !strings.Contains(string(mut.OrigSnippet()), "defer ") {
			t.Errorf("span %d: original snippet lost the defer: %q", i, mut.OrigSnippet())
		}
		if strings.Count(string(mut.MutatedSnippet()), "defer ") != 2 {
			t.Errorf("span %d: mutated snippet should keep the other two defers: %q", i, mut.MutatedSnippet())
		}
	}

	//nolint:gosec // test code reading the file it wrote
	onDisk, err := os.ReadFile(filepath.Join(srcDir, "source.go"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != deferSrc {
		t.Errorf("the source on disk changed:\n%s", onDisk)
	}
}
