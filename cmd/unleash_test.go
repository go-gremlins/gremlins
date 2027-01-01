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

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/execution"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/report"
)

// unleashFlagCases is each flag unleash registers, with its type and default.
func unleashFlagCases() []unleashFlagCase {
	return []unleashFlagCase{
		{
			name:     "arithmetic-base",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "cache-dir",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "cache-env-ignore",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "cache-salt",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "conditionals-boundary",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "conditionals_negation",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "confirm-kills",
			flagType: "int",
			defValue: "0",
		},
		{
			name:     "coverage-elapsed",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "coverage-profile",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "coverpkg",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "cross-package",
			flagType: "bool",
			defValue: "false",
		},
		{
			name:     "detect-equivalent",
			flagType: "bool",
			defValue: "false",
		},
		{
			name:      "diff",
			shorthand: "D",
			flagType:  "string",
			defValue:  "",
		},
		{
			name:      "dry-run",
			shorthand: "d",
			flagType:  "bool",
			defValue:  "false",
		},
		{
			name:     "exclude-calls",
			flagType: "stringArray",
			defValue: "[]",
		},
		{
			name:     "mutant",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "increment-decrement",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "fail-on",
			flagType: "string",
			defValue: "errored,flaky",
		},
		{
			name:      "integration",
			shorthand: "i",
			flagType:  "bool",
			defValue:  "false",
		},
		{
			name:     "invert-assignments",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "invert-bitwise",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "invert-bitwise-assignments",
			flagType: "bool",
			defValue: "true",
		},

		{
			name:     "invert-logical",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "invert-loop-control",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "invert-negatives",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:      "output",
			shorthand: "o",
			flagType:  "stringArray",
			defValue:  "[]",
		},
		{
			name:     "remove-self-assignments",
			flagType: "bool",
			defValue: "true",
		},
		{
			name:     "shard",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "retry-timed-out",
			flagType: "bool",
			defValue: "false",
		},
		{
			name:      "tags",
			shorthand: "t",
			flagType:  "string",
			defValue:  "",
		},
		{
			name:     "test-cpu",
			flagType: "int",
			defValue: "0",
		},
		{
			name:     "test-map-dir",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "test-map-workers",
			flagType: "int",
			defValue: "0",
		},
		{
			name:     "threshold-efficacy",
			flagType: "float64",
			defValue: "0",
		},
		{
			name:     "threshold-min-mutants",
			flagType: "int",
			defValue: "0",
		},
		{
			name:     "threshold-mutant-coverage",
			flagType: "float64",
			defValue: "0",
		},
		{
			name:     "test-memory-limit",
			flagType: "string",
			defValue: "",
		},
		{
			name:     "timeout-coefficient",
			flagType: "int",
			defValue: "0",
		},
		{
			name:     "timeout-min",
			flagType: "duration",
			defValue: "0s",
		},
		{
			name:     "timeout-max",
			flagType: "duration",
			defValue: "0s",
		},
		{
			name:     "compile-allowance",
			flagType: "duration",
			defValue: "2m0s",
		},
		{
			name:     "schemata-build-timeout",
			flagType: "duration",
			defValue: "0s",
		},
		{
			name:     "workers",
			flagType: "int",
			defValue: "0",
		},
	}
}

// unleashFlagCase is one flag TestUnleash checks.
type unleashFlagCase struct {
	name      string
	shorthand string
	flagType  string
	defValue  string
}

func TestUnleash(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatal("newUnleashCmd should no fail")
	}
	cmd := c.cmd

	if cmd.Name() != "unleash" {
		t.Errorf("expected 'unleash', got %q", cmd.Name())
	}

	flags := cmd.Flags()

	testCases := unleashFlagCases()

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			f := flags.Lookup(tc.name)
			if f == nil {
				t.Fatalf("expected flag %q to be registered", tc.name)
			}
			if tc.shorthand != "" && f.Shorthand != tc.shorthand {
				t.Errorf("expected %q to have a shorthand %q, got %q", tc.name, tc.shorthand, f.Shorthand)
			}
			if f.Value.Type() != tc.flagType {
				t.Errorf("expected %q to be type %q, got %q", tc.name, f.Value.Type(), f.Value.Type())
			}
			if f.DefValue != tc.defValue {
				t.Errorf("expected %q to have default value %q, got %q", tc.name, tc.defValue, f.DefValue)
			}
		})
	}

	// test for MutantTypes flags
	for _, mt := range mutator.Types {
		s := strings.ToLower(mt.String())
		mtf := flags.Lookup(s)
		if mtf == nil {
			t.Errorf("expected to have flag for mutant type: %s", mt)

			continue
		}

		if mtf.Value.Type() != "bool" {
			t.Errorf("expected %q to be a %q, got %q", s, "bool", mtf.Value.Type())
		}
		wantDef := fmt.Sprintf("%v", mt.EnabledByDefault())
		if mtf.DefValue != wantDef {
			t.Errorf("expected %q have default %q, got %q", s, wantDef, mtf.DefValue)
		}
	}
}

func TestUnleashRejectsAMalformedTestMemoryLimit(t *testing.T) {
	viper.Set(configuration.UnleashTestMemoryLimitKey, "2.5G")
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "test-memory-limit") {
		t.Errorf("expected a test-memory-limit error, got %v", err)
	}
}

func TestUnleashSaysWhereTheTestMemoryLimitIsNotEnforced(t *testing.T) {
	viper.Set(configuration.UnleashTestMemoryLimitKey, "1G")
	defer viper.Reset()
	out := &bytes.Buffer{}
	log.Init(out, io.Discard)
	defer log.Reset()

	// Not a module, so the run stops right after its checks.
	_ = runUnleash(context.Background())(nil, []string{t.TempDir()})

	said := strings.Count(out.String(), "--test-memory-limit is not enforced")
	if want := map[bool]int{true: 0, false: 1}[engine.MemoryLimitEnforced]; said != want {
		t.Errorf("said %d times that the limit is not enforced, want %d:\n%s", said, want, out.String())
	}
}

// With the report on stdout, the run's progress goes to stderr so the JSON stays parseable.
func TestUnleashLogsToStderrWhenTheReportGoesToStdout(t *testing.T) {
	for name, output := range map[string]string{"stdout": report.Stdout, "file": "report.json"} {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashOutputKey, output)
			defer viper.Reset()
			out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
			log.Init(out, errOut)
			defer log.Reset()

			// Not a module, so the run stops right after its checks.
			_ = runUnleash(context.Background())(nil, []string{t.TempDir()})

			got := map[bool]string{true: errOut.String(), false: out.String()}[output == report.Stdout]
			if !strings.Contains(got, "Starting...") {
				t.Errorf("want the progress on the %s writer, got stdout %q and stderr %q", name, out, errOut)
			}
		})
	}
}

