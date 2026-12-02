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

package coverage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// cacheVersion is the shape of the cache file; another version is discarded.
const cacheVersion = 1

// cachedPackage is one package's mapping and its test binary's build ID.
type cachedPackage struct {
	BuildID string             `json:"build_id"`
	Tests   map[string]Profile `json:"tests"`
}

// mapCache is the on-disk test map. A package's entry is keyed by its test
// binary's build ID, which covers its source and all its dependencies.
type mapCache struct {
	Version  int                      `json:"version"`
	Key      string                   `json:"key"`
	Packages map[string]cachedPackage `json:"packages"`
}

// cacheKey covers what changes every entry at once: the mapped scope and the
// build tags.
func cacheKey(scope []string, buildTags string) string {
	sum := sha256.Sum256([]byte(strings.Join(scope, " ") + "\x00" + buildTags))

	return hex.EncodeToString(sum[:])
}

// cachePath is the map's file under the cache directory, one per module checkout.
func (c *Coverage) cachePath() (string, error) {
	base := c.cacheDir
	if base == "" {
		var err error
		base, err = os.UserCacheDir()
		if err != nil {
			return "", err
		}
	}
	modName, modRoot := c.mod.Name, c.mod.Root
	root, err := filepath.Abs(modRoot)
	if err != nil {
		root = modRoot
	}
	sum := sha256.Sum256([]byte(modName + "\x00" + root))

	return filepath.Join(base, "gremlins", "testmap", hex.EncodeToString(sum[:])+".json"), nil
}

// loadCache reads the cache, or returns an empty one on any failure: a bad
// cache costs a rebuild, never the run.
func loadCache(path, key string) *mapCache {
	empty := &mapCache{Version: cacheVersion, Key: key, Packages: map[string]cachedPackage{}}

	data, err := os.ReadFile(path) //nolint:gosec // G304: the path is Gremlins' own cache directory
	if err != nil {
		return empty
	}
	var c mapCache
	if err := json.Unmarshal(data, &c); err != nil {
		return empty
	}
	if c.Version != cacheVersion || c.Key != key || c.Packages == nil {
		return empty
	}

	return &c
}

// save writes through a temporary file, so an interrupted run keeps the old cache.
func (c *mapCache) save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	// Marshalling strings, ints and maps of them cannot fail.
	data, _ := json.Marshal(c)
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}

	return os.Rename(tmp, path)
}

// buildID returns the build ID Go records in a compiled binary.
func (c *Coverage) buildID(binary string) (string, error) {
	out, err := c.cmdContext("go", "tool", "buildid", binary).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, out)
	}

	return strings.TrimSpace(string(out)), nil
}
