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

// Package engine orchestrates mutation testing by discovering, applying, and testing mutations.
package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"hash"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/exclusion"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/shard"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// Engine is the "engine" that performs the mutation testing.
//
// It traverses the AST of the project, finds which TokenMutator can be applied and
// performs the actual mutation testing.
type Engine struct {
	fs           fs.FS
	jDealer      ExecutorDealer
	codeData     CodeData
	mutantStream chan mutator.Mutator
	module       gomodule.GoModule
	logger       report.MutantLogger
	// build decides which files the go command compiles here; the others are not mutated.
	build build.Context
	// mutantIDs, when set, restricts the run to the mutants with these IDs.
	mutantIDs []string
	// viability, when set, drops the mutants the compiler would reject.
	viability Viability
	// excludedCalls finds the mutants inside calls --exclude-calls names.
	excludedCalls *callExcluder
	progress      Progress
	// judged, when set, is called with each mutant once it has its final status.
	judged func(mutator.Mutator)
	// shard is the share of the mutants the run tests.
	shard shard.Shard
	// tree is the hash of the module's code, which the digest covers.
	tree string
	// listed hashes tree and every mutant the walk found, whatever its shard.
	listed hash.Hash
}

// CodeData is used to check if the mutant should be executed.
type CodeData struct {
	Cov           coverage.Profile
	Diff          diff.Diff
	Exclusion     exclusion.Rules
	ExcludedCalls exclusion.Calls
}

// Option for the Engine initialization.
type Option func(m Engine) Engine

// New instantiates an Engine.
//
// It gets a fs.FS on which to perform the analysis, a CodeData to
// check if the mutants are executable and a sets of Option.
func New(mod gomodule.GoModule, codeData CodeData, jDealer ExecutorDealer, opts ...Option) Engine {
	dir := filepath.Join(mod.Root, mod.CallingDir)
	tags := configuration.Get[string](configuration.UnleashTagsKey)
	types := NewTypeViability(dir, tags)
	mut := Engine{
		module:        mod,
		jDealer:       jDealer,
		codeData:      codeData,
		fs:            os.DirFS(dir),
		logger:        report.NewLogger(),
		build:         buildContext(tags),
		viability:     types,
		excludedCalls: newCallExcluder(codeData.ExcludedCalls, types),
		progress:      noProgress{},
	}
	for _, opt := range opts {
		mut = opt(mut)
	}

	return mut
}

// WithDirFs overrides the fs.FS of the module (mainly used for testing purposes).
func WithDirFs(dirFS fs.FS) Option {
	return func(m Engine) Engine {
		m.fs = dirFS

		return m
	}
}

// WithMutantIDs restricts the run to the mutants with the given IDs.
func WithMutantIDs(ids ...string) Option {
	return func(m Engine) Engine {
		m.mutantIDs = ids

		return m
	}
}

// WithViability overrides the Viability asked before a mutant is emitted; nil
// emits every mutant the token table maps.
func WithViability(v Viability) Option {
	return func(m Engine) Engine {
		m.viability = v

		return m
	}
}

// WithProgress reports to p the mutants the run will test and each verdict.
func WithProgress(p Progress) Option {
	return func(m Engine) Engine {
		m.progress = p

		return m
	}
}

// WithJudged calls f with every mutant of the run, one at a time, as each gets
// its final status.
func WithJudged(f func(mutator.Mutator)) Option {
	return func(m Engine) Engine {
		m.judged = f

		return m
	}
}

// WithShard restricts the run to the mutants of s. tree is the hash of the
// module's code, which the shards of a run share.
func WithShard(s shard.Shard, tree string) Option {
	return func(m Engine) Engine {
		m.shard, m.tree = s, tree

		return m
	}
}

// Discover lists the mutants found, without testing them. The error is why
// the root could not be walked.
func (mu *Engine) Discover() ([]mutator.Mutator, error) {
	mu.mutantStream = make(chan mutator.Mutator)
	walkErr := make(chan error, 1)
	go func() {
		defer close(mu.mutantStream)
		_, err := mu.walk()
		walkErr <- err
	}()
	var mutants []mutator.Mutator
	for m := range mu.mutantStream {
		mutants = append(mutants, m)
	}

	return mutants, <-walkErr
}

