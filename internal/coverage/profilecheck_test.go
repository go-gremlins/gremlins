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

package coverage_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

const (
	checkSrc  = "package p\n\nfunc Clamp(x int) int {\n\tif x < 0 {\n\t\treturn 0\n\t}\n\n\treturn x\n}\n"
	checkTest = "package p\n\nimport \"testing\"\n\nfunc TestClamp(t *testing.T) {\n\tif Clamp(-1) != 0 {\n\t\tt.Fail()\n\t}\n}\n"
)

// writeModule writes a one-package module and returns its root.
func writeModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, data := range map[string]string{
		"go.mod":          "module example.com\n\ngo 1.22\n",
		"p/clamp.go":      checkSrc,
		"p/clamp_test.go": checkTest,
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A profile without a Gremlins fingerprint is checked against the tree: a file
// it names must exist and no block may end past the end of its file.
func TestCoverageRefusesAProfileThatDoesNotMatchTheTree(t *testing.T) {
	testCases := map[string]struct {
		profile string
		wantErr string
	}{
		"block past the end of the file": {
			profile: "mode: set\nexample.com/p/clamp.go:3.24,4.12 1 1\nexample.com/p/clamp.go:40.2,42.3 1 1\n",
			wantErr: "p/clamp.go",
		},
		"file no longer exists": {
			profile: "mode: set\nexample.com/p/gone.go:3.24,4.12 1 1\n",
			wantErr: "p/gone.go",
		},
		// Another module's file is not checked, and does not end the check.
		"block past the end after another module's file": {
			profile: "mode: set\naaa.org/x.go:1.1,1.2 1 1\nexample.com/p/clamp.go:40.2,42.3 1 1\n",
			wantErr: "p/clamp.go",
		},
		"block one line past an unterminated last line": {
			profile: "mode: set\nexample.com/p/two.go:3.1,3.2 1 1\n",
			wantErr: "p/two.go",
		},
		// An empty file has no lines at all, so any block is past its end.
		"block in an empty file": {
			profile: "mode: set\nexample.com/p/empty.go:1.1,1.2 1 1\n",
			wantErr: "p/empty.go",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			root := writeModule(t)
			writeFile(t, filepath.Join(root, "p", "empty.go"), "")
			writeFile(t, filepath.Join(root, "p", "two.go"), "a\nb")
			t.Chdir(root)
			profile := filepath.Join(t.TempDir(), "coverage.out")
			writeFile(t, profile, tc.profile)
			viper.Set(configuration.UnleashCoverageProfileKey, profile)
			viper.Set(configuration.UnleashCoverageElapsedKey, "1s")
			defer viper.Reset()

			cov := coverage.New(t.TempDir(), gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."})
			_, err := cov.Run()

			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("want an error naming %s, got %v", tc.wantErr, err)
			}
		})
	}
}

// A block may end on a file's last line, whether or not the file ends in a
// newline, and another module's file is not looked for.
func TestCoverageAcceptsAProfileThatMatchesTheTree(t *testing.T) {
	testCases := map[string]struct {
		file, profile string
	}{
		"block on the last line": {
			file:    "a\nb\n",
			profile: "mode: set\nexample.com/p/two.go:2.1,2.2 1 1\n",
		},
		"block on an unterminated last line": {
			file:    "a\nb",
			profile: "mode: set\nexample.com/p/two.go:2.1,2.2 1 1\n",
		},
		"another module's file": {
			file:    "a\n",
			profile: "mode: set\nother.org/x.go:90.1,90.2 1 1\n",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			root := writeModule(t)
			writeFile(t, filepath.Join(root, "p", "two.go"), tc.file)
			t.Chdir(root)
			profile := filepath.Join(t.TempDir(), "coverage.out")
			writeFile(t, profile, tc.profile)
			viper.Set(configuration.UnleashCoverageProfileKey, profile)
			viper.Set(configuration.UnleashCoverageElapsedKey, "1s")
			defer viper.Reset()

			cov := coverage.New(t.TempDir(), gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."})
			if _, err := cov.Run(); err != nil {
				t.Errorf("want the profile accepted, got %v", err)
			}
		})
	}
}

