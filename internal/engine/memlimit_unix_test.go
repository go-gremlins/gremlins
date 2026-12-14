//go:build unix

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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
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

// TestTestMemoryLimit runs the real go test over testdata/memlimit, whose test
// keeps 800 MiB resident for two seconds. Under a 400 MiB limit, which the
// toolchain stays under, the test binary is ended and the mutant is ERRORED;
// under 4 GiB the test passes and it LIVED.
//
// It is not parallel: it sets the global configuration.
func TestTestMemoryLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go toolchain")
	}
	modRoot, err := filepath.Abs("testdata/memlimit")
	if err != nil {
		t.Fatal(err)
	}
	// A cached pass would come back without running the test at all.
	t.Setenv("GOFLAGS", "-count=1")
	// Compile up front: a cold build cache can use more than the limit.
	// #nosec G204 - fixed arguments
	build := exec.Command("go", "test", "-c", "-o", filepath.Join(t.TempDir(), "hog.test"), "./hog")
	build.Dir = modRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	mod := gomodule.GoModule{Name: "memlimit", Root: modRoot, CallingDir: "."}
	testCases := []struct {
		limit string
		want  mutator.Status
	}{
		{limit: "400M", want: mutator.Errored},
		{limit: "4G", want: mutator.Lived},
	}
	for _, tc := range testCases {
		t.Run(tc.limit, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashTestMemoryLimitKey: tc.limit})
			defer viperReset()
			started := filepath.Join(t.TempDir(), "started")
			t.Setenv("HOG_STARTED", started)
			out := &bytes.Buffer{}
			log.Init(io.Discard, out)
			defer log.Reset()
			wdDealer := &dealerStub{t: t, fnGet: func(_ string) (string, error) { return modRoot, nil }}
			dealer := engine.NewExecutorDealer(t.Context(), mod, wdDealer, 10*time.Second)
			mut := &mutantStub{status: mutator.Runnable, mutType: mutator.ArithmeticBase, pkg: "memlimit/hog"}

			outCh := make(chan mutator.Mutator, 1)
			wg := &sync.WaitGroup{}
			wg.Add(1)
			dealer.NewExecutor(mut, outCh, wg).Start(&workerpool.Worker{Name: "memlimit", ID: 1})
			wg.Wait()

			if got := mut.Status(); got != tc.want {
				t.Errorf("under --test-memory-limit=%s the mutant is %s, want %s\n%s", tc.limit, got, tc.want, out.String())
			}
			said := strings.Count(out.String(), "--test-memory-limit")
			if want := map[bool]int{true: 1, false: 0}[tc.want == mutator.Errored]; said != want {
				t.Errorf("named the limit %d times, want %d:\n%s", said, want, out.String())
			}
			if tc.want == mutator.Errored {
				assertMiB(t, out.String())
				if o := mut.Outcome(); o.Reason != mutator.ReasonMemoryLimit || !strings.Contains(o.Detail, "MiB") {
					t.Errorf("want the memory limit as the reason, got %+v", o)
				}
			}
			if _, err := os.Stat(started); err != nil {
				t.Errorf("the test binary never started, so the limit ended the toolchain: %v\n%s", err, out.String())
			}
		})
	}
}

// assertMiB checks the figures, in MiB, of the message that ends a run over
// its 400 MiB limit: at least the limit, though not absurdly more. A run that
// went less than 1 MiB over still reads 400, since the figure is truncated.
func assertMiB(t *testing.T, out string) {
	t.Helper()
	m := regexp.MustCompile(`it used (\d+) MiB of (\d+) MiB`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no MiB figures in:\n%s", out)
	}
	used, _ := strconv.ParseUint(m[1], 10, 64)
	if limit := m[2]; limit != "400" || used < 400 || used >= 1<<20 {
		t.Errorf("it used %d MiB of %s MiB, want at least 400 MiB of 400 MiB, under 1 TiB", used, limit)
	}
}
