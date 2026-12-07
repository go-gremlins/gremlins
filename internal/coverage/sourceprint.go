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

package coverage

import (
	"cmp"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// sourcePrint is a package's functions, one hash over the rest of its files (the
// shell), and one over what else its test binary is built from (the inputs).
type sourcePrint struct {
	Decls  map[string]declPrint `json:"decls"`
	Shell  string               `json:"shell"`
	Inputs string               `json:"inputs"`
}

// Kinds of declaration whose change reaches past its own lines.
const (
	// kindInit runs before every test: an init, or TestMain.
	kindInit = "init"
	// kindMethod may change which interfaces its receiver satisfies when it is
	// added or removed.
	kindMethod = "method"
)

// declPrint is a function's hash and lines, in a file named as cached profiles
// name it. Test names a test function, which no profile covers.
type declPrint struct {
	Hash  string `json:"hash"`
	File  string `json:"file"`
	Test  string `json:"test,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// goFile is one file of the package directory, parsed when it is Go.
type goFile struct {
	fset *token.FileSet
	ast  *ast.File
	name string
	data []byte
}

// candidate is a declaration that is attributed only if no other one claims
// its key.
type candidate struct {
	fn   *ast.FuncDecl
	key  string
	decl declPrint
	file int
}

// sourcePrintOf reads every file of the package's directory into the shell, bar
// the functions it can attribute. A Go file that does not parse stays whole.
func (c *Coverage) sourcePrintOf(pkg *testPackage) (sourcePrint, bool) {
	files, ok := readPackageFiles(pkg.dir)
	if !ok {
		return sourcePrint{}, false
	}
	referenced := map[string]bool{}
	for i := range files {
		if files[i].ast != nil {
			collectReferencedNames(files[i].ast, referenced)
		}
	}

	var candidates []candidate
	keyCount := map[string]int{}
	for i := range files {
		for _, cand := range c.candidatesOf(pkg.importPath, &files[i], referenced) {
			cand.file = i
			candidates = append(candidates, cand)
			keyCount[cand.key]++
		}
	}

	sp := sourcePrint{Decls: map[string]declPrint{}}
	cuts := make([][]candidate, len(files))
	for _, cand := range candidates {
		// Two inits in a file, or a test in both the package and its external
		// test package, cannot be told apart: they stay in the shell.
		if keyCount[cand.key] != 1 {
			continue
		}
		sp.Decls[cand.key] = cand.decl
		cuts[cand.file] = append(cuts[cand.file], cand)
	}

	shell := make([]string, 0, len(files))
	for i := range files {
		shell = append(shell, files[i].name+"\x00"+hashOf(shellOf(&files[i], cuts[i])))
	}
	sp.Shell = hashOf([]byte(strings.Join(shell, "\x00")))

	return sp, true
}

func readPackageFiles(dir string) ([]goFile, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var files []goFile
	for _, e := range entries {
		if !isRegularFile(dir, e) {
			continue
		}
		// An unreadable file reads as empty: it is in the shell either way.
		data, _ := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // G304: a directory go list reported
		f := goFile{name: e.Name(), data: data}
		if strings.HasSuffix(f.name, ".go") {
			f.fset = token.NewFileSet()
			if parsed, perr := parser.ParseFile(f.fset, f.name, data, parser.ParseComments); perr == nil {
				f.ast = parsed
			}
		}
		files = append(files, f)
	}

	return files, true
}

// candidatesOf lists a file's declarations whose change can be attributed: any
// function in package code, and in a test file only a test nothing else calls.
func (c *Coverage) candidatesOf(importPath string, f *goFile, referenced map[string]bool) []candidate {
	if f.ast == nil {
		return nil
	}
	profileName := c.cachedFileName(importPath, f.name)
	isTestFile := strings.HasSuffix(f.name, "_test.go")
	var out []candidate
	for _, decl := range f.ast.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}
		start, end := declSpan(f.fset, fn)
		d := declPrint{Hash: hashOf(f.data[start.Offset:end.Offset]), File: profileName, Start: start.Line, End: end.Line}
		switch {
		case fn.Recv != nil:
			d.Kind = kindMethod
		case fn.Name.Name == "init":
			d.Kind = kindInit
		case isTestFile && fn.Name.Name == "TestMain":
			d.Kind = kindInit
		}
		key := profileName + ":" + declKey(fn)
		if isTestFile && d.Kind != kindInit {
			if fn.Recv != nil || !isTestFuncName(fn.Name.Name) || referenced[fn.Name.Name] {
				continue
			}
			// By name alone, so moving a test to another file is no change.
			d.Test = fn.Name.Name
			key = "test:" + fn.Name.Name
		}
		out = append(out, candidate{fn: fn, key: key, decl: d})
	}

	return out
}

// shellOf is a file without its attributed declarations. They are cut out, not
// blanked, so adding, moving or removing one leaves the shell as it was.
func shellOf(f *goFile, cuts []candidate) []byte {
	if len(cuts) == 0 {
		return f.data
	}
	slices.SortFunc(cuts, func(a, b candidate) int { return cmp.Compare(a.fn.Pos(), b.fn.Pos()) })
	var kept []string
	at := 0
	for _, cand := range cuts {
		start, end := declSpan(f.fset, cand.fn)
		if gap := strings.TrimSpace(string(f.data[at:start.Offset])); gap != "" {
			kept = append(kept, gap)
		}
		at = end.Offset
	}
	if gap := strings.TrimSpace(string(f.data[at:])); gap != "" {
		kept = append(kept, gap)
	}

	return []byte(strings.Join(kept, "\x00"))
}

// declSpan includes the doc comment, where directives such as //go:noinline live.
func declSpan(fset *token.FileSet, fn *ast.FuncDecl) (token.Position, token.Position) {
	pos := fn.Pos()
	if fn.Doc != nil {
		pos = fn.Doc.Pos()
	}

	return fset.Position(pos), fset.Position(fn.End())
}

// declKey names a function in its file. A method is named with its receiver
// type and its signature, which decide the interfaces the type satisfies, so a
// change to either reads as one method removed and another added.
func declKey(fn *ast.FuncDecl) string {
	if fn.Recv == nil {
		return fn.Name.Name
	}

	return types.ExprString(fn.Recv.List[0].Type) + "." + fn.Name.Name + " " + types.ExprString(fn.Type)
}

// isRegularFile reports whether e is a regular file, following a symbolic link.
func isRegularFile(dir string, e fs.DirEntry) bool {
	if e.Type()&fs.ModeSymlink == 0 {
		return e.Type().IsRegular()
	}
	info, err := os.Stat(filepath.Join(dir, e.Name()))

	return err == nil && info.Mode().IsRegular()
}

func isTestFuncName(name string) bool {
	return testNameRe.MatchString(name)
}

// collectReferencedNames records every identifier a file uses other than a
// function's own name, so a test another function calls is not attributed.
func collectReferencedNames(file *ast.File, into map[string]bool) {
	for _, decl := range file.Decls {
		var own *ast.Ident
		if fn, ok := decl.(*ast.FuncDecl); ok {
			own = fn.Name
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id != own {
				into[id.Name] = true
			}

			return true
		})
	}
}

// cachedFileName is a package file's name in a cached profile: relative to the
// module root, with forward slashes.
func (c *Coverage) cachedFileName(importPath, base string) string {
	rel := strings.TrimPrefix(strings.TrimPrefix(importPath, c.mod.Name), "/")

	return path.Join(rel, base)
}
