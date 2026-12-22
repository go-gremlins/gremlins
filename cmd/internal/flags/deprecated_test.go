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

package flags

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
)

const newKey = "unleash.new-name"

var renamedTable = []configuration.Renamed{
	{OldKey: "unleash.old-name", NewKey: newKey, OldFlag: "old-name", NewFlag: "new-name"},
}

// renamedCmd is a command with the flag --new-name, of the type of def, and
// its old name.
func renamedCmd(t *testing.T, def any) *cobra.Command {
	t.Helper()
	t.Cleanup(viper.Reset)
	cmd := &cobra.Command{Use: "test", Run: func(_ *cobra.Command, _ []string) {}}
	// As cmd/unleash.go does.
	cmd.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		return pflag.NormalizedName(strings.NewReplacer(".", "-", "_", "-").Replace(name))
	})
	flag := &Flag{Name: "new-name", CfgKey: newKey, Shorthand: "n", DefaultV: def, Usage: "test usage"}
	if err := Set(cmd, flag); err != nil {
		t.Fatal(err)
	}
	if err := SetRenamed(cmd.Flags(), []*Flag{flag}, renamedTable); err != nil {
		t.Fatal(err)
	}

	return cmd
}

func TestApplyRenamed(t *testing.T) {
	const warning = "--old-name is deprecated, use --new-name"

	testCases := []struct {
		def      any
		want     any
		get      func() any
		name     string
		env      string
		args     []string
		warnings []string
	}{
		{name: "neither name", def: 1, get: getAs[int], want: 1},
		{name: "the new name", def: 1, args: []string{"--new-name", "4"}, get: getAs[int], want: 4},
		{name: "the old name", def: 1, args: []string{"--old-name", "4"}, get: getAs[int], want: 4, warnings: []string{warning}},
		{name: "the old name set to its zero value", def: 1, args: []string{"--old-name", "0"}, get: getAs[int], want: 0, warnings: []string{warning}},
		{name: "the old name of a switch", def: false, args: []string{"--old-name"}, get: getAs[bool], want: true, warnings: []string{warning}},
		{name: "the old name with an underscore", def: 1, args: []string{"--old_name", "4"}, get: getAs[int], want: 4, warnings: []string{warning}},
		{
			name: "both names", def: 1, args: []string{"--new-name", "4", "--old-name", "5"}, get: getAs[int], want: 4,
			warnings: []string{warning + " (ignored: --new-name is set too)"},
		},
		{
			name: "the old name of a list, repeated", def: []string{}, args: []string{"--old-name", "a", "--old-name", "b"},
			get: getAs[[]string], want: []string{"a", "b"}, warnings: []string{warning},
		},
		{
			name: "the old name over the new variable", def: 1, env: "9", args: []string{"--old-name", "4"}, get: getAs[int], want: 4,
			warnings: []string{warning},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := renamedCmd(t, tc.def)
			t.Setenv("RENAMED_FLAG_TEST", tc.env)
			if err := viper.BindEnv(newKey, "RENAMED_FLAG_TEST"); err != nil {
				t.Fatal(err)
			}
			if err := cmd.ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}

			warnings := ApplyRenamed(cmd.Flags(), renamedTable)

			if got := tc.get(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("want %v (%T), got %v (%T)", tc.want, tc.want, got, got)
			}
			if !slices.Equal(warnings, tc.warnings) {
				t.Errorf("want warnings %q, got %q", tc.warnings, warnings)
			}
		})
	}
}

// An old name left alone does not end the search for the others.
func TestApplyRenamedReadsEveryOldName(t *testing.T) {
	flag := &Flag{Name: "new-name", CfgKey: newKey, DefaultV: 1, Usage: "test usage"}
	table := []configuration.Renamed{{OldFlag: "old-name", OldShorthand: "o", NewFlag: "new-name"}}
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	define(flag, fs)
	if err := SetRenamed(fs, []*Flag{flag}, table); err != nil {
		t.Fatal(err)
	}
	if err := fs.Parse([]string{"-o", "4"}); err != nil {
		t.Fatal(err)
	}

	if got := ApplyRenamed(fs, table); len(got) != 1 {
		t.Errorf("want one warning, got %q", got)
	}
	if got, _ := fs.GetInt("new-name"); got != 4 {
		t.Errorf("want 4, got %d", got)
	}
}

