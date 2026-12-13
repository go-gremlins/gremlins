package diff

import (
	"fmt"
	"os"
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

func isDir(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.IsDir()
}

// exists accepts a file too: a git worktree has a .git file, not a directory.
func exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}
