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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/gomodule"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func printOfDir(t *testing.T, dir string) sourcePrint {
	t.Helper()

	c := &Coverage{mod: gomodule.GoModule{Name: "example.com"}}
	sp, ok := c.sourcePrintOf(&testPackage{importPath: "example.com/calc", dir: dir})
	if !ok {
		t.Fatal("cannot print the package")
	}

	return sp
}

func TestSourcePrintOf(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "calc.go"), `package calc

// Double is a doc comment, which a directive could be in.
func Double(n int) int { return n * 2 }

func init() {}

func init() {}
`)
	writeFile(t, filepath.Join(dir, "sub", "x.txt"), "below the package\n")

	sp := printOfDir(t, dir)

	double, ok := sp.Decls["calc/calc.go:Double"]
	if !ok || double.Start != 3 || double.End != 4 {
		t.Errorf("want Double from its doc comment on line 3 to line 4, got %+v", double)
	}
	// Two inits in one file cannot be told apart, so neither is attributed.
	if _, ok := sp.Decls["calc/calc.go:init"]; ok {
		t.Error("want the two inits left in the shell")
	}
}

func TestSourcePrintOfAMissingDirectory(t *testing.T) {
	c := &Coverage{}
	if _, ok := c.sourcePrintOf(&testPackage{dir: filepath.Join(t.TempDir(), "missing")}); ok {
		t.Error("want no print of a directory that is not there")
	}
}

func TestReusableReMapsWhenAKeptBlockIsInNoDeclaration(t *testing.T) {
	was := sourcePrint{Shell: "s", Decls: map[string]declPrint{
		"a.go:F": {Hash: "1", File: "a.go", Start: 3, End: 5},
		"a.go:G": {Hash: "1", File: "a.go", Start: 7, End: 9},
	}}
	now := sourcePrint{Shell: "s", Decls: map[string]declPrint{
		"a.go:F": {Hash: "2", File: "a.go", Start: 3, End: 5},
		"a.go:G": {Hash: "1", File: "a.go", Start: 7, End: 9},
	}}
	cached := cachedPackage{Source: was, Tests: map[string]Profile{
		"TestG": {"a.go": {{StartLine: 8, EndLine: 8}}},
		// Line 20 is in no declaration the print knows.
		"TestOdd": {"a.go": {{StartLine: 20, EndLine: 20}}},
	}}
	if _, ok := reusable(cached, now); ok {
		t.Error("want the package re-mapped when a profile and the print disagree")
	}

	delete(cached.Tests, "TestOdd")
	kept, ok := reusable(cached, now)
	if !ok || len(kept) != 1 {
		t.Errorf("want TestG kept, got %v %v", kept, ok)
	}
}

func TestReusableNeedsAPrint(t *testing.T) {
	if _, ok := reusable(cachedPackage{}, sourcePrint{}); ok {
		t.Error("want an entry with no print re-mapped whole")
	}
}

// fakeGo answers go env and go list -deps as the toolchain would, or fails.
func fakeGo(env, deps string, fails bool) execContext {
	return func(_ string, args ...string) *exec.Cmd {
		out := deps
		if len(args) > 0 && args[0] == "env" {
			out = env
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestPrintHelper$") // #nosec G204 G702 - this test binary
		cmd.Env = append(os.Environ(), "GO_TEST_PROCESS=1", "GREMLINS_TEST_PRINT="+out)
		if fails {
			cmd.Env = append(cmd.Env, "GREMLINS_TEST_PRINT_FAIL=1")
		}

		return cmd
	}
}

// TestPrintHelper stands in for go, printing what fakeGo was given.
func TestPrintHelper(_ *testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	if os.Getenv("GREMLINS_TEST_PRINT_FAIL") != "" {
		os.Exit(1) // skipcq: RVV-A0003
	}
	fmt.Fprint(os.Stdout, os.Getenv("GREMLINS_TEST_PRINT"))
	os.Exit(0) // skipcq: RVV-A0003
}

func TestBuildInputsOf(t *testing.T) {
	root := t.TempDir()
	own := filepath.Join(root, "calc")
	dep := filepath.Join(root, "dep")
	writeFile(t, filepath.Join(own, "calc.go"), "package calc\n")
	writeFile(t, filepath.Join(own, "data", "a.txt"), "1\n")
	writeFile(t, filepath.Join(dep, "dep.go"), "package dep\n")
	writeFile(t, filepath.Join(dep, "sub", "ignored.txt"), "a subdirectory is another package's business\n")
	goroot := filepath.Join(root, "goroot")
	env := `{"GOROOT": ` + quote(goroot) + `, "GOMODCACHE": "", "GOVERSION": "go1"}`
	deps := strings.Join([]string{own + "\tdata/a.txt", dep, filepath.Join(goroot, "src", "fmt"), "", "relative"}, "\n")
	pkg := &testPackage{importPath: "example.com/calc", dir: own}

	inputs := func(t *testing.T, deps string) string {
		t.Helper()
		c := &Coverage{cmdContext: fakeGo(env, deps, false), buildTags: "integration", mod: gomodule.GoModule{Root: root}}
		sum, ok := c.buildInputsOf(pkg)
		if !ok {
			t.Fatal("cannot hash the inputs")
		}

		return sum
	}
	before := inputs(t, deps)
	writeFile(t, filepath.Join(dep, "sub", "ignored.txt"), "changed\n")
	if inputs(t, deps) != before {
		t.Error("want a subdirectory of a dependency left out")
	}
	writeFile(t, filepath.Join(own, "data", "a.txt"), "2\n")
	if inputs(t, deps) == before {
		t.Error("want an embedded file in the inputs")
	}

	c := &Coverage{cmdContext: fakeGo(env, filepath.Join(root, "missing"), false), mod: gomodule.GoModule{Root: root}}
	if _, ok := c.buildInputsOf(pkg); ok {
		t.Error("want no inputs when a dependency cannot be read")
	}
	c = &Coverage{cmdContext: fakeGo(env, deps, true)}
	if _, ok := c.buildInputsOf(pkg); ok {
		t.Error("want no inputs when go fails")
	}
}

func quote(s string) string {
	return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"`
}

func TestUnder(t *testing.T) {
	dir := filepath.Join(string(filepath.Separator)+"go", "root")
	testCases := []struct {
		path, dir string
		want      bool
	}{
		{filepath.Join(dir, "src"), dir, true},
		{dir, dir, true},
		{filepath.Join(dir, "..", "rootless"), dir, false},
		{dir, "", false},
	}
	for _, tc := range testCases {
		if got := under(tc.path, tc.dir); got != tc.want {
			t.Errorf("under(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.want)
		}
	}
}
