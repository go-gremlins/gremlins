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
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"golang.org/x/tools/go/ast/astutil"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// discoverMutants returns every mutant of every type the engine finds in src,
// placed at p/p.go. It returns false when src does not parse.
func discoverMutants(t testing.TB, src []byte) ([]*TokenMutator, bool) {
	t.Helper()
	if _, err := parser.ParseFile(token.NewFileSet(), "p.go", src, parser.ParseComments); err != nil {
		return nil, false
	}
	t.Cleanup(resetConfiguration)
	resetConfiguration()
	configuration.Set(configuration.UnleashDryRunKey, true)

	fsys := fstest.MapFS{"p/p.go": {Data: src}}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	eng := New(mod, CodeData{}, nil, WithDirFs(fsys), WithViability(nil))
	found, err := eng.Discover()
	if err != nil {
		t.Fatal(err)
	}
	mutants := make([]*TokenMutator, 0, len(found))
	for _, m := range found {
		tm, ok := m.(*TokenMutator)
		if !ok {
			t.Fatalf("want a *TokenMutator, got %T", m)
		}
		mutants = append(mutants, tm)
	}

	return mutants, true
}

// resetConfiguration restores the configuration the package's tests start
// from: every mutant type enabled, nothing else set.
func resetConfiguration() {
	configuration.Reset()
	for _, mt := range mutator.Types {
		configuration.Set(configuration.MutantTypeEnabledKey(mt), true)
	}
}

// sameProgram fails t unless shown and tested both parse and differ, at most,
// in parentheses, layout and comments.
func sameProgram(t testing.TB, shown, tested []byte) {
	t.Helper()
	if s, w := printNoParens(t, shown), printNoParens(t, tested); s != w {
		t.Errorf("shown program\n%s\nis not the tested one\n%s", shown, tested)
	}
}

// printNoParens prints src without its parentheses, comments or layout.
func printNoParens(t testing.TB, src []byte) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "p.go", src, 0)
	if err != nil {
		t.Fatalf("%v in\n%s", err, src)
	}
	var b bytes.Buffer
	// An empty FileSet hides the original lines, so layout can't differ.
	if err := printer.Fprint(&b, token.NewFileSet(), stripParens(f)); err != nil {
		t.Fatal(err)
	}

	return b.String()
}

// stripParens returns n with every *ast.ParenExpr replaced by its content.
func stripParens(n ast.Node) ast.Node {
	return astutil.Apply(n, nil, func(c *astutil.Cursor) bool {
		if p, ok := c.Node().(*ast.ParenExpr); ok {
			c.Replace(p.X)
		}

		return true
	})
}

// maxSeedSize keeps the package's largest sources out of the seeds: checking
// every mutant costs time in the square of the file's size, which under the
// race detector takes tens of seconds and slows every fuzzing execution.
const maxSeedSize = 10_000

// addGoSeeds seeds f with the engine's fixtures, the package's own sources up
// to maxSeedSize and the swappedSource cases, each as a whole file.
func addGoSeeds(f *testing.F) {
	f.Helper()
	fixtures, err := filepath.Glob("testdata/fixtures/*")
	if err != nil {
		f.Fatal(err)
	}
	sources, err := filepath.Glob("*.go")
	if err != nil {
		f.Fatal(err)
	}
	for _, name := range append(fixtures, sources...) {
		//nolint:gosec // name comes from globbing the package's own files
		src, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		if strings.HasSuffix(name, "_test.go") || len(src) > maxSeedSize {
			continue
		}
		f.Add(src)
	}
	for _, tc := range swappedSourceCases {
		f.Add([]byte(swappedSourceHeader + tc.expr + "\n"))
	}
	for _, src := range operatorPositions {
		f.Add([]byte(src))
	}
}

// operatorPositions are small files with operators in statement, expression,
// generic and closure position, which the fuzzer turns into Go more often
// than it does the larger seeds.
var operatorPositions = []string{
	"package p\n\nfunc f(a, b int) {\n\ta += b\n\ta <<= 1\n\ta &^= b\n\ta++\n\tb--\n}\n",
	"package p\n\nvar x = -a*b/c%d + e - f<<g>>h&i|j^k&^l\n",
	"package p\n\nfunc f[T ~int | ~uint](a, b T) bool { return a < b && a >= b || a != b }\n",
	"package p\n\nvar f = func(a int) int {\n\tfor a > 0 {\n\t\tif a == 1 {\n\t\t\tbreak\n\t\t}\n\t\ta--\n\t\tcontinue\n\t}\n\treturn ^a\n}\n",
}

