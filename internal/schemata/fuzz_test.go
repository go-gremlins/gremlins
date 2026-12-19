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
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// FuzzRenderRoundTrip checks Render's promise that no line outside a site
// moves: an identity rewrite returns the source, and a rewrite that masks
// every site leaves the lines no site touches as they were.
func FuzzRenderRoundTrip(f *testing.F) {
	addSchemataSeeds(f)
	f.Fuzz(func(t *testing.T, src []byte) {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
		if err != nil {
			t.Skip()
		}
		file := fset.File(parsed.Pos())
		sites := engineSites(parsed)

		out, errs := schemata.Render(fset, file, src, sites, identity)
		if len(errs) > 0 || !bytes.Equal(out, src) {
			t.Fatalf("identity rewrite changed the source or failed: %v\n%s\nbecame\n%s", errs, src, out)
		}

		out, _ = schemata.Render(fset, file, src, sites, mask)
		checkUntouchedLines(t, src, out, touchedLines(file, src, sites))
	})
}

// addSchemataSeeds seeds f with the schemata and engine fixtures.
func addSchemataSeeds(f *testing.F) {
	f.Helper()
	for _, pattern := range []string{"testdata/*/*_go", "../engine/testdata/fixtures/*_go"} {
		names, err := filepath.Glob(pattern)
		if err != nil {
			f.Fatal(err)
		}
		for _, name := range names {
			//nolint:gosec // name comes from globbing the repository's fixtures
			src, err := os.ReadFile(name)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(src)
		}
	}
}

// engineSites returns a site for every node the engine would mutate, so the
// fuzzer needs no type information.
func engineSites(file *ast.File) []schemata.Site {
	var sites []schemata.Site
	ast.Inspect(file, func(n ast.Node) bool {
		tn, ok := engine.NewTokenNode(n)
		if !ok {
			return true
		}
		types, ok := engine.MutantTypesFor(tn)
		if !ok {
			return true
		}
		sites = append(sites, schemata.Site{
			Node: n,
			Tok:  tn.Tok(),
			Muts: []schemata.Mutant{{ID: len(sites) + 1, Type: types[0]}},
		})

		return true
	})

	return sites
}

func identity(s schemata.Site, inner func(ast.Node) string) (string, error) {
	return inner(s.Node), nil
}

// mask keeps the newlines of a site and nothing else, so any byte of a site
// that leaks onto another line shows.
func mask(s schemata.Site, inner func(ast.Node) string) (string, error) {
	text := []byte(inner(s.Node))
	for i, c := range text {
		if c != '\n' {
			text[i] = 'x'
		}
	}

	return string(text), nil
}

// touchedLines returns the indexes of the lines of src that some site spans.
func touchedLines(file *token.File, src []byte, sites []schemata.Site) map[int]bool {
	touched := make(map[int]bool)
	for _, s := range sites {
		start, end := file.Offset(s.Node.Pos()), file.Offset(s.Node.End())
		first := bytes.Count(src[:start], []byte("\n"))
		last := first + bytes.Count(src[start:end], []byte("\n"))
		for line := first; line <= last; line++ {
			touched[line] = true
		}
	}

	return touched
}

// checkUntouchedLines fails t unless out has as many lines as src and every
// line not in touched is the same in both.
func checkUntouchedLines(t *testing.T, src, out []byte, touched map[int]bool) {
	t.Helper()
	before, after := bytes.Split(src, []byte("\n")), bytes.Split(out, []byte("\n"))
	if len(before) != len(after) {
		t.Fatalf("masking changed the line count from %d to %d:\n%s\nbecame\n%s", len(before), len(after), src, out)
	}
	for i := range before {
		if !touched[i] && !bytes.Equal(before[i], after[i]) {
			t.Errorf("line %d, which no site touches, changed from %q to %q", i+1, before[i], after[i])
		}
	}
}
