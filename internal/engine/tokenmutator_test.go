/*
 * Copyright 2024 The Gremlins Authors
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
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestTokenMutator_Apply_SetsSnippets(t *testing.T) {
	t.Parallel()

	src := "package main\n\nfunc main() {\n\ta := 1 + 2\n}\n"

	testCases := map[string]struct {
		assertFunc func(t *testing.T, mut *engine.TokenMutator, err error)
	}{
		"should_set_orig_snippet_when_apply_is_called": {
			assertFunc: func(t *testing.T, mut *engine.TokenMutator, err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				want := []byte("package main\n\nfunc main() {\n\ta := 1 + 2\n}\n")
				if !cmp.Equal(want, mut.OrigSnippet()) {
					t.Fatal(cmp.Diff(string(want), string(mut.OrigSnippet())))
				}
			},
		},
		"should_set_mutated_snippet_when_apply_is_called": {
			assertFunc: func(t *testing.T, mut *engine.TokenMutator, err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				want := []byte("package main\n\nfunc main() {\n\ta := 1 - 2\n}\n")
				if !cmp.Equal(want, mut.MutatedSnippet()) {
					t.Fatal(cmp.Diff(string(want), string(mut.MutatedSnippet())))
				}
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			workdir := t.TempDir()
			filePath := "sourceFile.go"
			fileFullPath := filepath.Join(workdir, filePath)

			err := os.WriteFile(fileFullPath, []byte(src), 0o600)
			if err != nil {
				t.Fatal(err)
			}

			set := token.NewFileSet()
			f, err := parser.ParseFile(set, filePath, src, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}

			var node *ast.BinaryExpr
			ast.Inspect(f, func(n ast.Node) bool {
				if b, ok := n.(*ast.BinaryExpr); ok && node == nil {
					node = b
				}

				return true
			})
			if node == nil {
				t.Fatal("binary expression node must be found")
			}

			n, ok := engine.NewTokenNode(node)
			if !ok {
				t.Fatal("token node must be created")
			}

			mut := engine.NewTokenMutant("example.com/test", set, f, n)
			mut.SetType(mutator.ArithmeticBase)
			mut.SetStatus(mutator.Runnable)
			mut.SetWorkdir(workdir)

			_, applyErr := mut.Apply(t.TempDir())

			tc.assertFunc(t, mut, applyErr)
		})
	}
}

// parseBinaryExprs parses src as name in dir and returns the token nodes of
// its binary expressions.
func parseBinaryExprs(t *testing.T, dir, name, src string) (*token.FileSet, *ast.File, []*engine.NodeToken) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, name, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var nodes []*engine.NodeToken
	ast.Inspect(f, func(n ast.Node) bool {
		if b, ok := n.(*ast.BinaryExpr); ok {
			tn, ok := engine.NewTokenNode(b)
			if !ok {
				t.Fatal("token node must be created")
			}
			nodes = append(nodes, tn)
		}

		return true
	})

	return set, f, nodes
}

// readOverlay returns the Replace map of the go command overlay file at path.
func readOverlay(t *testing.T, path string) map[string]string {
	t.Helper()
	//nolint:gosec // test code reading the overlay it wrote
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var o struct{ Replace map[string]string }
	if err := json.Unmarshal(data, &o); err != nil {
		t.Fatal(err)
	}

	return o.Replace
}

func TestTokenMutatorApplyLaysTheMutantOverTheUntouchedSource(t *testing.T) {
	src := "package main\n\nfunc main() {\n\ta := 1 + 2\n\tb := 1 + 2\n}\n"
	want := []string{
		"package main\n\nfunc main() {\n\ta := 1 - 2\n\tb := 1 + 2\n}\n",
		"package main\n\nfunc main() {\n\ta := 1 + 2\n\tb := 1 - 2\n}\n",
	}
	srcDir := t.TempDir()
	set, f, nodes := parseBinaryExprs(t, srcDir, "sourceFile.go", src)
	srcFile := filepath.Join(srcDir, "sourceFile.go")

	for i, n := range nodes {
		mut := engine.NewTokenMutant("example.com/test", set, f, n)
		mut.SetType(mutator.ArithmeticBase)
		mut.SetStatus(mutator.Runnable)
		mut.SetWorkdir(srcDir)

		overlayDir := t.TempDir()
		overlay, err := mut.Apply(overlayDir)
		if err != nil {
			t.Fatal(err)
		}

		replace := readOverlay(t, overlay)
		mutated, ok := replace[srcFile]
		if len(replace) != 1 || !ok {
			t.Fatalf("want the overlay to replace only %s, got %v", srcFile, replace)
		}
		if filepath.Dir(mutated) != overlayDir {
			t.Errorf("want the mutated file in %s, got %s", overlayDir, mutated)
		}
		//nolint:gosec // test code reading the file it wrote
		got, err := os.ReadFile(mutated)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want[i], string(got)); diff != "" {
			t.Errorf("mutated file (-want +got):\n%s", diff)
		}
		//nolint:gosec // test code reading the file it wrote
		onDisk, err := os.ReadFile(srcFile)
		if err != nil {
			t.Fatal(err)
		}
		if string(onDisk) != src {
			t.Errorf("the source on disk changed:\n%s", onDisk)
		}
	}
}

// TestTokenMutatorApplyKeysTheOverlayByAbsolutePath pins the overlay key to
// an absolute path, the form the go command matches package files against,
// whatever form the workdir was given in (on Windows, a drive and
// backslashes).
func TestTokenMutatorApplyKeysTheOverlayByAbsolutePath(t *testing.T) {
	srcDir := t.TempDir()
	set, f, nodes := parseBinaryExprs(t, srcDir, "sourceFile.go", "package main\n\nvar a = 1 + 2\n")
	t.Chdir(srcDir)

	mut := engine.NewTokenMutant("example.com/test", set, f, nodes[0])
	mut.SetType(mutator.ArithmeticBase)
	mut.SetWorkdir(".")
	overlay, err := mut.Apply(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(wd, "sourceFile.go")
	for key := range readOverlay(t, overlay) {
		if key != want || !filepath.IsAbs(key) {
			t.Errorf("want the overlay keyed by %s, got %s", want, key)
		}
	}
}

// TestTokenMutatorApplyInParallelKeepsEachMutantApart is two workers applying
// mutants of the same file at once: each overlay holds its own mutation only.
func TestTokenMutatorApplyInParallelKeepsEachMutantApart(t *testing.T) {
	src := "package main\n\nvar a = 1 + 2\n\nvar b = 3 + 4\n"
	want := []string{
		"package main\n\nvar a = 1 - 2\n\nvar b = 3 + 4\n",
		"package main\n\nvar a = 1 + 2\n\nvar b = 3 - 4\n",
	}
	srcDir := t.TempDir()
	set, f, nodes := parseBinaryExprs(t, srcDir, "sourceFile.go", src)

	for range 50 {
		got := make([]string, len(nodes))
		var wg sync.WaitGroup
		for i, n := range nodes {
			wg.Go(func() {
				mut := engine.NewTokenMutant("example.com/test", set, f, n)
				mut.SetType(mutator.ArithmeticBase)
				mut.SetWorkdir(srcDir)
				overlay, err := mut.Apply(t.TempDir())
				if err != nil {
					t.Error(err)

					return
				}
				for _, mutated := range readOverlay(t, overlay) {
					//nolint:gosec // test code reading the file it wrote
					b, err := os.ReadFile(mutated)
					if err != nil {
						t.Error(err)
					}
					got[i] = string(b)
				}
			})
		}
		wg.Wait()
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("mutated files (-want +got):\n%s", diff)
		}
	}
}

func TestTokenMutatorRecordsTheTestsRun(t *testing.T) {
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, "file.go", "package main\n\nvar a = 1 + 2\n", parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var node *ast.BinaryExpr
	ast.Inspect(f, func(n ast.Node) bool {
		if b, ok := n.(*ast.BinaryExpr); ok {
			node = b
		}

		return true
	})
	n, ok := engine.NewTokenNode(node)
	if !ok {
		t.Fatal("token node must be created")
	}
	mut := engine.NewTokenMutant("example.com/test", set, f, n)

	if got := mut.TestsRun(); len(got) != 0 {
		t.Errorf("want no tests before any ran, got %v", got)
	}
	mut.SetTestsRun([]string{"example.com/test.TestA"})
	if diff := cmp.Diff([]string{"example.com/test.TestA"}, mut.TestsRun()); diff != "" {
		t.Errorf("TestsRun() mismatch (-want +got):\n%s", diff)
	}
}

// TestTokenMutatorEndPositionIsPastTheOperator checks that a mutant spans
// its whole operator, so a two-character one ends two columns after it starts.
func TestTokenMutatorEndPositionIsPastTheOperator(t *testing.T) {
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, "file.go", "package main\n\nvar a = 1 >= 2\n", parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var node *ast.BinaryExpr
	ast.Inspect(f, func(n ast.Node) bool {
		if b, ok := n.(*ast.BinaryExpr); ok {
			node = b
		}

		return true
	})
	n, ok := engine.NewTokenNode(node)
	if !ok {
		t.Fatal("token node must be created")
	}
	mut := engine.NewTokenMutant("example.com/test", set, f, n)

	start, end := mut.Position(), mut.EndPosition()
	if start.Line != 3 || start.Column != 11 || end.Line != 3 || end.Column != 13 {
		t.Errorf("want 3:11 to 3:13, got %d:%d to %d:%d", start.Line, start.Column, end.Line, end.Column)
	}
}

// goyacc writes such directives, with no column.
func TestTokenMutatorChangesTheFileItIsInWhateverALineDirectiveSays(t *testing.T) {
	srcDir := t.TempDir()
	src := "package main\n\n//line grammar.y:2\nvar a = 1 < 2\n"
	set, f, nodes := parseBinaryExprs(t, srcDir, "file.go", src)
	if err := os.WriteFile(filepath.Join(srcDir, "grammar.y"), []byte("%%\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mut := engine.NewTokenMutant("example.com/test", set, f, nodes[0])
	mut.SetType(mutator.ConditionalsNegation)
	mut.SetSource([]byte(src))
	mut.SetWorkdir(srcDir)
	if mut.Position().Filename != "grammar.y" {
		t.Fatalf("want the directive followed, got %s", mut.Position())
	}

	from := strings.Index(src, "<")
	want := mutator.Change{File: "file.go", Text: ">=", Source: []byte(src), From: from, To: from + 1, Old: token.LSS, New: token.GEQ}
	if diff := cmp.Diff(want, mut.Change()); diff != "" {
		t.Error(diff)
	}
	overlay, err := mut.Apply(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if replace := readOverlay(t, overlay); len(replace) != 1 || replace[filepath.Join(srcDir, "file.go")] == "" {
		t.Errorf("want file.go replaced, got %v", replace)
	}
}

func TestTokenMutatorApplyReturnsItsErrors(t *testing.T) {
	testCases := map[string]func(t *testing.T, srcDir string) (dir string){
		"the source file is missing": func(t *testing.T, srcDir string) string {
			t.Helper()
			if err := os.Remove(filepath.Join(srcDir, "sourceFile.go")); err != nil {
				t.Fatal(err)
			}

			return t.TempDir()
		},
		"the directory is missing": func(t *testing.T, _ string) string {
			t.Helper()

			return filepath.Join(t.TempDir(), "missing")
		},
		"the overlay file cannot be written": func(t *testing.T, _ string) string {
			t.Helper()
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "overlay.json"), 0o750); err != nil {
				t.Fatal(err)
			}

			return dir
		},
	}
	for name, setup := range testCases {
		t.Run(name, func(t *testing.T) {
			srcDir := t.TempDir()
			set, f, nodes := parseBinaryExprs(t, srcDir, "sourceFile.go", "package main\n\nvar a = 1 + 2\n")
			mut := engine.NewTokenMutant("example.com/test", set, f, nodes[0])
			mut.SetType(mutator.ArithmeticBase)
			mut.SetWorkdir(srcDir)
			dir := setup(t, srcDir)

			if _, err := mut.Apply(dir); err == nil {
				t.Error("want an error, got none")
			}
			if nodes[0].Tok() != token.ADD {
				t.Errorf("the shared AST kept the mutated token %s", nodes[0].Tok())
			}
		})
	}
}

// TestTokenMutatorApplyFailsWithoutAWorkingDirectory makes the relative
// workdir impossible to resolve: the process's directory is gone.
func TestTokenMutatorApplyFailsWithoutAWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot remove the working directory")
	}
	srcDir := t.TempDir()
	set, f, nodes := parseBinaryExprs(t, srcDir, "sourceFile.go", "package main\n\nvar a = 1 + 2\n")
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	mut := engine.NewTokenMutant("example.com/test", set, f, nodes[0])
	mut.SetType(mutator.ArithmeticBase)
	mut.SetWorkdir(".")

	if _, err := mut.Apply(t.TempDir()); err == nil {
		t.Error("want an error, got none")
	}
}

// The snippets differ only on the mutant's own line, however the file is laid
// out: the printer would realign comments, re-indent a file that is not
// gofmt'd, and drop a CRLF's \r, so the mutated snippet swaps the token in the
// source itself.
func TestTokenMutatorSnippetsDifferOnlyOnTheMutantsLine(t *testing.T) {
	for name, src := range map[string]string{
		"an aligned comment nearby": "package main\n\nfunc main() {\n\ta := 1 + 2 // sum\n\tbb := 3    // three\n\t_, _ = a, bb\n}\n",
		"a CRLF file":               "package main\r\n\r\nfunc main() {\r\n\ta := 1 + 2\r\n\t_ = a\r\n}\r\n",
		"a file not gofmt'd":        "package main\n\nfunc main() {\n  a := 1 + 2\n    _ = a\n}\n",
		// Offsets count bytes, so multi-byte text before the token must not
		// shift the swap.
		"multi-byte text before it": "package main\n\n// café, naïve\nfunc main() {\n\ts := \"é\"; a := 1 + 2\n\t_, _ = s, a\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			workdir := t.TempDir()
			set, f, nodes := parseBinaryExprs(t, workdir, "sourceFile.go", src)
			mut := engine.NewTokenMutant("example.com/test", set, f, nodes[0])
			mut.SetType(mutator.ArithmeticBase)
			mut.SetStatus(mutator.Runnable)
			mut.SetWorkdir(workdir)
			if _, err := mut.Apply(t.TempDir()); err != nil {
				t.Fatal(err)
			}

			orig, mutated := strings.Split(string(mut.OrigSnippet()), "\n"), strings.Split(string(mut.MutatedSnippet()), "\n")
			if len(orig) != len(mutated) {
				t.Fatalf("the snippets have %d and %d lines:\n%q\n%q", len(orig), len(mutated), orig, mutated)
			}
			var differ []int
			for i := range orig {
				if orig[i] != mutated[i] {
					differ = append(differ, i)
				}
			}
			if len(differ) != 1 || !strings.Contains(mutated[differ[0]], "1 - 2") {
				t.Errorf("want only the mutant's line changed to 1 - 2, got lines %v:\n%q\n%q", differ, orig, mutated)
			}
		})
	}
}

// A mutant that changes how a multi-line chain groups adds a parenthesis lines
// above its own, and the snippets must reach it, or the shown diff would have
// an unbalanced ")".
func TestTokenMutatorSnippetsCoverTheParenthesesTheyAdd(t *testing.T) {
	src := "package main\n\nfunc f(a1, a2, a3, a4, a5, a6 bool) {\n\tif a1 &&\n\t\ta2 &&\n\t\ta3 &&\n\t\ta4 &&\n\t\ta5 &&\n\t\ta6 {\n\t\treturn\n\t}\n}\n"
	workdir := t.TempDir()
	set, f, nodes := parseBinaryExprs(t, workdir, "sourceFile.go", src)
	// The outermost expression holds the last &&.
	mut := engine.NewTokenMutant("example.com/test", set, f, nodes[0])
	mut.SetType(mutator.InvertLogical)
	mut.SetStatus(mutator.Runnable)
	mut.SetWorkdir(workdir)
	if _, err := mut.Apply(t.TempDir()); err != nil {
		t.Fatal(err)
	}

	orig, mutated := string(mut.OrigSnippet()), string(mut.MutatedSnippet())
	if !strings.Contains(mutated, "(a1") || strings.Count(mutated, "(") != strings.Count(mutated, ")") {
		t.Errorf("want the mutated snippet's parentheses balanced, got:\n%s", mutated)
	}
	if o, m := strings.Count(orig, "\n"), strings.Count(mutated, "\n"); o != m {
		t.Errorf("the snippets have %d and %d lines:\n%s\n---\n%s", o+1, m+1, orig, mutated)
	}
}
