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
	"slices"
	"strconv"
	"testing"

	"github.com/go-gremlins/gremlins/internal/mutator"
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

// A loaded package pins its dependencies' syntax and types, so the checker
// keeps only the package it is checking and those of the directories above it:
// the engine walks a/x.go, then a/b, then a/z.go, and a is needed again. A
// package outside that line is let go, and loaded again if asked about.
func TestTypeViabilityKeepsTheCheckedPackageAndItsAncestors(t *testing.T) {
	t.Parallel()
	root := writeModule(t, map[string]string{
		"a/a.go":   plusSource,
		"a/b/b.go": "package b" + plusSource[len("package a"):],
		"c/c.go":   "package c" + plusSource[len("package a"):],
	})
	v := NewTypeViability(root, "")

	for _, step := range []struct {
		pkg  string
		kept []string
	}{
		{"a", []string{"a"}},
		{"a/b", []string{"a", "a/b"}},
		{"a", []string{"a", "a/b"}},
		{"c", []string{"c"}},
		{"a/b", []string{"a/b"}},
		{"a", []string{"a"}},
	} {
		base := filepath.Base(step.pkg)
		plus := token.Position{Filename: filepath.Join(root, step.pkg, base+".go"), Line: 4, Column: 11}
		if !v.Viable(plus, token.SUB) || v.Viable(plus, token.LAND) {
			t.Errorf("%s: judged the wrong way", step.pkg)
		}
		var kept []string
		for dir := range v.pkgs {
			rel, _ := filepath.Rel(root, dir)
			kept = append(kept, filepath.ToSlash(rel))
		}
		slices.Sort(kept)
		if !slices.Equal(kept, step.kept) {
			t.Errorf("after asking about %s, the checker holds %v, want %v", step.pkg, kept, step.kept)
		}
	}
}

// The checker sizes types for the target's GOARCH, not gremlins' own: a
// constant that fits a 64-bit int overflows a 32-bit one.
func TestTypeViabilitySizesTypesForTheTarget(t *testing.T) {
	// 1<<31/2 fits every int; with / swapped for *, 1<<32 overflows a 32-bit int.
	src := "package a\n\nvar X int = 1 << 31 / 2\n"
	root := writeModule(t, map[string]string{"a/a.go": src})
	div := token.Position{Filename: filepath.Join(root, "a", "a.go"), Line: 3, Column: 21}

	if strconv.IntSize == 64 && !NewTypeViability(root, "").Viable(div, token.MUL) {
		t.Fatal("1 << 31 * 2 judged not viable for a 64-bit target")
	}
	// linux/386 builds from any host; darwin/386, say, is no port at all.
	t.Setenv("GOOS", "linux")
	t.Setenv("GOARCH", "386")
	if NewTypeViability(root, "").Viable(div, token.MUL) {
		t.Error("1 << 31 * 2 judged viable for a 32-bit target")
	}
}

func TestOnlyAMutationThatCanFailIsChecked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mt   mutator.Type
		tok  token.Token
		want bool
	}{
		{mutator.ArithmeticBase, token.ADD, true},
		{mutator.InvertAssignments, token.ADD_ASSIGN, true},
		{mutator.InvertLoopControl, token.BREAK, true},
		{mutator.InvertBitwise, token.SHL, true},
		{mutator.InvertBitwise, token.SHR, true},
		{mutator.InvertBitwise, token.AND, false},
		{mutator.RemoveSelfAssignments, token.SHL_ASSIGN, true},
		{mutator.RemoveSelfAssignments, token.SHR_ASSIGN, true},
		{mutator.RemoveSelfAssignments, token.ADD_ASSIGN, false},
		{mutator.ConditionalsBoundary, token.LSS, false},
		{mutator.InvertNegatives, token.SUB, false},
	} {
		if got := mayNotCompile(tc.mt, tc.tok); got != tc.want {
			t.Errorf("%s on %s: got %v, want %v", tc.mt, tc.tok, got, tc.want)
		}
	}
}
