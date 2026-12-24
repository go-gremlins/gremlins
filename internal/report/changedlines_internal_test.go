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

package report

import (
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

type snippetMutant struct {
	mutator.Mutator
	orig, mutated string
}

func (snippetMutant) Edits() []mutator.Edit { return nil }

func (m snippetMutant) OrigSnippet() []byte    { return []byte(m.orig) }
func (m snippetMutant) MutatedSnippet() []byte { return []byte(m.mutated) }

// A CRLF file's lines end in \r, which is no part of the code an agent reads.
func TestChangedLinesDropACarriageReturn(t *testing.T) {
	m := snippetMutant{
		orig:    "func f() {\r\n\tif a == b {\r\n\t}\r\n}\r\n",
		mutated: "func f() {\r\n\tif a != b {\r\n\t}\r\n}\r\n",
	}
	original, mutated := changedLines(m)
	if original != "\tif a == b {" || mutated != "\tif a != b {" {
		t.Errorf("got %q and %q", original, mutated)
	}
}
