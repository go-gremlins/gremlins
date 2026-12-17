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
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"testing"
	"testing/fstest"

	"golang.org/x/tools/go/ast/astutil"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// discoverMutants returns every mutant of every type the engine finds in src,
// placed at p/p.go. It returns false when src does not parse.
func discoverMutants(t testing.TB, src []byte) ([]*TokenMutator, bool) {
	t.Helper()
	if _, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments); err != nil {
		return nil, false
	}
	t.Cleanup(resetConfiguration)
	resetConfiguration()
	configuration.Set(configuration.UnleashDryRunKey, true)

	fsys := fstest.MapFS{"p/p.go": {Data: src}}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	eng := New(mod, CodeData{}, nil, WithDirFs(fsys), WithViability(nil))
	found, err := eng.Discover()
	if err != nil {
		t.Fatal(err)
	}
	mutants := make([]*TokenMutator, 0, len(found))
	for _, m := range found {
		tm, ok := m.(*TokenMutator)
		if !ok {
			t.Fatalf("want a *TokenMutator, got %T", m)
		}
		mutants = append(mutants, tm)
	}

	return mutants, true
}

// resetConfiguration restores the configuration the package's tests start
// from: every mutant type enabled, nothing else set.
func resetConfiguration() {
	configuration.Reset()
	for _, mt := range mutator.Types {
		configuration.Set(configuration.MutantTypeEnabledKey(mt), true)
	}
}

// sameProgram fails t unless shown and tested both parse and differ, at most,
// in parentheses, layout and comments.
func sameProgram(t testing.TB, shown, tested []byte) {
	t.Helper()
	if s, w := printNoParens(t, shown), printNoParens(t, tested); s != w {
		t.Errorf("shown program\n%s\nis not the tested one\n%s", shown, tested)
	}
}

// printNoParens prints src without its parentheses, comments or layout.
func printNoParens(t testing.TB, src []byte) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatalf("%v in\n%s", err, src)
	}
	var b bytes.Buffer
	// An empty FileSet hides the original lines, so layout can't differ.
	if err := printer.Fprint(&b, token.NewFileSet(), stripParens(f)); err != nil {
		t.Fatal(err)
	}

	return b.String()
}

// stripParens returns n with every *ast.ParenExpr replaced by its content.
func stripParens(n ast.Node) ast.Node {
	return astutil.Apply(n, nil, func(c *astutil.Cursor) bool {
		if p, ok := c.Node().(*ast.ParenExpr); ok {
			c.Replace(p.X)
		}

		return true
	})
}
