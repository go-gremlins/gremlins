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
	"go/ast"
	"go/token"
	"go/types"
	"slices"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// discover finds the sites the engine would, whether or not their mutants
// compile, and numbers their mutants from 1 in source position order. The | of
// a type union is left out: the engine's mutant there (~int & ~string) never
// compiles, and the rewriter refuses it (TestNewRewriter).
func discover(f *ast.File) []schemata.Site {
	type found struct {
		node ast.Node
		pos  token.Pos
		tok  token.Token
		mts  []mutator.Type
	}
	var typeExprs []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.InterfaceType:
			typeExprs = append(typeExprs, n)
		case *ast.TypeSpec:
			if n.TypeParams != nil {
				typeExprs = append(typeExprs, n.TypeParams)
			}
		case *ast.FuncType:
			if n.TypeParams != nil {
				typeExprs = append(typeExprs, n.TypeParams)
			}
		}

		return true
	})
	var all []found
	ast.Inspect(f, func(n ast.Node) bool {
		tn, ok := engine.NewTokenNode(n)
		if !ok {
			return true
		}
		if slices.ContainsFunc(typeExprs, func(x ast.Node) bool { return x.Pos() <= n.Pos() && n.End() <= x.End() }) {
			return true
		}
		cands, ok := engine.MutantTypesFor(tn)
		if !ok {
			return true
		}
		all = append(all, found{node: n, pos: tn.TokPos, tok: tn.Tok(), mts: cands})

		return true
	})
	slices.SortFunc(all, func(a, b found) int { return int(a.pos) - int(b.pos) })
	var sites []schemata.Site
	next := 1
	for _, s := range all {
		site := schemata.Site{Node: s.node, Tok: s.tok}
		for _, mt := range s.mts {
			site.Muts = append(site.Muts, schemata.Mutant{ID: next, Type: mt})
			next++
		}
		sites = append(sites, site)
	}

	return sites
}

// discoverGrouped is discover's sites, those in one constant gathered as the
// rewrite of a package gathers them.
func discoverGrouped(fset *token.FileSet, f *ast.File, info *types.Info) []schemata.Site {
	return schemata.GroupConstantSites(fset, info, []*ast.File{f}, discover(f))
}
