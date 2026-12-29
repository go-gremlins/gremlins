/*
 * Copyright 2022 The Gremlins Authors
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
	"cmp"
	"encoding/json"
	"go/ast"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TokenMutator is a mutator.Mutator of a token.Token.
//
// Since the AST is shared among mutants, it is important to avoid that more
// than one mutation is applied to the same file before writing it. For this
// reason, TokenMutator contains a cache of locks, one for each file.
// Every time a mutation is about to being applied, a lock is acquired for
// the file it is operating on. Once the mutated file is written and the token
// is put back, the lock is released.
// Keeping a lock per file instead of a lock per TokenMutator allows to apply
// mutations on different files in parallel.
type TokenMutator struct {
	pkg        string
	id         string
	function   string
	fs         *token.FileSet
	file       *ast.File
	tokenNode  *NodeToken
	source     []byte
	workDir    string
	status     mutator.Status
	mutantType mutator.Type

	// edits, when set, are the mutation in place of a swap of the token.
	edits []mutator.Edit
	// schemaEdits make the same mutation where the original statement stays in
	// the code too, as in the schema: edits may keep an expression only so that
	// nothing goes unused.
	schemaEdits []mutator.Edit

	origSnippet    []byte
	mutatedSnippet []byte
	testsRun       []string
	killedBy       []string
	coverageReason string
	retried        bool
	outcome        mutator.Outcome
}

// NewTokenMutant initialises a TokenMutator.
func NewTokenMutant(pkg string, set *token.FileSet, file *ast.File, node *NodeToken) *TokenMutator {
	return &TokenMutator{
		pkg:       pkg,
		fs:        set,
		file:      file,
		tokenNode: node,
	}
}

// newStatementMutant initialises a TokenMutator that makes the edits of sm.
func newStatementMutant(pkg string, set *token.FileSet, file *ast.File, sm StatementMutation) *TokenMutator {
	return &TokenMutator{
		pkg:        pkg,
		fs:         set,
		file:       file,
		tokenNode:  &NodeToken{TokPos: sm.Pos, TokEnd: sm.End},
		mutantType: sm.Type,

		edits:       sm.Edits,
		schemaEdits: sm.Edits,
	}
}

// SetSource sets the content of the mutant's file, which Change needs.
func (m *TokenMutator) SetSource(src []byte) {
	m.source = src
}

// ID returns the mutant's stable ID.
func (m *TokenMutator) ID() string {
	return m.id
}

// SetID sets the mutant's stable ID.
func (m *TokenMutator) SetID(id string) {
	m.id = id
}

// Function returns the declaration that holds the mutant.
func (m *TokenMutator) Function() string {
	return m.function
}

// SetFunction sets the declaration that holds the mutant.
func (m *TokenMutator) SetFunction(name string) {
	m.function = name
}

// Type returns the mutator.Type of the mutant.Mutator.
func (m *TokenMutator) Type() mutator.Type {
	return m.mutantType
}

// SetType sets the mutator.Type of the mutant.Mutator.
func (m *TokenMutator) SetType(mt mutator.Type) {
	m.mutantType = mt
}

// Status returns the mutator.Status of the mutant.Mutator.
func (m *TokenMutator) Status() mutator.Status {
	return m.status
}

// SetStatus sets the mutator.Status of the mutant.Mutator.
func (m *TokenMutator) SetStatus(s mutator.Status) {
	m.status = s
}

// Position returns the token.Position where the TokenMutator resides.
func (m *TokenMutator) Position() token.Position {
	return m.fs.Position(m.tokenNode.TokPos)
}

// EndPosition returns the token.Position where the token of the TokenMutator ends.
func (m *TokenMutator) EndPosition() token.Position {
	return m.fs.Position(m.tokenNode.TokEnd)
}

// Pos returns the token.Pos where the TokenMutator resides.
func (m *TokenMutator) Pos() token.Pos {
	return m.tokenNode.TokPos
}

// changedLines returns where the mutant starts to change the source, and the
// last line it changes: more than one line for the edits of a statement.
func (m *TokenMutator) changedLines() (token.Position, int) {
	if m.edits == nil {
		return m.Position(), m.Position().Line
	}
	file := m.fs.File(m.file.Pos())
	from, to := file.Pos(m.edits[0].From), file.Pos(m.edits[len(m.edits)-1].To)
	first := file.Position(from)

	// Counted in the file itself: a //line directive can move the end elsewhere.
	return first, first.Line + file.Line(to) - file.Line(from)
}

// Edits returns the source edits of a statement mutant in the schema, nil for a
// token's.
func (m *TokenMutator) Edits() []mutator.Edit {
	return m.schemaEdits
}

// Pkg returns the package name to which the mutant belongs.
func (m *TokenMutator) Pkg() string {
	return m.pkg
}

// Apply writes the mutated file into dir and, beside it, the go command
// overlay file that lays it over the original, and returns the overlay's
// path. The source file itself is never written, so there is nothing to roll
// back.
//
// The token is mutated and put back under the file's lock, because the AST is
// shared by every mutant of the file.
func (m *TokenMutator) Apply(dir string) (string, error) {
	name := m.sourceFile()
	fileLock(name).Lock()
	defer fileLock(name).Unlock()

	// The go command matches overlay keys against absolute paths.
	filename, err := filepath.Abs(filepath.Join(m.workDir, name))
	if err != nil {
		return "", err
	}
	//nolint:gosec // filename is internally constructed, not user input
	orig, err := os.ReadFile(filename)
	if err != nil {
		return "", err
	}
	// From the source with the token swapped, not from the printed payload: the
	// printer realigns comments and reindents, which would show lines the
	// mutant never touched.
	edits := m.swapEdits(orig)
	// A statement's edits leave the rest of the source as it was.
	payload := mutator.ApplyEdits(orig, edits)
	// The range reaches any parenthesis the swap adds lines away from the token.
	// Edits can remove lines, and the mutated source's range is that much shorter.
	first, last := lineOf(orig, edits[0].From), lineOf(orig, edits[len(edits)-1].To)
	removed := lineOf(orig, len(orig)) - lineOf(payload, len(payload))
	m.origSnippet = extractSnippet(orig, first, last, 3)
	m.mutatedSnippet = extractSnippet(payload, first, last-removed, 3)

	if m.edits == nil {
		payload = m.mutatedFile()
	}

	mutated := filepath.Join(dir, filepath.Base(filename))
	//nolint:gosec // a source file's name, in the worker's own directory
	if err := os.WriteFile(mutated, payload, 0o600); err != nil {
		return "", err
	}

	return writeOverlay(dir, map[string]string{filename: mutated})
}

// sourceFile is the file that holds the token, which a //line directive makes
// Position name another one for.
func (m *TokenMutator) sourceFile() string {
	return m.fs.PositionFor(m.tokenNode.TokPos, false).Filename
}

// swappedSource is src with the mutant's token replaced in place, plus the
// parentheses and spaces that make it parse to the program that was tested.
func (m *TokenMutator) swappedSource(src []byte) []byte {
	return mutator.ApplyEdits(src, m.swapEdits(src))
}

// swapped returns the absolute path of the mutant's file and its source with
// the token swapped in place, so every line keeps its number, which the
// printed file of Apply does not promise.
func (m *TokenMutator) swapped() (string, []byte, error) {
	name := m.sourceFile()
	filename, err := filepath.Abs(filepath.Join(m.workDir, name))
	if err != nil {
		return "", nil, err
	}
	//nolint:gosec // filename is internally constructed, not user input
	src, err := os.ReadFile(filename)
	if err != nil {
		return "", nil, err
	}
	// Another mutant of the file may have its token mutated right now.
	fileLock(name).Lock()
	defer fileLock(name).Unlock()

	return filename, m.swappedSource(src), nil
}

// compiledInPlace reports whether the mutant is in the body of a function
// that the compiler turns into code whole when it compiles the package. A
// generic function's body is compiled where it is instantiated, and a constant
// or a type can reach other packages without leaving a trace in its own.
func (m *TokenMutator) compiledInPlace() bool {
	pos := m.tokenNode.TokPos
	for _, d := range m.file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil && inSpans([]span{{fn.Body.Pos(), fn.Body.End()}}, pos) {
			return !isGeneric(fn)
		}
	}

	return false
}

// isGeneric reports whether fn has type parameters, of its own or of its
// receiver.
func isGeneric(fn *ast.FuncDecl) bool {
	if fn.Type.TypeParams != nil {
		return true
	}
	if fn.Recv == nil {
		return false
	}
	generic := false
	// A receiver is a type name, with a * or parentheses at most: only its
	// type parameters are in brackets.
	ast.Inspect(fn.Recv, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.IndexExpr, *ast.IndexListExpr:
			generic = true
		}

		return true
	})

	return generic
}

// swapEdits are the edits swappedSource makes to src, in source order.
func (m *TokenMutator) swapEdits(src []byte) []mutator.Edit {
	if m.edits != nil {
		return m.edits
	}
	start, end := m.Position().Offset, m.EndPosition().Offset
	mutated := tokenMutations[m.Type()][m.tokenNode.Tok()]
	edits := append(m.regroup(mutated), mutator.Edit{Text: unglued(src, start, end, mutated.String()), From: start, To: end})
	// A parenthesis closed right before the token goes before it.
	slices.SortFunc(edits, func(a, b mutator.Edit) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})

	return edits
}

// unglued is op with a space on each side where it would otherwise merge with
// the operator next to it, as a+-b would become a--b.
func unglued(src []byte, start, end int, op string) string {
	const operatorChars = "+-*/%&|^<>=!:."
	if strings.IndexByte(operatorChars, src[start-1]) >= 0 {
		op = " " + op
	}
	if strings.IndexByte(operatorChars, src[end]) >= 0 {
		op += " "
	}

	return op
}