// Run executes the mutation testing.
//
// It walks the fs.FS provided and checks every .go file which is not a test,
// except for files in testdata and vendor directories, in directories whose
// names start with "." or "_", and in nested modules (directories with their
// own go.mod). For each file it will scan for tokenMutations and gather all
// the mutants found.
func (mu *Engine) Run(ctx context.Context) report.Results {
	mu.mutantStream = make(chan mutator.Mutator)
	type walkResult struct {
		files map[string]bool
		err   error
	}
	walked := make(chan walkResult, 1)
	go func() {
		defer close(mu.mutantStream)
		files, err := mu.walk()
		walked <- walkResult{files: files, err: err}
	}()

	start := time.Now()
	res := mu.executeTests(ctx)
	select {
	case w := <-walked:
		res.DiffUnmatched, res.WalkErr = mu.diffUnmatched(w.files), w.err
		res.DiffFiles = mu.diffFiles(w.files)
		res.Digest = hex.EncodeToString(mu.listed.Sum(nil))
	default: // cancelled before the walk finished
	}
	res.Elapsed = time.Since(start)
	res.Module = mu.module.Name
	res.Root = mu.module.Root
	res.CallingDir = mu.module.CallingDir

	return res
}

// walk sends the mutants of every file the run covers and returns the Go
// files it walked. A directory it can't read is logged and passed over; the
// root failing is returned, since then nothing was looked at.
func (mu *Engine) walk() (map[string]bool, error) {
	mu.listed = sha256.New()
	_, _ = fmt.Fprintln(mu.listed, mu.tree)
	walked := map[string]bool{}
	err := fs.WalkDir(mu.fs, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == "." {
				return err
			}
			log.Errorf("could not read %s, skipping it: %v\n", path, err)

			return nil
		}
		if d != nil && d.IsDir() && (isSkippedDir(mu.fs, path, d) || !mu.module.Reaches(path)) {
			return fs.SkipDir
		}
		isGoCode := filepath.Ext(path) == ".go" && !strings.HasSuffix(path, "_test.go")
		if isGoCode {
			walked[path] = true
		}

		if isGoCode && mu.module.Covers(path) && !mu.excluded(path) && mu.builds(path) {
			mu.runOnFile(path)
		}

		return nil
	})
	mu.excludedCalls.warnUnmatched()

	return walked, err
}

// isSkippedDir reports whether dir holds code that is not the module's own:
// testdata routinely holds intentionally malformed Go fixtures, and vendor
// holds third-party code. The go command's ./... skips both as well, along
// with directories whose names start with "." or "_", and nested modules
// (directories with their own go.mod). The root "." itself is never skipped.
func isSkippedDir(fsys fs.FS, path string, d fs.DirEntry) bool {
	if path == "." {
		return false
	}
	name := d.Name()
	if name == "testdata" || name == "vendor" ||
		strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	if info, err := fs.Stat(fsys, pathpkg.Join(path, "go.mod")); err == nil && !info.IsDir() {
		return true
	}

	return false
}

// diffUnmatched returns the Go files the diff changed when none of them was
// walked, which means the diff's paths and the run's do not meet.
func (mu *Engine) diffUnmatched(walked map[string]bool) []string {
	changed := mu.codeData.Diff.ChangedGoFiles()
	for _, name := range changed {
		if walked[name] {
			return nil
		}
	}

	return changed
}

// diffFiles lists the Go files the diff changed, with their changed lines.
func (mu *Engine) diffFiles(walked map[string]bool) []report.DiffFile {
	var files []report.DiffFile
	for _, name := range mu.codeData.Diff.ChangedGoFiles() {
		f := report.DiffFile{Name: name, Walked: walked[name]}
		for _, c := range mu.codeData.Diff[diff.FileName(name)] {
			f.Changes = append(f.Changes, [2]int{c.StartLine, c.EndLine})
		}
		files = append(files, f)
	}

	return files
}

// buildContext is go/build's default context (GOOS, GOARCH, cgo) plus the
// run's comma-separated --tags.
func buildContext(tags string) build.Context {
	ctx := build.Default
	ctx.BuildTags = strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ' ' })

	return ctx
}

// builds reports whether the go command compiles path (slash-separated, in
// the engine's fs.FS) on this platform with the run's tags. A file whose
// header cannot be read is kept.
func (mu *Engine) builds(path string) bool {
	ctx := mu.build
	ctx.JoinPath = pathpkg.Join
	ctx.OpenFile = func(p string) (io.ReadCloser, error) { return mu.fs.Open(p) }
	ok, err := ctx.MatchFile(pathpkg.Dir(path), pathpkg.Base(path))
	if err != nil {
		return true
	}

	return ok
}

