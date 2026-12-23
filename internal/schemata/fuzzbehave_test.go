//go:build !gremlins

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

package schemata_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// fuzzCall is a function the fuzz target calls and the mutants it can reach.
type fuzzCall struct {
	name    string // "fixture.Function[type arguments]"
	index   int    // in the worker's list
	h       *harness
	mutants []harnessMutant
}

// hash is the selector's value for c. It depends on nothing but the name, so
// a committed input keeps its function when a fixture is added.
func (c *fuzzCall) hash() uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(c.name))

	return h.Sum32()
}

// FuzzSchemaMatchesPlain calls one function of the fixtures with random values
// in the original, in the schema with no mutant on, and under each mutant the
// function reaches, in the schema and in its plain build. The schema must
// return the same values, or panic too, having called the same operands.
//
// sel picks the function whose hash is the next one. The values become its
// arguments, each wrapped to its parameter's type.
//
// Without -fuzz, only Linux runs the seeds: they start a process per mutant,
// which takes minutes on Windows, and TestSchemaMatchesPlain runs every mutant on
// each system. The inputs under testdata/fuzz run everywhere.
func FuzzSchemaMatchesPlain(f *testing.F) {
	skipBuilds(f)
	calls := fuzzCalls(f)
	nan, inf := math.NaN(), math.Inf(1)
	seeded := calls
	if fuzz := flag.Lookup("test.fuzz"); runtime.GOOS != "linux" && (fuzz == nil || fuzz.Value.String() == "") {
		seeded = nil
	}
	for _, c := range seeded {
		sel := c.hash()
		f.Add(sel, int64(1), int64(2), uint64(3), uint64(1), 1.5, 2.0, "a", "b", false, true)
		f.Add(sel, int64(1), int64(0), uint64(2), uint64(1), 1.0, 0.5, "b", "a", false, false)
		f.Add(sel, int64(5), int64(5), uint64(5), uint64(5), 2.5, 2.5, "a", "a", true, true)
		// Zero divisors, -0 and nil.
		f.Add(sel, int64(0), int64(0), uint64(0), uint64(0), 0.0, math.Copysign(0, -1), "", "", true, false)
		f.Add(sel, int64(7), int64(0), uint64(7), uint64(0), math.Copysign(0, -1), 0.0, "", "x", false, true)
		// Overflow, MinInt / -1 among them, in the widest types and in int8.
		f.Add(sel, int64(math.MinInt64), int64(-1), uint64(math.MaxUint64), uint64(1), math.MaxFloat64, -1.0, "\xff", "é", false, false)
		f.Add(sel, int64(math.MinInt8), int64(-1), uint64(math.MaxUint8), uint64(2), math.SmallestNonzeroFloat64, 3.0, "a", "", false, true)
		// Shift counts below 0, and at and past the width.
		f.Add(sel, int64(-5), int64(-1), uint64(12), uint64(10), -2.5, 4.0, "k", "kk", true, true)
		f.Add(sel, int64(3), int64(63), uint64(64), uint64(63), 0.1, 0.2, "k", "k", false, false)
		f.Add(sel, int64(1), int64(8), uint64(1), uint64(64), 1e300, 1e-300, "z", "a", true, false)
		f.Add(sel, int64(9), int64(4), uint64(9), uint64(4), nan, 1.0, "9", "10", false, true)
		f.Add(sel, int64(2), int64(1), uint64(3), uint64(2), inf, -inf, "\n", " ", false, false)
	}
	f.Fuzz(func(t *testing.T, sel uint32, i1, i2 int64, u1, u2 uint64, f1, f2 float64, s1, s2 string, b1, b2 bool) {
		k, found := slices.BinarySearchFunc(calls, sel, func(c *fuzzCall, sel uint32) int {
			return int(int64(c.hash()) - int64(sel))
		})
		if !found {
			k %= len(calls)
		}
		calls[k].check(t, fmt.Sprintf("%d %d %d %d %g %g %+q %+q %t %t", i1, i2, u1, u2, f1, f2, s1, s2, b1, b2))
	})
}