func TestUnleashWarnsOfADiffWithAnEmptyFailOn(t *testing.T) {
	for name, tc := range map[string]struct {
		diff, failOn string
		want         int
	}{
		"diff_with_an_empty_fail_on": {diff: "main", want: 1},
		"diff_with_fail_on":          {diff: "main", failOn: "timed-out"},
		"no_diff":                    {},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashDiffRef, tc.diff)
			viper.Set(configuration.UnleashFailOnKey, tc.failOn)
			defer viper.Reset()
			out := &bytes.Buffer{}
			log.Init(out, io.Discard)
			defer log.Reset()

			// Not a module, so the run stops right after its checks.
			_ = runUnleash(context.Background())(nil, []string{t.TempDir()})

			if said := strings.Count(out.String(), "--diff with an empty --fail-on"); said != tc.want {
				t.Errorf("warned %d times, want %d:\n%s", said, tc.want, out.String())
			}
		})
	}
}

func TestUnleashFlagsPropagateToConfiguration(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatal("newUnleashCmd should not fail")
	}
	c.cmd.RunE = func(_ *cobra.Command, _ []string) error { return nil }
	c.cmd.SetArgs([]string{"--threshold-efficacy", "50", "--threshold-mutant-coverage", "25", "--workers", "4", "--timeout-min", "90s", "--cross-package"})
	if err := c.cmd.Execute(); err != nil {
		t.Fatal("Execute should not fail")
	}

	timeoutMin, err := configuration.GetDuration(configuration.UnleashTimeoutMinKey)
	if err != nil {
		t.Fatalf("GetDuration should not fail: %v", err)
	}

	testCases := []struct {
		got  any
		want any
		key  string
	}{
		{
			key:  configuration.UnleashTimeoutMinKey,
			got:  timeoutMin,
			want: 90 * time.Second,
		},
		{
			key:  configuration.UnleashThresholdEfficacyKey,
			got:  configuration.Get[float64](configuration.UnleashThresholdEfficacyKey),
			want: float64(50),
		},
		{
			key:  configuration.UnleashThresholdMCoverageKey,
			got:  configuration.Get[float64](configuration.UnleashThresholdMCoverageKey),
			want: float64(25),
		},
		{
			key:  configuration.UnleashWorkersKey,
			got:  configuration.Get[int](configuration.UnleashWorkersKey),
			want: 4,
		},
		{
			key:  configuration.UnleashCrossPackageKey,
			got:  configuration.Get[bool](configuration.UnleashCrossPackageKey),
			want: true,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.key, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("expected %q to be %v, got %v", tc.key, tc.want, tc.got)
			}
		})
	}

	viper.Reset()
}

// Test selection is on unless the flag or the configuration turns it off.
func TestUnleashTestSelectionIsOnByDefault(t *testing.T) {
	testCases := []struct {
		name string
		args []string
		want bool
	}{
		{name: "no flag", args: nil, want: true},
		{name: "turned off", args: []string{"--test-selection=false"}, want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer viper.Reset()
			c, err := newUnleashCmd(context.Background())
			if err != nil {
				t.Fatal("newUnleashCmd should not fail")
			}
			c.cmd.RunE = func(_ *cobra.Command, _ []string) error { return nil }
			c.cmd.SetArgs(tc.args)
			if err := c.cmd.Execute(); err != nil {
				t.Fatal("Execute should not fail")
			}

			if got := configuration.Get[bool](configuration.UnleashTestSelectionKey); got != tc.want {
				t.Errorf("test-selection = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUnleashRejectsAnUnknownFailOnValue(t *testing.T) {
	viper.Set(configuration.UnleashFailOnKey, "errored,lived")
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "fail-on") {
		t.Errorf("expected a fail-on error, got %v", err)
	}
}

// A filter that means nothing stops the run, naming the setting to correct.
func TestUnleashRejectsUnknownStatusLetters(t *testing.T) {
	tests := map[string]struct{ key, value, want string }{
		"output-statuses":      {key: configuration.UnleashOutputStatusesKey, value: "lz", want: "--output-statuses: "},
		"output-diff-statuses": {key: configuration.UnleashOutputDiffStatusesKey, value: "lc", want: "--output-diff-statuses: "},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			viper.Set(tt.key, tt.value)

			err := runUnleash(context.Background())(nil, []string{t.TempDir()})
			if err == nil || !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("want an error starting with %q, got %v", tt.want, err)
			}
		})
	}
}

func TestUnleashRejectsANegativeConfirmKills(t *testing.T) {
	viper.Set(configuration.UnleashConfirmKillsKey, -1)
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "confirm-kills") {
		t.Errorf("expected a confirm-kills error, got %v", err)
	}
}

func TestUnleashRejectsANegativeWorkersOrTestCPU(t *testing.T) {
	for name, tc := range map[string]struct {
		key, want string
	}{
		"workers":  {key: configuration.UnleashWorkersKey, want: "--workers"},
		"test-cpu": {key: configuration.UnleashTestCPUKey, want: "--test-cpu"},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Set(tc.key, -1)
			defer viper.Reset()

			err := runUnleash(context.Background())(nil, []string{t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expected a %s error, got %v", tc.want, err)
			}
		})
	}
}

func TestUnleashRejectsATimeoutMinWithoutAUnit(t *testing.T) {
	viper.Set(configuration.UnleashTimeoutMinKey, 30)
	defer viper.Reset()

	// A directory outside any module fails fast if the check is ever skipped.
	err := runUnleash(context.Background())(nil, []string{t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "timeout-min") {
		t.Errorf("expected a timeout-min error, got %v", err)
	}
}

func TestUnleashRejectsATimeoutMaxItCannotUse(t *testing.T) {
	for name, tc := range map[string]struct {
		min, max any
	}{
		"without a unit":    {max: 30},
		"negative":          {max: "-1s"},
		"below timeout-min": {min: "1m", max: "30s"},
		"a bad timeout-min": {min: 30, max: "30s"},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashTimeoutMinKey, tc.min)
			viper.Set(configuration.UnleashTimeoutMaxKey, tc.max)
			defer viper.Reset()

			err := runUnleash(context.Background())(nil, []string{t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), "timeout-m") {
				t.Errorf("expected a timeout error, got %v", err)
			}
		})
	}
}

