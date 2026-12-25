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
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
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

func Triple(n int) int { return n * 3 }
`)
	writeFile(t, filepath.Join(dir, "calc_test.go"), `package calc

import "testing"

func check(t *testing.T) {}

func TestDouble(t *testing.T) { check(t) }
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
	// What cannot be attributed hides nothing declared after it.
	for _, key := range []string{"calc/calc.go:Triple", "test:TestDouble"} {
		if _, ok := sp.Decls[key]; !ok {
			t.Errorf("want %s attributed, got %v", key, sp.Decls)
		}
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

// A kept function that moved down takes both ends of its blocks along.
func TestReusableMovesBlocksWithTheirFunction(t *testing.T) {
	was := sourcePrint{Shell: "s", Decls: map[string]declPrint{
		"a.go:F": {Hash: "1", File: "a.go", Start: 3, End: 5},
		"a.go:G": {Hash: "1", File: "a.go", Start: 7, End: 12},
	}}
	now := sourcePrint{Shell: "s", Decls: map[string]declPrint{
		"a.go:F": {Hash: "2", File: "a.go", Start: 3, End: 8},
		"a.go:G": {Hash: "1", File: "a.go", Start: 10, End: 15},
	}}
	cached := cachedPackage{Source: was, Tests: map[string]Profile{"TestG": {"a.go": {{StartLine: 8, EndLine: 11}}}}}

	kept, ok := reusable(cached, now)

	want := map[string]Profile{"TestG": {"a.go": {{StartLine: 11, EndLine: 14}}}}
	if !ok || !reflect.DeepEqual(kept, want) {
		t.Errorf("want %v kept, got %v %v", want, kept, ok)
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

// A saved profile is checked before Gremlins moves to the module root, whose
// go.mod can pick another toolchain.
func TestGoEnvReadsTheSettingsOfTheModule(t *testing.T) {
	root := t.TempDir()
	t.Chdir(t.TempDir())
	var cmd *exec.Cmd
	c := NewWithCmd(func(name string, args ...string) *exec.Cmd {
		cmd = fakeGo("{}", "", false)(name, args...)

		return cmd
	}, t.TempDir(), gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."})

	if _, ok := c.goEnv(); !ok || cmd.Dir != root {
		t.Errorf("want go env run in %s, got %q", root, cmd.Dir)
	}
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
	listing := func(depDir string, extra ...string) string {
		deps := append([]string{`"example.com/calc [example.com/calc.test]"`, `"example.com/dep"`, `"fmt"`, `"synth"`, `"rel"`}, extra...)

		return `{"ImportPath": "example.com/calc.test", "Deps": [` + strings.Join(deps, ", ") + `]}
{"ImportPath": "example.com/calc [example.com/calc.test]", "Dir": ` + quote(own) + `, "EmbedFiles": ["data/a.txt"]}
{"ImportPath": "example.com/dep", "Dir": ` + quote(depDir) + `}
{"ImportPath": "fmt", "Dir": ` + quote(filepath.Join(goroot, "src", "fmt")) + `}
{"ImportPath": "synth"}
{"ImportPath": "rel", "Dir": "relative"}
`
	}
	pkg := &testPackage{importPath: "example.com/calc", dir: own}
	coverageFor := func(list string, fails bool) *Coverage {
		return &Coverage{
			cmdContext: fakeGo(env, list, fails), buildTags: "integration",
			mod: gomodule.GoModule{Root: root}, mapTargets: []string{pkg.importPath},
		}
	}

	inputs := func(t *testing.T, list string) string {
		t.Helper()
		sum, ok := coverageFor(list, false).buildInputsOf(pkg)
		if !ok {
			t.Fatal("cannot hash the inputs")
		}

		return sum
	}
	before := inputs(t, listing(dep))
	broken := `{"ImportPath": "example.com/broken", "Error": {"Err": "syntax error"}}` + "\n"
	if inputs(t, listing(dep)+broken) != before {
		t.Error("want a package the test binary is not built from to leave the inputs alone, broken or not")
	}
	writeFile(t, filepath.Join(dep, "sub", "ignored.txt"), "changed\n")
	if inputs(t, listing(dep)) != before {
		t.Error("want a subdirectory of a dependency left out")
	}
	writeFile(t, filepath.Join(own, "data", "a.txt"), "2\n")
	if inputs(t, listing(dep)) == before {
		t.Error("want an embedded file in the inputs")
	}

	// A go.work above the module can pick another version of a fetched module.
	modCache := filepath.Join(root, "a-modcache") // sorts before calc
	fetched := func(version string) string {
		withCache := strings.Replace(env, `"GOMODCACHE": ""`, `"GOMODCACHE": `+quote(modCache), 1)
		c := &Coverage{
			cmdContext: fakeGo(withCache, listing(filepath.Join(modCache, "dep@"+version)), false),
			mod:        gomodule.GoModule{Root: root}, mapTargets: []string{pkg.importPath},
		}
		sum, ok := c.buildInputsOf(pkg)
		if !ok {
			t.Fatal("want a fetched dependency not read, only named")
		}

		return sum
	}
	if fetched("v1.0.0") == fetched("v1.1.0") {
		t.Error("want a fetched dependency's version in the inputs")
	}
	// It is no reason to leave out a dependency listed after it.
	was := fetched("v1.0.0")
	writeFile(t, filepath.Join(own, "data", "a.txt"), "3\n")
	if fetched("v1.0.0") == was {
		t.Error("want the inputs beside a fetched dependency hashed")
	}

	for name, c := range map[string]*Coverage{
		"a dependency cannot be read":        coverageFor(listing(filepath.Join(root, "missing")), false),
		"a dependency is not in the listing": coverageFor(listing(dep, `"example.com/unlisted"`), false),
		"the package has no test binary":     coverageFor(`{"ImportPath": "example.com/calc"}`, false),
		"go list prints something else":      coverageFor(listing(dep)+"{", false),
		"a dependency cannot be loaded": coverageFor(strings.Replace(listing(dep),
			`{"ImportPath": "example.com/dep",`, `{"ImportPath": "example.com/dep", "Error": {"Err": "no Go files"},`, 1), false),
		"the test binary cannot be loaded": coverageFor(strings.Replace(listing(dep),
			`{"ImportPath": "example.com/calc.test",`, `{"ImportPath": "example.com/calc.test", "Error": {"Err": "bad"},`, 1), false),
		"go fails": coverageFor(listing(dep), true),
	} {
		if _, ok := c.buildInputsOf(pkg); ok {
			t.Errorf("want no inputs when %s", name)
		}
	}
}

// The go command picks a dependency's version from files outside the module too:
// a sibling module of its workspace, or the file a -modfile in GOFLAGS names.
func TestBuildInputsHoldTheVersionsTheGoCommandPicks(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	const requires = "module example.com/%s\n\ngo 1.21\n\nrequire example.com/dep %s\n"
	for name, tc := range map[string]struct {
		goflags string
		module  string // the one the file is of
	}{
		"a workspace module's go.mod": {goflags: "-modcacherw", module: "b"},
		"a -modfile":                  {goflags: "-modcacherw -mod=mod -modfile=../b/go.mod", module: "a"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			proxy := filepath.Join(root, "proxy", "example.com", "dep", "@v")
			for _, version := range []string{"v1.0.0", "v1.1.0"} {
				writeFile(t, filepath.Join(proxy, version+".info"), `{"Version": "`+version+`"}`)
				writeFile(t, filepath.Join(proxy, version+".mod"), "module example.com/dep\n")
				writeModuleZip(t, filepath.Join(proxy, version+".zip"), "example.com/dep@"+version)
			}
			t.Setenv("GOPROXY", "file:///"+strings.TrimPrefix(filepath.ToSlash(filepath.Join(root, "proxy")), "/"))
			t.Setenv("GONOSUMDB", "example.com")
			t.Setenv("GOMODCACHE", filepath.Join(root, "modcache"))
			t.Setenv("GOFLAGS", tc.goflags)
			if strings.Contains(tc.goflags, "-modfile") {
				t.Setenv("GOWORK", "off")
			}
			dir := filepath.Join(root, "a")
			writeFile(t, filepath.Join(root, "go.work"), "go 1.21\n\nuse (\n\t./a\n\t./b\n)\n")
			writeFile(t, filepath.Join(dir, "go.mod"), fmt.Sprintf(requires, "a", "v1.0.0"))
			writeFile(t, filepath.Join(dir, "a.go"), "package a\n\nimport _ \"example.com/dep\"\n")
			writeFile(t, filepath.Join(dir, "a_test.go"), "package a\n")
			t.Chdir(dir)
			inputs := func(version string) string {
				writeFile(t, filepath.Join(root, "b", "go.mod"), fmt.Sprintf(requires, tc.module, version))
				c := &Coverage{cmdContext: exec.Command, mod: gomodule.GoModule{Root: dir}, mapTargets: []string{"example.com/a"}}
				sum, ok := c.buildInputsOf(&testPackage{importPath: "example.com/a", dir: dir})
				if !ok {
					out, _ := exec.Command("go", "list", "-deps", "-test", ".").CombinedOutput()
					t.Fatalf("cannot hash the inputs:\n%s", out)
				}

				return sum
			}

			before := inputs("v1.0.0")
			if inputs("v1.0.0") != before {
				t.Error("want the same inputs for the same versions")
			}
			if inputs("v1.1.0") == before {
				t.Error("want other inputs for another version")
			}
		})
	}
}

// writeModuleZip writes the zip a module proxy serves for a module with one file.
func writeModuleZip(t *testing.T, path, prefix string) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range map[string]string{"go.mod": "module example.com/dep\n", "dep.go": "package dep\n"} {
		f, err := w.Create(prefix + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, buf.String())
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
		{filepath.Dir(dir), dir, false},
		{filepath.Join(dir, "..", "rootless"), dir, false},
		{dir, "", false},
	}
	for _, tc := range testCases {
		if got := under(tc.path, tc.dir); got != tc.want {
			t.Errorf("under(%q, %q) = %v, want %v", tc.path, tc.dir, got, tc.want)
		}
	}
}

// reuseAfter prints dir, applies edit, prints it again, and reports whether a
// cached test that executed none of the package's lines would be kept.
func reuseAfter(t *testing.T, dir string, edit func()) bool {
	t.Helper()
	was := printOfDir(t, dir)
	edit()
	cached := cachedPackage{Source: was, Tests: map[string]Profile{"TestElsewhere": {}}}
	_, ok := reusable(cached, printOfDir(t, dir))

	return ok
}

// A method's receiver and signature decide which interfaces its type
// satisfies, so a test can start or stop reaching it with no edit of its own:
// fmt.Sprint(S{}) calls String only once S's value is a fmt.Stringer.
func TestAMethodWhoseReceiverOrSignatureChangesReMapsThePackage(t *testing.T) {
	const before = "package calc\n\ntype S struct{}\n\nfunc (s *S) String() string { return \"s\" }\n"
	for name, tc := range map[string]struct {
		after string
		kept  bool
	}{
		"a pointer receiver becomes a value": {after: "package calc\n\ntype S struct{}\n\nfunc (s S) String() string { return \"s\" }\n"},
		"the signature changes":              {after: "package calc\n\ntype S struct{}\n\nfunc (s *S) String(n int) string { return \"s\" }\n"},
		"only the body changes":              {after: "package calc\n\ntype S struct{}\n\nfunc (s *S) String() string { return \"t\" }\n", kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "calc.go"), before)
			if kept := reuseAfter(t, dir, func() { writeFile(t, filepath.Join(dir, "calc.go"), tc.after) }); kept != tc.kept {
				t.Errorf("kept = %v, want %v", kept, tc.kept)
			}
		})
	}
}

