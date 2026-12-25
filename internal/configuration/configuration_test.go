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

package configuration

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/mitchellh/go-homedir"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

func TestGetFromBoundPFlag(t *testing.T) {
	testCases := []struct {
		register func(fs *pflag.FlagSet, name string)
		check    func(t *testing.T, cfgKey string)
		name     string
		flagName string
		cfgKey   string
		args     []string
	}{
		{
			name:     "float64",
			flagName: "efficacy",
			cfgKey:   "unleash.threshold.efficacy",
			args:     []string{"--efficacy", "50"},
			register: func(fs *pflag.FlagSet, name string) { fs.Float64(name, 0, "") },
			check: func(t *testing.T, cfgKey string) {
				t.Helper()
				if got := Get[float64](cfgKey); got != 50.0 {
					t.Errorf("Get[float64](%q) = %v, want 50.0", cfgKey, got)
				}
			},
		},
		{
			name:     "duration",
			flagName: "timeout-min",
			cfgKey:   "unleash.timeout-min",
			args:     []string{"--timeout-min", "90s"},
			register: func(fs *pflag.FlagSet, name string) { fs.Duration(name, 0, "") },
			check: func(t *testing.T, cfgKey string) {
				t.Helper()
				if got, err := GetDuration(cfgKey); err != nil || got != 90*time.Second {
					t.Errorf("GetDuration(%q) = %v, %v, want 1m30s", cfgKey, got, err)
				}
			},
		},
		{
			name:     "int",
			flagName: "workers",
			cfgKey:   "unleash.workers",
			args:     []string{"--workers", "4"},
			register: func(fs *pflag.FlagSet, name string) { fs.Int(name, 0, "") },
			check: func(t *testing.T, cfgKey string) {
				t.Helper()
				if got := Get[int](cfgKey); got != 4 {
					t.Errorf("Get[int](%q) = %v, want 4", cfgKey, got)
				}
			},
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
			tc.register(fs, tc.flagName)
			if err := viper.BindPFlag(tc.cfgKey, fs.Lookup(tc.flagName)); err != nil {
				t.Fatal("BindPFlag should not fail")
			}
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal("Parse should not fail")
			}

			tc.check(t, tc.cfgKey)
			viper.Reset()
		})
	}
}