// excluded matches the path from the module root, so an --exclude-files rule
// means the same whichever packages the run is given.
func (mu *Engine) excluded(path string) bool {
	return mu.codeData.Exclusion.IsFileExcluded(pathpkg.Join(filepath.ToSlash(mu.module.CallingDir), path))
}

func (mu *Engine) runOnFile(fileName string) {
	idPath := filepath.ToSlash(filepath.Join(mu.module.CallingDir, fileName))
	if len(mu.mutantIDs) > 0 && !slices.ContainsFunc(mu.mutantIDs, func(id string) bool {
		return strings.HasPrefix(id, idPath+":")
	}) {
		return
	}
	src, err := fs.ReadFile(mu.fs, fileName)
	if err != nil {
		log.Errorf("could not read %s, skipping: %v\n", fileName, err)

		return
	}
	set := token.NewFileSet()
	// Given the source, ParseFile always returns an AST, a partial one for a
	// file with syntax errors.
	file, _ := parser.ParseFile(set, fileName, src, parser.ParseComments)

	evaluated := append(evaluatedCases(set, file, mu.codeData.Cov), funcLitGaps(set, file, mu.codeData.Cov)...)
	// Package-level declarations run when the package is initialised, before any of its tests.
	if mu.packageTested(fileName) {
		evaluated = append(evaluated, outsideFuncs(file)...)
	}
	reasons := coverageReasons(set, file, mu.codeData.Cov)
	directives := buildDirectiveIndex(set, file)
	ids := newMutantIDs(idPath)
	calls := mu.excludedCalls.callsIn(file)

	skip := map[ast.Node]bool{}
	for _, scope := range declScopes(file) {
		ids.decl = scope.name
		statements := StatementMutations(set.File(file.Pos()), scope.node)
		ast.Inspect(scope.node, func(node ast.Node) bool {
			if skip[node] {
				return false
			}
			for _, e := range typeSetExprs(node) {
				skip[e] = true
			}
			for _, b := range tailBranches(node) {
				skip[b] = true
			}
			for _, sm := range statements[node] {
				mu.findStatementMutation(fileName, src, set, file, sm, evaluated, reasons, directives, calls, ids)
			}
			n, ok := NewTokenNode(node)
			if !ok {
				return true
			}
			mu.findMutations(fileName, src, set, file, n, evaluated, reasons, directives, calls, ids)

			return true
		})
	}
}

// packageTested reports whether the tests of fileName's package ran: the package has a test file
// that builds, or the coverage profile shows some of its code ran.
func (mu *Engine) packageTested(fileName string) bool {
	dir := pathpkg.Dir(fileName)
	entries, _ := fs.ReadDir(mu.fs, dir)
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), "_test.go") && mu.builds(pathpkg.Join(dir, e.Name())) {
			return true
		}
	}
	for f := range mu.codeData.Cov {
		if pathpkg.Dir(f) == dir {
			return true
		}
	}

	return false
}

// typeSetExprs returns the expressions under node that denote type sets: the embedded elements of
// an interface and the constraints of type parameters. In them `|` is a type union, never a value
// operator, so mutating it can only produce a mutant that does not compile.
func typeSetExprs(node ast.Node) []ast.Expr {
	switch n := node.(type) {
	case *ast.InterfaceType:
		return embeddedTypes(n.Methods)
	case *ast.FuncType:
		return fieldTypes(n.TypeParams)
	case *ast.TypeSpec:
		return fieldTypes(n.TypeParams)
	default:
		return nil
	}
}

// embeddedTypes skips named fields, which in an interface are methods whose signatures may hold
// real constant expressions.
func embeddedTypes(fields *ast.FieldList) []ast.Expr {
	var types []ast.Expr
	for _, f := range fields.List {
		if len(f.Names) == 0 {
			types = append(types, f.Type)
		}
	}

	return types
}

func fieldTypes(fields *ast.FieldList) []ast.Expr {
	if fields == nil {
		return nil
	}
	types := make([]ast.Expr, 0, len(fields.List))
	for _, f := range fields.List {
		types = append(types, f.Type)
	}

	return types
}

