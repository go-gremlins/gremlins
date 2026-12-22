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

package coverage_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-gremlins/gremlins/internal/coverage"
)

// linkedTree is a module with testdata/link pointing to target, and the
// content given in the file and the directory it can lead to.
func linkedTree(t *testing.T, target, content string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "testdata", "dir"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "other"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "other", "file"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.FromSlash(target), filepath.Join(root, "testdata", "link")); err != nil {
		t.Skip("cannot create a symbolic link:", err)
	}

	return root
}

func treeHash(t *testing.T, root string) string {
	t.Helper()
	hash, err := coverage.TreeHash(root)
	if err != nil {
		t.Fatal(err)
	}

	return hash
}

// A module whose testdata holds a link to a directory, or one to nothing, is
// as testable as any other.
func TestTreeHashTakesALinkToNoFileAsItsTarget(t *testing.T) {
	seen := map[string]string{}
	for _, target := range []string{"dir", "../other", "missing", "gone"} {
		hash := treeHash(t, linkedTree(t, target, "a"))
		if other, ok := seen[hash]; ok {
			t.Errorf("want links to %s and %s told apart", other, target)
		}
		seen[hash] = target
		if again := treeHash(t, linkedTree(t, target, "a")); again != hash {
			t.Errorf("want the same hash for the same link to %s, got %s and %s", target, hash, again)
		}
	}
}

// Its content is what a test reads, and it can be outside what is hashed.
func TestTreeHashReadsTheFileALinkLeadsTo(t *testing.T) {
	if treeHash(t, linkedTree(t, "../other/file", "a")) == treeHash(t, linkedTree(t, "../other/file", "b")) {
		t.Error("want another hash once the linked file changes")
	}
}