// IsSet tells a value someone chose from a flag's default.
func TestIsSet(t *testing.T) {
	testCases := []struct {
		name string
		args []string
		set  bool
		want bool
	}{
		{name: "flag left at its default", want: false},
		{name: "flag given", args: []string{"--on=false"}, want: true},
		{name: "set in the configuration", set: true, want: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			defer viper.Reset()
			fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
			fs.Bool("on", true, "")
			if err := viper.BindPFlag("unleash.on", fs.Lookup("on")); err != nil {
				t.Fatal(err)
			}
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if tc.set {
				Set("unleash.on", true)
			}

			if got := IsSet("unleash.on"); got != tc.want {
				t.Errorf("IsSet = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetDuration(t *testing.T) {
	testCases := []struct {
		value   any
		name    string
		want    time.Duration
		wantErr bool
	}{
		{name: "unset", value: nil},
		{name: "a duration", value: 90 * time.Second, want: 90 * time.Second},
		{name: "a string with a unit", value: "30s", want: 30 * time.Second},
		{name: "zero as a string", value: "0"},
		{name: "zero as a number", value: 0},
		{name: "a string without a unit", value: "30", wantErr: true},
		{name: "a number without a unit", value: 30, wantErr: true},
		{name: "a float without a unit", value: 1.5, wantErr: true},
		{name: "not a duration", value: "soon", wantErr: true},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			defer viper.Reset()
			if tc.value != nil {
				viper.Set("unleash.timeout-min", tc.value)
			}

			got, err := GetDuration("unleash.timeout-min")
			if (err != nil) != tc.wantErr {
				t.Fatalf("GetDuration error = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("GetDuration = %v, want %v", got, tc.want)
			}
		})
	}
}

type envEntry struct {
	name  string
	value string
}

func TestConfiguration(t *testing.T) {
	testCases := []struct {
		wantedConfig map[string]interface{}
		name         string
		configPaths  []string
		envEntries   []envEntry
		expectErr    bool
	}{
		{
			name:        "from single file",
			configPaths: []string{"testdata/config1/.gremlins.yaml"},
			wantedConfig: map[string]interface{}{
				"unleash.dry-run": true,
				"unleash.tags":    "tag1,tag2,tag3",
			},
		},
		{
			name:        "from returns error if unreadable",
			configPaths: []string{"testdata/config1/.gremlin"},
			wantedConfig: map[string]interface{}{
				"unleash.dry-run": true,
				"unleash.tags":    "tag1,tag2,tag3",
			},
			expectErr: true,
		},
		{
			name:        "from cfg",
			configPaths: []string{"./testdata/config1"},
			wantedConfig: map[string]interface{}{
				"unleash.dry-run": true,
				"unleash.tags":    "tag1,tag2,tag3",
			},
		},
		{
			name:        "from cfg multi",
			configPaths: []string{"./testdata/config2", "./testdata/config1"},
			wantedConfig: map[string]interface{}{
				"unleash.dry-run": true,
				"unleash.tags":    "tag1.2,tag2.2,tag3.2",
			},
		},
		{
			name: "from env",
			envEntries: []envEntry{
				{name: "GREMLINS_UNLEASH_DRY_RUN", value: "true"},
				{name: "GREMLINS_UNLEASH_TAGS", value: "tag1,tag2,tag3"},
			},
			wantedConfig: map[string]interface{}{
				"unleash.dry-run": "true",
				"unleash.tags":    "tag1,tag2,tag3",
			},
		},
		{
			name: "from cfg override with env",
			envEntries: []envEntry{
				{name: "GREMLINS_UNLEASH_TAGS", value: "tag1env,tag2env,tag3env"},
			},
			configPaths: []string{"./testdata/config1"},
			wantedConfig: map[string]interface{}{
				"unleash.dry-run": true,
				"unleash.tags":    "tag1env,tag2env,tag3env",
			},
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if tc.envEntries != nil {
				for _, e := range tc.envEntries {
					t.Setenv(e.name, e.value)
				}
			}
			err := Init(tc.configPaths)
			if tc.expectErr && err == nil {
				t.Fatal("expected error")
			}
			if tc.expectErr {
				return
			}

			for key, wanted := range tc.wantedConfig {
				got := Get[any](key)
				if got != wanted {
					t.Error(cmp.Diff(got, wanted))
				}
			}
			viper.Reset()
		})
	}
}

func TestConfigPaths(t *testing.T) {
	home, _ := homedir.Dir()

	t.Run("it lookups in default locations", func(t *testing.T) {
		oldDir, _ := os.Getwd()
		_ = os.Chdir("testdata/config1")
		defer func(dir string) {
			_ = os.Chdir(dir)
		}(oldDir)

		var want []string

		// First global
		if runtime.GOOS != windowsOs {
			want = append(want, "/etc/gremlins")
		}

		// Then $XDG_CONFIG_HOME and $HOME
		want = append(want,
			filepath.Join(home, ".config", "gremlins", "gremlins"),
			filepath.Join(home, ".gremlins"),
		)

		// Then module root, then current folder
		moduleRoot, _ := os.Getwd()
		want = append(want, moduleRoot, ".")

		got := defaultConfigPaths()

		if !cmp.Equal(got, want) {
			t.Error(cmp.Diff(got, want))
		}
	})

	t.Run("no module root if not in go module", func(t *testing.T) {
		oldDir, _ := os.Getwd()
		_ = os.Chdir(t.TempDir())
		defer func(dir string) {
			_ = os.Chdir(dir)
		}(oldDir)

		var want []string

		// First global
		if runtime.GOOS != windowsOs {
			want = append(want, "/etc/gremlins")
		}

		// Then $XDG_CONFIG_HOME and $HOME, then current folder
		want = append(want,
			filepath.Join(home, ".config", "gremlins", "gremlins"),
			filepath.Join(home, ".gremlins"),
			".",
		)

		got := defaultConfigPaths()

		if !cmp.Equal(got, want) {
			t.Error(cmp.Diff(got, want))
		}
	})

	t.Run("when XDG_CONFIG_HOME is set, it lookups in that locations", func(t *testing.T) {
		oldDir, _ := os.Getwd()
		_ = os.Chdir("testdata/config1")
		defer func(dir string) {
			_ = os.Chdir(dir)
		}(oldDir)

		customPath := filepath.Join("my", "custom", "path")
		t.Setenv("XDG_CONFIG_HOME", customPath)

		var want []string

		// First global
		if runtime.GOOS != windowsOs {
			want = append(want, "/etc/gremlins")
		}

		// Then $XDG_CONFIG_HOME and $HOME
		want = append(want,
			filepath.Join(customPath, "gremlins", "gremlins"),
			filepath.Join(home, ".gremlins"))

		// Then Go module root, then current directory
		moduleRoot, _ := os.Getwd()
		want = append(want, moduleRoot, ".")

		got := defaultConfigPaths()

		if !cmp.Equal(got, want) {
			t.Error(cmp.Diff(got, want))
		}
	})
}

func TestGeneratesMutantTypeEnabledKey(t *testing.T) {
	mt := mutator.ArithmeticBase
	want := "mutants.arithmetic-base.enabled"

	got := MutantTypeEnabledKey(mt)

	if got != want {
		t.Errorf("expected %q, got %q", mt, want)
	}
}

func TestViperSynchronisedAccess(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		value any
		name  string
		key   string
	}{
		{
			name:  "bool",
			key:   "tvsa.bool.key",
			value: true,
		},
		{
			name:  "int",
			key:   "tvsa.int.key",
			value: 10,
		},
		{
			name:  "float64",
			key:   "tvsa.float64.key",
			value: float64(10),
		},
		{
			name:  "string",
			key:   "tvsa.string.key",
			value: "test string",
		},
		{
			name:  "char",
			key:   "tvsa.char.key",
			value: 'a',
		},
	}
	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			Set(tc.key, tc.value)

			got := Get[any](tc.key)

			if !cmp.Equal(got, tc.value) {
				t.Errorf("expected %v, got %v", tc.value, got)
			}
		})
	}
}

