// Package diff parses git or jj diff output to identify changed lines for incremental mutation testing.
package diff

import (
	"go/token"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

// FileName represents a file path in a diff.
type FileName string

// Change represents a contiguous range of changed lines in a file.
type Change struct {
	StartLine int
	EndLine   int
}

// Diff maps file names to their list of changes.
type Diff map[FileName][]Change

func newDiff(files []*gitdiff.File) Diff {
	result := map[FileName][]Change{}

	for _, file := range files {
		name, changes := newChanges(file)

		// The old name of a file that is gone from there, unless another
		// file took its place.
		if old := FileName(file.OldName); file.IsDelete || file.IsRename {
			if _, ok := result[old]; !ok {
				result[old] = nil
			}
		}
		if file.IsDelete {
			continue
		}
		result[name] = changes
	}

	return result
}

func newChanges(file *gitdiff.File) (FileName, []Change) {
	var changes []Change

	for _, fragment := range file.TextFragments {
		if fragment.LinesAdded == 0 {
			continue
		}

		newLine := fragment.NewPosition
		var current *Change

		for _, line := range fragment.Lines {
			switch line.Op {
			case gitdiff.OpAdd:
				if current == nil {
					current = &Change{StartLine: int(newLine), EndLine: int(newLine)}
				} else {
					current.EndLine = int(newLine)
				}
				newLine++
			case gitdiff.OpContext:
				if current != nil {
					changes = append(changes, *current)
					current = nil
				}
				newLine++
			case gitdiff.OpDelete:
				// Deleted lines don't exist in the new file and don't close
				// an open run: they can sit between two adds that together
				// form one replacement region.
			}
		}

		if current != nil {
			changes = append(changes, *current)
		}
	}

	return FileName(file.NewName), changes
}

// ChangedGoFiles returns the sorted names of the non-test Go files with at
// least one added or changed line: the files a run can mutate.
func (d Diff) ChangedGoFiles() []string {
	var names []string
	for name, changes := range d {
		n := string(name)
		if len(changes) > 0 && filepath.Ext(n) == ".go" && !strings.HasSuffix(n, "_test.go") {
			names = append(names, n)
		}
	}
	slices.Sort(names)

	return names
}

// TouchedGoFiles returns the sorted names of every Go file in the diff: those
// of ChangedGoFiles, tests, and files that only lost lines or are gone.
func (d Diff) TouchedGoFiles() []string {
	var names []string
	for name := range d {
		if filepath.Ext(string(name)) == ".go" {
			names = append(names, string(name))
		}
	}
	slices.Sort(names)

	return names
}

// IsChanged returns true if the given position is within a changed region.
// A nil Diff means no diff was requested and returns true for all positions;
// an empty one means nothing changed and returns false.
func (d Diff) IsChanged(pos token.Position) bool {
	return d.AnyChanged(pos, pos.Line)
}

// AnyChanged is IsChanged for any of the lines from pos to the line last.
func (d Diff) AnyChanged(pos token.Position, last int) bool {
	if d == nil {
		return true
	}

	fileDiff := d[FileName(pos.Filename)]

	for _, change := range fileDiff {
		if last >= change.StartLine && pos.Line <= change.EndLine {
			return true
		}
	}

	return false
}