func getAs[T any]() any { return configuration.Get[T](newKey) }

func TestSetRenamedHidesTheOldNameFromHelp(t *testing.T) {
	usage := renamedCmd(t, 1).UsageString()

	if !strings.Contains(usage, "--new-name") {
		t.Errorf("want --new-name listed in:\n%s", usage)
	}
	if strings.Contains(usage, "old-name") {
		t.Errorf("want --old-name hidden in:\n%s", usage)
	}
}

func TestSetRenamedFailsOnAnUnknownNewFlag(t *testing.T) {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)

	err := SetRenamed(fs, nil, renamedTable)

	if err == nil || !strings.Contains(err.Error(), "--new-name") {
		t.Errorf("want an error naming --new-name, got %v", err)
	}
}

func TestSetRenamedSkipsASettingWithoutFlags(t *testing.T) {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	table := []configuration.Renamed{{OldKey: "old-key", NewKey: "new-key"}}

	if err := SetRenamed(fs, nil, table); err != nil {
		t.Fatal(err)
	}

	if fs.HasFlags() {
		t.Error("want no flag registered")
	}
	if got := ApplyRenamed(fs, table); len(got) != 0 {
		t.Errorf("want no warning, got %q", got)
	}
}

// Every old flag in the table is registered, not only the first.
func TestSetRenamedRegistersEveryOldName(t *testing.T) {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	table := []configuration.Renamed{
		{OldFlag: "old-a", NewFlag: "new-a"},
		{OldFlag: "old-b", NewFlag: "new-b"},
	}

	if err := SetRenamed(fs, []*Flag{{Name: "new-a", DefaultV: 1}, {Name: "new-b", DefaultV: 1}}, table); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"old-a", "old-b"} {
		if fs.Lookup(name) == nil {
			t.Errorf("--%s is not registered", name)
		}
	}
}

// A flag can lose its short form and keep its name.
func TestRenamedShorthand(t *testing.T) {
	const warning = "-o is deprecated, use --new-name"
	table := []configuration.Renamed{{OldShorthand: "o", NewFlag: "new-name"}}
	testCases := []struct {
		name     string
		want     string
		args     []string
		warnings []string
	}{
		{name: "the flag", args: []string{"--new-name", "a"}, want: "a"},
		{name: "the short form", args: []string{"-o", "a"}, want: "a", warnings: []string{warning}},
		{name: "the short form with its value attached", args: []string{"-oa"}, want: "a", warnings: []string{warning}},
		{
			name: "both", args: []string{"--new-name", "a", "-o", "b"}, want: "a",
			warnings: []string{warning + " (ignored: --new-name is set too)"},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := shorthandCmd(t, table)
			if err := cmd.ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}

			warnings := ApplyRenamed(cmd.Flags(), table)

			if got := configuration.Get[string](newKey); got != tc.want {
				t.Errorf("want %q, got %q", tc.want, got)
			}
			if !slices.Equal(warnings, tc.warnings) {
				t.Errorf("want warnings %q, got %q", tc.warnings, warnings)
			}
		})
	}

	t.Run("is hidden from help", func(t *testing.T) {
		if usage := shorthandCmd(t, table).UsageString(); strings.Contains(usage, "-o") {
			t.Errorf("want -o hidden in:\n%s", usage)
		}
	})

	t.Run("adds no long flag", func(t *testing.T) {
		for _, arg := range []string{"--o=a", "---o=a"} {
			if err := shorthandCmd(t, table).ParseFlags([]string{arg}); err == nil {
				t.Errorf("want %s refused", arg)
			}
		}
	})
}

// shorthandCmd is a command with the string flag --new-name and the short
// forms in table.
func shorthandCmd(t *testing.T, table []configuration.Renamed) *cobra.Command {
	t.Helper()
	t.Cleanup(viper.Reset)
	cmd := &cobra.Command{Use: "test", Run: func(_ *cobra.Command, _ []string) {}}
	flag := &Flag{Name: "new-name", CfgKey: newKey, DefaultV: "", Usage: "test usage"}
	if err := Set(cmd, flag); err != nil {
		t.Fatal(err)
	}
	if err := SetRenamed(cmd.Flags(), []*Flag{flag}, table); err != nil {
		t.Fatal(err)
	}

	return cmd
}
