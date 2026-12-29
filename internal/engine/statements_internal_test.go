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
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// statementEdits returns, for each statement mutant in src, its type, the source
// it replaces and its replacement.
func statementEdits(t *testing.T, src string) []string {
	t.Helper()
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "a.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	mutations := StatementMutations(set.File(file.Pos()), file)
	var got []string
	ast.Inspect(file, func(n ast.Node) bool {
		for _, sm := range mutations[n] {
			for _, e := range sm.Edits {
				got = append(got, fmt.Sprintf("%s %q -> %q", sm.Type, src[e.From:e.To], e.Text))
			}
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
		"an expression right after the keyword": {
			src:  "package a\n\nfunc F(x int) bool { return(x > 0) }\n",
			want: []string{`RETURN_BOOL "(x > 0)" -> " true"`, `RETURN_BOOL "(x > 0)" -> " false"`},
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
				"func H() B { return true }\n\nfunc I() int { return 1 }\n\nfunc J() {}\n\nfunc K() (a, b bool) { return G() }\n",
		},
		"a declaration without a body": {
			src: "package a\n\nfunc F() bool\n",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if diff := cmp.Diff(tc.want, statementEdits(t, tc.src)); diff != "" {
				t.Errorf("statement mutants (-want +got):\n%s", diff)
			}
		})
	}
}

// A returned constant leaves nothing unused when it changes, so it has no
// second form.
func TestReturnBoolFallback(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		expr string
		want []string
	}{
		"expression":              {expr: " ok", want: []string{" true || (ok)", " false && (ok)"}},
		"right after the keyword": {expr: "(ok)", want: []string{" true || ((ok))", " false && ((ok))"}},
		"on two lines, with a comment": {
			expr: " a || // c\n\t\tb", want: []string{" true || (a || // c\n\t\tb)", " false && (a || // c\n\t\tb)"},
		},
		"constant": {expr: " true", want: []string{""}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			const before, after = "package a\n\nfunc F() bool {\n\treturn", " // d\n}\n"
			src := before + tc.expr + after
			set := token.NewFileSet()
			file, err := parser.ParseFile(set, "a.go", src, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, sms := range StatementMutations(set.File(file.Pos()), file) {
				for _, sm := range sms {
					text := ""
					if sm.Fallback != nil {
						text = string(mutator.ApplyEdits([]byte(src), sm.Fallback))
						text = strings.TrimSuffix(strings.TrimPrefix(text, before), after)
					}
					got = append(got, text)
				}
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("fallbacks (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStatementMutantEditsTheSourceInPlace(t *testing.T) {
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
	var second StatementMutation
	for _, sms := range StatementMutations(set.File(file.Pos()), file) {
		second = sms[1]
	}
	m := newStatementMutant("example.com/a", set, file, second)
	m.SetSource([]byte(src))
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
	if c := m.Change(); c.File != "a.go" || src[:c.From]+c.Text+src[c.To:] != want {
		t.Errorf("change in %s of [%d:%d] to %q does not give the mutated file", c.File, c.From, c.To, c.Text)
	}
	if c := m.Change(); c.Old != token.ILLEGAL || c.New != token.ILLEGAL {
		t.Errorf("want no operator before and after, got %s and %s", c.Old, c.New)
	}
	if overlay != filepath.Join(out, "overlay.json") {
		t.Errorf("overlay at %s", overlay)
	}
	if pos, end := m.Position(), m.EndPosition(); pos.Line != 5 || pos.Column != 2 || end.Column != 14 {
		t.Errorf("reported at %d:%d to column %d, want 5:2 to 14", pos.Line, pos.Column, end.Column)
	}
	if m.Type().String() != "RETURN_BOOL" {
		t.Errorf("type %s", m.Type())
	}
	if !bytes.Contains(m.MutatedSnippet(), []byte("\treturn false // positive\n")) {
		t.Errorf("mutated snippet %q", m.MutatedSnippet())
	}
}

// A return over several lines becomes one line, and the snippets of both ends
// must still end at the same place in the source.
func TestSnippetsOfAMultiLineReturn(t *testing.T) {
	t.Parallel()
	const head, tail = "package a\n\nfunc F(a, b, c bool) bool {\n", "\n}\n\nfunc G() int { return 1 }\n\nfunc H() int { return 2 }\n\nfunc I() int { return 3 }\n"
	const src = head + "\treturn a &&\n\t\tb &&\n\t\tc" + tail
	const after = "\n}\n\nfunc G() int { return 1 }"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "a.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, sms := range StatementMutations(set.File(file.Pos()), file) {
		m := newStatementMutant("example.com/a", set, file, sms[0])
		m.SetWorkdir(dir)
		if _, err := m.Apply(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(head+"\treturn a &&\n\t\tb &&\n\t\tc"+after, string(m.OrigSnippet())); diff != "" {
			t.Errorf("original snippet (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(head+"\treturn true"+after, string(m.MutatedSnippet())); diff != "" {
			t.Errorf("mutated snippet (-want +got):\n%s", diff)
		}
		m.edits = sms[0].Fallback
		if _, err := m.Apply(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(head+"\treturn true || (a &&\n\t\tb &&\n\t\tc)"+after, string(m.MutatedSnippet())); diff != "" {
			t.Errorf("mutated snippet of the fallback (-want +got):\n%s", diff)
		}

		return
	}
	t.Fatal("no mutant found")
}

func TestTypeViabilityJudgesEdits(t *testing.T) {
	t.Parallel()
	const src = "package a\n\nimport \"strings\"\n\nfunc F(x int) bool {\n\ty := x > 0\n\treturn y\n}\n\n" +
		"func G(s string) bool {\n\treturn strings.HasPrefix(s, \"a\")\n}\n\nfunc H(x int) bool {\n\treturn x > 0\n}\n"
	const lineSrc = "//line grammar.y:1\npackage line\n\nfunc F() int {\n\ty := 1\n\treturn y\n}\n"
	yAt := strings.LastIndex(lineSrc, "y\n}")
	root := writeModule(t, map[string]string{
		"a/a.go":       src,
		"line/line.go": lineSrc,
		"a/ignored.go": "//go:build ignore\n\npackage a\n\nfunc I() bool { return true }\n",
	})
	v := NewTypeViability(root, "")
	file := filepath.Join("a", "a.go")
	replace := func(old, text string) mutator.Edit {
		from := strings.LastIndex(src, old)

		return mutator.Edit{Text: text, From: from, To: from + len(old)}
	}
	for name, tc := range map[string]struct {
		file    string
		edits   []mutator.Edit
		want    bool
		unknown bool
	}{
		"legal":                       {edits: []mutator.Edit{replace("x > 0", "true")}, want: true},
		"absolute file":               {file: filepath.Join(root, file), edits: []mutator.Edit{replace("return y", "return true")}},
		"unused variable":             {edits: []mutator.Edit{replace("return y", "return true")}},
		"unused import":               {edits: []mutator.Edit{replace(`strings.HasPrefix(s, "a")`, "false")}},
		"no Go":                       {edits: []mutator.Edit{replace("x > 0", "x >")}},
		"two edits, each illegal":     {edits: []mutator.Edit{replace("y := x > 0", "z := x > 0"), replace("return y", "return z")}, want: true},
		"at the end, unused variable": {edits: []mutator.Edit{{Text: "func X() { y := 1 }\n", From: len(src), To: len(src)}}},
		"past the end":                {edits: []mutator.Edit{{Text: "true", From: 1, To: len(src) + 1}}, want: true, unknown: true},
		"missing file":                {file: "missing/m.go", edits: []mutator.Edit{{Text: "true"}}, want: true, unknown: true},
		"file of a //line directive":  {file: "line/line.go", edits: []mutator.Edit{{Text: "1", From: yAt, To: yAt + 1}}},
		"file outside the build":      {file: "a/ignored.go", edits: []mutator.Edit{{Text: "false"}}, want: true, unknown: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if tc.file == "" {
				tc.file = file
			}
			if got, known := v.ViableEdits(tc.file, tc.edits); got != tc.want || known == tc.unknown {
				t.Errorf("got %v, known %v, want %v, known %v", got, known, tc.want, !tc.unknown)
			}
		})
	}
}
