package diff

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// New creates a new Diff by parsing git diff output using the default
// command executor.
func New(mod gomodule.GoModule) (Diff, error) {
	return NewWithCmd(exec.Command, mod)
}

type execCmd interface {
	CombinedOutput() ([]byte, error)
}

// NewWithCmd creates a new Diff by parsing git diff output using a
// custom command executor. This is useful for testing.
func NewWithCmd[T execCmd](cmdContext func(name string, args ...string) T, mod gomodule.GoModule) (Diff, error) {
	diffRef := configuration.Get[string](configuration.UnleashDiffRef)
	if diffRef == "" {
		return nil, nil
	}

	log.Infoln("Gathering files diff...")

	// Mutant positions are relative to the directory the engine walks, so the
	// diff has to be too.
	target := filepath.Join(mod.Root, mod.CallingDir)
	r, err := findRepo(target)
	if err != nil {
		return nil, err
	}

	d, err := repoDiff(cmdContext, r, target, diffRef)
	if err != nil {
		return nil, err
	}

	if len(d) == 0 {
		log.Infof("No changes against %s: no mutant will be tested.\n", diffRef)
	}

	return d, nil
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

func gitDiff[T execCmd](cmdContext func(name string, args ...string) T, target, diffRef string) (Diff, error) {
	// -C runs git in the target and --relative emits paths from it.
	cmd := cmdContext("git", "-C", target, "diff", "--relative", "--merge-base", diffRef)

	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("an error occured while calling git diff: %w\n\n%s", err, out)
	}

	files, _, err := gitdiff.Parse(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("an error occured while parsing diff: %w", err)
	}

	d := newDiff(files)

	// git diff leaves out files git does not track yet; all of such a file is new.
	untracked, err := cmdContext("git", "-C", target, "ls-files", "-z", "--others", "--exclude-standard").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("an error occured while calling git ls-files: %w\n\n%s", err, untracked)
	}
	for _, name := range strings.Split(string(untracked), "\x00") {
		if name != "" {
			d[FileName(name)] = []Change{{StartLine: 1, EndLine: math.MaxInt}}
		}
	}

	return d, nil
}
