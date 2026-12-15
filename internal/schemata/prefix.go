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
	"go/ast"
	"strconv"
	"strings"
)

const prefixBase = "_gremlins"

// ChoosePrefix returns a prefix no identifier in files starts with, so generated
// names cannot collide with user ones: "_gremlins", "_gremlins2", and so on.
// files must be every file compiled into the package, its in-package
// _test.go files included, since the helpers are declared in that scope.
func ChoosePrefix(files []*ast.File) string {
	// taken holds the n of every candidate some identifier starts with; the
	// base is candidate 1. One pass over the identifiers, none kept.
	taken := map[int]bool{}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				markTaken(id.Name, taken)
			}

			return true
		})
	}
	for i := 1; ; i++ {
		if !taken[i] {
			return candidatePrefix(i)
		}
	}
}

func candidatePrefix(i int) string {
	if i == 1 {
		return prefixBase
	}

	return prefixBase + strconv.Itoa(i)
}

// markTaken records in taken every candidate that name starts with: the base
// and, for each leading run of digits after it, the candidate that number
// names ("_gremlins23x" starts "_gremlins2" and "_gremlins23").
func markTaken(name string, taken map[int]bool) {
	rest, ok := strings.CutPrefix(name, prefixBase)
	if !ok {
		return
	}
	taken[1] = true
	digits := rest[:len(rest)-len(strings.TrimLeft(rest, "0123456789"))]
	if strings.HasPrefix(digits, "0") {
		return // candidates carry no leading zero
	}
	// Atoi saturates a run too long for an int, which marks a candidate never reached.
	for end := 1; end <= len(digits); end++ {
		n, _ := strconv.Atoi(digits[:end])
		taken[n] = true
	}
}