func TestCheckTimeoutBoundsAcceptsAUsableCeiling(t *testing.T) {
	for name, tc := range map[string]struct {
		min, max any
	}{
		"no ceiling":               {min: "1m", max: "0s"},
		"a ceiling at the floor":   {min: "30s", max: "30s"},
		"a ceiling over the floor": {min: "30s", max: "1m"},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashTimeoutMinKey, tc.min)
			viper.Set(configuration.UnleashTimeoutMaxKey, tc.max)
			defer viper.Reset()

			if err := checkTimeoutBounds(); err != nil {
				t.Errorf("expected no error, got %v", err)
			}
		})
	}
}

func TestUnleashRejectsACompileAllowanceWithoutAUnit(t *testing.T) {
	viper.Set(configuration.UnleashCompileAllowanceKey, 30)
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "compile-allowance") {
		t.Errorf("expected a compile-allowance error, got %v", err)
	}
}

func TestUnleashRejectsASchemataBuildTimeoutWithoutAUnit(t *testing.T) {
	viper.Set(configuration.UnleashSchemataBuildTimeoutKey, 30)
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "schemata-build-timeout") {
		t.Errorf("expected a schemata-build-timeout error, got %v", err)
	}
}

func TestDependents(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":       "module example.com\n\ngo 1.21\n",
		"root.go":      "package root\n\nimport _ \"example.com/vm\"\n",
		"vm/vm.go":     "package vm\n",
		"other/one.go": "package other\n",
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
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "vm"}

	testCases := map[string]struct {
		settings map[string]any
		want     []string
	}{
		"off by default": {},
		// The whole module is listed, not only the calling dir: the package
		// that imports vm lives outside it.
		"cross-package finds dependents anywhere in the module": {
			settings: map[string]any{configuration.UnleashCrossPackageKey: true},
			want:     []string{"example.com"},
		},
		// Integration mode runs the whole module for every mutant already.
		"integration mode has nothing to widen": {
			settings: map[string]any{
				configuration.UnleashCrossPackageKey: true,
				configuration.UnleashIntegrationMode: true,
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			for k, v := range tc.settings {
				viper.Set(k, v)
			}
			defer viper.Reset()

			graph, err := dependents(mod)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == nil {
				if graph != nil {
					t.Errorf("want no dependency graph, got one")
				}

				return
			}
			if diff := cmp.Diff(tc.want, graph.Dependents("example.com/vm")); diff != "" {
				t.Errorf("Dependents mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDiffPackages(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":   "module example.com\n\ngo 1.21\n",
		"root.go":  "package root\n\nimport _ \"example.com/vm\"\n",
		"vm/vm.go": "package vm\n",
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
	changed := []diff.Change{{StartLine: 1, EndLine: 1}}

	testCases := map[string]struct {
		mod   gomodule.GoModule
		diff  diff.Diff
		cross bool
		want  []string
	}{
		"each changed production file's package, once": {
			mod: gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."},
			diff: diff.Diff{
				"root.go": changed, "vm/vm.go": changed, "vm/more.go": changed,
				"vm/vm_test.go": changed, "vm/notes.txt": changed, "vm/removed.go": nil,
			},
			want: []string{"example.com", "example.com/vm"},
		},
		"paths are relative to the calling directory": {
			mod:  gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "vm"},
			diff: diff.Diff{"vm.go": changed, "../root.go": changed},
			want: []string{"example.com/vm"},
		},
		"only under the run's targets": {
			mod:  gomodule.GoModule{Name: "example.com", Root: root, CallingDir: ".", Targets: []string{"vm"}},
			diff: diff.Diff{"root.go": changed, "vm/vm.go": changed},
			want: []string{"example.com/vm"},
		},
		"with --cross-package, their dependents too": {
			mod:   gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."},
			diff:  diff.Diff{"vm/vm.go": changed},
			cross: true,
			want:  []string{"example.com", "example.com/vm"},
		},
		"nothing changed maps nothing": {
			mod:  gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."},
			diff: diff.Diff{},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashCrossPackageKey, tc.cross)
			defer viper.Reset()
			graph, err := dependents(tc.mod)
			if err != nil {
				t.Fatal(err)
			}

			if diff := cmp.Diff(tc.want, diffPackages(tc.mod, tc.diff.ChangedGoFiles(), graph)); diff != "" {
				t.Errorf("diffPackages mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDependentsFailsOutsideAModule(t *testing.T) {
	viper.Set(configuration.UnleashCrossPackageKey, true)
	defer viper.Reset()

	_, err := dependents(gomodule.GoModule{Root: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "dependents") {
		t.Errorf("want an error about the module's dependents, got %v", err)
	}
}

func TestTestSelection(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":       "module example.com\n\ngo 1.21\n",
		"vm/vm.go":     "package vm\n\nfunc Clamp(n int) int {\n\tif n < 0 {\n\t\treturn 0\n\t}\n\n\treturn n\n}\n",
		"root_test.go": "package root\n\nimport (\n\t\"testing\"\n\n\t\"example.com/vm\"\n)\n\nfunc TestClamp(t *testing.T) {\n\tif vm.Clamp(-1) != 0 {\n\t\tt.Fail()\n\t}\n}\n",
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
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// BuildTestMap changes into the module root.
	t.Cleanup(func() { _ = os.Chdir(wd) })
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	clamp := token.Position{Filename: "vm/vm.go", Line: 5, Column: 3}
	given := coverage.Profile{"other.go": {{StartLine: 1, EndLine: 2}}}

	testCases := map[string]struct {
		settings    map[string]any
		wantOption  bool
		wantCovered bool
	}{
		"turned off": {
			settings: map[string]any{configuration.UnleashTestSelectionKey: false},
		},
		"integration mode has nothing to select": {
			settings: map[string]any{
				configuration.UnleashTestSelectionKey: true,
				configuration.UnleashIntegrationMode:  true,
			},
		},
		// Only the root package's test executes Clamp, so the plain profile
		// misses it and the map adds it.
		"widens the profile with what other packages' tests execute": {
			settings: map[string]any{
				configuration.UnleashTestSelectionKey: true,
				configuration.UnleashCrossPackageKey:  true,
			},
			wantOption:  true,
			wantCovered: true,
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			for k, v := range tc.settings {
				viper.Set(k, v)
			}
			defer viper.Reset()

			c := coverage.New(t.TempDir(), mod, coverage.WithTestMapCacheDir(t.TempDir()))
			opt, covered, err := testSelection(c, "", given)
			if err != nil {
				t.Fatal(err)
			}
			if got := opt != nil; got != tc.wantOption {
				t.Errorf("want an executor option %v, got %v", tc.wantOption, got)
			}
			if got := covered.IsCovered(clamp); got != tc.wantCovered {
				t.Errorf("want Clamp covered %v, got %v", tc.wantCovered, got)
			}
			if !covered.IsCovered(token.Position{Filename: "other.go", Line: 1}) {
				t.Error("the given profile must be kept")
			}
		})
	}
}

// Integration mode says it ignores test selection only to someone who asked
// for it: on by default, it would say so on every run.
func TestTestSelectionInIntegrationModeSpeaksOnlyWhenAsked(t *testing.T) {
	testCases := []struct {
		name  string
		asked bool
		want  int
	}{
		{name: "left at the default", asked: false, want: 0},
		{name: "asked for", asked: true, want: 1},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer viper.Reset()
			out := &bytes.Buffer{}
			log.Init(out, io.Discard)
			defer log.Reset()
			// Bound the way the unleash command binds it: on by default.
			fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
			fs.Bool("test-selection", true, "")
			if err := viper.BindPFlag(configuration.UnleashTestSelectionKey, fs.Lookup("test-selection")); err != nil {
				t.Fatal(err)
			}
			if tc.asked {
				viper.Set(configuration.UnleashTestSelectionKey, true)
			}
			viper.Set(configuration.UnleashIntegrationMode, true)

			c := coverage.New(t.TempDir(), gomodule.GoModule{Root: t.TempDir()})
			if _, _, err := testSelection(c, "", coverage.Profile{}); err != nil {
				t.Fatal(err)
			}

			if said := strings.Count(out.String(), "no effect in integration mode"); said != tc.want {
				t.Errorf("said it %d times, want %d:\n%s", said, tc.want, out.String())
			}
		})
	}
}

// Selecting tests would replace the user's own -run, so nothing is mapped: a map
// outside a module would fail.
func TestTestSelectionIsOffWithARunInGOFLAGS(t *testing.T) {
	viper.Set(configuration.UnleashTestSelectionKey, true)
	defer viper.Reset()
	c := coverage.New(t.TempDir(), gomodule.GoModule{Root: t.TempDir()})
	given := coverage.Profile{"a.go": nil}
	testMap, covered, err := testSelection(c, "-short -run=TestA", given)
	if err != nil {
		t.Fatal(err)
	}
	if testMap != nil || !cmp.Equal(covered, given) {
		t.Errorf("got map %v and profile %v, want no map and the profile unchanged", testMap, covered)
	}
}

func TestTestSelectionFailsOutsideAModule(t *testing.T) {
	viper.Set(configuration.UnleashTestSelectionKey, true)
	defer viper.Reset()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	c := coverage.New(t.TempDir(), gomodule.GoModule{Root: t.TempDir()})
	// Registered after the temp dirs, so it runs first: Windows cannot remove
	// the directory a test is still in.
	t.Cleanup(func() { _ = os.Chdir(wd) })
	_, _, err = testSelection(c, "", coverage.Profile{})
	if err == nil || !strings.Contains(err.Error(), "map tests") {
		t.Errorf("want an error about mapping tests, got %v", err)
	}
}

func TestGuardWorkers(t *testing.T) {
	testCases := map[string]struct {
		changed     []string
		workers     int
		wantWorkers int
		wantLog     string
	}{
		"tests that leave the module alone keep every worker": {
			workers:     4,
			wantWorkers: 4,
		},
		// Workers share the module, so tests writing into it could collide.
		"tests that write into the module get one worker": {
			changed:     []string{"pkg", filepath.Join("pkg", "golden.txt")},
			workers:     4,
			wantWorkers: 1,
			wantLog:     "the tests wrote into the module (pkg, " + filepath.Join("pkg", "golden.txt") + ")",
		},
		// Zero means one worker per CPU.
		"the default worker count is guarded too": {
			changed:     []string{"pkg"},
			wantWorkers: 1,
			wantLog:     "the tests wrote into the module (pkg)",
		},
		"one worker needs no warning": {
			changed:     []string{"pkg"},
			workers:     1,
			wantWorkers: 1,
		},
		"three are listed whole": {
			changed:     []string{"a", "b", "c"},
			workers:     2,
			wantWorkers: 1,
			wantLog:     "(a, b, c)",
		},
		"a long list is cut short": {
			changed:     []string{"a", "b", "c", "d", "e"},
			workers:     2,
			wantWorkers: 1,
			wantLog:     "(a, b, c and 2 more)",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viper.Set(configuration.UnleashWorkersKey, tc.workers)
			defer viper.Reset()
			out := &bytes.Buffer{}
			log.Init(out, out)
			defer log.Reset()

			guardWorkers(tc.changed)

			if got := configuration.Get[int](configuration.UnleashWorkersKey); got != tc.wantWorkers {
				t.Errorf("workers = %d, want %d", got, tc.wantWorkers)
			}
			switch {
			case tc.wantLog == "" && out.Len() > 0:
				t.Errorf("want no log, got %q", out.String())
			case !strings.Contains(out.String(), tc.wantLog):
				t.Errorf("log %q does not contain %q", out.String(), tc.wantLog)
			}
		})
	}
}

// TestRunIgnoresTheCoverageProfileItSaves saves the profile inside the module:
// only what the tests write there leaves the run with one worker.
func TestRunIgnoresTheCoverageProfileItSaves(t *testing.T) {
	testCases := map[string]struct {
		testBody    string
		wantWorkers int
		wantLog     string
	}{
		"tests that leave the module alone keep every worker": {
			wantWorkers: 4,
		},
		"tests that write into the module still get one worker": {
			testBody:    "if err := os.WriteFile(\"golden.txt\", nil, 0o600); err != nil {\n\t\tt.Fatal(err)\n\t}",
			wantWorkers: 1,
			wantLog:     "the tests wrote into the module (., golden.txt)",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{
				"go.mod":  "module example.com/calc\n\ngo 1.21\n",
				"calc.go": "package calc\n\nfunc Add(a, b int) int { return a + b }\n",
				"calc_test.go": "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nvar _ = os.Args\n\n" +
					"func TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"Add\")\n\t}\n\t" + tc.testBody + "\n}\n",
			}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(root)
			viper.Set(configuration.UnleashWorkersKey, 4)
			viper.Set(configuration.UnleashCoverageProfileOutKey, filepath.Join(root, "coverage.out"))
			viper.Set(configuration.MutantTypeEnabledKey(mutator.ArithmeticBase), true)
			defer viper.Reset()
			mod, err := gomodule.Init(".")
			if err != nil {
				t.Fatal(err)
			}
			out := &bytes.Buffer{}
			log.Init(out, out)
			defer log.Reset()

			if _, err := run(context.Background(), mod, t.TempDir(), "", mutantSelection{}); err != nil {
				t.Fatal(err)
			}

			if got := configuration.Get[int](configuration.UnleashWorkersKey); got != tc.wantWorkers {
				t.Errorf("workers = %d, want %d; log: %q", got, tc.wantWorkers, out.String())
			}
			if !strings.Contains(out.String(), tc.wantLog) {
				t.Errorf("log %q does not contain %q", out.String(), tc.wantLog)
			}
			for _, saved := range []string{"coverage.out", "coverage.out.gremlins.json"} {
				if _, err := os.Stat(filepath.Join(root, saved)); err != nil {
					t.Errorf("the profile was not saved: %v", err)
				}
			}
		})
	}
}

// TestRunTestsTheModulesMutants runs a real module through run: its one
// mutant is killed, and the source is left as it was.
func TestRunTestsTheModulesMutants(t *testing.T) {
	root := t.TempDir()
	src := "package calc\n\nfunc Add(a, b int) int { return a + b }\n"
	files := map[string]string{
		"go.mod":       "module example.com/calc\n\ngo 1.21\n",
		"calc.go":      src,
		"calc_test.go": "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"Add\")\n\t}\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	viper.Set(configuration.UnleashWorkersKey, 1)
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ArithmeticBase), true)
	defer viper.Reset()
	mod, err := gomodule.Init(".")
	if err != nil {
		t.Fatal(err)
	}

	results, err := run(context.Background(), mod, t.TempDir(), "", mutantSelection{})
	if err != nil {
		t.Fatal(err)
	}

	var got []mutator.Status
	for _, m := range results.Mutants {
		got = append(got, m.Status())
	}
	if diff := cmp.Diff([]mutator.Status{mutator.Killed}, got); diff != "" {
		t.Errorf("statuses mismatch (-want +got):\n%s", diff)
	}
	//nolint:gosec // test code reading the module it wrote
	if b, err := os.ReadFile(filepath.Join(root, "calc.go")); err != nil || string(b) != src {
		t.Errorf("the source changed: %q, %v", b, err)
	}
}

// The flag reaches the engine: the logged sum is SKIPPED, the returned one tested.
func TestExcludeCallsSkipsMutantsInTheRun(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":       "module example.com/calc\n\ngo 1.21\n",
		"calc.go":      "package calc\n\nimport \"log\"\n\nfunc Add(a, b int) int {\n\tlog.Println(a + b)\n\n\treturn a + b\n}\n",
		"calc_test.go": "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"Add\")\n\t}\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer viper.Reset()
	if err := c.cmd.ParseFlags([]string{"--workers", "1", "--exclude-calls", "fmt.*,log.*"}); err != nil {
		t.Fatal(err)
	}
	mod, err := gomodule.Init(".")
	if err != nil {
		t.Fatal(err)
	}

	results, err := run(context.Background(), mod, t.TempDir(), "", mutantSelection{})
	if err != nil {
		t.Fatal(err)
	}

	got := map[int]mutator.Status{}
	for _, m := range results.Mutants {
		got[m.Position().Line] = m.Status()
	}
	if diff := cmp.Diff(map[int]mutator.Status{6: mutator.Skipped, 8: mutator.Killed}, got); diff != "" {
		t.Errorf("statuses by line mismatch (-want +got):\n%s", diff)
	}

	viper.Set(configuration.UnleashExcludeCalls, []string{"log"})
	if _, err := run(context.Background(), mod, t.TempDir(), "", mutantSelection{}); err == nil || !strings.Contains(err.Error(), "exclude-calls") {
		t.Errorf("want an exclude-calls error, got %v", err)
	}
}

func TestUnleashTakesSeveralTargets(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{nil, {"./a"}, {"./a", "./b", "./c/..."}} {
		if err := c.cmd.Args(c.cmd, args); err != nil {
			t.Errorf("Args(%q): %v", args, err)
		}
	}
}

func TestUnleashRejectsTargetsInDifferentModules(t *testing.T) {
	one, other := t.TempDir(), t.TempDir()
	for _, dir := range []string{one, other} {
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	err := runUnleash(context.Background())(nil, []string{one, other})
	if err == nil || !strings.Contains(err.Error(), "not in module") {
		t.Errorf("expected a module error, got %v", err)
	}
}

func TestUnleashRejectsAPackageThresholdThatMatchesNoPackage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashThresholdPackagesKey, map[string]any{"example.com/gone": nil})
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{dir})
	if err == nil || !strings.Contains(err.Error(), `"example.com/gone" matches no package in module example.com`) {
		t.Errorf("expected a package threshold error, got %v", err)
	}
}