// renderDirective writes s as the //nomutant comment that parses back to it.
func renderDirective(s directiveScope) string {
	list := directiveAll
	if !s.all {
		keys := make([]string, 0, len(s.types))
		for mt := range s.types {
			keys = append(keys, configKeyForType(mt))
		}
		slices.Sort(keys)
		list = strings.Join(keys, ",")
	}
	out := directivePrefix + list
	if s.note != "" {
		out += " " + s.note
	}

	return out
}

// scannerState is everything an outputScanner reports, comparable by value
// because the scanner itself holds a mutex.
type scannerState struct {
	FailedTests         []string
	Head                string
	FailedRun           bool
	RunTimeout          bool
	FailedTest          bool
	BuildFailure        bool
	SignalledBuildTool  bool
	SignalledTestBinary bool
}

func stateOf(s *outputScanner) scannerState {
	return scannerState{
		FailedTests:         s.failedTests(),
		Head:                s.outputHead(),
		FailedRun:           s.sawFailedTestRun(),
		RunTimeout:          s.sawRunTimeout(),
		FailedTest:          s.sawFailedTest(),
		BuildFailure:        s.sawBuildFailure(),
		SignalledBuildTool:  s.sawSignalledBuildTool(),
		SignalledTestBinary: s.sawSignalledTestBinary(),
	}
}

// chunksOf cuts out into pieces whose lengths are the bytes of cuts (0 counts
// as 1), then the rest in one piece.
func chunksOf(out, cuts []byte) [][]byte {
	var chunks [][]byte
	for _, n := range cuts {
		if len(out) == 0 {
			break
		}
		size := min(max(int(n), 1), len(out))
		chunks = append(chunks, out[:size])
		out = out[size:]
	}
	if len(out) > 0 {
		chunks = append(chunks, out)
	}

	return chunks
}

// scannerSeedOutputs are samples of go test output that exercise each verdict,
// including the build tool killed by a signal of #534.
func scannerSeedOutputs() []string {
	return []string{
		"--- FAIL: TestX (0.00s)\n    x_test.go:9: boom\nFAIL\nFAIL\texample.com/pkg\t0.005s\nFAIL\n",
		"--- FAIL: TestX (0.00s)\n    --- FAIL: TestX/case_1 (0.00s)\nFAIL\nFAIL\texample.com/pkg\t0.005s\nFAIL\n",
		"--- FAIL: TestX (0.00s)\nFAIL\nFAIL\texample.com/a\t0.005s\n--- FAIL: TestY (0.00s)\n" +
			"--- FAIL: TestZ (0.01s)\nFAIL\nFAIL\texample.com/b\t0.005s\nFAIL\n",
		"exit status 1\nFAIL\texample.com/pkg\t0.006s\nFAIL\n",
		"panic: boom\n\ngoroutine 7 [running]:\nexit status 2\nFAIL\texample.com/pkg\t0.013s\nFAIL\n",
		"panic: test timed out after 1s\nFAIL\texample.com/pkg\t1.005s\nFAIL\n",
		"--- FAIL: TestX (0.00s)\r\nFAIL\r\nFAIL\texample.com/pkg\t0.005s\r\nFAIL\r\n",
		"signal: killed\nFAIL\toomtest\t2.991s\nFAIL\n",
		"signal: killed\r\nFAIL\texample.com/pkg\t2.991s\r\nFAIL\r\n",
		"--- FAIL: TestX (0.00s)\nsignal: killed\nFAIL\texample.com/pkg\t2.991s\nFAIL\n",
		"signal: killed\n--- FAIL: TestX (0.00s)\nFAIL\texample.com/pkg\t0.005s\nFAIL\n",
		"signal: killed\nok  \texample.com/pkg\t0.005s\n",
		"# example.com/pkg [example.com/pkg.test]\n./x.go:5:2: undefined: missing\n" +
			"FAIL\texample.com/pkg [build failed]\nFAIL\n",
		"example.com/pkg: /usr/local/go/pkg/tool/linux_amd64/compile: signal: killed\n" +
			"FAIL\texample.com/pkg [build failed]\nFAIL\n",
		"example.com/pkg.test: /usr/local/go/pkg/tool/linux_amd64/link: signal: segmentation fault (core dumped)\n" +
			"FAIL\texample.com/pkg [build failed]\nFAIL\n",
		"go: creating work dir: stat /nonexistent: no such file or directory\n",
		"FAIL\n",
		"FAIL\texample.com/pkg\t0.005s",
		strings.Repeat("x", 600) + "FAIL\texample.com/pkg\t0.005s\n",
		strings.Repeat("x", 600) + "\nFAIL\texample.com/pkg\t0.005s\n",
	}
}
