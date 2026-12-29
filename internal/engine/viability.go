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
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// Viability answers whether rewriting one token leaves its package legal Go.
// The token table only says which rewrites are meaningful for a token on its
// own; whether the result compiles depends on operand types, constants and
// the enclosing statements.
type Viability interface {
	// Viable reports whether replacing the token at pos with mutated leaves the
	// token's package type-correct. It reports true whenever it cannot tell, so
	// the compiler adjudicates the mutant as before.
	Viable(pos token.Position, mutated token.Token) bool
	// ViableEdits reports whether edits to the source of file leave its package
	// type-correct, as Viable does for a token. known is false when it cannot
	// tell, and viable is then true.
	ViableEdits(file string, edits []mutator.Edit) (viable, known bool)
}

// TypeViability answers Viable by type-checking the token's whole package with
// the token rewritten: the error a mutation causes may surface elsewhere, as
// when `7 * 24` becomes the constant 0 that a later division divides by.
type TypeViability struct {
	// root is the directory the engine's file positions are relative to.
	root string
	// tags are the build tags the package's tests run with.
	tags string

	// mu guards the fields below and the in-place token rewrites of a check.
	mu sync.Mutex
	// pkgs holds, by directory, the package last asked about and those of the
	// directories above it, a nil one where a package can't be checked. Each
	// loaded package pins its dependencies' syntax and types, so keeping every
	// one would grow with the module; the engine walks the tree depth first,
	// so it comes back only to an ancestor.
	pkgs map[string]*viabilityPackage
	// reported holds what was already logged as unchecked, to log each once.
	reported map[string]bool
}

// NewTypeViability returns a Viability for the files under dir, loaded with
// the given build tags. Nothing is loaded before the first Viable call.
func NewTypeViability(dir, tags string) *TypeViability {
	// go/packages reports absolute paths, and a module root may be relative.
	// Without one, no position matches and every mutant is left to the compiler.
	root, _ := filepath.Abs(dir)

	return &TypeViability{
		root:     root,
		tags:     tags,
		pkgs:     make(map[string]*viabilityPackage),
		reported: make(map[string]bool),
	}
}

// viabilityPackage is one loaded package that type-checks clean, with an index
// from source position to each mutable token in its syntax. A nil one means the
// directory cannot be checked, and always yields viable.
type viabilityPackage struct {
	path     string
	fset     *token.FileSet
	files    []*ast.File
	importer types.Importer
	sizes    types.Sizes
	tokens   map[tokenSite]*token.Token
	// callees is built the first time a call is asked about.
	callees map[tokenSite]callee
}

// tokenSite is where a token is written: the engine and the checker parse the
// same bytes into separate ASTs, and positions are what they share.
type tokenSite struct {
	file   string
	line   int
	column int
}

