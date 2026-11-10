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
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aymanbagabas/go-udiff"
	"github.com/fatih/color"
	"github.com/hako/durafmt"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

var (
	fgRed      = color.New(color.FgRed).SprintFunc()
	fgGreen    = color.New(color.FgGreen).SprintFunc()
	fgHiGreen  = color.New(color.FgHiGreen).SprintFunc()
	fgHiBlack  = color.New(color.FgHiBlack).SprintFunc()
	fgHiYellow = color.New(color.FgYellow).SprintFunc()
)

// Results contains the list of mutator.Mutator to be reported
// and the time it took to discover and test them.
type Results struct {
	// Schemata is set only when the run used --schemata.
	Schemata *SchemataSummary
	Module   string
	Mutants  []mutator.Mutator
	Elapsed  time.Duration
}

// SchemataSummary is how the runnable mutants of a schemata run were
// executed: Placed were judged against the schema test binaries, PerMutant
// through the per-mutant go test path, whether Prepare netted them or their
// executor fell back to it.
type SchemataSummary struct {
	Placed    int
	PerMutant int
	// NoVerdict is the mutants that ran nowhere: a test their own selection
	// runs fails with no mutant switched on, so any verdict would be the
	// failing test's, not theirs. They are reported ERRORED.
	NoVerdict int
	// NotUsed says why no schema build was made although schemata is on
	// and there were runnable mutants: "dry run", or "integration mode".
	// Placed is 0 then.
	NotUsed string
}

type reportStatus struct {
	files map[string][]internal.Mutation

	elapsed  *durafmt.Durafmt
	schemata *SchemataSummary
	module   string

	killed      int
	lived       int
	timedOut    int
	runTimedOut int
	notCovered  int
	skipped     int
	notViable   int
	runnable    int
	errored     int

	mutatorStatistics internal.MutatorType

	tEfficacy float64
	mCovered  float64
}

func newReport(results Results) (*reportStatus, bool) {
	if len(results.Mutants) == 0 {
		return nil, false
	}
	rep := &reportStatus{
		module:   results.Module,
		elapsed:  durafmt.Parse(results.Elapsed).LimitFirstN(2),
		schemata: results.Schemata,
	}
	rep.files = make(map[string][]internal.Mutation)
	for _, m := range results.Mutants {
		rep.files[m.Position().Filename] = append(rep.files[m.Position().Filename], internal.Mutation{
			Line:   m.Position().Line,
			Column: m.Position().Column,
			Type:   m.Type().String(),
			Status: m.Status().String(),
		})

		reportMutationStatus(m, rep)
		reportMutatorType(m, rep)
	}
	if !rep.isDryRun() {
		if rep.killed > 0 {
			rep.tEfficacy = float64(rep.killed) / float64(rep.killed+rep.lived) * 100
		}
		if rep.killed+rep.lived > 0 {
			rep.mCovered = float64(rep.killed+rep.lived) / float64(rep.killed+rep.lived+rep.notCovered) * 100
		}
	} else if rep.runnable > 0 {
		rep.mCovered = float64(rep.runnable) / float64(rep.runnable+rep.notCovered) * 100
	}

	return rep, true
}

func reportMutationStatus(m mutator.Mutator, rep *reportStatus) {
	switch m.Status() {
	case mutator.Killed:
		rep.killed++
	case mutator.Lived:
		rep.lived++
	case mutator.NotCovered:
		rep.notCovered++
	case mutator.Skipped:
		rep.skipped++
	case mutator.TimedOut:
		rep.timedOut++
	case mutator.RunTimedOut:
		rep.runTimedOut++
	case mutator.NotViable:
		rep.notViable++
	case mutator.Runnable:
		rep.runnable++
	case mutator.Errored:
		rep.errored++
	}
}

func reportMutatorType(m mutator.Mutator, rep *reportStatus) {
	switch m.Type() {
	case mutator.ArithmeticBase:
		rep.mutatorStatistics.ArithmeticBase++
	case mutator.ConditionalsNegation:
		rep.mutatorStatistics.ConditionalsNegation++
	case mutator.ConditionalsBoundary:
		rep.mutatorStatistics.ConditionalsBoundary++
	case mutator.IncrementDecrement:
		rep.mutatorStatistics.IncrementDecrement++
	case mutator.InvertAssignments:
		rep.mutatorStatistics.InvertAssignments++
	case mutator.InvertBitwiseAssignments:
		rep.mutatorStatistics.InvertBitwiseAssignments++
	case mutator.InvertBitwise:
		rep.mutatorStatistics.InvertBitwise++
	case mutator.InvertLogical:
		rep.mutatorStatistics.InvertLogical++
	case mutator.InvertLoopCtrl:
		rep.mutatorStatistics.InvertLoopCtrl++
	case mutator.InvertNegatives:
		rep.mutatorStatistics.InvertNegatives++
	case mutator.RemoveSelfAssignments:
		rep.mutatorStatistics.RemoveSelfAssignments++
	}
}

