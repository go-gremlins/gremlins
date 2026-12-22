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

package mutator_test

import (
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestApplyEdits(t *testing.T) {
	t.Parallel()
	const src = "defer f(a)"
	for name, tc := range map[string]struct {
		edits []mutator.Edit
		want  string
	}{
		"none":              {want: src},
		"replace":           {edits: []mutator.Edit{{Text: "g", From: 6, To: 7}}, want: "defer g(a)"},
		"delete":            {edits: []mutator.Edit{{From: 0, To: 6}}, want: "f(a)"},
		"insert":            {edits: []mutator.Edit{{Text: "b, ", From: 8, To: 8}}, want: "defer f(b, a)"},
		"several, touching": {edits: []mutator.Edit{{Text: "go ", From: 0, To: 6}, {Text: "g", From: 6, To: 7}, {Text: ";", From: 10, To: 10}}, want: "go g(a);"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := string(mutator.ApplyEdits([]byte(src), tc.edits)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
