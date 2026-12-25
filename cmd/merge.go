/*
 * Copyright 2026 The Gremlins Authors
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

package cmd

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/MakeNowJust/heredoc"
	"github.com/spf13/cobra"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/report"
)

const mergeName = "merge"

// mergeOutput is where the merged report goes. The flags are not bound to the
// configuration, which already binds those of unleash to the same keys.
type mergeOutput struct {
	ciOutput string
	outputs  []string
}

func newMergeCmd() *cobra.Command {
	var out mergeOutput
	cmd := &cobra.Command{
		Use:   mergeName + " <report>...",
		Args:  cobra.MinimumNArgs(1),
		Short: "Merge the reports of a run split with --shard",
		Long: heredoc.Doc(`
			Merges the JSON or JSON Lines reports of every shard of a run split with
			'gremlins unleash --shard' and judges the whole run: it prints the mutants and
			the scores, checks the thresholds and --fail-on the shards were given, and exits
			with the code the unsplit run would have. It needs only the reports, not the code.

			It exits 1 without a result when a shard is missing or given twice, when a
			shard's unmutated tests failed, when the reports are not of the same run, or when
			SARIF is asked for and a shard's report lacks the result of a LIVED mutant. The
			other codes are those of 'gremlins unleash --help'.
		`),
		RunE: func(_ *cobra.Command, args []string) error { return runMerge(args, out) },
	}
	fs := cmd.Flags()
	fs.StringArrayVarP(&out.outputs, paramOutput, "o", nil, "write the merged report to this file, or to standard output with -; repeat the flag for several; type=file names the format, allowed types - 'json', 'jsonl', 'sarif'")
	fs.StringVar(&out.ciOutput, paramCIOutput, "", "append the results as key=value lines to this file")

	return cmd
}

func runMerge(paths []string, out mergeOutput) error {
	configuration.Set(configuration.UnleashOutputKey, out.outputs)
	configuration.Set(configuration.UnleashCIOutputKey, out.ciOutput)
	outputs, err := report.Outputs()
	if err != nil {
		return err
	}
	reserveStdout(outputs)
	// Before any other check that can fail, so no failure leaves an old report.
	if err := keepInputs(paths, outputs); err != nil {
		return err
	}
	if _, err := clearOutputs(); err != nil {
		return err
	}
	if err := report.CheckMergeFormat(outputs); err != nil {
		return err
	}
	if err := resolveCIOutput(); err != nil {
		return err
	}
	results, settings, err := report.Merge(paths, outputs)
	if err != nil {
		return err
	}
	// The run is judged by the settings its shards had, wherever this runs.
	for _, k := range []string{
		configuration.GremlinsSilentKey,
		configuration.UnleashOutputKey,
		configuration.UnleashCIOutputKey,
	} {
		settings[k] = configuration.Get[any](k)
	}
	settings[configuration.UnleashShardKey] = ""
	configuration.Replace(settings)

	stream := report.NewStream(outputs)
	defer func() { _ = stream.Close() }()
	results.Stream = stream
	logger := report.NewLogger()
	for _, m := range results.Mutants {
		logger.Mutant(m)
		stream.Mutant(m)
	}

	return report.Do(results)
}

// keepInputs refuses an --output that is one of the reports to merge, which
// would be removed before it is read. A glob can pick up an earlier merge. The
// other outputs are removed, since the refused merge will not replace them.
func keepInputs(paths []string, outputs []report.Output) error {
	var refused error
	var others []string
	for _, o := range outputs {
		if isInput(paths, o.Path) {
			refused = errors.Join(refused, fmt.Errorf("--%s %s is also one of the reports to merge", paramOutput, o.Path))
		} else if o.Path != report.Stdout {
			others = append(others, o.Path)
		}
	}
	if refused == nil {
		return nil
	}
	for _, path := range others {
		refused = errors.Join(refused, clearOutputFile(path))
	}

	return refused
}

func isInput(paths []string, output string) bool {
	// A file that is not there is the same as no other.
	target, _ := os.Stat(output)

	return slices.ContainsFunc(paths, func(p string) bool {
		info, _ := os.Stat(p)

		return os.SameFile(info, target)
	})
}
