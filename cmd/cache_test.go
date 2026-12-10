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
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// TestUnleashReusesAVerdictFromTheCache runs gremlins twice with a relative
// --cache-dir: the first run keeps the verdict, the second reuses it.
func TestUnleashReusesAVerdictFromTheCache(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	root := t.TempDir()
	files := map[string]string{
		"go.mod":  "module example.com/calc\n\ngo 1.21\n",
		"calc.go": "package calc\n\nfunc Add(a, b int) int { return a + b }\n",
		// The test misses the mutant: the cache keeps only a LIVED verdict.
		"calc_test.go": "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\t_ = Add(1, 2)\n}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	defer viper.Reset()

	for _, want := range []string{"0 verdict(s) reused, 1 stored", "1 verdict(s) reused, 0 stored"} {
		// The coverage run moves into the module, where "cache" would lie.
		t.Chdir(outside)
		viper.Reset()
		viper.Set(configuration.UnleashWorkersKey, 1)
		viper.Set(configuration.UnleashCacheDirKey, "cache")
		for _, mt := range mutator.Types {
			viper.Set(configuration.MutantTypeEnabledKey(mt), mt == mutator.ArithmeticBase)
		}
		out := &bytes.Buffer{}
		log.Init(out, out)

		err := runUnleash(context.Background())(nil, []string{root})
		log.Reset()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "verdict cache: "+want) {
			t.Errorf("the run did not say %q:\n%s", want, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "cache")); err != nil {
		t.Errorf("the cache is not where --cache-dir named it: %v", err)
	}
}

func TestUnleashRefusesACacheDirInsideTheModule(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	viper.Set(configuration.UnleashCacheDirKey, filepath.Join(root, "cache"))
	defer viper.Reset()

	err := runUnleash(context.Background())(nil, []string{root})
	if err == nil || !strings.Contains(err.Error(), "inside the module") {
		t.Errorf("expected a cache-dir error, got %v", err)
	}
}

// TestResolveCacheDirWithoutAWorkingDirectory resolves relative paths from a
// working directory that has been removed.
func TestResolveCacheDirWithoutAWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot remove the working directory")
	}
	gone := t.TempDir()
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Getwd(); err == nil {
		t.Skip("this OS still reports a removed working directory")
	}
	defer viper.Reset()

	for name, tc := range map[string]struct{ dir, root string }{
		"a relative cache dir":   {dir: "cache", root: t.TempDir()},
		"a relative module root": {dir: t.TempDir(), root: "."},
	} {
		viper.Set(configuration.UnleashCacheDirKey, tc.dir)
		if err := resolveCacheDir(tc.root); err == nil {
			t.Errorf("%s resolved without a working directory", name)
		}
	}
}

// TestResolveCacheDirCreatesTheDirectoryBeforeTheFirstSnapshot covers a cold
// run: if the cache directory does not exist yet, writing the test map creates
// it, which changes its parent and drops the run to one worker.
func TestResolveCacheDirCreatesTheDirectoryBeforeTheFirstSnapshot(t *testing.T) {
	defer viper.Reset()
	parent := t.TempDir()
	want := filepath.Join(parent, "cold-cache")
	viper.Set(configuration.UnleashCacheDirKey, want)
	if err := resolveCacheDir(t.TempDir()); err != nil {
		t.Fatalf("resolveCacheDir: %v", err)
	}
	info, err := os.Stat(want)
	if err != nil || !info.IsDir() {
		t.Fatalf("cache directory was not created: %v", err)
	}
}
