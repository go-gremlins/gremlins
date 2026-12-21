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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/cmd/internal/flags"
	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestWarnDeprecatedPrintsToTheErrorWriterOnly(t *testing.T) {
	t.Cleanup(configuration.Reset)
	out, eOut := &bytes.Buffer{}, &bytes.Buffer{}
	log.Reset()
	log.Init(out, eOut)
	t.Cleanup(log.Reset)
	uc, err := newUnleashCmd(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	table := []configuration.Renamed{{OldKey: "unleash.jobs", NewKey: configuration.UnleashWorkersKey, OldFlag: "jobs", NewFlag: paramWorkers}}
	worker := &flags.Flag{Name: paramWorkers, CfgKey: configuration.UnleashWorkersKey, DefaultV: 0}
	if err := flags.SetRenamed(uc.cmd.Flags(), []*flags.Flag{worker}, table); err != nil {
		t.Fatal(err)
	}
	if err := uc.cmd.ParseFlags([]string{"--jobs", "4"}); err != nil {
		t.Fatal(err)
	}

	warnDeprecated(uc.cmd.Flags(), table)

	if got, want := eOut.String(), "WARNING: --jobs is deprecated, use --workers\n"; got != want {
		t.Errorf("want %q, got %q", want, got)
	}
	if out.String() != "" {
		t.Errorf("want nothing on the standard output, got %q", out)
	}
	if got := configuration.Get[int](configuration.UnleashWorkersKey); got != 4 {
		t.Errorf("want 4 workers, got %d", got)
	}
}

// Every renamed flag works under its old name, with a warning, and only the new
// one is in --help.
func TestUnleashAcceptsTheOldFlagNames(t *testing.T) {
	testCases := []struct {
		want any
		get  func() any
		old  string
		new  string
		arg  string // a switch takes it after "="
	}{
		{
			old: "--threshold-mcover", new: "--threshold-mutant-coverage", arg: "70", want: 70.0,
			get: func() any { return configuration.Get[float64](configuration.UnleashThresholdMCoverageKey) },
		},
		{
			old: "--map-workers", new: "--test-map-workers", arg: "3", want: 3,
			get: func() any { return configuration.Get[int](configuration.UnleashTestMapWorkersKey) },
		},
		{
			old: "--invert-loopctrl", new: "--invert-loop-control", arg: "=true", want: true,
			get: func() any {
				return configuration.Get[bool](configuration.MutantTypeEnabledKey(mutator.InvertLoopControl))
			},
		},
		{
			old: "--invert-bwassign", new: "--invert-bitwise-assignments", arg: "=false", want: false,
			get: func() any {
				return configuration.Get[bool](configuration.MutantTypeEnabledKey(mutator.InvertBitwiseAssignments))
			},
		},
		{
			old: "-S", new: "--output-statuses", arg: "lc", want: "lc",
			get: func() any { return configuration.Get[string](configuration.UnleashOutputStatusesKey) },
		},
	}
	for _, tc := range testCases {
		t.Run(tc.old, func(t *testing.T) {
			t.Cleanup(configuration.Reset)
			eOut := &bytes.Buffer{}
			log.Reset()
			log.Init(&bytes.Buffer{}, eOut)
			t.Cleanup(log.Reset)
			uc, err := newUnleashCmd(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			args := []string{tc.old, tc.arg}
			if strings.HasPrefix(tc.arg, "=") {
				args = []string{tc.old + tc.arg}
			}
			if err := uc.cmd.ParseFlags(args); err != nil {
				t.Fatal(err)
			}

			warnDeprecated(uc.cmd.Flags(), configuration.RenamedSettings())

			if got := tc.get(); got != tc.want {
				t.Errorf("want %v, got %v", tc.want, got)
			}
			if got, want := eOut.String(), "WARNING: "+tc.old+" is deprecated, use "+tc.new+"\n"; got != want {
				t.Errorf("want %q, got %q", want, got)
			}
			usage := uc.cmd.UsageString()
			if strings.Contains(usage, tc.old+" ") || strings.Contains(usage, tc.old+",") {
				t.Errorf("want %s hidden in:\n%s", tc.old, usage)
			}
			if !strings.Contains(usage, tc.new+" ") && !strings.Contains(usage, tc.new+"[") {
				t.Errorf("want %s listed in:\n%s", tc.new, usage)
			}
		})
	}
}

// --mutant takes an ID written with a mutator's old name, and says so.
func TestMutantPrefixesTakeOldMutatorNames(t *testing.T) {
	t.Cleanup(configuration.Reset)
	eOut := &bytes.Buffer{}
	log.Reset()
	log.Init(&bytes.Buffer{}, eOut)
	t.Cleanup(log.Reset)
	configuration.Set(configuration.UnleashMutantKey, "a.go:F:INVERT_BWASSIGN#1, b.go:G:ARITHMETIC_BASE#1")

	got, err := mutantPrefixes()
	if err != nil {
		t.Fatal(err)
	}

	if want := []string{"a.go:F:INVERT_BITWISE_ASSIGNMENTS#1", "b.go:G:ARITHMETIC_BASE#1"}; !slices.Equal(got, want) {
		t.Errorf("want %q, got %q", want, got)
	}
	if got, want := eOut.String(), "WARNING: INVERT_BWASSIGN in --mutant is deprecated, use INVERT_BITWISE_ASSIGNMENTS\n"; got != want {
		t.Errorf("want %q, got %q", want, got)
	}
}

// The docs list every deprecated name in one place.
func TestDocsListEveryRenamedSetting(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "docs", "docs", "upgrading.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(page), "\n## Deprecated names")
	if !ok {
		t.Fatal("no Deprecated names section in the upgrading docs")
	}
	section, _, _ = strings.Cut(section, "\n## ")

	if missing := unlistedNames(section, configuration.RenamedSettings()); len(missing) > 0 {
		t.Errorf("want listed under Deprecated names: %q", missing)
	}
}

// unlistedNames returns the old and new names in table that section, a piece of
// Markdown, does not show as code. A name that did not change needs no mention.
func unlistedNames(section string, table []configuration.Renamed) []string {
	var missing []string
	for _, r := range table {
		var names []string
		if r.KeyChanged() {
			names = append(names, r.OldKey, r.NewKey)
		}
		if r.OldFlag != "" {
			names = append(names, "--"+r.OldFlag, "--"+r.NewFlag)
		}
		if r.OldShorthand != "" {
			names = append(names, "-"+r.OldShorthand, "--"+r.NewFlag)
		}
		for _, name := range names {
			if !strings.Contains(section, "`"+name+"`") {
				missing = append(missing, name)
			}
		}
	}

	return missing
}

func TestUnlistedNames(t *testing.T) {
	const section = "| `--old` | `--new` |"
	flagOnly := configuration.Renamed{OldFlag: "old", NewFlag: "new"}
	shorthand := configuration.Renamed{OldShorthand: "x", NewFlag: "new"}
	withKey := configuration.Renamed{OldKey: "unleash.old", NewKey: "unleash.new", OldFlag: "old", NewFlag: "new"}

	if got := unlistedNames(section, []configuration.Renamed{flagOnly}); len(got) != 0 {
		t.Errorf("want a renamed flag listed without its key, got %q missing", got)
	}
	if got, want := unlistedNames(section, []configuration.Renamed{shorthand}), []string{"-x"}; !slices.Equal(got, want) {
		t.Errorf("want %q missing, got %q", want, got)
	}
	if got, want := unlistedNames(section, []configuration.Renamed{withKey}), []string{"unleash.old", "unleash.new"}; !slices.Equal(got, want) {
		t.Errorf("want %q missing, got %q", want, got)
	}
}
