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

package report

import (
	"cmp"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

// The scores at which the viewer changes color, which are Stryker's defaults.
// Gremlins' own thresholds are on other scores: efficacy leaves NOT COVERED
// and timed-out mutants out, and the format's counts both.
const (
	elementsHigh = 80
	elementsLow  = 60
)

// elementsReport is the run in the mutation-testing-elements format.
func (r *reportStatus) elementsReport() internal.ElementsReport {
	rep := internal.ElementsReport{
		SchemaVersion: internal.ElementsSchemaVersion,
		Thresholds:    internal.ElementsThresholds{High: elementsHigh, Low: elementsLow},
		Framework: internal.ElementsFramework{
			Name:     "Gremlins",
			Branding: internal.ElementsBranding{HomepageURL: "https://gremlins.dev"},
		},
		Files:  map[string]internal.ElementsFile{},
		Config: r.effectiveConfig(),
	}
	byFile := map[string][]mutator.Mutator{}
	tests := map[string]struct{}{}
	for _, m := range r.results.Mutants {
		byFile[m.Position().Filename] = append(byFile[m.Position().Filename], m)
		for _, id := range slices.Concat(m.TestsRun(), m.KilledBy()) {
			tests[id] = struct{}{}
		}
	}
	for name, mutants := range byFile {
		//nolint:gosec // a file the run walked, not user input
		source, err := os.ReadFile(filepath.Join(r.results.Root, r.results.CallingDir, name))
		if err != nil {
			// A //line directive can name a file that is not there.
			log.Warnf("%d mutant(s) left out of the report, without their source: %s\n", len(mutants), err)

			continue
		}
		lines := strings.Split(string(source), "\n")
		file := internal.ElementsFile{Language: "go", Source: string(source)}
		slices.SortFunc(mutants, func(a, b mutator.Mutator) int {
			return cmp.Or(cmp.Compare(a.Position().Offset, b.Position().Offset), cmp.Compare(a.Type(), b.Type()))
		})
		for _, m := range mutants {
			file.Mutants = append(file.Mutants, elementsMutant(m, lines))
		}
		// From the module root, as in the mutants' IDs.
		rep.Files[path.Join(filepath.ToSlash(r.results.CallingDir), filepath.ToSlash(name))] = file
	}
	rep.TestFiles = elementsTests(tests)

	return rep
}

func elementsMutant(m mutator.Mutator, lines []string) internal.ElementsMutant {
	status, reason := elementsStatus(m)
	location, replacement := elementsChange(m, lines)

	return internal.ElementsMutant{
		ID:           m.ID(),
		MutatorName:  m.Type().String(),
		Replacement:  replacement,
		Status:       status,
		StatusReason: reason,
		CoveredBy:    m.TestsRun(),
		KilledBy:     m.KilledBy(),
		Location:     location,
		Duration:     m.Outcome().Elapsed.Seconds() * 1000,
	}
}

// elementsStatus is m's status in the format's terms, and why it has it. The
// reason starts with the status of Gremlins where the format has none like it.
func elementsStatus(m mutator.Mutator) (string, string) {
	var status string
	var why []string
	switch m.Status() {
	case mutator.Killed:
		status = "Killed"
	case mutator.Lived:
		status = "Survived"
	case mutator.NotCovered:
		status = "NoCoverage"
	case mutator.TimedOut:
		status = "Timeout"
	case mutator.RunTimedOut:
		status, why = "Timeout", []string{m.Status().String()}
	case mutator.NotViable:
		status = "CompileError"
	case mutator.Errored:
		status = "RuntimeError"
	case mutator.Flaky:
		// Outside the score, as it is outside test efficacy.
		status, why = "RuntimeError", []string{m.Status().String()}
	case mutator.Skipped:
		status = "Ignored"
	case mutator.Runnable:
		status = "Pending"
	}
	for _, s := range []string{string(m.Outcome().Reason), m.Outcome().Detail, m.CoverageReason()} {
		if s != "" {
			why = append(why, s)
		}
	}

	return status, strings.Join(why, ": ")
}

// elementsChange is the source m rewrites and what it puts there. A mutant that
// ran on one line shows all its change, such as the parentheses that keep the
// grouping of && and ||; any other shows its token's.
func elementsChange(m mutator.Mutator, lines []string) (internal.ElementsLocation, string) {
	start, end, replacement := m.Position(), m.EndPosition(), m.Replacement()
	at := func(line, column int) internal.ElementsPosition {
		return internal.ElementsPosition{Line: line, Column: utf16Column(lines, line, column)}
	}
	original, mutated := changedLines(m)
	if start.Line == end.Line && start.Line <= len(lines) && original != "" &&
		original == strings.TrimSuffix(lines[start.Line-1], "\r") {
		from, to := changedSpan(original, mutated, start.Column-1, end.Column-1)

		return internal.ElementsLocation{Start: at(start.Line, from+1), End: at(start.Line, to+1)},
			mutated[from : len(mutated)-(len(original)-to)]
	}

	return internal.ElementsLocation{Start: at(start.Line, start.Column), End: at(end.Line, end.Column)}, replacement
}

// changedSpan widens the bytes from:to of original until what is left on each
// side is the same in mutated.
func changedSpan(original, mutated string, from, to int) (int, int) {
	for !strings.HasPrefix(mutated, original[:from]) {
		from--
	}
	for !strings.HasSuffix(mutated[from:], original[to:]) {
		to++
	}

	return from, to
}

// utf16Column turns a column in bytes into one in UTF-16 code units, which is
// how the viewer indexes the source.
func utf16Column(lines []string, line, column int) int {
	// An end is one past its token, so it can be one past the line.
	if line > len(lines) || column > len(lines[line-1])+1 {
		return column
	}

	return len(utf16.Encode([]rune(lines[line-1][:column-1]))) + 1
}

// elementsTests groups the tests, named as "<import path>.<test name>", by
// package: Gremlins does not know the file of each.
func elementsTests(ids map[string]struct{}) map[string]internal.ElementsTestFile {
	files := map[string]internal.ElementsTestFile{}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		dot := strings.LastIndex(id, ".")
		pkg := id[:max(dot, 0)]
		files[pkg] = internal.ElementsTestFile{Tests: append(files[pkg].Tests, internal.ElementsTest{ID: id, Name: id[dot+1:]})}
	}

	return files
}