func (mu *Engine) findMutations(fileName string, src []byte, set *token.FileSet, file *ast.File, node *NodeToken, evaluated []span, reasons []reasonSpan, directives *directiveIndex, calls []callArgs, ids *mutantIDs) {
	mutantTypes, ok := MutantTypesFor(node)
	if !ok {
		return
	}

	pkg := mu.pkgName(fileName)
	pos := set.Position(node.TokPos)
	// Read before the first mutant is sent: a worker may then mutate the token.
	tok := node.Tok()
	for _, mt := range mutantTypes {
		if !configuration.Get[bool](configuration.MutantTypeEnabledKey(mt)) || !node.fits(mt) {
			continue
		}
		tm := NewTokenMutant(pkg, set, file, node)
		tm.SetSource(src)
		tm.SetType(mt)
		mu.emit(tm, evaluated, reasons, directives, calls, ids, func(status mutator.Status) bool {
			return mu.viable(status, pos, tok, mt)
		})
	}
}

// findStatementMutation sends the mutant sm makes, when its type is enabled and
// the edits compile.
func (mu *Engine) findStatementMutation(fileName string, src []byte, set *token.FileSet, file *ast.File, sm StatementMutation, evaluated []span, reasons []reasonSpan, directives *directiveIndex, calls []callArgs, ids *mutantIDs) {
	if !configuration.Get[bool](configuration.MutantTypeEnabledKey(sm.Type)) {
		return
	}
	tm := newStatementMutant(mu.pkgName(fileName), set, file, sm)
	tm.SetSource(src)
	mu.emit(tm, evaluated, reasons, directives, calls, ids, func(status mutator.Status) bool {
		return !mu.judges(status) || mu.viability.ViableEdits(tm.sourceFile(), sm.Edits)
	})
}

// emit gives tm its ID and status and sends it, unless the run selected other
// IDs, another shard holds it or viable rejects it.
func (mu *Engine) emit(tm *TokenMutator, evaluated []span, reasons []reasonSpan, directives *directiveIndex, calls []callArgs, ids *mutantIDs, viable func(mutator.Status) bool) {
	tm.SetID(ids.next(tm.Type()))
	tm.SetFunction(ids.decl)
	if len(mu.mutantIDs) > 0 && !slices.Contains(mu.mutantIDs, tm.ID()) {
		return
	}
	pos := tm.Position()
	_, _ = fmt.Fprintf(mu.listed, "%s %s\n", tm.ID(), pos)
	if !mu.shard.Holds(tm.ID()) {
		return
	}
	if note, ok := directives.suppression(pos, tm.Type()); ok {
		tm.SetStatus(mutator.Skipped)
		tm.SetOutcome(mutator.Outcome{Reason: mutator.ReasonSuppressed, Detail: note})
	} else {
		// A selected mutant with no coverage to consult is tested.
		unknown := mu.mutantIDs != nil && mu.codeData.Cov == nil
		tm.SetStatus(mu.mutationStatus(pos, unknown || inSpans(evaluated, tm.Pos())))
		if tm.Status() == mutator.Skipped {
			tm.SetOutcome(mutator.Outcome{Reason: mutator.ReasonNotInDiff})
		}
	}
	if !viable(tm.Status()) {
		return
	}
	// Asked after viability, so that text joined in a log call lists no SKIPPED mutants.
	if tm.Status() != mutator.Skipped {
		if name, ok := mu.excludedCalls.excluded(tm.fs, calls, tm.Pos()); ok {
			tm.SetStatus(mutator.Skipped)
			tm.SetOutcome(mutator.Outcome{Reason: mutator.ReasonExcludedCall, Detail: name})
		}
	}
	if tm.Status() == mutator.NotCovered {
		tm.SetCoverageReason(coverageReason(reasons, tm.Pos()))
	}

	mu.mutantStream <- tm
}

// viable reports whether applying mt to tok at pos yields legal Go. A skipped
// mutant (outside the diff, say) is not asked about, as the check type-checks
// a whole package; nor is one the run selected by ID: the compiler judges it.
// Nor is a mutation that always compiles where its token did.
func (mu *Engine) viable(status mutator.Status, pos token.Position, tok token.Token, mt mutator.Type) bool {
	return !mu.judges(status) || !mayNotCompile(mt, tok) || mu.viability.Viable(pos, tokenMutations[mt][tok])
}

