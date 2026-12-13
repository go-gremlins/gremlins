package diff

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"

	"github.com/bluekeyes/go-gitdiff/gitdiff"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// New returns the lines changed since the --diff base, taken from jj when the
// nearest repository above the module has .jj and from git otherwise. It
// returns nil when no base is set, and an error outside any repository.
func New(mod gomodule.GoModule) (Diff, error) {
	return NewWithCmd(exec.Command, mod)
}

type execCmd interface {
	CombinedOutput() ([]byte, error)
}

// NewWithCmd is New with a custom command executor. This is useful for testing.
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

// parse reads Git-format diff output, which both git and jj produce.
func parse(out []byte) ([]*gitdiff.File, error) {
	files, _, err := gitdiff.Parse(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("an error occurred while parsing diff: %w", err)
	}

	return files, nil
}