// regroup parenthesizes what the mutated operator would group differently:
// the printer of the tested file adds the same parentheses.
func (m *TokenMutator) regroup(mutated token.Token) []mutator.Edit {
	expr := m.tokenNode.expr
	if expr == nil {
		return nil
	}
	now := mutated.Precedence()
	var edits []mutator.Edit
	if now < expr.Op.Precedence() {
		edits = m.parenthesize(edits, expr)
	}
	if x, ok := expr.X.(*ast.BinaryExpr); ok && x.Op.Precedence() < now {
		edits = m.parenthesize(edits, x)
	}
	if y, ok := expr.Y.(*ast.BinaryExpr); ok && y.Op.Precedence() <= now {
		edits = m.parenthesize(edits, y)
	}

	return edits
}

func (m *TokenMutator) parenthesize(edits []mutator.Edit, n ast.Node) []mutator.Edit {
	from, to := m.fs.Position(n.Pos()).Offset, m.fs.Position(n.End()).Offset

	return append(edits, mutator.Edit{Text: "(", From: from, To: from}, mutator.Edit{Text: ")", From: to, To: to})
}

// mutatedFile prints the file with the token mutated, and puts the token back.
func (m *TokenMutator) mutatedFile() []byte {
	actual := m.tokenNode.Tok()
	m.tokenNode.SetTok(tokenMutations[m.Type()][actual])
	defer m.tokenNode.SetTok(actual)

	// The printer fails only on its writer, and a bytes.Buffer never does.
	w := &bytes.Buffer{}
	_ = printer.Fprint(w, m.fs, m.file)

	return w.Bytes()
}

