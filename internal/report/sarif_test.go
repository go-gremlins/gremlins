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
	"encoding/json"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

// sarifRun returns the only run of the SARIF report of results.
func sarifRun(t *testing.T, results report.Results) map[string]any {
	t.Helper()
	defer viper.Reset()
	output := filepath.Join(t.TempDir(), "report.sarif")
	viper.Set(configuration.UnleashOutputKey, output)
	if _, err := doLogged(t, results); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output) //nolint:gosec // the test's own output
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Schema  string           `json:"$schema"`
		Version string           `json:"version"`
		Runs    []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Schema != "https://json.schemastore.org/sarif-2.1.0.json" || got.Version != "2.1.0" || len(got.Runs) != 1 {
		t.Fatalf("want one SARIF 2.1.0 run, got %s", data)
	}

	return got.Runs[0]
}

func TestSARIFReport(t *testing.T) {
	src := "package calc\n\nfunc F(s string, a int) bool { return s == \"é🐦\" || a >= 1 }\n"
	survivor := changing(src, "a >= 1", "(a > 1)", stubMutant{
		id: "calc/a #1.go:F:CONDITIONALS_BOUNDARY#1", status: mutator.Lived, mutantType: mutator.ConditionalsBoundary,
		// A //line directive without a column gives a position like this one.
		position: token.Position{Filename: "a.y", Offset: strings.Index(src, ">="), Line: 90},
	})
	survivor.change.File = "a #1.go"
	survivor.change.Old, survivor.change.New = token.GEQ, token.GTR
	repo := t.TempDir()
	for _, dir := range []string{".git", filepath.Join("services", "api")} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct{ root, wantDir string }{
		"paths start at the repository root":                {root: filepath.Join(repo, "services", "api"), wantDir: "services/api/calc"},
		"paths start at the module root without repository": {root: t.TempDir(), wantDir: "calc"},
	} {
		t.Run(name, func(t *testing.T) {
			run := sarifRun(t, report.Results{Root: tc.root, CallingDir: "calc", Mutants: []mutator.Mutator{
				stubMutant{status: mutator.Killed, position: fakePosition},
				stubMutant{status: mutator.NotCovered, position: fakePosition},
				survivor,
			}})

			want := []any{map[string]any{
				"ruleId":              "CONDITIONALS_BOUNDARY",
				"message":             map[string]any{"text": "Tests passed after changing >= to >."},
				"partialFingerprints": map[string]any{"primaryLocationLineHash": "calc/a #1.go:F:CONDITIONALS_BOUNDARY#1"},
				"locations": []any{map[string]any{"physicalLocation": map[string]any{
					"artifactLocation": map[string]any{"uri": tc.wantDir + "/a%20%231.go"},
					"region":           map[string]any{"startLine": 3.0, "startColumn": 55.0, "endLine": 3.0, "endColumn": 57.0},
				}}},
			}}
			if diff := cmp.Diff(want, run["results"]); diff != "" {
				t.Errorf("SARIF results (-want +got):\n%s", diff)
			}
			// é is one unit and the bird two.
			if run["columnKind"] != "utf16CodeUnits" {
				t.Errorf("want columns in UTF-16 code units, got %v", run["columnKind"])
			}
		})
	}
}

// A mutant that replaces an expression is reported at the whole expression.
func TestSARIFReportOfAReplacedExpression(t *testing.T) {
	src := "package calc\n\nfunc F(a, b bool) bool {\n\treturn(a &&\n\t\tb)\n}\n"
	survivor := changing(src, "(a &&\n\t\tb)", " true", stubMutant{
		status: mutator.Lived, mutantType: mutator.ReturnBool,
		position: token.Position{Offset: strings.Index(src, "return(")},
	})

	results, _ := sarifRun(t, report.Results{Mutants: []mutator.Mutator{survivor}})["results"].([]any)

	if len(results) != 1 {
		t.Fatalf("want one result, got %v", results)
	}
	got, _ := results[0].(map[string]any)
	want := map[string]any{"text": "Tests passed after changing (a && b) to true."}
	if diff := cmp.Diff(want, got["message"]); diff != "" {
		t.Errorf("message (-want +got):\n%s", diff)
	}
	location, _ := json.Marshal(got["locations"])
	if region := `"region":{"endColumn":5,"endLine":5,"startColumn":8,"startLine":4}`; !strings.Contains(string(location), region) {
		t.Errorf("want %s, got %s", region, location)
	}
}

