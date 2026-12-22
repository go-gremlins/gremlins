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
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// writeModule creates a throwaway module holding files and returns its dir.
func writeModule(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	files = maps.Clone(files) // parallel tests may share it
	if _, ok := files["go.mod"]; !ok {
		files["go.mod"] = []byte("module fixture\n\ngo 1.22\n")
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// loadPkg loads the package pattern of the fixture module dir the way the
// engine will hand it to RewritePackage.
func loadPkg(t *testing.T, dir, pattern string) *packages.Package {
	t.Helper()

	return loadPkgMode(t, dir, pattern, 0)
}

// loadPkgMode is loadPkg with extra load mode bits, such as NeedModule.
func loadPkgMode(t *testing.T, dir, pattern string, extra packages.LoadMode) *packages.Package {
	t.Helper()
	abs, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedTypes |
			packages.NeedTypesInfo | packages.NeedSyntax | extra,
		Dir: abs,
	}
	pkgs, err := packages.Load(cfg, pattern)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkgs) != 1 || len(pkgs[0].Errors) > 0 {
		t.Fatalf("load %s in %s: %d packages, errors %v", pattern, dir, len(pkgs), pkgs[0].Errors)
	}

	return pkgs[0]
}

// pkgSites discovers the sites of every file of pkg and numbers their mutants
// from 1 across the package.
func pkgSites(pkg *packages.Package) []schemata.Site {
	var all []schemata.Site
	next := 0
	for _, f := range pkg.Syntax {
		found := 0
		for _, s := range discover(pkg.Fset.File(f.Pos()), f) {
			found += len(s.Muts)
			for i := range s.Muts {
				s.Muts[i].ID += next
			}
			all = append(all, s)
		}
		next += found
	}

	return all
}

// breakTok returns a rewriter factory that wraps NewRewriter but rewrites
// every site whose token is tok into a call to an undefined helper, which
// does not type-check.
func breakTok(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if e, ok := s.Node.(*ast.BinaryExpr); ok && s.Tok == tok {
				return prefix + "Nope(" + inner(e.X) + ", " + inner(e.Y) + ")", nil
			}

			return rw(s, inner)
		}
	}
}

// unparsableTok returns a rewriter factory that wraps NewRewriter but rewrites
// every site whose token is tok into text that does not parse: its error is
// a parse error, not a type error.
func unparsableTok(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if e, ok := s.Node.(*ast.BinaryExpr); ok && s.Tok == tok {
				return "(" + inner(e.X) + " ++ " + inner(e.Y) + ")", nil
			}

			return rw(s, inner)
		}
	}
}

// refuseTok returns a rewriter factory that wraps NewRewriter but refuses
// every site whose token is tok.
func refuseTok(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if s.Tok == tok {
				return "", schemata.ErrUnsupported
			}

			return rw(s, inner)
		}
	}
}

// blameChild returns a rewriter factory that wraps NewRewriter but rewrites
// every site whose token is tok into a call whose second argument must be a
// string. The operand there is an int, and the error is reported at the
// operand's text: where the site's own text has a nested site, inside that
// nested site's, though the nested site is not at fault.
func blameChild(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if e, ok := s.Node.(*ast.BinaryExpr); ok && s.Tok == tok {
				return "func(a int, b string) int { return a + len(b) }(" + inner(e.X) + ", " + inner(e.Y) + ")", nil
			}

			return rw(s, inner)
		}
	}
}

// siteKey identifies a site by its node, for accounting.
func siteKey(fset *token.FileSet, s schemata.Site) string {
	return fset.Position(s.Node.Pos()).String() + " " + s.Tok.String()
}

// checkOverlay requires the package in dir, with files laid over it, to
// type-check (its tests included), and every rewritten file to keep the line
// count of the original.
func checkOverlay(t *testing.T, dir string, files map[string][]byte) {
	t.Helper()
	cfg := &packages.Config{
		Mode:    packages.NeedName | packages.NeedTypes | packages.NeedSyntax,
		Dir:     dir,
		Tests:   true,
		Overlay: files,
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		t.Fatal(err)
	}
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			t.Errorf("overlay does not type-check: %v", e)
		}
	})
	for path, content := range files {
		orig, err := os.ReadFile(path) //nolint:gosec // G304: a path RewritePackage returned, in a fixture
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(orig, content) {
			t.Errorf("%s returned unchanged", path)
		}
		if got, want := bytes.Count(content, []byte("\n")), bytes.Count(orig, []byte("\n")); got != want {
			t.Errorf("%s: %d lines, original %d", path, got, want)
		}
	}
}

// mutantID returns the id of the mutant of type mt at the site with token tok.
func mutantID(t *testing.T, sites []schemata.Site, tok token.Token, mt mutator.Type) int {
	t.Helper()
	for _, s := range sites {
		if s.Tok != tok {
			continue
		}
		for _, m := range s.Muts {
			if m.Type == mt {
				return m.ID
			}
		}
	}
	t.Fatalf("no %s mutant at %s", mt, tok)

	return 0
}

