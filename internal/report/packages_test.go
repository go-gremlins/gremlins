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
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

const modName = "example.com/app"

// moduleTree writes a module whose packages are the root, internal/billing,
// internal/billing/tax and internal/api, plus folders the go command skips.
func moduleTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := []string{
		"go.mod",
		"main.go",
		"internal/billing/billing.go",
		"internal/billing/tax/tax.go",
		"internal/api/api.go",
		"internal/api/testdata/fixture/fixture.go",
		"vendor/example.com/dep/dep.go",
		".hidden/hidden.go",
		"_skipped/skipped.go",
		"nested/go.mod",
		"nested/nested.go",
		"docs/README.md",
	}
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("package x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func setPackages(t *testing.T, packages map[string]any) {
	t.Helper()
	viper.Set(configuration.UnleashThresholdPackagesKey, packages)
	t.Cleanup(viper.Reset)
}

func TestCheckThresholds(t *testing.T) {
	testCases := []struct {
		packages     map[string]any
		minMutants   any
		name         string
		wantContains []string
	}{
		{name: "no packages map"},
		{name: "an exact key", packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100}}},
		{name: "the module root", packages: map[string]any{modName: map[string]any{"mutant-coverage": 100.0}}},
		{name: "a subtree", packages: map[string]any{modName + "/internal/...": map[string]any{"efficacy": 100}}},
		{name: "a subtree from the module root", packages: map[string]any{modName + "/...": map[string]any{"efficacy": 100}}},
		{name: "a key that differs in case", packages: map[string]any{"Example.com/App/internal/API": map[string]any{"efficacy": 100}}},
		{name: "a package listed with no override", packages: map[string]any{modName + "/internal/api": nil}},
		{name: "a minimum count of mutants", minMutants: 3},
		{
			name:         "a key outside the module",
			packages:     map[string]any{"example.com/other/x": map[string]any{"efficacy": 100}},
			wantContains: []string{`"example.com/other/x" matches no package in module example.com/app`},
		},
		{
			name:         "a key whose module path only shares a prefix",
			packages:     map[string]any{"example.com/application": map[string]any{"efficacy": 100}},
			wantContains: []string{`"example.com/application" matches no package`},
		},
		{
			name: "every key that matches nothing is named",
			packages: map[string]any{
				modName + "/internal/nope":     map[string]any{"efficacy": 100},
				modName + "/internal/bill":     map[string]any{"efficacy": 100},
				modName + "/internal/billing":  map[string]any{"efficacy": 100},
				modName + "/docs/...":          map[string]any{"efficacy": 100},
				modName + "/internal/api/test": map[string]any{"efficacy": 100},
			},
			wantContains: []string{`"example.com/app/docs/..."`, `"example.com/app/internal/api/test"`, `"example.com/app/internal/bill"`, `"example.com/app/internal/nope"`},
		},
		{
			name: "folders the go command skips hold no package",
			packages: map[string]any{
				modName + "/internal/api/testdata/fixture": map[string]any{"efficacy": 100},
				modName + "/vendor/example.com/dep":        map[string]any{"efficacy": 100},
				modName + "/.hidden":                       map[string]any{"efficacy": 100},
				modName + "/_skipped":                      map[string]any{"efficacy": 100},
				modName + "/nested":                        map[string]any{"efficacy": 100},
			},
			wantContains: []string{"testdata/fixture", "vendor/example.com/dep", ".hidden", "_skipped", "/nested"},
		},
		{
			name:         "a value that is not a number",
			packages:     map[string]any{modName: map[string]any{"efficacy": "high"}},
			wantContains: []string{`example.com/app: efficacy: "high" is not a number`},
		},
		{
			name:         "a value above 100",
			packages:     map[string]any{modName: map[string]any{"mutant-coverage": 101}},
			wantContains: []string{"example.com/app: mutant-coverage: 101 is not between 0 and 100"},
		},
		{
			name:         "a value below 0",
			packages:     map[string]any{modName: map[string]any{"efficacy": -1}},
			wantContains: []string{"example.com/app: efficacy: -1 is not between 0 and 100"},
		},
		{
			name:         "an unknown override",
			packages:     map[string]any{modName: map[string]any{"efficasy": "high"}},
			wantContains: []string{`example.com/app: unknown key "efficasy", want efficacy or mutant-coverage`},
		},
		{
			name:         "a package given a number in place of its overrides",
			packages:     map[string]any{modName: 100},
			wantContains: []string{"example.com/app: want efficacy and mutant-coverage overrides, got 100"},
		},
		{
			name:         "a minimum that is not a count",
			minMutants:   -1,
			wantContains: []string{"min-mutants: -1 is not a count of mutants"},
		},
		{
			name:         "a minimum that is not a number",
			minMutants:   "some",
			wantContains: []string{`min-mutants: "some" is not a count of mutants`},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			root := moduleTree(t)
			if tc.packages != nil {
				setPackages(t, tc.packages)
			}
			if tc.minMutants != nil {
				viper.Set(configuration.UnleashThresholdMinMutantsKey, tc.minMutants)
				t.Cleanup(viper.Reset)
			}

			err := report.CheckThresholds(modName, root)

			if tc.wantContains == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, s := range tc.wantContains {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q does not contain %q", err, s)
				}
			}
		})
	}
}