// A SARIF message reads a[i](x) as a link and {0} as a placeholder.
func TestSARIFReportEscapesTheSource(t *testing.T) {
	for name, tc := range map[string]struct{ expr, text, want string }{
		"link":                {"preds[i](x)", "true", `preds\[i\](x) to true`},
		"brackets, no link":   {"xs[i]", "true", "xs[i] to true"},
		"braces":              {"has(T{0})", "false", "has(T{{0}}) to false"},
		"both sides, 2 lines": {"p[i](\n\t\tT{})", "true || (p[i](\n\t\tT{}))", `p\[i\]( T{{}}) to true || (p\[i\]( T{{}}))`},
	} {
		t.Run(name, func(t *testing.T) {
			survivor := changing("package calc\n\nfunc F() bool { return "+tc.expr+" }\n", tc.expr, tc.text, stubMutant{
				status: mutator.Lived, mutantType: mutator.ReturnBool, position: fakePosition,
			})

			results, _ := sarifRun(t, report.Results{Mutants: []mutator.Mutator{survivor}})["results"].([]any)

			if len(results) != 1 {
				t.Fatalf("want one result, got %v", results)
			}
			got, _ := results[0].(map[string]any)
			if diff := cmp.Diff(map[string]any{"text": "Tests passed after changing " + tc.want + "."}, got["message"]); diff != "" {
				t.Errorf("message (-want +got):\n%s", diff)
			}
		})
	}
}

// SARIF asks for an empty array when nothing was found, and null means no analysis.
func TestSARIFReportWithoutSurvivors(t *testing.T) {
	run := sarifRun(t, report.Results{})
	if results, ok := run["results"].([]any); !ok || len(results) != 0 {
		t.Errorf("want an empty results array, got %v", run["results"])
	}
}

func TestSARIFReportIsTheSameWhateverMutantFinishesFirst(t *testing.T) {
	src := "package calc\n"
	first := changing(src, "calc", "", stubMutant{id: "calc/a.go:F:ARITHMETIC_BASE#1", status: mutator.Lived})
	second := changing(src, "calc", "", stubMutant{id: "calc/b.go:F:ARITHMETIC_BASE#1", status: mutator.Lived})

	want := sarifRun(t, report.Results{Mutants: []mutator.Mutator{first, second}})
	got := sarifRun(t, report.Results{Mutants: []mutator.Mutator{second, first}})

	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("want the same report (-in order +reversed):\n%s", diff)
	}
}

func TestSARIFReportHasARuleForEveryMutator(t *testing.T) {
	data, err := json.Marshal(sarifRun(t, report.Results{}))
	if err != nil {
		t.Fatal(err)
	}
	type text struct{ Text, Markdown string }
	var run struct {
		Tool struct {
			Driver struct {
				Name  string
				Rules []struct {
					ID, HelpURI                             string
					ShortDescription, FullDescription, Help text
				}
			}
		}
	}
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatal(err)
	}
	if run.Tool.Driver.Name != "Gremlins" {
		t.Errorf("want the tool named Gremlins, got %q", run.Tool.Driver.Name)
	}
	rules := run.Tool.Driver.Rules
	if len(rules) != len(mutator.Types) {
		t.Fatalf("want %d rules, got %d", len(mutator.Types), len(rules))
	}
	for i, mt := range mutator.Types {
		r := rules[i]
		if r.ID != mt.String() || r.ShortDescription.Text == "" || r.FullDescription.Text == "" {
			t.Errorf("want %s described, got %+v", mt, r)
		}
		if !strings.Contains(r.Help.Text, r.HelpURI) || !strings.Contains(r.Help.Markdown, "("+r.HelpURI+")") {
			t.Errorf("%s: want its help to link %s, got %+v", mt, r.HelpURI, r.Help)
		}
		page := path.Base(r.HelpURI)
		if _, err := os.Stat("../../docs/docs/usage/mutations/" + page + ".md"); err != nil || r.HelpURI != "https://gremlins.dev/latest/usage/mutations/"+page+"/" {
			t.Errorf("%s: want a link to a page of the docs, got %s: %v", mt, r.HelpURI, err)
		}
	}
}
