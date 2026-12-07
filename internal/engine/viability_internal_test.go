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

package engine

import (
	"errors"
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

// writeModule writes files into a new module and returns its root.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files["go.mod"] = "module example.com/m\n\ngo 1.22\n"
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

// plusSource has its + at line 4, column 11.
const plusSource = "package a\n\nfunc F(x int) int {\n\treturn x + 1\n}\n"

// importingSource has its + at line 7, column 36, and builds only with the
// gremlins tag.
const importingSource = "//go:build gremlins\n\npackage a\n\nimport \"strings\"\n\nfunc F(x string) string { return x + strings.ToUpper(x) }\n"

func TestTypeViabilityJudgesTheMutatedPackage(t *testing.T) {
	t.Parallel()
	root := writeModule(t, map[string]string{"a/a.go": plusSource})
	v := NewTypeViability(root, "")
	plus := token.Position{Filename: filepath.Join(root, "a", "a.go"), Line: 4, Column: 11}

	if !v.Viable(plus, token.SUB) {
		t.Error("x - 1 judged not viable")
	}
	if v.Viable(plus, token.LAND) {
		t.Error("x && 1 judged viable")
	}
}

func TestTypeViabilityLoadsWithTagsAndImports(t *testing.T) {
	t.Parallel()
	root := writeModule(t, map[string]string{"a/a.go": importingSource})
	v := NewTypeViability(root, "gremlins")
	plus := token.Position{Filename: filepath.Join(root, "a", "a.go"), Line: 7, Column: 36}

	if v.Viable(plus, token.SUB) {
		t.Error("x - strings.ToUpper(x) judged viable")
	}
}

// Wherever the checker cannot tell, the compiler decides: it answers viable.
func TestTypeViabilityAnswersViableWhenItCannotTell(t *testing.T) {
	t.Parallel()
	root := writeModule(t, map[string]string{
		"a/a.go":      plusSource,
		"broken/b.go": "package broken\n\nfunc F(x int) int {\n\treturn x + undefined\n}\n",
		"tagged/t.go": "//go:build never\n\n" + plusSource,
		// Type-checks, but go list reports the missing embedded file.
		"embeds/e.go": "package embeds\n\nimport _ \"embed\"\n\nfunc F(x int) int {\n\treturn x + 1\n}\n\n//go:embed missing.txt\nvar s string\n",
	})
	v := NewTypeViability(root, "")

	for name, pos := range map[string]token.Position{
		"not on disk":                 {Filename: "missing/m.go", Line: 4, Column: 11},
		"no token there":              {Filename: "a/a.go", Line: 4, Column: 2},
		"no token there either":       {Filename: "a/a.go", Line: 4, Column: 3},
		"package does not type-check": {Filename: "broken/b.go", Line: 4, Column: 11},
		"package does not load clean": {Filename: "embeds/e.go", Line: 6, Column: 11},
		"file not in the build":       {Filename: "tagged/t.go", Line: 6, Column: 11},
	} {
		if !v.Viable(pos, token.LAND) {
			t.Errorf("%s: judged not viable", name)
		}
	}
}

func TestMapImporterFailsOnAMissingImport(t *testing.T) {
	t.Parallel()
	if _, err := (mapImporter{}).Import("example.com/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("want os.ErrNotExist, got %v", err)
	}
}

// A loaded package pins its dependencies' syntax and types, so only the one
// asked about last is kept; one asked about again is loaded again.
func TestTypeViabilityKeepsOnlyThePackageItIsChecking(t *testing.T) {
	t.Parallel()
	root := writeModule(t, map[string]string{"a/a.go": plusSource, "b/b.go": "package b" + plusSource[len("package a"):]})
	v := NewTypeViability(root, "")

	for _, pkg := range []string{"a", "b", "a"} {
		plus := token.Position{Filename: filepath.Join(root, pkg, pkg+".go"), Line: 4, Column: 11}
		if !v.Viable(plus, token.SUB) {
			t.Errorf("%s: x - 1 judged not viable", pkg)
		}
		if v.Viable(plus, token.LAND) {
			t.Errorf("%s: x && 1 judged viable", pkg)
		}
		if v.dir != filepath.Join(root, pkg) || v.pkg == nil || v.pkg.path != "example.com/m/"+pkg {
			t.Fatalf("after asking about %s, the checker holds %s (%v)", pkg, v.dir, v.pkg)
		}
	}
}
