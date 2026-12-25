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
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// Renamed is a setting whose old name still works, with a warning, until the
// next major release. The key names the GREMLINS_* variable too. The flags are
// empty when the setting has none, or when its flag keeps its name; the keys are
// empty when only the flag is renamed. OldShorthand is a letter that NewFlag no
// longer has.
//
// Only a single setting can be renamed, not a section nor the
// unleash.threshold.packages map. Nor can --silent and --config, which are
// registered on the root command: unleash fails to start if the table names one.
type Renamed struct {
	OldKey       string
	NewKey       string
	OldFlag      string
	NewFlag      string
	OldShorthand string
}

// KeyChanged reports whether the config key was renamed, and not only the flag.
func (r Renamed) KeyChanged() bool {
	return r.OldKey != "" && r.OldKey != r.NewKey
}

// oldKeys returns the old config keys in table that still work.
func oldKeys(table []Renamed) []string {
	var keys []string
	for _, r := range table {
		if r.KeyChanged() {
			keys = append(keys, r.OldKey)
		}
	}

	return keys
}

// renamedSettings lists every deprecated name. An entry stays until the next
// major release, then its old key moves to removedKeys. Each one is listed in
// the docs, under "Deprecated names" in upgrading.md.
var renamedSettings = append([]Renamed{
	{OldFlag: "threshold-mcover", NewFlag: "threshold-mutant-coverage"},
	{OldKey: "cache-dir", NewKey: UnleashTestMapDirKey},
	{OldKey: "unleash.map-workers", NewKey: UnleashTestMapWorkersKey, OldFlag: "map-workers", NewFlag: "test-map-workers"},
	{OldShorthand: "S", NewFlag: "output-statuses"},
}, renamedMutators()...)

// renamedMutators renames the flag, the config key and the variable of each
// mutator type with an old name.
func renamedMutators() []Renamed {
	table := make([]Renamed, 0, len(mutator.RenamedTypes))
	for _, r := range mutator.RenamedTypes {
		oldName, newName := TypeConfigName(r.Old), TypeConfigName(r.Type.String())
		table = append(table, Renamed{
			OldKey:  "mutants." + oldName + ".enabled",
			NewKey:  MutantTypeEnabledKey(r.Type),
			OldFlag: oldName,
			NewFlag: newName,
		})
	}

	return table
}

// removedKeys maps a config key that no longer works to the one that replaced
// it, or to "" when nothing did.
var removedKeys = map[string]string{}

// deprecationWarnings is what the last Init found, guarded by mutex.
var deprecationWarnings []string

// RenamedSettings returns the settings whose old name still works.
func RenamedSettings() []Renamed {
	return slices.Clone(renamedSettings)
}

// DeprecationWarnings returns a warning for each deprecated config key and
// variable the last Init found.
func DeprecationWarnings() []string {
	mutex.RLock()
	defer mutex.RUnlock()

	return slices.Clone(deprecationWarnings)
}

// DeprecationWarning says that oldName was used in place of newName, and that
// it had no effect when newName is set too. where, which may be empty, tells
// where oldName was found.
func DeprecationWarning(oldName, where, newName string, ignored bool) string {
	w := fmt.Sprintf("%s%s is deprecated, use %s", oldName, where, newName)
	if ignored {
		w += fmt.Sprintf(" (ignored: %s is set too)", newName)
	}

	return w
}

// applyRenamed makes the old variables and the old keys of the config file at
// path set the new ones, and returns a warning for each one in use. Each keeps
// its level, so an old variable still wins over a new key in the file. path is
// empty when no config file was read.
func applyRenamed(table []Renamed, path string) ([]string, error) {
	if len(table) == 0 {
		return nil, nil
	}
	// The file is read on its own, so a variable is never taken for its value.
	file := viper.New()
	if path != "" {
		var err error
		if file, err = readConfigFile(path); err != nil {
			return nil, err
		}
	}

	var warnings []string
	for _, r := range table {
		if !r.KeyChanged() {
			continue
		}
		if file.InConfig(r.OldKey) {
			ignored := file.InConfig(r.NewKey)
			if !ignored {
				if err := viper.MergeConfigMap(nested(r.NewKey, file.Get(r.OldKey))); err != nil {
					return nil, fmt.Errorf("%s: %s: %w", path, r.OldKey, err)
				}
			}
			warnings = append(warnings, DeprecationWarning(r.OldKey, " in "+path, r.NewKey, ignored))
		}

		oldEnv, newEnv := envName(r.OldKey), envName(r.NewKey)
		// Viper tries them in this order, so the new variable wins.
		if err := viper.BindEnv(r.NewKey, newEnv, oldEnv); err != nil {
			return nil, err
		}
		if oldEnv == newEnv {
			continue
		}
		// An empty variable counts as unset, as it does for viper.
		if os.Getenv(oldEnv) != "" {
			warnings = append(warnings, DeprecationWarning(oldEnv, "", newEnv, os.Getenv(newEnv) != ""))
		}
	}

	return warnings, nil
}

// nested is the config map that sets the dotted key to value.
func nested(key string, value any) map[string]any {
	parts := strings.Split(key, ".")
	for _, p := range slices.Backward(parts) {
		value = map[string]any{p: value}
	}
	m, _ := value.(map[string]any)

	return m
}

// envName is the environment variable that sets key.
func envName(key string) string {
	return strings.ToUpper(gremlinsEnvVarPrefix + "_" + envKeyReplacer.Replace(key))
}