func TestCheckThresholdsNamesKeysInOrder(t *testing.T) {
	setPackages(t, map[string]any{
		modName + "/z": nil,
		modName + "/a": nil,
	})

	err := report.CheckThresholds(modName, moduleTree(t))

	want := `unleash.threshold.packages: "example.com/app/a", "example.com/app/z" match no package in module example.com/app`
	if err == nil || err.Error() != want {
		t.Errorf("want %q, got %v", want, err)
	}
}

func TestCheckThresholdsUnreadableModule(t *testing.T) {
	setPackages(t, map[string]any{modName: nil})

	err := report.CheckThresholds(modName, filepath.Join(t.TempDir(), "missing"))

	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("want an error naming the module root, got %v", err)
	}
}

// Without a package threshold there is nothing to match, so the module is not
// read.
func TestCheckThresholdsWithoutPackagesReadsNoModule(t *testing.T) {
	setPackages(t, map[string]any{})

	if err := report.CheckThresholds(modName, filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Errorf("want no error, got %v", err)
	}
}

func mutantIn(file string, st mutator.Status) mutator.Mutator {
	return stubMutant{status: st, mutantType: mutator.ConditionalsNegation, position: newPosition(file, 1, 1)}
}

func TestPackageThresholds(t *testing.T) {
	const (
		billing = "internal/billing/billing.go"
		tax     = "internal/billing/tax/tax.go"
		api     = "internal/api/api.go"
	)
	halfKilled := func(file string) []mutator.Mutator {
		return []mutator.Mutator{mutantIn(file, mutator.Killed), mutantIn(file, mutator.Lived)}
	}
	testCases := []struct {
		packages   map[string]any
		callingDir string
		efficacy   float64
		coverage   float64
		minMutants int
		name       string
		mutants    []mutator.Mutator
		wantOut    []string
		wantErrOut []string
		wantCode   int
	}{
		{
			name:     "a package under its efficacy floor fails with code 10",
			packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100}},
			mutants:  append(halfKilled(billing), mutantIn(api, mutator.Killed)),
			wantOut: []string{
				"Test efficacy: 66.67% (2/3)\n",
				"Mutator coverage: 100.00% (3/3)\n",
				"example.com/app/internal/billing: efficacy 50.00% (1/2), mutator coverage 100.00% (2/2)\n",
			},
			wantErrOut: []string{"example.com/app/internal/billing: efficacy 50.00% (1/2) is below 100.00%\n"},
			wantCode:   10,
		},
		{
			name:     "a package under its coverage floor fails with code 11",
			packages: map[string]any{modName + "/internal/billing": map[string]any{"mutant-coverage": 100}},
			mutants: []mutator.Mutator{
				mutantIn(billing, mutator.Killed), mutantIn(billing, mutator.NotCovered),
				mutantIn(api, mutator.Killed), mutantIn(api, mutator.Killed), mutantIn(api, mutator.Killed),
			},
			wantOut:    []string{"example.com/app/internal/billing: efficacy 100.00% (1/1), mutator coverage 50.00% (1/2)\n"},
			wantErrOut: []string{"example.com/app/internal/billing: mutator coverage 50.00% (1/2) is below 100.00%\n"},
			wantCode:   11,
		},
		{
			name:     "efficacy comes before coverage, and every miss is named",
			packages: map[string]any{modName + "/...": map[string]any{"efficacy": 100, "mutant-coverage": 100}},
			mutants:  append(halfKilled(billing), mutantIn(api, mutator.Killed), mutantIn(api, mutator.NotCovered)),
			wantErrOut: []string{
				"example.com/app/internal/api: mutator coverage 50.00% (1/2) is below 100.00%\n",
				"example.com/app/internal/billing: efficacy 50.00% (1/2) is below 100.00%\n",
			},
			wantCode: 10,
		},
		{
			name:     "packages meeting their floors pass",
			packages: map[string]any{modName + "/internal/...": map[string]any{"efficacy": 50}},
			mutants:  append(halfKilled(billing), halfKilled(api)...),
			wantOut: []string{
				"example.com/app/internal/api: efficacy 50.00% (1/2), mutator coverage 100.00% (2/2)\n",
				"example.com/app/internal/billing: efficacy 50.00% (1/2), mutator coverage 100.00% (2/2)\n",
			},
		},
		{
			name: "the most specific key wins",
			packages: map[string]any{
				modName + "/internal/...":         map[string]any{"efficacy": 100},
				modName + "/internal/billing/...": map[string]any{"efficacy": 60},
				modName + "/internal/billing":     map[string]any{"efficacy": 40},
			},
			mutants: append(append(halfKilled(billing), halfKilled(tax)...), halfKilled(api)...),
			wantErrOut: []string{
				"example.com/app/internal/api: efficacy 50.00% (1/2) is below 100.00%\n",
				"example.com/app/internal/billing/tax: efficacy 50.00% (1/2) is below 60.00%\n",
			},
			wantCode: 10,
		},
		{
			// File names are relative to the folder the run started in.
			name:       "a run started in a package's folder holds that package to its floor",
			packages:   map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100}},
			callingDir: "internal/billing",
			mutants:    halfKilled("billing.go"),
			wantErrOut: []string{"example.com/app/internal/billing: efficacy 50.00% (1/2) is below 100.00%\n"},
			wantCode:   10,
		},
		{
			name:       "a key on the module root does not reach a run started in a subfolder",
			packages:   map[string]any{modName: map[string]any{"efficacy": 100}},
			callingDir: "internal/billing",
			mutants:    halfKilled("billing.go"),
		},
		{
			// As with the run-wide thresholds, a package with nothing scored
			// is not held, as when --diff touched none of its mutants.
			name:     "a package whose mutants were all skipped is not held",
			packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100, "mutant-coverage": 100}},
			mutants:  []mutator.Mutator{mutantIn(billing, mutator.Skipped), mutantIn(api, mutator.Killed)},
		},
		{
			name:       "a package whose mutants are all NOT COVERED still fails its coverage floor",
			packages:   map[string]any{modName + "/internal/billing": map[string]any{"mutant-coverage": 100}},
			mutants:    []mutator.Mutator{mutantIn(billing, mutator.NotCovered), mutantIn(api, mutator.Killed)},
			wantErrOut: []string{"example.com/app/internal/billing: mutator coverage 0.00% (0/1) is below 100.00%\n"},
			wantCode:   11,
		},
		{
			// As in the run-wide scores, a kill that did not repeat counts
			// toward neither.
			name:     "a FLAKY mutant counts toward neither package score",
			packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100, "mutant-coverage": 100}},
			mutants:  []mutator.Mutator{mutantIn(billing, mutator.Killed), mutantIn(billing, mutator.Flaky)},
			wantOut:  []string{"example.com/app/internal/billing: efficacy 100.00% (1/1), mutator coverage 100.00% (1/1)\n"},
		},
		{
			name:     "an EQUIVALENT mutant counts as covered, not toward efficacy",
			packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100, "mutant-coverage": 60}},
			mutants: []mutator.Mutator{
				mutantIn(billing, mutator.Killed), mutantIn(billing, mutator.Equivalent), mutantIn(billing, mutator.NotCovered),
			},
			wantOut: []string{"example.com/app/internal/billing: efficacy 100.00% (1/1), mutator coverage 66.67% (2/3)\n"},
		},
		{
			name:     "an exact key does not reach a subpackage",
			packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100}},
			mutants:  append([]mutator.Mutator{mutantIn(billing, mutator.Killed)}, halfKilled(tax)...),
		},
		{
			name:       "a subtree key reaches the package itself, not a sibling sharing its prefix",
			packages:   map[string]any{modName + "/internal/bill/...": map[string]any{"efficacy": 100}},
			mutants:    append(halfKilled("internal/billing/billing.go"), halfKilled("internal/bill/bill.go")...),
			wantErrOut: []string{"example.com/app/internal/bill: efficacy 50.00% (1/2) is below 100.00%\n"},
			wantCode:   10,
		},
		{
			name:       "a package in the module root",
			packages:   map[string]any{modName: map[string]any{"efficacy": 100}},
			mutants:    halfKilled("main.go"),
			wantErrOut: []string{"example.com/app: efficacy 50.00% (1/2) is below 100.00%\n"},
			wantCode:   10,
		},
		{
			name:     "a key that differs in case still matches",
			packages: map[string]any{"EXAMPLE.com/app/internal/billing": map[string]any{"efficacy": 100}},
			mutants:  halfKilled(billing),
			wantCode: 10,
		},
		{
			name:     "a missing override falls back to the run-wide threshold",
			coverage: 70,
			packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 0}},
			mutants: []mutator.Mutator{
				mutantIn(billing, mutator.Killed), mutantIn(billing, mutator.NotCovered),
				mutantIn(api, mutator.Killed), mutantIn(api, mutator.Killed),
			},
			wantErrOut: []string{"example.com/app/internal/billing: mutator coverage 50.00% (1/2) is below 70.00%\n"},
			wantCode:   11,
		},
		{
			name:       "a package listed with no override is held to the run-wide thresholds on its own",
			efficacy:   60,
			packages:   map[string]any{modName + "/internal/billing": nil},
			mutants:    append(halfKilled(billing), mutantIn(api, mutator.Killed), mutantIn(api, mutator.Killed)),
			wantErrOut: []string{"example.com/app/internal/billing: efficacy 50.00% (1/2) is below 60.00%\n"},
			wantCode:   10,
		},
		{
			name:     "a package with no key is not scored on its own",
			efficacy: 60,
			packages: map[string]any{modName + "/internal/api": nil},
			mutants:  append(halfKilled(billing), mutantIn(api, mutator.Killed), mutantIn(api, mutator.Killed)),
			wantOut:  []string{"example.com/app/internal/api: efficacy 100.00% (2/2), mutator coverage 100.00% (2/2)\n"},
		},
		{
			name:     "a key that matches no package in the run is skipped",
			packages: map[string]any{modName + "/internal/api": map[string]any{"efficacy": 100}},
			mutants:  halfKilled(billing),
		},
		{
			name:     "a package with no tested mutant has no efficacy to hold",
			packages: map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100}},
			mutants:  []mutator.Mutator{mutantIn(billing, mutator.Skipped), mutantIn(api, mutator.Killed)},
			wantOut:  []string{"example.com/app/internal/billing: efficacy n/a (0/0), mutator coverage n/a (0/0)\n"},
		},
		{
			name:       "a package with fewer mutants than min-mutants is not held to its floor",
			minMutants: 3,
			packages:   map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100}},
			mutants:    halfKilled(billing),
			wantOut:    []string{"example.com/app/internal/billing: efficacy 50.00% (1/2), mutator coverage 100.00% (2/2), not held: fewer than 3 mutants\n"},
		},
		{
			name:       "a package too small to hold does not hide the next one",
			minMutants: 2,
			packages:   map[string]any{modName + "/internal/...": map[string]any{"efficacy": 100}},
			mutants:    append(halfKilled(billing), mutantIn(api, mutator.Lived)),
			wantErrOut: []string{"example.com/app/internal/billing: efficacy 50.00% (1/2) is below 100.00%\n"},
			wantCode:   10,
		},
		{
			name:       "a package with min-mutants mutants is held to its floor",
			minMutants: 2,
			packages:   map[string]any{modName + "/internal/billing": map[string]any{"efficacy": 100}},
			mutants:    halfKilled(billing),
			wantCode:   10,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
			log.Init(out, errOut)
			defer log.Reset()
			setPackages(t, tc.packages)
			viper.Set(configuration.UnleashThresholdEfficacyKey, tc.efficacy)
			viper.Set(configuration.UnleashThresholdMCoverageKey, tc.coverage)
			viper.Set(configuration.UnleashThresholdMinMutantsKey, tc.minMutants)

			err := report.Do(report.Results{Module: modName, CallingDir: tc.callingDir, Mutants: tc.mutants, Elapsed: time.Minute})

			assertExitCode(t, err, tc.wantCode)
			assertContainsInOrder(t, out.String(), tc.wantOut)
			assertContainsInOrder(t, errOut.String(), tc.wantErrOut)
			if tc.wantErrOut != nil && strings.Count(errOut.String(), "\n") != len(tc.wantErrOut) {
				t.Errorf("want only %q in the error output, got %q", tc.wantErrOut, errOut.String())
			}
			if tc.wantCode == 0 && errOut.Len() > 0 {
				t.Errorf("want no error output, got %q", errOut.String())
			}
		})
	}
}