// A new package-level function named like a builtin takes over every call to
// that builtin in the package, though none of those callers changed.
func TestANewFunctionNamedLikeABuiltinReMapsThePackage(t *testing.T) {
	const before = "package calc\n\nfunc Smaller(a, b int) int { return min(a, b) }\n"
	for name, tc := range map[string]struct {
		added string
		kept  bool
	}{
		"min":               {added: "func min(a, b int) int { return b }\n"},
		"a name of its own": {added: "func smallest(a, b int) int { return b }\n", kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "calc.go"), before)
			if kept := reuseAfter(t, dir, func() { writeFile(t, filepath.Join(dir, "calc.go"), before+"\n"+tc.added) }); kept != tc.kept {
				t.Errorf("kept = %v, want %v", kept, tc.kept)
			}
		})
	}
}

// A source file that is a symbolic link is hashed through it, so a change to
// it that comes with an edit elsewhere is still seen.
func TestASymlinkedFileIsHashedThroughTheLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir, shared := t.TempDir(), t.TempDir()
	target := filepath.Join(shared, "shared.go")
	writeFile(t, target, "package calc\n\nvar Rate = 1\n")
	writeFile(t, filepath.Join(dir, "calc.go"), "package calc\n\nfunc Double(n int) int { return n * 2 }\n")
	if err := os.Symlink(target, filepath.Join(dir, "shared.go")); err != nil {
		t.Fatal(err)
	}
	if reuseAfter(t, dir, func() {
		writeFile(t, target, "package calc\n\nvar Rate = 2\n")
		writeFile(t, filepath.Join(dir, "calc.go"), "package calc\n\nfunc Double(n int) int { return n * 3 }\n")
	}) {
		t.Error("want the package re-mapped when a linked file changes beside an edit")
	}

	before, ok := hashDirectory(dir)
	writeFile(t, target, "package calc\n\nvar Rate = 3\n")
	if after, _ := hashDirectory(dir); !ok || after == before {
		t.Error("want a dependency's linked file in its directory's hash")
	}
}

