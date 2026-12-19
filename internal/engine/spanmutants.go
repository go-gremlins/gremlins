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
	"go/ast"
	"go/token"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// spanMutation replaces the source from start to end with text: a mutation no
// swap of one operator token can make, such as dropping a defer keyword.
type spanMutation struct {
	text  string
	mt    mutator.Type
	start token.Pos
	end   token.Pos
}

// spanMutations returns the span mutants node holds.
func spanMutations(node ast.Node) []spanMutation {
	if d, ok := node.(*ast.DeferStmt); ok {
		// From the defer keyword to the deferred call: dropping that stretch
		// runs the call where it is written instead of when the function
		// returns. A deferred func literal becomes an immediate call of the
		// literal, so a recover inside it catches nothing.
		return []spanMutation{{
			mt:    mutator.RemoveDefer,
			start: d.Defer,
			end:   d.Call.Pos(),
			text:  "",
		}}
	}

	return nil
}