func (*reportStatus) isDryRun() bool {
	return configuration.Get[bool](configuration.UnleashDryRunKey)
}

func (r *reportStatus) reportFindings() {
	if r.isDryRun() {
		r.dryRunReport()
	} else {
		r.fullRunReport()
	}
	if r.schemata != nil {
		if r.schemata.NotUsed != "" {
			log.Infof("Schemata: not used (%s), per-mutant path %d\n", r.schemata.NotUsed, r.schemata.PerMutant)
		} else {
			noVerdict := ""
			if r.schemata.NoVerdict > 0 {
				noVerdict = fmt.Sprintf(", no verdict %d", r.schemata.NoVerdict)
			}
			log.Infof("Schemata: placed %d, per-mutant path %d%s\n", r.schemata.Placed, r.schemata.PerMutant, noVerdict)
		}
	}
	r.fileReport()
}

func (r *reportStatus) fileReport() {
	if output := configuration.Get[string](configuration.UnleashOutputKey); output != "" {
		files := make([]internal.OutputFile, 0, len(r.files))
		for fName, mutations := range r.files {
			of := internal.OutputFile{Filename: fName}
			of.Mutations = append(of.Mutations, mutations...)
			files = append(files, of)
		}

		result := internal.OutputResult{
			GoModule:          r.module,
			TestEfficacy:      r.tEfficacy,
			MutationsCoverage: r.mCovered,
			MutantsTotal:      r.lived + r.killed + r.notViable,
			MutantsKilled:     r.killed,
			MutantsLived:      r.lived,
			MutantsNotViable:  r.notViable,
			MutantsNotCovered: r.notCovered,
			ElapsedTime:       r.elapsed.Duration().Seconds(),
			MutatorStatistics: r.mutatorStatistics,
			Files:             files,
		}

		jsonResult, _ := json.Marshal(result)
		//nolint:gosec // output path is from configuration, not arbitrary user input
		f, err := os.Create(output)
		if err != nil {
			log.Errorf("impossible to write file: %s\n", err)
		}
		defer func(f *os.File) {
			_ = f.Close()
		}(f)
		if _, err := f.Write(jsonResult); err != nil {
			log.Errorf("impossible to write file: %s\n", err)
		}

	}
}

func (r *reportStatus) dryRunReport() {
	notCovered := fgHiYellow(r.notCovered)
	runnable := fgGreen(r.runnable)
	log.Infoln("")
	log.Infof("Dry run completed in %s\n", r.elapsed.String())
	log.Infof("Runnable: %s, Not covered: %s\n", runnable, notCovered)
	log.Infof("Mutator coverage: %.2f%%\n", r.mCovered)
}

func (r *reportStatus) fullRunReport() {
	killed := fgHiGreen(r.killed)
	lived := fgRed(r.lived)
	timedOut := fgGreen(r.timedOut)
	runTimedOut := fgGreen(r.runTimedOut)
	notViable := fgHiBlack(r.notViable)
	skipped := fgHiBlack(r.skipped)
	notCovered := fgHiYellow(r.notCovered)
	errored := fgRed(r.errored)
	log.Infoln("")
	log.Infof("Mutation testing completed in %s\n", r.elapsed.String())
	log.Infof("Killed: %s, Lived: %s, Not covered: %s\n", killed, lived, notCovered)
	log.Infof("Timed out: %s, Run timed out: %s, Not viable: %s, Skipped: %s, Errored: %s\n",
		timedOut, runTimedOut, notViable, skipped, errored)
	log.Infof("Test efficacy: %.2f%%\n", r.tEfficacy)
	log.Infof("Mutator coverage: %.2f%%\n", r.mCovered)
}

func (r *reportStatus) assess(tEfficacy, rCoverage float64) error {
	if r.isDryRun() {
		return nil
	}

	// A mutant whose run reached no verdict is a failure of the measurement, not a
	// property of the code under test, and the thresholds below were computed
	// without it. A gate must not pass on numbers that are missing a mutant.
	if r.errored > 0 {
		return execution.NewExitErr(execution.ErroredMutants)
	}

	et := configuration.Get[float64](configuration.UnleashThresholdEfficacyKey)
	if et == 0 {
		et = float64(configuration.Get[int](configuration.UnleashThresholdEfficacyKey))
	}
	if et > 0 && tEfficacy <= et {
		return execution.NewExitErr(execution.EfficacyThreshold)
	}
	ct := configuration.Get[float64](configuration.UnleashThresholdMCoverageKey)
	if ct == 0 {
		ct = float64(configuration.Get[int](configuration.UnleashThresholdMCoverageKey))
	}
	if ct > 0 && rCoverage <= ct {
		return execution.NewExitErr(execution.MutantCoverageThreshold)
	}

	return nil
}

