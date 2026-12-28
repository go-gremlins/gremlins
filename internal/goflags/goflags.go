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

// Package goflags reads the test flags in GOFLAGS.
package goflags

import (
	"regexp"
	"slices"
	"strings"
)

// entry is one flag of GOFLAGS, as the go command splits it: quotes hold a
// whole flag, and nothing inside them is escaped.
var entry = regexp.MustCompile(`'([^']*)'|"([^"]*)"|([^ \t\r\n]+)`)

// TestFlags returns the flags in goflags, the value of GOFLAGS, that have one
// of names, in the -test. form a test binary takes.
func TestFlags(goflags string, names ...string) []string {
	var flags []string
	for _, m := range entry.FindAllStringSubmatch(goflags, -1) {
		// The go command takes -short, --short and -test.short.
		flag := strings.TrimPrefix(strings.TrimLeft(m[1]+m[2]+m[3], "-"), "test.")
		if name, _, _ := strings.Cut(flag, "="); slices.Contains(names, name) {
			flags = append(flags, "-test."+flag)
		}
	}

	return flags
}
