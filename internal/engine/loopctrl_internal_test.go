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
	"testing"
)

// TestTailBranchesLeavesOutFallthrough checks that a `fallthrough` ending a case is not collected
// with the tail `break` and `continue` statements: it is no loop control.
func TestTailBranchesLeavesOutFallthrough(t *testing.T) {
	t.Parallel()

	const src = `package p

func f(n int) {
	for i := 0; i < n; i++ {
		switch {
		case i == 0:
			fallthrough
		default:
			continue
		}
	}
}
`
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, "p.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var loop *ast.ForStmt
	ast.Inspect(file, func(n ast.Node) bool {
		if f, ok := n.(*ast.ForStmt); ok {
			loop = f
		}

		return loop == nil
	})

	got := tailBranches(loop)
	if len(got) != 1 {
		t.Fatalf("want 1 tail branch, got %d", len(got))
	}
	if b, ok := got[0].(*ast.BranchStmt); !ok || b.Tok != token.CONTINUE {
		t.Errorf("want the continue, got %#v", got[0])
	}
}
