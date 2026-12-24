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
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

func TestSuiteTimes(t *testing.T) {
	t.Parallel()
	tm := &TestMap{
		packages: []string{"m/timed", "m/failed", "m/untimed", "m/empty", "m/instant"},
		mapped:   map[string]struct{}{"m/timed": {}, "m/untimed": {}, "m/empty": {}, "m/instant": {}},
		profiles: map[TestID]Profile{
			{Pkg: "m/timed", Name: "TestA"}:   nil,
			{Pkg: "m/timed", Name: "TestB"}:   nil,
			{Pkg: "m/failed", Name: "TestA"}:  nil,
			{Pkg: "m/untimed", Name: "TestA"}: nil,
			{Pkg: "m/untimed", Name: "TestB"}: nil,
			{Pkg: "m/instant", Name: "TestA"}: nil,
		},
		times: map[TestID]time.Duration{
			{Pkg: "m/timed", Name: "TestA"}:   time.Second,
			{Pkg: "m/timed", Name: "TestB"}:   2 * time.Second,
			{Pkg: "m/failed", Name: "TestA"}:  time.Second,
			{Pkg: "m/untimed", Name: "TestB"}: time.Second,
			{Pkg: "m/instant", Name: "TestA"}: 0,
		},
	}

	elapsed, rest := tm.suiteTimes()

	want := map[string]time.Duration{"m/timed": 3 * time.Second, "m/empty": 0, "m/instant": time.Millisecond}
	if diff := cmp.Diff(want, elapsed); diff != "" {
		t.Errorf("times mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"m/failed", "m/untimed"}, rest); diff != "" {
		t.Errorf("packages left mismatch (-want +got):\n%s", diff)
	}
}

// besideGo is a go that records its arguments. It lists m/a and m/b, and its
// go test covers m/b in 4s, or fails.
func besideGo(calls *[][]string, fails bool) execContext {
	return func(_ string, args ...string) *exec.Cmd {
		*calls = append(*calls, args)
		cmd := exec.Command(os.Args[0], "-test.run=^TestBesideHelper$") //nolint:gosec // the test binary itself
		cmd.Env = append(os.Environ(), "GREMLINS_BESIDE_HELPER="+args[0])
		if i := slices.Index(args, "-coverprofile"); i >= 0 {
			cmd.Env = append(cmd.Env, "GREMLINS_BESIDE_PROFILE="+args[i+1])
		}
		if fails {
			cmd.Env = append(cmd.Env, "GREMLINS_BESIDE_FAILS=1")
		}

		return cmd
	}
}

func TestBesideHelper(_ *testing.T) {
	switch os.Getenv("GREMLINS_BESIDE_HELPER") {
	case "":
		return
	case "env":
		_, _ = os.Stdout.WriteString(os.Getenv("GOFLAGS") + "\n")
	case "list":
		_, _ = os.Stdout.WriteString("m/a\t/a\t1\t0\nm/b\t/b\t1\t0\n")
	case "test":
		if os.Getenv("GREMLINS_BESIDE_FAILS") != "" {
			_, _ = os.Stdout.WriteString("--- FAIL: TestB (0.00s)\nFAIL\nFAIL\tm/b\t0.01s\n")
			os.Exit(1)
		}
		if p := os.Getenv("GREMLINS_BESIDE_PROFILE"); p != "" {
			_ = os.WriteFile(p, []byte("mode: set\nm/b/b.go:1.1,2.2 1 1\n"), 0o600) //nolint:gosec // a path of the test
		}
		_, _ = os.Stdout.WriteString("ok  \tm/b\t4.000s\tcoverage: 100.0% of statements\n")
	}
	os.Exit(0)
}

func TestRunBeside(t *testing.T) {
	a, b := TestID{Pkg: "m/a", Name: "TestA"}, TestID{Pkg: "m/b", Name: "TestB"}
	both := map[TestID]Profile{a: nil, b: nil}
	testCases := map[string]struct {
		tm           *TestMap
		opts         []Option
		goflags      string
		fails        bool
		wantPartial  bool
		wantTested   []string
		wantElapsed  map[string]time.Duration
		wantAtLeast  time.Duration
		wantDeferred bool
		wantLog      string
		wantErr      bool
	}{
		"every package has its times: nothing runs": {
			tm: &TestMap{
				packages: []string{"m/a", "m/b"}, mapped: map[string]struct{}{"m/a": {}, "m/b": {}},
				profiles: both, times: map[TestID]time.Duration{a: time.Minute, b: 2 * time.Minute},
			},
			wantElapsed: map[string]time.Duration{"m/a": time.Minute, "m/b": 2 * time.Minute},
			wantAtLeast: 3*time.Minute + 5*time.Second, wantDeferred: true, wantLog: "for the coverage run of 2 of 2 packages",
		},
		"a package that is not mapped is run": {
			tm: &TestMap{
				packages: []string{"m/a", "m/b"}, mapped: map[string]struct{}{"m/a": {}},
				profiles: both, times: map[TestID]time.Duration{a: time.Minute},
			},
			wantTested:  []string{"m/b"},
			wantElapsed: map[string]time.Duration{"m/a": time.Minute, "m/b": 4 * time.Second},
			wantAtLeast: time.Minute + 5*time.Second, wantDeferred: true, wantLog: "for the coverage run of 1 of 2 packages",
		},
		"its tests failing is an error": {
			tm: &TestMap{
				packages: []string{"m/a", "m/b"}, mapped: map[string]struct{}{"m/a": {}},
				profiles: both, times: map[TestID]time.Duration{a: time.Minute},
			},
			fails: true, wantTested: []string{"m/b"}, wantErr: true,
		},
		"a changed package with no mutant is run too": {
			tm: &TestMap{
				packages: []string{"m/a"}, mapped: map[string]struct{}{"m/a": {}},
				profiles: map[TestID]Profile{a: nil}, times: map[TestID]time.Duration{a: time.Minute},
			},
			opts:        []Option{WithCoverageOf("m/a", "m/b")},
			wantTested:  []string{"m/b"},
			wantElapsed: map[string]time.Duration{"m/a": time.Minute, "m/b": 4 * time.Second},
			wantAtLeast: time.Minute + 5*time.Second, wantDeferred: true, wantPartial: true,
		},
		"with only the changed packages mapped, the time is partial": {
			tm: &TestMap{
				packages: []string{"m/a"}, mapped: map[string]struct{}{"m/a": {}},
				profiles: map[TestID]Profile{a: nil}, times: map[TestID]time.Duration{a: time.Minute},
			},
			opts:        []Option{WithCoverageOf("m/a")},
			wantElapsed: map[string]time.Duration{"m/a": time.Minute},
			wantAtLeast: time.Minute + 5*time.Second, wantDeferred: true, wantPartial: true,
		},
		"a -coverpkg in GOFLAGS needs every test": {
			tm: &TestMap{
				packages: []string{"m/a", "m/b"}, mapped: map[string]struct{}{"m/a": {}, "m/b": {}},
				profiles: both, times: map[TestID]time.Duration{a: time.Minute, b: time.Minute},
			},
			goflags: "-coverpkg=./...", wantTested: []string{"./..."},
			wantElapsed: map[string]time.Duration{"m/b": 4 * time.Second},
		},
		"no package has its times: all are run": {
			tm:          &TestMap{packages: []string{"m/a", "m/b"}},
			wantTested:  []string{"./..."},
			wantElapsed: map[string]time.Duration{"m/b": 4 * time.Second},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOFLAGS", tc.goflags)
			out := &bytes.Buffer{}
			log.Init(out, out)
			defer log.Reset()
			var calls [][]string
			root := t.TempDir()
			t.Chdir(root) // Run changes into the root; this changes back.
			mod := gomodule.GoModule{Name: "m", Root: root, CallingDir: "."}
			c := NewWithCmd(besideGo(&calls, tc.fails), t.TempDir(), mod, tc.opts...)

			got, deferred, err := c.RunBeside(tc.tm)

			var tested []string
			for _, args := range calls {
				if i := slices.Index(args, "-coverprofile"); i >= 0 {
					tested = append(tested, args[i+2:]...)
				}
			}
			if diff := cmp.Diff(tc.wantTested, tested); diff != "" {
				t.Errorf("tested packages mismatch (-want +got):\n%s", diff)
			}
			if _, ok := errors.AsType[*BaselineError](err); ok != tc.wantErr || (err != nil) != tc.wantErr {
				t.Fatalf("want a baseline error %v, got %v", tc.wantErr, err)
			}
			if tc.wantErr {
				return
			}
			if !strings.Contains(out.String(), tc.wantLog) {
				t.Errorf("want %q in the log, got %q", tc.wantLog, out.String())
			}
			// Reading GOFLAGS is all it needs then.
			if tc.wantTested == nil && len(calls) != 1 {
				t.Errorf("want nothing listed or tested, got %v", calls)
			}
			if got.Partial != tc.wantPartial {
				t.Errorf("Partial = %v, want %v", got.Partial, tc.wantPartial)
			}
			if deferred != tc.wantDeferred {
				t.Errorf("deferred = %v, want %v", deferred, tc.wantDeferred)
			}
			if diff := cmp.Diff(tc.wantElapsed, got.PackageElapsed); diff != "" {
				t.Errorf("package times mismatch (-want +got):\n%s", diff)
			}
			if got.Elapsed < tc.wantAtLeast || (tc.wantTested != nil && got.Elapsed == tc.wantAtLeast) || got.Elapsed > tc.wantAtLeast+time.Minute {
				t.Errorf("elapsed = %s, want %s and the time of what ran", got.Elapsed, tc.wantAtLeast)
			}
			if len(got.Profile) != min(len(tc.wantTested), 1) {
				t.Errorf("want only what ran in the profile, got %v", got.Profile)
			}
		})
	}
}

func TestCheckTests(t *testing.T) {
	testCases := map[string]struct {
		tags  string
		tests []string
		fails bool
		want  string
	}{
		"a whole package": {want: "test -count=1 -json=false -v=false -vet=off m/b"},
		"some tests, with build tags": {
			tags: "x,y", tests: []string{"TestA", "TestB"},
			want: "test -count=1 -json=false -v=false -tags x,y -vet=off -run ^(TestA|TestB)$ m/b",
		},
		"tests that fail": {fails: true, want: "test -count=1 -json=false -v=false -vet=off m/b"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			var calls [][]string
			c := &Coverage{cmdContext: besideGo(&calls, tc.fails), buildTags: tc.tags, workDir: filepath.Join(t.TempDir(), "w")}

			err := c.CheckTests("m/b", tc.tests)

			if len(calls) != 1 || strings.Join(calls[0], " ") != tc.want {
				t.Errorf("want go %s, got %v", tc.want, calls)
			}
			if _, ok := errors.AsType[*BaselineError](err); ok != tc.fails || (err != nil) != tc.fails {
				t.Errorf("want a baseline error %v, got %v", tc.fails, err)
			}
		})
	}
}