// A link to nothing, such as an editor's lock file, is no file to hash.
func TestADanglingLinkIsLeftOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "calc.go"), "package calc\n")
	before, _ := hashDirectory(dir)
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, ".#calc.go")); err != nil {
		t.Fatal(err)
	}

	if after, ok := hashDirectory(dir); !ok || after != before {
		t.Errorf("want the dangling link left out of the directory's hash, got ok %v", ok)
	}
}

// The one go list asks for the run's build tags, and only when there are some.
func TestListDependenciesPassesTheBuildTags(t *testing.T) {
	for tags, want := range map[string]string{"integration": "-tags integration", "": ""} {
		var got []string
		c := &Coverage{buildTags: tags, mapTargets: []string{"example.com/calc"}, cmdContext: func(_ string, args ...string) *exec.Cmd {
			got = args

			return exec.Command(os.Args[0], "-test.run=^$") // #nosec G204 G702 - this test binary, which prints nothing
		}}
		c.listDependencies()
		joined := strings.Join(got, " ")
		if !strings.Contains(joined, "list -e ") {
			t.Errorf("want go list -e, so one broken package does not fail the listing, got go %s", joined)
		}
		if strings.Contains(joined, "-tags") != (want != "") || !strings.Contains(joined, want) {
			t.Errorf("tags %q: got go %s", tags, joined)
		}
	}
}

