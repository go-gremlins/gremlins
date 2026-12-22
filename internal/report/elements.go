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
	"bytes"
	"cmp"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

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
	tests := map[string]struct{}{}
	for _, m := range r.results.Mutants {
		change := m.Change()
		// From the module root, as in the mutants' IDs.
		name := path.Join(filepath.ToSlash(r.results.CallingDir), filepath.ToSlash(change.File))
		file, ok := rep.Files[name]
		if !ok {
			file = internal.ElementsFile{Language: "go", Source: string(change.Source)}
		}
		file.Mutants = append(file.Mutants, elementsMutant(m, change))
		rep.Files[name] = file
		for _, id := range slices.Concat(m.TestsRun(), m.KilledBy()) {
			tests[id] = struct{}{}
		}
	}
	for _, file := range rep.Files {
		slices.SortFunc(file.Mutants, func(a, b internal.ElementsMutant) int {
			return cmp.Or(
				cmp.Compare(a.Location.Start.Line, b.Location.Start.Line),
				cmp.Compare(a.Location.Start.Column, b.Location.Start.Column),
				cmp.Compare(a.ID, b.ID),
			)
		})
	}
	rep.TestFiles = elementsTests(tests)

	return rep
}

func elementsMutant(m mutator.Mutator, change mutator.Change) internal.ElementsMutant {
	status, reason := elementsStatus(m)

	return internal.ElementsMutant{
		ID:           m.ID(),
		MutatorName:  m.Type().String(),
		Replacement:  change.Text,
		Status:       status,
		StatusReason: reason,
		CoveredBy:    m.TestsRun(),
		KilledBy:     m.KilledBy(),
		Location: internal.ElementsLocation{
			Start: elementsPosition(change.Source, change.From),
			End:   elementsPosition(change.Source, change.To),
		},
		Duration: m.Outcome().Elapsed.Seconds() * 1000,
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
	case mutator.Equivalent:
		// Outside the score too: no test can kill it.
		status, why = "Ignored", []string{m.Status().String()}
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

// elementsPosition is where offset falls in src. The viewer counts columns in
// UTF-16 code units.
func elementsPosition(src []byte, offset int) internal.ElementsPosition {
	before := src[:offset]
	line := before[bytes.LastIndexByte(before, '\n')+1:]

	return internal.ElementsPosition{
		Line:   bytes.Count(before, []byte("\n")) + 1,
		Column: len(utf16.Encode([]rune(string(line)))) + 1,
	}
}

// testFileName ends the name of each package's tests. The viewer splits names
// at slashes, so a package that holds others would be a file and a folder at
// once. No package can have this name: an import path has no *.
const testFileName = "/*_test.go"

// elementsTests groups the tests, named as "<import path>.<test name>", by
// package: Gremlins does not know the file of each.
func elementsTests(ids map[string]struct{}) map[string]internal.ElementsTestFile {
	files := map[string]internal.ElementsTestFile{}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		dot := strings.LastIndex(id, ".")
		name := id[:max(dot, 0)] + testFileName
		files[name] = internal.ElementsTestFile{Tests: append(files[name].Tests, internal.ElementsTest{ID: id, Name: id[dot+1:]})}
	}

	return files
}
