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

package cmd

import (
	"bytes"
	"context"
	"errors"
	"io"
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
)

// rerunModule is a module whose test kills Clamp's CONDITIONALS_NEGATION mutant
// but not its CONDITIONALS_BOUNDARY one, and never calls IsBig. The nested
// package's test fails, so a rerun that ran it would kill every mutant.
func rerunModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"go.mod":               "module example.com\n\ngo 1.21\n",
		"calc/calc.go":         "package calc\n\nfunc Clamp(n int) int {\n\tif n < 0 {\n\t\treturn 0\n\t}\n\n\treturn n\n}\n\nfunc IsBig(n int) bool { return n > 100 }\n",
		"calc/calc_test.go":    "package calc\n\nimport \"testing\"\n\nfunc TestClamp(t *testing.T) {\n\tif Clamp(-1) != 0 || Clamp(5) != 5 {\n\t\tt.Fail()\n\t}\n}\n",
		"other/other.go":       "package other\n",
		"calc/sub/sub.go":      "package sub\n\nfunc Neg(n int) bool { return n < 0 }\n",
		"calc/sub/sub_test.go": "package sub\n\nimport \"testing\"\n\nfunc TestFails(t *testing.T) { t.Fail() }\n",
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestUnleashRerunsOneMutantByID(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := rerunModule(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Gathering coverage changes into the module root.
	t.Cleanup(func() { _ = os.Chdir(wd) })
	testCases := map[string]struct {
		id       string
		diff     string
		dryRun   bool
		exclude  []string
		wantCode int
		wantErr  string
		wantLine string
	}{
		"a killed mutant exits 0": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1",
			wantLine: "KILLED CONDITIONALS_NEGATION at calc.go:4:7 [calc/calc.go:Clamp:CONDITIONALS_NEGATION#1]",
		},
		// The module is no git repository, so a run that reads the diff fails.
		"--diff is ignored": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1",
			diff:     "main",
			wantLine: "KILLED CONDITIONALS_NEGATION at calc.go:4:7",
		},
		"a lived mutant, by a unique prefix, fails the run": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_B",
			wantCode: 13,
			wantLine: "LIVED CONDITIONALS_BOUNDARY at calc.go:4:7 [calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1]",
		},
		"a mutant no test reaches is LIVED, not NOT COVERED": {
			id:       "calc/calc.go:IsBig:CONDITIONALS_NEGATION#1",
			wantCode: 13,
			wantLine: "LIVED CONDITIONALS_NEGATION at calc.go:11:35",
		},
		"a dry run reports the mutant without a verdict": {
			id:       "calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1",
			dryRun:   true,
			wantLine: "RUNNABLE CONDITIONALS_BOUNDARY at calc.go:4:7",
		},
		"invalid exclusion rules are an error": {
			id:      "calc/calc.go:Clamp:CONDITIONALS_BOUNDARY#1",
			exclude: []string{"("},
			wantErr: "error parsing regexp",
		},
		"an unknown ID is an error": {
			id:      "calc/calc.go:Clamp:INVERT_LOGICAL#1",
			wantErr: `no mutant matches "calc/calc.go:Clamp:INVERT_LOGICAL#1"`,
		},
		"an ambiguous prefix is an error": {
			id:      "calc/calc.go:Clamp",
			wantErr: "matches 2 mutants",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashMutantKey, tc.id)
			viper.Set(configuration.UnleashDiffRef, tc.diff)
			viper.Set(configuration.UnleashDryRunKey, tc.dryRun)
			viper.Set(configuration.UnleashExcludeFiles, tc.exclude)
			viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsBoundary), true)
			viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
			defer viper.Reset()
			out := &bytes.Buffer{}
			log.Init(out, io.Discard)
			defer log.Reset()

			err := runUnleash(context.Background())(nil, []string{root})

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want an error containing %q, got %v", tc.wantErr, err)
				}

				return
			}
			code := 0
			var exitErr *execution.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatalf("unexpected error: %v\n%s", err, out)
			}
			if code != tc.wantCode {
				t.Errorf("want exit code %d, got %d\n%s", tc.wantCode, code, out)
			}
			if got := strings.Count(out.String(), " at "); got != 1 {
				t.Errorf("want one mutant tested, got %d\n%s", got, out)
			}
			if strings.Contains(out.String(), "Gathering coverage") {
				t.Errorf("a single mutant needs no coverage run\n%s", out)
			}
			if !strings.Contains(out.String(), tc.wantLine) {
				t.Errorf("want %q in\n%s", tc.wantLine, out)
			}
		})
	}
}

func TestUnleashFailsOnADiffItCannotRead(t *testing.T) {
	root := rerunModule(t)
	viper.Set(configuration.UnleashDiffRef, "main")
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{root})
	if err == nil || !strings.Contains(err.Error(), "git diff") {
		t.Errorf("want a git diff error, got %v", err)
	}
}

func TestMutantTimeout(t *testing.T) {
	if got := mutantTimeout(); got != 5*time.Minute {
		t.Errorf("want 5m by default, got %s", got)
	}
	viper.Set(configuration.UnleashTimeoutMinKey, "30s")
	defer viper.Reset()
	if got := mutantTimeout(); got != 30*time.Second {
		t.Errorf("want --timeout-min, got %s", got)
	}
}

func TestUnleashFindsTheMutantOutsideThePackagesGiven(t *testing.T) {
	root := rerunModule(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	viper.Set(configuration.UnleashMutantKey, "calc/calc.go:Clamp:CONDITIONALS_NEGATION#1")
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	defer viper.Reset()
	log.Init(io.Discard, io.Discard)
	defer log.Reset()

	err = runUnleash(context.Background())(nil, []string{filepath.Join(root, "calc", "sub"), filepath.Join(root, "other")})
	if err != nil {
		t.Errorf("want the mutant found and killed, got %v", err)
	}
}
