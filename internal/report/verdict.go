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
	"slices"
	"strings"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

// judge logs the findings and returns the run's verdict: nil when it passes.
func (r *reportStatus) judge() error {
	if r.results.WalkErr != nil {
		return fmt.Errorf("could not read the module, so nothing was tested: %w", r.results.WalkErr)
	}
	if len(r.results.DiffUnmatched) > 0 {
		log.Errorf("\nThe diff changed Go files, but none of them is in the run: %s\n", strings.Join(r.results.DiffUnmatched, ", "))

		return execution.NewExitErr(execution.DiffMatchedNoFile)
	}
	if len(r.results.Mutants) == 0 {
		log.Infoln("\nNo mutants in scope: nothing was tested.")

		return nil
	}
	r.reportFindings()
	if !r.isDryRun() && r.tested() == 0 {
		log.Infoln("No mutant was tested.")
	}

	if s := r.results.Shard; s.Split() {
		if !r.isDryRun() {
			log.Infof("Shard %s: 'gremlins merge' checks the thresholds and --fail-on over every shard's report\n", s)
		}

		return nil
	}

	return r.assess(r.results)
}

// setVerdict leaves a shard that did its part without a verdict: whoever reads
// only that would take it for a pass of the run.
func (r *reportStatus) setVerdict(exitErr *execution.ExitError) {
	if r.results.Shard.Split() && exitErr == nil {
		return
	}
	r.verdict = &internal.Verdict{Pass: exitErr == nil, Tested: r.tested(), MatchedFiles: r.matchedFiles()}
	if exitErr != nil {
		r.verdict.ExitCode = exitErr.ExitCode()
		r.verdict.Reasons = []string{exitErr.Error()}
	}
}

func (r *reportStatus) assess(results Results) error {
	if r.isDryRun() {
		return nil
	}
	if r.covered() == 0 && r.tested() > 0 {
		return execution.NewExitErr(execution.NoVerdict)
	}

	// No killed or lived mutant leaves no efficacy to score; NOT COVERED and
	// EQUIVALENT mutants still score mutant coverage.
	scored := r.counts[mutator.Killed]+r.counts[mutator.Lived] > 0
	et, ct, err := runThresholds()
	if err != nil {
		return err
	}
	floors, err := packageFloors()
	if err != nil {
		return err
	}
	minimum, err := minMutants()
	if err != nil {
		return err
	}
	misses := assessPackages(scorePackages(results.Mutants, floors), et, ct, minimum)
	for _, m := range misses {
		log.Errorln(m.line)
	}
	if (scored && r.tEfficacy < et) || slices.ContainsFunc(misses, func(m packageMiss) bool { return m.efficacy }) {
		return execution.NewExitErr(execution.EfficacyThreshold)
	}
	if (r.covered()+r.counts[mutator.NotCovered] > 0 && r.mCovered < ct) || len(misses) > 0 {
		return execution.NewExitErr(execution.MutantCoverageThreshold)
	}
	failOn, err := FailOnStatuses()
	if err != nil {
		return err
	}
	for _, st := range failOn {
		if r.count(st) > 0 {
			return execution.NewExitErr(execution.FailOnStatus)
		}
	}

	return nil
}

// failOnValues are the statuses --fail-on accepts, by name.
var failOnValues = map[string]mutator.Status{
	"timed-out": mutator.TimedOut,
	"errored":   mutator.Errored,
	"flaky":     mutator.Flaky,
}

// FailOnStatuses returns the statuses listed in --fail-on, which fail the run
// when any mutant ends in one of them.
func FailOnStatuses() ([]mutator.Status, error) {
	var out []mutator.Status
	for _, v := range strings.Split(configuration.Get[string](configuration.UnleashFailOnKey), ",") {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		st, ok := failOnValues[v]
		if !ok {
			return nil, fmt.Errorf("--fail-on: unknown status %q, want timed-out, errored or flaky", v)
		}
		out = append(out, st)
	}

	return out, nil
}

// count counts the mutants --fail-on means by st: its timed-out covers both
// kinds of timeout.
func (r *reportStatus) count(st mutator.Status) int {
	if st == mutator.TimedOut {
		return r.counts[mutator.TimedOut] + r.counts[mutator.RunTimedOut]
	}

	return r.counts[st]
}

// mutantVerdicts are the exit codes of a --mutant run, most urgent first: a
// run with no verdict comes before a mutant that needs a test.
var mutantVerdicts = []struct {
	status mutator.Status
	exit   execution.ErrorType
}{
	{mutator.Errored, execution.MutantErrored},
	{mutator.Flaky, execution.MutantFlaky},
	{mutator.TimedOut, execution.MutantTimedOut},
	{mutator.RunTimedOut, execution.MutantTimedOut},
	{mutator.NotViable, execution.MutantNotViable},
	{mutator.Skipped, execution.MutantSkipped},
	{mutator.NotCovered, execution.MutantNotCovered},
	{mutator.Lived, execution.MutantLived},
	{mutator.Equivalent, execution.MutantEquivalent},
}

// mutantVerdict passes a --mutant run only when every mutant was killed, and
// otherwise exits with the code of the most urgent status.
func mutantVerdict(statuses []mutator.Status) error {
	if len(statuses) == 0 {
		return errors.New("no mutant was tested")
	}
	for _, v := range mutantVerdicts {
		if slices.Contains(statuses, v.status) {
			return execution.NewExitErr(v.exit)
		}
	}

	return nil
}