func assertContainsInOrder(t *testing.T, got string, want []string) {
	t.Helper()
	rest := got
	for _, w := range want {
		i := strings.Index(rest, w)
		if i < 0 {
			t.Errorf("want %q in order in:\n%s", w, got)

			return
		}
		rest = rest[i+len(w):]
	}
}

func TestPackageThresholdsInvalidConfig(t *testing.T) {
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	defer log.Reset()
	setPackages(t, map[string]any{modName: map[string]any{"efficacy": "high"}})

	err := report.Do(report.Results{Module: modName, Mutants: []mutator.Mutator{mutantIn("main.go", mutator.Killed)}, Elapsed: time.Minute})

	var exitErr *execution.ExitError
	if err == nil || strings.Contains(err.Error(), "below") || errors.As(err, &exitErr) {
		t.Errorf("want a configuration error, got %v", err)
	}
}

func TestPackageThresholdsAreNotHeldInADryRun(t *testing.T) {
	out := &bytes.Buffer{}
	log.Init(out, &bytes.Buffer{})
	defer log.Reset()
	setPackages(t, map[string]any{modName: map[string]any{"mutant-coverage": 100}})
	viper.Set(configuration.UnleashDryRunKey, true)

	err := report.Do(report.Results{Module: modName, Mutants: []mutator.Mutator{mutantIn("main.go", mutator.NotCovered)}, Elapsed: time.Minute})

	if err != nil {
		t.Errorf("want no error, got %v", err)
	}
	if strings.Contains(out.String(), modName+":") {
		t.Errorf("want no package line in a dry run, got %q", out.String())
	}
}

