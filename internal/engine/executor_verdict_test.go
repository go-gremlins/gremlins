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
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/engine/workerpool"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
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

const originalSource = `package probe

import "strconv"

func Label(n int) string { return "n" + strconv.Itoa(n) }
func Days(sec int) int   { return sec / 86400 }
`

const panicOffTestGoroutine = `package probe

import "testing"

func TestDays(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if Days(86400) != 1 {
			panic("detected")
		}
	}()
	<-done
}
`

const exitingTest = `package probe

import (
	"os"
	"testing"
)

func TestDays(t *testing.T) {
	if Days(86400) != 1 {
		os.Exit(1)
	}
}
`

// unloadableSource imports a package that does not exist, so go reports
// "[setup failed]" before building anything.
const unloadableSource = `package probe

import "probe/missing"

func Days(sec int) int { return missing.Days }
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
		workDir string
		want    mutator.Status
		// noVerdict says the run reached no verdict, which is logged; a build
		// failure is the compiler's verdict on the mutant and is not.
		noVerdict bool
	}{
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
		{
			name:  "a panic off the test goroutine KILLS",
			files: map[string]string{"probe.go": daysMutant, "probe_test.go": panicOffTestGoroutine},
			want:  mutator.Killed,
		},
		{
			name:  "a test that exits 1 KILLS",
			files: map[string]string{"probe.go": daysMutant, "probe_test.go": exitingTest},
			want:  mutator.Killed,
		},
		{
			name:  "passing tests LIVE",
			files: map[string]string{"probe.go": originalSource, "probe_test.go": probeTest},
			want:  mutator.Lived,
		},
		{
			name:      "a package go cannot load is NOT VIABLE",
			files:     map[string]string{"probe.go": unloadableSource, "probe_test.go": probeTest},
			want:      mutator.NotViable,
			noVerdict: true,
		},
		{
			// go exits 1 with "go: creating work dir" and runs nothing.
			name:      "go failing before any test runs is NOT VIABLE",
			files:     map[string]string{"probe.go": daysMutant, "probe_test.go": probeTest},
			workDir:   filepath.Join(t.TempDir(), "missing"),
			want:      mutator.NotViable,
			noVerdict: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			logged := &bytes.Buffer{}
			log.Init(logged, logged)
			defer log.Reset()
			if got := runRealGoTest(t, tc.files, tc.workDir); got != tc.want {
				t.Errorf("got %s, want %s", got, tc.want)
			}
			if got := strings.Contains(logged.String(), "reached no verdict"); got != tc.noVerdict {
				t.Errorf("logged no verdict: %v, want %v\n%s", got, tc.noVerdict, logged.String())
			}
		})
	}
}

func runRealGoTest(t *testing.T, files map[string]string, workDir string) mutator.Status {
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

	wdDealer := &dealerStub{fnGet: func(string) (string, error) { return dir, nil }, workDir: workDir}
	mod := gomodule.GoModule{Name: "probe", Root: dir, CallingDir: "."}
	mjd := engine.NewExecutorDealer(mod, wdDealer, time.Second)
	mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ArithmeticBase, pkg: "probe"}

	outCh := make(chan mutator.Mutator, 1)
	wg := sync.WaitGroup{}
	wg.Add(1)
	mjd.NewExecutor(mut, outCh, &wg).Start(&workerpool.Worker{Name: "verdict", ID: 1})
	wg.Wait()

	return (<-outCh).Status()
}
