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

package cache

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// testPkg is the package of the module newSandbox writes.
const testPkg = "example.com/m/p"

// sandbox is a module, a directory outside it, and gremlins' scratch
// directory, each apart from the others.
type sandbox struct {
	mod, outside, scratch string
}

func newSandbox(t *testing.T) sandbox {
	t.Helper()
	base := t.TempDir()
	s := sandbox{
		mod:     filepath.Join(base, "mod"),
		outside: filepath.Join(base, "outside"),
		scratch: filepath.Join(base, "scratch"),
	}
	writeFile(t, s.mod, "go.mod", "module example.com/m\n\ngo 1.21\n")
	writeFile(t, s.mod, "p/p.go", "package p\n\nfunc F() int { return 1 }\n")
	writeFile(t, s.mod, "p/p_test.go", "package p\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {}\n")
	writeFile(t, s.scratch, "overlay/p.go", "package p\n\nfunc F() int { return 2 }\n")
	writeOverlay(t, s, filepath.Join(s.scratch, "overlay", "p.go"))
	if err := os.MkdirAll(s.outside, 0o750); err != nil {
		t.Fatal(err)
	}

	return s
}

func writeOverlay(t *testing.T, s sandbox, mutated string) {
	t.Helper()
	data, _ := json.Marshal(struct{ Replace map[string]string }{map[string]string{filepath.Join(s.mod, "p", "p.go"): mutated}})
	writeFile(t, s.scratch, "overlay/overlay.json", string(data))
}

func (s sandbox) overlay() string { return filepath.Join(s.scratch, "overlay", "overlay.json") }

func (s sandbox) cache(t *testing.T, o Options) *Cache {
	t.Helper()
	o.ModRoot, o.Scratch = s.mod, s.scratch
	if o.Dir == "" {
		o.Dir = filepath.Join(s.outside, "cache")
	}
	c, err := New(o)
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func writeFile(t *testing.T, dir, rel, content string) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	// gosec's G703 taint analysis flags this write on some runs and not others,
	// so nolintlint must not call the directive unused when it doesn't.
	//nolint:gosec,nolintlint // a file of the test's own sandbox
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return p
}

func key(t *testing.T, c *Cache, s sandbox) string {
	t.Helper()
	k, err := c.Key(testPkg, nil, s.overlay())
	if err != nil {
		t.Fatal(err)
	}

	return k
}

func mustDigest(t *testing.T, path string) string {
	t.Helper()
	d, err := fileDigest(path)
	if err != nil {
		t.Fatal(err)
	}

	return d
}

func skipAsRoot(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs file permissions that bind")
	}
}

