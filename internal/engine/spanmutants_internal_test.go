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
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// spansIn returns, for each span mutant in src, its type, the source it
// replaces and its replacement.
func spansIn(t *testing.T, src string) []string {
	t.Helper()
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "a.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	ast.Inspect(file, func(n ast.Node) bool {
		for _, s := range spanMutations(n) {
			from, to := set.Position(s.start).Offset, set.Position(s.end).Offset
			got = append(got, fmt.Sprintf("%s %q -> %q", s.mt, src[from:to], s.text))
		}

		return true
	})

	return got
}

func TestReturnBoolMutants(t *testing.T) {
	t.Parallel()
	testCases := map[string]struct {
		src  string
		want []string
	}{
		"an expression becomes true and false": {
			src:  "package a\n\nfunc F(x int) bool { return x > 0 }\n",
			want: []string{`RETURN_BOOL "x > 0" -> "true"`, `RETURN_BOOL "x > 0" -> "false"`},
		},
		"a constant becomes only the other one": {
			src:  "package a\n\nfunc F() bool {\n\tif g() {\n\t\treturn true\n\t}\n\treturn false\n}\n",
			want: []string{`RETURN_BOOL "true" -> "false"`, `RETURN_BOOL "false" -> "true"`},
		},
		"a named result": {
			src:  "package a\n\nfunc F(x int) (ok bool) { return x > 0 }\n",
			want: []string{`RETURN_BOOL "x > 0" -> "true"`, `RETURN_BOOL "x > 0" -> "false"`},
		},
		"a function literal": {
			src:  "package a\n\nvar f = func(x int) bool { return x > 0 }\n",
			want: []string{`RETURN_BOOL "x > 0" -> "true"`, `RETURN_BOOL "x > 0" -> "false"`},
		},
		"a literal's returns are its own, not the function's around it": {
			src: "package a\n\nfunc F() bool {\n\tg := func() int { return 1 }\n\treturn g() > 0\n}\n\n" +
				"func G() int {\n\th := func() bool { return true }\n\t_ = h\n\treturn 1\n}\n",
			want: []string{`RETURN_BOOL "g() > 0" -> "true"`, `RETURN_BOOL "g() > 0" -> "false"`, `RETURN_BOOL "true" -> "false"`},
		},
		"a bare return has nothing to replace": {
			src: "package a\n\nfunc F() (ok bool) {\n\tok = true\n\treturn\n}\n",
		},
		"not a single bool result": {
			src: "package a\n\ntype B bool\n\nfunc F() (int, bool) { return 1, true }\n\nfunc G() (a, b bool) { return true, true }\n\n" +
				"func H() B { return true }\n\nfunc I() int { return 1 }\n\nfunc J() {}\n",
		},
		"a declaration without a body": {
			src: "package a\n\nfunc F() bool\n",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tc.want, spansIn(t, tc.src)); diff != "" {
				t.Errorf("span mutants (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSpanMutantAppliesItsTextInPlace(t *testing.T) {
	t.Parallel()
	const src = "package a\n\n// F says whether x is positive.\nfunc F(x int) bool {\n\treturn x > 0 // positive\n}\n"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "a.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var spans []spanMutation
	ast.Inspect(file, func(n ast.Node) bool {
		spans = append(spans, spanMutations(n)...)

		return true
	})
	m := newSpanMutant("example.com/a", set, file, spans[1])
	m.SetWorkdir(dir)
	out := t.TempDir()

	overlay, err := m.Apply(out)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, "a.go")) //nolint:gosec // the test's own directory
	if err != nil {
		t.Fatal(err)
	}
	want := "package a\n\n// F says whether x is positive.\nfunc F(x int) bool {\n\treturn false // positive\n}\n"
	if string(got) != want {
		t.Errorf("mutated file:\n%s\nwant:\n%s", got, want)
	}
	if overlay != filepath.Join(out, "overlay.json") {
		t.Errorf("overlay at %s", overlay)
	}
	if pos, end := m.Position(), m.EndPosition(); pos.Line != 5 || pos.Column != 9 || end.Column != 14 {
		t.Errorf("reported at %d:%d to column %d, want 5:9 to 14", pos.Line, pos.Column, end.Column)
	}
	if m.Type().String() != "RETURN_BOOL" {
		t.Errorf("type %s", m.Type())
	}
	if !bytes.Contains(m.MutatedSnippet(), []byte("\treturn false // positive\n")) {
		t.Errorf("mutated snippet %q", m.MutatedSnippet())
	}
}

func TestTypeViabilityJudgesASpanEdit(t *testing.T) {
	t.Parallel()
	const src = "package a\n\nimport \"strings\"\n\nfunc F(x int) bool {\n\ty := x > 0\n\treturn y\n}\n\n" +
		"func G(s string) bool {\n\treturn strings.HasPrefix(s, \"a\")\n}\n\nfunc H(x int) bool {\n\treturn x > 0\n}\n"
	root := writeModule(t, map[string]string{
		"a/a.go":       src,
		"a/ignored.go": "//go:build ignore\n\npackage a\n\nfunc I() bool { return true }\n",
	})
	v := NewTypeViability(root, "")
	file := filepath.Join(root, "a", "a.go")
	at := func(line, col, offset int) token.Position {
		return token.Position{Filename: file, Line: line, Column: col, Offset: offset}
	}
	offset := func(s string) int {
		for i := range len(src) - len(s) + 1 {
			if src[i:i+len(s)] == s {
				return i
			}
		}
		t.Fatalf("%q not in the source", s)

		return 0
	}

	y := offset("y\n}")
	if v.ViableEdit(at(7, 9, y), at(7, 10, y+1), "true") {
		t.Error("return true judged viable where it leaves y unused")
	}
	call := offset("strings.HasPrefix")
	if v.ViableEdit(at(11, 9, call), at(11, 9, call+len(`strings.HasPrefix(s, "a")`)), "false") {
		t.Error("return false judged viable where it leaves strings unused")
	}
	cmp := offset("x > 0\n}\n")
	if !v.ViableEdit(at(15, 9, cmp), at(15, 9, cmp+len("x > 0")), "true") {
		t.Error("return true judged not viable")
	}
	if v.ViableEdit(at(15, 9, cmp), at(15, 9, cmp+len("x > 0")), "x >") {
		t.Error("an edit that does not parse judged viable")
	}
	if v.ViableEdit(at(16, 2, len(src)), at(16, 2, len(src)), "func X() { y := 1 }\n") {
		t.Error("an edit at the end of the file that leaves y unused judged viable")
	}
	if !v.ViableEdit(token.Position{Filename: "missing/m.go"}, token.Position{}, "true") {
		t.Error("a file it cannot check judged not viable")
	}
	ignored := token.Position{Filename: filepath.Join(root, "a", "ignored.go"), Line: 5, Column: 24, Offset: 53}
	if !v.ViableEdit(ignored, ignored, "false") {
		t.Error("a file outside the loaded package judged not viable")
	}
	if !v.ViableEdit(at(15, 9, cmp), at(16, 2, len(src)+1), "true") {
		t.Error("an edit past the end of the file judged not viable")
	}
}
