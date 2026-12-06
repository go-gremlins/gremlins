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

package coverage

import (
	"go/types"
	"strings"
)

// span is lines a declaration occupied when the map was made, and how far it
// has moved since.
type span struct {
	start int
	end   int
	delta int
}

// reusable returns the cached mappings that executed no changed line, moved to
// the current lines, or false when the change can reach every test.
func reusable(cached cachedPackage, now sourcePrint) (map[string]Profile, bool) {
	was := cached.Source
	if now.Shell == "" || was.Shell != now.Shell || was.Inputs != now.Inputs {
		return nil, false
	}

	dirtyLines := map[string][]span{}
	dirtyTests := map[string]bool{}
	moved := map[string][]span{}
	changed := false
	for key, before := range was.Decls {
		after, present := now.Decls[key]
		switch {
		case !present || after.Hash != before.Hash:
			// A removed method changes the interfaces its type satisfies; an init
			// or TestMain runs for every test.
			if before.Kind == kindInit || (!present && before.Kind == kindMethod) {
				return nil, false
			}
			changed = true
			if before.Test != "" {
				dirtyTests[before.Test] = true
			} else {
				dirtyLines[before.File] = append(dirtyLines[before.File], span{start: before.Start, end: before.End})
			}
		case before.Test == "":
			moved[before.File] = append(moved[before.File],
				span{start: before.Start, end: before.End, delta: after.Start - before.Start})
		}
	}
	// A new function is reached only through a call, a change of its own. A new
	// method or init is not, and nor is one named like a builtin, which takes
	// over the package's calls to that builtin.
	for key, after := range now.Decls {
		if _, had := was.Decls[key]; !had {
			if after.Kind != "" || shadowsBuiltin(key) {
				return nil, false
			}
			changed = true
		}
	}
	// The build ID moved, but not for anything here: it was a dependency.
	if !changed {
		return nil, false
	}

	kept := make(map[string]Profile, len(cached.Tests))
	for name, profile := range cached.Tests {
		if dirtyTests[name] || touches(profile, dirtyLines) {
			continue
		}
		shifted, ok := shift(profile, moved)
		if !ok {
			return nil, false
		}
		kept[name] = shifted
	}

	return kept, true
}

// shadowsBuiltin reports whether a function key names a builtin, such as min.
func shadowsBuiltin(key string) bool {
	name := key[strings.LastIndex(key, ":")+1:]

	return types.Universe.Lookup(name) != nil
}

// touches reports whether a profile executed a line of a changed declaration.
func touches(profile Profile, dirty map[string][]span) bool {
	for file, blocks := range profile {
		for _, b := range blocks {
			for _, s := range dirty[file] {
				if b.StartLine <= s.end && b.EndLine >= s.start {
					return true
				}
			}
		}
	}

	return false
}

// shift moves each block with the unchanged function holding it, and fails
// when a block is in none.
func shift(profile Profile, moved map[string][]span) (Profile, bool) {
	shifted := make(Profile, len(profile))
	for file, blocks := range profile {
		for _, b := range blocks {
			delta, ok := deltaFor(moved[file], b)
			if !ok {
				return nil, false
			}
			b.StartLine += delta
			b.EndLine += delta
			shifted[file] = append(shifted[file], b)
		}
	}

	return shifted, true
}

func deltaFor(spans []span, b Block) (int, bool) {
	for _, s := range spans {
		if b.StartLine >= s.start && b.EndLine <= s.end {
			return s.delta, true
		}
	}

	return 0, false
}