func TestCoverageProfileWithoutFingerprintIsNotVerified(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	profile := filepath.Join(t.TempDir(), "coverage.out")
	writeFile(t, profile, "mode: set\nexample.com/p/clamp.go:3.24,4.12 1 1\n")
	viper.Set(configuration.UnleashCoverageProfileKey, profile)
	viper.Set(configuration.UnleashCoverageElapsedKey, "1s")
	defer viper.Reset()

	got, err := coverage.New(t.TempDir(), gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}).Run()
	if err != nil {
		t.Fatal(err)
	}
	if got.BaselineUnverified != "the reused coverage profile has no Gremlins fingerprint" {
		t.Errorf("want the missing fingerprint as the reason, got %q", got.BaselineUnverified)
	}
}

// A profile Gremlins saved after a green coverage run carries the tree it came
// from: reused on that tree it is a verified baseline, on any other it is refused.
func TestCoverageSavedProfileIsTiedToItsTree(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	saved := filepath.Join(t.TempDir(), "coverage.out")
	viper.Set(configuration.UnleashCoverageProfileOutKey, saved)
	defer viper.Reset()

	gathered, err := coverage.New(t.TempDir(), mod).Run()
	if err != nil {
		t.Fatal(err)
	}
	if gathered.BaselineUnverified != "" {
		t.Error("a coverage run is not a verified baseline")
	}

	viper.Reset()
	viper.Set(configuration.UnleashCoverageProfileKey, saved)
	reused, err := coverage.New(t.TempDir(), mod).Run()
	if err != nil {
		t.Fatal(err)
	}
	if reused.BaselineUnverified != "" {
		t.Error("a saved profile reused on its own tree is not verified")
	}
	if reused.Elapsed != gathered.Elapsed {
		t.Errorf("reused elapsed %v, want the saved %v", reused.Elapsed, gathered.Elapsed)
	}

	// An edit that keeps every block inside its file still changes the tree.
	writeFile(t, filepath.Join(root, "p", "clamp.go"), strings.Replace(checkSrc, "x < 0", "x <= 0", 1))
	if _, err := coverage.New(t.TempDir(), mod).Run(); err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Errorf("want a fingerprint error after the tree changed, got %v", err)
	}
}

// Each mutant's timeout comes from its package's own test time, so a saved
// profile keeps those times, unless --coverage-elapsed stands in for the run.
func TestCoverageSavedProfileKeepsPackageTimes(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	// The times are read from go test's text output, which this would turn to JSON.
	t.Setenv("GOFLAGS", "-json")
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	saved := filepath.Join(t.TempDir(), "coverage.out")
	viper.Set(configuration.UnleashCoverageProfileOutKey, saved)
	defer viper.Reset()

	gathered, err := coverage.New(t.TempDir(), mod).Run()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := gathered.PackageElapsed["example.com/p"]; !ok || len(gathered.PackageElapsed) != 1 {
		t.Fatalf("want the test time of example.com/p alone, got %v", gathered.PackageElapsed)
	}

	viper.Reset()
	viper.Set(configuration.UnleashCoverageProfileKey, saved)
	reused, err := coverage.New(t.TempDir(), mod).Run()
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(reused.PackageElapsed, gathered.PackageElapsed) {
		t.Errorf("reused package times %v, want the saved %v", reused.PackageElapsed, gathered.PackageElapsed)
	}

	viper.Set(configuration.UnleashCoverageElapsedKey, "1m")
	logged := &bytes.Buffer{}
	log.Init(logged, logged)
	defer log.Reset()
	overridden, err := coverage.New(t.TempDir(), mod).Run()
	if err != nil {
		t.Fatal(err)
	}
	if overridden.PackageElapsed != nil {
		t.Errorf("--coverage-elapsed kept the saved package times %v", overridden.PackageElapsed)
	}
	if !strings.Contains(logged.String(), "brings no package test times (--coverage-elapsed stands in for them)") {
		t.Errorf("--coverage-elapsed dropped the saved package times silently: %q", logged.String())
	}
}