func TestReset(t *testing.T) {
	Set("test.key", true)

	Reset()

	got := Get[bool]("test.key")

	if got != false {
		t.Errorf("expected config to be reset")
	}
}

func TestConfigurationUnknownKeys(t *testing.T) {
	testCases := []struct {
		name         string
		configPaths  []string
		wantContains []string
		wantErr      bool
	}{
		{
			name:         "explicit file with a typo",
			configPaths:  []string{"testdata/unknownkey/.gremlins.yaml"},
			wantErr:      true,
			wantContains: []string{"testdata/unknownkey/.gremlins.yaml", `"unleash.worker"`, `did you mean "unleash.workers"`},
		},
		{
			name:         "discovered file with a typo",
			configPaths:  []string{"./testdata/unknownkey"},
			wantErr:      true,
			wantContains: []string{`"unleash.worker"`},
		},
		{name: "empty sections", configPaths: []string{"./testdata/emptysection"}},
		{name: "documented reference config", configPaths: []string{"./testdata/reference"}},
		{name: "valid config", configPaths: []string{"./testdata/config1"}},
		{name: "explicit file with a non-yaml extension", configPaths: []string{"testdata/nonstdext/gremlins.conf"}},
		{
			name:         "discovered malformed file",
			configPaths:  []string{"./testdata/malformed"},
			wantErr:      true,
			wantContains: []string{"testdata/malformed/.gremlins.yaml"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(viper.Reset)

			err := Init(tc.configPaths)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			for _, s := range tc.wantContains {
				// Viper names a discovered file with the OS separator.
				if !strings.Contains(filepath.ToSlash(err.Error()), s) {
					t.Errorf("error %q does not contain %q", err, s)
				}
			}
		})
	}
}

func TestArePathsNotSet(t *testing.T) {
	testCases := map[string]struct {
		paths []string
		want  bool
	}{
		"none":      {want: true},
		"one empty": {paths: []string{""}, want: true},
		"one set":   {paths: []string{"a"}},
		"two":       {paths: []string{"", ""}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			if got := arePathsNotSet(tc.paths); got != tc.want {
				t.Errorf("arePathsNotSet(%q) = %t, want %t", tc.paths, got, tc.want)
			}
		})
	}
}

// The report lists every setting a run reads, so a reader need not guess the defaults.
func TestEffectiveListsEveryKnownKey(t *testing.T) {
	defer viper.Reset()
	viper.Set(UnleashWorkersKey, 3)

	got := Effective()

	if got[UnleashWorkersKey] != 3 {
		t.Errorf("want 3 workers, got %v", got[UnleashWorkersKey])
	}
	for _, k := range []string{UnleashDiffRef, MutantTypeEnabledKey(mutator.ArithmeticBase)} {
		if _, ok := got[k]; !ok {
			t.Errorf("want %s listed", k)
		}
	}
}

