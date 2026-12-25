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

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine/workdir"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// archiveEntry is one entry of a package archive.
func archiveEntry(name, data string) string {
	if len(data)%2 != 0 {
		data += "\n"

		return fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n%s", name, 0, 0, 0, 0o644, len(data)-1, data)
	}

	return fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n%s", name, 0, 0, 0, 0o644, len(data), data)
}

// goObject is a compiled package's object with the build ID, fingerprint and
// code given.
func goObject(buildID, fingerprint, code string) string {
	return "go object linux amd64 go1.27\nbuild id \"" + buildID + "\"\n\n!\n\x00go120ld" + fingerprint + code
}

func testArchive(buildID, export, fingerprint, code string) string {
	return archiveMagic + archiveEntry(exportEntry, export) + archiveEntry("_go_.o", goObject(buildID, fingerprint, code))
}

func TestArchiveCodeReadsOnlyTheCode(t *testing.T) {
	base := testArchive("id1", "export", "01234567", "code")
	testCases := map[string]struct {
		archive string
		same    bool
	}{
		"another build ID, export data and fingerprint": {archive: testArchive("another", "odd export", "76543210", "code"), same: true},
		"other code":                {archive: testArchive("id1", "export", "01234567", "edoc")},
		"the first byte of code":    {archive: testArchive("id1", "export", "01234567", "Code")},
		"longer code":               {archive: testArchive("id1", "export", "01234567", "code!")},
		"another object":            {archive: base + archiveEntry("asm.o", goObject("id1", "01234567", "asm"))},
		"an empty entry at the end": {archive: base + archiveEntry("c.o", "")},
		"an object of another tool": {archive: base + archiveEntry("c.o", "\x7fELF")},
	}
	want, err := archiveCode([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got, err := archiveCode([]byte(tc.archive))
			if err != nil {
				t.Fatal(err)
			}
			if (got == want) != tc.same {
				t.Errorf("same code: %t, want %t", got == want, tc.same)
			}
		})
	}
	// The entries after an odd-sized one are read too.
	odd := archiveMagic + archiveEntry(exportEntry, "odd")
	a, errA := archiveCode([]byte(odd + archiveEntry("_go_.o", goObject("i", "01234567", "a"))))
	b, errB := archiveCode([]byte(odd + archiveEntry("_go_.o", goObject("i", "01234567", "b"))))
	if errA != nil || errB != nil || a == b {
		t.Errorf("after an odd entry: %v, %v, same code: %t", errA, errB, a == b)
	}
}

func TestArchiveCodeRefusesWhatItCannotRead(t *testing.T) {
	header := archiveEntry("_go_.o", "")
	testCases := map[string]string{
		"nothing":                   "",
		"another file":              "\x7fELF" + archiveEntry("_go_.o", goObject("i", "01234567", "c")),
		"no entries":                archiveMagic,
		"no object":                 archiveMagic + archiveEntry(exportEntry, "export"),
		"a cut header":              testArchive("i", "e", "01234567", "code") + header[:entryHeaderSize-1],
		"a cut entry":               archiveMagic + archiveEntry("_go_.o", goObject("i", "01234567", "code"))[:100],
		"a size that is no number":  archiveMagic + strings.Replace(header, "0         `", "x         `", 1),
		"a negative size":           archiveMagic + strings.Replace(header, "0         `", "-1        `", 1),
		"an object without a magic": archiveMagic + archiveEntry("_go_.o", "go object linux amd64\n\n!\nsomething else here"),
		"an object cut short":       archiveMagic + archiveEntry("_go_.o", goObject("i", "0123456", "")),
		"an object of an old Go":    archiveMagic + archiveEntry("_go_.o", strings.Replace(goObject("i", "01234567", "c"), "\x00go120ld", "\x00\x00go19ld", 1)),
		"an object without its end": archiveMagic + archiveEntry("_go_.o", "go object linux amd64"),
	}
	for name, archive := range testCases {
		t.Run(name, func(t *testing.T) {
			if _, err := archiveCode([]byte(archive)); !errors.Is(err, errUnknownArchive) {
				t.Errorf("got %v, want %v", err, errUnknownArchive)
			}
		})
	}
	// The shortest object there is holds no code, and is still one.
	if _, err := archiveCode([]byte(archiveMagic + archiveEntry("_go_.o", goObject("i", "01234567", "")))); err != nil {
		t.Errorf("an empty object: %v", err)
	}
}