// judges reports whether the type check, and not the compiler, says whether a
// mutant with this status compiles.
func (mu *Engine) judges(status mutator.Status) bool {
	return mu.viability != nil && status != mutator.Skipped && len(mu.mutantIDs) == 0
}

// mayNotCompile reports whether mt can turn tok into code the compiler rejects:
// arithmetic on strings or on a constant later divided by, an assignment
// operator on strings, a break or continue moved out of its place, and a shift
// that overflows a constant or a shift assignment whose count has another type.
// Every other mutation swaps an operator for one defined on the same operands.
func mayNotCompile(mt mutator.Type, tok token.Token) bool {
	switch mt {
	case mutator.ArithmeticBase, mutator.InvertAssignments, mutator.InvertLoopControl:
		return true
	case mutator.InvertBitwise:
		return tok == token.SHL || tok == token.SHR
	case mutator.RemoveSelfAssignments:
		return tok == token.SHL_ASSIGN || tok == token.SHR_ASSIGN
	case mutator.ConditionalsBoundary, mutator.ConditionalsNegation, mutator.IncrementDecrement,
		mutator.InvertBitwiseAssignments, mutator.InvertLogical, mutator.InvertNegatives,
		mutator.ReturnBool:
		return false
	}

	return false
}

// pkgName is the import path of the package fileName (relative to the calling directory)
// belongs to: the module name plus the file's directory relative to the module root. The
// package clause is not consulted, because an import path never depends on the package name:
// walking up the directories for one ending in the package name sent every `package main`
// (and every package named unlike its directory) to the module root, whose tests then ran in
// place of the mutated package's and reported each mutant as killed.
func (mu *Engine) pkgName(fileName string) string {
	dir := filepath.Dir(filepath.Join(mu.module.CallingDir, fileName))
	if dir == "." {
		return mu.module.Name
	}

	return normalisePkgPath(mu.module.Name + "/" + dir)
}

func normalisePkgPath(pkg string) string {
	sep := fmt.Sprintf("%c", os.PathSeparator)

	return strings.ReplaceAll(pkg, sep, "/")
}

func (mu *Engine) mutationStatus(pos token.Position, evaluated bool) mutator.Status {
	var status mutator.Status

	if evaluated || mu.codeData.Cov.IsCovered(pos) {
		status = mutator.Runnable
	}

	if !mu.codeData.Diff.IsChanged(pos) {
		status = mutator.Skipped
	}

	return status
}

// firstRunShortener is an ExecutorDealer that can shorten each mutant's first
// run when a TIMED OUT mutant is run again.
type firstRunShortener interface {
	ShortenFirstRuns()
}

// The run looks for the method with a type assertion, so a changed receiver
// would turn the shortening off without a compile error.
var _ firstRunShortener = (*MutantExecutorDealer)(nil)

// poolName names the workers that test mutants.
const poolName = "mutator"

func (mu *Engine) executeTests(ctx context.Context) report.Results {
	queue := mu.walkAhead()
	newExecutor := mu.jDealer.NewExecutor
	s, ok := mu.jDealer.(schemaDealer)
	if ok && s.schemataOn() {
		// The schema build needs every mutant before any of them runs.
		all, done := queue.drain(ctx)
		if !done {
			return results(nil)
		}
		newExecutor = s.schemaExecutors(ctx, all)
		queue = closedQueue(all)
	}
	pool := workerpool.Initialize(poolName)
	pool.Start()

	// A mutant that ran with no other beside it, with one worker or under
	// --mutant, would only repeat its run.
	retry := configuration.Get[bool](configuration.UnleashRetryTimedOutKey) &&
		pool.ActiveWorkers() > 1 && len(mu.mutantIDs) == 0
	if s, ok := mu.jDealer.(firstRunShortener); ok && retry {
		s.ShortenFirstRuns()
	}

	var mutants []mutator.Mutator
	outCh := make(chan mutator.Mutator)
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			mut, more := queue.pop()
			if !more {
				return
			}
			ok := checkDone(ctx)
			if !ok {
				pool.Stop()

				return
			}
			wg.Add(1)
			pool.AppendExecutor(newExecutor(mut, outCh, wg))
		}
	}()

	go func() {
		wg.Wait()
		close(outCh)
	}()

	var timedOut []mutator.Mutator
	for m := range outCh {
		if retry && (m.Status() == mutator.TimedOut || m.Status() == mutator.RunTimedOut) {
			timedOut = append(timedOut, m)

			continue
		}
		mu.report(ctx, m)
		mutants = append(mutants, m)
	}
	mu.retryAlone(ctx, timedOut, newExecutor)
	if ok {
		if line := s.schemaSummary(); line != "" {
			log.Infoln(line)
		}
	}

	res := results(append(mutants, timedOut...))
	res.Workers = pool.ActiveWorkers()

	return res
}