// Do generates the report of the Results received.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
func Do(results Results) error {
	rep, ok := newReport(results)
	if !ok {
		log.Infoln("\nNo results to report.")

		return nil
	}
	rep.reportFindings()

	return rep.assess(rep.tEfficacy, rep.mCovered)
}

// Mutant logs a mutator.Mutator.
// It reports the mutant.Status, the mutator.Type and its position.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
func Mutant(m mutator.Mutator) {
	status := m.Status().String()
	switch m.Status() {
	case mutator.Killed, mutator.Runnable:
		status = fgHiGreen(m.Status())
	case mutator.Lived:
		status = fgRed(m.Status())
	case mutator.NotCovered:
		status = fgHiYellow(m.Status())
	case mutator.TimedOut, mutator.RunTimedOut:
		status = fgGreen(m.Status())
	case mutator.NotViable, mutator.Skipped:
		status = fgHiBlack(m.Status())
	case mutator.Errored:
		status = fgRed(m.Status())
	}
	log.Infof("%s%s %s at %s\n", padding(m.Status()), status, m.Type(), m.Position())
	reportTestsRun(m)
}

// maxReportedTests bounds the list. A mutant covered by fifty tests makes its
// point with the first few, and the count says the rest are there.
const maxReportedTests = 5

// reportTestsRun names the tests a surviving mutant survived.
//
// A LIVED verdict without it is what made go-gremlins/gremlins#224 a bug report
// rather than a fix: the output said the mutant survived without saying what
// had been run against it, so "your tests are wrong" and "these tests did not
// cover it" looked identical. With test selection the list is the difference.
func reportTestsRun(m mutator.Mutator) {
	if m.Status() != mutator.Lived {
		return
	}
	tests := m.TestsRun()
	if len(tests) == 0 {
		return
	}
	shown, extra := tests, ""
	if len(shown) > maxReportedTests {
		shown = shown[:maxReportedTests]
		extra = fmt.Sprintf(" (+%d more)", len(tests)-maxReportedTests)
	}
	log.Infof("%s  not caught by: %s%s\n", padding(m.Status()), strings.Join(shown, ", "), extra)
}

// MutantDiff logs the unified diff between the original and mutated code snippets.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
func MutantDiff(m mutator.Mutator) {
	diff, err := generateDiff(m)
	if err != nil {
		log.Errorf("failed to generate diff for mutant: %s", err.Error())

		return
	}
	for _, line := range diff {
		log.Infof("%s%s\n", padding(m.Status()), line)
	}
}

// generateDiff returns a colored unified diff string for a survived mutant,
// or an empty string if no diff is available.
func generateDiff(m mutator.Mutator) ([]string, error) {
	original := m.OrigSnippet()
	mutated := m.MutatedSnippet()
	if len(original) == 0 || len(mutated) == 0 {
		return nil, nil
	}

	diffText, err := udiff.ToUnified("Original", "Mutated", string(original), udiff.Bytes(original, mutated), 3)
	if err != nil {
		return nil, fmt.Errorf("failed to generate diff: %w", err)
	}

	lines := strings.Split(diffText, "\n")
	if len(lines) <= 3 {
		return nil, nil
	}

	diffBuilder := make([]string, 0, len(lines)-3)
	for _, line := range lines {
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+++"):
			continue
		case strings.HasPrefix(line, "@@"):
			continue
		case strings.Contains(line, "No newline at end of file"):
			continue
		case strings.HasPrefix(line, "-"):
			diffBuilder = append(diffBuilder, fgRed(line))
		case strings.HasPrefix(line, "+"):
			diffBuilder = append(diffBuilder, fgGreen(line))
		default:
			diffBuilder = append(diffBuilder, fgHiBlack(line))
		}
	}

	return diffBuilder, nil
}

func padding(s mutator.Status) string {
	return strings.Repeat(" ", statusColumnWidth-len(s.String()))
}

// statusColumnWidth is the column the status name is right-aligned in: the
// longest status name, plus one space to separate it from what follows. Derived
// from mutator.Statuses rather than declared, so adding a status cannot leave a
// literal behind that silently stops padding every line.
var statusColumnWidth = longestStatusNameLen() + 1

func longestStatusNameLen() int {
	longest := 0
	for _, s := range mutator.Statuses {
		if n := len(s.String()); n > longest {
			longest = n
		}
	}

	return longest
}
