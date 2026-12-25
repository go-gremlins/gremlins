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
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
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
		// A fetched dependency is its version, which the go command can pick from a
		// file that isn't hashed here: a sibling's go.mod in a workspace, or a -modfile.
		if under(dir, env.ModCache) {
			version, _ := filepath.Rel(env.ModCache, dir)
			parts = append(parts, filepath.ToSlash(version))

			continue
		}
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

// listedDeps is the part of `go list -json` the dependency index reads.
type listedDeps struct {
	Error      *struct{ Err string }
	ImportPath string
	Dir        string
	EmbedFiles []string
	Deps       []string
}

// listDependencies asks go list once about every package the map runs the
// tests of, rather than once per package, which cost a process each. With -e a
// package that cannot be loaded is listed with its error rather than failing
// the listing, so only the packages built from it lose narrowing. An empty
// index makes every package's inputs unreadable, so each is re-mapped whole.
func (c *Coverage) listDependencies() map[string]listedDeps {
	args := []string{"list", "-e", "-deps", "-test", "-json=Error,ImportPath,Dir,EmbedFiles,Deps"}
	if c.buildTags != "" {
		args = append(args, "-tags", c.buildTags)
	}
	out, err := c.cmdContext("go", append(args, c.mapTargets...)...).Output()
	if err != nil {
		return nil
	}
	index := map[string]listedDeps{}
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p listedDeps
		if err := dec.Decode(&p); err != nil {
			if !errors.Is(err, io.EOF) {
				return nil
			}

			return index
		}
		index[p.ImportPath] = p
	}
}

// dependencies maps every directory the test binary links a package from,
// besides GOROOT's, to the files embedded from it. The test variants of the
// package list what its tests embed.
func (c *Coverage) dependencies(pkg *testPackage, env goEnvironment) (map[string][]string, bool) {
	c.depsOnce.Do(func() { c.depsIndex = c.listDependencies() })
	testMain, ok := c.depsIndex[pkg.importPath+".test"]
	if !ok || testMain.Error != nil {
		return nil, false
	}

	deps := map[string][]string{}
	for _, name := range testMain.Deps {
		p, ok := c.depsIndex[name]
		if !ok || p.Error != nil {
			return nil, false
		}
		// A synthesised package has no directory.
		if !filepath.IsAbs(p.Dir) || under(p.Dir, env.Root) {
			continue
		}
		dir := filepath.Clean(p.Dir)
		deps[dir] = append(deps[dir], p.EmbedFiles...)
	}
	for dir, files := range deps {
		sort.Strings(files)
		deps[dir] = slices.Compact(files)
	}

	return deps, true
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
		if isRegularFile(dir, e) {
			parts = append(parts, e.Name()+"\x00"+hashFileOrAbsent(filepath.Join(dir, e.Name())))
		}
	}

	return hashOf([]byte(strings.Join(parts, "\x00"))), true
}

// hashFileOrAbsent hashes a file, or says it is not there or not readable.
func hashFileOrAbsent(path string) string {
	sum, err := hashFile(path)
	if err != nil {
		return "absent"
	}

	return sum
}

// hashFile streams a file into its hash, since a testdata file can be large.
func hashFile(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a file of the module or one it embeds
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// testDataOf hashes the package's testdata directory by path and content. Tests
// read it as they run, fuzz corpora included, and no build sees it. A package
// without one hashes as empty.
func testDataOf(dir string) (string, bool) {
	root := filepath.Join(dir, "testdata")
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return "", true
	}
	var parts []string
	if !hashTree(root, "", map[string]bool{}, &parts) {
		return "", false
	}

	return hashOf([]byte(strings.Join(parts, "\x00"))), true
}

// hashTree adds every file under dir, named from the testdata root, following
// symbolic links; seen stops a link back up the tree.
func hashTree(dir, rel string, seen map[string]bool, parts *[]string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	if seen[resolved] {
		return true
	}
	seen[resolved] = true
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		name := path.Join(rel, e.Name())
		info, err := os.Stat(full)
		switch {
		case err != nil:
			// A dangling link: a test may still create or read it.
			*parts = append(*parts, name+"\x00absent")
		case info.IsDir():
			*parts = append(*parts, name+"/")
			if !hashTree(full, name, seen, parts) {
				return false
			}
		case info.Mode().IsRegular():
			// A file the tests can't read either would hash the same whatever
			// it held, so the package can't be cached.
			sum, err := hashFile(full)
			if err != nil {
				return false
			}
			*parts = append(*parts, name+"\x00"+sum)
		}
	}

	return true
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
		cmd := c.cmdContext("go", args...)
		// A saved profile is checked before the run moves to the module root,
		// whose go.mod can pick another toolchain.
		cmd.Dir = c.root
		out, err := cmd.Output()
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
