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
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"go/version"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/packages"
)

var (
	// ErrOldGoVersion drops every site of a module whose go.mod go line is
	// below 1.21: the helpers need cmp and the generic inference rules of
	// that version.
	ErrOldGoVersion = errors.New("module go version < 1.21")
	// ErrUnattributable drops every site of a package whose rewrite has a
	// type error that lies in no placed site.
	ErrUnattributable = errors.New("unattributable type error")
	// ErrTypeCheck drops a site whose rewrite has a type error in it.
	ErrTypeCheck = errors.New("schemata: rewrite does not type-check")
	// errNoPackageFiles drops every site of a package with no directory or
	// no syntax to render.
	errNoPackageFiles = errors.New("schemata: package has no directory or syntax")
	// errNotInPackageDir drops a site in a file outside the package's
	// directory, such as a cgo-generated file.
	errNotInPackageDir = errors.New("schemata: site is not in a file of the package directory")
	// errNoConvergence drops the sites still placed when the type-check
	// rounds run out (unreachable: every round drops a site).
	errNoConvergence = errors.New("schemata: type-check rounds exhausted")
)

// minGoVersion is the lowest module go version the helpers compile under.
const minGoVersion = "go1.21"

// rewriterFactory makes the Rewriter for one rendering round of a package.
type rewriterFactory func(info *types.Info, files []*ast.File, prefix string, h *HelperSet) Rewriter

// HelperFileName is the name of the helper file generated into a package
// whose identifier prefix is prefix. The compiler must get that file first, and
// the go command sorts them by name: a package variable whose value needs a
// helper would otherwise wait for the helper's own variables, and get its value
// after others that the source puts behind it. Only a file such as 0-a.go or
// 0,a.go would still sort before it.
func HelperFileName(prefix string) string {
	return "0-" + prefix + "_schema.go"
}

// RewritePackage renders every file of pkg holding one of sites, adds the
// helper file, and proves the result type-checks -- the package's tests
// included -- with tags, before anything is written: files maps absolute
// paths in pkg's directory to their new content, for the go command's
// -overlay.
//
// pkg must be loaded with at least NeedTypes, NeedTypesInfo and NeedSyntax,
// and sites must come from pkg.Fset. Each type error is attributed to the
// innermost placed site whose rendered text contains it; those sites are
// dropped and the package rendered again from its original source, until it
// type-checks. A type error inside no placed site drops every site of the
// package with ErrUnattributable. Every input mutant ends in exactly one of
// placed and dropped: those of one constant expression at one site (see
// GroupConstantSites), and one that does not compile at a site of its own. When
// no site is placed, files is empty. The type-checks load packages under ctx;
// once it ends, every site still placed is dropped.
func RewritePackage(ctx context.Context, pkg *packages.Package, sites []Site, tags string) (map[string][]byte, []Site, []SiteError) {
	return rewritePackage(ctx, pkg, sites, tags, NewRewriter)
}

// sourceFile is one file of the package that holds a site.
type sourceFile struct {
	path  string
	file  *token.File
	src   []byte
	sites []Site
}

