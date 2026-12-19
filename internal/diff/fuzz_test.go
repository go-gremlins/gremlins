package diff

import (
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

// maxCheckedLine bounds the exhaustive per-line check: a fuzzed hunk header can
// claim a start near 2^32, which would hang the worker without testing anything new.
// It limits only the oracle's own loop; no real file comes near it.
const maxCheckedLine = 100_000

// linesBeyondLastFragment checks that lines past the last hunk are unmarked.
const linesBeyondLastFragment = 3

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
// by new name, so two files sharing one (all deletions share "") collide.
func hasDuplicateNewNames(files []*gitdiff.File) bool {
	seen := map[string]bool{}
	for _, file := range files {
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

func FuzzDiffMarksAddedLines(f *testing.F) {
	addSeedDiffs(f)

	f.Fuzz(func(t *testing.T, raw []byte) {
		files, err := parse(raw)
		if err != nil || hasDuplicateNewNames(files) {
			t.Skip()
		}

		d := newDiff(files)

		for _, file := range files {
			if file.IsDelete {
				continue
			}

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
