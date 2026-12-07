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

package engine_test

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// probeSource is the module from #321, with ARITHMETIC_BASE applied to the
// string concatenation on Label: the mutant does not compile.
const probeSource = `package probe

import "strconv"

func Label(n int) string { return "n" - strconv.Itoa(n) }
func Days(sec int) int   { return sec / 86400 }
`

const probeTest = `package probe

import "testing"

func TestDaysIsTheOnlyThingWatched(t *testing.T) {
	_ = Label(3)
	if got := Days(86400 * 3); got != 3 {
		t.Fatalf("Days(86400*3) = %d, want 3", got)
	}
}
`

// daysMutant is the same module with the mutant on Days instead, which the
// test detects.
const daysMutant = `package probe

import "strconv"

func Label(n int) string { return "n" + strconv.Itoa(n) }
func Days(sec int) int   { return sec * 86400 }
`

// killedTest is a test binary that dies by SIGKILL, as under an OOM kill: go
// prints "signal: killed" before the package's FAIL line and exits 1.
const killedTest = `package probe

import (
	"os"
	"syscall"
	"testing"
)

func TestKilled(t *testing.T) { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL) }
`

// endlessTest never ends, as under a mutant that breaks a loop's exit.
const endlessTest = `package probe

import (
	"testing"
	"time"
)

func TestEndless(t *testing.T) {
	for {
		time.Sleep(time.Millisecond)
	}
}
`

// TestVerdictsFromRealGoTest runs the real go command, because what decides
// a verdict is what go test prints and the code it exits with, and go exits 1
// for a failing test, a build failure and a go command that never ran a test.
func TestVerdictsFromRealGoTest(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}

	testCases := []struct {
		files   map[string]string
		name    string
		timeout time.Duration
		want    mutator.Status
	}{
		{
			name:    "a test run past -timeout is RUN TIMED OUT",
			files:   map[string]string{"probe_test.go": endlessTest},
			timeout: 2 * time.Second,
			want:    mutator.RunTimedOut,
		},
		{
			name:  "a mutant that does not compile is NOT VIABLE (#321)",
			files: map[string]string{"probe.go": probeSource, "probe_test.go": probeTest},
			want:  mutator.NotViable,
		},
		{
			name:  "a failing test KILLS",
			files: map[string]string{"probe.go": daysMutant, "probe_test.go": probeTest},
			want:  mutator.Killed,
		},
	}
	if runtime.GOOS != "windows" {
		testCases = append(testCases, struct {
			files   map[string]string
			name    string
			timeout time.Duration
			want    mutator.Status
		}{
			name:  "a test binary killed by a signal is ERRORED",
			files: map[string]string{"probe_test.go": killedTest},
			want:  mutator.Errored,
		})
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var opts []engine.ExecutorDealerOption
			if tc.timeout > 0 {
				opts = append(opts, engine.WithTimeout(tc.timeout))
			}
			if got := runRealGoTest(t, tc.files, opts...); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func runRealGoTest(t *testing.T, files map[string]string, opts ...engine.ExecutorDealerOption) mutator.Status {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module probe\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	viperSet(map[string]any{
		configuration.UnleashDryRunKey:             false,
		configuration.UnleashTimeoutCoefficientKey: 60,
	})
	defer viperReset()

	wdDealer := &dealerStub{fnGet: func(string) (string, error) { return dir, nil }}
	mod := gomodule.GoModule{Name: "probe", Root: dir, CallingDir: "."}
	mjd := engine.NewExecutorDealer(t.Context(), mod, wdDealer, time.Second, opts...)
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ArithmeticBase, pkg: "probe"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "verdict", ID: 1})
	wg.Wait()

	return (<-outCh).Status()
}