// A block touches a changed declaration when they share a line, the first or
// the last included.
func TestTouchesSharesALine(t *testing.T) {
	dirty := map[string][]span{"a.go": {{start: 5, end: 9}}}
	for name, tc := range map[string]struct {
		block Block
		want  bool
	}{
		"ending on its first line":  {block: Block{StartLine: 2, EndLine: 5}, want: true},
		"starting on its last line": {block: Block{StartLine: 9, EndLine: 12}, want: true},
		"ending just before it":     {block: Block{StartLine: 2, EndLine: 4}},
		"starting just after it":    {block: Block{StartLine: 10, EndLine: 12}},
	} {
		if got := touches(Profile{"a.go": {tc.block}}, dirty); got != tc.want {
			t.Errorf("%s: touches = %v, want %v", name, got, tc.want)
		}
	}
}

// What follows the last attributed function is in the shell: a change to it
// can reach any test.
func TestTheShellKeepsWhatFollowsTheLastFunction(t *testing.T) {
	dir := t.TempDir()
	const funcs = "package calc\n\nfunc Double(n int) int { return n * 2 }\n"
	writeFile(t, filepath.Join(dir, "calc.go"), funcs+"\nvar Rate = 1\n")
	before := printOfDir(t, dir).Shell
	writeFile(t, filepath.Join(dir, "calc.go"), funcs+"\nvar Rate = 2\n")
	if printOfDir(t, dir).Shell == before {
		t.Error("want a change after the last function in the shell")
	}
}

