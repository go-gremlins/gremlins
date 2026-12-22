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
	"cmp"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// A constant the compiler needs, such as an array length, can't be chosen at
// run time. So the innermost function body around it starts with a copy of
// itself for each mutant, holding the plain mutant, that runs instead:
//
//	func F() int {if _gActive == 7 { _gReached(); const n = 2-1; return n }; const n = 2+1; return n }
//
// The copy is a block of the same function, so its parameters, results, defers,
// recover and callers are those of the original. Line directives keep every
// line's number.

// maxCopies is the most text, in bytes, the copies of one body may add: a big
// function with many such constants would take longer to compile than its
// mutants do one by one.
const maxCopies = 1 << 20

// bodyStart is the Node of the Site standing for the compile-time sites of a
// function body: the empty range after its opening brace, at line and column.
type bodyStart struct {
	body         *ast.BlockStmt
	line, column int
	results      bool
}

func (b bodyStart) Pos() token.Pos { return b.body.Lbrace + 1 }
func (b bodyStart) End() token.Pos { return b.body.Lbrace + 1 }

// isBodyStart reports whether s stands for compile-time sites, whose rewrite sets
// its own line numbers.
func isBodyStart(s Site) bool {
	_, ok := s.Node.(bodyStart)

	return ok
}

// enclosingBody returns the start of the innermost function body holding n. A
// file with line directives has none: the copies' own would undo them.
func (r *rewriter) enclosingBody(fset *token.FileSet, n ast.Node) (bodyStart, bool) {
	if slices.ContainsFunc(r.files, func(f *ast.File) bool {
		return fset.File(f.Pos()) == fset.File(n.Pos()) && hasLineDirective(f)
	}) {
		return bodyStart{}, false
	}
	child := n
	for p, ok := r.parent(n); ok; child, p = p, r.parents[p] {
		var body *ast.BlockStmt
		var typ *ast.FuncType
		switch p := p.(type) {
		case nil:
			return bodyStart{}, false
		case *ast.FuncDecl:
			body, typ = p.Body, p.Type
		case *ast.FuncLit:
			body, typ = p.Body, p.Type
		}
		if body != nil && child == body {
			at := fset.Position(body.Lbrace + 1)

			return bodyStart{body: body, line: at.Line, column: at.Column, results: typ.Results.NumFields() > 0}, true
		}
	}

	return bodyStart{}, false
}

// hasLineDirective reports whether a comment of f may set a line number.
func hasLineDirective(f *ast.File) bool {
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//line ") || strings.HasPrefix(c.Text, "/*line ") {
				return true
			}
		}
	}

	return false
}

// bodyCopies rewrites the empty start b of a function body as a copy of the body
// for each mutant of s.Members. inner gives the original text: b holds no site.
func (r *rewriter) bodyCopies(s Site, b bodyStart, inner func(ast.Node) string) (string, error) {
	if size := len(s.Muts) * len(inner(srcRange{b.End(), b.body.Rbrace})); size > maxCopies {
		return "", fmt.Errorf("%w: %d copies of a function body come to %d bytes", ErrUnsupported, len(s.Muts), size)
	}
	at := fmt.Sprintf("/*line :%d:%d*/", b.line, b.column)
	var out strings.Builder
	for _, m := range s.Members {
		for _, mu := range m.Muts {
			if mu.ID < 1 {
				return "", fmt.Errorf("%w: mutant ID %d, but IDs start at 1", ErrUnsupported, mu.ID)
			}
			to, ok := constMutation(mu.Type, m.Tok)
			if !ok {
				return "", fmt.Errorf("%w: no form for %s at %s", ErrUnsupported, mu.Type, m.Tok)
			}
			fmt.Fprintf(&out, "if %sActive == %d { %sReached(); %s", r.prefix, mu.ID, r.prefix, at)
			out.WriteString(r.copyBody(b.body, m.Node, to, r.prefix+strconv.Itoa(mu.ID)+"_", inner))
			if !b.results {
				out.WriteString("; return")
			}
			out.WriteString(" }; ")
		}
	}

	return out.String() + at, nil
}

// textEdit replaces the text of the node at.
type textEdit struct {
	at   ast.Node
	text string
}

// copyBody is the text between body's braces with the operator of n replaced by
// to. Its labels, which share the function's one scope with the original's,
// take the prefix, which no name of the package starts with.
func (r *rewriter) copyBody(body *ast.BlockStmt, n ast.Node, to token.Token, prefix string, inner func(ast.Node) string) string {
	mutated := mutatedOperation(n, to, inner)
	// The line breaks around the operator go where any may: after a parenthesis.
	lost := strings.Count(inner(n), "\n") - strings.Count(mutated, "\n")
	edits := []textEdit{{at: n, text: "(" + strings.Repeat("\n", lost) + mutated[1:]}}
	ast.Inspect(body, func(x ast.Node) bool {
		var label *ast.Ident
		switch x := x.(type) {
		case *ast.FuncLit:
			return false // a function of its own, with labels of its own
		case *ast.LabeledStmt:
			label = x.Label
		case *ast.BranchStmt:
			label = x.Label
		}
		if label != nil {
			edits = append(edits, textEdit{at: label, text: prefix + label.Name})
		}

		return true
	})
	for i, st := range body.List {
		edits = append(edits, r.assignParams(body, st, prefix+strconv.Itoa(i)+"_")...)
	}
	slices.SortStableFunc(edits, func(a, b textEdit) int { return cmp.Compare(a.at.Pos(), b.at.Pos()) })
	var out strings.Builder
	pos := body.Lbrace + 1
	for _, e := range edits {
		out.WriteString(inner(srcRange{pos, e.at.Pos()}))
		out.WriteString(e.text)
		pos = e.at.End()
	}
	out.WriteString(inner(srcRange{pos, body.Rbrace}))

	return out.String()
}

// assignParams returns the edits for st, a statement of body itself, when it is a
// := that assigns to a parameter or result. These share the body's scope but not
// the copy's, a block inside it, where := would declare them anew: err, x := f()
// becomes tmp, x := f(); err = tmp.
func (r *rewriter) assignParams(body *ast.BlockStmt, st ast.Stmt, prefix string) []textEdit {
	for l, ok := st.(*ast.LabeledStmt); ok; l, ok = st.(*ast.LabeledStmt) {
		st = l.Stmt
	}
	as, ok := st.(*ast.AssignStmt)
	if !ok || as.Tok != token.DEFINE {
		return nil
	}
	var edits []textEdit
	var params, tmps []string
	for _, x := range as.Lhs {
		id, _ := x.(*ast.Ident)
		// A name := does not declare is one this scope holds, and comes before
		// the body only as a parameter, result or receiver.
		if obj := r.info.Uses[id]; obj != nil && obj.Pos() < body.Lbrace { //nomutant:conditionals-boundary no name is declared at a brace
			tmp := prefix + id.Name
			params, tmps = append(params, id.Name), append(tmps, tmp)
			edits = append(edits, textEdit{at: id, text: tmp})
		}
	}
	if edits == nil {
		return nil
	}
	after := "; " + strings.Join(params, ", ") + " = " + strings.Join(tmps, ", ")

	return append(edits, textEdit{at: srcRange{as.End(), as.End()}, text: after})
}