// runTestBinary runs the test binary bin in dir with GREMLINS_MUTANT=id.
func runTestBinary(t *testing.T, bin, dir string, id int) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.timeout=50s")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GREMLINS_MUTANT="+strconv.Itoa(id), "GREMLINS_REACHED=")

	return cmd.CombinedOutput()
}

// symlinkedDir is a fresh directory reached through a symlink, as macOS's
// TMPDIR is (/var is a link to /private/var). A work directory like that once
// built every binary from the unmutated source: the go command resolved its
// working directory and the overlay's unresolved keys matched nothing. Where
// a symlink cannot be made (Windows without the privilege) it is the
// directory itself.
func symlinkedDir(t *testing.T) string {
	t.Helper()
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Logf("no symlink, so the work directory is not reached through one: %v", err)

		return target
	}

	return link
}

// snapshot reads every file under dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: a file under the fixture module
		files[path] = string(b)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

const prepareMod = "example.com/prepare"

// prepareModule is the prepare fixture as the engine sees it, run from the
// module root.
func prepareModule(t *testing.T) gomodule.GoModule {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("testdata", "prepare"))
	if err != nil {
		t.Fatal(err)
	}

	return gomodule.GoModule{Name: prepareMod, Root: root, CallingDir: "."}
}

// streamMutants discovers the mutants of every non-test file of mod the way
// the engine's walk does -- file paths relative to the calling directory,
// every type the token table maps -- in walk order, all RUNNABLE.
func streamMutants(t *testing.T, mod gomodule.GoModule) []mutator.Mutator {
	t.Helper()
	var out []mutator.Mutator
	dir := filepath.Join(mod.Root, mod.CallingDir)
	err := fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".go" || strings.HasSuffix(p, "_test.go") {
			return err
		}
		src, err := os.ReadFile(filepath.Join(dir, p)) //nolint:gosec // G304: a fixture file
		if err != nil {
			return err
		}
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, p, src, parser.ParseComments)
		if err != nil {
			return err
		}
		pkg := mod.Name + "/" + path.Dir(p)
		ast.Inspect(file, func(n ast.Node) bool {
			node, ok := engine.NewTokenNode(n)
			if !ok {
				return true
			}
			types, ok := engine.MutantTypesFor(node)
			if !ok {
				return true
			}
			for _, mt := range types {
				m := engine.NewTokenMutant(pkg, set, file, node)
				m.SetType(mt)
				m.SetStatus(mutator.Runnable)
				out = append(out, m)
			}

			return true
		})

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return out
}

// realNullRun runs bin in pkgDir the way a worker would, without
// GREMLINS_MUTANT, and fails with its output.
func realNullRun(bin, pkgDir string) error {
	cmd := exec.Command(bin, "-test.count=1")
	cmd.Dir = pkgDir
	cmd.Env = slicesWithout(os.Environ(), "GREMLINS_MUTANT=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}

	return nil
}

func slicesWithout(env []string, prefix string) []string {
	var out []string
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}

	return out
}

// nullRuns records the null runs Prepare makes and fails them on demand.
type nullRuns struct {
	mu    sync.Mutex
	calls map[string]int // by package directory
	dirs  map[string]string
	// builds is the build each binary's null run was handed.
	builds map[string]*schemata.Build
	fail   func(pkgDir string, call int) error
}

func (n *nullRuns) run(b *schemata.Build, bin, pkgDir string) error {
	n.mu.Lock()
	if n.calls == nil {
		n.calls = map[string]int{}
		n.dirs = map[string]string{}
		n.builds = map[string]*schemata.Build{}
	}
	n.calls[pkgDir]++
	call := n.calls[pkgDir]
	n.dirs[bin] = pkgDir
	n.builds[bin] = b
	n.mu.Unlock()
	if n.fail != nil {
		if err := n.fail(pkgDir, call); err != nil {
			return err
		}
	}

	return realNullRun(bin, pkgDir)
}

func ownPackage(pkg string) []string { return []string{pkg} }

