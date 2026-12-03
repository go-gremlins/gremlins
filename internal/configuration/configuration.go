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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mitchellh/go-homedir"
	"github.com/spf13/cast"
	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// This is the list of the keys available in config files and as flags.
const (
	GremlinsSilentKey            = "silent"
	UnleashDryRunKey             = "unleash.dry-run"
	UnleashOutputStatusesKey     = "unleash.output-statuses"
	UnleashOutputKey             = "unleash.output"
	UnleashTagsKey               = "unleash.tags"
	UnleashCoverPkgKey           = "unleash.coverpkg"
	UnleashCoverageProfileKey    = "unleash.coverage-profile"
	UnleashCoverageElapsedKey    = "unleash.coverage-elapsed"
	UnleashWorkersKey            = "unleash.workers"
	UnleashTestCPUKey            = "unleash.test-cpu"
	UnleashTimeoutCoefficientKey = "unleash.timeout-coefficient"
	UnleashTestMemoryLimitKey    = "unleash.test-memory-limit"
	// UnleashTimeoutMinKey is the floor under the per-mutant timeout.
	UnleashTimeoutMinKey         = "unleash.timeout-min"
	UnleashIntegrationMode       = "unleash.integration"
	UnleashCrossPackageKey       = "unleash.cross-package"
	UnleashTestSelectionKey      = "unleash.test-selection"
	UnleashFailOnKey             = "unleash.fail-on"
	UnleashExcludeFiles          = "unleash.exclude-files"
	UnleashDiffRef               = "unleash.diff"
	UnleashThresholdEfficacyKey  = "unleash.threshold.efficacy"
	UnleashThresholdMCoverageKey = "unleash.threshold.mutant-coverage"
	UnleashOutputDiffStatusesKey = "unleash.output-diff-statuses"
)

const (
	gremlinsCfgName      = ".gremlins"
	gremlinsEnvVarPrefix = "GREMLINS"

	xdgConfigHomeKey = "XDG_CONFIG_HOME"

	windowsOs = "windows"
)

// Init initializes the viper configuration for Gremlins.
//
// It sets the configuration file name as .gremlins.yaml, adds the passed paths as ConfigPaths
// AutomaticEnv configuration having GREMLINS as prefix.
// The environment variables take precedence over the configuration file and must be set in the
// format:
//
//	GREMLINS_<COMMAND NAME>_<FLAG NAME>
func Init(cPaths []string) error {
	replacer := strings.NewReplacer(".", "_", "-", "_")
	viper.SetEnvKeyReplacer(replacer)
	viper.SetEnvPrefix(gremlinsEnvVarPrefix)
	viper.AutomaticEnv()
	viper.SetConfigName(gremlinsCfgName)
	viper.SetConfigType("yaml")

	if isSpecificFile(cPaths) {
		viper.SetConfigFile(cPaths[0])
		err := viper.ReadInConfig()
		if err != nil {
			return fmt.Errorf("%s: %w", cPaths[0], err)
		}

		return checkKeys()
	}
	if arePathsNotSet(cPaths) {
		cPaths = defaultConfigPaths()
	}

	for _, p := range cPaths {
		viper.AddConfigPath(p)
	}

	if err := viper.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if errors.As(err, &notFound) {
			return nil
		}

		return fmt.Errorf("%s: %w", viper.ConfigFileUsed(), err)
	}

	return checkKeys()
}

// MutantTypeEnabledKey returns the configuration key for a mutant.
// The generated key will have the format 'mutants.mutant-name.enabled",
// which corresponds to the Yaml:
//
//		mutants:
//	 		mutant-name:
//	 			enabled: [bool]
func MutantTypeEnabledKey(mt mutator.Type) string {
	m := mt.String()
	m = strings.ReplaceAll(m, "_", "-")
	m = strings.ToLower(m)

	return fmt.Sprintf("mutants.%s.enabled", m)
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
	if root := findModuleRoot(); root != "" {
		result = append(result, root)
	}

	// Finally the current directory
	result = append(result, ".")

	return result
}

func findModuleRoot() string {
	// This function is duplicated from internal/gomodule. We should find a way
	// to use here gomodule. The problem is the point of initialization, because
	// configuration is initialised before gomodule.
	path, _ := os.Getwd()
	for {
		if fi, err := os.Stat(filepath.Join(path, "go.mod")); err == nil && !fi.IsDir() {
			return path
		}
		d := filepath.Dir(path)
		if d == path {
			break
		}
		path = d
	}

	return ""
}

var mutex sync.RWMutex

// Set offers synchronised access to Viper.
func Set[T any](k string, v T) {
	mutex.Lock()
	defer mutex.Unlock()
	viper.Set(k, v)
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

// Reset is used mainly for testing purposes, in order to clean up the Viper
// instance.
func Reset() {
	mutex.Lock()
	defer mutex.Unlock()
	viper.Reset()
}

// fileKeys are the keys of the list above that a config file may set.
var fileKeys = []string{
	GremlinsSilentKey, UnleashDryRunKey, UnleashOutputStatusesKey, UnleashOutputKey, UnleashTagsKey,
	UnleashCoverPkgKey, UnleashCoverageProfileKey, UnleashCoverageElapsedKey, UnleashWorkersKey, UnleashTestCPUKey,
	UnleashTimeoutCoefficientKey, UnleashTestMemoryLimitKey, UnleashTimeoutMinKey, UnleashIntegrationMode,
	UnleashCrossPackageKey, UnleashTestSelectionKey, UnleashFailOnKey, UnleashExcludeFiles, UnleashDiffRef,
	UnleashThresholdEfficacyKey, UnleashThresholdMCoverageKey, UnleashOutputDiffStatusesKey,
}

// KnownKeys returns every key a config file may set.
func KnownKeys() []string {
	keys := slices.Clone(fileKeys)
	for _, mt := range mutator.Types {
		keys = append(keys, MutantTypeEnabledKey(mt))
	}

	return keys
}

// checkKeys fails on the first key of the config file in use that Gremlins
// does not know, so a misspelled setting does not silently keep its default.
func checkKeys() error {
	file := viper.ConfigFileUsed()
	if file == "" {
		return nil
	}
	v := viper.New()
	v.SetConfigFile(file)
	v.SetConfigType("yaml")
	if err := v.ReadInConfig(); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	known := KnownKeys()
	keys := v.AllKeys()
	slices.Sort(keys)
	for _, k := range keys {
		if slices.Contains(known, k) {
			continue
		}
		if near := closest(k, known); near != "" {
			return fmt.Errorf("%s: unknown key %q, did you mean %q?", file, k, near)
		}

		return fmt.Errorf("%s: unknown key %q", file, k)
	}

	return nil
}

// closest returns the known key nearest to key, if it is near enough to be a
// misspelling of it.
func closest(key string, known []string) string {
	best, bestDist := "", len(key)/3+1
	for _, k := range known {
		if d := levenshtein(key, k); d < bestDist {
			best, bestDist = k, d
		}
	}

	return best
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}

	return prev[len(b)]
}