// A profile saved before the package times were recorded still loads, and its
// mutants use the whole run's timeout.
func TestCoverageProfileSavedWithoutPackageTimes(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	saved := filepath.Join(t.TempDir(), "coverage.out")
	viper.Set(configuration.UnleashCoverageProfileOutKey, saved)
	defer viper.Reset()
	if _, err := coverage.New(t.TempDir(), mod).Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(saved + ".gremlins.json") //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	var fp map[string]any
	if err := json.Unmarshal(data, &fp); err != nil {
		t.Fatal(err)
	}
	delete(fp, "packages")
	data, _ = json.Marshal(fp)
	writeFile(t, saved+".gremlins.json", string(data))

	viper.Reset()
	viper.Set(configuration.UnleashCoverageProfileKey, saved)
	logged := &bytes.Buffer{}
	log.Init(logged, logged)
	defer log.Reset()
	reused, err := coverage.New(t.TempDir(), mod).Run()
	if err != nil {
		t.Fatal(err)
	}
	if len(reused.PackageElapsed) != 0 {
		t.Errorf("a profile without package times gave %v", reused.PackageElapsed)
	}
	if !strings.Contains(logged.String(), "brings no package test times (it was not saved by this version of Gremlins)") {
		t.Errorf("the whole run's timeout for every mutant was not reported: %q", logged.String())
	}
}

func TestCoverageProfileIsNotSavedFromARedRun(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	writeFile(t, filepath.Join(root, "p", "clamp_test.go"), strings.Replace(checkTest, "!= 0", "!= 1", 1))
	saved := filepath.Join(t.TempDir(), "coverage.out")
	viper.Set(configuration.UnleashCoverageProfileOutKey, saved)
	defer viper.Reset()

	if _, err := coverage.New(t.TempDir(), gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}).Run(); err == nil {
		t.Fatal("a red coverage run passed")
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("a profile was saved from a red run: %v", err)
	}
}

func TestCoverageFingerprintCoversWhatTheRunDependsOn(t *testing.T) {
	testCases := map[string]struct {
		change  func(t *testing.T, root, profile string)
		wantErr string
	}{
		"a change outside Go files and testdata is ignored": {
			change: func(t *testing.T, root, _ string) {
				t.Helper()
				writeFile(t, filepath.Join(root, "README.md"), "changed\n")
				if err := os.MkdirAll(filepath.Join(root, ".cache"), 0o750); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(root, ".cache", "x.go"), "package x\n")
			},
		},
		"testdata changed": {
			change: func(t *testing.T, root, _ string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, "p", "testdata"), 0o750); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(root, "p", "testdata", "in.txt"), "new\n")
			},
			wantErr: "fingerprint",
		},
		"build tags changed": {
			change: func(t *testing.T, _, _ string) {
				t.Helper()
				viper.Set(configuration.UnleashTagsKey, "other")
			},
			wantErr: "fingerprint",
		},
		"build tags changed in GOFLAGS": {
			change: func(t *testing.T, _, _ string) {
				t.Helper()
				t.Setenv("GOFLAGS", "-tags=other")
			},
			wantErr: "fingerprint",
		},
		"CGO_ENABLED changed": {
			change: func(t *testing.T, _, _ string) {
				t.Helper()
				t.Setenv("CGO_ENABLED", "1")
			},
			wantErr: "fingerprint",
		},
		"saved by a version that did not record the build settings": {
			change: func(t *testing.T, root, profile string) {
				t.Helper()
				tree, err := coverage.TreeHash(root)
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, profile+".gremlins.json",
					`{"tree":"`+tree+`","settings":"tags= coverpkg= paths=./...","elapsed":"1s"}`)
			},
			wantErr: "fingerprint",
		},
		"build settings unreadable": {
			change: func(t *testing.T, _, _ string) {
				t.Helper()
				t.Setenv("PATH", "")
			},
			wantErr: "cannot read the build settings",
		},
		"fingerprint unreadable": {
			change: func(t *testing.T, _, profile string) {
				t.Helper()
				writeFile(t, profile+".gremlins.json", "{")
			},
			wantErr: ".gremlins.json",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			// Off, so that a case can turn it on with or without a C compiler.
			t.Setenv("CGO_ENABLED", "0")
			root := writeModule(t)
			t.Chdir(root)
			mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
			savedProfile := filepath.Join(t.TempDir(), "coverage.out")
			viper.Set(configuration.UnleashCoverageProfileOutKey, savedProfile)
			defer viper.Reset()
			if _, err := coverage.New(t.TempDir(), mod).Run(); err != nil {
				t.Fatal(err)
			}
			viper.Reset()
			viper.Set(configuration.UnleashCoverageProfileKey, savedProfile)

			tc.change(t, root, savedProfile)
			_, err := coverage.New(t.TempDir(), mod).Run()

			if tc.wantErr == "" {
				if err != nil {
					t.Errorf("want no error, got %v", err)
				}

				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("want an error with %q, got %v", tc.wantErr, err)
			}
		})
	}
}

