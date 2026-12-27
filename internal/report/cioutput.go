/*
 * Copyright 2022 The Gremlins Authors
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package report

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// writeCIOutput appends the results as key=value lines, the format of GitHub's
// $GITHUB_OUTPUT. The keys are a public contract for gremlins-action: add keys,
// never rename or remove one.
func (r *reportStatus) writeCIOutput() error {
	path := configuration.Get[string](configuration.UnleashCIOutputKey)
	if path == "" {
		return nil
	}
	lines, err := r.ciOutputLines()
	if err == nil {
		err = appendFile(path, lines)
	}
	if err != nil {
		return fmt.Errorf("impossible to write the --ci-output file: %w", err)
	}

	return nil
}

func (r *reportStatus) ciOutputLines() (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "test-efficacy=%.2f\n", r.tEfficacy)
	fmt.Fprintf(&b, "mutations-coverage=%.2f\n", r.mCovered)
	fmt.Fprintf(&b, "mutants-total=%d\n", r.total)
	fmt.Fprintf(&b, "mutants-killed=%d\n", r.counts[mutator.Killed])
	fmt.Fprintf(&b, "mutants-lived=%d\n", r.counts[mutator.Lived])
	fmt.Fprintf(&b, "mutants-not-covered=%d\n", r.counts[mutator.NotCovered])
	fmt.Fprintf(&b, "mutants-not-viable=%d\n", r.counts[mutator.NotViable])
	fmt.Fprintf(&b, "mutants-timed-out=%d\n", r.counts[mutator.TimedOut])
	fmt.Fprintf(&b, "mutants-run-timed-out=%d\n", r.counts[mutator.RunTimedOut])
	fmt.Fprintf(&b, "mutants-errored=%d\n", r.counts[mutator.Errored])
	fmt.Fprintf(&b, "mutants-flaky=%d\n", r.counts[mutator.Flaky])
	fmt.Fprintf(&b, "mutants-equivalent=%d\n", r.counts[mutator.Equivalent])
	fmt.Fprintf(&b, "mutants-skipped=%d\n", r.counts[mutator.Skipped])
	fmt.Fprintf(&b, "mutants-runnable=%d\n", r.counts[mutator.Runnable])
	outputs, err := Outputs()
	if err != nil {
		return "", err
	}
	if path := reportToRead(outputs); path != "" {
		fmt.Fprintf(&b, "report=%s\n", path)
	}

	return b.String(), nil
}

// reportToRead is the file a later CI step gets: the first of Gremlins' own
// formats, which say the most, or else the first of any. It is empty when no
// output is a file.
func reportToRead(outputs []Output) string {
	files := slices.DeleteFunc(slices.Clone(outputs), func(o Output) bool { return o.Path == Stdout })
	if len(files) == 0 {
		return ""
	}
	own := slices.IndexFunc(files, func(o Output) bool { return !o.showsOnlyMutants() })

	return files[max(own, 0)].Path
}

// appendFile appends, never truncates: a file such as $GITHUB_OUTPUT may
// already hold the lines of other steps.
func appendFile(path, content string) error {
	//nolint:gosec // output path is from configuration, not arbitrary user input
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)

	return errors.Join(err, f.Close())
}
