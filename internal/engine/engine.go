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
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/exclusion"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/schemata"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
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
	viability    Viability
	// prepare is schemata.Prepare, replaceable in tests. It is called only
	// when schemata is set.
	prepare  PrepareFunc
	schemata bool
	// build decides which files the go command compiles here; the others are not mutated.
	build build.Context
}

// CodeData is used to check if the mutant should be executed.
type CodeData struct {
	Cov       coverage.Profile
	Diff      diff.Diff
	Exclusion exclusion.Rules
}

// Option for the Engine initialization.
type Option func(m Engine) Engine

// New instantiates an Engine.
//
// It gets a fs.FS on which to perform the analysis, a CodeData to
// check if the mutants are executable and a sets of Option.
func New(mod gomodule.GoModule, codeData CodeData, jDealer ExecutorDealer, opts ...Option) Engine {
	dir := filepath.Join(mod.Root, mod.CallingDir)
	mut := Engine{
		module:   mod,
		jDealer:  jDealer,
		codeData: codeData,
		fs:       os.DirFS(dir),
		logger:   report.NewLogger(),
		viability: NewTypeViability(
			dir,
			configuration.Get[string](configuration.UnleashTagsKey),
		),
		prepare:  schemata.Prepare,
		schemata: configuration.Get[bool](configuration.UnleashSchemataKey),
		build:    buildContext(configuration.Get[string](configuration.UnleashTagsKey)),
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

// WithViability overrides the Viability the Engine consults before emitting a
// mutant. A nil Viability emits every mutant the token table maps, which is
// what gremlins did before one existed; the gate in unary_mutation_test.go
// uses it to show what the default checker is holding back.
func WithViability(v Viability) Option {
	return func(m Engine) Engine {
		m.viability = v

		return m
	}
}

// PrepareFunc has the signature of schemata.Prepare.
type PrepareFunc func(ctx context.Context, mod gomodule.GoModule, workDir, tags string, runnable []mutator.Mutator,
	testPkgs func(pkg string) []string, allowance, buildTimeout time.Duration, nullRun schemata.NullRunFunc,
) (schemata.Plan, error)

// WithPrepare overrides the schemata.Prepare a --schemata run calls (mainly
// used for testing purposes).
func WithPrepare(p PrepareFunc) Option {
	return func(m Engine) Engine {
		m.prepare = p

		return m
	}
}

// Run executes the mutation testing.
//
// It walks the fs.FS provided and checks every .go file which is not a test.
// For each file it will scan for tokenMutations and gather all the mutants found.
func (mu *Engine) Run(ctx context.Context) report.Results {
	// If the dealer is the standard MutantExecutorDealer, hand it the run
	// context so that in-flight mutants can be marked correctly when the
	// runner cancels (e.g. SIGTERM at job timeout) instead of falling
	// through to the default Lived branch.
	if d, ok := mu.jDealer.(*MutantExecutorDealer); ok {
		d.SetRunCtx(ctx)
	}
	mu.mutantStream = make(chan mutator.Mutator)
	go func() {
		defer close(mu.mutantStream)
		_ = fs.WalkDir(mu.fs, ".", func(path string, _ fs.DirEntry, _ error) error {
			isGoCode := filepath.Ext(path) == ".go" && !strings.HasSuffix(path, "_test.go")

			if isGoCode && !mu.codeData.Exclusion.IsFileExcluded(path) && mu.builds(path) {
				mu.runOnFile(path)
			}

			return nil
		})
	}()

	start := time.Now()
	res := mu.executeTests(ctx)
	res.Elapsed = time.Since(start)
	res.Module = mu.module.Name

	return res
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

func (mu *Engine) runOnFile(fileName string) {
	src, _ := mu.fs.Open(fileName)
	set := token.NewFileSet()
	file, _ := parser.ParseFile(set, fileName, src, parser.ParseComments)
	_ = src.Close()

	evaluated := append(evaluatedCases(set, file, mu.codeData.Cov), funcLitGaps(set, file, mu.codeData.Cov)...)
	directives := buildDirectiveIndex(set, file)

	skip := map[ast.Node]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		if skip[node] {
			return false
		}
		for _, e := range typeSetExprs(node) {
			skip[e] = true
		}
		n, ok := NewTokenNode(node)
		if !ok {
			return true
		}
		mu.findMutations(fileName, set, file, n, evaluated, directives)

		return true
	})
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

func (mu *Engine) findMutations(fileName string, set *token.FileSet, file *ast.File, node *NodeToken, evaluated []span, directives *directiveIndex) {
	mutantTypes, ok := MutantTypesFor(node)
	if !ok {
		return
	}

	pkg := mu.pkgName(fileName)
	position := set.Position(node.TokPos)
	// The token is read once, before the first of its mutants is handed out:
	// the mutants share the node, and a worker applying one rewrites it.
	tok := node.Tok()
	for _, mt := range mutantTypes {
		if !configuration.Get[bool](configuration.MutantTypeEnabledKey(mt)) {
			continue
		}
		// Outside the diff a mutant is reported skipped whatever it would do,
		// so whether it compiles is not asked: the check type-checks its
		// whole package, which across a module is most of a small diff's
		// run. Inside the diff a mutant that cannot compile is still dropped
		// rather than counted, as before.
		inDiff := mu.codeData.Diff.IsChanged(position)
		if inDiff && !mu.viable(position, tok, mt) {
			continue
		}
		mutantType := mt
		tm := NewTokenMutant(pkg, set, file, node)
		tm.SetType(mutantType)
		pos := set.Position(node.TokPos)
		if directives.isSuppressed(pos, mutantType) {
			tm.SetStatus(mutator.Skipped)
		} else {
			tm.SetStatus(mu.mutationStatus(pos, inSpans(evaluated, node.TokPos)))
		}

		mu.mutantStream <- tm
	}
}

// viable reports whether applying mt to tok at position yields legal Go. The
// token table maps a token to the mutations that are MEANINGFUL for it; only
// the source around it decides whether they are legal. See Viability.
func (mu *Engine) viable(position token.Position, tok token.Token, mt mutator.Type) bool {
	if mu.viability == nil {
		return true
	}
	mutated, ok := tokenMutations[mt][tok]
	if !ok {
		return true
	}

	return mu.viability.Viable(position, mutated)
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

func (mu *Engine) executeTests(ctx context.Context) report.Results {
	if mu.schemata {
		return mu.executeSchemata(ctx)
	}

	return mu.execute(ctx, mu.mutantStream, mu.jDealer.NewExecutor)
}

// newExecutorFunc makes the executor of one mutant.
type newExecutorFunc func(mut mutator.Mutator, outCh chan<- mutator.Mutator, wg *sync.WaitGroup) workerpool.Executor

// execute runs every mutant of muts with the executor newExecutor makes for
// it, and collects the results.
func (mu *Engine) execute(ctx context.Context, muts <-chan mutator.Mutator, newExecutor newExecutorFunc) report.Results {
	pool := workerpool.Initialize("mutator")
	pool.Start()

	var mutants []mutator.Mutator
	outCh := make(chan mutator.Mutator)
	wg := &sync.WaitGroup{}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for mut := range muts {
			ok := checkDone(ctx)
			if !ok {
				pool.Stop()

				break
			}
			wg.Add(1)
			pool.AppendExecutor(newExecutor(mut, outCh, wg))
		}
	}()

	go func() {
		wg.Wait()
		close(outCh)
	}()

	for m := range outCh {
		mu.logger.Mutant(m)
		mutants = append(mutants, m)
	}

	return results(mutants)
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
