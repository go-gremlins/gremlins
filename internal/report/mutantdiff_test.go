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

package report_test

import (
	"bytes"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

func TestMutantDiff(t *testing.T) {
	testCases := map[string]struct {
		originSnippet  []byte
		mutatedSnippet []byte
		assertFunc     func(t *testing.T, out, errOut *bytes.Buffer)
	}{
		"should_print_nothing_when_both_snippets_are_empty": {
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for empty snippets, got: %q", out.String())
				}
			},
		},
		"should_print_nothing_when_only_origin_snippet_is_empty": {
			mutatedSnippet: []byte("x >= y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for empty origin snippet, got: %q", out.String())
				}
			},
		},
		"should_print_nothing_when_only_mutated_snippet_is_empty": {
			originSnippet: []byte("x > y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for empty mutated snippet, got: %q", out.String())
				}
			},
		},
		"should_print_nothing_when_snippets_are_identical": {
			originSnippet:  []byte("x > y\n"),
			mutatedSnippet: []byte("x > y\n"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				if out.Len() > 0 {
					t.Errorf("expected no output for identical snippets, got: %q", out.String())
				}
			},
		},
		"should_print_diff_when_snippets_differ": {
			originSnippet:  []byte("if x > y {\n  x = 10"),
			mutatedSnippet: []byte("if x >= y {\n  x = 10"),
			assertFunc: func(t *testing.T, out, errOut *bytes.Buffer) {
				t.Helper()
				if errOut.Len() > 0 {
					t.Errorf("unexpected error logged: %q", errOut.String())
				}
				want := "         -if x > y {\n         +if x >= y {\n            x = 10\n"
				got := out.String()
				if !cmp.Equal(got, want) {
					t.Error(cmp.Diff(want, got))
				}
			},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			out := &bytes.Buffer{}
			errOut := &bytes.Buffer{}

			log.Init(out, errOut)
			defer log.Reset()

			m := stubMutant{
				status:         mutator.Lived,
				mutantType:     mutator.ConditionalsBoundary,
				position:       fakePosition,
				originSnippet:  tc.originSnippet,
				mutatedSnippet: tc.mutatedSnippet,
			}
			report.MutantDiff(m)

			tc.assertFunc(t, out, errOut)
		})
	}
}
