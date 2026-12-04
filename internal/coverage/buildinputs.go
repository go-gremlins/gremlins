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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// buildEnvVars are the settings that change a test binary without a change to
// any source file.
var buildEnvVars = []string{
	"GOOS", "GOARCH", "GOAMD64", "GOARM", "GOARM64", "GO386", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM",
	"CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS",
	"GOEXPERIMENT", "GOFIPS140", "GOFLAGS",
}

// buildInputsOf hashes what the test binary is built from besides the package's
// own files: build settings, go.mod, editable dependencies and embedded files.
func (c *Coverage) buildInputsOf(pkg *testPackage) (string, bool) {
	env, ok := c.goEnv()
	if !ok {
		return "", false
	}
	deps, ok := c.dependencies(pkg, env)
	if !ok {
		return "", false
	}

	parts := []string{env.settings}
	for _, name := range []string{"go.mod", "go.sum", "go.work", "go.work.sum"} {
		parts = append(parts, name+"\x00"+hashFileOrAbsent(filepath.Join(c.mod.Root, name)))
	}
	own := filepath.Clean(pkg.dir)
	for _, dir := range sortedKeys(deps) {
		// Named from the package, so the hash does not depend on the checkout. Rel
		// fails only across volumes, where the content still tells dirs apart.
		name, _ := filepath.Rel(own, dir)
		name = filepath.ToSlash(name)
		if dir != own {
			sum, ok := hashDirectory(dir)
			if !ok {
				return "", false
			}
			parts = append(parts, name+"\x00"+sum)
		}
		for _, file := range deps[dir] {
			parts = append(parts, name+"\x00"+file+"\x00"+hashFileOrAbsent(filepath.Join(dir, filepath.FromSlash(file))))
		}
	}

	return hashOf([]byte(strings.Join(parts, "\x00"))), true
}

// depsFormat prints a package's directory and the files it embeds.
const depsFormat = `{{.Dir}}{{range .EmbedFiles}}{{"\t"}}{{.}}{{end}}` +
	`{{range .TestEmbedFiles}}{{"\t"}}{{.}}{{end}}{{range .XTestEmbedFiles}}{{"\t"}}{{.}}{{end}}`

// dependencies maps every directory the test binary links a package from,
// besides GOROOT's and the module cache's, to the files embedded from it.
func (c *Coverage) dependencies(pkg *testPackage, env goEnvironment) (map[string][]string, bool) {
	args := []string{"list", "-deps", "-test"}
	if c.buildTags != "" {
		args = append(args, "-tags", c.buildTags)
	}
	args = append(args, "-f", depsFormat, pkg.importPath)
	out, err := c.cmdContext("go", args...).Output()
	if err != nil {
		return nil, false
	}

	deps := map[string][]string{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		dir := fields[0]
		// A synthesised package has no directory.
		if !filepath.IsAbs(dir) || under(dir, env.Root) || under(dir, env.ModCache) {
			continue
		}
		dir = filepath.Clean(dir)
		deps[dir] = append(deps[dir], fields[1:]...)
	}
	for dir, files := range deps {
		sort.Strings(files)
		deps[dir] = compact(files)
	}

	return deps, true
}

func compact(sorted []string) []string {
	out := sorted[:0]
	for i, s := range sorted {
		if i == 0 || s != sorted[i-1] {
			out = append(out, s)
		}
	}

	return out
}

func sortedKeys(m map[string][]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	return keys
}

// hashDirectory hashes every regular file at the top of dir by name and content.
func hashDirectory(dir string) (string, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.Type().IsRegular() {
			parts = append(parts, e.Name()+"\x00"+hashFileOrAbsent(filepath.Join(dir, e.Name())))
		}
	}

	return hashOf([]byte(strings.Join(parts, "\x00"))), true
}

// hashFileOrAbsent hashes a file, or says it is not there or not readable.
func hashFileOrAbsent(path string) string {
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file of the module or one it embeds
	if err != nil {
		return "absent"
	}

	return hashOf(data)
}

// goEnvironment is where the toolchain and module cache live, and a hash of
// the settings that shape a build.
type goEnvironment struct {
	Root     string
	ModCache string
	settings string
}

// goEnv asks the toolchain once per run.
func (c *Coverage) goEnv() (goEnvironment, bool) {
	c.envOnce.Do(func() {
		args := append([]string{"env", "-json", "GOROOT", "GOMODCACHE", "GOVERSION"}, buildEnvVars...)
		out, err := c.cmdContext("go", args...).Output()
		vars := map[string]string{}
		if err != nil || json.Unmarshal(out, &vars) != nil {
			return
		}
		settings := make([]string, 0, len(vars))
		for _, k := range append([]string{"GOVERSION"}, buildEnvVars...) {
			settings = append(settings, k+"="+vars[k])
		}
		c.env = &goEnvironment{Root: vars["GOROOT"], ModCache: vars["GOMODCACHE"], settings: strings.Join(settings, "\x00")}
	})
	if c.env == nil {
		return goEnvironment{}, false
	}

	return *c.env, true
}

// under reports whether path is dir or inside it.
func under(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}