// flagOnlyKeys are bound to a flag on purpose without a config file key.
var flagOnlyKeys = []string{configuration.UnleashMutantKey, configuration.UnleashShardKey}

// A setting that has a flag must be accepted in a config file too, unless it
// is one of flagOnlyKeys.
func TestUnleashFlagKeysAreKnownToConfigFiles(t *testing.T) {
	defer viper.Reset()
	if _, err := newUnleashCmd(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := newRootCmd(context.Background(), "1.0.0"); err != nil {
		t.Fatal(err)
	}
	file := viper.New()
	for _, k := range viper.AllKeys() {
		if !slices.Contains(flagOnlyKeys, k) {
			file.Set(k, "x")
		}
	}
	path := filepath.Join(t.TempDir(), ".gremlins.yaml")
	if err := file.WriteConfigAs(path); err != nil {
		t.Fatal(err)
	}
	viper.Reset()

	if err := configuration.Init([]string{path}); err != nil {
		t.Errorf("a config file setting every flag's key is refused: %v", err)
	}
}

func TestUnleashFailsAnInterruptedRun(t *testing.T) {
	mod := t.TempDir()
	if err := os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module example.com\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(mod)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := runUnleash(ctx)(nil, []string{mod})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected a cancelled run to fail with context.Canceled, got %v", err)
	}
}