func rewritePackage(ctx context.Context, pkg *packages.Package, sites []Site, tags string, newRW rewriterFactory) (map[string][]byte, []Site, []SiteError) {
	if len(sites) == 0 {
		return nil, nil, nil
	}
	if pkg.Dir == "" || len(pkg.Syntax) == 0 || pkg.Fset == nil || pkg.TypesInfo == nil {
		return nil, nil, dropAll(nil, sites, errNoPackageFiles)
	}
	if err := checkGoVersion(pkg); err != nil {
		return nil, nil, dropAll(nil, sites, err)
	}
	prefix := ChoosePrefix(slices.Concat(pkg.Syntax, otherFiles(pkg)))
	helperPath := filepath.Join(pkg.Dir, HelperFileName(prefix))
	if _, err := os.Stat(helperPath); err == nil {
		return nil, nil, dropAll(nil, sites, fmt.Errorf("schemata: %s already exists", helperPath))
	}

	sites, notViable := dropNotViable(ctx, pkg, sites)
	sites = GroupConstantSites(pkg.Fset, pkg.TypesInfo, pkg.Syntax, sites)
	files, dropped := groupSites(pkg, sites)
	dropped = append(notViable, dropped...)
	// Every round drops a site, and a site dropped for a type error is
	// restored at most once (see restoreChildren): twice the work.
	rounds := 2 * len(sites)
	rank := map[ast.Node]int{}
	for i, s := range sites {
		rank[s.Node] = i
	}
	var typeDrops []typeDrop
	retried := map[ast.Node]bool{}
	for range rounds {
		h := &HelperSet{}
		rw := newRW(pkg.TypesInfo, pkg.Syntax, prefix, h)
		overlay := map[string][]byte{}
		spans := map[string][]renderedSpan{}
		for _, f := range files {
			out, fileSpans, errs := render(pkg.Fset, f.file, f.src, f.sites, rw)
			for _, e := range errs {
				dropped = append(dropped, e)
				f.sites = removeSite(f.sites, e.Site)
			}
			if !bytes.Equal(out, f.src) {
				overlay[f.path] = out
				spans[f.path] = fileSpans
			}
		}
		if len(liveSites(files)) == 0 {
			return nil, nil, dropped
		}
		helper, err := h.File(pkg.Syntax[0].Name.Name, prefix)
		if err != nil {
			return nil, nil, dropAll(dropped, liveSites(files), fmt.Errorf("%w: %w", ErrUnattributable, err))
		}
		overlay[helperPath] = helper

		typeErrs, err := typeCheck(ctx, pkg.Dir, overlay, tags)
		if err != nil {
			return nil, nil, dropAll(dropped, liveSites(files), fmt.Errorf("%w: %w", ErrUnattributable, err))
		}
		if len(typeErrs) == 0 {
			return overlay, liveSites(files), dropped
		}
		bad, unattributable := attribute(typeErrs, spans)
		if unattributable != "" {
			return nil, nil, dropAll(dropped, liveSites(files), fmt.Errorf("%w: %s", ErrUnattributable, unattributable))
		}
		var roundDrops []typeDrop
		for _, f := range files {
			kept := f.sites[:0:0]
			for _, s := range f.sites {
				if msg, ok := bad[s.Node]; ok {
					se := SiteError{Site: s, Err: fmt.Errorf("%w: %s", ErrTypeCheck, msg)}
					dropped = append(dropped, se)
					roundDrops = append(roundDrops, typeDrop{f: f, err: se})

					continue
				}
				kept = append(kept, s)
			}
			f.sites = kept
		}
		typeDrops = append(typeDrops, roundDrops...)
		dropped, typeDrops = restoreChildren(roundDrops, dropped, typeDrops, retried, rank)
	}

	return nil, nil, dropAll(dropped, liveSites(files), errNoConvergence)
}

// typeDrop is a site dropped for a type error, and the file it lies in.
type typeDrop struct {
	f   *sourceFile
	err SiteError
}

// restoreChildren gives each site in typeDrops that lies inside a site of
// roundDrops -- dropped this round for a type error -- one more round, once:
// an error is attributed to the innermost site whose text holds it, which for
// an inference error of the parent's can be a child of the parent. The
// parent is dropped in turn, and the child, never at fault, would otherwise
// stay dropped. A site that fails again after its retry stays dropped. It
// returns dropped and typeDrops without the restored sites.
func restoreChildren(roundDrops []typeDrop, dropped []SiteError, typeDrops []typeDrop, retried map[ast.Node]bool, rank map[ast.Node]int) ([]SiteError, []typeDrop) {
	for _, parent := range roundDrops {
		pn := parent.err.Site.Node
		for i := 0; i < len(typeDrops); i++ {
			c := typeDrops[i]
			cs := c.err.Site
			if cs.Node == pn || retried[cs.Node] || cs.Node.Pos() < pn.Pos() || cs.Node.End() > pn.End() {
				continue
			}
			retried[cs.Node] = true
			typeDrops = slices.Delete(typeDrops, i, i+1)
			i--
			dropped = slices.DeleteFunc(dropped, func(e SiteError) bool { return errors.Is(e.Err, c.err.Err) })
			c.f.sites = append(c.f.sites, cs)
			slices.SortStableFunc(c.f.sites, func(a, b Site) int { return rank[a.Node] - rank[b.Node] })
		}
	}

	return dropped, typeDrops
}

