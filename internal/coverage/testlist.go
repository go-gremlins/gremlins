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
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// recoverTestNames finds tests whose names were joined to output that TestMain
// or an init function wrote without a trailing newline. Only names declared in
// the package's test files are recovered, so ordinary diagnostics stay ignored.
func recoverTestNames(dir, out string, names []string) ([]string, error) {
	var other []string
	for _, line := range strings.Split(out, "\n") {
		if line != "" && !testNameRe.MatchString(line) {
			other = append(other, line)
		}
	}
	if len(other) == 0 {
		return names, nil
	}

	declared := declaredTests(dir)
	var recovered []string
	for _, line := range other {
		match := ""
		for _, name := range declared {
			if len(line) <= len(name) || !strings.HasSuffix(line, name) || slices.Contains(names, name) {
				continue
			}
			if match != "" && match != name {
				return nil, fmt.Errorf("ambiguous test listing line %q", line)
			}
			match = name
		}
		if match != "" && !slices.Contains(recovered, match) {
			recovered = append(recovered, match)
		}
	}

	return append(recovered, names...), nil
}

// declaredTests returns the tests, fuzz targets and examples declared by the
// package's internal and external test files.
func declaredTests(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	fset := token.NewFileSet()
	for _, e := range entries {
		file := e.Name()
		if !strings.HasSuffix(file, "_test.go") || strings.HasPrefix(file, ".") || strings.HasPrefix(file, "_") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, file)) //nolint:gosec // G304: a directory go list reported
		if err != nil {
			continue
		}
		f, err := parser.ParseFile(fset, file, data, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if ok && fn.Recv == nil && isListedTestFunc(fn) {
				names = append(names, fn.Name.Name)
			}
		}
	}

	return names
}

func isListedTestFunc(fn *ast.FuncDecl) bool {
	name := fn.Name.Name
	if !testNameRe.MatchString(name) || fn.Type.TypeParams != nil {
		return false
	}
	if fn.Type.Results != nil && len(fn.Type.Results.List) != 0 {
		return false
	}
	params := fn.Type.Params.List
	if hasTestPrefix(name, "Example") {
		return len(params) == 0
	}
	if len(params) != 1 || len(params[0].Names) > 1 {
		return false
	}
	ptr, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	var arg string
	switch x := ptr.X.(type) {
	case *ast.Ident:
		arg = x.Name
	case *ast.SelectorExpr:
		arg = x.Sel.Name
	}

	return (hasTestPrefix(name, "Test") && arg == "T") || (hasTestPrefix(name, "Fuzz") && arg == "F")
}

func hasTestPrefix(name, prefix string) bool {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	r, _ := utf8.DecodeRuneInString(rest)

	return rest == "" || !unicode.IsLower(r)
}
