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
	"slices"
	"strings"
	"time"

	"github.com/go-gremlins/gremlins/internal/log"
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
	return c.testMapCoverPkg(perPackageScope)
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

// cacheDirPath is the directory of the map's files: one per module, cache key
// and checkout. Maps built with different -coverpkg values never meet, and the
// other checkouts' maps are the directories beside it.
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
	module, checkout := sha256.Sum256([]byte(modName)), sha256.Sum256([]byte(root))

	return filepath.Join(base, "gremlins", "testmap",
		hex.EncodeToString(module[:]), key, hex.EncodeToString(checkout[:])), nil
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

// cachedFor returns the package's mapping to start from: this checkout's own,
// unless it is missing or out of date and another checkout's is not. Neither
// the source print nor the build inputs names a path, so equal ones mean the
// same tests wherever they were mapped. A map taken from another checkout is
// saved as this one's, which that checkout may replace with other code's.
func cachedFor(dir, importPath string, source sourcePrint, testData string) (cachedPackage, bool) {
	own, hit := loadCachedPackage(dir, importPath)
	hit = hit && own.TestData == testData
	if hit && unchanged(own, source) {
		return own, true
	}
	from := latestOtherCheckout(dir, importPath)
	other, ok := loadCachedPackage(from, importPath)
	if !ok || other.TestData != testData || (hit && !unchanged(other, source)) {
		return own, hit
	}
	if err := other.adopt(from, dir); err != nil {
		log.Errorf("cannot write the test map cache for %s: %v\n", importPath, err)
	}

	return other, true
}

// latestOtherCheckout is the directory beside dir that mapped the package last,
// or "" when none did.
func latestOtherCheckout(dir, importPath string) string {
	others := otherCheckouts(dir, importPath)
	if len(others) == 0 {
		return ""
	}

	return others[0]
}

// otherCheckouts lists the directories beside dir that hold a mapping of the
// package, the latest first.
func otherCheckouts(dir, importPath string) []string {
	parent := filepath.Dir(dir)
	entries, _ := os.ReadDir(parent)
	var others []string
	mapped := map[string]time.Time{}
	for _, e := range entries {
		other := filepath.Join(parent, e.Name())
		if info, err := os.Stat(cacheFilePath(other, importPath)); err == nil && other != dir {
			others = append(others, other)
			mapped[other] = info.ModTime()
		}
	}
	slices.SortStableFunc(others, func(a, b string) int { return mapped[b].Compare(mapped[a]) })

	return others
}

// keptCheckouts is how many other checkouts' mappings of a package are kept.
// CI can check out into a new directory each time, and nothing says when one is
// gone for good.
const keptCheckouts = 10

// forgetOldCheckouts removes the package's mappings past the latest
// keptCheckouts, and the directories that leaves empty. A checkout still in use
// that loses one starts from the latest.
func forgetOldCheckouts(dir, importPath string) {
	others := otherCheckouts(dir, importPath)
	for _, old := range others[min(keptCheckouts, len(others)):] {
		_ = os.Remove(cacheFilePath(old, importPath))
		_ = os.Remove(old) // fails while it holds another package
	}
}

// adopt makes the mapping, read from another checkout's directory, dir's own
// too. The two share one file where they can: save replaces a file and never
// writes into it.
func (p cachedPackage) adopt(from, dir string) error {
	path := cacheFilePath(dir, p.ImportPath)
	_ = os.MkdirAll(dir, 0o750) // save reports what is wrong with it
	_ = os.Remove(path)
	if os.Link(cacheFilePath(from, p.ImportPath), path) != nil {
		return p.save(dir)
	}
	forgetOldCheckouts(dir, p.ImportPath)

	return nil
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

	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	forgetOldCheckouts(dir, p.ImportPath)

	return nil
}

// buildID returns the build ID Go records in a compiled binary.
func (c *Coverage) buildID(binary string) (string, error) {
	out, err := c.cmdContext("go", "tool", "buildid", binary).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, out)
	}

	return strings.TrimSpace(string(out)), nil
}