// retryAlone runs each TIMED OUT or RUN TIMED OUT mutant once more, one at a
// time, now that no other mutant is running, and keeps that run's verdict. An
// interrupted run keeps the first.
func (mu *Engine) retryAlone(ctx context.Context, timedOut []mutator.Mutator, newExecutor newExecutorFunc) {
	if len(timedOut) == 0 {
		return
	}
	log.Infof("Running %d timed-out mutant(s) again, one at a time\n", len(timedOut))
	// Worker 0 of the pool, so the retry reuses its working directory.
	worker := workerpool.NewWorker(0, poolName)
	for _, m := range timedOut {
		if checkDone(ctx) {
			first, firstOutcome := m.Status(), m.Outcome()
			out := make(chan mutator.Mutator, 1)
			wg := &sync.WaitGroup{}
			wg.Add(1)
			newExecutor(m, out, wg).Start(worker)
			if m.Status() == mutator.Skipped {
				m.SetStatus(first)
				m.SetOutcome(firstOutcome)
			} else {
				m.SetRetried(true)
			}
		}
		mu.report(ctx, m)
	}
}

// report tells whoever follows the run that m has its final status. Once ctx is
// done that may not be so: a mutant cut short comes back as SKIPPED.
func (mu *Engine) report(ctx context.Context, m mutator.Mutator) {
	mu.progress.Judged(m)
	mu.logger.Mutant(m)
	if mu.judged != nil && ctx.Err() == nil {
		mu.judged(m)
	}
}

// walkAhead drains the walk into a queue as fast as it finds mutants, so the
// progress total is known early instead of growing as workers free up.
func (mu *Engine) walkAhead() *mutantQueue {
	q := &mutantQueue{ready: make(chan struct{}, 1)}
	go func() {
		defer q.close()
		for m := range mu.mutantStream {
			if m.Status() == mutator.Runnable {
				mu.progress.Found(m)
			}
			q.push(m)
		}
	}()

	return q
}

// mutantQueue is an unbounded FIFO with one reader: pushing never blocks.
// ready holds one wake-up for the reader, so it never misses one, and no
// condition is left whose inversion could make the reader wait forever.
type mutantQueue struct {
	ready   chan struct{}
	mutants []mutator.Mutator
	mu      sync.Mutex
	closed  bool
}

func (q *mutantQueue) push(m mutator.Mutator) {
	q.mu.Lock()
	q.mutants = append(q.mutants, m)
	q.mu.Unlock()
	q.wake()
}

func (q *mutantQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.wake()
}

func (q *mutantQueue) wake() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// closedQueue is a closed queue holding mutants, in order.
func closedQueue(mutants []mutator.Mutator) *mutantQueue {
	return &mutantQueue{ready: make(chan struct{}, 1), mutants: mutants, closed: true}
}

// drain waits for every mutant of the queue, and reports false, without
// waiting for the rest, if ctx ends first: the walk does not watch ctx.
func (q *mutantQueue) drain(ctx context.Context) ([]mutator.Mutator, bool) {
	done := make(chan []mutator.Mutator, 1)
	go func() {
		var all []mutator.Mutator
		for m, more := q.pop(); more; m, more = q.pop() {
			all = append(all, m)
		}
		done <- all
	}()
	select {
	case all := <-done:
		return all, true
	case <-ctx.Done():
		return nil, false
	}
}

// pop waits for the next mutant; false means the queue is closed and empty.
func (q *mutantQueue) pop() (mutator.Mutator, bool) {
	for {
		q.mu.Lock()
		if len(q.mutants) > 0 {
			m := q.mutants[0]
			q.mutants = q.mutants[1:]
			q.mu.Unlock()

			return m, true
		}
		if q.closed {
			q.mu.Unlock()

			return nil, false
		}
		q.mu.Unlock()
		<-q.ready
	}
}

func checkDone(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	default:
		return true
	}
}

func results(m []mutator.Mutator) report.Results {
	return report.Results{Mutants: m}
}