func TestCompiledInPlace(t *testing.T) {
	testCases := map[string]struct {
		src  string
		want bool
	}{
		"a function":                   {src: "func f(a, b int) int { return a + b }", want: true},
		"a method":                     {src: "type T int\n\nfunc (t *T) f(a, b int) int { return a + b }", want: true},
		"a closure in a function":      {src: "func f(a, b int) func() int { return func() int { return a + b } }", want: true},
		"after a function with none":   {src: "func g()\n\nfunc f(a, b int) int { return a + b }", want: true},
		"a generic function":           {src: "func f[T int](a, b T) T { return a + b }"},
		"a method of a generic type":   {src: "func (t *T[A]) f(a, b int) int { return a + b }"},
		"a method of a generic pair":   {src: "func (t T[A, B]) f(a, b int) int { return a + b }"},
		"a package-level constant":     {src: "const c = 1 + 2"},
		"a package-level variable":     {src: "var a, b int\n\nvar v = a + b"},
		"the signature of a function":  {src: "func f(a [1 + 2]int) {}"},
		"between functions' own lines": {src: "func g() {}\n\nvar v = len(\"a\") + len(\"b\")\n\nfunc f() {}"},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			src := []byte("package p\n\n" + tc.src + "\n")
			m := mutantAt(t, src, mutator.ArithmeticBase, bytes.IndexByte(src, '+'))
			if got := m.compiledInPlace(); got != tc.want {
				t.Errorf("compiledInPlace() = %t, want %t", got, tc.want)
			}
		})
	}
}

// fakeCompiler stands for go list -export: it writes an archive whose code is
// what code says for the source it is given, and prints its path.
type fakeCompiler struct {
	code func(src string) string
	err  string
	// ignoresOverlay has it name the original's archive for every compile.
	ignoresOverlay bool
	cmds           []*exec.Cmd
	mu             sync.Mutex
}

const fakeCompilerEnv = "GREMLINS_FAKE_COMPILER"

func TestFakeCompiler(_ *testing.T) {
	if v, ok := os.LookupEnv(fakeCompilerEnv); ok {
		out, isPath := strings.CutPrefix(v, "ok:")
		if !isPath {
			_, _ = fmt.Fprint(os.Stderr, v)
			os.Exit(1)
		}
		_, _ = fmt.Fprintln(os.Stderr, "go: downloading something")
		_, _ = fmt.Fprintln(os.Stdout, out)
		os.Exit(0)
	}
}

func (f *fakeCompiler) execContext(t *testing.T, original string) execContext {
	t.Helper()
	dir := t.TempDir()

	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		f.mu.Lock()
		defer f.mu.Unlock()
		src := original
		if i := slices.Index(args, "-overlay"); i >= 0 {
			src = overlaid(t, args[i+1])
		}
		archive := filepath.Join(dir, fmt.Sprint(len(f.cmds)))
		if f.ignoresOverlay {
			archive = filepath.Join(dir, "original")
		}
		if err := os.WriteFile(archive, []byte(testArchive(archive, src, "01234567", f.code(src))), 0o600); err != nil {
			t.Error(err)
		}
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFakeCompiler$") //nolint:gosec // the test binary itself
		result := "ok:" + archive
		if f.err != "" {
			result = f.err
		}
		cmd.Env = []string{fakeCompilerEnv + "=" + result, "GORACE=atexit_sleep_ms=0"}
		f.cmds = append(f.cmds, &exec.Cmd{Path: name, Args: args})

		return cmd
	}
}

