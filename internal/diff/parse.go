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
	// diff has to be too: -C runs git there and --relative emits paths from it.
	target := filepath.Join(mod.Root, mod.CallingDir)
	cmd := cmdContext("git", "-C", target, "diff", "--relative", "--merge-base", diffRef)

	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("an error occured while calling git diff: %w\n\n%s", err, out)
	}

	files, _, err := gitdiff.Parse(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("an error occured while parsing diff: %w", err)
	}

	if len(files) == 0 {
		log.Infof("No changes against %s: no mutant will be tested.\n", diffRef)
	}

	return newDiff(files), nil
}
