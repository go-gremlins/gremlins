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
	"go/token"
	"go/types"
	"path/filepath"

	"golang.org/x/tools/go/types/typeutil"

	"github.com/go-gremlins/gremlins/internal/exclusion"
	"github.com/go-gremlins/gremlins/internal/log"
)

// callee is the function a call names: its package's import path and name,
// and "Func" or "Type.Method".
type callee struct {
	pkgPath string
	pkgName string
	name    string
}

// callExcluder finds the calls the patterns of --exclude-calls name.
type callExcluder struct {
	types *TypeViability
	// matched holds the patterns that excluded a call, and nearMiss, by
	// pattern, a function that only its package's name kept from matching.
	matched  map[string]bool
	nearMiss map[string]callee
	patterns exclusion.Calls
}

func newCallExcluder(patterns exclusion.Calls, types *TypeViability) *callExcluder {
	return &callExcluder{
		patterns: patterns,
		types:    types,
		matched:  map[string]bool{},
		nearMiss: map[string]callee{},
	}
}

// callsIn lists the calls of file, outer ones first; none without a pattern.
func (c *callExcluder) callsIn(file *ast.File) []*ast.CallExpr {
	if len(c.patterns) == 0 {
		return nil
	}
	var calls []*ast.CallExpr
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			calls = append(calls, call)
		}

		return true
	})

	return calls
}

// excluded returns the function of the outermost excluded call that has pos in
// its arguments. Only a call around a mutant is resolved, as that loads types.
func (c *callExcluder) excluded(set *token.FileSet, calls []*ast.CallExpr, pos token.Pos) (string, bool) {
	for _, call := range calls {
		if !inSpans([]span{{call.Lparen, call.Rparen}}, pos) {
			continue
		}
		if fn, ok := c.types.callee(set.Position(call.Lparen)); ok && c.matches(fn) {
			return fn.pkgPath + "." + fn.name, true
		}
	}

	return "", false
}

func (c *callExcluder) matches(fn callee) bool {
	for _, p := range c.patterns {
		if p.Matches(fn.pkgPath, fn.name) {
			c.matched[p.String()] = true

			return true
		}
		if _, seen := c.nearMiss[p.String()]; !seen && p.Matches(fn.pkgName, fn.name) {
			c.nearMiss[p.String()] = fn
		}
	}

	return false
}

// warnUnmatched warns of each pattern that matched nothing but would have,
// had it held the import path of a package rather than its name.
func (c *callExcluder) warnUnmatched() {
	for _, p := range c.patterns {
		if fn, ok := c.nearMiss[p.String()]; ok && !c.matched[p.String()] {
			log.Warnf("exclude-calls: %s does not match %s.%s: name the package by its import path, %s\n",
				p, fn.pkgPath, fn.name, fn.pkgPath)
		}
	}
}

// callee returns the function called by the call whose "(" is at lparen. It
// reports false for a call of anything but a named function, and in a package
// that can't be type-checked, which it warns about once.
func (v *TypeViability) callee(lparen token.Position) (callee, bool) {
	file := lparen.Filename
	if !filepath.IsAbs(file) {
		file = filepath.Join(v.root, file)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	pkg := v.packageFor(file)
	if pkg == nil {
		dir := filepath.Dir(file)
		if said := "exclude-calls " + dir; !v.reported[said] {
			v.reported[said] = true
			log.Warnf("exclude-calls has no effect in %s: the package does not load and type-check as it stands\n", dir)
		}

		return callee{}, false
	}
	if pkg.callees == nil {
		pkg.callees = pkg.resolveCallees()
	}
	fn, ok := pkg.callees[tokenSite{file: file, line: lparen.Line, column: lparen.Column}]

	return fn, ok
}

// resolveCallees indexes the functions the package calls by the "(" of the call.
func (p *viabilityPackage) resolveCallees() map[tokenSite]callee {
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
	}
	conf := types.Config{Importer: p.importer, Sizes: p.sizes, Error: func(error) {}}
	_, _ = conf.Check(p.path, p.fset, p.files, info)

	callees := map[tokenSite]callee{}
	for _, f := range p.files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if fn, ok := namedCallee(typeutil.Callee(info, call)); ok {
				pos := p.fset.Position(call.Lparen)
				callees[tokenSite{file: pos.Filename, line: pos.Line, column: pos.Column}] = fn
			}

			return true
		})
	}

	return callees
}

// namedCallee names a function, a method or a package-level variable holding a
// function. Builtins, error.Error and local variables have no such name.
func namedCallee(obj types.Object) (callee, bool) {
	if obj == nil || obj.Pkg() == nil {
		return callee{}, false
	}
	name := obj.Name()
	switch o := obj.(type) {
	case *types.Func:
		if recv := o.Signature().Recv(); recv != nil {
			name = recvName(recv.Type()) + name
		}
	case *types.Var:
		if o.Parent() != o.Pkg().Scope() {
			return callee{}, false
		}
	}

	return callee{pkgPath: obj.Pkg().Path(), pkgName: obj.Pkg().Name(), name: name}, true
}

// recvName is the receiver's type name and a dot, or nothing for a method of
// an unnamed interface.
func recvName(t types.Type) string {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	if named, ok := types.Unalias(t).(*types.Named); ok {
		return named.Obj().Name() + "."
	}

	return ""
}
