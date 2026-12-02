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
	"slices"
	"strings"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// mutantIDs names the mutants of one file as path:function:TYPE#n, where n counts the
// mutants of that type in the function, so edits outside the function keep the ID.
type mutantIDs struct {
	path  string
	file  *ast.File
	count map[string]int
}

// maxListedMatches bounds the IDs an ambiguous prefix lists.
const maxListedMatches = 5

// MatchMutantID returns the ID in ids equal to prefix, or else the only one
// starting with it.
func MatchMutantID(ids []string, prefix string) (string, error) {
	var matches []string
	for _, id := range ids {
		if id == prefix {
			return id, nil
		}
		if prefix != "" && strings.HasPrefix(id, prefix) {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("no mutant matches %q: IDs change when the code they name changes, run gremlins again to list them", prefix)
	case 1:
		return matches[0], nil
	}
	slices.Sort(matches)
	listed := strings.Join(matches[:min(len(matches), maxListedMatches)], ", ")
	if len(matches) > maxListedMatches {
		listed += ", ..."
	}

	return "", fmt.Errorf("%q matches %d mutants: %s", prefix, len(matches), listed)
}

// MutantIDFile returns the file part of a mutant ID, relative to the module root.
func MutantIDFile(id string) string {
	for range 2 {
		if i := strings.LastIndex(id, ":"); i >= 0 {
			id = id[:i]
		}
	}

	return id
}

func newMutantIDs(path string, file *ast.File) *mutantIDs {
	return &mutantIDs{path: path, file: file, count: map[string]int{}}
}

func (ids *mutantIDs) next(pos token.Pos, mt mutator.Type) string {
	key := fmt.Sprintf("%s:%s:%s", ids.path, ids.declName(pos), mt)
	ids.count[key]++

	return fmt.Sprintf("%s#%d", key, ids.count[key])
}

// declName is the top-level declaration holding pos: Func or Recv.Method for a function,
// the declared name for a var, const or type.
func (ids *mutantIDs) declName(pos token.Pos) string {
	for _, decl := range ids.file.Decls {
		if pos < decl.Pos() || pos >= decl.End() {
			continue
		}
		switch d := decl.(type) {
		case *ast.FuncDecl:
			return funcName(d)
		case *ast.GenDecl:
			return specName(d, pos)
		}
	}

	return ""
}

func funcName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return d.Name.Name
	}

	return recvTypeName(d.Recv.List[0].Type) + "." + d.Name.Name
}

func recvTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return recvTypeName(e.X)
	case *ast.IndexExpr:
		return recvTypeName(e.X)
	case *ast.IndexListExpr:
		return recvTypeName(e.X)
	case *ast.ParenExpr:
		return recvTypeName(e.X)
	case *ast.Ident:
		return e.Name
	}

	return ""
}

func specName(d *ast.GenDecl, pos token.Pos) string {
	for _, spec := range d.Specs {
		if pos < spec.Pos() || pos >= spec.End() {
			continue
		}
		switch s := spec.(type) {
		case *ast.ValueSpec:
			return s.Names[0].Name
		case *ast.TypeSpec:
			return s.Name.Name
		}
	}

	return ""
}
