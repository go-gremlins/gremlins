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
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/hako/durafmt"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report/internal"
	"github.com/go-gremlins/gremlins/internal/shard"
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
	Module string
	// Root is the module's root folder.
	Root string
	// CallingDir is the folder the run started in, relative to the module
	// root; a mutant's file name is relative to it.
	CallingDir string
	Mutants    []mutator.Mutator
	// DiffUnmatched lists the Go files --diff changed when none of them is a
	// file the run walked.
	DiffUnmatched []string
	// WalkErr is why the module's root could not be walked, so that nothing
	// was looked at.
	WalkErr error
	Elapsed time.Duration
	// DiffBase is what --diff compared against, empty when the run had no diff.
	DiffBase string
	// DiffFiles are the Go files --diff changed, and whether the run walked each.
	DiffFiles []DiffFile
	// TestMap counts the tests --test-selection mapped; nil without it.
	TestMap *TestMapStats
	// Timeout is how long each mutant's tests were allowed.
	Timeout time.Duration
	// BaselineUnverified says why nothing showed the unmutated suite passing
	// on this tree, empty when something did.
	BaselineUnverified string
	// BaselineFailed says how the unmutated suite failed, empty when it did not.
	BaselineFailed string
	// PackageTimeouts is how long the tests of each package the coverage run
	// timed were allowed.
	PackageTimeouts map[string]time.Duration
	// Stream has written a line for each mutant and takes the run's; nil unless
	// the report is JSON Lines.
	Stream *Stream
	// MutantRun is set when --mutant picked the mutants: the run's verdict is
	// then theirs, and a threshold's gives way to it.
	MutantRun bool
	// Workers is how many workers tested the mutants; 0 leaves the configured
	// number in the report.
	Workers int
	// Shard is the share of the mutants the run tested.
	Shard shard.Shard
	// Digest covers the module's code and every mutant the run found, whatever
	// its shard.
	Digest string
	// Environment is what the run tested with.
	Environment *Environment
}

// Environment is the platform and the versions a run tested with.
type Environment = internal.Environment

// DiffFile is a Go file --diff changed, with the line ranges it changed.
type DiffFile struct {
	Name    string
	Changes [][2]int
	Walked  bool
}

// TestMapStats counts the tests a test map covers: Mapped of Tests made it
// in, and Reused of them came from the cache rather than a fresh run.
type TestMapStats struct {
	Tests  int
	Mapped int
	Reused int
}

type reportStatus struct {
	files map[string][]internal.Mutation

	results Results
	verdict *internal.Verdict

	elapsed *durafmt.Durafmt
	module  string

	total      int
	counts     map[mutator.Status]int
	typeCounts map[mutator.Type]int

	tEfficacy float64
	mCovered  float64

	baselineUnverified string
}

func newReport(results Results) *reportStatus {
	rep := &reportStatus{
		results:            results,
		module:             results.Module,
		elapsed:            durafmt.Parse(results.Elapsed).LimitFirstN(2),
		baselineUnverified: results.BaselineUnverified,
		total:              len(results.Mutants),
	}
	rep.files = make(map[string][]internal.Mutation)
	rep.counts = make(map[mutator.Status]int)
	rep.typeCounts = make(map[mutator.Type]int)
	for _, m := range results.Mutants {
		name := m.Position().Filename
		rep.files[name] = append(rep.files[name], outputMutation(m))

		rep.counts[m.Status()]++
		rep.typeCounts[m.Type()]++
	}
	killed, notCovered, runnable := rep.counts[mutator.Killed], rep.counts[mutator.NotCovered], rep.counts[mutator.Runnable]
	if !rep.isDryRun() {
		if killed > 0 {
			rep.tEfficacy = float64(killed) / float64(killed+rep.counts[mutator.Lived]) * 100
		}
		if rep.covered() > 0 {
			rep.mCovered = float64(rep.covered()) / float64(rep.covered()+notCovered) * 100
		}
	} else if runnable > 0 {
		rep.mCovered = float64(runnable) / float64(runnable+notCovered) * 100
	}

	return rep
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
	if r.baselineUnverified != "" {
		log.Infof("Baseline: not verified, %s\n", r.baselineUnverified)
	}
}

// covered counts the mutants the tests judged, which are the ones mutator
// coverage counts as covered. An EQUIVALENT mutant is one of them, so that
// --detect-equivalent never lowers that score.
func (r *reportStatus) covered() int {
	return r.counts[mutator.Killed] + r.counts[mutator.Lived] + r.counts[mutator.Equivalent]
}

// tested counts every mutant that is neither NOT COVERED nor SKIPPED, a cached
// verdict and a mutant that could not be written included.
func (r *reportStatus) tested() int {
	return r.covered() + r.counts[mutator.TimedOut] + r.counts[mutator.RunTimedOut] +
		r.counts[mutator.Errored] + r.counts[mutator.Flaky] + r.counts[mutator.NotViable]
}

// matchedFiles counts the changed Go files the run walked under --diff, and
// otherwise the files holding a mutant.
func (r *reportStatus) matchedFiles() int {
	if r.results.DiffBase == "" {
		return len(r.files)
	}
	n := 0
	for _, f := range r.results.DiffFiles {
		if f.Walked {
			n++
		}
	}

	return n
}

