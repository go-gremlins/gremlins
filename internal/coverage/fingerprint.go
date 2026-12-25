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

package coverage

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/tools/cover"
)

// fingerprint ties a saved coverage profile to the tree and settings of the
// green coverage run that produced it.
type fingerprint struct {
	Tree     string `json:"tree"`
	Settings string `json:"settings"`
	Elapsed  string `json:"elapsed,omitempty"`
	// Packages is each tested package's own test run time.
	Packages map[string]string `json:"packages,omitempty"`
}

// packageElapsed reads back the package times saveProfile recorded.
func (fp fingerprint) packageElapsed() (map[string]time.Duration, error) {
	elapsed := make(map[string]time.Duration, len(fp.Packages))
	for pkg, s := range fp.Packages {
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("the test run time of %s: %w", pkg, err)
		}
		elapsed[pkg] = d
	}

	return elapsed, nil
}

func fingerprintPath(profile string) string {
	return profile + ".gremlins.json"
}

// currentFingerprint is the fingerprint a coverage run on this tree, with
// these settings, would record.
func (c *Coverage) currentFingerprint() (fingerprint, error) {
	tree, err := TreeHash(c.root)
	if err != nil {
		return fingerprint{}, fmt.Errorf("impossible to fingerprint the module: %w", err)
	}
	env, ok := c.goEnv()
	if !ok {
		return fingerprint{}, errors.New("cannot read the Go build settings")
	}
	// Hashed, because CGO_CFLAGS and the like can hold local paths, and a
	// profile can be shared.
	settings := fmt.Sprintf("tags=%s coverpkg=%s paths=%s build=%s",
		c.buildTags, c.coverPkg, strings.Join(c.scanPath(), ","), hashOf([]byte(env.settings)))

	return fingerprint{Tree: tree, Settings: settings}, nil
}

// TreeHash hashes what a test run's result depends on in the module: its Go
// files, go.mod, go.sum and testdata. Hidden directories are left out. A link
// to no file, such as a dangling one or one to a directory, counts as its target.
func TreeHash(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}

			return nil
		}
		if !hashed(rel) {
			return nil
		}
		if !isRegularFile(filepath.Dir(path), d) {
			target, err := os.Readlink(path)
			_, _ = fmt.Fprintf(h, "%s\x00-> %s\n", rel, filepath.ToSlash(target))

			return err
		}
		//nolint:gosec // G304: walking the module the user asked to test
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		_, _ = fmt.Fprintf(h, "%s\x00%x\n", rel, sum)

		return nil
	})
	if err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashed(rel string) bool {
	switch filepath.Base(rel) {
	case "go.mod", "go.sum":
		return true
	}

	return filepath.Ext(rel) == ".go" || strings.HasPrefix(rel, "testdata/") || strings.Contains(rel, "/testdata/")
}

// saveProfile keeps the profile of a green coverage run at c.profileOut, with
// the fingerprint that later runs check it against.
func (c *Coverage) saveProfile(elapsed time.Duration, pkgElapsed map[string]time.Duration) error {
	data, err := os.ReadFile(c.filePath())
	if err != nil {
		return err
	}
	fp, err := c.currentFingerprint()
	if err != nil {
		return err
	}
	fp.Elapsed = elapsed.String()
	fp.Packages = make(map[string]string, len(pkgElapsed))
	for pkg, d := range pkgElapsed {
		fp.Packages[pkg] = d.String()
	}
	meta, _ := json.Marshal(fp)
	//nolint:gosec // G703: the path the user named on --coverage-profile-out
	if err := os.WriteFile(c.profileOut, data, 0o600); err != nil {
		return err
	}

	return os.WriteFile(fingerprintPath(c.profileOut), meta, 0o600)
}

// readFingerprint returns the fingerprint saved next to profile, if any.
func readFingerprint(profile string) (fingerprint, bool, error) {
	data, err := os.ReadFile(fingerprintPath(profile))
	if errors.Is(err, fs.ErrNotExist) {
		return fingerprint{}, false, nil
	}
	if err != nil {
		return fingerprint{}, false, err
	}
	var fp fingerprint
	if err := json.Unmarshal(data, &fp); err != nil {
		return fingerprint{}, false, fmt.Errorf("%s: %w", fingerprintPath(profile), err)
	}

	return fp, true, nil
}

// checkAgainstTree requires every module file the profile names to exist and
// every block to end inside its file, which a profile from an older tree may not.
func (c *Coverage) checkAgainstTree(profile string) error {
	profiles, err := cover.ParseProfiles(profile)
	if err != nil {
		return err
	}
	for _, p := range profiles {
		rel, ok := strings.CutPrefix(p.FileName, c.mod.Name+"/")
		if !ok {
			continue // another module's file, which this tree does not hold
		}
		data, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("the profile names %s, which is not in the module: %w", rel, err)
		}
		lines := bytes.Count(data, []byte("\n"))
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++
		}
		for _, b := range p.Blocks {
			if b.EndLine > lines {
				return fmt.Errorf("the profile has a block at %s:%d, past the file's %d lines", rel, b.EndLine, lines)
			}
		}
	}

	return nil
}