func TestCheckThresholdsWantsAMap(t *testing.T) {
	viper.Set(configuration.UnleashThresholdPackagesKey, 100)
	defer viper.Reset()

	err := report.CheckThresholds(modName, moduleTree(t))

	if err == nil || !strings.HasPrefix(err.Error(), configuration.UnleashThresholdPackagesKey+": ") {
		t.Errorf("want an error naming the packages key, got %v", err)
	}
}

func TestPackageThresholdsInvalidMinMutants(t *testing.T) {
	log.Init(&bytes.Buffer{}, &bytes.Buffer{})
	defer log.Reset()
	viper.Set(configuration.UnleashThresholdMinMutantsKey, "some")
	defer viper.Reset()

	err := report.Do(report.Results{Module: modName, Mutants: []mutator.Mutator{mutantIn("main.go", mutator.Killed)}, Elapsed: time.Minute})

	if err == nil || !strings.Contains(err.Error(), "min-mutants") {
		t.Errorf("want a min-mutants error, got %v", err)
	}
}

func TestCheckThresholdsRejectsValuesOutsideRange(t *testing.T) {
	bad := []any{"NaN", math.NaN(), -1, 101, math.Inf(1), math.Inf(-1)}
	good := []any{0, 100, "55.5"}
	keys := []string{configuration.UnleashThresholdEfficacyKey, configuration.UnleashThresholdMCoverageKey}

	for _, key := range keys {
		for _, v := range bad {
			t.Run(fmt.Sprintf("%s=%v", key, v), func(t *testing.T) {
				viper.Set(key, v)
				t.Cleanup(viper.Reset)

				err := report.CheckThresholds(modName, moduleTree(t))

				if err == nil || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), "not between 0 and 100") {
					t.Errorf("want an error naming %s, got %v", key, err)
				}
			})
		}
		for _, v := range good {
			t.Run(fmt.Sprintf("%s=%v accepted", key, v), func(t *testing.T) {
				viper.Set(key, v)
				t.Cleanup(viper.Reset)

				if err := report.CheckThresholds(modName, moduleTree(t)); err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			})
		}
	}
}

func TestCheckThresholdsRejectsPackageValuesOutsideRange(t *testing.T) {
	for _, v := range []any{"NaN", math.NaN(), -1, 101, math.Inf(1)} {
		t.Run(fmt.Sprint(v), func(t *testing.T) {
			setPackages(t, map[string]any{modName: map[string]any{"efficacy": v}})

			err := report.CheckThresholds(modName, moduleTree(t))

			if err == nil || !strings.Contains(err.Error(), "not between 0 and 100") {
				t.Errorf("want a range error, got %v", err)
			}
		})
	}
}