// TestEveryKeyInputChangesTheKey derives keys through New and Key, so each
// input is shown both collected and encoded.
func TestEveryKeyInputChangesTheKey(t *testing.T) {
	s := newSandbox(t)
	c := s.cache(t, Options{})
	if exe, _ := os.Executable(); c.base.Gremlins != mustDigest(t, exe) {
		t.Error("the key does not hold the gremlins binary")
	}
	base := key(t, c, s)
	if again := key(t, s.cache(t, Options{}), s); again != base {
		t.Fatal("the same inputs give two keys")
	}
	changed := func(t *testing.T, what string, k string) {
		t.Helper()
		if k == base {
			t.Errorf("changing %s does not change the key", what)
		}
	}

	k, err := c.Key(testPkg, []string{"TestF"}, s.overlay())
	if err != nil {
		t.Fatal(err)
	}
	changed(t, "the selected tests", k)
	for name, o := range map[string]Options{
		"the salt": {Salt: "s"}, "the tags": {Tags: "integration"}, "-cpu": {TestCPU: 2},
		"a variable": {Env: []string{"INIT_MODE=strict"}},
	} {
		changed(t, name, key(t, s.cache(t, o), s))
	}
	t.Run("GOFLAGS", func(t *testing.T) {
		t.Setenv("GOFLAGS", "-mod=mod")
		changed(t, "GOFLAGS", key(t, s.cache(t, Options{}), s))
	})
	withEnv := key(t, s.cache(t, Options{Env: []string{"INIT_MODE=strict"}}), s)
	for name, o := range map[string]Options{
		"an ignored name":   {Env: []string{"INIT_MODE=strict", "RUN_ID=1"}, EnvIgnore: []string{"RUN_ID"}},
		"an ignored prefix": {Env: []string{"INIT_MODE=strict", "RUN_ID=1", "RUN_URL=u"}, EnvIgnore: []string{"RUN_*"}},
		"GOTMPDIR":          {Env: []string{"INIT_MODE=strict", "GOTMPDIR=/per/run"}},
	} {
		if key(t, s.cache(t, o), s) != withEnv {
			t.Errorf("%s changes the key", name)
		}
	}

	writeFile(t, s.scratch, "overlay/p.go", "package p\n\nfunc F() int { return 3 }\n")
	changed(t, "the mutated content", key(t, s.cache(t, Options{}), s))
	writeFile(t, s.scratch, "overlay/p.go", "package p\n\nfunc F() int { return 2 }\n")

	writeFile(t, s.mod, "p/nested/go.mod", "module example.com/nested\n")
	writeFile(t, s.mod, "p/.hidden/data.txt", "one")
	base = key(t, s.cache(t, Options{}), s)
	for name, rel := range map[string]string{
		"a nested module": "p/nested/data.txt", "a hidden directory": "p/.hidden/data.txt",
	} {
		writeFile(t, s.mod, rel, "two")
		if key(t, s.cache(t, Options{}), s) != base {
			t.Errorf("a file of %s changes the key", name)
		}
	}
	for name, rel := range map[string]string{
		"a source file": "p/p.go", "a test file": "p/p_test.go", "a data file": "p/testdata/deep/case.txt", "go.mod": "go.mod",
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(s.mod, filepath.FromSlash(rel))
			old, readErr := os.ReadFile(p) //nolint:gosec // a file of the test's own sandbox
			writeFile(t, s.mod, rel, string(old)+"\n// changed\n")
			defer func() {
				if readErr != nil {
					_ = os.Remove(p)
				} else {
					writeFile(t, s.mod, rel, string(old))
				}
			}()
			changed(t, rel, key(t, s.cache(t, Options{}), s))
		})
	}
	t.Run("a workspace", func(t *testing.T) {
		writeFile(t, s.mod, "go.work", "go 1.21\n\nuse .\n")
		defer func() { _ = os.Remove(filepath.Join(s.mod, "go.work")) }()
		inWorkspace := key(t, s.cache(t, Options{}), s)
		changed(t, "go.work", inWorkspace)
		writeFile(t, s.mod, "go.work", "go 1.21\n\nuse .\n\n// changed\n")
		if key(t, s.cache(t, Options{}), s) == inWorkspace {
			t.Error("editing go.work does not change the key")
		}
	})
}

// TestADependencysTestFilesStayOutOfTheKey edits what a dependency's tests
// are, which no test binary of the importer holds, a package nothing in the
// closure imports, and a package that is a dependency outside the module.
func TestADependencysTestFilesStayOutOfTheKey(t *testing.T) {
	s := newSandbox(t)
	lib := filepath.Join(s.outside, "lib")
	writeFile(t, lib, "go.mod", "module example.com/lib\n\ngo 1.21\n")
	writeFile(t, lib, "lib.go", "package lib\n\nfunc G() int { return 1 }\n")
	writeFile(t, s.mod, "go.mod", "module example.com/m\n\ngo 1.21\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => "+filepath.ToSlash(lib)+"\n")
	writeFile(t, s.mod, "dep/dep.go", "package dep\n\nimport \"example.com/lib\"\n\nfunc H() int { return lib.G() }\n")
	writeFile(t, s.mod, "dep/dep_test.go", "package dep\n")
	writeFile(t, s.mod, "p/p.go", "package p\n\nimport \"example.com/m/dep\"\n\nfunc F() int { return dep.H() }\n")
	writeFile(t, lib, "tagged.go", "//go:build integration\n\npackage lib\n")
	base := key(t, s.cache(t, Options{}), s)
	tagged := key(t, s.cache(t, Options{Tags: "integration"}), s)
	writeFile(t, lib, "tagged.go", "//go:build integration\n\npackage lib\n\n// changed\n")
	if key(t, s.cache(t, Options{Tags: "integration"}), s) == tagged {
		t.Error("a dependency's file built only with the tags does not change the key")
	}
	if key(t, s.cache(t, Options{}), s) != base {
		t.Error("a dependency's file the tags leave out changes the key")
	}

	writeFile(t, s.mod, "dep/dep_test.go", "package dep\n\n// changed\n")
	if key(t, s.cache(t, Options{}), s) != base {
		t.Error("a dependency's test file changes the key")
	}
	writeFile(t, s.mod, "other/other.go", "package other\n")
	if key(t, s.cache(t, Options{}), s) != base {
		t.Error("a package outside the closure changes the key")
	}
	writeFile(t, s.mod, "dep/dep.go", "package dep\n\nimport \"example.com/lib\"\n\nfunc H() int { return lib.G() + 1 }\n")
	if key(t, s.cache(t, Options{}), s) == base {
		t.Error("a dependency inside the module, listed after one outside it, does not change the key")
	}
	base = key(t, s.cache(t, Options{}), s)
	writeFile(t, lib, "lib.go", "package lib\n\nfunc G() int { return 2 }\n")
	if key(t, s.cache(t, Options{}), s) == base {
		t.Error("a dependency outside the module does not change the key")
	}
}

