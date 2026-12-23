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
	"path/filepath"
	"slices"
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

	killed      int
	lived       int
	timedOut    int
	runTimedOut int
	notCovered  int
	skipped     int
	notViable   int
	total       int
	runnable    int
	errored     int
	flaky       int
	equivalent  int

	mutatorStatistics internal.MutatorType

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
	for _, m := range results.Mutants {
		name := m.Position().Filename
		rep.files[name] = append(rep.files[name], outputMutation(m))

		reportMutationStatus(m, rep)
		reportMutatorType(m, rep)
	}
	if !rep.isDryRun() {
		if rep.killed > 0 {
			rep.tEfficacy = float64(rep.killed) / float64(rep.killed+rep.lived) * 100
		}
		if rep.covered() > 0 {
			rep.mCovered = float64(rep.covered()) / float64(rep.covered()+rep.notCovered) * 100
		}
	} else if rep.runnable > 0 {
		rep.mCovered = float64(rep.runnable) / float64(rep.runnable+rep.notCovered) * 100
	}

	return rep
}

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
	case mutator.Flaky:
		rep.flaky++
	case mutator.Equivalent:
		rep.equivalent++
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
	case mutator.InvertLoopControl:
		rep.mutatorStatistics.InvertLoopControl++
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
	if r.baselineUnverified != "" {
		log.Infof("Baseline: not verified, %s\n", r.baselineUnverified)
	}
}

// covered counts the mutants the tests judged, which are the ones mutator
// coverage counts as covered. An EQUIVALENT mutant is one of them, so that
// --detect-equivalent never lowers that score.
func (r *reportStatus) covered() int {
	return r.killed + r.lived + r.equivalent
}

// tested counts every mutant that is neither NOT COVERED nor SKIPPED, a cached
// verdict and a mutant that could not be written included.
func (r *reportStatus) tested() int {
	return r.covered() + r.timedOut + r.runTimedOut + r.errored + r.flaky + r.notViable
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
	fmt.Fprintf(&b, "mutants-killed=%d\n", r.killed)
	fmt.Fprintf(&b, "mutants-lived=%d\n", r.lived)
	fmt.Fprintf(&b, "mutants-not-covered=%d\n", r.notCovered)
	fmt.Fprintf(&b, "mutants-not-viable=%d\n", r.notViable)
	fmt.Fprintf(&b, "mutants-timed-out=%d\n", r.timedOut)
	fmt.Fprintf(&b, "mutants-run-timed-out=%d\n", r.runTimedOut)
	fmt.Fprintf(&b, "mutants-errored=%d\n", r.errored)
	fmt.Fprintf(&b, "mutants-flaky=%d\n", r.flaky)
	fmt.Fprintf(&b, "mutants-equivalent=%d\n", r.equivalent)
	fmt.Fprintf(&b, "mutants-skipped=%d\n", r.skipped)
	fmt.Fprintf(&b, "mutants-runnable=%d\n", r.runnable)
	if output := configuration.Get[string](configuration.UnleashOutputKey); output != "" && output != Stdout {
		// Absolute, because the caller may read it from another working directory.
		abs, err := filepath.Abs(output)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "report=%s\n", abs)
	}

	return b.String(), nil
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

	return &internal.Shard{Index: s.Index, Count: s.Count, Digest: r.results.Digest}
}

// Stdout is the --output value that writes the JSON report to standard output.
const Stdout = "-"

// stdout is where an --output of Stdout goes.
var stdout io.Writer = os.Stdout

func (r *reportStatus) fileReport() error {
	output := configuration.Get[string](configuration.UnleashOutputKey)
	if output == "" {
		return nil
	}
	if r.results.Stream != nil {
		return r.results.Stream.finish(r.outputResult())
	}
	data := r.render()
	if output == Stdout {
		if _, err := fmt.Fprintln(stdout, string(data)); err != nil {
			return fmt.Errorf("impossible to write the report to stdout: %w", err)
		}

		return nil
	}
	// The mode is the one os.Create uses.
	//nolint:gosec // output path is from configuration, not arbitrary user input
	if err := os.WriteFile(output, data, 0o666); err != nil {
		return fmt.Errorf("impossible to write the --output file: %w", err)
	}

	return nil
}