// dropAll appends every site in sites to dropped with err.
func dropAll(dropped []SiteError, sites []Site, err error) []SiteError {
	for _, s := range sites {
		dropped = append(dropped, SiteError{Site: s, Err: err})
	}

	return dropped
}

// liveSites lists the sites still placed, in file then input order.
func liveSites(files []*sourceFile) []Site {
	var out []Site
	for _, f := range files {
		out = append(out, f.sites...)
	}

	return out
}

// removeSite returns sites without the first site with s's node and token:
// one entry per SiteError, so that a site listed twice is accounted twice.
func removeSite(sites []Site, s Site) []Site {
	i := slices.IndexFunc(sites, func(x Site) bool { return x.Node == s.Node && x.Tok == s.Tok })
	if i < 0 {
		return sites
	}

	return slices.Delete(slices.Clone(sites), i, i+1)
}

// groupSites sorts sites into the package files they lie in, reading each
// file's original source. A site in no file of the package directory, or in
// a file that cannot be read, is dropped.
func groupSites(pkg *packages.Package, sites []Site) ([]*sourceFile, []SiteError) {
	var files []*sourceFile
	byFile := map[*token.File]*sourceFile{}
	var dropped []SiteError
	for _, s := range sites {
		var tf *token.File
		if s.Node != nil && s.Node.Pos().IsValid() {
			tf = pkg.Fset.File(s.Node.Pos())
		}
		if tf == nil || filepath.Dir(tf.Name()) != filepath.Clean(pkg.Dir) {
			dropped = append(dropped, SiteError{Site: s, Err: errNotInPackageDir})

			continue
		}
		f, ok := byFile[tf]
		if !ok {
			src, err := os.ReadFile(tf.Name())
			if err != nil {
				dropped = append(dropped, SiteError{Site: s, Err: err})

				continue
			}
			f = &sourceFile{path: tf.Name(), file: tf, src: src}
			byFile[tf] = f
			files = append(files, f)
		}
		f.sites = append(f.sites, s)
	}

	return files, dropped
}

// otherFiles parses the Go files in pkg's directory that are not in its
// syntax -- its tests, and files excluded by build constraints -- so that the
// prefix avoids their identifiers too: an internal test file shares the
// package scope. Over-inclusion only lengthens the prefix.
func otherFiles(pkg *packages.Package) []*ast.File {
	have := map[string]bool{}
	for _, f := range pkg.Syntax {
		have[pkg.Fset.File(f.Pos()).Name()] = true
	}
	paths, _ := filepath.Glob(filepath.Join(pkg.Dir, "*.go"))
	var out []*ast.File
	fset := token.NewFileSet()
	for _, p := range paths {
		if have[p] {
			continue
		}
		// A file that does not parse still yields the identifiers it has.
		if f, _ := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution); f != nil {
			out = append(out, f)
		}
	}

	return out
}

// checkGoVersion refuses a module whose go version is below minGoVersion.
func checkGoVersion(pkg *packages.Package) error {
	v := ""
	if pkg.Module != nil && pkg.Module.GoVersion != "" {
		v = pkg.Module.GoVersion
	} else {
		var err error
		if v, err = goModVersion(pkg.Dir); err != nil {
			return fmt.Errorf("%w: %w", ErrOldGoVersion, err)
		}
	}
	if gv := "go" + v; !version.IsValid(gv) || version.Compare(gv, minGoVersion) < 0 {
		return fmt.Errorf("%w (go %s)", ErrOldGoVersion, v)
	}

	return nil
}