func TestCleanUp(t *testing.T) {
	t.Run("removes the folder quietly", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, out)
		defer log.Reset()
		wd := t.TempDir()

		cleanUp(wd)

		if _, err := os.Stat(wd); !os.IsNotExist(err) {
			t.Errorf("want %s removed, got %v", wd, err)
		}
		if out.Len() > 0 {
			t.Errorf("want no log, got %q", out.String())
		}
	})
	t.Run("says when it cannot", func(t *testing.T) {
		out := &bytes.Buffer{}
		log.Init(out, out)
		defer log.Reset()

		cleanUp("invalid\x00path")

		if !strings.Contains(out.String(), "impossible to remove temporary folder") {
			t.Errorf("want the failure logged, got %q", out.String())
		}
	})
}

// lockedBuffer is a bytes.Buffer that a goroutine can write while a test reads it.
type lockedBuffer struct {
	b bytes.Buffer
	m sync.Mutex
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.m.Lock()
	defer l.m.Unlock()

	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.m.Lock()
	defer l.m.Unlock()

	return l.b.String()
}

func TestRunWithCancel(t *testing.T) {
	const shutdown = "Shutting down gracefully"
	t.Run("says so when cancelled during the run", func(t *testing.T) {
		out := &lockedBuffer{}
		log.Init(out, out)
		defer log.Reset()
		ctx, cancel := context.WithCancel(context.Background())
		wg := &sync.WaitGroup{}
		wg.Add(1)

		runWithCancel(ctx, wg, func(context.Context) { cancel() })
		wg.Wait()

		// Said before it returns, so nothing logs once the run is over.
		if !strings.Contains(out.String(), shutdown) {
			t.Errorf("want %q, got %q", shutdown, out.String())
		}
	})
	t.Run("is quiet when cancelled after the run", func(t *testing.T) {
		out := &lockedBuffer{}
		log.Init(out, out)
		defer log.Reset()
		ctx, cancel := context.WithCancel(context.Background())
		wg := &sync.WaitGroup{}
		wg.Add(1)

		runWithCancel(ctx, wg, func(context.Context) {})
		wg.Wait()
		cancel()
		time.Sleep(50 * time.Millisecond)

		if strings.Contains(out.String(), shutdown) {
			t.Errorf("want no shutdown message after the run, got %q", out.String())
		}
	})
}