// fuzzCalls returns the fixtures' functions that reach a mutant, sorted by hash,
// and requires each mutator with a form to be reached by one.
func fuzzCalls(f *testing.F) []*fuzzCall {
	f.Helper()
	var calls []*fuzzCall
	reached := map[mutator.Type]bool{}
	for _, fx := range fixtures {
		h := harnessOf(f, fx)
		for i, hc := range h.Calls {
			c := &fuzzCall{name: fx.name + "." + hc.Name, index: i, h: h}
			for _, m := range h.Mutants {
				if slices.Contains(hc.Reaches, m.Function) {
					c.mutants = append(c.mutants, m)
					reached[m.Type] = true
				}
			}
			if len(c.mutants) > 0 {
				calls = append(calls, c)
			}
		}
	}
	for _, mt := range mutator.Types {
		if _, ok := perMutantOnly[mt]; !ok && !reached[mt] {
			f.Fatalf("no function the fuzz target can call has a %s mutant: give a fixture one with parameters", mt)
		}
	}
	slices.SortFunc(calls, func(a, b *fuzzCall) int { return int(int64(a.hash()) - int64(b.hash())) })
	for i := range calls[1:] {
		if calls[i].hash() == calls[i+1].hash() {
			f.Fatalf("%s and %s have the same hash: rename one", calls[i].name, calls[i+1].name)
		}
	}

	return calls
}

// check calls c with vals in every build and compares what they do.
func (c *fuzzCall) check(t *testing.T, vals string) {
	t.Helper()
	line := fmt.Sprintf("%d %s\n", c.index, vals)
	const quick, patient = 2 * time.Second, 30 * time.Second

	// Together, so that the compared results come from the same moment.
	asks := []workerKey{{bin: c.h.Original}, {bin: c.h.Schema}}
	for _, m := range c.mutants {
		asks = append(asks, workerKey{bin: m.Plain}, workerKey{bin: c.h.Schema, id: m.ID})
	}
	got := workers.askAll(t, asks, line, quick)
	original := got[0]
	if original.text == hung {
		original = workers.ask(t, asks[0], line, patient)
	}
	if original.text == hung {
		t.Fatalf("%s(%s) does not end: a fixture's functions must", c.name, vals)
	}
	if again := workers.ask(t, asks[0], line, patient); again.text != original.text {
		t.Fatalf("%s(%s) is not deterministic:\n%s\nand then\n%s", c.name, vals, original.text, again.text)
	}
	compare := func(name string, plain, schema workerKey, want, got answer) {
		// Only one that ran out of time may just be slow.
		if want.text != got.text && (want.text == hung || got.text == hung) {
			want, got = workers.ask(t, plain, line, patient), workers.ask(t, schema, line, patient)
		}
		if got.text != want.text {
			t.Errorf("%s(%s) with %s: the schema did\n%s\nthe plain source\n%s", c.name, vals, name, got.text, want.text)
		}
		switch {
		case schema.id == 0 && got.reached:
			t.Errorf("%s(%s): the schema without a mutant reported a site reached", c.name, vals)
		case schema.id != 0 && !got.differs && got.text != original.text:
			t.Errorf("%s(%s) with %s: the mutant changed the result without reporting a difference at its site", c.name, vals, name)
		}
	}
	compare("no mutant", asks[0], asks[1], original, got[1])
	for i, m := range c.mutants {
		k := 2 + 2*i
		compare(m.String(), asks[k], asks[k+1], got[k], got[k+1])
	}
}

// workerKey is a fixture binary and the mutant to switch on in it.
type workerKey struct {
	bin string
	id  int
}

// answer is what a call did, and whether the process ever reached its mutant
// and reported a difference there.
type answer struct {
	text    string
	reached bool
	differs bool
}

// hung is the answer of a call that did not end in time, or in memory.
const hung = "hung"

// maxWorkers bounds the processes kept running between inputs.
const maxWorkers = 100

// workerPool keeps a process per binary and mutant, which answers one call per
// line, and starts it again after a call that ended it.
type workerPool struct {
	mu   sync.Mutex
	live map[workerKey]*worker
	// clock orders the workers by last use.
	clock int
}

var workers = &workerPool{live: map[workerKey]*worker{}}

type worker struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	err    *bytes.Buffer
	reach  string
	used   int
	cancel context.CancelFunc
}

