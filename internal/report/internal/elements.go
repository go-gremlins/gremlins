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

package internal

// ElementsSchemaVersion is the major version of the mutation testing report
// schema the types below follow:
// https://github.com/stryker-mutator/mutation-testing-elements/tree/master/packages/report-schema
const ElementsSchemaVersion = "2"

// ElementsReport is a run in the mutation-testing-elements format.
//
//nolint:tagliatelle // the schema's own names
type ElementsReport struct {
	SchemaVersion string                      `json:"schemaVersion"`
	Thresholds    ElementsThresholds          `json:"thresholds"`
	Framework     ElementsFramework           `json:"framework"`
	Files         map[string]ElementsFile     `json:"files"`
	TestFiles     map[string]ElementsTestFile `json:"testFiles,omitempty"`
	Config        map[string]any              `json:"config,omitempty"`
}

// ElementsThresholds are the scores from which a file shows as good (High) or
// passable (Low).
type ElementsThresholds struct {
	High int `json:"high"`
	Low  int `json:"low"`
}

// ElementsFramework names the tool that wrote the report.
type ElementsFramework struct {
	Name     string           `json:"name"`
	Branding ElementsBranding `json:"branding"`
}

// ElementsBranding links to the tool that wrote the report.
//
//nolint:tagliatelle // the schema's own names
type ElementsBranding struct {
	HomepageURL string `json:"homepageUrl"`
}

// ElementsFile is a source file, whole, with its mutants.
type ElementsFile struct {
	Language string           `json:"language"`
	Source   string           `json:"source"`
	Mutants  []ElementsMutant `json:"mutants"`
}

// ElementsMutant is a mutant: Replacement stands for the source at Location.
//
//nolint:tagliatelle // the schema's own names
type ElementsMutant struct {
	ID           string           `json:"id"`
	MutatorName  string           `json:"mutatorName"`
	Replacement  string           `json:"replacement"`
	Status       string           `json:"status"`
	StatusReason string           `json:"statusReason,omitempty"`
	CoveredBy    []string         `json:"coveredBy,omitempty"`
	KilledBy     []string         `json:"killedBy,omitempty"`
	Location     ElementsLocation `json:"location"`
	// Duration is in milliseconds.
	Duration float64 `json:"duration,omitempty"`
}

// ElementsLocation is a range of source; End is just past it.
type ElementsLocation struct {
	Start ElementsPosition `json:"start"`
	End   ElementsPosition `json:"end"`
}

// ElementsPosition counts from 1, columns in UTF-16 code units.
type ElementsPosition struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// ElementsTestFile is a group of tests: for Gremlins, those of a package.
type ElementsTestFile struct {
	Tests []ElementsTest `json:"tests"`
}

// ElementsTest is a test that the mutants' CoveredBy and KilledBy name by ID.
type ElementsTest struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
