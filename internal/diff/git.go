package diff

import (
	"fmt"
	"math"
	"strings"
)

func gitDiff[T execCmd](cmdContext func(name string, args ...string) T, target, diffRef string) (Diff, error) {
	// -C runs git in the target and --relative emits paths from it.
	cmd := cmdContext("git", "-C", target, "diff", "--relative", "--merge-base", diffRef)

	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("an error occured while calling git diff: %w\n\n%s", err, out)
	}

	files, err := parse(out)
	if err != nil {
		return nil, err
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
