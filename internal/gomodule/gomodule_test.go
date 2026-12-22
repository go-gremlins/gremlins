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

package gomodule_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-gremlins/gremlins/internal/gomodule"
)

func TestDetectsModule(t *testing.T) {
	t.Run("does not return error if it can retrieve module", func(t *testing.T) {
		const modName = "example.com"
		rootDir := t.TempDir()
		pkgDir := "pkgDir"
		absPkgDir := filepath.Join(rootDir, pkgDir)
		_ = os.MkdirAll(absPkgDir, 0600)
		goMod := filepath.Join(rootDir, "go.mod")
		err := os.WriteFile(goMod, []byte("module "+modName), 0600)
		if err != nil {
			t.Fatal(err)
		}

		mod, err := gomodule.Init(absPkgDir)
		if err != nil {
			t.Fatal(err)
		}

		if mod.Name != modName {
			t.Errorf("expected Go module to be %q, got %q", modName, mod.Name)
		}
		if mod.Root != rootDir {
			t.Errorf("expected Go root to be %q, got %q", rootDir, mod.Root)
		}
		if mod.CallingDir != pkgDir {
			t.Errorf("expected Go package dir to be %q, got %q", pkgDir, mod.CallingDir)
		}
	})

	t.Run("finds the module path when go.mod does not start with it", func(t *testing.T) {
		const modName = "example.com/m"
		testCases := []struct {
			name  string
			goMod string
		}{
			{
				name:  "leading line comment",
				goMod: "// The module path is documented here.\nmodule example.com/m\n\ngo 1.25.0\n",
			},
			{
				name:  "leading blank lines",
				goMod: "\n\n\nmodule example.com/m\n\ngo 1.25.0\n",
			},
			{
				name:  "quoted module path",
				goMod: "module \"example.com/m\"\n\ngo 1.25.0\n",
			},
			{
				name:  "trailing comment on the module line",
				goMod: "module example.com/m // the module\n\ngo 1.25.0\n",
			},
			{
				name:  "CRLF line endings",
				goMod: "// comment\r\nmodule example.com/m\r\n\r\ngo 1.25.0\r\n",
			},
		}
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				rootDir := t.TempDir()
				err := os.WriteFile(filepath.Join(rootDir, "go.mod"), []byte(tc.goMod), 0600)
				if err != nil {
					t.Fatal(err)
				}

				mod, err := gomodule.Init(rootDir)
				if err != nil {
					t.Fatal(err)
				}

				if mod.Name != modName {
					t.Errorf("expected Go module to be %q, got %q", modName, mod.Name)
				}
			})
		}
	})

	t.Run("returns error if go.mod has no module directive", func(t *testing.T) {
		path := t.TempDir()
		err := os.WriteFile(filepath.Join(path, "go.mod"), []byte("// no module here\ngo 1.25.0\n"), 0600)
		if err != nil {
			t.Fatal(err)
		}

		_, err = gomodule.Init(path)
		if err == nil {
			t.Errorf("expected an error")
		}
	})

	t.Run("returns error if go.mod is invalid", func(t *testing.T) {
		path := t.TempDir()
		goMod := path + "/go.mod"
		err := os.WriteFile(goMod, []byte(""), 0600)
		if err != nil {
			t.Fatal(err)
		}

		_, err = gomodule.Init(path)
		if err == nil {
			t.Errorf("expected an error")
		}
	})

	t.Run("returns error if it cannot find module", func(t *testing.T) {
		_, err := gomodule.Init(t.TempDir())
		if err == nil {
			t.Errorf("expected an error")
		}
	})

	t.Run("returns error if path is empty", func(t *testing.T) {
		_, err := gomodule.Init("")
		if err == nil {
			t.Errorf("expected an error")
		}
	})
}

