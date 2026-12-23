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
	"path"
	"path/filepath"
	"strings"
	"time"
)

// cacheVersion is the shape of a cache file; another version is discarded.
// Version 1 named files from the calling directory. Version 2 was one file per
// module, which a scoped run rewrote without the packages it did not map.
// Version 3 had no source print. Version 4 had no testdata hash, which reads
// back the same as a package without testdata.
const cacheVersion = 5

// cachedPackage is one package's mapping and its test binary's build ID, which
// covers its source and all its dependencies. Source says what changed when the
// build ID moved. The import path is stored as well as hashed into the file
// name, so a file under the wrong name is a miss.
type cachedPackage struct {
	Version    int                `json:"version"`
	ImportPath string             `json:"import_path"`
	BuildID    string             `json:"build_id"`
	Source     sourcePrint        `json:"source"`
	Tests      map[string]Profile `json:"tests"`
	// TestData hashes the package's testdata, which the build ID does not cover.
	TestData string `json:"test_data,omitempty"`
	// Times is how long each test's mapping run took. An entry written before
	// it existed has none, and its tests' mutants keep their package's timeout.
	Times map[string]time.Duration `json:"times,omitempty"`
}

// groupedScope marks the mappings of --test-map-groups, which say less than a
// map of each test alone: a run without groups must not be served them.
const groupedScope = "\x00grouped"

// cacheKey covers what changes every entry at once: what the mappings were
// measured against and the build tags.
func cacheKey(scope, buildTags string) string {
	sum := sha256.Sum256([]byte(scope + "\x00" + buildTags))

	return hex.EncodeToString(sum[:])
}

// perPackageScope stands for each test binary instrumenting only its own
// package. The NUL keeps it from colliding with a --coverpkg value.
const perPackageScope = "\x00per-package"

// cacheScope is the -coverpkg the mappings were built with. The scanned path is
// left out: it decides which packages get mapped, not what a mapping says.
func (c *Coverage) cacheScope() string {
	scope := c.testMapCoverPkg(perPackageScope)
	if c.mapGroups > 0 {
		scope += groupedScope
	}

	return scope
}

// toCache renames a profile's files from the calling directory to the module
// root, so that runs pointed at different directories can share an entry.
func (c *Coverage) toCache(tests map[string]Profile) map[string]Profile {
	dir := filepath.ToSlash(c.mod.CallingDir)

	return renameFiles(tests, func(name string) string { return path.Join(dir, name) })
}

// fromCache renames a cached profile's files back to the calling directory, as
// removeModuleFromPath names them.
func (c *Coverage) fromCache(tests map[string]Profile) map[string]Profile {
	return renameFiles(tests, func(name string) string {
		rel, _ := filepath.Rel(c.mod.CallingDir, filepath.FromSlash(name))

		return filepath.ToSlash(rel)
	})
}

func renameFiles(tests map[string]Profile, rename func(string) string) map[string]Profile {
	out := make(map[string]Profile, len(tests))
	for test, profile := range tests {
		renamed := make(Profile, len(profile))
		for file, blocks := range profile {
			renamed[rename(file)] = blocks
		}
		out[test] = renamed
	}

	return out
}

// cacheDirPath is the directory of the map's files: one per module checkout and
// cache key, so maps built with different -coverpkg values never meet.
func (c *Coverage) cacheDirPath(key string) (string, error) {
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

	return filepath.Join(base, "gremlins", "testmap", hex.EncodeToString(sum[:]), key), nil
}

// cacheFilePath is one package's file. The import path is hashed, since it has
// separators and may differ only in case.
func cacheFilePath(dir, importPath string) string {
	sum := sha256.Sum256([]byte(importPath))

	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
}

// loadCachedPackage reads one package's mapping. Any failure is a miss: a bad
// file costs a re-map of that package, never the run.
func loadCachedPackage(dir, importPath string) (cachedPackage, bool) {
	data, err := os.ReadFile(cacheFilePath(dir, importPath))
	if err != nil {
		return cachedPackage{}, false
	}
	var p cachedPackage
	if err := json.Unmarshal(data, &p); err != nil {
		return cachedPackage{}, false
	}
	if p.Version != cacheVersion || p.ImportPath != importPath || p.Tests == nil {
		return cachedPackage{}, false
	}

	return p, true
}

// save writes through a temporary file, so an interrupted run keeps the old one.
// A run writes only the packages it mapped and leaves every other file alone.
func (p cachedPackage) save(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	// Marshalling strings, ints and maps of them cannot fail.
	data, _ := json.Marshal(p)
	path := cacheFilePath(dir, p.ImportPath)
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
