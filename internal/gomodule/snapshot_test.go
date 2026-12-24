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

package gomodule_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/gomodule"
)

// module writes a small module tree and returns its root, with every mtime
// set an hour back so that any later write shows.
func module(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, name := range []string{"go.mod", "a.go", "pkg/b.go", "pkg/testdata/in.txt", ".git/index",
		".jj/repo/store", ".idea/workspace.xml", "vendor/example.com/m/m.go", "pkg/.DS_Store",
		".cache/build.txt", "vendored/v.go", "my.idea", "go.work.sum", "pkg/go.sum",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var paths []string
	err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		paths = append(paths, path)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	for _, p := range paths {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestSnapshotChanged(t *testing.T) {
	testCases := map[string]struct {
		touch func(t *testing.T, root string)
		want  []string
	}{
		"an untouched tree": {
			touch: func(*testing.T, string) {},
		},
		"a file written": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "pkg", "testdata", "in.txt"))
			},
			want: []string{filepath.Join("pkg", "testdata", "in.txt")},
		},
		// A file a test creates and removes again leaves its directory's
		// mtime behind.
		"a file created and removed": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				tmp := filepath.Join(root, "pkg", "scratch.txt")
				write(t, tmp)
				if err := os.Remove(tmp); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{"pkg"},
		},
		"a file created": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "pkg", "golden.txt"))
			},
			want: []string{"pkg", filepath.Join("pkg", "golden.txt")},
		},
		"a file removed": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
					t.Fatal(err)
				}
			},
			want: []string{".", "a.go"},
		},
		// git refreshes its index when a test asks it about the tree.
		"git's own files": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, ".git", "index"))
			},
		},
		"a VCS folder": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, ".jj", "repo", "store"))
			},
		},
		"an editor folder": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, ".idea", "workspace.xml"))
			},
		},
		"the vendor folder": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "vendor", "example.com", "m", "m.go"))
			},
		},
		"an OS file rewritten in place": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "pkg", ".DS_Store"))
			},
		},
		"checksum files the go command updates": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "go.work.sum"))
				write(t, filepath.Join(root, "pkg", "go.sum"))
			},
		},
		"a checksum file the go command creates": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "go.sum"))
			},
			want: []string{"."},
		},
		// Its parent directory still changes: a false alarm kept on purpose,
		// since explaining it away could hide a test's scratch file.
		"a new OS file": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, ".DS_Store"))
			},
			want: []string{"."},
		},
		"a sibling of a skipped file": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "pkg", "b.go"))
			},
			want: []string{filepath.Join("pkg", "b.go")},
		},
		"an unlisted dot-folder": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, ".cache", "build.txt"))
			},
			want: []string{filepath.Join(".cache", "build.txt")},
		},
		"a near-miss name": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "vendored", "v.go"))
				write(t, filepath.Join(root, "my.idea"))
			},
			want: []string{"my.idea", filepath.Join("vendored", "v.go")},
		},
		"the skipped directory": {
			touch: func(t *testing.T, root string) {
				t.Helper()
				write(t, filepath.Join(root, "work", "overlay.json"))
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			root := module(t)
			if err := os.Mkdir(filepath.Join(root, "work"), 0o750); err != nil {
				t.Fatal(err)
			}
			past := time.Now().Add(-time.Hour)
			if err := os.Chtimes(root, past, past); err != nil {
				t.Fatal(err)
			}
			skip := filepath.Join(root, "work")
			before := gomodule.TakeSnapshot(root, skip)

			tc.touch(t, root)

			got := before.Changed(gomodule.TakeSnapshot(root, skip))
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Changed() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestSnapshotSkipsByAbsolutePath gives a relative root and an absolute skip,
// as gremlins does when called with ./pkg and a work dir inside the module.
func TestSnapshotSkipsByAbsolutePath(t *testing.T) {
	root := module(t)
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	s := gomodule.TakeSnapshot(".", work)

	if _, ok := s["work"]; ok {
		t.Errorf("the skipped directory is in the snapshot")
	}
	if _, ok := s["a.go"]; !ok {
		t.Errorf("a.go is missing from the snapshot: %v", s)
	}
}

// TestSnapshotWalksRootWithSkippedName checks that a module living in a folder
// named like a skipped one is still walked.
func TestSnapshotWalksRootWithSkippedName(t *testing.T) {
	root := filepath.Join(t.TempDir(), "vendor")
	if err := os.Mkdir(root, 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "a.go"))

	s := gomodule.TakeSnapshot(root)

	if _, ok := s["a.go"]; !ok {
		t.Errorf("a.go is missing from the snapshot: %v", s)
	}
}

// TestSnapshotOfMissingRootIsEmpty checks that a root that cannot be read
// gives an empty snapshot.
func TestSnapshotOfMissingRootIsEmpty(t *testing.T) {
	s := gomodule.TakeSnapshot(filepath.Join(t.TempDir(), "missing"))

	if len(s) != 0 {
		t.Errorf("want an empty snapshot, got %v", s)
	}
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("written by a test"), 0o600); err != nil {
		t.Fatal(err)
	}
}