// TestPackagePatternsBecomeDirectories pins the reason sanitizeCallingDir
// exists: a `/...` suffix is a Go package pattern, and every consumer of
// CallingDir wants a directory. Stored verbatim, `./...` made the walk look for
// a directory named "...", find nothing, and report a passing run that examined
// no mutants at all.
func TestPackagePatternsBecomeDirectories(t *testing.T) {
	const modName = "example.com"

	rootDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootDir, "go.mod"), []byte("module "+modName), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rootDir, "pkgDir"), 0750); err != nil {
		t.Fatal(err)
	}

	testCases := map[string]struct {
		path string
		want string
	}{
		"a bare pattern at the module root is the root": {
			path: filepath.Join(rootDir, "..."),
			want: ".",
		},
		"a pattern under a package is that package": {
			path: filepath.Join(rootDir, "pkgDir", "..."),
			want: "pkgDir",
		},
		"a plain package directory is unchanged": {
			path: filepath.Join(rootDir, "pkgDir"),
			want: "pkgDir",
		},
		"the module root itself is unchanged": {
			path: rootDir,
			want: ".",
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			mod, err := gomodule.Init(tc.path)
			if err != nil {
				t.Fatalf("Init(%q): %v", tc.path, err)
			}
			if mod.CallingDir != tc.want {
				t.Errorf("Init(%q).CallingDir = %q, want %q", tc.path, mod.CallingDir, tc.want)
			}
		})
	}
}

// newModule writes a module with the given directories and returns its root.
func newModule(t *testing.T, dirs ...string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0750); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestInitWithSeveralTargets(t *testing.T) {
	root := newModule(t, "a/x", "a/y", "b")
	in := func(p ...string) string { return filepath.Join(append([]string{root}, p...)...) }

	testCases := map[string]struct {
		paths       []string
		wantCalling string
		wantTargets []string
	}{
		"one target has none": {
			paths:       []string{in("a")},
			wantCalling: "a",
		},
		"siblings share their parent": {
			paths:       []string{in("a", "x"), in("a", "y")},
			wantCalling: "a",
			wantTargets: []string{"x", "y"},
		},
		"targets in different trees share the root": {
			paths:       []string{in("a", "x"), in("b", "...")},
			wantCalling: ".",
			wantTargets: []string{filepath.Join("a", "x"), "b"},
		},
		"a target inside another is part of it": {
			paths:       []string{in("a", "..."), in("a", "x")},
			wantCalling: "a",
		},
		"a target that holds an earlier one is the calling dir": {
			paths:       []string{in("a", "x"), in("a")},
			wantCalling: "a",
		},
		"a repeated target counts once": {
			paths:       []string{in("b"), in("b")},
			wantCalling: "b",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			mod, err := gomodule.Init(tc.paths...)
			if err != nil {
				t.Fatal(err)
			}
			if mod.CallingDir != tc.wantCalling {
				t.Errorf("CallingDir = %q, want %q", mod.CallingDir, tc.wantCalling)
			}
			if !slices.Equal(mod.Targets, tc.wantTargets) {
				t.Errorf("Targets = %q, want %q", mod.Targets, tc.wantTargets)
			}
		})
	}
}

func TestInitRejectsTargetsInDifferentModules(t *testing.T) {
	one, other := newModule(t), newModule(t)

	if _, err := gomodule.Init(one, other); err == nil {
		t.Error("expected an error")
	}
	if _, err := gomodule.Init(one, t.TempDir()); err == nil {
		t.Error("expected an error for a target outside any module")
	}
	if _, err := gomodule.Init(); err == nil {
		t.Error("expected an error with no target")
	}
}