// overlaid is the content of the one file an overlay replaces.
func overlaid(t *testing.T, overlay string) string {
	t.Helper()
	data, err := os.ReadFile(overlay) //nolint:gosec // G304: the overlay under test
	if err != nil {
		t.Error(err)
	}
	var o struct{ Replace map[string]string }
	if err := json.Unmarshal(data, &o); err != nil || len(o.Replace) != 1 {
		t.Errorf("overlay %s: %v", data, err)
	}
	for _, with := range o.Replace {
		src, err := os.ReadFile(with) //nolint:gosec // G304: the mutated file under test
		if err != nil {
			t.Error(err)
		}

		return string(src)
	}

	return ""
}

const equivalenceSrc = "package a\n\nfunc F(a, b int) bool { return a > b }\n"

// newTestEquivalence is a check run by the fake compiler, and a mutant of a.go
// in its module.
func newTestEquivalence(t *testing.T, fake *fakeCompiler) (*equivalence, *TokenMutator) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte(equivalenceSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	m := schemaTestMutant(t)
	m.SetWorkdir(root)
	e := newEquivalence(MutantExecutorDealer{
		execContext:      fake.execContext(t, equivalenceSrc),
		mod:              gomodule.GoModule{Name: "example.com", Root: root},
		wdDealer:         workdir.NewCachedDealer(t.TempDir()),
		buildTags:        "one,two",
		compileAllowance: time.Minute,
	})

	return e, m
}

