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

// Package configuration manages application settings from flags, config files, and environment variables.
package configuration

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/mitchellh/go-homedir"
	"github.com/spf13/cast"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// This is the list of the keys available in config files and as flags.
const (
	GremlinsSilentKey            = "silent"
	UnleashDryRunKey             = "unleash.dry-run"
	UnleashOutputStatusesKey     = "unleash.output-statuses"
	UnleashOutputKey             = "unleash.output"
	UnleashOutputFormatKey       = "unleash.output-format"
	UnleashCIOutputKey           = "unleash.ci-output"
	UnleashTagsKey               = "unleash.tags"
	UnleashCoverPkgKey           = "unleash.coverpkg"
	UnleashCoverageProfileKey    = "unleash.coverage-profile"
	UnleashCoverageElapsedKey    = "unleash.coverage-elapsed"
	UnleashCoverageProfileOutKey = "unleash.coverage-profile-out"
	UnleashWorkersKey            = "unleash.workers"
	UnleashTestCPUKey            = "unleash.test-cpu"
	UnleashTimeoutCoefficientKey = "unleash.timeout-coefficient"
	UnleashTestMemoryLimitKey    = "unleash.test-memory-limit"
	// UnleashTimeoutMinKey is the floor under the per-mutant timeout.
	UnleashTimeoutMinKey = "unleash.timeout-min"
	// UnleashTimeoutMaxKey is the ceiling over the per-mutant timeout.
	UnleashTimeoutMaxKey = "unleash.timeout-max"
	// UnleashCompileAllowanceKey is the time a mutant's test command may take
	// over its run bound, to build the tests.
	UnleashCompileAllowanceKey = "unleash.compile-allowance"
	UnleashRetryTimedOutKey    = "unleash.retry-timed-out"
	// UnleashSchemataKey runs the mutants against one schema build.
	UnleashSchemataKey = "unleash.schemata"
	// UnleashSchemataBuildTimeoutKey bounds a --schemata run's one build.
	UnleashSchemataBuildTimeoutKey = "unleash.schemata-build-timeout"
	// UnleashStopAtFirstFailureKey ends a schema binary's run at the first test
	// that fails.
	UnleashStopAtFirstFailureKey = "unleash.stop-at-first-failure"
	UnleashIntegrationMode       = "unleash.integration"
	UnleashCrossPackageKey       = "unleash.cross-package"
	UnleashTestSelectionKey      = "unleash.test-selection"
	// UnleashTestMapDirKey is the directory the test map is kept under, in
	// gremlins/testmap, instead of the user cache directory.
	UnleashTestMapDirKey         = "unleash.test-map-dir"
	UnleashTestMapWorkersKey     = "unleash.test-map-workers"
	UnleashFailOnKey             = "unleash.fail-on"
	UnleashConfirmKillsKey       = "unleash.confirm-kills"
	UnleashDetectEquivalentKey   = "unleash.detect-equivalent"
	UnleashExcludeFiles          = "unleash.exclude-files"
	UnleashExcludeCalls          = "unleash.exclude-calls"
	UnleashDiffRef               = "unleash.diff"
	UnleashThresholdEfficacyKey  = "unleash.threshold.efficacy"
	UnleashThresholdMCoverageKey = "unleash.threshold.mutant-coverage"
	// UnleashThresholdPackagesKey maps import paths to their own thresholds.
	UnleashThresholdPackagesKey = "unleash.threshold.packages"
	// UnleashThresholdMinMutantsKey is how many mutants a package needs before
	// its thresholds hold.
	UnleashThresholdMinMutantsKey = "unleash.threshold.min-mutants"
	UnleashOutputDiffStatusesKey  = "unleash.output-diff-statuses"
	UnleashMutantKey              = "unleash.mutant"
	UnleashShardKey               = "unleash.shard"
	UnleashCacheDirKey            = "unleash.cache-dir"
	UnleashCacheSaltKey           = "unleash.cache-salt"
	UnleashCacheEnvIgnoreKey      = "unleash.cache-env-ignore"
)