func TestTestMapCacheDir(t *testing.T) {
	t.Run("empty without a configured cache directory", func(t *testing.T) {
		defer viper.Reset()

		got, err := testMapCacheDir()
		if err != nil || got != "" {
			t.Errorf("want no cache directory, got %q (%v)", got, err)
		}
	})

	t.Run("the configured cache directory", func(t *testing.T) {
		dir := t.TempDir()
		viper.Set(configuration.UnleashTestMapDirKey, dir)
		defer viper.Reset()

		got, err := testMapCacheDir()
		if err != nil || got != dir {
			t.Errorf("want cache directory %q, got %q (%v)", dir, got, err)
		}
	})

	t.Run("a relative cache directory is made absolute", func(t *testing.T) {
		root := t.TempDir()
		t.Chdir(root)
		viper.Set(configuration.UnleashTestMapDirKey, "cache")
		defer viper.Reset()

		got, err := testMapCacheDir()
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(root, "cache")
		if got != want {
			t.Errorf("want absolute cache dir %q, got %q", want, got)
		}
	})
}

// TestRunCreatesTheTestMapCacheDirBeforeTheTests covers a cold run: the map's
// cache directory must exist when the tests start, otherwise writing the map
// creates it later and the run looks as if the tests changed the module.
func TestRunCreatesTheTestMapCacheDirBeforeTheTests(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := t.TempDir()
	cache := filepath.Join(root, ".cache", "gremlins")
	files := map[string]string{
		"go.mod":  "module example.com/calc\n\ngo 1.21\n",
		"calc.go": "package calc\n\nfunc Add(a, b int) int { return a + b }\n",
		// The test fails when the cache directory is not there yet.
		"calc_test.go": "package calc\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestAdd(t *testing.T) {\n\tif _, err := os.Stat(\".cache/gremlins\"); err != nil {\n\t\tt.Fatalf(\"cache directory missing before the tests ran: %v\", err)\n\t}\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"Add\")\n\t}\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	viper.Set(configuration.UnleashTestMapDirKey, cache)
	viper.Set(configuration.UnleashWorkersKey, 1)
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ArithmeticBase), true)
	defer viper.Reset()
	mod, err := gomodule.Init(".")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := run(context.Background(), mod, t.TempDir(), "", mutantSelection{}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(cache)
	if err != nil || !info.IsDir() {
		t.Errorf("the test map cache directory was not created: %v", err)
	}
}

func TestModuleSnapshotSkipsACacheDirectoryInsideTheModule(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	cache := filepath.Join(root, "cache")
	for _, dir := range []string{work, cache} {
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	before := moduleSnapshot(root, work, cache)
	if err := os.WriteFile(filepath.Join(cache, "map.bin"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := before.Changed(moduleSnapshot(root, work, cache))
	if len(got) != 0 {
		t.Errorf("cache writes inside the module counted as a change: %v", got)
	}
}

func TestUnleashHelpListsTheExitCodes(t *testing.T) {
	c, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatalf("newUnleashCmd: %v", err)
	}

	for _, want := range []string{"Exit codes:", "\n    0  ", "\n    1  ", execution.Explain(), "\n  130  "} {
		if !strings.Contains(c.cmd.Long, want) {
			t.Errorf("unleash --help lacks %q:\n%s", want, c.cmd.Long)
		}
	}
}

func TestUnleashWritesCIOutputInTheCallingDirectory(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	dir := filepath.Join(rerunModule(t), "other")
	t.Chdir(dir)
	viper.Set(configuration.UnleashCIOutputKey, "ci.out")
	viper.Set(configuration.MutantTypeEnabledKey(mutator.ConditionalsNegation), true)
	defer viper.Reset()

	if err := runUnleash(context.Background())(nil, nil); err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(os.DirFS(dir), "ci.out")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mutants-total=") {
		t.Errorf("want the mutant count in ci.out, got %s", data)
	}
}

// --ci-output resolves a relative path the same way as --output, so the two
// agree on a path with .. or a trailing separator.
func TestUnleashResolvesCIOutputLikeOutput(t *testing.T) {
	defer viper.Reset()
	dir := t.TempDir()
	t.Chdir(dir)

	for _, path := range []string{filepath.FromSlash("sub/../out.txt"), filepath.FromSlash("out.txt/")} {
		viper.Set(configuration.UnleashOutputKey, path)
		viper.Set(configuration.UnleashCIOutputKey, path)
		if _, err := clearOutputs(); err != nil {
			t.Fatal(err)
		}
		if err := resolveCIOutput(); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(dir, "out.txt")
		if got := configuration.Get[[]string](configuration.UnleashOutputKey); !slices.Equal(got, []string{"json=" + want}) {
			t.Errorf("--output %s: want json=%s, got %s", path, want, got)
		}
		if got := configuration.Get[string](configuration.UnleashCIOutputKey); got != want {
			t.Errorf("--ci-output %s: want %s, got %s", path, want, got)
		}
	}
}

// A run that fails before it reports removes the report an earlier run left,
// so a stale "pass": true cannot outlive it.
func TestUnleashRemovesAStaleReportBeforeItRuns(t *testing.T) {
	defer viper.Reset()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("report.json", []byte(`{"verdict":{"pass":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashOutputKey, "report.json")

	// No go.mod: the run fails before it reports.
	if err := runUnleash(context.Background())(nil, []string{dir}); err == nil {
		t.Fatal("want the run to fail outside a module")
	}

	if _, err := os.Stat(filepath.Join(dir, "report.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("want the stale report removed, got %v", err)
	}
	// The coverage run changes directory, so the path is made absolute first.
	want := []string{"json=" + filepath.Join(dir, "report.json")}
	if got := configuration.Get[[]string](configuration.UnleashOutputKey); !slices.Equal(got, want) {
		t.Errorf("want --output resolved to %s, got %s", want, got)
	}
}

// A setting the run refuses is a failure like any other: the old report goes.
func TestUnleashRemovesAStaleReportOnAnInvalidSetting(t *testing.T) {
	settings := map[string]any{
		configuration.UnleashTimeoutMinKey:           "soon",
		configuration.UnleashCompileAllowanceKey:     "soon",
		configuration.UnleashSchemataBuildTimeoutKey: "soon",
		configuration.UnleashFailOnKey:               "lived",
		configuration.UnleashConfirmKillsKey:         -1,
		configuration.UnleashWorkersKey:              -1,
		configuration.UnleashTestCPUKey:              -1,
		configuration.UnleashTestMemoryLimitKey:      "lots",
		configuration.UnleashOutputStatusesKey:       "lz",
		configuration.UnleashOutputDiffStatusesKey:   "lc",
	}
	for key, value := range settings {
		t.Run(key, func(t *testing.T) {
			defer viper.Reset()
			output := filepath.Join(t.TempDir(), "report.json")
			if err := os.WriteFile(output, []byte(`{"verdict":{"pass":true}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			viper.Set(configuration.UnleashOutputKey, output)
			viper.Set(key, value)

			if err := runUnleash(context.Background())(nil, []string{t.TempDir()}); err == nil || strings.Contains(err.Error(), "not in a Go module") {
				t.Fatalf("want the run to refuse %s: %v, got %v", key, value, err)
			}

			if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("want the stale report removed, got %v", err)
			}
		})
	}
}

