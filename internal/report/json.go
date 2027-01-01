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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

// outputMutation is m as the JSON reports write it.
func outputMutation(m mutator.Mutator) internal.Mutation {
	if r, ok := m.(reportedMutant); ok {
		return r.mutation
	}
	original, mutated := changedLines(m)

	return internal.Mutation{
		ID:        m.ID(),
		Package:   m.Pkg(),
		Function:  m.Function(),
		Line:      m.Position().Line,
		Column:    m.Position().Column,
		EndLine:   m.EndPosition().Line,
		EndColumn: m.EndPosition().Column,
		Type:      m.Type().String(),
		Status:    m.Status().String(),
		Original:  original,
		Mutated:   mutated,
		TestsRun:  m.TestsRun(),
		KilledBy:  m.KilledBy(),
		Retried:   m.Retried(),

		Reason:         string(m.Outcome().Reason),
		ReasonDetail:   m.Outcome().Detail,
		Elapsed:        m.Outcome().Elapsed.Seconds(),
		TimeoutUsed:    m.Outcome().Timeout.Seconds(),
		CoverageReason: m.CoverageReason(),
	}
}

func (r *reportStatus) outputDiff() *internal.Diff {
	if r.results.DiffBase == "" {
		return nil
	}
	d := &internal.Diff{Base: r.results.DiffBase, Files: []internal.DiffFile{}}
	for _, f := range r.results.DiffFiles {
		changes := make([]internal.LineRange, 0, len(f.Changes))
		for _, c := range f.Changes {
			changes = append(changes, internal.LineRange{StartLine: c[0], EndLine: c[1]})
		}
		d.Files = append(d.Files, internal.DiffFile{Filename: f.Name, Changes: changes, Walked: f.Walked})
	}

	return d
}

func (r *reportStatus) outputTestMap() *internal.TestMap {
	tm := r.results.TestMap
	if tm == nil {
		return nil
	}

	return &internal.TestMap{Tests: tm.Tests, Mapped: tm.Mapped, Reused: tm.Reused}
}

func (r *reportStatus) outputShard() *internal.Shard {
	s := r.results.Shard
	if !s.Split() {
		return nil
	}

	dir := r.sarifDir()
	survivors := map[string]any{}
	for _, m := range r.results.Mutants {
		if m.Status() == mutator.Lived {
			survivors[m.ID()] = sarifResult(dir, m)
		}
	}

	return &internal.Shard{Index: s.Index, Count: s.Count, Digest: r.results.Digest, SARIF: survivors}
}

// Stdout is the --output file that stands for standard output.
const Stdout = "-"

// stdout is where an --output of Stdout goes.
var stdout io.Writer = os.Stdout

// fileReport writes every --output. One that can't be written doesn't cost the
// others, since the mutants have already run.
func (r *reportStatus) fileReport() error {
	outputs, err := Outputs()
	if err != nil {
		return err
	}
	var errs []error
	if r.results.Stream != nil {
		errs = append(errs, r.results.Stream.finish(r.outputResult()))
	}
	testedNothing := r.results.BaselineFailed != "" || len(r.results.DiffUnmatched) > 0
	for _, o := range outputs {
		if o.Format == formatJSONL || testedNothing && o.showsOnlyMutants() {
			continue
		}
		errs = append(errs, o.write(r.render(o.Format)))
	}

	return errors.Join(errs...)
}

func (o Output) write(data []byte) error {
	if o.Path == Stdout {
		if _, err := fmt.Fprintln(stdout, string(data)); err != nil {
			return fmt.Errorf("impossible to write the report to stdout: %w", err)
		}

		return nil
	}
	// The mode is the one os.Create uses.
	//nolint:gosec // output path is from configuration, not arbitrary user input
	if err := os.WriteFile(o.Path, data, 0o666); err != nil {
		return fmt.Errorf("impossible to write the --output file: %w", err)
	}

	return nil
}

// render is the whole report in format.
func (r *reportStatus) render(format string) []byte {
	var data []byte
	switch format {
	case formatElements:
		data, _ = json.Marshal(r.elementsReport())
	case formatHTML:
		data = r.htmlReport()
	case formatSARIF:
		data, _ = json.Marshal(r.sarifReport())
	default:
		data, _ = json.Marshal(r.outputResult())
	}

	return data
}

