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
	"fmt"
	"go/ast"
	"go/token"
	"strings"
	"sync"
	"unicode"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

const (
	directivePrefix = "//nomutant:"
	directiveAll    = "all"
)

// directiveScope is the set of mutator types a directive suppresses;
// all=true means every type.
type directiveScope struct {
	types map[mutator.Type]struct{}
	// note is the free text after the type list, saying why.
	note string
	all  bool
}

func (s directiveScope) matches(mt mutator.Type) bool {
	if s.all {
		return true
	}
	_, ok := s.types[mt]

	return ok
}

// blockDirective binds a directiveScope to the byte-offset range
// [startOffset, endOffset), as Go's own node positions are.
type blockDirective struct {
	scope       directiveScope
	startOffset int
	endOffset   int
}

// directiveIndex answers whether a (position, mutator type) pair is
// suppressed by a //nomutant directive. It is built once per file.
type directiveIndex struct {
	// fileScopes are kept apart, so a mutant gets the note of the directive
	// that names its type, not every file-level note.
	fileScopes []directiveScope
	byLine     map[int]directiveScope
	blocks     []blockDirective
}

func (idx *directiveIndex) isSuppressed(pos token.Position, mt mutator.Type) bool {
	_, ok := idx.suppression(pos, mt)

	return ok
}

// suppression returns the note of the directive that suppresses the pair, if any.
func (idx *directiveIndex) suppression(pos token.Position, mt mutator.Type) (string, bool) {
	if idx == nil {
		return "", false
	}
	for _, s := range idx.fileScopes {
		if s.matches(mt) {
			return s.note, true
		}
	}
	// Scopes add up: any enclosing directive that names the type wins.
	for _, b := range idx.blocks {
		if pos.Offset >= b.startOffset && pos.Offset < b.endOffset && b.scope.matches(mt) {
			return b.scope.note, true
		}
	}
	if s, ok := idx.byLine[pos.Line]; ok && s.matches(mt) {
		return s.note, true
	}

	return "", false
}

func (idx *directiveIndex) addBlock(set *token.FileSet, node ast.Node, scope directiveScope) {
	idx.blocks = append(idx.blocks, blockDirective{
		scope:       scope,
		startOffset: set.Position(node.Pos()).Offset,
		endOffset:   set.Position(node.End()).Offset,
	})
}

// buildDirectiveIndex finds the file's //nomutant directives and classifies
// each as file, end-of-line or own-line scope. Bad ones are logged.
func buildDirectiveIndex(set *token.FileSet, file *ast.File) *directiveIndex {
	if !mentionsNomutant(file) {
		return nil
	}
	idx := &directiveIndex{byLine: map[int]directiveScope{}}

	tokenLines := collectTokenLines(set, file)
	packageLine := set.Position(file.Package).Line

	for _, cg := range file.Comments {
		for _, c := range cg.List {
			scope, ok := parseDirective(set, c)
			if !ok {
				continue
			}
			line := set.Position(c.Pos()).Line

			switch {
			case line <= packageLine:
				idx.fileScopes = append(idx.fileScopes, scope)
			case tokenLines[line]:
				// End-of-line: the line, plus the statement it ends.
				idx.byLine[line] = scope
				if node, found := outermostStmtEndingAtLine(set, file, line); found {
					idx.addBlock(set, node, scope)
				}
			default:
				// Own line: the node that starts on the next line.
				if node, found := largestNodeStartingAtLine(set, file, line+1); found {
					idx.addBlock(set, node, scope)
				} else {
					log.Errorf("ignoring //nomutant directive at %s: it applies to nothing; "+
						"put it directly above a statement or declaration\n", set.Position(c.Pos()))
				}
			}
		}
	}

	return idx
}

// mentionsNomutant reports whether any comment could be a directive, so
// files without one skip the AST walks.
func mentionsNomutant(file *ast.File) bool {
	for _, cg := range file.Comments {
		for _, c := range cg.List {
			if strings.Contains(c.Text, "nomutant") {
				return true
			}
		}
	}

	return false
}

// parseDirective recognises "//nomutant:all" and "//nomutant:t1,t2", each
// optionally followed by a reason. Bad or legacy forms are logged.
func parseDirective(set *token.FileSet, c *ast.Comment) (directiveScope, bool) {
	text := strings.TrimSpace(c.Text)
	if !strings.HasPrefix(text, directivePrefix) {
		if isLegacyDirective(text) {
			log.Errorf("ignoring //nomutant directive at %s: write //nomutant:all "+
				"(no space) to suppress every mutator\n", set.Position(c.Pos()))
		}

		return directiveScope{}, false
	}
	pos := set.Position(c.Pos())
	typeList, note := splitTypeListAndReason(text[len(directivePrefix):])
	if typeList == "" {
		log.Errorf("ignoring malformed //nomutant directive at %s: empty type list\n", pos)

		return directiveScope{}, false
	}

	types := map[mutator.Type]struct{}{}
	for _, name := range strings.Split(typeList, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if name == directiveAll {
			return directiveScope{all: true, note: note}, true
		}
		mt, ok := mutatorTypeByConfigKey(name)
		if !ok {
			mt, ok = mutatorTypeByOldConfigKey(name)
			if ok {
				warnOnce(configuration.DeprecationWarning(name,
					fmt.Sprintf(" in the //nomutant directive at %s", pos), configKeyForType(mt), false))
			}
		}
		if !ok {
			log.Errorf("ignoring unknown mutator type %q in //nomutant directive at %s\n", name, pos)

			continue
		}
		types[mt] = struct{}{}
	}
	if len(types) == 0 {
		return directiveScope{}, false
	}

	return directiveScope{types: types, note: note}, true
}

