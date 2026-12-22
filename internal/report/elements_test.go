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
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
	"github.com/go-gremlins/gremlins/internal/report/internal"
)

// elementsRoot is a module whose pkg/a.go holds src.
func elementsRoot(t *testing.T, src string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "pkg"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "a.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	return root
}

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

// at is a mutant on the token between two columns of a line of a.go.
func at(line, column, end int, m stubMutant) stubMutant {
	m.position = token.Position{Filename: "a.go", Line: line, Column: column, Offset: line*100 + column}
	m.endPosition = token.Position{Filename: "a.go", Line: line, Column: end, Offset: line*100 + end}

	return m
}

func TestElementsReport(t *testing.T) {
	defer viper.Reset()
	src := "package pkg\n\nfunc F(a int) bool {\n\treturn a < 1\n}\n"
	results := report.Results{
		Module: "example.com", Root: elementsRoot(t, src), CallingDir: "pkg",
		Mutants: []mutator.Mutator{
			at(4, 11, 12, stubMutant{id: "second", status: mutator.Killed, mutantType: mutator.ConditionalsNegation, replacement: ">=",
				testsRun: []string{"example.com/pkg.TestF", "example.com/v2.x/other.TestG"}, killedBy: []string{"example.com/pkg.TestF"},
				outcome: mutator.Outcome{Elapsed: 1500 * time.Millisecond}}),
			at(1, 1, 2, stubMutant{id: "first", status: mutator.Lived, mutantType: mutator.ConditionalsBoundary, replacement: "<="}),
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
			{ID: "first", MutatorName: "CONDITIONALS_BOUNDARY", Replacement: "<=", Status: "Survived", Location: span(1, 1, 2)},
			{ID: "second", MutatorName: "CONDITIONALS_NEGATION", Replacement: ">=", Status: "Killed", Location: span(4, 11, 12), Duration: 1500,
				CoveredBy: []string{"example.com/pkg.TestF", "example.com/v2.x/other.TestG"}, KilledBy: []string{"example.com/pkg.TestF"}},
		}}},
		TestFiles: map[string]internal.ElementsTestFile{
			"example.com/pkg":        {Tests: []internal.ElementsTest{{ID: "example.com/pkg.TestF", Name: "TestF"}}},
			"example.com/v2.x/other": {Tests: []internal.ElementsTest{{ID: "example.com/v2.x/other.TestG", Name: "TestG"}}},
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
		{mutant: stubMutant{status: mutator.Runnable}, want: "Pending"},
	}
	if len(tests) != len(mutator.Statuses) {
		t.Errorf("want each of the %d statuses tested, got %d", len(mutator.Statuses), len(tests))
	}
	root := elementsRoot(t, "package pkg\n")
	for _, tt := range tests {
		t.Run(tt.mutant.status.String(), func(t *testing.T) {
			// The lived one gives a run whose others have no verdict one.
			mutants := []mutator.Mutator{at(1, 1, 2, tt.mutant), at(1, 2, 3, stubMutant{status: mutator.Lived})}

			got := elementsJSON(t, report.Results{Root: root, CallingDir: "pkg", Mutants: mutants}).Files["pkg/a.go"].Mutants[0]

			if got.Status != tt.want || got.StatusReason != tt.reason {
				t.Errorf("want %s, %q, got %s, %q", tt.want, tt.reason, got.Status, got.StatusReason)
			}
		})
	}
}

