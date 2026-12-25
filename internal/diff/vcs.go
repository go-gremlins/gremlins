package diff

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// repo is the repository a diff is taken from: root is the nearest directory,
// walking up, that holds .jj or .git, and jj and git say which of the two.
type repo struct {
	root    string
	jj, git bool
}

func findRepo(dir string) (repo, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return repo{}, err
	}
	for d := abs; ; d = filepath.Dir(d) {
		r := repo{root: d, jj: isDir(filepath.Join(d, ".jj")), git: exists(filepath.Join(d, ".git"))}
		if r.jj || r.git {
			return r, nil
		}
		if filepath.Dir(d) == d {
			return repo{}, fmt.Errorf("--diff needs a git or jj repository, and there is none above %s", abs)
		}
	}
}

// RepoDir returns dir as a path from the root of the git or jj repository that
// holds it. A symbolic link stands for the directory it points to.
func RepoDir(dir string) (string, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	r, err := findRepo(dir)
	if err != nil {
		return "", err
	}

	return filepath.Rel(r.root, dir)
}

func isDir(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.IsDir()
}

// exists accepts a file too: a git worktree has a .git file, not a directory.
func exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

// repoDiff asks jj when the repository has .jj, as a jj user reads --diff as a
// revision; git otherwise, or when jj is missing from a colocated repository.
func repoDiff[T execCmd](cmdContext func(name string, args ...string) T, r repo, target, diffRef string) (Diff, error) {
	if !r.jj {
		return gitDiff(cmdContext, target, diffRef)
	}
	d, err := jjDiff(cmdContext, r, target, diffRef)
	if errors.Is(err, exec.ErrNotFound) {
		if r.git {
			return gitDiff(cmdContext, target, diffRef)
		}

		return nil, fmt.Errorf("%s is a jj repository, but jj is not on the PATH", r.root)
	}

	return d, err
}