// isLegacyDirective reports the bare "//nomutant" form and the "// nomutant"
// spelling gofmt turns a directive into; neither suppresses anything.
func isLegacyDirective(text string) bool {
	rest := strings.TrimLeft(strings.TrimPrefix(text, "//"), " \t")
	if !strings.HasPrefix(rest, "nomutant") {
		return false
	}
	rest = rest[len("nomutant"):]

	return rest == "" || rest[0] == ':' || unicode.IsSpace(rune(rest[0]))
}

// splitTypeListAndReason splits "a-b, c-d reason" into the type list and
// the free-text reason, which may itself contain commas.
func splitTypeListAndReason(rest string) (string, string) {
	for i, r := range rest {
		if !unicode.IsSpace(r) {
			continue
		}
		// Whitespace next to a comma is still inside the list.
		after := strings.TrimLeftFunc(rest[i:], unicode.IsSpace)
		prevComma := strings.HasSuffix(strings.TrimRightFunc(rest[:i], unicode.IsSpace), ",")
		if prevComma || strings.HasPrefix(after, ",") {
			continue
		}

		return strings.TrimSpace(rest[:i]), strings.TrimSpace(after)
	}

	return strings.TrimSpace(rest), ""
}

// mutatorTypeByConfigKey maps a configuration key such as "arithmetic-base"
// to its mutator.Type.
func mutatorTypeByConfigKey(name string) (mutator.Type, bool) {
	for _, mt := range mutator.Types {
		if configKeyForType(mt) == name {
			return mt, true
		}
	}

	return 0, false
}

// warned holds the warnings already logged: a run can read a file more than
// once, as --mutant does to find its mutants.
var warned sync.Map

// warnOnce logs warning unless it was logged before.
func warnOnce(warning string) {
	if _, seen := warned.LoadOrStore(warning, struct{}{}); !seen {
		log.Warnf("%s\n", warning)
	}
}

// mutatorTypeByOldConfigKey maps the old name of a mutator type, such as
// "invert-bwassign", to the type.
func mutatorTypeByOldConfigKey(name string) (mutator.Type, bool) {
	for _, r := range mutator.RenamedTypes {
		if strings.ToLower(strings.ReplaceAll(r.Old, "_", "-")) == name {
			return r.Type, true
		}
	}

	return 0, false
}

func configKeyForType(mt mutator.Type) string {
	s := strings.ReplaceAll(mt.String(), "_", "-")

	return strings.ToLower(s)
}

// collectTokenLines returns the lines on which a node starts or ends, so a
// comment after a closing "}" or ")" counts as end-of-line.
func collectTokenLines(set *token.FileSet, file *ast.File) map[int]bool {
	lines := map[int]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if _, isCG := n.(*ast.CommentGroup); isCG {
			return false
		}
		lines[set.Position(n.Pos()).Line] = true
		lines[set.Position(n.End()).Line] = true

		return true
	})

	return lines
}

// largestNodeStartingAtLine finds the widest node starting on line, e.g. the
// FuncDecl rather than its name.
func largestNodeStartingAtLine(set *token.FileSet, file *ast.File, line int) (ast.Node, bool) {
	var (
		best     ast.Node
		bestSpan token.Pos
	)
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if _, isCG := n.(*ast.CommentGroup); isCG {
			return false
		}
		if set.Position(n.Pos()).Line != line {
			return true
		}
		span := n.End() - n.Pos()
		if best == nil || span > bestSpan {
			best = n
			bestSpan = span
		}

		return true
	})

	return best, best != nil
}

// outermostStmtEndingAtLine finds the widest statement, declaration or spec
// ending on line. Blocks and case clauses are skipped: they end with their
// last inner statement or at a "}" that closes something else. ast.Inspect
// visits a node before its children, and siblings in source order, so the
// first match starts first and is the outer one of any that start together.
func outermostStmtEndingAtLine(set *token.FileSet, file *ast.File, line int) (ast.Node, bool) {
	var best ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		switch n.(type) {
		case nil, *ast.CommentGroup:
			return false
		case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause:
			return true
		case ast.Stmt, ast.Decl, ast.Spec:
			if best == nil && set.Position(n.End()).Line == line {
				best = n
			}
		}

		return true
	})

	return best, best != nil
}