// Each renamed setting reads its old key and its old variable, and says so.
func TestRenamedSettingsReadTheirOldNames(t *testing.T) {
	testCases := []struct {
		want        any
		get         func(string) any
		oldKey      string
		newKey      string
		file        string
		oldVariable string
		newVariable string
		value       string
	}{
		{
			oldKey: "cache-dir", newKey: "unleash.test-map-dir", file: "cache-dir: /maps\n",
			oldVariable: "GREMLINS_CACHE_DIR", newVariable: "GREMLINS_UNLEASH_TEST_MAP_DIR",
			value: "/maps", get: func(k string) any { return Get[string](k) }, want: "/maps",
		},
		{
			oldKey: "unleash.map-workers", newKey: "unleash.test-map-workers", file: "unleash:\n  map-workers: 3\n",
			oldVariable: "GREMLINS_UNLEASH_MAP_WORKERS", newVariable: "GREMLINS_UNLEASH_TEST_MAP_WORKERS",
			value: "3", get: func(k string) any { return Get[int](k) }, want: 3,
		},
		{
			oldKey: "mutants.invert-loopctrl.enabled", newKey: "mutants.invert-loop-control.enabled",
			file:        "mutants:\n  invert-loopctrl:\n    enabled: true\n",
			oldVariable: "GREMLINS_MUTANTS_INVERT_LOOPCTRL_ENABLED", newVariable: "GREMLINS_MUTANTS_INVERT_LOOP_CONTROL_ENABLED",
			value: "true", get: func(k string) any { return Get[bool](k) }, want: true,
		},
		{
			oldKey: "mutants.invert-bwassign.enabled", newKey: "mutants.invert-bitwise-assignments.enabled",
			file:        "mutants:\n  invert-bwassign:\n    enabled: false\n",
			oldVariable: "GREMLINS_MUTANTS_INVERT_BWASSIGN_ENABLED", newVariable: "GREMLINS_MUTANTS_INVERT_BITWISE_ASSIGNMENTS_ENABLED",
			value: "false", get: func(k string) any { return Get[bool](k) }, want: false,
		},
	}
	for _, tc := range testCases {
		check := func(t *testing.T, cfgDir, oldName, newName string) {
			t.Helper()
			if err := Init([]string{cfgDir}); err != nil {
				t.Fatal(err)
			}
			if got := tc.get(tc.newKey); got != tc.want {
				t.Errorf("want %s %v, got %v", tc.newKey, tc.want, got)
			}
			warnings := DeprecationWarnings()
			if len(warnings) != 1 || !strings.Contains(warnings[0], oldName) || !strings.Contains(warnings[0], "use "+newName) {
				t.Errorf("want one warning to use %s instead of %s, got %q", newName, oldName, warnings)
			}
		}
		// Whoever runs the tests may have set either. Viper ignores an empty one.
		clearVariables := func(t *testing.T) {
			t.Helper()
			t.Cleanup(Reset)
			for _, c := range testCases {
				t.Setenv(c.oldVariable, "")
				t.Setenv(c.newVariable, "")
			}
		}
		t.Run(tc.oldKey+" in the config file", func(t *testing.T) {
			clearVariables(t)
			cfgDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(cfgDir, ".gremlins.yaml"), []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}

			check(t, cfgDir, tc.oldKey, tc.newKey)
		})
		t.Run(tc.oldVariable, func(t *testing.T) {
			clearVariables(t)
			t.Setenv(tc.oldVariable, tc.value)

			check(t, t.TempDir(), tc.oldVariable, tc.newVariable)
		})
	}
}

// cache-dir moved from the top level into the unleash section, so check that
// the new name still wins there when both are set.
func TestTestMapDirWinsOverItsOldName(t *testing.T) {
	testCases := []struct {
		variables map[string]string
		name      string
		file      string
		warning   string
	}{
		{
			name:    "both keys in the config file",
			file:    "cache-dir: /old\nunleash:\n  test-map-dir: /new\n",
			warning: "is deprecated, use unleash.test-map-dir (ignored: unleash.test-map-dir is set too)",
		},
		{
			name:      "both variables",
			variables: map[string]string{"GREMLINS_CACHE_DIR": "/old", "GREMLINS_UNLEASH_TEST_MAP_DIR": "/new"},
			warning: "GREMLINS_CACHE_DIR is deprecated, use GREMLINS_UNLEASH_TEST_MAP_DIR " +
				"(ignored: GREMLINS_UNLEASH_TEST_MAP_DIR is set too)",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(Reset)
			// Whoever runs the tests may have set either. Viper ignores an empty one.
			for _, v := range []string{"GREMLINS_CACHE_DIR", "GREMLINS_UNLEASH_TEST_MAP_DIR"} {
				t.Setenv(v, tc.variables[v])
			}
			cfgDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(cfgDir, ".gremlins.yaml"), []byte(tc.file), 0o600); err != nil {
				t.Fatal(err)
			}

			if err := Init([]string{cfgDir}); err != nil {
				t.Fatal(err)
			}

			if got := Get[string](UnleashTestMapDirKey); got != "/new" {
				t.Errorf("want the new name to win with /new, got %q", got)
			}
			warnings := DeprecationWarnings()
			if len(warnings) != 1 || !strings.Contains(warnings[0], tc.warning) {
				t.Errorf("want one warning with %q, got %q", tc.warning, warnings)
			}
		})
	}
}

