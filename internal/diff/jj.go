package diff

import (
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
		if len(f.NewName) < len(prefix) || !strings.EqualFold(f.NewName[:len(prefix)], prefix) { //nomutant:conditionals-boundary a path as long as the prefix would end in "/", never a file
			continue
		}
		spelled := f.NewName[:len(prefix)]
		if got, err := os.Stat(filepath.Join(root, filepath.FromSlash(spelled))); err == nil && os.SameFile(got, want) {
			return spelled
		}
	}

	return prefix
}

func underPrefix(files []*gitdiff.File, prefix string) []*gitdiff.File {
	if prefix == "" {
		return files
	}
	var kept []*gitdiff.File
	for _, f := range files {
		if name, ok := strings.CutPrefix(f.NewName, prefix); ok {
			f.NewName = name
			kept = append(kept, f)
		}
	}

	return kept
}