func (r *reportStatus) outputResult() internal.OutputResult {
	baseline := r.outputBaseline()
	files := make([]internal.OutputFile, 0, len(r.files))
	for fName, mutations := range r.files {
		of := internal.OutputFile{Filename: fName}
		of.Mutations = append(of.Mutations, mutations...)
		files = append(files, of)
	}

	return internal.OutputResult{
		SchemaVersion:      internal.SchemaVersion,
		Verdict:            r.verdict,
		Diff:               r.outputDiff(),
		TestMap:            r.outputTestMap(),
		Config:             r.effectiveConfig(),
		Environment:        r.results.Environment,
		Timeout:            r.results.Timeout.Seconds(),
		GoModule:           r.module,
		TestEfficacy:       r.tEfficacy,
		MutationsCoverage:  r.mCovered,
		MutantsTotal:       r.total,
		MutantsKilled:      r.counts[mutator.Killed],
		MutantsLived:       r.counts[mutator.Lived],
		MutantsNotViable:   r.counts[mutator.NotViable],
		MutantsNotCovered:  r.counts[mutator.NotCovered],
		MutantsTimedOut:    r.counts[mutator.TimedOut],
		MutantsRunTimedOut: r.counts[mutator.RunTimedOut],
		MutantsErrored:     r.counts[mutator.Errored],
		MutantsFlaky:       r.counts[mutator.Flaky],
		MutantsEquivalent:  r.counts[mutator.Equivalent],
		MutantsSkipped:     r.counts[mutator.Skipped],
		MutantsRunnable:    r.counts[mutator.Runnable],
		ElapsedTime:        r.elapsed.Duration().Seconds(),
		MutatorStatistics:  r.outputMutatorStatistics(),
		BaselineVerified:   baseline.Status == internal.BaselinePassed,
		Baseline:           baseline,
		PackageTimeouts:    r.outputPackageTimeouts(),
		Shard:              r.outputShard(),
		Files:              files,
	}
}

func (r *reportStatus) outputMutatorStatistics() internal.MutatorType {
	return internal.MutatorType{
		ArithmeticBase:           r.typeCounts[mutator.ArithmeticBase],
		ConditionalsNegation:     r.typeCounts[mutator.ConditionalsNegation],
		ConditionalsBoundary:     r.typeCounts[mutator.ConditionalsBoundary],
		IncrementDecrement:       r.typeCounts[mutator.IncrementDecrement],
		InvertAssignments:        r.typeCounts[mutator.InvertAssignments],
		InvertBitwise:            r.typeCounts[mutator.InvertBitwise],
		InvertBitwiseAssignments: r.typeCounts[mutator.InvertBitwiseAssignments],
		InvertLogical:            r.typeCounts[mutator.InvertLogical],
		InvertLoopControl:        r.typeCounts[mutator.InvertLoopControl],
		InvertNegatives:          r.typeCounts[mutator.InvertNegatives],
		RemoveSelfAssignments:    r.typeCounts[mutator.RemoveSelfAssignments],
		FlipBooleans:             r.typeCounts[mutator.FlipBooleans],
	}
}

// outputBaseline is whether the unmutated suite passed, and why not when
// nothing showed it passing.
func (r *reportStatus) outputBaseline() internal.Baseline {
	switch {
	case r.results.BaselineFailed != "":
		return internal.Baseline{Status: internal.BaselineFailed, Reason: r.results.BaselineFailed}
	case r.baselineUnverified != "":
		return internal.Baseline{Status: internal.BaselineNotVerified, Reason: r.baselineUnverified}
	default:
		return internal.Baseline{Status: internal.BaselinePassed}
	}
}

func (r *reportStatus) outputPackageTimeouts() map[string]float64 {
	timeouts := make(map[string]float64, len(r.results.PackageTimeouts))
	for pkg, d := range r.results.PackageTimeouts {
		timeouts[pkg] = d.Seconds()
	}

	return timeouts
}

// effectiveConfig is every setting the run read, with the number of workers
// it used in place of the 0 that means one for each CPU.
func (r *reportStatus) effectiveConfig() map[string]any {
	cfg := configuration.Effective()
	if r.results.Workers > 0 {
		cfg[configuration.UnleashWorkersKey] = r.results.Workers
	}

	return cfg
}
