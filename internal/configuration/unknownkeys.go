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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// maxSuggestionDistance bounds how far a known key may be from a misspelled
// one and still be offered as the likely intended key.
const maxSuggestionDistance = 3

// knownKeys returns every key a config file or environment variable may set.
// Only cache-dir has no unleash flag behind it: it is the test map cache root,
// set by the cache-dir key or GREMLINS_CACHE_DIR.
func knownKeys() []string {
	keys := []string{
		GremlinsSilentKey,
		GremlinsCacheDirKey,
		UnleashDryRunKey,
		UnleashOutputStatusesKey,
		UnleashOutputKey,
		UnleashCIOutputKey,
		UnleashTagsKey,
		UnleashCoverPkgKey,
		UnleashCoverageProfileKey,
		UnleashCoverageElapsedKey,
		UnleashCoverageProfileOutKey,
		UnleashWorkersKey,
		UnleashTestCPUKey,
		UnleashTimeoutCoefficientKey,
		UnleashTestMemoryLimitKey,
		UnleashTimeoutMinKey,
		UnleashTimeoutMaxKey,
		UnleashCompileAllowanceKey,
		UnleashRetryTimedOutKey,
		UnleashSchemataKey,
		UnleashSchemataBuildTimeoutKey,
		UnleashIntegrationMode,
		UnleashCrossPackageKey,
		UnleashTestSelectionKey,
		UnleashMapWorkersKey,
		UnleashFailOnKey,
		UnleashConfirmKillsKey,
		UnleashExcludeFiles,
		UnleashDiffRef,
		UnleashThresholdEfficacyKey,
		UnleashThresholdMCoverageKey,
		UnleashThresholdMinMutantsKey,
		UnleashThresholdPackagesKey,
		UnleashOutputDiffStatusesKey,
		UnleashCacheDirKey,
		UnleashCacheSaltKey,
		UnleashCacheEnvIgnoreKey,
	}
	for _, mt := range mutator.Types {
		keys = append(keys, MutantTypeEnabledKey(mt))
	}

	return keys
}

// unknownKeysError returns an error naming every key in keys that is
// neither a known key nor a section holding one, or nil when there is none.
// A section key appears when the file leaves it empty, as in "unleash:"
// with every child commented out. The old key of a renamed setting is accepted
// but never suggested, and a removed key is reported with its replacement.
func unknownKeysError(keys []string, renamed []Renamed, removed map[string]string) error {
	known := knownKeys()
	accepted := acceptedKeys(known)
	for _, k := range oldKeys(renamed) {
		accepted[k] = struct{}{}
	}

	var unknown, problems []string
	for _, k := range keys {
		// Import paths hold dots, so the packages map is checked where it is read.
		if strings.HasPrefix(k, UnleashThresholdPackagesKey+".") {
			continue
		}
		if replacement, ok := removed[k]; ok {
			problems = append(problems, describeRemoved(k, replacement))

			continue
		}
		if _, ok := accepted[k]; !ok {
			unknown = append(unknown, describeUnknown(k, known))
		}
	}
	slices.Sort(problems)
	if len(unknown) > 0 {
		slices.Sort(unknown)
		problems = append(problems, "unknown keys in config: "+strings.Join(unknown, ", "))
	}
	if len(problems) == 0 {
		return nil
	}

	return errors.New(strings.Join(problems, "; "))
}

func describeRemoved(key, replacement string) string {
	if replacement == "" {
		return fmt.Sprintf("%q was removed", key)
	}

	return fmt.Sprintf("%q was removed, use %q", key, replacement)
}

func acceptedKeys(known []string) map[string]struct{} {
	accepted := make(map[string]struct{})
	for _, k := range known {
		parts := strings.Split(k, ".")
		for i := range parts {
			accepted[strings.Join(parts[:i+1], ".")] = struct{}{}
		}
	}

	return accepted
}

func describeUnknown(key string, known []string) string {
	if s := closestKey(key, known); s != "" {
		return fmt.Sprintf("%q (did you mean %q?)", key, s)
	}

	return fmt.Sprintf("%q", key)
}

// closestKey returns the known key nearest to key within
// maxSuggestionDistance, preferring the alphabetically first on a tie, or ""
// when none is that close.
func closestKey(key string, known []string) string {
	best, bestDist := "", maxSuggestionDistance+1
	for _, k := range slices.Sorted(slices.Values(known)) {
		d := levenshtein(key, k)
		if d < bestDist {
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
		curr := make([]int, len(b)+1)
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, curr[j-1]+1, prev[j-1]+cost)
		}
		prev = curr
	}

	return prev[len(b)]
}

// checkConfigFile returns an error naming every unknown or removed key in the
// config file at path, or a parse error naming the file; nil when path is empty
// or every key is known or renamed. The file is read on its own so keys set by
// flags, env vars or defaults are not checked.
func checkConfigFile(path string, renamed []Renamed, removed map[string]string) error {
	if path == "" {
		return nil
	}
	v, err := readConfigFile(path)
	if err != nil {
		return err
	}
	if err := unknownKeysError(v.AllKeys(), renamed, removed); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	return nil
}

// readConfigFile reads the config file at path into a viper of its own, which
// holds nothing from flags, the environment or defaults.
func readConfigFile(path string) (*viper.Viper, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml") // as Init does, so --config accepts any extension
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return v, nil
}