func TestKeyFails(t *testing.T) {
	s := newSandbox(t)
	c := s.cache(t, Options{})
	if _, err := c.Key("example.com/m/none", nil, s.overlay()); err == nil {
		t.Error("a package go list cannot find has a key")
	}
	// go list names ./p by its import path.
	if _, err := c.Key("./p", nil, s.overlay()); err == nil || !strings.Contains(err.Error(), "not listed") {
		t.Errorf("a package go list does not list has a key: %v", err)
	}
	if _, err := c.Key(testPkg, nil, filepath.Join(s.scratch, "missing.json")); err == nil {
		t.Error("a missing overlay has a key")
	}
	writeFile(t, s.scratch, "bad.json", "{")
	if _, err := c.Key(testPkg, nil, filepath.Join(s.scratch, "bad.json")); err == nil {
		t.Error("a malformed overlay has a key")
	}
	writeOverlay(t, s, filepath.Join(s.scratch, "gone.go"))
	if _, err := c.Key(testPkg, nil, s.overlay()); err == nil {
		t.Error("an overlay whose file is missing has a key")
	}
	writeOverlay(t, s, s.outside)
	if _, err := c.Key(testPkg, nil, s.overlay()); err == nil {
		t.Error("an overlay whose file is a directory has a key")
	}
}

func TestNewFails(t *testing.T) {
	s := newSandbox(t)
	if _, err := New(Options{Dir: filepath.Join(s.outside, "cache"), ModRoot: filepath.Join(s.outside, "none")}); err == nil {
		t.Error("a module root that does not exist opened a cache")
	}
	file := writeFile(t, s.outside, "file", "")
	if _, err := New(Options{Dir: filepath.Join(file, "cache"), ModRoot: s.mod}); err == nil {
		t.Error("a cache directory under a file opened a cache")
	}
}

func completeLog(t *testing.T, s sandbox, lines ...string) string {
	t.Helper()

	return writeFile(t, s.scratch, "log", strings.Join(append([]string{testlogHeader}, lines...), "\n")+"\n")
}