func TestEquivalenceComparesTheCode(t *testing.T) {
	for name, tc := range map[string]struct {
		code func(string) string
		want bool
	}{
		"the same code":  {code: func(string) string { return "code" }, want: true},
		"different code": {code: func(src string) string { return src }},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeCompiler{code: tc.code}
			e, m := newTestEquivalence(t, fake)
			if got := e.proves(t.Context(), m); got != tc.want {
				t.Errorf("proves() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestEquivalenceCompilesTheOriginalOnce(t *testing.T) {
	var compiled []string
	fake := &fakeCompiler{code: func(src string) string {
		compiled = append(compiled, src)

		return "code"
	}}
	e, m := newTestEquivalence(t, fake)
	e.proves(t.Context(), m)
	e.proves(t.Context(), m)

	mutated := strings.Replace(equivalenceSrc, ">", ">=", 1)
	if want := []string{equivalenceSrc, mutated, mutated}; !slices.Equal(compiled, want) {
		t.Errorf("compiled %q, want %q", compiled, want)
	}
	want := []string{"list", "-export", "-f", "{{.Export}}", "-coverpkg=", "-cover=false", "-tags", "one,two", "example.com/a"}
	if got := fake.cmds[0]; got.Path != "go" || !slices.Equal(got.Args, want) {
		t.Errorf("ran %s %q, want go %q", got.Path, got.Args, want)
	}
	if left, err := os.ReadDir(e.workDir); err != nil || len(left) != 0 {
		t.Errorf("the check left %v (%v)", left, err)
	}
}

func TestEquivalenceTriesAFailedOriginalAgain(t *testing.T) {
	var logged bytes.Buffer
	log.Init(&logged, &logged)
	defer log.Reset()
	fake := &fakeCompiler{code: func(string) string { return "code" }, err: "busy"}
	e, m := newTestEquivalence(t, fake)
	for range maxOriginalFailures - 1 {
		if e.proves(t.Context(), m) {
			t.Error("a check that failed proved the mutant equivalent")
		}
	}
	fake.err = ""
	if !e.proves(t.Context(), m) {
		t.Errorf("%d failed compiles turned the check off:\n%s", maxOriginalFailures-1, logged.String())
	}
}

func TestEquivalenceGivesUpOnAnOriginalThatKeepsFailing(t *testing.T) {
	var logged bytes.Buffer
	log.Init(&logged, &logged)
	defer log.Reset()
	fake := &fakeCompiler{code: func(string) string { return "code" }, err: "boom"}
	e, m := newTestEquivalence(t, fake)
	for range maxOriginalFailures {
		e.proves(t.Context(), m)
	}
	if strings.Contains(logged.String(), "gave up") {
		t.Errorf("gave up before %d failed compiles:\n%s", maxOriginalFailures, logged.String())
	}
	fake.err = ""
	if e.proves(t.Context(), m) {
		t.Error("a package given up on proved a mutant equivalent")
	}
	if got := len(fake.cmds); got != maxOriginalFailures {
		t.Errorf("%d compiles, want %d", got, maxOriginalFailures)
	}
	if want := "gave up after 3 failed compiles of the original: compiling example.com/a: exit status 1: boom"; !strings.Contains(logged.String(), want) {
		t.Errorf("log lacks %q:\n%s", want, logged.String())
	}
}

// An error of any step proves nothing, and the log says why.
func TestEquivalenceThatFailsProvesNothing(t *testing.T) {
	same := func(string) string { return "code" }
	testCases := map[string]struct {
		spoil   func(t *testing.T, e *equivalence, m *TokenMutator, fake *fakeCompiler)
		wantLog string
	}{
		"the compiler fails": {
			spoil:   func(_ *testing.T, _ *equivalence, _ *TokenMutator, fake *fakeCompiler) { fake.err = "a.go:3: boom" },
			wantLog: "compiling example.com/a: exit status 1: a.go:3: boom",
		},
		"the overlay is not applied": {
			spoil:   func(_ *testing.T, _ *equivalence, _ *TokenMutator, fake *fakeCompiler) { fake.ignoresOverlay = true },
			wantLog: errMutantNotCompiled.Error(),
		},
		"the source is gone": {
			spoil: func(t *testing.T, _ *equivalence, m *TokenMutator, _ *fakeCompiler) {
				t.Helper()
				if err := os.Remove(filepath.Join(m.Workdir(), "a.go")); err != nil {
					t.Fatal(err)
				}
			},
			wantLog: "a.go",
		},
		"there is nowhere to write the mutant": {
			spoil: func(_ *testing.T, e *equivalence, _ *TokenMutator, _ *fakeCompiler) {
				e.workDir = filepath.Join(e.workDir, "missing")
			},
			wantLog: "missing",
		},
		"the compile has no time": {
			spoil:   func(_ *testing.T, e *equivalence, _ *TokenMutator, _ *fakeCompiler) { e.allowance = 0 },
			wantLog: "deadline exceeded",
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			log.Init(&logged, &logged)
			defer log.Reset()
			fake := &fakeCompiler{code: same}
			e, m := newTestEquivalence(t, fake)
			tc.spoil(t, e, m, fake)
			if e.proves(t.Context(), m) {
				t.Error("a check that failed proved the mutant equivalent")
			}
			got := logged.String()
			if !strings.Contains(got, "detect-equivalent: mutant at a.go:3:34 stays LIVED: ") || !strings.Contains(got, tc.wantLog) {
				t.Errorf("log lacks %q:\n%s", tc.wantLog, got)
			}
		})
	}
}

func TestEquivalenceOfACompileItCannotReadProvesNothing(t *testing.T) {
	var logged bytes.Buffer
	log.Init(&logged, &logged)
	defer log.Reset()
	for path, want := range map[string]string{
		filepath.Join(t.TempDir(), "missing"): "reading the compiled example.com/a: open ",
		os.Args[0]:                            errUnknownArchive.Error(),
	} {
		e, m := newTestEquivalence(t, &fakeCompiler{})
		e.execContext = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFakeCompiler$") //nolint:gosec // the test binary itself
			cmd.Env = []string{fakeCompilerEnv + "=ok:" + path}

			return cmd
		}
		if e.proves(t.Context(), m) || !strings.Contains(logged.String(), want) {
			t.Errorf("%s: want no proof and the log to say %q:\n%s", path, want, logged.String())
		}
	}
}

// An interrupted run says so once, not once for each mutant.
func TestEquivalenceInterruptedIsSilent(t *testing.T) {
	var logged bytes.Buffer
	log.Init(&logged, &logged)
	defer log.Reset()
	e, m := newTestEquivalence(t, &fakeCompiler{code: func(string) string { return "code" }})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e.proves(ctx, m) || logged.Len() != 0 {
		t.Errorf("want no proof and no log, got %q", logged.String())
	}
}

// opaqueMutant is a mutant the check cannot compile.
type opaqueMutant struct{ mutator.Mutator }

func TestSettle(t *testing.T) {
	fake := &fakeCompiler{code: func(string) string { return "code" }}
	e, m := newTestEquivalence(t, fake)
	constant := mutantAt(t, []byte("package a\n\nconst c = 1 + 2\n"), mutator.ArithmeticBase, 23)
	testCases := map[string]struct {
		check  *equivalence
		mutant mutator.Mutator
		status mutator.Status
		want   mutator.Status
	}{
		"a LIVED mutant with the same code":     {check: e, mutant: m, status: mutator.Lived, want: mutator.Equivalent},
		"a KILLED mutant is not checked":        {check: e, mutant: m, status: mutator.Killed, want: mutator.Killed},
		"without the flag":                      {mutant: m, status: mutator.Lived, want: mutator.Lived},
		"a mutant its package's code can't say": {check: e, mutant: constant, status: mutator.Lived, want: mutator.Lived},
		"a mutant the check can't compile":      {check: e, mutant: opaqueMutant{m}, status: mutator.Lived, want: mutator.Lived},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			ex := &mutantExecutor{runCtx: t.Context(), mutant: tc.mutant, equivalence: tc.check}
			tc.mutant.SetTestsRun([]string{"example.com/a.TestF"})
			if got := ex.settle(tc.status); got != tc.want {
				t.Errorf("settle(%s) = %s, want %s", tc.status, got, tc.want)
			}
			// The tests a mutant names are the ones to strengthen.
			if named := len(tc.mutant.TestsRun()) > 0; named == (tc.want == mutator.Equivalent) {
				t.Errorf("a mutant that is %s names %q", tc.want, tc.mutant.TestsRun())
			}
		})
	}
}

