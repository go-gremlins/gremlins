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
	"fmt"
	"maps"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestBinaryNames checks each import path's binary name: every character
// outside [A-Za-z0-9._-] becomes '_', and paths that then read alike are
// numbered from 2 in sorted order.
func TestBinaryNames(t *testing.T) {
	t.Parallel()
	got := binaryNames([]string{"x y", "a_b", "a:b", "a/b", "a.b-C9", "a/b"})
	want := map[string]string{
		"a.b-C9": "a.b-C9.test",
		"a/b":    "a_b.test",
		"a:b":    "a_b-2.test",
		"a_b":    "a_b-3.test",
		"x y":    "x_y.test",
	}
	if !maps.Equal(got, want) {
		t.Errorf("binaryNames = %v, want %v", got, want)
	}
}

// TestClassifyBuild checks why a build is said to have failed: its bound, a
// signal or the memory limit, or else the source.
func TestClassifyBuild(t *testing.T) {
	t.Parallel()
	exited := exec.Command("go", "tool", "-n", "no-such-tool").Run()
	var exitErr *exec.ExitError
	if !errors.As(exited, &exitErr) || exitErr.ExitCode() < 1 {
		t.Fatalf("want an exit status to classify, got %v", exited)
	}
	cases := map[string]struct {
		err  error
		want buildFailure
	}{
		"deadline":       {err: fmt.Errorf("build: %w", context.DeadlineExceeded), want: buildTimedOut},
		"cancelled":      {err: fmt.Errorf("build: %w", context.Canceled), want: buildTimedOut},
		"child_killed":   {err: errors.New("compile: signal: killed"), want: buildKilled},
		"out_of_memory":  {err: errors.New("fatal error: runtime: out of memory"), want: buildKilled},
		"exit_status":    {err: fmt.Errorf("build: %w", exited), want: buildDoesNotCompile},
		"compiler_error": {err: errors.New("./a.go:3:9: undefined: x"), want: buildDoesNotCompile},
	}
	if runtime.GOOS != "windows" {
		signalled := exec.Command("sh", "-c", "kill -TERM $$").Run()
		cases["signalled"] = struct {
			err  error
			want buildFailure
		}{err: fmt.Errorf("build: %w", signalled), want: buildKilled}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := classifyBuild(tc.err); got != tc.want {
				t.Errorf("classifyBuild(%v) = %s, want %s", tc.err, got, tc.want)
			}
		})
	}
}

// TestWriteFilesRefusesPathsOutsideTheModule checks that a rewritten file is
// written only when its path is absolute and under the module root.
func TestWriteFilesRefusesPathsOutsideTheModule(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "m")
	cases := map[string]struct {
		modRoot, path string
	}{
		"relative_root_absolute_path": {modRoot: "m", path: filepath.Join(root, "a.go")},
		"relative_path":               {modRoot: "m", path: filepath.Join("m", "a.go")},
		"the_parent":                  {modRoot: filepath.Join(root, "x"), path: root},
		"a_sibling":                   {modRoot: filepath.Join(root, "x"), path: filepath.Join(root, "y.go")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			rels, err := writeFiles(tc.modRoot, dir, map[string][]byte{tc.path: []byte("package a\n")})
			if err == nil || len(rels) != 0 {
				t.Errorf("writeFiles(%s, %s) = %v, %v; want an error and nothing written", tc.modRoot, tc.path, rels, err)
			}
		})
	}
	t.Run("under_the_root", func(t *testing.T) {
		t.Parallel()
		rels, err := writeFiles(root, t.TempDir(), map[string][]byte{filepath.Join(root, "p", "a.go"): []byte("package p\n")})
		if err != nil || len(rels) != 1 || rels[0] != filepath.Join("p", "a.go") {
			t.Errorf("writeFiles = %v, %v; want [p/a.go]", rels, err)
		}
	})
}