// askAll asks every one of keys at once.
func (p *workerPool) askAll(t *testing.T, keys []workerKey, line string, wait time.Duration) []answer {
	t.Helper()
	out := make([]answer, len(keys))
	errs := make([]error, len(keys))
	var wg sync.WaitGroup
	for i, k := range keys {
		wg.Go(func() { out[i], errs[i] = p.call(k, line, wait) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}

	return out
}

func (p *workerPool) ask(t *testing.T, k workerKey, line string, wait time.Duration) answer {
	t.Helper()

	return p.askAll(t, []workerKey{k}, line, wait)[0]
}

// call sends line to k's worker and returns what it did: its answer, or how the
// process ended, or hung after wait.
func (p *workerPool) call(k workerKey, line string, wait time.Duration) (answer, error) {
	w, err := p.take(k)
	if err != nil {
		return answer{}, err
	}
	timer := time.AfterFunc(wait, w.cancel)
	// A process that has died answers nothing, which the read reports.
	_, _ = io.WriteString(w.in, line)
	text, err := w.out.ReadString('\n')
	inTime := timer.Stop()
	info, statErr := os.Stat(w.reach) //nolint:gosec // G703: under the harness's own directory
	a := answer{reached: statErr == nil, differs: statErr == nil && info.Size() > 0}
	if err == nil && inTime {
		if a.text, err = strconv.Unquote(strings.TrimSuffix(text, "\n")); err != nil {
			return a, fmt.Errorf("%s answered %q: %w", k.bin, text, err)
		}
		p.put(k, w)
		a.text = string(anyPanic([]byte(a.text)))

		return a, nil
	}
	w.end()
	// How far a call without end gets before its memory is too much is chance.
	if !inTime || w.cmd.ProcessState.ExitCode() == memoryExit {
		a.text = hung

		return a, nil
	}
	a.text = fmt.Sprintf("exit code %d: %s", w.cmd.ProcessState.ExitCode(), anyPanic([]byte(fatalLine(w.err.String()))))

	return a, nil
}

// fatalLine is the line of a dead process's output that says why it died: the
// rest, a stack, differs between two builds.
func fatalLine(out string) string {
	for _, prefix := range []string{"fatal error: ", "panic: "} {
		for l := range strings.Lines(out) {
			if strings.HasPrefix(l, prefix) {
				return strings.TrimSpace(l)
			}
		}
	}

	return out
}

// take returns k's worker, no longer in the pool, started if need be.
func (p *workerPool) take(k workerKey) (*worker, error) {
	p.mu.Lock()
	w := p.live[k]
	delete(p.live, k)
	p.mu.Unlock()
	if w != nil {
		return w, nil
	}
	reach, err := os.CreateTemp(os.Getenv(harnessDirEnv), "reached")
	if err != nil {
		return nil, err
	}
	// Only the name was wanted: the schema creates the file.
	_ = reach.Close()
	if err := os.Remove(reach.Name()); err != nil { //nolint:gosec // G703: under the harness's own directory
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	w = &worker{err: &bytes.Buffer{}, reach: reach.Name(), cancel: cancel}
	w.cmd = exec.CommandContext(ctx, k.bin, "-test.run=^TestWorker$", "-test.timeout=0") //nolint:gosec // G204: a binary the harness built
	w.cmd.Dir = filepath.Dir(k.bin)
	w.cmd.Env = append(withoutMutant(), "GREMLINS_WORKER=1", "GOMAXPROCS=1", "GOTRACEBACK=none",
		"GREMLINS_MUTANT="+strconv.Itoa(k.id), "GREMLINS_REACHED="+w.reach)
	w.cmd.Stderr = w.err
	out, err := w.cmd.StdoutPipe()
	if err == nil {
		w.in, err = w.cmd.StdinPipe()
	}
	if err == nil {
		err = w.cmd.Start()
	}
	if err != nil {
		cancel()

		return nil, err
	}
	w.out = bufio.NewReader(out)

	return w, nil
}

// put returns k's worker to the pool, and ends the one unused for longest when
// there are too many.
func (p *workerPool) put(k workerKey, w *worker) {
	p.mu.Lock()
	p.clock++
	w.used = p.clock
	p.live[k] = w
	var oldest *worker
	if len(p.live) > maxWorkers {
		var key workerKey
		for k, w := range p.live {
			if oldest == nil || w.used < oldest.used {
				key, oldest = k, w
			}
		}
		delete(p.live, key)
	}
	p.mu.Unlock()
	if oldest != nil {
		oldest.end()
	}
}

// close ends every worker.
func (p *workerPool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, w := range p.live {
		w.end()
		delete(p.live, k)
	}
}

// end stops w's process, if it still runs, and waits for it. One that is dying
// from a crash is given the time to say why.
func (w *worker) end() {
	_ = w.in.Close()
	timer := time.AfterFunc(5*time.Second, w.cancel)
	_ = w.cmd.Wait()
	timer.Stop()
	w.cancel()
	_ = os.Remove(w.reach)
}