// A variable named after a section sets nothing, so it must not hide the
// section's settings from the config file or their defaults.
func TestSectionVariableHidesNoSetting(t *testing.T) {
	arithmeticBase := MutantTypeEnabledKey(mutator.ArithmeticBase)
	for _, name := range []string{
		"GREMLINS_MUTANTS",
		"GREMLINS_MUTANTS_ARITHMETIC_BASE",
		"GREMLINS_UNLEASH",
		"GREMLINS_UNLEASH_THRESHOLD",
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(viper.Reset)
			t.Setenv(name, "true")
			viper.SetDefault(arithmeticBase, true)
			cfgDir := t.TempDir()
			cfg := []byte("unleash:\n  threshold:\n    efficacy: 80\n")
			if err := os.WriteFile(filepath.Join(cfgDir, ".gremlins.yaml"), cfg, 0o600); err != nil {
				t.Fatal(err)
			}

			if err := Init([]string{cfgDir}); err != nil {
				t.Fatal(err)
			}

			if !Get[bool](arithmeticBase) {
				t.Errorf("want %s left at its default, true", arithmeticBase)
			}
			if got := Get[float64](UnleashThresholdEfficacyKey); got != 80 {
				t.Errorf("want the efficacy threshold of the config file, 80, got %v", got)
			}
		})
	}
}

// Every setting can be given by the variable named after its key.
func TestEverySettingReadsItsVariable(t *testing.T) {
	for _, k := range append(knownKeys(), UnleashMutantKey) {
		t.Run(k, func(t *testing.T) {
			t.Cleanup(viper.Reset)
			name := "GREMLINS_" + strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(k))
			t.Setenv(name, "from-env")

			if err := Init([]string{t.TempDir()}); err != nil {
				t.Fatal(err)
			}

			if got := Get[any](k); got != "from-env" {
				t.Errorf("want %s read from %s, got %v", k, name, got)
			}
		})
	}
}

// A shard passes whatever its scores, so one that a file or a variable could
// set would keep every later run green.
func TestShardIsAFlagOnly(t *testing.T) {
	t.Cleanup(viper.Reset)
	t.Setenv("GREMLINS_UNLEASH_SHARD", "1/2")
	if err := Init([]string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if IsSet(UnleashShardKey) {
		t.Errorf("want the variable to set no shard, got %v", Get[any](UnleashShardKey))
	}

	path := filepath.Join(t.TempDir(), ".gremlins.yaml")
	if err := os.WriteFile(path, []byte("unleash:\n  shard: 1/2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Init([]string{path}); err == nil || !strings.Contains(err.Error(), `"unleash.shard"`) {
		t.Errorf("want the configuration file refused, got %v", err)
	}
}

// A merge judges by the settings of the shards, whatever is set where it runs.
func TestReplaceLeavesNothingElseSet(t *testing.T) {
	t.Cleanup(viper.Reset)
	t.Setenv("GREMLINS_UNLEASH_FAIL_ON", "errored")
	if err := Init([]string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	Set(UnleashTagsKey, "old")

	Replace(map[string]any{UnleashThresholdEfficacyKey: 80.0, UnleashThresholdPackagesKey: nil})

	if got := Get[float64](UnleashThresholdEfficacyKey); got != 80 {
		t.Errorf("want the new value, 80, got %v", got)
	}
	for _, k := range []string{UnleashFailOnKey, UnleashTagsKey, UnleashThresholdPackagesKey} {
		if IsSet(k) {
			t.Errorf("want %s unset, got %v", k, Get[any](k))
		}
	}
}

// The variable the docs give as an example must set a setting.
func TestDocsVariableExampleSetsASetting(t *testing.T) {
	page, err := os.ReadFile("../../docs/docs/usage/configuration.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(page), "export GREMLINS_")
	if !ok {
		t.Fatal("no variable example in the configuration docs")
	}
	name, _, _ := strings.Cut(after, "=")
	for _, k := range knownKeys() {
		if strings.ToUpper(strings.NewReplacer(".", "_", "-", "_").Replace(k)) == name {
			return
		}
	}
	t.Errorf("GREMLINS_%s sets no setting", name)
}
