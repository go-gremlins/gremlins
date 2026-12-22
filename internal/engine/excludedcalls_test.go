/*
 * Copyright 2022 The Gremlins Authors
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
	"context"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/exclusion"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// callZoo holds a call of every shape. A line's `// excluded:` marker names the
// function its ARITHMETIC_BASE mutants are excluded for; the other lines' stay.
// Subtracting strings does not compile, so "m" + s has no mutant to exclude.
const callZoo = `package calls

import (
	"fmt"
	. "log"
	"log/slog"
	alias "log/slog"
)

type app struct {
	*slog.Logger
	logf func(string, ...any)
}

type tracer interface{ Trace(n int) }

type box[T any] struct{}

func (box[T]) Put(n int) {}

var debugf = func(n int) {}

func dump[T any](n T) {}

func Trace(n int) {}

func plain(n int) int { return n }

func Calls(a, b int, l *slog.Logger, x app, s string, t tracer, u interface{ Trace(n int) }) error {
	slog.Info("m", "n", a+b)              // excluded: log/slog.Info
	alias.Info("m", "n", a+b)             // excluded: log/slog.Info
	Println(a + b)                        // excluded: log.Println
	Default().Println(a + b)              // excluded: log.Logger.Println
	l.Info("m", "n", a+b)                 // excluded: log/slog.Logger.Info
	x.Info("m", "n", a+b)                 // excluded: log/slog.Logger.Info
	l.With("n", a+b).Info("m")            // excluded: log/slog.Logger.With
	slog.Info("m", "n", plain(a+b))       // excluded: log/slog.Info
	plain(func() int { Print(a + b); return 0 }()) // excluded: log.Print
	fmt.Printf("%d", a+b)                 // excluded: fmt.Printf
	t.Trace(a + b)                        // excluded: example.com/calls.tracer.Trace
	debugf(a + b)                         // excluded: example.com/calls.debugf
	dump(a + b)                           // excluded: example.com/calls.dump
	dump[int](a + b)                      // excluded: example.com/calls.dump
	box[int]{}.Put(a + b)                 // excluded: example.com/calls.box.Put
	Trace(a + b)                          // excluded: example.com/calls.Trace
	defer Print(a + b)                    // excluded: log.Print
	Print(func() int { Print(a + b); return 0 }()) // excluded: log.Print
	Print(func(n int) int { return n }(a + b))     // excluded: log.Print
	Print("m" + s)

	func(n int) *slog.Logger { return l }(a + b).Info("m")
	x.logf("%d", a+b)
	u.Trace(a + b)
	Print(func() int { return a + b }())
	Print(plain(func() int { return plain(a + b) }()))
	local := Printf
	local("%d", a+b)
	_ = slog.Level(a + b)
	_ = append([]int{}, a+b)
	_ = fmt.Sprint(a + b)
	if a+b > 0 {
		Print("m")
	}

	return fmt.Errorf("%d", plain(a+b))
}
`

// excludingRun runs the engine dry over a module holding src with the patterns
// of --exclude-calls, and returns the mutants and what it logged as warnings.
func excludingRun(t *testing.T, src, patterns string, codeData engine.CodeData) ([]mutator.Mutator, string) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.com/calls\n\ngo 1.24\n")
	writeFile(t, dir, "calls.go", src)
	viperSet(map[string]any{
		configuration.UnleashDryRunKey:                             true,
		configuration.UnleashExcludeCalls:                          []string{patterns},
		configuration.MutantTypeEnabledKey(mutator.ArithmeticBase): true,
	})
	defer viperReset()
	excluded, err := exclusion.NewCalls()
	if err != nil {
		t.Fatal(err)
	}
	codeData.ExcludedCalls = excluded
	logged := &bytes.Buffer{}
	log.Init(io.Discard, logged)
	defer log.Reset()

	mod := gomodule.GoModule{Name: "example.com/calls", Root: dir, CallingDir: "."}
	mut := engine.New(mod, codeData, newJobDealerStub(t))

	return mut.Run(context.Background()).Mutants, logged.String()
}

func TestExcludeCallsSkipsTheMutantsInsideTheCalls(t *testing.T) {
	want := map[int]string{}
	for i, line := range strings.Split(callZoo, "\n") {
		if !strings.Contains(line, "a+b") && !strings.Contains(line, "a + b") {
			continue
		}
		_, fn, _ := strings.Cut(line, "// excluded: ")
		want[i+1] = fn
	}

	patterns := "log.*, log/slog.*,fmt.Print*,example.com/calls.d*,example.com/calls.tracer.Trace," +
		"example.com/calls.box.*,example.com/calls.Trace"
	mutants, logged := excludingRun(t, callZoo, patterns, engine.CodeData{})

	got := map[int]string{}
	for _, m := range mutants {
		if m.Type() != mutator.ArithmeticBase {
			continue
		}
		got[m.Position().Line] = m.Outcome().Detail
		excluded := m.Outcome().Reason == mutator.ReasonExcludedCall
		if excluded != (m.Status() == mutator.Skipped) || excluded != (m.Outcome().Detail != "") {
			t.Errorf("%s: got %s with %+v", m.ID(), m.Status(), m.Outcome())
		}
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("excluded functions by line (-want +got):\n%s", d)
	}
	if logged != "" {
		t.Errorf("want no warning, got %q", logged)
	}
}

const oneCall = "package calls\n\nimport \"log/slog\"\n\nfunc F(a, b int) {\n\tslog.Info(\"m\", \"n\", a+b)%s\n}\n"

// The directive's note says more than the pattern, and a line outside the diff
// is not worth loading types for.
func TestExcludeCallsYieldsToTheDirectiveAndTheDiff(t *testing.T) {
	outside := engine.CodeData{Diff: diff.Diff{"calls.go": {{StartLine: 1, EndLine: 1}}}}
	testCases := map[string]struct {
		codeData engine.CodeData
		comment  string
		want     mutator.Outcome
	}{
		"neither":   {want: mutator.Outcome{Reason: mutator.ReasonExcludedCall, Detail: "log/slog.Info"}},
		"directive": {comment: " //nomutant:all why", want: mutator.Outcome{Reason: mutator.ReasonSuppressed, Detail: "why"}},
		"diff":      {codeData: outside, want: mutator.Outcome{Reason: mutator.ReasonNotInDiff}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			mutants, _ := excludingRun(t, fmt.Sprintf(oneCall, tc.comment), "log/slog.*", tc.codeData)

			if len(mutants) != 1 || mutants[0].Status() != mutator.Skipped || mutants[0].Outcome() != tc.want {
				t.Errorf("want one mutant SKIPPED with %+v, got %s", tc.want, describe(mutants))
			}
		})
	}
}

// A pattern with a package's name in place of its import path excludes nothing.
func TestExcludeCallsWarnsOfAPatternThatMissesTheImportPath(t *testing.T) {
	const warning = "exclude-calls: slog.* does not match log/slog.Info: name the package by its import path, log/slog"
	testCases := map[string]struct {
		patterns string
		want     bool
	}{
		"by name":          {patterns: "slog.*", want: true},
		"beside a match":   {patterns: "slog.*,log/slog.*", want: true},
		"by import path":   {patterns: "log/slog.*"},
		"of another thing": {patterns: "zap.*"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			_, logged := excludingRun(t, fmt.Sprintf(oneCall, ""), tc.patterns, engine.CodeData{})

			if got := strings.Contains(logged, warning); got != tc.want || !tc.want && logged != "" {
				t.Errorf("want the warning: %t, got %q", tc.want, logged)
			}
		})
	}
}

// Without types no call can be told from another, so its mutants are tested.
func TestExcludeCallsWarnsWhenThePackageDoesNotTypeCheck(t *testing.T) {
	src := fmt.Sprintf(oneCall, "\n\tundefined()")
	mutants, logged := excludingRun(t, src, "log/slog.*", engine.CodeData{})

	if len(mutants) != 1 || mutants[0].Status() == mutator.Skipped {
		t.Errorf("want the mutant kept, got %s", describe(mutants))
	}
	if strings.Count(logged, "exclude-calls has no effect in ") != 1 {
		t.Errorf("want one warning, got %q", logged)
	}
}