func TestDetectEquivalentTurnsTheCheckOn(t *testing.T) {
	for _, on := range []bool{false, true} {
		configuration.Set(configuration.UnleashDetectEquivalentKey, on)
		d := NewExecutorDealer(t.Context(), gomodule.GoModule{Root: "."}, workdir.NewCachedDealer(t.TempDir()), time.Second)
		// A Reset would turn every mutator off for the tests that run after this one.
		configuration.Set(configuration.UnleashDetectEquivalentKey, false)
		ex, _ := d.NewExecutor(schemaTestMutant(t), nil, nil).(*mutantExecutor)
		if got := ex.equivalence != nil; got != on {
			t.Errorf("detect-equivalent %t: check on %t", on, got)
		}
	}
}

// The mutated source keeps every line where the original has it.
func TestSwappedKeepsTheLines(t *testing.T) {
	for name, src := range map[string]string{
		"plain":            "package p\n\nfunc F(a, b int) bool {\n\n\n\n\treturn a > b }\n",
		"a line directive": "package p\n\n//line grammar.y:2\nfunc F(a, b int) bool {\n\n\n\n\treturn a > b }\n",
	} {
		t.Run(name, func(t *testing.T) { swappedKeepsTheLines(t, src) })
	}
}

func swappedKeepsTheLines(t *testing.T, src string) {
	t.Helper()
	m := mutantAt(t, []byte(src), mutator.ConditionalsBoundary, strings.IndexByte(src, '>'))
	root := t.TempDir()
	m.SetWorkdir(root)
	want := filepath.Join(root, filepath.FromSlash(fuzzSourcePath))
	if err := os.MkdirAll(filepath.Dir(want), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	name, got, err := m.swapped()
	if err != nil {
		t.Fatal(err)
	}
	if name != want || string(got) != strings.Replace(src, ">", ">=", 1) {
		t.Errorf("got %s %q", name, got)
	}
}
