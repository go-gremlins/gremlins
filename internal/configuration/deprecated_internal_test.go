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

package configuration

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestApplyRenamed(t *testing.T) {
	const (
		oldEnv = "GREMLINS_UNLEASH_OLD_NAME"
		newEnv = "GREMLINS_UNLEASH_NEW_NAME"
	)
	table := []Renamed{{OldKey: "unleash.old-name", NewKey: "unleash.new-name", OldFlag: "old-name", NewFlag: "new-name"}}

	testCases := []struct {
		want     any
		env      map[string]string
		name     string
		config   string
		warnings []string
	}{
		{name: "neither name is set"},
		{
			name:     "the old key",
			config:   "unleash:\n  old-name: c\n",
			want:     "c",
			warnings: []string{"unleash.old-name in <path> is deprecated, use unleash.new-name"},
		},
		{
			name:     "the old key set to false",
			config:   "unleash:\n  old-name: false\n",
			want:     false,
			warnings: []string{"unleash.old-name in <path> is deprecated, use unleash.new-name"},
		},
		{
			name:     "the old key set to 0",
			config:   "unleash:\n  old-name: 0\n",
			want:     0,
			warnings: []string{"unleash.old-name in <path> is deprecated, use unleash.new-name"},
		},
		{
			name:     "both keys",
			config:   "unleash:\n  old-name: c\n  new-name: n\n",
			want:     "n",
			warnings: []string{"unleash.old-name in <path> is deprecated, use unleash.new-name (ignored: unleash.new-name is set too)"},
		},
		{
			name:     "the old variable over the new key",
			config:   "unleash:\n  new-name: n\n",
			env:      map[string]string{oldEnv: "e"},
			want:     "e",
			warnings: []string{oldEnv + " is deprecated, use " + newEnv},
		},
		{
			name:     "the new variable over the old key",
			config:   "unleash:\n  old-name: c\n",
			env:      map[string]string{newEnv: "f"},
			want:     "f",
			warnings: []string{"unleash.old-name in <path> is deprecated, use unleash.new-name"},
		},
		{
			name:     "both variables",
			env:      map[string]string{oldEnv: "e", newEnv: "f"},
			want:     "f",
			warnings: []string{oldEnv + " is deprecated, use " + newEnv + " (ignored: " + newEnv + " is set too)"},
		},
		{
			name: "an empty variable is unset",
			env:  map[string]string{oldEnv: ""},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(Reset)
			t.Setenv(oldEnv, tc.env[oldEnv])
			t.Setenv(newEnv, tc.env[newEnv])
			path := ""
			if tc.config != "" {
				path = writeConfig(t, tc.config+"  workers: 3\n")
			}
			if err := initViper([]string{path}); err != nil {
				t.Fatal(err)
			}

			warnings, err := applyRenamed(table, path)
			if err != nil {
				t.Fatal(err)
			}

			if got := viper.Get("unleash.new-name"); got != tc.want {
				t.Errorf("want value %v (%T), got %v (%T)", tc.want, tc.want, got, got)
			}
			if path != "" {
				for i, w := range warnings {
					warnings[i] = strings.ReplaceAll(w, path, "<path>")
				}
			}
			if !slices.Equal(warnings, tc.warnings) {
				t.Errorf("want warnings %q, got %q", tc.warnings, warnings)
			}
			if path != "" && viper.GetInt(UnleashWorkersKey) != 3 {
				t.Errorf("want the sibling key kept, got %v", viper.Get(UnleashWorkersKey))
			}
		})
	}
}

// A dot and a dash both become an underscore, so a key can be renamed while
// its variable keeps its name.
func TestApplyRenamedKeepsAVariableWhoseNameDoesNotChange(t *testing.T) {
	t.Cleanup(Reset)
	t.Setenv("GREMLINS_UNLEASH_NEW_NAME", "e")
	t.Setenv("GREMLINS_UNLEASH_OTHER_OLD", "o")
	if err := initViper([]string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}

	warnings, err := applyRenamed([]Renamed{
		{OldKey: "unleash.new.name", NewKey: "unleash.new-name"},
		{OldKey: "unleash.other-old", NewKey: "unleash.other-new"},
	}, "")
	if err != nil {
		t.Fatal(err)
	}

	want := []string{DeprecationWarning("GREMLINS_UNLEASH_OTHER_OLD", "", "GREMLINS_UNLEASH_OTHER_NEW", false)}
	if !slices.Equal(warnings, want) {
		t.Errorf("want a warning for the other variable alone, got %q", warnings)
	}
	if got := viper.Get("unleash.new-name"); got != "e" {
		t.Errorf("want e, got %v", got)
	}
}

// A flag can be renamed while its key, and so its variable, keeps its name.
func TestRenamedFlagLeavesItsKeyAlone(t *testing.T) {
	testCases := map[string]Renamed{
		"no keys":                {OldFlag: "old-name", NewFlag: "new-name"},
		"only the new key":       {NewKey: UnleashWorkersKey, OldFlag: "old-name", NewFlag: "new-name"},
		"the same key, repeated": {OldKey: UnleashWorkersKey, NewKey: UnleashWorkersKey, OldFlag: "old-name", NewFlag: "new-name"},
	}
	for name, r := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(Reset)
			t.Setenv("GREMLINS_UNLEASH_WORKERS", "")
			path := writeConfig(t, "unleash:\n  workers: 3\n")
			if err := initViper([]string{path}); err != nil {
				t.Fatal(err)
			}

			warnings, err := applyRenamed([]Renamed{r}, path)
			if err != nil {
				t.Fatal(err)
			}

			if len(warnings) != 0 {
				t.Errorf("want no warning, got %q", warnings)
			}
			if got := Get[int](UnleashWorkersKey); got != 3 {
				t.Errorf("want 3 workers, got %d", got)
			}
			if got := oldKeys([]Renamed{r}); len(got) != 0 {
				t.Errorf("want no old key, got %q", got)
			}
		})
	}
}

func TestInitReportsDeprecationWarnings(t *testing.T) {
	t.Cleanup(Reset)
	saved := renamedSettings
	t.Cleanup(func() { renamedSettings = saved })
	renamedSettings = []Renamed{{OldKey: "unleash.old-name", NewKey: UnleashWorkersKey}}
	t.Setenv("GREMLINS_UNLEASH_WORKERS", "")
	t.Setenv("GREMLINS_UNLEASH_OLD_NAME", "")

	if err := Init([]string{writeConfig(t, "unleash:\n  old-name: 3\n")}); err != nil {
		t.Fatal(err)
	}

	if got := Get[int](UnleashWorkersKey); got != 3 {
		t.Errorf("want 3 workers, got %d", got)
	}
	if got := DeprecationWarnings(); len(got) != 1 {
		t.Errorf("want one warning, got %q", got)
	}
	Reset()
	if got := DeprecationWarnings(); len(got) != 0 {
		t.Errorf("want Reset to clear the warnings, got %q", got)
	}
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gremlins.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}