// goModVersion returns the go line of the go.mod governing dir; a go.mod
// without one means go 1.16.
func goModVersion(dir string) (string, error) {
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		data, err := os.ReadFile(filepath.Join(d, "go.mod"))
		if err == nil {
			sc := bufio.NewScanner(bytes.NewReader(data))
			for sc.Scan() {
				line, _, _ := strings.Cut(sc.Text(), "//")
				if f := strings.Fields(line); len(f) == 2 && f[0] == "go" {
					return f[1], nil
				}
			}

			return "1.16", nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no go.mod above %s", dir)
		}
	}
}

// typeError is one error from the type-check of the overlaid package.
type typeError struct {
	file   string // absolute path, or "" when the error has no position
	offset int    // byte offset in file, -1 when unknown
	msg    string
}

// typeCheck loads the package in dir -- with its tests -- with overlay laid
// over its files, under ctx, and returns every error of the loaded packages.
func typeCheck(ctx context.Context, dir string, overlay map[string][]byte, tags string) ([]typeError, error) {
	cfg := &packages.Config{
		// NeedDeps type-checks the dependencies from source. Without it the
		// loader asks `go list -export` for their export data, which
		// compiles the overlaid package itself for its test variants and
		// reports its type errors again, without a position.
		Mode:       packages.NeedDeps | packages.NeedTypes | packages.NeedSyntax,
		Context:    ctx,
		Dir:        dir,
		Tests:      true,
		Overlay:    overlay,
		BuildFlags: append(NoListCoverage(), "-tags="+tags),
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", dir, err)
	}
	var out []typeError
	for _, p := range pkgs {
		for _, e := range p.TypeErrors {
			pos := e.Fset.PositionFor(e.Pos, false)
			out = append(out, typeError{file: pos.Filename, offset: pos.Offset, msg: e.Error()})
		}
		for _, e := range p.Errors {
			// A type error is in TypeErrors too, with an exact position.
			if e.Kind != packages.TypeError {
				file, offset := errorPos(e.Pos, overlay)
				out = append(out, typeError{file: file, offset: offset, msg: e.Error()})
			}
		}
	}

	return out, nil
}

// errorPos converts a "file:line:col" position to a byte offset in the
// overlay content of file. It returns "" and -1 when it cannot.
func errorPos(pos string, overlay map[string][]byte) (string, int) {
	rest, colStr := cutLast(pos, ":")
	file, lineStr := cutLast(rest, ":")
	if _, err := strconv.Atoi(lineStr); err != nil {
		// "file:line" without a column; a Windows file has a colon of its own.
		file, lineStr, colStr = rest, colStr, "1"
	}
	// A number that does not parse reads as 0, which no position has.
	line, _ := strconv.Atoi(lineStr)
	col, _ := strconv.Atoi(colStr)
	content, ok := overlay[file]
	if !ok || line < 1 || col < 1 {
		return "", -1
	}
	off := 0
	for l := 1; l < line; l++ {
		i := bytes.IndexByte(content[off:], '\n')
		if i < 0 {
			return "", -1
		}
		off += i + 1
	}

	return file, off + col - 1
}

// cutLast splits s around its last sep; without one, the first part is empty.
func cutLast(s, sep string) (string, string) {
	i := strings.LastIndex(s, sep)

	return s[:max(i, 0)], s[i+len(sep):]
}

// attribute maps each type error to the innermost placed site whose rendered
// span contains it. It returns the sites to drop, by node, with their
// messages, or the message of the first error that lies in no placed site --
// an error without a position, or in a file no site was rendered into, lies
// in none.
func attribute(errs []typeError, spans map[string][]renderedSpan) (map[ast.Node]string, string) {
	bad := map[ast.Node]string{}
	for _, e := range errs {
		var inner *renderedSpan
		// Spans are listed parents first, so on a tie in length the later
		// span, nested deeper, is the inner one.
		for i, s := range spans[e.file] {
			if s.start <= e.offset && e.offset < s.end && (inner == nil || s.end-s.start <= inner.end-inner.start) {
				inner = &spans[e.file][i]
			}
		}
		if inner == nil {
			return nil, e.msg
		}
		if _, seen := bad[inner.site.Node]; !seen {
			bad[inner.site.Node] = e.msg
		}
	}

	return bad, ""
}