// TestStoreRules pins which verdicts may be stored.
func TestStoreRules(t *testing.T) {
	s := newSandbox(t)
	c := s.cache(t, Options{})
	killed := Evidence{Testlog: completeLog(t, s), LogComplete: true, Started: time.Now()}
	lived := killed
	lived.ExitedZero = true
	incomplete := killed
	incomplete.LogComplete = false
	malformed := killed
	malformed.Testlog = filepath.Join(s.scratch, "missing")
	confirmed := killed
	confirmed.Confirmed = true
	confirmed.KilledBy = []string{testPkg + ".TestF"}
	confirmedIncomplete := confirmed
	confirmedIncomplete.LogComplete = false
	confirmedZero := confirmed
	confirmedZero.ExitedZero = true

	testCases := []struct {
		name   string
		pkg    string
		status mutator.Status
		ev     Evidence
		stored bool
	}{
		{name: "KILLED, which one flaky failure could fake", status: mutator.Killed, ev: killed},
		{name: "KILLED that --confirm-kills confirmed", status: mutator.Killed, ev: confirmed, stored: true},
		{name: "a confirmed KILLED with an incomplete log", status: mutator.Killed, ev: confirmedIncomplete},
		{name: "a confirmed KILLED from a go test that exited 0", status: mutator.Killed, ev: confirmedZero},
		{name: "LIVED marked confirmed, which only a kill can be", status: mutator.Lived, ev: confirmed},
		{name: "KILLED with an incomplete log", status: mutator.Killed, ev: incomplete},
		{name: "KILLED without a test log", status: mutator.Killed, ev: malformed},
		{name: "KILLED from a go test that exited 0", status: mutator.Killed, ev: lived},
		{name: "LIVED with a complete log", status: mutator.Lived, ev: lived, stored: true},
		{name: "LIVED from a go test that did not exit 0", status: mutator.Lived, ev: killed},
		{name: "TIMED OUT", status: mutator.TimedOut, ev: killed},
		{name: "NOT VIABLE", status: mutator.NotViable, ev: killed},
		{name: "ERRORED", status: mutator.Errored, ev: killed},
		{name: "a package go list cannot find", pkg: "example.com/m/none", status: mutator.Killed, ev: killed},
	}
	for i, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			k := fmt.Sprintf("%064d", i)
			pkg := tc.pkg
			if pkg == "" {
				pkg = testPkg
			}
			stored, err := c.Store(k, pkg, tc.status, tc.ev)
			if err != nil || stored != tc.stored {
				t.Fatalf("stored = %v, %v; want %v", stored, err, tc.stored)
			}
			got, hit := c.Lookup(k, nil)
			if hit != tc.stored || (hit && got.Status != tc.status) {
				t.Fatalf("lookup = %v, %v; want %v, %v", got.Status, hit, tc.status, tc.stored)
			}
			if hit && !slices.Equal(got.KilledBy, tc.ev.KilledBy) {
				t.Errorf("lookup KilledBy = %v, want %v", got.KilledBy, tc.ev.KilledBy)
			}
		})
	}
	if c.Stores() != 2 || c.Hits() != 2 {
		t.Errorf("stores %d, hits %d; want 2 and 2", c.Stores(), c.Hits())
	}

	// A module edited after the key was taken must not have its new content
	// credited with the verdict.
	t.Run("a module that changed during the run", func(t *testing.T) {
		k := key(t, c, s)
		writeFile(t, s.mod, "p/p.go", "package p\n\nfunc F() int { return 5 }\n")
		if stored, err := c.Store(k, testPkg, mutator.Lived, lived); err != nil || stored {
			t.Fatalf("stored = %v, %v; want false", stored, err)
		}
	})
}

