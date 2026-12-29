package diff

import (
	"bytes"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

// absentFile is a name the diff never mentions.
const absentFile = "not/in/the/diff.go"

// maxCheckedLine bounds the exhaustive per-line check: a fuzzed hunk header can
// claim a start near 2^32, which would hang the worker without testing anything new.
// It limits only the oracle's own loop; no real file comes near it.
const maxCheckedLine = 100_000

// linesBeyondLastFragment checks that lines past the last hunk are unmarked.
const linesBeyondLastFragment = 3

// maxGitHeader bounds the header line of a file. gitdiff takes quadratic time to
// split two unquoted names, so a line of 300 kB hangs the worker. Two paths of
// PATH_MAX, 4096 bytes on Linux, fit in it.
const maxGitHeader = 10_000

func hasLongGitHeader(raw []byte) bool {
	for line := range bytes.Lines(raw) {
		if len(line) > maxGitHeader && bytes.HasPrefix(line, []byte("diff --git ")) {
			return true
		}
	}

	return false
}

func addSeedDiffs(f *testing.F) {
	f.Helper()

	paths, err := filepath.Glob("testdata/fuzz-seeds/*.diff")
	if err != nil || len(paths) == 0 {
		f.Fatalf("no seed diffs found: %v", err)
	}

	for _, path := range paths {
		raw, err := os.ReadFile(path) //nolint:gosec // seed paths come from a fixed glob
		if err != nil {
			f.Fatal(err)
		}

		f.Add(raw)
	}
}

// hasDuplicateNewNames reports inputs git and jj never produce: Diff is keyed
// by new name, so two files sharing one collide. Deletions have no new name
// and are left out.
func hasDuplicateNewNames(files []*gitdiff.File) bool {
	seen := map[string]bool{}
	for _, file := range files {
		if file.IsDelete {
			continue
		}
		if seen[file.NewName] {
			return true
		}
		seen[file.NewName] = true
	}

	return false
}

// addedLines walks the parsed fragments on its own, deliberately not through
// newChanges, and returns the new-file lines they add and the last line they reach.
func addedLines(file *gitdiff.File) (map[int]bool, int) {
	added := map[int]bool{}
	last := 0

	for _, fragment := range file.TextFragments {
		line := int(fragment.NewPosition)
		for _, l := range fragment.Lines {
			if l.Op == gitdiff.OpDelete {
				continue
			}
			if l.Op == gitdiff.OpAdd {
				added[line] = true
			}
			line++
		}
		last = max(last, line)
	}

	return added, last
}

// assertOldNameUnchanged checks that a rename does not leave the old path
// marked, unless another file in the diff now owns that name.
func assertOldNameUnchanged(t *testing.T, d Diff, files []*gitdiff.File, file *gitdiff.File) {
	t.Helper()

	if file.OldName == file.NewName || isNewName(files, file.OldName) {
		return
	}
	if d.IsChanged(token.Position{Filename: file.OldName, Line: 1}) {
		t.Fatalf("old name %s of a renamed file is marked changed", file.OldName)
	}
}

func isNewName(files []*gitdiff.File, name string) bool {
	for _, file := range files {
		if file.NewName == name {
			return true
		}
	}

	return false
}

func FuzzDiffMarksAddedLines(f *testing.F) {
	addSeedDiffs(f)

	f.Fuzz(func(t *testing.T, raw []byte) {
		if hasLongGitHeader(raw) {
			t.Skip()
		}

		files, err := parse(raw)
		if err != nil || hasDuplicateNewNames(files) {
			t.Skip()
		}

		d := newDiff(files)

		if !isNewName(files, absentFile) && d.IsChanged(token.Position{Filename: absentFile, Line: 1}) {
			t.Fatalf("%s is not in the diff but IsChanged is true", absentFile)
		}

		for _, file := range files {
			if file.IsDelete {
				continue
			}

			assertOldNameUnchanged(t, d, files, file)

			added, last := addedLines(file)
			if last > maxCheckedLine {
				t.Skip()
			}

			for line := 1; line <= last+linesBeyondLastFragment; line++ {
				pos := token.Position{Filename: file.NewName, Line: line}
				if got := d.IsChanged(pos); got != added[line] {
					t.Fatalf("%s:%d: IsChanged = %v, added = %v", file.NewName, line, got, added[line])
				}
			}
		}
	})
}