// Gremlins can start in another module's directory, whose go.mod can ask for
// another Go version: the build settings are those of the module under test.
func TestCoverageSavedProfileUsesTheBuildSettingsOfItsModule(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	saved := filepath.Join(t.TempDir(), "coverage.out")
	viper.Set(configuration.UnleashCoverageProfileOutKey, saved)
	defer viper.Reset()
	if _, err := coverage.New(t.TempDir(), mod).Run(); err != nil {
		t.Fatal(err)
	}
	viper.Reset()
	viper.Set(configuration.UnleashCoverageProfileKey, saved)

	// go env fails here, since this Go version can't be fetched.
	other := t.TempDir()
	writeFile(t, filepath.Join(other, "go.mod"), "module example.org\n\ngo 1.999.0\n")
	t.Setenv("GOTOOLCHAIN", "auto")
	t.Setenv("GOPROXY", "off")
	t.Chdir(other)

	if _, err := coverage.New(t.TempDir(), mod).Run(); err != nil {
		t.Errorf("want the profile accepted from another module's directory, got %v", err)
	}
}

// --coverage-profile-out has a config key, so a config file may set it.
func TestCoverageProfileOutIsAKnownConfigKey(t *testing.T) {
	defer viper.Reset()
	file := filepath.Join(t.TempDir(), ".gremlins.yaml")
	writeFile(t, file, "unleash:\n  coverage-profile-out: coverage.out\n")

	if err := configuration.Init([]string{file}); err != nil {
		t.Errorf("a config setting coverage-profile-out is refused: %v", err)
	}
}

// WithAroundSave runs in place of the write of --coverage-profile-out: the
// hook is called once, and the profile is saved when it calls save.
func TestCoverageProfileOutIsSavedThroughAroundSave(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	saved := filepath.Join(t.TempDir(), "coverage.out")
	viper.Set(configuration.UnleashCoverageProfileOutKey, saved)
	defer viper.Reset()

	calls := 0
	cov := coverage.New(t.TempDir(), mod, coverage.WithAroundSave(func(save func() error) error {
		calls++

		return save()
	}))
	if _, err := cov.Run(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Errorf("the hook ran %d times, want once", calls)
	}
	if _, err := os.Stat(saved); err != nil {
		t.Errorf("the profile was not saved inside the hook: %v", err)
	}
}

// A hook that fails without saving turns the run into an error naming the
// profile, and nothing is saved.
func TestCoverageProfileOutSaveFailure(t *testing.T) {
	root := writeModule(t)
	t.Chdir(root)
	mod := gomodule.GoModule{Name: "example.com", Root: root, CallingDir: "."}
	saved := filepath.Join(t.TempDir(), "coverage.out")
	viper.Set(configuration.UnleashCoverageProfileOutKey, saved)
	defer viper.Reset()

	refused := errors.New("the tests wrote here")
	cov := coverage.New(t.TempDir(), mod, coverage.WithAroundSave(func(func() error) error {
		return refused
	}))
	_, err := cov.Run()
	if !errors.Is(err, refused) {
		t.Fatalf("want the hook's error wrapped, got %v", err)
	}
	if !strings.Contains(err.Error(), "impossible to save the coverage profile") {
		t.Errorf("want the save failure named, got %v", err)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("a profile was saved by a hook that refused: %v", err)
	}
}
