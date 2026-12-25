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

package configuration

import (
	"strings"
	"testing"
)

func TestLevenshtein(t *testing.T) {
	testCases := []struct {
		a, b string
		want int
	}{
		{a: "", b: "", want: 0},
		{a: "abc", b: "", want: 3},
		{a: "workers", b: "worker", want: 1},
		{a: "kitten", b: "sitting", want: 3},
	}

	for _, tc := range testCases {
		if got := levenshtein(tc.a, tc.b); got != tc.want {
			t.Errorf("levenshtein(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestUnknownKeysError(t *testing.T) {
	renamed := []Renamed{{OldKey: "unleash.old-name", NewKey: "unleash.new-name"}}
	removed := map[string]string{"unleash.gone": "unleash.new-name", "unleash.dropped": ""}

	testCases := []struct {
		name            string
		keys            []string
		wantContains    []string
		wantNotContains []string
		wantErr         bool
	}{
		{
			name: "all known",
			keys: []string{"unleash.workers", "mutants.invert-logical.enabled"},
		},
		{
			name: "section prefixes",
			keys: []string{"unleash", "unleash.threshold", "mutants.arithmetic-base"},
		},
		{
			name:         "typo with a close known key",
			keys:         []string{"unleash.worker"},
			wantErr:      true,
			wantContains: []string{`"unleash.worker"`, `did you mean "unleash.workers"`},
		},
		{
			name:         "typo inside a mutant block",
			keys:         []string{"mutants.arithmetic-base.enable"},
			wantErr:      true,
			wantContains: []string{`did you mean "mutants.arithmetic-base.enabled"`},
		},
		{
			name: "per-package thresholds, an import path holding dots",
			keys: []string{
				"unleash.threshold.min-mutants",
				"unleash.threshold.packages.github.com/acme/app/internal/billing/....efficacy",
				"unleash.threshold.packages.github.com/acme/app.mutant-coverage",
			},
		},
		{
			name: "a package listed with no override",
			keys: []string{"unleash.threshold.packages", "unleash.threshold.packages.github.com/acme/app"},
		},
		{
			name: "the packages map is checked where it is read, its keys holding dots",
			keys: []string{"unleash.threshold.packages.github.com/acme/app.efficasy"},
		},
		{
			name:         "a typo after a per-package threshold",
			keys:         []string{"unleash.threshold.packages.github.com/acme/app.efficacy", "unleash.worker"},
			wantErr:      true,
			wantContains: []string{`"unleash.worker"`},
		},
		{
			name:         "typo in the packages section",
			keys:         []string{"unleash.threshold.package.github.com/acme/app.efficacy"},
			wantErr:      true,
			wantContains: []string{`"unleash.threshold.package.github.com/acme/app.efficacy"`},
		},
		{
			name: "a renamed key",
			keys: []string{"unleash.old-name"},
		},
		{
			name:            "a removed key names its replacement",
			keys:            []string{"unleash.gone"},
			wantErr:         true,
			wantContains:    []string{`"unleash.gone" was removed, use "unleash.new-name"`},
			wantNotContains: []string{"unknown"},
		},
		{
			name:            "a removed key without a replacement",
			keys:            []string{"unleash.dropped"},
			wantErr:         true,
			wantContains:    []string{`"unleash.dropped" was removed`},
			wantNotContains: []string{"unknown", "use"},
		},
		{
			name:         "a removed key beside an unknown one",
			keys:         []string{"unleash.gone", "unleash.worker"},
			wantErr:      true,
			wantContains: []string{`"unleash.gone" was removed`, `unknown keys in config: "unleash.worker"`},
		},
		{
			name:            "a typo is never offered a renamed key",
			keys:            []string{"unleash.old-nam"},
			wantErr:         true,
			wantContains:    []string{`"unleash.old-nam"`},
			wantNotContains: []string{"did you mean"},
		},
		{
			name:            "no close known key",
			keys:            []string{"totally-unrelated"},
			wantErr:         true,
			wantContains:    []string{`"totally-unrelated"`},
			wantNotContains: []string{"did you mean"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := unknownKeysError(tc.keys, renamed, removed)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, s := range tc.wantContains {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not contain %q", err, s)
				}
			}
			for _, s := range tc.wantNotContains {
				if strings.Contains(err.Error(), s) {
					t.Errorf("error %q contains %q", err, s)
				}
			}
		})
	}
}

func TestUnknownKeysErrorReportsAllSorted(t *testing.T) {
	err := unknownKeysError([]string{"zzz", "aaa"}, nil, nil)
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	a, z := strings.Index(msg, `"aaa"`), strings.Index(msg, `"zzz"`)
	if a < 0 || z < 0 || a > z {
		t.Errorf("error %q should list \"aaa\" before \"zzz\"", msg)
	}
}

func TestClosestKey(t *testing.T) {
	testCases := map[string]struct {
		key   string
		known []string
		want  string
	}{
		"a tie goes to the alphabetically first, whatever the order": {
			key:   "ab",
			known: []string{"ac", "aa"},
			want:  "aa",
		},
		"a key as far as the limit is still suggested": {
			key:   "abc",
			known: []string{"xyz"},
			want:  "xyz",
		},
		"a key past the limit is not": {
			key:   "abcd",
			known: []string{"wxyz"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			if got := closestKey(tc.key, tc.known); got != tc.want {
				t.Errorf("closestKey(%q, %q) = %q, want %q", tc.key, tc.known, got, tc.want)
			}
		})
	}
}