func TestStoreFailsToWrite(t *testing.T) {
	s := newSandbox(t)
	c := s.cache(t, Options{})
	ev := Evidence{Testlog: completeLog(t, s), LogComplete: true, ExitedZero: true, Started: time.Now()}
	k := key(t, c, s)
	// An entry's path taken by a directory cannot be renamed over.
	if err := os.MkdirAll(filepath.Join(c.path(k), "x"), 0o750); err != nil {
		t.Fatal(err)
	}
	if stored, err := c.Store(k, testPkg, mutator.Lived, ev); err == nil || stored {
		t.Errorf("stored = %v, %v; want an error", stored, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(c.path(k)))
	if len(entries) != 1 {
		t.Errorf("the temporary file was left behind: %v", entries)
	}
	// Its directory taken by a file cannot be made. The first key's own
	// directory, whose name comes from a hash, must not be the one taken.
	prefix := "ab"
	if strings.HasPrefix(k, prefix) {
		prefix = "cd"
	}
	k2 := strings.Repeat(prefix, 32)
	writeFile(t, c.dir, prefix, "")
	if _, err := c.Store(k2, testPkg, mutator.Lived, ev); err == nil {
		t.Error("stored under a file")
	}
}

func TestStoreFailsInAReadOnlyDirectory(t *testing.T) {
	skipAsRoot(t)
	s := newSandbox(t)
	c := s.cache(t, Options{})
	k := key(t, c, s)
	dir := filepath.Dir(c.path(k))
	if err := os.MkdirAll(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	ev := Evidence{Testlog: completeLog(t, s), LogComplete: true, ExitedZero: true, Started: time.Now()}
	if _, err := c.Store(k, testPkg, mutator.Lived, ev); err == nil {
		t.Error("stored in a read-only directory")
	}
}

// TestAnEntryIsBelievedOnlyWhenItValidates tampers with a stored entry, and
// with the inputs it recorded.
func TestAnEntryIsBelievedOnlyWhenItValidates(t *testing.T) {
	s := newSandbox(t)
	c := s.cache(t, Options{})
	writeFile(t, s.mod, "p/data/in.txt", "one")
	outside := writeFile(t, s.outside, "fixture.txt", "one")
	env := []string{"PROBE=a"}
	ev := Evidence{
		Testlog:     completeLog(t, s, "open data/in.txt", "getenv PROBE", "open "+outside, "open "+filepath.Join(s.scratch, "own"), "getenv AN_UNSET_ONE"),
		Env:         env,
		LogComplete: true,
		ExitedZero:  true,
		Started:     time.Now(),
	}
	k := key(t, c, s)
	if stored, err := c.Store(k, testPkg, mutator.Lived, ev); err != nil || !stored {
		t.Fatalf("store: %v %v", stored, err)
	}
	raw, err := os.ReadFile(c.path(k))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"a"`) {
		t.Fatalf("the entry carries the variable's value: %s", raw)
	}
	var e entry
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, in := range e.Inputs {
		paths = append(paths, in.Path)
	}
	forms := pathForms(outside)
	if want := []string{forms[len(forms)-1], "p/data/in.txt"}; !slices.Equal(paths, want) {
		t.Fatalf("inputs = %v, want %v", paths, want)
	}
	if _, hit := c.Lookup(k, env); !hit {
		t.Fatal("the untouched entry is a miss")
	}
	if _, hit := c.Lookup(k, append(env, "UNREAD=x")); !hit {
		t.Fatal("a variable the tests never read makes a miss")
	}

	encode := func(edit func(*entry)) []byte {
		x := e
		edit(&x)
		b, _ := json.Marshal(x)

		return b
	}
	misses := []struct {
		name string
		raw  []byte
		env  []string
	}{
		{name: "not JSON", raw: []byte("{"), env: env},
		{name: "another schema", raw: encode(func(x *entry) { x.Schema = "v0" }), env: env},
		{name: "another key", raw: encode(func(x *entry) { x.Key = "other" }), env: env},
		{name: "a status never stored", raw: encode(func(x *entry) { x.Status = mutator.TimedOut.String() }), env: env},
		{name: "ERRORED, never stored either", raw: encode(func(x *entry) { x.Status = mutator.Errored.String() }), env: env},
		{name: "a changed variable", raw: raw, env: []string{"PROBE=b"}},
		{name: "an unset variable", raw: raw},
	}
	for _, m := range misses {
		t.Run(m.name, func(t *testing.T) {
			if err := os.WriteFile(c.path(k), m.raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, hit := c.Lookup(k, m.env); hit {
				t.Fatal("expected a miss")
			}
		})
	}
	for name, file := range map[string]string{
		"a changed input inside the module":  filepath.Join(s.mod, "p", "data", "in.txt"),
		"a changed input outside the module": outside,
	} {
		t.Run(name, func(t *testing.T) {
			//nolint:gosec // the test's own cache directory
			if err := os.WriteFile(c.path(k), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Dir(file), filepath.Base(file), "two")
			defer writeFile(t, filepath.Dir(file), filepath.Base(file), "one")
			if _, hit := c.Lookup(k, env); hit {
				t.Fatal("expected a miss")
			}
		})
	}
}

// TestAReadOfAnIgnoredVariableIsNotCompared looks up a verdict whose tests read
// variables the key leaves out: GOTMPDIR, which t.TempDir reads and every run
// sets anew, and those --cache-env-ignore names. Any other read still counts,
// and so does an ignored one once a run no longer ignores it.
func TestAReadOfAnIgnoredVariableIsNotCompared(t *testing.T) {
	s := newSandbox(t)
	c := s.cache(t, Options{EnvIgnore: []string{"RUN_*"}})
	env := func(run, probe string) []string {
		return []string{"GOTMPDIR=/tmp/" + run, "RUN_ID=" + run, "PROBE=" + probe}
	}
	ev := Evidence{
		Testlog:     completeLog(t, s, "getenv GOTMPDIR", "getenv RUN_ID", "getenv PROBE"),
		Env:         env("1", "a"),
		LogComplete: true,
		ExitedZero:  true,
		Started:     time.Now(),
	}
	k := key(t, c, s)
	if stored, err := c.Store(k, testPkg, mutator.Lived, ev); err != nil || !stored {
		t.Fatalf("store: %v %v", stored, err)
	}
	if _, hit := c.Lookup(k, env("2", "a")); !hit {
		t.Error("another run's GOTMPDIR and RUN_ID make a miss")
	}
	if _, hit := c.Lookup(k, env("2", "b")); hit {
		t.Error("a changed PROBE is a hit")
	}
	strict := s.cache(t, Options{})
	if key(t, strict, s) != k {
		t.Fatal("the ignore list alone changes the key")
	}
	if _, hit := strict.Lookup(k, env("2", "a")); hit {
		t.Error("a changed RUN_ID is a hit for a run that does not ignore it")
	}
}

// TestTheTestLogIsReadRelativeToWhereTheTestRan pins the path arithmetic: a
// relative name is resolved against the package directory, a chdir moves
// that base and is itself an input, a path inside the module is named
// relative to it through any symbolic link, a path under gremlins' scratch
// directory or GOROOT is dropped, and any other path, missing or not, is kept.
func TestTheTestLogIsReadRelativeToWhereTheTestRan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	s := newSandbox(t)
	link := filepath.Join(s.outside, "mod-link")
	if err := os.Symlink(s.mod, link); err != nil {
		t.Fatal(err)
	}
	c := s.cache(t, Options{})
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(s.outside, "flag")
	kept := writeFile(t, s.outside, "fixture", "x")
	resolvedMod, err := filepath.EvalSymlinks(s.mod)
	if err != nil {
		t.Fatal(err)
	}
	ev := Evidence{Testlog: completeLog(t, s,
		"open data.txt",
		"chdir ../shared",
		"stat more.txt",
		"open "+filepath.Join(link, "abs.txt"),
		"open "+filepath.Join(resolvedMod, "go.mod"),
		"stat "+gone,
		"open "+kept,
		"open "+filepath.Join(s.scratch, "testlog-1"),
		"open "+filepath.Join(strings.TrimSpace(string(goroot)), "VERSION"),
	)}
	inputs, _, ok := c.runtimeInputs(ev, filepath.Join(link, "p"))
	if !ok {
		t.Fatal("the log was not read")
	}
	var got []string
	for _, in := range inputs {
		got = append(got, in.Op+" "+in.Path)
	}
	last := func(p string) string {
		f := pathForms(p)

		return f[len(f)-1]
	}
	want := []string{
		"stat shared", "stat shared/more.txt", "open p/data.txt", "open abs.txt", "open go.mod",
		"open " + last(kept), "stat " + last(gone),
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	for _, bad := range []string{
		"", "not a test log\nopen x\n", testlogHeader + "\nunknown-op x\n", testlogHeader + "\nnospace\n",
		testlogHeader + "\nopen " + strings.Repeat("x", 2<<20) + "\n",
	} {
		p := writeFile(t, s.scratch, "bad-log", bad)
		if _, _, ok := c.runtimeInputs(Evidence{Testlog: p}, s.mod); ok {
			t.Errorf("a malformed log was accepted: %.40q", bad)
		}
	}
}

// TestInputDigest pins what a test finds at a path, and that a device is
// described, never read: reading /dev/zero would never end.
func TestInputDigest(t *testing.T) {
	dir := t.TempDir()
	file := writeFile(t, dir, "f", "x")
	if inputDigest(opOpen, dir) == inputDigest(opStat, dir) {
		t.Error("a directory's listing is its mode")
	}
	listing := inputDigest(opOpen, dir)
	writeFile(t, dir, "g", "")
	if inputDigest(opOpen, dir) == listing {
		t.Error("a new entry leaves the listing alone")
	}
	if inputDigest(opOpen, file) == inputDigest(opStat, file) {
		t.Error("a file's content is its size")
	}
	if got := inputDigest(opOpen, filepath.Join(dir, "none")); got != "missing" {
		t.Errorf("a missing path is %q", got)
	}
	if runtime.GOOS != "windows" {
		if got := inputDigest(opOpen, "/dev/zero"); !strings.HasPrefix(got, "special ") {
			t.Errorf("/dev/zero is %q", got)
		}
	}
}

func TestUnreadableInputs(t *testing.T) {
	skipAsRoot(t)
	dir := t.TempDir()
	file := writeFile(t, dir, "sub/f", "x")
	if err := os.Chmod(file, 0o200); err != nil {
		t.Fatal(err)
	}
	if got := inputDigest(opOpen, file); got != "unreadable" {
		t.Errorf("an unreadable file is %q", got)
	}
	if _, err := closureDigest([]closureFile{{name: "f", path: file}}); err == nil {
		t.Error("an unreadable file of a closure has a digest")
	}
	sub := filepath.Dir(file)
	//nolint:gosec // a directory that cannot be listed
	if err := os.Chmod(sub, 0o300); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(sub, 0o750) }() //nolint:gosec // restored for the cleanup
	if got := inputDigest(opOpen, sub); got != "unreadable" {
		t.Errorf("an unreadable directory is %q", got)
	}
	if _, err := packageTree(dir, true); err == nil {
		t.Error("an unreadable package tree was listed")
	}
}

// TestAnUnreadableClosureHasNoKey covers the closure's own failures.
func TestAnUnreadableClosureHasNoKey(t *testing.T) {
	skipAsRoot(t)
	s := newSandbox(t)
	data := writeFile(t, s.mod, "p/data.txt", "")
	if err := os.Chmod(data, 0o200); err != nil {
		t.Fatal(err)
	}
	if _, err := s.cache(t, Options{}).Key(testPkg, nil, s.overlay()); err == nil {
		t.Error("a closure with an unreadable file has a key")
	}
	if err := os.Remove(data); err != nil {
		t.Fatal(err)
	}
	writeFile(t, s.mod, "p/data/x", "")
	//nolint:gosec // a directory that cannot be listed
	if err := os.Chmod(filepath.Join(s.mod, "p", "data"), 0o300); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(filepath.Join(s.mod, "p", "data"), 0o750) }() //nolint:gosec // restored for the cleanup
	if _, err := s.cache(t, Options{}).Key(testPkg, nil, s.overlay()); err == nil {
		t.Error("a closure with an unreadable directory has a key")
	}
}

// TestEmbeddedFilesAreInTheKey edits files the package and its tests embed
// where the package tree is not walked: a hidden directory, reached by name or
// through all:. An embedded file is never opened at run time, so no test log
// names it either.
func TestEmbeddedFilesAreInTheKey(t *testing.T) {
	s := newSandbox(t)
	writeFile(t, s.mod, "p/p.go", "package p\n\nimport \"embed\"\n\n//go:embed .hidden/b.txt\nvar b string\n\n"+
		"//go:embed all:assets\nvar assets embed.FS\n\nfunc F() int { return len(b) }\n")
	writeFile(t, s.mod, "p/p_test.go", "package p\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n"+
		"//go:embed .thidden/t.txt\nvar tt string\n\nfunc TestF(t *testing.T) {}\n")
	writeFile(t, s.mod, "p/x_test.go", "package p_test\n\nimport _ \"embed\"\n\n//go:embed .xhidden/x.txt\nvar xt string\n")
	files := []string{"p/.hidden/b.txt", "p/assets/.cfg/c.txt", "p/.thidden/t.txt", "p/.xhidden/x.txt"}
	for _, rel := range files {
		writeFile(t, s.mod, rel, "0")
	}
	base := key(t, s.cache(t, Options{}), s)
	for _, rel := range files {
		t.Run(rel, func(t *testing.T) {
			writeFile(t, s.mod, rel, "1")
			defer writeFile(t, s.mod, rel, "0")
			if key(t, s.cache(t, Options{}), s) == base {
				t.Errorf("editing the embedded %s does not change the key", rel)
			}
		})
	}
}

// TestADependencysModuleFilesAreInTheKey edits what a module outside the main
// one declares: its go line decides language semantics such as per-iteration
// loop variables. A vendored dependency's go line is in vendor/modules.txt.
func TestADependencysModuleFilesAreInTheKey(t *testing.T) {
	s := newSandbox(t)
	lib := filepath.Join(s.outside, "lib")
	writeFile(t, lib, "go.mod", "module example.com/lib\n\ngo 1.21\n")
	writeFile(t, lib, "lib.go", "package lib\n\nfunc G() int { return 1 }\n")
	writeFile(t, s.mod, "go.mod", "module example.com/m\n\ngo 1.22\n\nrequire example.com/lib v0.0.0\n\nreplace example.com/lib => "+filepath.ToSlash(lib)+"\n")
	writeFile(t, s.mod, "p/p.go", "package p\n\nimport \"example.com/lib\"\n\nfunc F() int { return lib.G() }\n")
	base := key(t, s.cache(t, Options{}), s)
	writeFile(t, lib, "go.mod", "module example.com/lib\n\ngo 1.22\n")
	if key(t, s.cache(t, Options{}), s) == base {
		t.Error("a dependency's go.mod does not change the key")
	}

	t.Run("vendor/modules.txt", func(t *testing.T) {
		vendor := exec.Command("go", "mod", "vendor")
		vendor.Dir = s.mod
		if out, err := vendor.CombinedOutput(); err != nil {
			t.Fatalf("go mod vendor: %v\n%s", err, out)
		}
		modules := filepath.Join(s.mod, "vendor", "modules.txt")
		raw, err := os.ReadFile(modules) //nolint:gosec // a file of the test's own sandbox
		if err != nil {
			t.Fatal(err)
		}
		vendored := key(t, s.cache(t, Options{}), s)
		writeFile(t, s.mod, "vendor/modules.txt", strings.Replace(string(raw), "go 1.22", "go 1.21", 1))
		if key(t, s.cache(t, Options{}), s) == vendored {
			t.Error("a vendored module's go line does not change the key")
		}
	})
}

// TestAnAbsoluteInputOutsideTheModuleTiesTheEntryToItsCheckout runs the
// same module from two checkouts that share a cache. A test that read a file
// outside the module by an absolute path read that checkout's file, so the
// other checkout must not reuse the verdict; one that read only files inside
// the module may.
func TestAnAbsoluteInputOutsideTheModuleTiesTheEntryToItsCheckout(t *testing.T) {
	s1, s2 := newSandbox(t), newSandbox(t)
	shared := filepath.Join(s1.outside, "cache")
	for _, rel := range []string{"mod/p/data.txt", "shared/b.txt"} {
		writeFile(t, filepath.Dir(s1.mod), rel, "0")
		writeFile(t, filepath.Dir(s2.mod), rel, "0")
	}
	c1, c2 := s1.cache(t, Options{Dir: shared}), s2.cache(t, Options{Dir: shared})
	k := key(t, c1, s1)
	if key(t, c2, s2) != k {
		t.Fatal("the two checkouts do not share a key")
	}
	for name, tc := range map[string]struct {
		line  string
		reuse bool
	}{
		"an input inside the module":           {line: "open data.txt", reuse: true},
		"an absolute input outside the module": {line: "open " + filepath.Join(filepath.Dir(s1.mod), "shared", "b.txt")},
	} {
		t.Run(name, func(t *testing.T) {
			ev := Evidence{Testlog: completeLog(t, s1, tc.line), LogComplete: true, ExitedZero: true, Started: time.Now()}
			if stored, err := c1.Store(k, testPkg, mutator.Lived, ev); err != nil || !stored {
				t.Fatalf("store: %v %v", stored, err)
			}
			if _, hit := c1.Lookup(k, nil); !hit {
				t.Fatal("the checkout that stored the entry misses it")
			}
			if _, hit := c2.Lookup(k, nil); hit != tc.reuse {
				t.Fatalf("the other checkout's lookup hit = %v, want %v", hit, tc.reuse)
			}
		})
	}
}

// TestAnInputEditedDuringTheRunIsNotStored: the test log is hashed when the
// verdict is stored, after the run, so a file edited since the run began
// would be recorded with content the tests never saw.
func TestAnInputEditedDuringTheRunIsNotStored(t *testing.T) {
	s := newSandbox(t)
	c := s.cache(t, Options{})
	writeFile(t, s.outside, "fixture.txt", "0")
	started := time.Now()
	log := completeLog(t, s, "open "+filepath.Join(s.outside, "fixture.txt"))
	ev := Evidence{Testlog: log, LogComplete: true, ExitedZero: true, Started: started}
	k := key(t, c, s)
	if stored, err := c.Store(k, testPkg, mutator.Lived, ev); err != nil || !stored {
		t.Fatalf("an input unchanged since the run began was not stored: %v %v", stored, err)
	}
	later := started.Add(time.Second)
	if err := os.Chtimes(filepath.Join(s.outside, "fixture.txt"), later, later); err != nil {
		t.Fatal(err)
	}
	if stored, err := c.Store(k, testPkg, mutator.Lived, ev); err != nil || stored {
		t.Fatalf("an input edited during the run was stored: %v %v", stored, err)
	}
}

func TestRelUnder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "mod")
	for p, want := range map[string]string{
		root:                                 ".",
		filepath.Join(root, "p", "x"):        filepath.Join("p", "x"),
		filepath.Join(root, "..data"):        "..data",
		filepath.Dir(root):                   "",
		filepath.Join(root, "..", "modules"): "",
	} {
		if got, ok := relUnder([]string{root}, p); got != want || ok != (want != "") {
			t.Errorf("relUnder(%s) = %q, %v, want %q", p, got, ok, want)
		}
	}
}

func TestPathFormsResolvesALinkOnTheWay(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real")
	if err := os.Mkdir(target, 0o750); err != nil {
		t.Fatal(err)
	}
	writeFile(t, target, "f.txt", "")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"f.txt", "missing.txt"} {
		got := pathForms(filepath.Join(link, name))
		want := []string{filepath.Join(link, name), filepath.Join(resolved, name)}
		if !slices.Equal(got, want) {
			t.Errorf("pathForms(link/%s) = %v, want %v", name, got, want)
		}
	}
	plain := filepath.Join(resolved, "f.txt")
	if got := pathForms(plain); !slices.Equal(got, []string{plain}) {
		t.Errorf("pathForms(%s) = %v, want the path alone", plain, got)
	}
}