func (r *reportStatus) dryRunReport() {
	notCovered := r.counts[mutator.NotCovered]
	runnable := r.counts[mutator.Runnable]
	log.Infoln("")
	log.Infof("Dry run completed in %s\n", r.elapsed.String())
	log.Infof("Runnable: %s, Not covered: %s\n", fgGreen(runnable), fgHiYellow(notCovered))
	log.Infof("Mutator coverage: %s\n", percent(r.mCovered, runnable, runnable+notCovered))
}

func (r *reportStatus) fullRunReport() {
	killed := r.counts[mutator.Killed]
	lived := r.counts[mutator.Lived]
	timedOut := fgGreen(r.counts[mutator.TimedOut])
	notViable := fgHiBlack(r.counts[mutator.NotViable])
	skipped := fgHiBlack(r.counts[mutator.Skipped])
	notCovered := r.counts[mutator.NotCovered]
	errored := fgRed(r.counts[mutator.Errored])
	log.Infoln("")
	log.Infof("Mutation testing completed in %s\n", r.elapsed.String())
	log.Infof("Killed: %s, Lived: %s, Not covered: %s\n", fgHiGreen(killed), fgRed(lived), fgHiYellow(notCovered))
	// Statuses only a flag can give are left out when there are none.
	optional := ""
	if r.counts[mutator.Flaky] > 0 {
		optional = ", Flaky: " + fgRed(r.counts[mutator.Flaky])
	}
	if r.counts[mutator.Equivalent] > 0 {
		optional += ", Equivalent: " + fgHiBlack(r.counts[mutator.Equivalent])
	}
	log.Infof("Timed out: %s, Run timed out: %s, Not viable: %s, Skipped: %s, Errored: %s%s\n",
		timedOut, fgGreen(r.counts[mutator.RunTimedOut]), notViable, skipped, errored, optional)
	log.Infof("Test efficacy: %s\n", percent(r.tEfficacy, killed, killed+lived))
	log.Infof("Mutator coverage: %s\n", percent(r.mCovered, r.covered(), r.covered()+notCovered))
}

// percent formats a run-wide score, which reads 0% when there is nothing to count.
func percent(p float64, n, d int) string {
	return fmt.Sprintf("%.2f%% (%d/%d)", p, n, d)
}

// Do generates the report of the Results received.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
func Do(results Results) error {
	rep := newReport(results)
	verdict := rep.judge()
	var exitErr *execution.ExitError
	if verdict != nil && !errors.As(verdict, &exitErr) {
		return verdict
	}
	if results.MutantRun {
		statuses := make([]mutator.Status, 0, len(results.Mutants))
		for _, m := range results.Mutants {
			statuses = append(statuses, m.Status())
		}
		verdict = mutantVerdict(statuses)
		exitErr = nil
		if verdict != nil && !errors.As(verdict, &exitErr) {
			return verdict
		}
	}
	rep.setVerdict(exitErr)
	// The CI output goes first: a run whose CI output can't be written exits
	// 1, and its report must not say it passed.
	if len(results.Mutants) > 0 && len(results.DiffUnmatched) == 0 {
		if err := rep.writeCIOutput(); err != nil {
			return err
		}
	}
	// The JSON report is written for every run that reaches a verdict, so a
	// script can tell an empty or failed one apart from a missing report.
	if err := rep.fileReport(); err != nil {
		return err
	}

	return verdict
}

// BaselineFailed writes the report of a run that stopped because the unmutated
// suite failed, so that a script can tell it apart from a run that broke. It
// returns cause, with the write error if there is one.
func BaselineFailed(results Results, cause error) error {
	results.BaselineFailed = cause.Error()
	rep := newReport(results)
	rep.verdict = &internal.Verdict{ExitCode: 1, Reasons: []string{cause.Error()}}

	return errors.Join(cause, rep.fileReport())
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
	case mutator.NotViable, mutator.Skipped, mutator.Equivalent:
		status = fgHiBlack(m.Status())
	case mutator.Errored, mutator.Flaky:
		status = fgRed(m.Status())
	}
	id := ""
	if m.ID() != "" {
		id = " [" + m.ID() + "]"
	}
	log.Infof("%s%s %s at %s%s\n", padding(m.Status()), status, m.Type(), m.Position(), id)
	reportTestsRun(m)
	if m.Status() == mutator.Lived && m.Outcome().Reason == mutator.ReasonNoDifference {
		log.Infof("%s  %s\n", padding(m.Status()), noDifference(m.Type()))
	}
	if m.Status() == mutator.NotCovered && m.CoverageReason() != "" {
		log.Infof("%s  %s\n", padding(m.Status()), m.CoverageReason())
	}
}

// noDifference says what the tests of a mutant with ReasonNoDifference lack.
// A boundary comparison differs from the original only at the boundary.
func noDifference(mt mutator.Type) string {
	if mt == mutator.ConditionalsBoundary {
		return "its tests ran this comparison, but never with two equal values"
	}

	return "its tests ran this code, but only with values that give the same result either way"
}

// maxReportedTests bounds the list; a count stands in for the rest.
const maxReportedTests = 5

// reportTestsRun names the tests a LIVED mutant survived, so "the tests are
// wrong" and "these tests do not reach it" no longer look the same.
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

// padding right-aligns a status in statusWidth columns. strings.Repeat has no loop for
// a mutant to make endless, which would grow the string until memory ran out.
func padding(s mutator.Status) string {
	return strings.Repeat(" ", statusWidth-len(s.String()))
}

// statusWidth right-aligns every status name, with a space before the longest.
var statusWidth = func() int {
	w := 0
	for _, s := range mutator.Statuses {
		w = max(w, len(s.String()))
	}

	return w + 1
}()