// Viable implements Viability.
func (v *TypeViability) Viable(pos token.Position, mutated token.Token) bool {
	file := pos.Filename
	if !filepath.IsAbs(file) {
		file = filepath.Join(v.root, file)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	pkg := v.packageFor(file)
	if pkg == nil {
		return true
	}
	tok, ok := pkg.tokens[tokenSite{file: file, line: pos.Line, column: pos.Column}]
	if !ok {
		// Not a file the package is built from, or not a token where the
		// engine saw one: either way this is no oracle for it.
		v.unchecked(file, "the loaded package has no mutable token there")

		return true
	}

	original := *tok
	*tok = mutated
	defer func() { *tok = original }()

	return pkg.typeChecks()
}

// ViableEdits implements Viability. The edited file is parsed again and
// type-checked in place of the original: an edit can leave a variable or an
// import unused, which no token swap can.
func (v *TypeViability) ViableEdits(file string, edits []mutator.Edit) (bool, bool) {
	if !filepath.IsAbs(file) {
		file = filepath.Join(v.root, file)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	pkg := v.packageFor(file)
	if pkg == nil {
		return true, false
	}
	i := slices.IndexFunc(pkg.files, func(f *ast.File) bool {
		return pkg.fset.PositionFor(f.Pos(), false).Filename == file
	})
	//nolint:gosec // a file of the package the engine is walking
	src, err := os.ReadFile(file)
	if i < 0 || err != nil || edits[len(edits)-1].To > len(src) {
		v.unchecked(file, "the loaded package does not hold the file as the engine read it")

		return true, false
	}
	f, err := parser.ParseFile(pkg.fset, file, mutator.ApplyEdits(src, edits), parser.SkipObjectResolution)
	if err != nil {
		return false, true
	}
	files := slices.Clone(pkg.files)
	files[i] = f

	return pkg.typeChecksFiles(files), true
}

// packageFor returns the package owning file, loading it unless it is held,
// or nil when that package cannot be checked.
func (v *TypeViability) packageFor(file string) *viabilityPackage {
	dir := filepath.Dir(file)
	if pkg, ok := v.pkgs[dir]; ok {
		return pkg
	}
	// Let go of every package off this directory's line before loading.
	for held := range v.pkgs {
		if !isUnder(dir, held) {
			delete(v.pkgs, held)
		}
	}
	v.pkgs[dir] = v.load(dir, file)

	return v.pkgs[dir]
}

// isUnder reports whether dir is ancestor or below it.
func isUnder(dir, ancestor string) bool {
	rel, err := filepath.Rel(ancestor, dir)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (v *TypeViability) load(dir, file string) *viabilityPackage {
	// A file not on disk (a test's in-memory fs.FS) has no package to load.
	if _, err := os.Stat(file); err != nil {
		return nil
	}

	fset := token.NewFileSet()
	cfg := &packages.Config{
		Mode:       packages.NeedImports | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesSizes,
		Dir:        dir,
		Fset:       fset,
		BuildFlags: schemata.NoListCoverage(),
	}
	if v.tags != "" {
		cfg.BuildFlags = append(cfg.BuildFlags, "-tags", v.tags)
	}

	// A rejection is only trusted over a package that type-checks unmutated:
	// a bad load (wrong tags, missing dependency) disables the check instead.
	loaded, err := packages.Load(cfg, ".")
	if err != nil {
		loaded = nil
	}
	ok := len(loaded) == 1 && len(loaded[0].Errors) == 0
	var pkg *viabilityPackage
	if ok {
		pkg = newViabilityPackage(fset, loaded[0])
		ok = pkg.typeChecks()
	}
	if !ok {
		v.unchecked(dir, "the package does not load and type-check as it stands")

		return nil
	}

	return pkg
}

func newViabilityPackage(fset *token.FileSet, loaded *packages.Package) *viabilityPackage {
	pkg := &viabilityPackage{
		path:     loaded.Types.Path(),
		fset:     fset,
		files:    loaded.Syntax,
		importer: dependencyImporter(loaded),
		// The target's sizes, which GOARCH may set apart from gremlins' own.
		sizes:  loaded.TypesSizes,
		tokens: make(map[tokenSite]*token.Token),
	}
	for _, f := range pkg.files {
		indexTokens(fset, f, pkg.tokens)
	}

	return pkg
}

// unchecked logs that the mutants under path are left to the compiler.
func (v *TypeViability) unchecked(path, reason string) {
	if v.reported[path] {
		return
	}
	v.reported[path] = true
	log.Infof("not type-checking mutants in %s (%s); the compiler adjudicates them instead\n", path, reason)
}

// typeChecks reports whether the package's files, as they stand, type-check.
func (p *viabilityPackage) typeChecks() bool {
	return p.typeChecksFiles(p.files)
}

// typeChecksFiles reports whether files, standing for the package's, type-check.
func (p *viabilityPackage) typeChecksFiles(files []*ast.File) bool {
	clean := true
	conf := types.Config{
		Importer: p.importer,
		Sizes:    p.sizes,
		// With a handler, go/types reports errors instead of panicking.
		Error: func(error) { clean = false },
		// No GoVersion: imposing a wrong one could reject legal source.
	}
	_, _ = conf.Check(p.path, p.fset, files, nil)

	return clean
}

// indexTokens records each token the engine can mutate in file, read through
// NewTokenNode so the two agree on what is mutable.
func indexTokens(fset *token.FileSet, file *ast.File, out map[tokenSite]*token.Token) {
	ast.Inspect(file, func(n ast.Node) bool {
		node, ok := NewTokenNode(n)
		if !ok {
			return true
		}
		pos := fset.Position(node.TokPos)
		out[tokenSite{file: pos.Filename, line: pos.Line, column: pos.Column}] = node.tok

		return true
	})
}

// dependencyImporter resolves the package's imports to the types go list
// loaded from export data, so a check costs only the package's own files.
func dependencyImporter(root *packages.Package) types.Importer {
	resolved := make(mapImporter)
	for _, dep := range root.Types.Imports() {
		resolved[dep.Path()] = dep
	}

	return resolved
}

type mapImporter map[string]*types.Package

// Import implements types.Importer. A missing import fails the baseline check,
// which disables the checker for the package.
func (m mapImporter) Import(path string) (*types.Package, error) {
	if pkg := m[path]; pkg != nil {
		return pkg, nil
	}

	return nil, os.ErrNotExist
}
