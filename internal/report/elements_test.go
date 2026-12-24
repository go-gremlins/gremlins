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

package report_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

func elementsJSON(t *testing.T, results report.Results) internal.ElementsReport {
	t.Helper()
	viper.Set(configuration.UnleashOutputKey, report.Stdout)
	viper.Set(configuration.UnleashOutputFormatKey, "elements")
	out := &bytes.Buffer{}
	defer report.SetStdout(out)()
	if _, err := doLogged(t, results); err != nil {
		t.Fatal(err)
	}
	var got internal.ElementsReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("want the report, got %q: %v", out, err)
	}

	return got
}

// changing is m with text in place of the first old in src, the source of a.go.
func changing(src, old, text string, m stubMutant) stubMutant {
	from := strings.Index(src, old)
	m.change = mutator.Change{File: "a.go", Text: text, Source: []byte(src), From: from, To: from + len(old)}

	return m
}

func TestElementsReport(t *testing.T) {
	defer viper.Reset()
	src := "package pkg\n\nfunc F(a int) bool {\n\treturn a < 1\n}\n"
	results := report.Results{
		Module: "example.com", CallingDir: "pkg",
		Mutants: []mutator.Mutator{
			changing(src, "<", ">=", stubMutant{id: "second", status: mutator.Killed, mutantType: mutator.ConditionalsNegation,
				testsRun: []string{"example.com/pkg.TestF", "example.com/v2.x/other.TestG"}, killedBy: []string{"example.com/pkg.TestF"},
				outcome: mutator.Outcome{Elapsed: 1500 * time.Millisecond}}),
			changing(src, "<", "<=", stubMutant{id: "same place", status: mutator.Lived, mutantType: mutator.ConditionalsBoundary}),
			changing(src, "return", "x", stubMutant{id: "earlier in the line", status: mutator.Lived, mutantType: mutator.ConditionalsBoundary}),
			changing(src, "a int", "y", stubMutant{id: "zero", status: mutator.Lived, mutantType: mutator.ConditionalsBoundary}),
		},
	}

	got := elementsJSON(t, results)

	if got.Config == nil {
		t.Error("want the config")
	}
	got.Config = nil
	want := internal.ElementsReport{
		SchemaVersion: "2",
		Thresholds:    internal.ElementsThresholds{High: 80, Low: 60},
		Framework:     internal.ElementsFramework{Name: "Gremlins", Branding: internal.ElementsBranding{HomepageURL: "https://gremlins.dev"}},
		Files: map[string]internal.ElementsFile{"pkg/a.go": {Language: "go", Source: src, Mutants: []internal.ElementsMutant{
			{ID: "zero", MutatorName: "CONDITIONALS_BOUNDARY", Replacement: "y", Status: "Survived", Location: span(3, 8, 13)},
			{ID: "earlier in the line", MutatorName: "CONDITIONALS_BOUNDARY", Replacement: "x", Status: "Survived", Location: span(4, 2, 8)},
			{ID: "same place", MutatorName: "CONDITIONALS_BOUNDARY", Replacement: "<=", Status: "Survived", Location: span(4, 11, 12)},
			{ID: "second", MutatorName: "CONDITIONALS_NEGATION", Replacement: ">=", Status: "Killed", Location: span(4, 11, 12), Duration: 1500,
				CoveredBy: []string{"example.com/pkg.TestF", "example.com/v2.x/other.TestG"}, KilledBy: []string{"example.com/pkg.TestF"}},
		}}},
		TestFiles: map[string]internal.ElementsTestFile{
			"example.com/pkg/*_test.go":        {Tests: []internal.ElementsTest{{ID: "example.com/pkg.TestF", Name: "TestF"}}},
			"example.com/v2.x/other/*_test.go": {Tests: []internal.ElementsTest{{ID: "example.com/v2.x/other.TestG", Name: "TestG"}}},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
}

func span(line, from, to int) internal.ElementsLocation {
	return internal.ElementsLocation{Start: internal.ElementsPosition{Line: line, Column: from}, End: internal.ElementsPosition{Line: line, Column: to}}
}

func TestElementsReportStatuses(t *testing.T) {
	defer viper.Reset()
	timeout := mutator.Outcome{Reason: mutator.ReasonTimeout}
	tests := []struct {
		mutant       stubMutant
		want, reason string
	}{
		{mutant: stubMutant{status: mutator.Killed}, want: "Killed"},
		{mutant: stubMutant{status: mutator.Lived}, want: "Survived"},
		{mutant: stubMutant{status: mutator.NotCovered, coverageReason: "in a const"}, want: "NoCoverage", reason: "in a const"},
		{mutant: stubMutant{status: mutator.TimedOut, outcome: timeout}, want: "Timeout", reason: "timeout"},
		{mutant: stubMutant{status: mutator.RunTimedOut, outcome: timeout}, want: "Timeout", reason: "RUN TIMED OUT: timeout"},
		{mutant: stubMutant{status: mutator.NotViable}, want: "CompileError"},
		{mutant: stubMutant{status: mutator.Errored, outcome: mutator.Outcome{Reason: mutator.ReasonSignal, Detail: "killed"}}, want: "RuntimeError", reason: "signal: killed"},
		{mutant: stubMutant{status: mutator.Flaky}, want: "RuntimeError", reason: "FLAKY"},
		{mutant: stubMutant{status: mutator.Skipped}, want: "Ignored"},
		{mutant: stubMutant{status: mutator.Equivalent}, want: "Ignored", reason: "EQUIVALENT"},
		{mutant: stubMutant{status: mutator.Runnable}, want: "Pending"},
	}
	if len(tests) != len(mutator.Statuses) {
		t.Errorf("want each of the %d statuses tested, got %d", len(mutator.Statuses), len(tests))
	}
	for _, tt := range tests {
		t.Run(tt.mutant.status.String(), func(t *testing.T) {
			// The lived one gives a run whose others have no verdict one.
			src := "package pkg\n"
			mutants := []mutator.Mutator{changing(src, "package", "", tt.mutant), changing(src, "pkg", "", stubMutant{status: mutator.Lived})}

			got := elementsJSON(t, report.Results{CallingDir: "pkg", Mutants: mutants}).Files["pkg/a.go"].Mutants[0]

			if got.Status != tt.want || got.StatusReason != tt.reason {
				t.Errorf("want %s, %q, got %s, %q", tt.want, tt.reason, got.Status, got.StatusReason)
			}
		})
	}
}

// The viewer puts Replacement in place of Location, counting UTF-16 units.
func TestElementsReportShowsWhereEachMutantIs(t *testing.T) {
	defer viper.Reset()
	tests := []struct {
		name, src, old string
		want           internal.ElementsLocation
	}{
		{name: "the start of the file", src: "a < b", old: "a", want: span(1, 1, 2)},
		{name: "the end of the file", src: "a < b", old: "b", want: span(1, 5, 6)},
		{name: "a CRLF line", src: "x\r\na < b\r\n", old: "<", want: span(2, 3, 4)},
		// é is two bytes and one unit, the bird four bytes and two units.
		{name: "after wide characters", src: "\"é🐦\" < b", old: "<", want: span(1, 7, 8)},
		{name: "over several lines", src: "é = a ||\nb", old: "a ||\nb", want: internal.ElementsLocation{
			Start: internal.ElementsPosition{Line: 1, Column: 5}, End: internal.ElementsPosition{Line: 2, Column: 2},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := changing(tt.src, tt.old, "new", stubMutant{status: mutator.Lived})
			// A //line directive without a column gives a position like this one.
			m.position = token.Position{Filename: "a.y", Line: 90}

			files := elementsJSON(t, report.Results{CallingDir: "pkg", Mutants: []mutator.Mutator{m}}).Files

			if len(files) != 1 || len(files["pkg/a.go"].Mutants) != 1 {
				t.Fatalf("want the mutant in the file it changes, got %+v", files)
			}
			if diff := cmp.Diff(tt.want, files["pkg/a.go"].Mutants[0].Location); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// In these formats a report with no mutants reads as code with none, so a run
// that failed before it had any writes none.
func TestNoReportThatCannotSayWhyItIsEmpty(t *testing.T) {
	defer viper.Reset()
	cause := errors.New("exit status 1")
	for _, format := range []string{"elements", "html", "sarif"} {
		viper.Set(configuration.UnleashOutputKey, report.Stdout)
		viper.Set(configuration.UnleashOutputFormatKey, format)
		out := &bytes.Buffer{}
		restore := report.SetStdout(out)
		err := report.BaselineFailed(report.Results{}, cause)
		restore()
		if !errors.Is(err, cause) || out.Len() != 0 {
			t.Errorf("%s: want the cause and no report, got %v and %q", format, err, out)
		}

		restore = report.SetStdout(out)
		_, err = doLogged(t, report.Results{DiffUnmatched: []string{"a.go"}})
		restore()
		if err == nil || out.Len() != 0 {
			t.Errorf("%s: want an error for a diff that matched no file and no report, got %v and %q", format, err, out)
		}
	}
}

// The page must work with no other file and no network, whatever the source holds.
func TestHTMLReport(t *testing.T) {
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.html")
	viper.Set(configuration.UnleashOutputKey, output)
	src := "package pkg\n\nconst s = \"</script><script>alert(1)</script>\"\n"
	m := changing(src, "s", "<", stubMutant{id: "one", status: mutator.Lived})
	if _, err := doLogged(t, report.Results{CallingDir: "pkg", Mutants: []mutator.Mutator{m}}); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(output) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := os.ReadFile("viewer/mutation-test-elements.js")
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	if !strings.HasPrefix(page, "<!DOCTYPE html>") || !strings.Contains(page, string(viewer)) {
		t.Error("want an HTML page that holds the viewer")
	}
	_, comment, _ := strings.Cut(page, "<!--")
	comment, _, _ = strings.Cut(comment, "-->")
	for _, name := range []string{"viewer/THIRD_PARTY_NOTICES", "viewer/LICENSE"} {
		notice, err := os.ReadFile(name) //nolint:gosec // a file of this package
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(comment, string(notice)) {
			t.Errorf("want all of %s in a comment of the page", name)
		}
	}
	if strings.Contains(page, "<script src") || strings.Contains(page, "alert(1)</script>") {
		t.Error("want no script but the page's own")
	}
	_, rest, _ := strings.Cut(page, `document.querySelector("mutation-test-report-app").report = `)
	raw, _, _ := strings.Cut(rest, ";</script>")
	var got internal.ElementsReport
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("want the report in the page, got %q: %v", raw, err)
	}
	if f := got.Files["pkg/a.go"]; f.Source != src || len(f.Mutants) != 1 {
		t.Errorf("want the source and its mutant, got %+v", f)
	}
}