// render is the whole report in the format of --output, which the run checked
// before it started.
func (r *reportStatus) render() []byte {
	var data []byte
	switch format, _ := OutputFormat(); format {
	case formatElements:
		data, _ = json.Marshal(r.elementsReport())
	case formatHTML:
		data = r.htmlReport()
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
		MutantsKilled:      r.killed,
		MutantsLived:       r.lived,
		MutantsNotViable:   r.notViable,
		MutantsNotCovered:  r.notCovered,
		MutantsTimedOut:    r.timedOut,
		MutantsRunTimedOut: r.runTimedOut,
		MutantsErrored:     r.errored,
		MutantsFlaky:       r.flaky,
		MutantsEquivalent:  r.equivalent,
		MutantsSkipped:     r.skipped,
		MutantsRunnable:    r.runnable,
		ElapsedTime:        r.elapsed.Duration().Seconds(),
		MutatorStatistics:  r.mutatorStatistics,
		BaselineVerified:   baseline.Status == internal.BaselinePassed,
		Baseline:           baseline,
		PackageTimeouts:    r.outputPackageTimeouts(),
		Shard:              r.outputShard(),
		Files:              files,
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

func (r *reportStatus) dryRunReport() {
	notCovered := fgHiYellow(r.notCovered)
	runnable := fgGreen(r.runnable)
	log.Infoln("")
	log.Infof("Dry run completed in %s\n", r.elapsed.String())
	log.Infof("Runnable: %s, Not covered: %s\n", runnable, notCovered)
	log.Infof("Mutator coverage: %s\n", percent(r.mCovered, r.runnable, r.runnable+r.notCovered))
}

func (r *reportStatus) fullRunReport() {
	killed := fgHiGreen(r.killed)
	lived := fgRed(r.lived)
	timedOut := fgGreen(r.timedOut)
	notViable := fgHiBlack(r.notViable)
	skipped := fgHiBlack(r.skipped)
	notCovered := fgHiYellow(r.notCovered)
	errored := fgRed(r.errored)
	log.Infoln("")
	log.Infof("Mutation testing completed in %s\n", r.elapsed.String())
	log.Infof("Killed: %s, Lived: %s, Not covered: %s\n", killed, lived, notCovered)
	// Statuses only a flag can give are left out when there are none.
	optional := ""
	if r.flaky > 0 {
		optional = ", Flaky: " + fgRed(r.flaky)
	}
	if r.equivalent > 0 {
		optional += ", Equivalent: " + fgHiBlack(r.equivalent)
	}
	log.Infof("Timed out: %s, Run timed out: %s, Not viable: %s, Skipped: %s, Errored: %s%s\n",
		timedOut, fgGreen(r.runTimedOut), notViable, skipped, errored, optional)
	log.Infof("Test efficacy: %s\n", percent(r.tEfficacy, r.killed, r.killed+r.lived))
	log.Infof("Mutator coverage: %s\n", percent(r.mCovered, r.covered(), r.covered()+r.notCovered))
}

// percent formats a run-wide score, which reads 0% when there is nothing to count.
func percent(p float64, n, d int) string {
	return fmt.Sprintf("%.2f%% (%d/%d)", p, n, d)
}

func (r *reportStatus) assess(results Results) error {
	if r.isDryRun() {
		return nil
	}
	if r.covered() == 0 && r.timedOut+r.runTimedOut+r.errored+r.notViable+r.flaky > 0 {
		return execution.NewExitErr(execution.NoVerdict)
	}

	// No killed or lived mutant leaves no efficacy to score; NOT COVERED and
	// EQUIVALENT mutants still score mutant coverage.
	scored := r.killed+r.lived > 0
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
	if (r.covered()+r.notCovered > 0 && r.mCovered < ct) || len(misses) > 0 {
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

func (r *reportStatus) count(st mutator.Status) int {
	if st == mutator.TimedOut {
		return r.timedOut + r.runTimedOut
	}
	if st == mutator.Flaky {
		return r.flaky
	}

	return r.errored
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
	if len(results.DiffUnmatched) > 0 && showsOnlyMutants() {
		return verdict
	}
	// The JSON report is written for every run that reaches a verdict, so a
	// script can tell an empty or failed one apart from a missing report.
	if err := rep.fileReport(); err != nil {
		return err
	}

	return verdict
}

// showsOnlyMutants reports whether the --output format can't say why a run
// tested nothing: only those of Gremlins can, and in the others a report
// without mutants reads as a module without any. The run checked the format
// before it started.
func showsOnlyMutants() bool {
	format, _ := OutputFormat()

	return format == formatElements || format == formatHTML
}

// BaselineFailed writes the report of a run that stopped because the unmutated
// suite failed, so that a script can tell it apart from a run that broke. It
// returns cause, with the write error if there is one.
func BaselineFailed(results Results, cause error) error {
	results.BaselineFailed = cause.Error()
	rep := newReport(results)
	if showsOnlyMutants() {
		return cause
	}
	rep.verdict = &internal.Verdict{ExitCode: 1, Reasons: []string{cause.Error()}}

	return errors.Join(cause, rep.fileReport())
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
		switch line[0] {
		case '-':
			line = fgRed(line)
		case '+':
			line = fgGreen(line)
		default:
			line = fgHiBlack(line)
		}
		log.Infof("%s%s\n", padding(m.Status()), line)
	}
}

// changedLines returns the lines the mutant rewrites, before and after, or
// empty strings when it was never applied.
func changedLines(m mutator.Mutator) (string, string) {
	// A diff of two in-memory snippets has nothing to fail on.
	diff, _ := generateDiff(m)
	var original, mutated []string
	for _, line := range diff {
		switch line[0] {
		// A CRLF file's \r is no part of the code.
		case '-':
			original = append(original, strings.TrimSuffix(line[1:], "\r"))
		case '+':
			mutated = append(mutated, strings.TrimSuffix(line[1:], "\r"))
		}
	}

	return strings.Join(original, "\n"), strings.Join(mutated, "\n")
}

// generateDiff returns the lines of the unified diff between the snippets of
// a mutant, without headers, or none if no diff is available.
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
	diffBuilder := make([]string, 0, len(lines))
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
		default:
			diffBuilder = append(diffBuilder, line)
		}
	}

	return diffBuilder, nil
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