const (
	gremlinsCfgName      = ".gremlins"
	gremlinsEnvVarPrefix = "GREMLINS"

	xdgConfigHomeKey = "XDG_CONFIG_HOME"

	windowsOs = "windows"
)

// envKeyReplacer turns a key into the rest of its variable's name.
var envKeyReplacer = strings.NewReplacer(".", "_", "-", "_")

// Init initializes the viper configuration for Gremlins.
//
// It sets the configuration file name as .gremlins.yaml, adds the passed paths as ConfigPaths
// and binds each setting to its environment variable, having GREMLINS as prefix.
// The environment variables take precedence over the configuration file and must be set in the
// format:
//
//	GREMLINS_<COMMAND NAME>_<FLAG NAME>
//
// It returns an error when the config file it reads cannot be parsed or sets a
// key Gremlins does not know; the error names the file and each unknown key.
//
// A deprecated key or variable sets the one that replaced it, and
// DeprecationWarnings reports it.
func Init(cPaths []string) error {
	if err := initViper(cPaths); err != nil {
		return err
	}
	path := viper.ConfigFileUsed()
	if err := checkConfigFile(path, renamedSettings, removedKeys); err != nil {
		return err
	}
	warnings, err := applyRenamed(renamedSettings, path)
	if err != nil {
		return err
	}
	mutex.Lock()
	defer mutex.Unlock()
	deprecationWarnings = warnings

	return nil
}

// initViper points viper at the environment and at the config file, and reads
// the file.
func initViper(cPaths []string) error {
	viper.SetEnvKeyReplacer(envKeyReplacer)
	viper.SetEnvPrefix(gremlinsEnvVarPrefix)
	if err := bindEnv(); err != nil {
		return err
	}
	viper.SetConfigName(gremlinsCfgName)
	viper.SetConfigType("yaml")

	if isSpecificFile(cPaths) {
		viper.SetConfigFile(cPaths[0])

		return viper.ReadInConfig()
	}
	if arePathsNotSet(cPaths) {
		cPaths = defaultConfigPaths()
	}

	for _, p := range cPaths {
		viper.AddConfigPath(p)
	}

	_ = viper.ReadInConfig() // ignoring error if file not present

	return nil
}

// bindEnv lets every setting be given by its own variable. viper.AutomaticEnv
// would do it too, but there a variable named after a section, such as
// GREMLINS_UNLEASH, hides all of the section's settings.
func bindEnv() error {
	// --mutant is a flag only, so it is not a key a config file may hold. --shard
	// is not bound either: a shard exits 0 whatever its scores, so a variable left
	// set would keep a CI job green.
	for _, k := range append(knownKeys(), UnleashMutantKey) {
		if err := viper.BindEnv(k); err != nil {
			return err
		}
	}

	return nil
}

// MutantTypeEnabledKey returns the configuration key for a mutant.
// The generated key will have the format 'mutants.mutant-name.enabled",
// which corresponds to the Yaml:
//
//		mutants:
//	 		mutant-name:
//	 			enabled: [bool]
func MutantTypeEnabledKey(mt mutator.Type) string {
	return fmt.Sprintf("mutants.%s.enabled", TypeConfigName(mt.String()))
}

// TypeConfigName is the name of a mutator type in config keys and flags, such
// as "arithmetic-base" for ARITHMETIC_BASE.
func TypeConfigName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}

func isSpecificFile(cPaths []string) bool {
	return len(cPaths) == 1 && filepath.Ext(cPaths[0]) != ""
}

func arePathsNotSet(cPaths []string) bool {
	return len(cPaths) == 0 || len(cPaths) == 1 && cPaths[0] == ""
}

