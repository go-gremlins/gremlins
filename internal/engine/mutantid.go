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
	"slices"
	"strings"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// mutantIDs names the mutants of one file as path:decl:TYPE#n, where n counts the
// mutants of that type in the declaration, so edits outside it keep the ID.
type mutantIDs struct {
	count map[string]int
	path  string
	// decl is the declaration being walked.
	decl string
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

func newMutantIDs(path string) *mutantIDs {
	return &mutantIDs{path: path, count: map[string]int{}}
}

func (ids *mutantIDs) next(mt mutator.Type) string {
	key := fmt.Sprintf("%s:%s:%s", ids.path, ids.decl, mt)
	ids.count[key]++

	return fmt.Sprintf("%s#%d", key, ids.count[key])
}

// declScope is a top-level declaration, or one spec of a var, const or type
// group, and the name its mutants' IDs carry.
type declScope struct {
	node ast.Node
	name string
}

func declScopes(file *ast.File) []declScope {
	var scopes []declScope
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			scopes = append(scopes, declScope{node: d, name: funcName(d)})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				scopes = append(scopes, declScope{node: spec, name: specName(spec)})
			}
		}
	}

	return scopes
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

// specName is the name a var, const or type spec declares; imports have none.
func specName(spec ast.Spec) string {
	switch s := spec.(type) {
	case *ast.ValueSpec:
		return s.Names[0].Name
	case *ast.TypeSpec:
		return s.Name.Name
	}

	return ""
}

// CurrentMutantID returns id, an ID or an ID prefix, with the current name of
// its mutator type, and a warning when it used an old one.
func CurrentMutantID(id string) (string, string) {
	// path:decl:TYPE#n: neither the path nor the declaration holds a colon.
	parts := strings.SplitN(id, ":", 3)
	if len(parts) < 3 {
		return id, ""
	}
	typ, n, hasN := strings.Cut(parts[2], "#")
	for _, r := range mutator.RenamedTypes {
		if typ != r.Old {
			continue
		}
		parts[2] = r.Type.String()
		if hasN {
			parts[2] += "#" + n
		}
		warning := configuration.DeprecationWarning(r.Old, " in --mutant", r.Type.String(), false)

		return strings.Join(parts, ":"), warning
	}

	return id, ""
}