func TestPatterns(t *testing.T) {
	testCases := map[string]struct {
		mod  gomodule.GoModule
		want []string
	}{
		"the root":        {mod: gomodule.GoModule{CallingDir: "."}, want: []string{"./..."}},
		"one directory":   {mod: gomodule.GoModule{CallingDir: "a"}, want: []string{"./a/..."}},
		"targets":         {mod: gomodule.GoModule{CallingDir: "a", Targets: []string{"x", "y"}}, want: []string{"./a/x/...", "./a/y/..."}},
		"targets at root": {mod: gomodule.GoModule{CallingDir: ".", Targets: []string{"b"}}, want: []string{"./b/..."}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			if got := tc.mod.Patterns(); !slices.Equal(got, tc.want) {
				t.Errorf("Patterns() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCoversAndReaches(t *testing.T) {
	all := gomodule.GoModule{CallingDir: "."}
	some := gomodule.GoModule{CallingDir: ".", Targets: []string{filepath.Join("a", "x"), "b"}}

	testCases := []struct {
		path        string
		covers      bool
		reaches     bool
		description string
	}{
		{path: ".", covers: false, reaches: true, description: "the walk starts above the targets"},
		{path: "a", covers: false, reaches: true, description: "a parent of a target"},
		{path: "a/x", covers: true, reaches: true, description: "a target"},
		{path: "a/x/f.go", covers: true, reaches: true, description: "a file in a target"},
		{path: "a/x/sub/f.go", covers: true, reaches: true, description: "a file below a target"},
		{path: "a/xy/f.go", covers: false, reaches: false, description: "a sibling sharing a prefix"},
		{path: "a/y", covers: false, reaches: false, description: "a sibling of a target"},
		{path: "c.go", covers: false, reaches: false, description: "a file beside the targets"},
		{path: "b/f.go", covers: true, reaches: true, description: "a file in the other target"},
	}
	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			if got := some.Covers(tc.path); got != tc.covers {
				t.Errorf("Covers(%q) = %v, want %v", tc.path, got, tc.covers)
			}
			if got := some.Reaches(tc.path); got != tc.reaches {
				t.Errorf("Reaches(%q) = %v, want %v", tc.path, got, tc.reaches)
			}
			if !all.Covers(tc.path) || !all.Reaches(tc.path) {
				t.Errorf("a module without targets must cover %q", tc.path)
			}
		})
	}
}

func TestInitMixesRelativeAndAbsoluteTargets(t *testing.T) {
	root := newModule(t, "a", "b")
	t.Chdir(root)

	mod, err := gomodule.Init("./a", filepath.Join(root, "b"))
	if err != nil {
		t.Fatal(err)
	}
	if mod.CallingDir != "." || !slices.Equal(mod.Targets, []string{"a", "b"}) {
		t.Errorf("got CallingDir %q and Targets %q", mod.CallingDir, mod.Targets)
	}
}

func TestInitResolvesASingleRelativeTarget(t *testing.T) {
	root := newModule(t, "a", "b")
	t.Chdir(filepath.Join(root, "b"))

	mod, err := gomodule.Init("../a")
	if err != nil {
		t.Fatal(err)
	}
	// After the coverage step moves into Root, a relative root like ".." would
	// name the directory above the module.
	if !filepath.IsAbs(mod.Root) || mod.CallingDir != "a" {
		t.Errorf("got Root %q and CallingDir %q", mod.Root, mod.CallingDir)
	}
}

func TestPackageDir(t *testing.T) {
	t.Parallel()
	root := filepath.Join(string(filepath.Separator), "mod")
	mod := gomodule.GoModule{Name: "example.com/m", Root: root}
	testCases := map[string]struct {
		pkg  string
		want string
		ok   bool
	}{
		"module_root":    {pkg: "example.com/m", want: root, ok: true},
		"subpackage":     {pkg: "example.com/m/a", want: filepath.Join(root, "a"), ok: true},
		"nested":         {pkg: "example.com/m/a/b", want: filepath.Join(root, "a", "b"), ok: true},
		"other_module":   {pkg: "example.com/other"},
		"sibling_prefix": {pkg: "example.com/mx/a"},
		"trailing_slash": {pkg: "example.com/m/"},
		"empty":          {pkg: ""},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := mod.PackageDir(tc.pkg)
			if got != tc.want || ok != tc.ok {
				t.Errorf("PackageDir(%q) = %q, %v, want %q, %v", tc.pkg, got, ok, tc.want, tc.ok)
			}
		})
	}
}