// A command line Gremlins cannot read is no run, so it costs no report.
func TestUnleashChecksEveryOutputBeforeTouchingAny(t *testing.T) {
	old := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(old, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := gremlins(t, "unleash", "-o", old, "-o", "srif=x")

	if err == nil || !strings.Contains(err.Error(), `unknown type "srif"`) {
		t.Errorf("want the type refused, got %v", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Errorf("want the old report kept, got %v", err)
	}
}

func TestUnleashRemovesEveryOldReport(t *testing.T) {
	defer viper.Reset()
	t.Chdir(t.TempDir())
	for _, name := range []string{"a.json", "b.sarif"} {
		if err := os.WriteFile(name, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir("d", 0o750); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashOutputKey, []string{"a.json", "d", "b.sarif"})

	if _, err := clearOutputs(); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("want the directory refused, got %v", err)
	}

	for _, name := range []string{"a.json", "b.sarif"} {
		if _, err := os.Stat(name); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("want the old %s removed, got %v", name, err)
		}
	}
}

func TestOutputFlagReplacesTheConfiguredList(t *testing.T) {
	for _, tt := range []struct {
		name       string
		args, want []string
	}{
		{name: "no flag", want: []string{"cfg.json", "cfg.sarif"}},
		{name: "an empty flag", args: []string{"--output="}},
		{name: "a file with a comma", args: []string{"-o", "a,b.json"}, want: []string{"a,b.json"}},
		// SARIF from the configuration would be refused for a shard.
		{name: "a shard", args: []string{"--shard", "1/2", "-o", "s.json"}, want: []string{"s.json"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			config := []byte("unleash:\n  output: [cfg.json, cfg.sarif]\n")
			if err := os.WriteFile(filepath.Join(dir, ".gremlins.yaml"), config, 0o600); err != nil {
				t.Fatal(err)
			}

			_, err := gremlinsIn(t, dir, append([]string{"unleash", t.TempDir()}, tt.args...)...)
			if err == nil || !strings.Contains(err.Error(), "not in a Go module") {
				t.Fatalf("want the outputs accepted, got %v", err)
			}

			outputs, err := report.Outputs()
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, o := range outputs {
				got = append(got, filepath.Base(o.Path))
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("want %q, got %q", tt.want, got)
			}
		})
	}
}

func TestOnlyOtherOutputsOutliveStdout(t *testing.T) {
	stdout, file := report.Output{Format: "jsonl", Path: report.Stdout}, report.Output{Format: "json", Path: "/r.json"}
	if outliveStdout([]report.Output{stdout}) {
		t.Error("want a closed stdout to end a run with no other output")
	}
	if !outliveStdout([]report.Output{stdout, file}) {
		t.Error("want the file written after stdout closes")
	}
}

// Standard output has no file to remove.
func TestUnleashLeavesStdoutOutputAlone(t *testing.T) {
	defer viper.Reset()
	defer log.Reset()
	t.Chdir(t.TempDir())
	viper.Set(configuration.UnleashOutputKey, report.Stdout)

	_ = runUnleash(context.Background())(nil, []string{t.TempDir()})

	if got := configuration.Get[[]string](configuration.UnleashOutputKey); !slices.Equal(got, []string{"json=-"}) {
		t.Errorf("want --output left on stdout, got %q", got)
	}
}

// A previous report that cannot be removed stops the run, rather than risk
// leaving it in place.
func TestUnleashStopsWhenItCannotRemoveTheOldReport(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory whose files cannot be removed")
	}
	defer viper.Reset()
	dir := t.TempDir()
	t.Chdir(dir)
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o750); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(locked, "report.json")
	if err := os.WriteFile(stale, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o100); err != nil { //nolint:gosec // search only, so its file cannot be removed
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o750) }) //nolint:gosec // restored for the cleanup
	viper.Set(configuration.UnleashOutputKey, stale)

	err := runUnleash(context.Background())(nil, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "previous --output") {
		t.Errorf("want an error about the previous --output file, got %v", err)
	}
}

// A directory given as --output is refused before the run, and left alone:
// only a report is ever removed.
func TestUnleashRefusesADirectoryAsOutput(t *testing.T) {
	defer viper.Reset()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("out", 0o750); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashOutputKey, "out")

	err := runUnleash(context.Background())(nil, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("want an error saying --output is a directory, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "out")); err != nil {
		t.Errorf("want the directory kept, got %v", err)
	}
}

