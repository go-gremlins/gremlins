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

package goflags_test

import (
	"slices"
	"testing"

	"github.com/go-gremlins/gremlins/internal/goflags"
)

func TestTestFlags(t *testing.T) {
	for in, want := range map[string][]string{
		"":                                  nil,
		"-mod=mod -tags=short -run=TestA":   nil,
		"-short --skip=TestA -test.short=0": {"-test.short", "-test.skip=TestA", "-test.short=0"},
		`'-skip=Test A' "-skip=it's"-short`: {"-test.skip=Test A", "-test.skip=it's", "-test.short"},
	} {
		if got := goflags.TestFlags(in, "short", "skip"); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
