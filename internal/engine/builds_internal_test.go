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

package engine

import (
	"bytes"
	"errors"
	"go/build"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

type failingOpenFS struct{ fstest.MapFS }

func (failingOpenFS) Open(string) (fs.File, error) { return nil, errors.New("unreadable") }

func TestBuildsKeepsAFileWhoseHeaderCannotBeRead(t *testing.T) {
	mu := &Engine{fs: failingOpenFS{}, build: defaultBuild}
	if !mu.builds("a/unreadable.go") {
		t.Error("a file whose header cannot be read was left out; want it kept")
	}
}

func TestBuildContextFollowsTheGoCommand(t *testing.T) {
	testCases := map[string]struct {
		goflags string
		tags    string
		want    []string
	}{
		"GOFLAGS":            {goflags: "-tags=foo", want: []string{"foo"}},
		"--tags wins":        {goflags: "-tags=foo", tags: "bar", want: []string{"bar"}},
		"--tags with spaces": {tags: "one two", want: []string{"one", "two"}},
		"quoted":             {goflags: "'-tags=foo bar'", want: []string{"foo", "bar"}},
		"the last one":       {goflags: "-tags=foo -tags=bar", want: []string{"bar"}},
		"beside -json":       {goflags: "-json -tags=foo", want: []string{"foo"}},
		"none":               {},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOFLAGS", tc.goflags)

			if got := buildContext(t.TempDir(), tc.tags).BuildTags; !slices.Equal(got, tc.want) {
				t.Errorf("want the tags %q, got %q", tc.want, got)
			}
		})
	}
}

// go env -w writes to the file GOENV names, which go/build doesn't read.
func TestBuildContextFollowsGoEnvW(t *testing.T) {
	env := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(env, []byte("GOOS=plan9\nGOARCH=386\nCGO_ENABLED=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", env)
	for _, k := range []string{"GOOS", "GOARCH", "CGO_ENABLED"} {
		t.Setenv(k, "")
	}

	ctx := buildContext(t.TempDir(), "")

	if ctx.GOOS != "plan9" || ctx.GOARCH != "386" || ctx.CgoEnabled {
		t.Errorf("want plan9/386 without cgo, got %s/%s cgo=%v", ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled)
	}
}

func TestBuildContextHasTheToolAndReleaseTags(t *testing.T) {
	if out, err := exec.Command("go", "env", "CGO_ENABLED").Output(); err != nil || strings.TrimSpace(string(out)) != "1" {
		t.Skip("-race can need cgo")
	}
	t.Setenv("GOFLAGS", "-race")

	ctx := buildContext(t.TempDir(), "")

	if !slices.Contains(ctx.ToolTags, "race") || !slices.Contains(ctx.ReleaseTags, "go1.21") {
		t.Errorf("want race and go1.21, got %q and %q", ctx.ToolTags, ctx.ReleaseTags)
	}
}

func TestBuildContextWithoutTheGoCommand(t *testing.T) {
	t.Setenv("PATH", "")
	out := &bytes.Buffer{}
	log.Init(out, out)
	defer log.Reset()

	ctx := buildContext(t.TempDir(), "one,two")

	if ctx.GOOS != runtime.GOOS || !slices.Equal(ctx.BuildTags, []string{"one", "two"}) {
		t.Errorf("want %s with one and two, got %s with %q", runtime.GOOS, ctx.GOOS, ctx.BuildTags)
	}
	if !strings.Contains(out.String(), "cannot read the go command's build context") {
		t.Errorf("want a warning, got %q", out)
	}
}

// fakeGo puts a go command on PATH that runs script.
func fakeGo(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake go command is a shell script")
	}
	bin := t.TempDir()
	//nolint:gosec // G306: the fake has to be executable
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

// Whatever go list prints must not end in a panic.
func TestBuildContextWithOutputItCannotRead(t *testing.T) {
	fakeGo(t, "echo plan9")

	if ctx := buildContext(t.TempDir(), ""); ctx.GOOS != runtime.GOOS {
		t.Errorf("want the default context, got one for %s", ctx.GOOS)
	}
}

// The module picks the toolchain, and with it the release tags. A process for
// every file would slow the walk down.
func TestWalkAsksTheGoCommandOfTheModuleOnce(t *testing.T) {
	t.Cleanup(resetConfiguration)
	resetConfiguration()
	configuration.Set(configuration.UnleashDryRunKey, true)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(t.TempDir(), "calls")
	fakeGo(t, "pwd >> '"+calls+"'\necho '"+runtime.GOOS+"|"+runtime.GOARCH+"|true|||go9.99'")
	src := "package p\n\nfunc Big(x int) bool { return x > 10 }\n"
	fsys := fstest.MapFS{
		"a.go": {Data: []byte("//go:build go9.99\n\n" + src)},
		"b.go": {Data: []byte("//go:build !go9.99\n\n" + src)},
	}
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	eng := New(mod, CodeData{}, nil, WithDirFs(fsys), WithViability(nil))

	found, err := eng.Discover()
	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(found, func(m mutator.Mutator) bool { return m.Position().Filename == "a.go" }) {
		t.Errorf("want the mutants of a.go, got %d others", len(found))
	}
	if got, _ := os.ReadFile(calls); string(got) != root+"\n" { //nolint:gosec // the test's own temporary file
		t.Errorf("want one go command, run in %s, got %q", root, got)
	}
}

// Without cgo the go command leaves out a file that imports "C", whether or
// not it has a build line.
func TestBuildsLeavesOutCgoFilesWithoutCgo(t *testing.T) {
	fsys := fstest.MapFS{
		"cgo.go":   {Data: []byte("package p\n\nimport (\n\t\"fmt\"\n\n\t\"C\"\n)\n")},
		"plain.go": {Data: []byte("package p\n\nimport \"fmt\"\n")},
	}
	for _, cgo := range []bool{false, true} {
		mu := &Engine{fs: fsys, build: func() build.Context {
			ctx := build.Default
			ctx.CgoEnabled = cgo

			return ctx
		}}
		if got := mu.builds("cgo.go"); got != cgo {
			t.Errorf("cgo enabled %v: cgo.go is built: %v", cgo, got)
		}
		if !mu.builds("plain.go") {
			t.Errorf("cgo enabled %v: plain.go is left out", cgo)
		}
	}
}

func TestWalkMutatesTheFilesOfTheTagsInGOFLAGS(t *testing.T) {
	t.Cleanup(resetConfiguration)
	resetConfiguration()
	configuration.Set(configuration.UnleashDryRunKey, true)
	t.Setenv("GOFLAGS", "-tags=foo")
	src := "package p\n\nfunc Big(x int) bool { return x > 10 }\n"
	fsys := fstest.MapFS{
		"impl_foo.go":   {Data: []byte("//go:build foo\n\n" + src)},
		"impl_nofoo.go": {Data: []byte("//go:build !foo\n\n" + src)},
	}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	eng := New(mod, CodeData{}, nil, WithDirFs(fsys), WithViability(nil))

	found, err := eng.Discover()
	if err != nil {
		t.Fatal(err)
	}

	if len(found) == 0 {
		t.Error("want the mutants of impl_foo.go, got none")
	}
	for _, m := range found {
		if name := m.Position().Filename; name != "impl_foo.go" {
			t.Errorf("want only mutants of impl_foo.go, got one of %s", name)
		}
	}
}