// writeOverlay writes into dir the go command overlay file that replaces
// each key of replace with its value, and returns its path.
func writeOverlay(dir string, replace map[string]string) (string, error) {
	// A map of strings always marshals.
	data, _ := json.Marshal(struct{ Replace map[string]string }{replace})
	overlay := filepath.Join(dir, "overlay.json")

	return overlay, os.WriteFile(overlay, data, 0o600)
}

var (
	locks = make(map[string]*sync.Mutex)
	mutex sync.RWMutex
)

func fileLock(filename string) *sync.Mutex {
	lock, ok := cachedLock(filename)
	if !ok {
		mutex.Lock()
		defer mutex.Unlock()
		lock, ok = locks[filename]
		if !ok {
			lock = &sync.Mutex{}
			locks[filename] = lock

			return lock
		}

		return lock
	}

	return lock
}

func cachedLock(filename string) (*sync.Mutex, bool) {
	mutex.RLock()
	defer mutex.RUnlock()
	lock, ok := locks[filename]

	return lock, ok
}

// SetWorkdir sets the directory holding the source the TokenMutator mutates:
// its file is read from there, and the overlay Apply writes replaces it there.
// By default, it is the directory the process runs in.
func (m *TokenMutator) SetWorkdir(path string) {
	m.workDir = path
}