// A directory given as --ci-output is refused before the run too.
func TestUnleashRefusesADirectoryAsCIOutput(t *testing.T) {
	defer viper.Reset()
	dir := t.TempDir()
	viper.Set(configuration.UnleashCIOutputKey, dir)

	err := runUnleash(context.Background())(nil, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "--ci-output "+dir+" is a directory") {
		t.Errorf("want an error saying --ci-output is a directory, got %v", err)
	}
}

// A directory given as --coverage-profile-out is refused before the coverage run.
func TestUnleashRefusesADirectoryAsCoverageProfileOut(t *testing.T) {
	defer viper.Reset()
	dir := t.TempDir()
	viper.Set(configuration.UnleashCoverageProfileOutKey, dir)

	err := runUnleash(context.Background())(nil, []string{dir})
	if err == nil || !strings.Contains(err.Error(), "--coverage-profile-out "+dir+" is a directory") {
		t.Errorf("want an error saying --coverage-profile-out is a directory, got %v", err)
	}
}

// A link given as --output is written through, as before, so neither the link
// nor what it points at is removed.
func TestUnleashKeepsALinkGivenAsOutput(t *testing.T) {
	defer viper.Reset()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("target.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.json", "report.json"); err != nil {
		t.Skipf("cannot make a link here: %v", err)
	}
	viper.Set(configuration.UnleashOutputKey, "report.json")

	if _, err := clearOutputs(); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"report.json", "target.json"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("want %s kept, got %v", name, err)
		}
	}
}

// --output under a path that cannot be read stops the run.
func TestUnleashStopsWhenItCannotReadOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a file used as a directory as not existing")
	}
	defer viper.Reset()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("file", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashOutputKey, filepath.Join("file", "report.json"))

	_, err := clearOutputs()
	if err == nil || !strings.Contains(err.Error(), "cannot read --output") {
		t.Errorf("want an error reading --output, got %v", err)
	}
}

// A report in a directory that doesn't exist yet would fail only once every
// mutant has run, so the directory is made first.
func TestUnleashMakesTheDirectoryOfItsOutputs(t *testing.T) {
	resolveOutput := func() error {
		_, err := clearOutputs()

		return err
	}
	tests := map[string]struct {
		resolve func() error
		key     string
	}{
		"output":               {resolve: resolveOutput, key: configuration.UnleashOutputKey},
		"ci-output":            {resolve: resolveCIOutput, key: configuration.UnleashCIOutputKey},
		"coverage-profile-out": {resolve: resolveCoverageProfileOut, key: configuration.UnleashCoverageProfileOutKey},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			dir := t.TempDir()
			t.Chdir(dir)
			viper.Set(tt.key, filepath.Join("new", "deep", "report"))

			if err := tt.resolve(); err != nil {
				t.Fatal(err)
			}

			if info, err := os.Stat(filepath.Join(dir, "new", "deep")); err != nil || !info.IsDir() {
				t.Errorf("want the directory made, got %v", err)
			}
		})
	}
}

// The null device exists, but on Windows the directory in its absolute path
// cannot be made.
func TestUnleashTakesTheNullDeviceAsCIOutput(t *testing.T) {
	defer viper.Reset()
	viper.Set(configuration.UnleashCIOutputKey, os.DevNull)

	if err := resolveCIOutput(); err != nil {
		t.Errorf("want %s taken, got %v", os.DevNull, err)
	}
}

// --ci-output under a path that cannot be read stops the run.
func TestUnleashStopsWhenItCannotReadCIOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a file used as a directory as not existing")
	}
	defer viper.Reset()
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile("file", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashCIOutputKey, filepath.Join("file", "ci"))

	err := resolveCIOutput()
	if err == nil || !strings.Contains(err.Error(), "cannot read --ci-output") {
		t.Errorf("want an error reading --ci-output, got %v", err)
	}
}

// A directory that cannot be made stops the run before it starts.
func TestUnleashStopsWhenItCannotMakeAnOutputDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory nothing can be written in")
	}
	tests := map[string]struct{ key, want string }{
		"output":               {key: configuration.UnleashOutputKey, want: "cannot make the directory of --output"},
		"ci-output":            {key: configuration.UnleashCIOutputKey, want: "cannot make the directory of --ci-output"},
		"coverage-profile-out": {key: configuration.UnleashCoverageProfileOutKey, want: "cannot make the directory of --coverage-profile-out"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			defer viper.Reset()
			dir := t.TempDir()
			t.Chdir(dir)
			if err := os.Mkdir("locked", 0o500); err != nil {
				t.Fatal(err)
			}
			viper.Set(tt.key, filepath.Join("locked", "new", "report"))

			err := runUnleash(context.Background())(nil, []string{dir})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("want %q, got %v", tt.want, err)
			}
		})
	}
}

// --mutant against a module root that cannot be walked says so, rather than
// that the ID matches no mutant.
func TestSelectMutantsReportsAnUnreadableRoot(t *testing.T) {
	defer viper.Reset()
	mod := gomodule.GoModule{Name: "example.com", Root: filepath.Join(t.TempDir(), "missing"), CallingDir: "."}

	_, _, err := selectMutants(mod, []string{"calc/calc.go:Clamp:CONDITIONALS_NEGATION#1"})
	if err == nil || !strings.Contains(err.Error(), "cannot list the module's mutants") {
		t.Errorf("want an error listing the mutants, got %v", err)
	}
}

// Its mutants would be tested without the overlay, and a dry run would list
// those of files that aren't the ones built.
func TestUnleashRefusesAnOverlayInGOFLAGS(t *testing.T) {
	overlay := filepath.Join(t.TempDir(), "overlay.json")
	if err := os.WriteFile(overlay, []byte(`{"Replace":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		key   string
		value any
	}{
		"a run":     {key: configuration.UnleashDryRunKey, value: false},
		"a dry run": {key: configuration.UnleashDryRunKey, value: true},
		// An ID that only the overlay's source has would otherwise match nothing.
		"a mutant": {key: configuration.UnleashMutantKey, value: "a.go:Big:CONDITIONALS_BOUNDARY#1"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com\n\ngo 1.22\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GOFLAGS", "-overlay="+overlay)
			t.Chdir(dir)
			viper.Set(tt.key, tt.value)
			defer viper.Reset()
			out := &bytes.Buffer{}
			log.Init(out, out)
			defer log.Reset()

			err := runUnleash(context.Background())(nil, []string{dir})

			if err == nil || !strings.Contains(err.Error(), "GOFLAGS has an -overlay") {
				t.Errorf("want the overlay refused, got %v", err)
			}
			if strings.Contains(out.String(), "Gathering coverage") {
				t.Errorf("want it refused before the coverage run, got %q", out)
			}
		})
	}
}