func defaultConfigPaths() []string {
	result := make([]string, 0, 4)

	// First global config
	if runtime.GOOS != windowsOs {
		result = append(result, "/etc/gremlins")
	}

	// Then $XDG_CONFIG_HOME
	xchLocation, _ := homedir.Expand("~/.config")
	if x := os.Getenv(xdgConfigHomeKey); x != "" {
		xchLocation = x
	}
	xchLocation = filepath.Join(xchLocation, "gremlins", "gremlins")
	result = append(result, xchLocation)

	// Then $HOME
	homeLocation, err := homedir.Expand("~/.gremlins")
	if err != nil {
		return result
	}
	result = append(result, homeLocation)

	// Then the Go module root
	if wd, err := os.Getwd(); err == nil {
		if root := gomodule.FindRoot(wd); root != "" {
			result = append(result, root)
		}
	}

	// Finally the current directory
	result = append(result, ".")

	return result
}

var mutex sync.RWMutex

// Set offers synchronised access to Viper.
func Set[T any](k string, v T) {
	mutex.Lock()
	defer mutex.Unlock()
	viper.Set(k, v)
}

// IsSet reports whether k was given by a flag, the configuration file, the
// environment or Set, rather than left at its default.
func IsSet(k string) bool {
	mutex.RLock()
	defer mutex.RUnlock()

	return viper.IsSet(k)
}

// Get offers synchronised access to Viper.
//
// Values bound from pflag may surface through viper.Get as their string
// representation rather than the native Go type, so a plain type assertion
// would silently yield the zero value. Coerce via spf13/cast for the
// numeric and string types Gremlins uses, falling back to the assertion
// for anything else (slices, custom types).
func Get[T any](k string) T {
	mutex.RLock()
	defer mutex.RUnlock()

	v := viper.Get(k)
	var zero T
	if v == nil {
		return zero
	}

	var coerced any
	switch any(zero).(type) {
	case float64:
		coerced = cast.ToFloat64(v)
	case int:
		coerced = cast.ToInt(v)
	case bool:
		coerced = cast.ToBool(v)
	case string:
		coerced = cast.ToString(v)
	default:
		coerced = v
	}

	r, _ := coerced.(T)

	return r
}

// GetDuration returns the configuration value for key k as a duration.
//
// Get cannot be used: a duration bound from a pflag or read from YAML arrives
// as a string. A value without a unit is an error rather than nanoseconds, so
// "timeout-min: 30" does not silently become 30ns.
func GetDuration(k string) (time.Duration, error) {
	mutex.RLock()
	defer mutex.RUnlock()

	switch v := viper.Get(k).(type) {
	case nil:
		return 0, nil
	case time.Duration:
		return v, nil
	case string:
		d, err := time.ParseDuration(v)
		if err != nil {
			return 0, fmt.Errorf("%s: %w (use a unit, such as 30s)", k, err)
		}

		return d, nil
	default:
		if cast.ToFloat64(v) == 0 {
			return 0, nil
		}

		return 0, fmt.Errorf("%s: %v has no unit (use one, such as 30s)", k, v)
	}
}

// Effective returns the value of every setting a run reads, after flags,
// the config file and defaults have been applied.
func Effective() map[string]any {
	mutex.RLock()
	defer mutex.RUnlock()

	settings := map[string]any{}
	// --mutant and --shard are flags only, so no config file may hold them.
	for _, k := range append(knownKeys(), UnleashMutantKey, UnleashShardKey) {
		settings[k] = viper.Get(k)
	}

	return settings
}

// Replace makes settings, as Effective returned them, the whole configuration:
// flags, the config file and the environment no longer count.
func Replace(settings map[string]any) {
	Reset()
	for k, v := range settings {
		if v != nil {
			Set(k, v)
		}
	}
}

// Reset is used mainly for testing purposes, in order to clean up the Viper
// instance.
func Reset() {
	mutex.Lock()
	defer mutex.Unlock()
	viper.Reset()
	deprecationWarnings = nil
}
