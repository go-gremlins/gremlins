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
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/report"
)

// workingDir moves the test to an empty directory and returns a func that makes
// a path in it absolute.
func workingDir(t *testing.T) func(string) string {
	t.Helper()
	t.Chdir(t.TempDir())

	return func(path string) string {
		abs, err := filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}

		return abs
	}
}

func TestOutputs(t *testing.T) {
	abs := workingDir(t)
	one := func(format, path string) []report.Output {
		return []report.Output{{Format: format, Path: path}}
	}
	both := []report.Output{{Format: "json", Path: abs("a.json")}, {Format: "sarif", Path: abs("b.sarif")}}
	tests := []struct {
		name  string
		value any
		want  []report.Output
	}{
		{name: "unset"},
		{name: "empty", value: ""},
		{name: "an empty list", value: []string{}},
		{name: "a list of nothing", value: []string{""}},
		{name: "an empty value before a file", value: []string{"", "a.json"}, want: one("json", abs("a.json"))},
		{name: "JSON by its extension", value: "report.json", want: one("json", abs("report.json"))},
		{name: "any other extension is JSON", value: "report.out", want: one("json", abs("report.out"))},
		{name: "JSON Lines by its extension", value: "r.jsonl", want: one("jsonl", abs("r.jsonl"))},
		{name: "HTML by its extension", value: "r.html", want: one("html", abs("r.html"))},
		{name: "HTML by its short extension", value: "r.htm", want: one("html", abs("r.htm"))},
		{name: "SARIF by its extension", value: "r.sarif", want: one("sarif", abs("r.sarif"))},
		{name: "stdout is JSON", value: "-", want: one("json", report.Stdout)},
		{name: "a type on stdout", value: "jsonl=-", want: one("jsonl", report.Stdout)},
		{name: "a file named -", value: "./-", want: one("json", abs("-"))},
		{name: "the type wins over the extension", value: "json=r.jsonl", want: one("json", abs("r.jsonl"))},
		{name: "a type without an extension", value: "elements=m.json", want: one("elements", abs("m.json"))},
		{name: "a = after the type", value: "json=a=b", want: one("json", abs("a=b"))},
		{name: "a file with a =", value: "./a=b.json", want: one("json", abs("a=b.json"))},
		{name: "a file with a = in a directory", value: "out/a=b.json", want: one("json", abs("out/a=b.json"))},
		{name: "a file with a space", value: "my report.json", want: one("json", abs("my report.json"))},
		{name: "a list from the configuration file", value: []any{"a.json", "b.sarif"}, want: both},
		{name: "a list from the flag", value: []string{"a.json", "b.sarif"}, want: both},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer viper.Reset()
			viper.Set(configuration.UnleashOutputKey, tt.value)

			got, err := report.Outputs()
			if err != nil {
				t.Fatal(err)
			}

			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

func TestOutputsRefuses(t *testing.T) {
	abs := workingDir(t)
	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "an unknown type", value: "srif=x", want: `--output srif=x: unknown type "srif", want json, jsonl, elements, html or sarif; write ./srif=x for a file of that name`},
		{name: "a type without a file", value: "json=", want: "--output json=: name the file to write, or - for standard output"},
		{name: "stdout twice", value: []string{"-", "jsonl=-"}, want: "--output: only one output can go to standard output"},
		{name: "a file twice", value: []string{"a.json", "sarif=./a.json"}, want: "--output: two outputs name " + abs("a.json")},
		// "- sarif: x" in place of "- sarif=x" must not read as no output.
		{name: "a list of something else", value: []any{map[string]any{"sarif": "x"}}, want: "unleash.output: want a file or a list of files"},
		{name: "something else", value: map[string]any{"sarif": "x"}, want: "unleash.output: want a file or a list of files"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer viper.Reset()
			viper.Set(configuration.UnleashOutputKey, tt.value)

			got, err := report.Outputs()

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want an error with %q, got %v and %v", tt.want, got, err)
			}
		})
	}
}

// The run stores its outputs back in the configuration once they are absolute.
func TestOutputReadsBack(t *testing.T) {
	abs := workingDir(t)
	for _, want := range []report.Output{{Format: "sarif", Path: abs("a=b.json")}, {Format: "jsonl", Path: report.Stdout}} {
		t.Run(want.Format, func(t *testing.T) {
			defer viper.Reset()
			viper.Set(configuration.UnleashOutputKey, want.String())

			got, err := report.Outputs()

			if diff := cmp.Diff([]report.Output{want}, got); diff != "" || err != nil {
				t.Error(diff, err)
			}
		})
	}
}
