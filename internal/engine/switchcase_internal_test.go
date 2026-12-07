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
	"go/token"
	"testing"
)

// TestInSpans reads every span, whatever their order: function-literal gaps
// follow the case spans, so a gap can come after a span later in the file.
func TestInSpans(t *testing.T) {
	t.Parallel()
	spans := []span{{from: 20, to: 30}, {from: 5, to: 10}}
	tests := []struct {
		pos  token.Pos
		want bool
	}{
		{pos: 4, want: false},
		{pos: 7, want: true},
		{pos: 10, want: false},
		{pos: 25, want: true},
		{pos: 30, want: false},
	}
	for _, tc := range tests {
		if got := inSpans(spans, tc.pos); got != tc.want {
			t.Errorf("inSpans(%v, %d) = %v, want %v", spans, tc.pos, got, tc.want)
		}
	}
}
