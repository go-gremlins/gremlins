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

// Package gomodule detects and provides information about Go modules.
package gomodule

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
)

// GoModule represents the current execution context in Gremlins.
//
//	Name is the module name of the Go module being tested by Gremlins.
//	Root is the root folder of the Go module.
//	CallingDir is the folder in which Gremlins is running.
//	Targets are the directories under CallingDir the run covers; none means all of it.
type GoModule struct {
	Name       string
	Root       string
	CallingDir string
	Targets    []string
}

// PackageDir maps pkg, an import path of the module, to its directory under
// the module root: the module path is the root's own package, and every path
// below it a subdirectory. It reports false for an import path that is not
// the module's.
func (m GoModule) PackageDir(pkg string) (string, bool) {
	if pkg == m.Name {
		return m.Root, true
	}
	rel, ok := strings.CutPrefix(pkg, m.Name+"/")
	if !ok || rel == "" {
		return "", false
	}

	return filepath.Join(m.Root, filepath.FromSlash(rel)), true
}

// Init initializes the module the paths are in. With several paths, CallingDir
// is the deepest directory they share and Targets are the paths below it.
func Init(paths ...string) (GoModule, error) {
	var mod GoModule
	dirs := make([]string, 0, len(paths))
	for _, path := range paths {
		if path != "" {
			// The run later moves into the module root, so a relative root would
			// point elsewhere; several targets must also agree on one root.
			path, _ = filepath.Abs(path)
		}
		m, err := initOne(path)
		if err != nil {
			return GoModule{}, err
		}
		if mod.Root != "" && m.Root != mod.Root {
			return GoModule{}, fmt.Errorf("%s is not in module %s", path, mod.Name)
		}
		mod = m
		dirs = append(dirs, m.CallingDir)
	}
	if len(dirs) == 0 {
		return GoModule{}, fmt.Errorf("path is not set")
	}
	mod.CallingDir = commonDir(dirs)
	for _, d := range dirs {
		t, _ := filepath.Rel(mod.CallingDir, d)
		if t == "." {
			// One target is the whole shared directory.
			mod.Targets = nil

			break
		}
		if !slices.Contains(mod.Targets, t) {
			mod.Targets = append(mod.Targets, t)
		}
	}

	return mod, nil
}

func initOne(path string) (GoModule, error) {
	if path == "" {
		return GoModule{}, fmt.Errorf("path is not set")
	}
	mod, root, err := modPkg(path)
	if err != nil {
		return GoModule{}, err
	}
	path, _ = filepath.Rel(root, path)
	path = sanitizeCallingDir(path)

	return GoModule{
		Name:       mod,
		Root:       root,
		CallingDir: path,
	}, nil
}

// commonDir is the deepest directory that holds every dir.
func commonDir(dirs []string) string {
	common := strings.Split(dirs[0], string(filepath.Separator))
	for _, d := range dirs[1:] {
		parts := strings.Split(d, string(filepath.Separator))
		n := 0
		for n < len(common) && n < len(parts) && common[n] == parts[n] {
			n++
		}
		common = common[:n]
	}

	return filepath.Clean(filepath.Join(append([]string{"."}, common...)...))
}

// Patterns are the go package patterns, from the module root, of what the run covers.
func (m GoModule) Patterns() []string {
	if len(m.Targets) == 0 {
		return []string{pattern(m.CallingDir)}
	}
	patterns := make([]string, 0, len(m.Targets))
	for _, t := range m.Targets {
		patterns = append(patterns, pattern(filepath.Join(m.CallingDir, t)))
	}

	return patterns
}

func pattern(dir string) string {
	if dir == "." {
		return "./..."
	}

	// Go patterns are slash-separated on every platform.
	return fmt.Sprintf("./%s/...", filepath.ToSlash(dir))
}

// Covers reports whether path, slash-separated and relative to CallingDir, is in a target.
func (m GoModule) Covers(path string) bool {
	if len(m.Targets) == 0 {
		return true
	}
	for _, t := range m.Targets {
		t = filepath.ToSlash(t)
		if path == t || strings.HasPrefix(path, t+"/") {
			return true
		}
	}

	return false
}

// Reaches reports whether a walk from CallingDir must enter dir to find a target.
func (m GoModule) Reaches(dir string) bool {
	if dir == "." || m.Covers(dir) {
		return true
	}
	for _, t := range m.Targets {
		if strings.HasPrefix(filepath.ToSlash(t), dir+"/") {
			return true
		}
	}

	return false
}

// sanitizeCallingDir turns a target as a caller may type it into the real
// directory every consumer of CallingDir needs.
//
// `./...` and `./pkg/...` are Go package patterns, not directories, and the
// pattern used to be stored verbatim. Everything downstream then looked for a
// directory named "...": the fs.FS walk found no files, so no mutants were
// generated, so the run reported "No results to report." and exited 0. A gate
// that examines nothing and passes is the failure mode worth naming here —
// measured before this change, `gremlins unleash ./...` from a module root did
// exactly that, while `./pkg/...` became "./pkg/.../..." and at least failed
// loudly in the coverage gather.
func sanitizeCallingDir(dir string) string {
	dir = filepath.Clean(dir)
	dir = strings.TrimSuffix(dir, string(filepath.Separator)+"...")
	if dir == "..." {
		dir = "."
	}
	dir = filepath.Clean(dir)
	if dir == "" {
		return "."
	}

	return dir
}

func modPkg(path string) (string, string, error) {
	root := FindRoot(path)
	//nolint:gosec // root is internally determined, not user input
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", "", err
	}
	// go.mod may carry comments and blank lines above the module directive,
	// and the module path may be quoted, so parse it rather than reading
	// the first line.
	packageName := modfile.ModulePath(data)
	if packageName == "" {
		return "", "", fmt.Errorf("no module directive found in %s", filepath.Join(root, "go.mod"))
	}

	return packageName, root, nil
}

// FindRoot walks up from path and returns the first directory that
// holds a go.mod file, or "" when there is none.
func FindRoot(path string) string {
	// Inspired by how Go itself finds the module root.
	path = filepath.Clean(path)
	for {
		if fi, err := os.Stat(filepath.Join(path, "go.mod")); err == nil && !fi.IsDir() {
			return path
		}
		d := filepath.Dir(path)
		if d == path {
			return ""
		}
		path = d
	}
}
