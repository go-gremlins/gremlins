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
)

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
