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

package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/shard"
)

func TestGremlinsVersionIsTheOneInTheBinary(t *testing.T) {
	tests := map[string]struct {
		info *debug.BuildInfo
		want string
		ok   bool
	}{
		"a release":           {info: &debug.BuildInfo{Main: debug.Module{Version: "v0.11.0"}}, ok: true, want: "v0.11.0"},
		"no recorded version": {info: &debug.BuildInfo{}, ok: true, want: "(devel)"},
		"no build info":       {want: "(devel)"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := gremlinsVersion(tt.info, tt.ok); got != tt.want {
				t.Errorf("want %s, got %s", tt.want, got)
			}
		})
	}
}

// A shard whose code cannot be read could not be told from one of other code.
func TestShardNeedsAReadableModule(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a file's mode does not stop it from being read")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), nil, 0o000); err != nil {
		t.Fatal(err)
	}

	if _, tree, err := origin(root, shard.Shard{}); err != nil || tree != "" {
		t.Errorf("want an unsplit run to hash nothing, got %q and %v", tree, err)
	}
	if _, _, err := origin(root, shard.Shard{Index: 1, Count: 2}); err == nil || !strings.Contains(err.Error(), "cannot hash the module for --shard") {
		t.Errorf("want the shard refused, got %v", err)
	}
}

// Both can change what the tests do: -short skips some, and cgo picks files.
func TestEnvironmentHasTheSettingsOfTheGoCommand(t *testing.T) {
	t.Setenv("GOFLAGS", "-short")
	t.Setenv("CGO_ENABLED", "0")

	env, err := environment(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if env.GoFlags != "-short" || env.CgoEnabled != "0" {
		t.Errorf("want -short and 0, got %q and %q", env.GoFlags, env.CgoEnabled)
	}
}

func TestEnvironmentNeedsTheGoCommand(t *testing.T) {
	_, err := environment(filepath.Join(t.TempDir(), "missing"))

	if err == nil || !strings.Contains(err.Error(), "cannot read the Go environment") {
		t.Errorf("want the go command's failure, got %v", err)
	}
}

func TestCheckOverlay(t *testing.T) {
	const want = "GOFLAGS has an -overlay, which Gremlins can't apply to the mutants it tests: remove it from GOFLAGS"
	tests := map[string]struct {
		goFlags string
		refused bool
	}{
		"none":          {goFlags: "-short -tags=overlay"},
		"an overlay":    {goFlags: "-short -overlay=/o.json", refused: true},
		"two dashes":    {goFlags: "--overlay=/o.json", refused: true},
		"a quoted path": {goFlags: "'-overlay=/a b/o.json'", refused: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := checkOverlay(tt.goFlags)
			if !tt.refused {
				if err != nil {
					t.Errorf("want no error, got %v", err)
				}

				return
			}
			if err == nil || err.Error() != want {
				t.Errorf("want %q, got %v", want, err)
			}
		})
	}
}
