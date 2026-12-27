package diff

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

// jjDiff reads diffRef as a jj revision. jj tracks new files on its own, so
// unlike git no step lists the untracked ones.
func jjDiff[T execCmd](cmdContext func(name string, args ...string) T, r repo, target, diffRef string) (Diff, error) {
	// CombinedOutput mixes stderr in: --quiet drops jj's notices, and the
	// warnings it still prints come before the diff, where gitdiff skips them.
	out, err := cmdContext("jj", "-R", r.root, "--quiet", "--color", "never",
		"diff", "--git", "--from", "fork_point("+diffRef+" | @)", "--to", "@").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("an error occurred while calling jj diff: %w\n\n%s\n--diff is read as a jj revision in a jj repository: write main@origin for origin/main, or a revset such as trunk()", err, out)
	}

	files, err := parse(out)
	if err != nil {
		return nil, err
	}

	prefix, err := modulePrefix(r.root, target)
	if err != nil {
		return nil, err
	}
	prefix = spelledByJJ(files, r.root, target, prefix)

	return newDiff(underPrefix(files, prefix)), nil
}

// modulePrefix is target as jj names it: jj prints paths from the repository
// root, and it has no --relative like git's.
func modulePrefix(root, target string) (string, error) {
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", err
	}
	if rel == "." {
		return "", nil
	}

	return filepath.ToSlash(rel) + "/", nil
}

// spelledByJJ returns prefix in the letter case jj prints it. A case-insensitive
// file system lets the module be entered as MOD while jj prints mod; the
// SameFile check keeps a sibling Mod on a case-sensitive one out.
func spelledByJJ(files []*gitdiff.File, root, target, prefix string) string {
	want, err := os.Stat(target)
	if err != nil {
		return prefix
	}
	for _, f := range files {
		name := cmp.Or(f.NewName, f.OldName)
		if len(name) < len(prefix) || !strings.EqualFold(name[:len(prefix)], prefix) { //nomutant:conditionals-boundary a path as long as the prefix would end in "/", never a file
			continue
		}
		spelled := name[:len(prefix)]
		if got, err := os.Stat(filepath.Join(root, filepath.FromSlash(spelled))); err == nil && os.SameFile(got, want) {
			return spelled
		}
	}

	return prefix
}

// underPrefix keeps the files under prefix, named from there, as git's
// --relative does: one moved out of it is gone, and one moved in is new.
func underPrefix(files []*gitdiff.File, prefix string) []*gitdiff.File {
	if prefix == "" {
		return files
	}
	var kept []*gitdiff.File
	for _, f := range files {
		oldName, had := strings.CutPrefix(f.OldName, prefix)
		newName, has := strings.CutPrefix(f.NewName, prefix)
		gone := had && !has && (f.IsDelete || f.IsRename)
		if !has && !gone {
			continue
		}
		f.OldName, f.NewName = oldName, newName
		f.IsRename = f.IsRename && had && has
		f.IsDelete = gone
		kept = append(kept, f)
	}

	return kept
}