// Workdir returns the directory holding the source the TokenMutator mutates.
func (m *TokenMutator) Workdir() string {
	return m.workDir
}

// OrigSnippet returns the original code snippet around the mutation point.
func (m *TokenMutator) OrigSnippet() []byte {
	return m.origSnippet
}

// TestsRun returns the tests run against the TokenMutator, empty when whole
// suites ran.
func (m *TokenMutator) TestsRun() []string {
	return m.testsRun
}

// SetTestsRun records the tests run against the TokenMutator.
func (m *TokenMutator) SetTestsRun(tests []string) {
	m.testsRun = tests
}

// KilledBy returns the tests that failed against the TokenMutator.
func (m *TokenMutator) KilledBy() []string {
	return m.killedBy
}

// SetKilledBy records the tests that failed against the TokenMutator.
func (m *TokenMutator) SetKilledBy(tests []string) {
	m.killedBy = tests
}

// Retried reports whether the TokenMutator's status comes from a second run.
func (m *TokenMutator) Retried() bool {
	return m.retried
}

// SetRetried records whether the TokenMutator's status comes from a second run.
func (m *TokenMutator) SetRetried(retried bool) {
	m.retried = retried
}

// CoverageReason says why the coverage profile can't show a NOT COVERED
// TokenMutator ran, if it can't.
func (m *TokenMutator) CoverageReason() string {
	return m.coverageReason
}

// SetCoverageReason records why the coverage profile can't show the
// TokenMutator ran.
func (m *TokenMutator) SetCoverageReason(reason string) {
	m.coverageReason = reason
}

// Outcome returns what testing the TokenMutator found besides its status.
func (m *TokenMutator) Outcome() mutator.Outcome {
	return m.outcome
}

// SetOutcome records what testing the TokenMutator found besides its status.
func (m *TokenMutator) SetOutcome(o mutator.Outcome) {
	m.outcome = o
}

// MutatedSnippet returns the mutated code snippet around the mutation point.
func (m *TokenMutator) MutatedSnippet() []byte {
	return m.mutatedSnippet
}

// Change returns what the TokenMutator changes in its file, with the
// parentheses the swap adds. It reads the token, so no mutant of the file may
// be running.
func (m *TokenMutator) Change() mutator.Change {
	edits := m.swapEdits(m.source)
	from, to := edits[0].From, edits[len(edits)-1].To
	mutated := mutator.ApplyEdits(m.source, edits)
	var before, after token.Token
	if m.edits == nil {
		before = m.tokenNode.Tok()
		after = tokenMutations[m.Type()][before]
	}

	return mutator.Change{
		File:   m.sourceFile(),
		Source: m.source,
		From:   from,
		To:     to,
		Text:   string(mutated[from : len(mutated)-(len(m.source)-to)]),
		Old:    before,
		New:    after,
	}
}

// lineOf returns the 1-based line of src that offset falls on.
func lineOf(src []byte, offset int) int {
	return bytes.Count(src[:offset], []byte("\n")) + 1
}

// extractSnippet extracts lines first to last, both 1-based, with
// contextLines more on each side.
func extractSnippet(content []byte, first, last, contextLines int) []byte {
	lines := bytes.Split(content, []byte("\n"))

	end := min(last+contextLines, len(lines))
	start := min(max(first-contextLines-1, 0), end)

	return bytes.Join(lines[start:end], []byte("\n"))
}