// checkAccounting asserts every input mutant is in exactly one of placed and
// netted, that placed ids are the 1-based stream positions, and that every
// netted mutant has a reason.
func checkAccounting(t *testing.T, in []mutator.Mutator, plan schemata.Plan) {
	t.Helper()
	index := map[mutator.Mutator]int{}
	for i, m := range in {
		index[m] = i + 1
	}
	seen := map[mutator.Mutator]bool{}
	for _, p := range plan.Placed {
		if seen[p.Mutator] {
			t.Errorf("%s at %s accounted twice", p.Mutator.Type(), p.Mutator.Position())
		}
		seen[p.Mutator] = true
		if p.ID != index[p.Mutator] {
			t.Errorf("%s at %s: id %d, want its stream position %d", p.Mutator.Type(), p.Mutator.Position(), p.ID, index[p.Mutator])
		}
	}
	for _, n := range plan.Netted {
		if seen[n.Mutator] {
			t.Errorf("%s at %s accounted twice", n.Mutator.Type(), n.Mutator.Position())
		}
		seen[n.Mutator] = true
		if n.Reason == "" {
			t.Errorf("%s at %s netted without a reason", n.Mutator.Type(), n.Mutator.Position())
		}
	}
	if len(plan.Placed)+len(plan.Netted) != len(in) {
		t.Errorf("placed %d + netted %d != %d runnable", len(plan.Placed), len(plan.Netted), len(in))
	}
	for _, m := range in {
		if !seen[m] {
			t.Errorf("%s at %s is neither placed nor netted", m.Type(), m.Position())
		}
	}
}

// planByPkg is a plan's mutant types, and netted reasons, by package.
type planByPkg struct {
	placed, netted, reasons map[string][]string
}

func byPkg(plan schemata.Plan) planByPkg {
	g := planByPkg{placed: map[string][]string{}, netted: map[string][]string{}, reasons: map[string][]string{}}
	for _, p := range plan.Placed {
		g.placed[p.Mutator.Pkg()] = append(g.placed[p.Mutator.Pkg()], p.Mutator.Type().String())
	}
	for _, n := range plan.Netted {
		g.netted[n.Mutator.Pkg()] = append(g.netted[n.Mutator.Pkg()], n.Mutator.Type().String())
		g.reasons[n.Mutator.Pkg()] = append(g.reasons[n.Mutator.Pkg()], n.Reason)
	}

	return g
}

// nettedLine is the error line Prepare logs for netted mutant n with its
// reason's short form, naming the red package when there is one.
func nettedLine(n schemata.NetEntry, short string) string {
	if schemata.NullRunFailed(n.Reason) {
		return fmt.Sprintf("schemata: %s at %s goes through the per-mutant path: the tests of %s it selects fail against the schema build with no mutant: %s\n",
			n.Mutator.Type(), n.Mutator.Position(), n.Red, strings.TrimPrefix(short, "null-mutant run failed: "))
	}

	return fmt.Sprintf("schemata: %s at %s goes through the per-mutant path: %s\n", n.Mutator.Type(), n.Mutator.Position(), short)
}

// checkBuiltInModule requires plan built in the module itself, through the
// overlay, which writes nothing there: the module is as before shows it.
func checkBuiltInModule(t *testing.T, mod gomodule.GoModule, before gomodule.Snapshot, plan schemata.Plan) {
	t.Helper()
	if changed := before.Changed(gomodule.TakeSnapshot(mod.Root)); len(changed) != 0 {
		t.Errorf("Prepare changed the module: %v", changed)
	}
	if plan.Build.Dir != mod.Root {
		t.Errorf("built in %s, want the module root %s", plan.Build.Dir, mod.Root)
	}
}

// checkBesideRewrittenFails requires the binary of pkg, b's, to fail in a
// directory holding b's rewritten source, where the helper file sits beside
// it: the fixture's original-source check is then not vacuous.
func checkBesideRewrittenFails(t *testing.T, mod gomodule.GoModule, plan schemata.Plan, pkg string) {
	t.Helper()
	dst := t.TempDir()
	for _, dir := range []string{filepath.Join(mod.Root, "b"), filepath.Join(plan.Build.Src, "b")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			data, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // G304: a fixture or build file
			if err == nil {
				err = os.WriteFile(filepath.Join(dst, e.Name()), data, 0o600) //nolint:gosec // G703: a test temp dir
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := realNullRun(plan.Build.Binaries[pkg], dst); err == nil {
		t.Error("b's binary passes beside the rewritten source: the original-source check proves nothing")
	}
}

// checkPlacedLogged requires the info log out to name each placed mutant's id.
func checkPlacedLogged(t *testing.T, out string, plan schemata.Plan) {
	t.Helper()
	for _, p := range plan.Placed {
		line := fmt.Sprintf("schemata: id %d = %s %s\n", p.ID, p.Mutator.Position(), p.Mutator.Type())
		if !strings.Contains(out, line) {
			t.Errorf("info log lacks %q", line)
		}
	}
}

// movedMutant reports a different line, package or file than the mutant it
// wraps.
type movedMutant struct {
	mutator.Mutator
	line int
	pkg  string
	file string
}

func (m movedMutant) Position() token.Position {
	p := m.Mutator.Position()
	if m.line != 0 {
		p.Line = m.line
	}
	if m.file != "" {
		p.Filename = m.file
	}

	return p
}

func (m movedMutant) Pkg() string {
	if m.pkg != "" {
		return m.pkg
	}

	return m.Mutator.Pkg()
}
