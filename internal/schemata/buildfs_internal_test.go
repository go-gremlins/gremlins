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

package schemata

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// noBuild is a buildFunc that fails the test: the build steps under test
// fail before any package is built.
func noBuild(t *testing.T) buildFunc {
	t.Helper()

	return func(context.Context, string, string, string, string, string, string, int) error {
		t.Error("a package was built")

		return nil
	}
}

// swapFS replaces mkdirTemp and writeFile for the test.
func swapFS(t *testing.T, mkdir func(string, string) (string, error), write func(string, []byte, os.FileMode) error) {
	t.Helper()
	oldMkdir, oldWrite := mkdirTemp, writeFile
	t.Cleanup(func() { mkdirTemp, writeFile = oldMkdir, oldWrite })
	if mkdir != nil {
		mkdirTemp = mkdir
	}
	if write != nil {
		writeFile = write
	}
}

// TestBuildAllFailsEveryPackageWhenItsDirectoriesCannotBeMade checks that a
// work directory, or the overlay file, that cannot be made fails every
// package with that step's error, before any build.
func TestBuildAllFailsEveryPackageWhenItsDirectoriesCannotBeMade(t *testing.T) {
	boom := errors.New("boom")
	for call, want := range map[int]string{1: "binary dir", 2: "build temp dir", 3: "source dir", 4: "overlay"} {
		t.Run(want, func(t *testing.T) {
			n := 0
			swapFS(t, func(dir, pattern string) (string, error) {
				if n++; n == call {
					return "", boom
				}

				return os.MkdirTemp(dir, pattern)
			}, func(name string, data []byte, perm os.FileMode) error {
				if call == 4 && filepath.Base(name) == "overlay.json" {
					return boom
				}

				return os.WriteFile(name, data, perm)
			})
			_, errs := buildAll(context.Background(), t.TempDir(), t.TempDir(), "", nil, []string{"m/a", "m/b"}, time.Minute, noBuild(t))
			for _, p := range []string{"m/a", "m/b"} {
				if err := errs[p]; !errors.Is(err, boom) || !strings.Contains(err.Error(), want) {
					t.Errorf("%s: error %v, want boom from the %s", p, err, want)
				}
			}
		})
	}
}

// TestBuildAllKeepsThePackagesWhoseFilesWereWritten checks that a package
// whose rewritten file, or its directory, cannot be written gets that error
// and stays out of the overlay, while the other packages build.
func TestBuildAllKeepsThePackagesWhoseFilesWereWritten(t *testing.T) {
	root := t.TempDir()
	src := t.TempDir()
	// A file where the source dir needs q's directory.
	if err := os.WriteFile(filepath.Join(src, "q"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	swapFS(t, func(dir, pattern string) (string, error) {
		if strings.HasPrefix(pattern, "schemata-src-") {
			return src, nil
		}

		return os.MkdirTemp(dir, pattern)
	}, func(name string, data []byte, perm os.FileMode) error {
		if filepath.Base(name) == "r.go" {
			return boom
		}

		return os.WriteFile(name, data, perm)
	})
	rewritten := map[string]map[string][]byte{
		"m/p": {filepath.Join(root, "p", "p.go"): []byte("package p\n")},
		"m/q": {filepath.Join(root, "q", "q.go"): []byte("package q\n")},
		"m/r": {filepath.Join(root, "r", "r.go"): []byte("package r\n")},
	}
	var built []string
	var gotProcs []int
	var overlays []string
	build := func(_ context.Context, _, _, overlay, bin, _, pkg string, procs int) error {
		built = append(built, pkg)
		overlays = append(overlays, overlay)
		gotProcs = append(gotProcs, procs)

		return os.WriteFile(bin, nil, 0o600)
	}
	b, errs := buildAll(context.Background(), root, t.TempDir(), "", rewritten, []string{"m/p"}, time.Minute, build)
	if err := errs["m/q"]; err == nil || !strings.Contains(err.Error(), "write q") {
		t.Errorf("q: error %v, want its directory not written", err)
	}
	if err := errs["m/r"]; !errors.Is(err, boom) {
		t.Errorf("r: error %v, want boom", err)
	}
	if want := filepath.Join("p", "p.go"); len(b.Rewritten) != 1 || b.Rewritten[0] != want || b.Binaries["m/p"] == "" || errs["m/p"] != nil {
		t.Errorf("rewritten %v, binaries %v, built %v; want only %s, and p built", b.Rewritten, b.Binaries, built, want)
	}
	if len(overlays) != 1 || b.Overlay != overlays[0] {
		t.Errorf("Build.Overlay %q, want the overlay p was built with, %v", b.Overlay, overlays)
	}
	// GOMAXPROCS builds at once share the CPUs: one build step each.
	if len(gotProcs) != 1 || gotProcs[0] != 1 {
		t.Errorf("built with -p %v, want 1", gotProcs)
	}
}
