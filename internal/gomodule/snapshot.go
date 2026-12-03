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

package gomodule

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Snapshot records the modification time and size of every file and
// directory under a module root, keyed by path relative to it.
type Snapshot map[string]entry

type entry struct {
	mod  time.Time
	size int64
}

// TakeSnapshot records the tree under root, leaving out .git directories and
// the directories in skip. Entries it cannot read are left out.
func TakeSnapshot(root string, skip ...string) Snapshot {
	s := Snapshot{}
	// Absolute, so that a relative root still matches the skipped directories.
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && (d.Name() == ".git" || slices.Contains(skip, path)) {
			return filepath.SkipDir
		}
		if err == nil {
			s.add(root, path)
		}

		return nil
	})

	return s
}

// add records path under root, unless it cannot be read. It asks the file
// itself: on Windows a directory listing can hold a stale modification time
// for a subdirectory.
func (s Snapshot) add(root, path string) {
	info, err := os.Lstat(path)
	rel, relErr := filepath.Rel(root, path)
	if err == nil && relErr == nil {
		s[rel] = entry{mod: info.ModTime(), size: info.Size()}
	}
}

// Changed returns, sorted, the paths added, removed or modified between s and
// after. A file created and removed again shows as its directory.
func (s Snapshot) Changed(after Snapshot) []string {
	var changed []string
	for p, e := range s {
		if a, ok := after[p]; !ok || !a.mod.Equal(e.mod) || a.size != e.size {
			changed = append(changed, p)
		}
	}
	for p := range after {
		if _, ok := s[p]; !ok {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)

	return changed
}
