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

package schemata

import (
	"fmt"
	"go/ast"
	"path/filepath"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// statement returns the smallest statement of lp that holds edits, those of the
// mutant i, and the Mutant to place there. It returns nil if the loaded source
// does not have the mutant where the engine found it.
func (p *preparer) statement(lp *packages.Package, i int, edits []mutator.Edit) (ast.Stmt, Mutant) {
	mu := Mutant{ID: i + 1, Type: p.muts[i].Type()}
	pos := p.muts[i].Position()
	for _, f := range lp.Syntax {
		tf := lp.Fset.File(f.Pos())
		if filepath.Clean(tf.Name()) != p.file(i) {
			continue
		}
		// A line directive moves the position the engine gives, not the offset.
		if at := tf.PositionFor(tf.Pos(pos.Offset), false); at.Line != pos.Line || at.Column != pos.Column {
			return nil, mu
		}
		// Pos puts an offset past the end of a file that got shorter at its end,
		// which no statement holds.
		for _, e := range edits {
			mu.Edits = append(mu.Edits, Edit{Text: e.Text, From: tf.Pos(e.From), To: tf.Pos(e.To)})
		}

		return smallestStatement(f, mu.Edits), mu
	}

	return nil, mu
}

// smallestStatement returns the smallest statement in root that holds every one
// of edits, which are in source order, or nil.
func smallestStatement(root ast.Node, edits []Edit) ast.Stmt {
	var smallest ast.Stmt
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil || !holds(n, edits) {
			return false
		}
		if st, ok := n.(ast.Stmt); ok {
			smallest = st
		}

		return true
	})

	return smallest
}

// holds reports whether n holds every one of edits.
func holds(n ast.Node, edits []Edit) bool {
	return len(edits) > 0 && n.Pos() <= edits[0].From && edits[len(edits)-1].To <= n.End()
}

// returned rewrites a return as a one-line switch on the active mutant, whose
// arms are the mutants, before the original return: it stays the statement
// that ends the function.
func (r *rewriter) returned(s Site, n *ast.ReturnStmt, inner func(ast.Node) string) (string, error) {
	var b strings.Builder
	b.WriteString("switch " + r.prefix + "Active {")
	for i, m := range s.Muts {
		if _, err := ids(Site{Muts: s.Muts[i : i+1]}, mutator.ReturnBool); err != nil {
			return "", err
		}
		if !holds(n, m.Edits) {
			return "", fmt.Errorf("%w: the edits of mutant %d are not in the statement", ErrUnsupported, m.ID)
		}
		fmt.Fprintf(&b, " case %d: %sReached(); %s;", m.ID, r.prefix, edited(n, m.Edits, inner))
	}
	b.WriteString(" }; " + inner(n))

	return b.String(), nil
}

// edited returns the source of n with edits made.
func edited(n ast.Node, edits []Edit, inner func(ast.Node) string) string {
	var b strings.Builder
	at := n.Pos()
	for _, e := range edits {
		b.WriteString(inner(srcRange{at, e.From}) + e.Text)
		at = e.To
	}
	b.WriteString(inner(srcRange{at, n.End()}))

	return b.String()
}
