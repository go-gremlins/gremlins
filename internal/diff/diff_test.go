package diff

import (
	"go/token"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

func TestDiff_IsChanged(t *testing.T) {
	tests := []struct {
		name string
		d    Diff
		pos  token.Position
		want bool
	}{
		{
			name: "must be changed on nil Diff",
			d:    nil,
			pos:  token.Position{},
			want: true,
		},
		{
			name: "must be unchanged on empty Diff",
			d:    map[FileName][]Change{},
			pos:  token.Position{},
			want: false,
		},
		{
			name: "must be changed if in range",
			d: map[FileName][]Change{
				"test": {{StartLine: 21, EndLine: 21}},
			},
			pos:  token.Position{Filename: "test", Line: 21},
			want: true,
		},
		{
			name: "must be unchanged if outside range",
			d: map[FileName][]Change{
				"test": {{StartLine: 21, EndLine: 21}},
			},
			pos:  token.Position{Filename: "test", Line: 22},
			want: false,
		},
		{
			name: "must be unchanged if no such file",
			d: map[FileName][]Change{
				"test": {{StartLine: 21, EndLine: 21}},
			},
			pos:  token.Position{Filename: "test1", Line: 21},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.d.IsChanged(tt.pos)
			if got != tt.want {
				t.Errorf("IsChanged() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDiffAnyChanged(t *testing.T) {
	d := Diff{"test": {{StartLine: 10, EndLine: 12}, {StartLine: 20, EndLine: 20}}}
	for name, tc := range map[string]struct {
		file        string
		first, last int
		want        bool
	}{
		"ends before":           {"test", 7, 9, false},
		"ends at the start":     {"test", 7, 10, true},
		"inside":                {"test", 11, 11, true},
		"around":                {"test", 9, 13, true},
		"starts at the end":     {"test", 12, 15, true},
		"between two":           {"test", 13, 19, false},
		"reaches the second":    {"test", 13, 20, true},
		"starts after":          {"test", 21, 25, false},
		"in a file not changed": {"other", 7, 25, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := d.AnyChanged(token.Position{Filename: tc.file, Line: tc.first}, tc.last); got != tc.want {
				t.Errorf("AnyChanged() = %v, want %v", got, tc.want)
			}
		})
	}
	if !Diff(nil).AnyChanged(token.Position{Filename: "test", Line: 1}, 2) {
		t.Error("without a diff every line counts as changed")
	}
}

func Test_newDiff(t *testing.T) {
	fragments := []*gitdiff.TextFragment{fragment(21, 1)}

	files := []*gitdiff.File{
		{
			NewName:       "test1",
			TextFragments: fragments,
		},
		{
			NewName:       "test2",
			TextFragments: fragments,
		},
	}

	expected := Diff{
		"test1": {{StartLine: 25, EndLine: 25}},
		"test2": {{StartLine: 25, EndLine: 25}},
	}

	result := newDiff(files)
	if !reflect.DeepEqual(result, expected) {
		t.Log("want", expected)
		t.Log("got", result)
		t.Fatalf("unexpected newDiff result")
	}
}

// A file that is gone keeps its old name, with no lines, for its package's tests.
func Test_newDiff_FilesThatAreGone(t *testing.T) {
	added := []*gitdiff.TextFragment{fragment(21, 1)}
	line := []Change{{StartLine: 25, EndLine: 25}}

	got := newDiff([]*gitdiff.File{
		{OldName: "a/deleted.go", IsDelete: true},
		{OldName: "a/moved.go", NewName: "b/moved.go", IsRename: true, TextFragments: added},
		{NewName: "a/taken.go", TextFragments: added},
		{OldName: "a/taken.go", NewName: "b/taken.go", IsRename: true},
		{OldName: "a/copied.go", NewName: "b/copied.go", IsCopy: true},
	})

	want := Diff{
		"a/deleted.go": nil, "a/moved.go": nil, "b/moved.go": line,
		"a/taken.go": line, "b/taken.go": nil, "b/copied.go": nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("newDiff() = %v, want %v", got, want)
	}
}

func Test_underPrefix(t *testing.T) {
	got := newDiff(underPrefix([]*gitdiff.File{
		{OldName: "mod/deleted.go", IsDelete: true},
		{OldName: "mod/out.go", NewName: "other/out.go", IsRename: true},
		{OldName: "other/in.go", NewName: "mod/in.go", IsRename: true},
		{OldName: "mod/old.go", NewName: "mod/new.go", IsRename: true},
		{OldName: "mod/copied.go", NewName: "other/copied.go", IsCopy: true},
		{OldName: "other/x.go", NewName: "other/x.go"},
	}, "mod/"))

	want := Diff{"deleted.go": nil, "out.go": nil, "in.go": nil, "old.go": nil, "new.go": nil}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("underPrefix() = %v, want %v", got, want)
	}
}

func Test_newChanges(t *testing.T) {
	fragments := []*gitdiff.TextFragment{
		fragment(0, 1),
		fragment(10, 0),
		fragment(21, 2),
		fragment(44, 4),
		fragment(231, 201),
		multiRunFragment(600,
			lineSegment{gitdiff.OpContext, 4},
			lineSegment{gitdiff.OpDelete, 2},
			lineSegment{gitdiff.OpAdd, 2},
			lineSegment{gitdiff.OpContext, 3},
			lineSegment{gitdiff.OpDelete, 2},
			lineSegment{gitdiff.OpAdd, 3},
			lineSegment{gitdiff.OpContext, 4},
		),
	}
	file := &gitdiff.File{
		NewName:       "test",
		TextFragments: fragments,
	}

	expect := []Change{
		{StartLine: 4, EndLine: 4},
		{StartLine: 25, EndLine: 26},
		{StartLine: 48, EndLine: 51},
		{StartLine: 235, EndLine: 435},
		{StartLine: 604, EndLine: 605},
		{StartLine: 609, EndLine: 611},
	}

	name, changes := newChanges(file)

	if name != "test" {
		t.Fatalf("name %s unexpected", name)
	}
	if !reflect.DeepEqual(changes, expect) {
		t.Log("want", expect)
		t.Log("got", changes)
		t.Fatalf("unexpected newChanges result")
	}
}

// lineSegment describes a run of lines sharing the same diff operation,
// used to build fragments with more than one added-line run.
type lineSegment struct {
	op    gitdiff.LineOp
	count int
}

// multiRunFragment builds a fragment from an arbitrary ordered sequence of
// context/delete/add segments, unlike fragment which always places a single
// delete run immediately before a single add run. It reproduces hunks where
// git's context radius merges two separate, non-contiguous edits into one
// fragment.
func multiRunFragment(startLine int, segments ...lineSegment) *gitdiff.TextFragment {
	var lines []gitdiff.Line

	var added, deleted int64

	for _, seg := range segments {
		lines = append(lines, opLines(seg.op, seg.count)...)

		switch seg.op {
		case gitdiff.OpAdd:
			added += int64(seg.count)
		case gitdiff.OpDelete:
			deleted += int64(seg.count)
		case gitdiff.OpContext:
		}
	}

	var leadingContext, trailingContext int64
	if len(segments) > 0 && segments[0].op == gitdiff.OpContext {
		leadingContext = int64(segments[0].count)
	}

	if len(segments) > 0 && segments[len(segments)-1].op == gitdiff.OpContext {
		trailingContext = int64(segments[len(segments)-1].count)
	}

	line := int64(startLine)

	return &gitdiff.TextFragment{
		OldLines:        line - 1,
		NewPosition:     line,
		LinesAdded:      added,
		LinesDeleted:    deleted,
		LeadingContext:  leadingContext,
		TrailingContext: trailingContext,
		Lines:           lines,
	}
}

func fragment(startLine, adds int) *gitdiff.TextFragment {
	const contexts = 4

	var lines []gitdiff.Line

	lines = append(lines, opLines(gitdiff.OpContext, contexts)...)
	lines = append(lines, opLines(gitdiff.OpDelete, adds)...)
	lines = append(lines, opLines(gitdiff.OpAdd, adds)...)
	lines = append(lines, opLines(gitdiff.OpContext, contexts)...)

	line := int64(startLine)
	added := int64(adds)

	return &gitdiff.TextFragment{
		OldLines:        line - 1,
		NewPosition:     line,
		LinesAdded:      added,
		LinesDeleted:    added,
		LeadingContext:  contexts,
		TrailingContext: contexts,
		Lines:           lines,
	}
}

func opLines(op gitdiff.LineOp, count int) []gitdiff.Line {
	result := make([]gitdiff.Line, count)

	for i := 0; i < count; i++ {
		result[i] = gitdiff.Line{Op: op, Line: "test"}
	}

	return result
}

// Real `git diff` output: lines 4 and 5 are added and line 7 is modified, all
// in one fragment, so line 6 between them is context.
func TestNewDiff_RealGitDiffWithTwoAddedBlocks(t *testing.T) {
	const patch = `diff --git a/x.go b/x.go
index 1986b66..840352b 100644
--- a/x.go
+++ b/x.go
@@ -1,6 +1,8 @@
 ctxA
 ctxB
 ctxC
+added1
+added2
 ctxD
-old line
+new line
 ctxE
`

	files, _, err := gitdiff.Parse(strings.NewReader(patch))
	if err != nil {
		t.Fatalf("parse patch: %v", err)
	}

	got := newDiff(files)

	for _, tc := range []struct {
		line int
		want bool
	}{
		{3, false},
		{4, true},
		{5, true},
		{6, false},
		{7, true},
		{8, false},
	} {
		if changed := got.IsChanged(token.Position{Filename: "x.go", Line: tc.line}); changed != tc.want {
			t.Errorf("IsChanged(line %d) = %v, want %v", tc.line, changed, tc.want)
		}
	}
}

func TestDiff_ChangedGoFiles(t *testing.T) {
	changed := []Change{{StartLine: 1, EndLine: 2}}
	d := Diff{
		"b.go":         changed,
		"a.go":         changed,
		"removed.go":   nil,
		"a_test.go":    changed,
		"README.md":    changed,
		"pkg/main.go":  changed,
		"pkg/notes.md": nil,
	}

	got := d.ChangedGoFiles()

	if want := []string{"a.go", "b.go", "pkg/main.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ChangedGoFiles() = %q, want %q", got, want)
	}
	if got, want := d.TouchedGoFiles(), []string{"a.go", "a_test.go", "b.go", "pkg/main.go", "removed.go"}; !reflect.DeepEqual(got, want) {
		t.Errorf("TouchedGoFiles() = %q, want %q", got, want)
	}
}

// Git lists a symlink turned into a regular file as a deletion followed by a
// new file under the same name, so the deletion must not wipe the new lines.
func TestNewDiff_TypeChangeMarksTheNewFilesLines(t *testing.T) {
	const name, newFileLines = "link.md", 3

	raw, err := os.ReadFile("testdata/typechange.diff")
	if err != nil {
		t.Fatal(err)
	}
	files, err := parse(raw)
	if err != nil {
		t.Fatal(err)
	}

	d := newDiff(files)

	for line := 1; line <= newFileLines; line++ {
		if !d.IsChanged(token.Position{Filename: name, Line: line}) {
			t.Errorf("line %d of the new file must be changed", line)
		}
	}
	if d.IsChanged(token.Position{Filename: name, Line: newFileLines + 1}) {
		t.Error("the line past the end of the new file must not be changed")
	}
}