// The viewer puts Replacement in place of Location, so the two together must
// give the code that was tested.
func TestElementsReportShowsWhatEachMutantChanged(t *testing.T) {
	defer viper.Reset()
	tests := []struct {
		name, src, original, mutated, replacement string
		column, end                               int
		want                                      internal.ElementsLocation
		wantReplacement                           string
	}{
		{
			name: "the token", src: "a < b", original: "a < b", mutated: "a >= b", replacement: ">=",
			column: 3, end: 4, want: span(1, 3, 4), wantReplacement: ">=",
		},
		{
			name: "a token kept in part is replaced whole", src: "a < b", original: "a < b", mutated: "a <= b", replacement: "<=",
			column: 3, end: 4, want: span(1, 3, 4), wantReplacement: "<=",
		},
		{
			name: "with the parentheses the swap needs", src: "x := a || b || c", original: "x := a || b || c", mutated: "x := (a || b) && c", replacement: "&&",
			column: 13, end: 15, want: span(1, 6, 15), wantReplacement: "(a || b) &&",
		},
		{
			name: "with a parenthesis after it", src: "a && b || c", original: "a && b || c", mutated: "a && (b && c)", replacement: "&&",
			column: 8, end: 10, want: span(1, 6, 12), wantReplacement: "(b && c)",
		},
		{
			name: "a mutant that did not run", src: "a < b", replacement: ">=",
			column: 3, end: 4, want: span(1, 3, 4), wantReplacement: ">=",
		},
		{
			name: "a change over several lines shows its token", src: "a ||\nb", original: "a ||\nb", mutated: "(a &&\nb)", replacement: "&&",
			column: 3, end: 5, want: span(1, 3, 5), wantReplacement: "&&",
		},
		{
			name: "a CRLF line", src: "a < b\r\n", original: "a < b\r\n", mutated: "a >= b\r\n", replacement: ">=",
			column: 3, end: 4, want: span(1, 3, 4), wantReplacement: ">=",
		},
		{
			// é is two bytes and one unit, the bird four bytes and two units.
			name: "columns count UTF-16 units", src: "\"é🐦\" < b", original: "\"é🐦\" < b", mutated: "\"é🐦\" >= b", replacement: ">=",
			column: 10, end: 11, want: span(1, 7, 8), wantReplacement: ">=",
		},
		{
			name: "a token that ends a line with wide characters", src: "\"é\" ||\nb", replacement: "&&",
			column: 6, end: 8, want: span(1, 5, 7), wantReplacement: "&&",
		},
		{
			name: "a position past the end of the line", src: "a", replacement: ">=",
			column: 9, end: 10, want: span(1, 9, 10), wantReplacement: ">=",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := at(1, tt.column, tt.end, stubMutant{
				status: mutator.Lived, replacement: tt.replacement,
				originSnippet: []byte(tt.original), mutatedSnippet: []byte(tt.mutated),
			})

			got := elementsJSON(t, report.Results{Root: elementsRoot(t, tt.src), CallingDir: "pkg", Mutants: []mutator.Mutator{m}}).Files["pkg/a.go"].Mutants[0]

			if diff := cmp.Diff(tt.want, got.Location); diff != "" {
				t.Error(diff)
			}
			if got.Replacement != tt.wantReplacement {
				t.Errorf("want %q in its place, got %q", tt.wantReplacement, got.Replacement)
			}
		})
	}
}

// A //line directive can move a mutant to a file, or a line, that is not there.
func TestElementsReportWithoutTheSource(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashOutputKey, report.Stdout)
	viper.Set(configuration.UnleashOutputFormatKey, "elements")
	out, logged := &bytes.Buffer{}, &bytes.Buffer{}
	defer report.SetStdout(out)()
	log.Init(io.Discard, logged)
	defer log.Reset()
	gone := at(1, 1, 2, stubMutant{id: "gone", status: mutator.Lived})
	gone.position.Filename = "a.y"
	mutants := []mutator.Mutator{gone, at(90, 1, 2, stubMutant{id: "far", status: mutator.Lived, replacement: "<",
		originSnippet: []byte("a"), mutatedSnippet: []byte("b")})}

	if err := report.Do(report.Results{Root: elementsRoot(t, "package pkg\n"), CallingDir: "pkg", Mutants: mutants}); err != nil {
		t.Fatal(err)
	}

	var got internal.ElementsReport
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Files) != 1 || got.Files["pkg/a.go"].Mutants[0].Location != span(90, 1, 2) {
		t.Errorf("want only the file that is there, with its mutant where it says, got %+v", got.Files)
	}
	if !strings.Contains(logged.String(), "1 mutant(s) left out of the report") {
		t.Errorf("want a warning, got %q", logged)
	}
}

// In these formats a report with no mutants reads as code with none, so a
// failed baseline writes none.
func TestBaselineFailedWritesNoReportItCannotExplain(t *testing.T) {
	defer viper.Reset()
	cause := errors.New("exit status 1")
	for _, format := range []string{"elements", "html"} {
		viper.Set(configuration.UnleashOutputKey, report.Stdout)
		viper.Set(configuration.UnleashOutputFormatKey, format)
		out := &bytes.Buffer{}
		restore := report.SetStdout(out)
		err := report.BaselineFailed(report.Results{}, cause)
		restore()
		if !errors.Is(err, cause) || out.Len() != 0 {
			t.Errorf("%s: want the cause and no report, got %v and %q", format, err, out)
		}
	}
}

// The page must work with no other file and no network, whatever the source holds.
func TestHTMLReport(t *testing.T) {
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.html")
	viper.Set(configuration.UnleashOutputKey, output)
	src := "package pkg\n\nconst s = \"</script><script>alert(1)</script>\"\n"
	m := at(3, 7, 8, stubMutant{id: "one", status: mutator.Lived, replacement: "<"})
	if _, err := doLogged(t, report.Results{Root: elementsRoot(t, src), CallingDir: "pkg", Mutants: []mutator.Mutator{m}}); err != nil {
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