// The testdata hash follows every file below testdata by path and content,
// through symbolic links, and is empty when there is none.
func TestTestDataOf(t *testing.T) {
	dir := t.TempDir()
	if sum, ok := testDataOf(dir); !ok || sum != "" {
		t.Fatalf("want an empty hash without testdata, got %q, %v", sum, ok)
	}
	writeFile(t, filepath.Join(dir, "testdata", "a.txt"), "1\n")
	writeFile(t, filepath.Join(dir, "testdata", "fuzz", "FuzzX", "seed"), "go test fuzz v1\n")
	hash := func() string {
		t.Helper()
		sum, ok := testDataOf(dir)
		if !ok || sum == "" {
			t.Fatalf("cannot hash the testdata: %q, %v", sum, ok)
		}

		return sum
	}
	changes := []struct {
		name string
		do   func()
	}{
		{"a file's content", func() { writeFile(t, filepath.Join(dir, "testdata", "a.txt"), "2\n") }},
		{"a nested file", func() { writeFile(t, filepath.Join(dir, "testdata", "fuzz", "FuzzX", "seed"), "changed\n") }},
		{"an added file", func() { writeFile(t, filepath.Join(dir, "testdata", "b.txt"), "") }},
		{"a renamed file", func() {
			if err := os.Rename(filepath.Join(dir, "testdata", "b.txt"), filepath.Join(dir, "testdata", "c.txt")); err != nil {
				t.Fatal(err)
			}
		}},
		{"an added directory", func() {
			if err := os.Mkdir(filepath.Join(dir, "testdata", "empty"), 0o750); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range changes {
		before := hash()
		c.do()
		if hash() == before {
			t.Errorf("want %s to change the hash", c.name)
		}
	}
	before := hash()
	writeFile(t, filepath.Join(dir, "other.txt"), "outside testdata\n")
	if hash() != before {
		t.Error("want a file outside testdata left out")
	}
}

func TestTestDataOfFollowsSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir, shared := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(shared, "golden", "out.txt"), "1\n")
	writeFile(t, filepath.Join(dir, "testdata", "a.txt"), "1\n")
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, filepath.Join(dir, "testdata", name)); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(shared, "golden"), "golden")
	link(filepath.Join(dir, "testdata"), "loop")
	link(filepath.Join(shared, "missing"), "dangling")

	before, ok := testDataOf(dir)
	if !ok {
		t.Fatal("want a link back up the tree and a dangling link to hash")
	}
	writeFile(t, filepath.Join(shared, "golden", "out.txt"), "2\n")
	if after, _ := testDataOf(dir); after == before {
		t.Error("want a file behind a linked directory in the hash")
	}
	before, _ = testDataOf(dir)
	writeFile(t, filepath.Join(shared, "missing"), "now here\n")
	if after, _ := testDataOf(dir); after == before {
		t.Error("want a dangling link that comes to point at a file to change the hash")
	}
}

func TestTestDataOfThatCannotBeRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions, which root ignores")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "testdata", "locked")
	writeFile(t, filepath.Join(locked, "a.txt"), "1\n")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o750) }) //nolint:gosec // G302: restores a directory for cleanup
	if _, ok := testDataOf(dir); ok {
		t.Error("want an unreadable directory under testdata to fail the hash")
	}

	// A file the tests can't read either: its hash would not change when it
	// does, so the package is not cached.
	file := t.TempDir()
	unreadable := filepath.Join(file, "testdata", "secret.txt")
	writeFile(t, unreadable, "1\n")
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o600) })
	if _, ok := testDataOf(file); ok {
		t.Error("want an unreadable file under testdata to fail the hash")
	}
}

// Entries written before testdata was hashed read back as having none, the
// same as a package without testdata, so the version moved past them.
func TestCacheVersionCoversTheTestDataHash(t *testing.T) {
	if cacheVersion < 5 {
		t.Errorf("cacheVersion %d predates the testdata hash", cacheVersion)
	}
}

// A path that opens but cannot be read, such as a directory, hashes as absent.
func TestHashFileOrAbsentOfADirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a directory does not open as a file on Windows")
	}
	if got := hashFileOrAbsent(t.TempDir()); got != "absent" {
		t.Errorf("want a directory hashed as absent, got %q", got)
	}
}

// A testdata link that leads nowhere cannot be hashed, so the package is
// re-mapped rather than compared.
func TestTestDataOfADanglingLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "testdata")); err != nil {
		t.Fatal(err)
	}
	if _, ok := testDataOf(dir); ok {
		t.Error("want a dangling testdata link to fail the hash")
	}
}

// go mod download says nothing on its own, but GOFLAGS=-x would print its
// commands, and with --output - standard output carries the JSON report.
func TestDownloadModulesKeepsStandardOutputForTheReport(t *testing.T) {
	var cmd *exec.Cmd
	quiet := fakeGo("", "", false)
	c := &Coverage{cmdContext: func(name string, args ...string) *exec.Cmd {
		cmd = quiet(name, args...)

		return cmd
	}}
	if err := c.downloadModules(); err != nil {
		t.Fatal(err)
	}
	if cmd.Stdout != os.Stderr || cmd.Stderr != os.Stderr {
		t.Errorf("want go mod download's output on standard error, got stdout %v, stderr %v", cmd.Stdout, cmd.Stderr)
	}
}
