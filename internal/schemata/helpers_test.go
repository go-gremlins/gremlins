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
	"bytes"
	"errors"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/schemata"
)

// testPrefix is deliberately not "_g": a template that forgot to substitute
// the prefix leaves "_g" names behind, and the fixture's calls to testPrefix
// names then fail to compile.
const testPrefix = "_zz"

var allHelpers = []string{
	"Active", "Reached", "Const", "Xor", "LSS", "LEQ", "GTR", "GEQ",
	"ADD", "SUB", "MUL", "QUO", "REM", "NEG", "POS", "IncDec", "IncDecMap",
	"AND", "OR", "XOR", "ANDNOT", "SHL", "SHR",
	"ADDAssign", "ADDAssignMap", "ADDAssignStr", "ADDAssignStrMap", "SUBAssign", "SUBAssignMap",
	"MULAssign", "MULAssignMap", "QUOAssign", "QUOAssignMap", "REMAssign", "REMAssignMap",
	"ANDAssign", "ANDAssignMap", "ORAssign", "ORAssignMap", "XORAssign", "XORAssignMap",
	"ANDNOTAssign", "ANDNOTAssignMap", "SHLAssign", "SHLAssignMap", "SHLAssignX", "SHLAssignXMap",
	"SHRAssign", "SHRAssignMap", "SHRAssignX", "SHRAssignXMap",
}

// helperFile returns h's file, failing the test if it does not format.
func helperFile(t *testing.T, h *schemata.HelperSet, pkgName, prefix string) []byte {
	t.Helper()
	src, err := h.File(pkgName, prefix)
	if err != nil {
		t.Fatalf("helper file: %v\n%s", err, src)
	}

	return src
}

// TestHelperFileIsDeterministic checks that output depends on the set of
// helpers used, not on the order or repetition of Use calls.
func TestHelperFileIsDeterministic(t *testing.T) {
	t.Parallel()
	a, b := &schemata.HelperSet{}, &schemata.HelperSet{}
	for _, n := range []string{"ADD", "Xor", "LSS"} {
		a.Use(n)
	}
	for _, n := range []string{"LSS", "Xor", "ADD", "Xor", "Active"} {
		b.Use(n)
	}
	if fa, fb := helperFile(t, a, "p", "_g"), helperFile(t, b, "p", "_g"); !bytes.Equal(fa, fb) {
		t.Errorf("Use order changed the file:\n%s\n---\n%s", fa, fb)
	}
}

// TestUseRejectsUnknownHelper checks that a misspelt helper name fails loudly
// at generation time rather than as an undefined name at compile time.
func TestUseRejectsUnknownHelper(t *testing.T) {
	t.Parallel()
	defer func() {
		r := recover()
		err, ok := r.(error)
		if !ok || !errors.Is(err, schemata.ErrUnknownHelper) {
			t.Errorf("recovered %v, want ErrUnknownHelper", r)
		}
	}()
	(&schemata.HelperSet{}).Use("Lss")
}

// escapeSets are the three groups of fixed helpers, each instantiated by a
// fixture of its own: the comparison, arithmetic and increment helpers, the
// bitwise ones, and the op= statement ones.
var escapeSets = map[string][]string{
	"default": {
		"Const", "Xor", "LSS", "LEQ", "GTR", "GEQ", "ADD", "SUB", "MUL", "QUO", "REM", "NEG", "POS",
		"IncDec", "IncDecMap",
	},
	"bitwise": {"AND", "OR", "XOR", "ANDNOT", "SHL", "SHR"},
	"assignment": {
		"ADDAssign", "ADDAssignMap", "ADDAssignStr", "ADDAssignStrMap", "SUBAssign", "SUBAssignMap",
		"MULAssign", "MULAssignMap", "QUOAssign", "QUOAssignMap", "REMAssign", "REMAssignMap",
		"ANDAssign", "ANDAssignMap", "ORAssign", "ORAssignMap", "XORAssign", "XORAssignMap",
		"ANDNOTAssign", "ANDNOTAssignMap", "SHLAssign", "SHLAssignMap", "SHLAssignX", "SHLAssignXMap",
		"SHRAssign", "SHRAssignMap", "SHRAssignX", "SHRAssignXMap",
	},
}

// escapeLine is a -gcflags=-m=1 diagnostic: "file.go:12:34: message".
var escapeLine = regexp.MustCompile(`^(?:\./)?([^:\s]+\.go):(\d+):\d+: (.*)$`)

// allocations returns the -m=1 lines that show a helper allocating. In the
// helper file: "escapes to heap", "moved to heap", and any "leaking param"
// that does not flow to a result -- a parameter leaking to the heap makes the
// caller's argument allocate, and the compiler reports that only at the
// caller. In the caller's file: "escapes to heap" and "moved to heap", where
// that allocation shows. "leaking param: p to result ~r0 level=0" is a value
// passed through, which allocates nothing.
func allocations(out, helperFile, callerFile string) []string {
	var found []string
	for _, line := range strings.Split(out, "\n") {
		m := escapeLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		file, msg := filepath.Base(m[1]), m[3]
		alloc := strings.Contains(msg, "escapes to heap") || strings.Contains(msg, "moved to heap")
		switch file {
		case helperFile:
			if alloc || strings.HasPrefix(msg, "leaking param") && !strings.Contains(msg, " to result ") {
				found = append(found, line)
			}
		case callerFile:
			if alloc {
				found = append(found, line)
			}
		}
	}

	return found
}

// TestAllocationsParsing checks the parser the escape test rests on: an
// allocation line is found, a leaking parameter and a line of another file
// are not.
func TestAllocationsParsing(t *testing.T) {
	t.Parallel()
	out := strings.Join([]string{
		"# fixture",
		"./helpers.go:10:6: leaking param content: m",
		"./helpers.go:11:6: leaking param: p to result ~r0 level=0",
		"./helpers.go:12:3: moved to heap: x",
		"./helpers.go:14:9: func literal escapes to heap",
		"./main.go:5:2: n escapes to heap",
		"./other.go:5:2: n escapes to heap",
		"./main.go:6:2: leaking param: q",
		"./helpers.go:16:2: inlining call to os.Getenv",
		"./helpers.go:17:6: leaking param: p",
	}, "\n")
	want := []string{"leaking param content: m", "moved to heap: x", "func literal escapes", "main.go:5:2: n escapes", "leaking param: p"}
	got := allocations(out, "helpers.go", "main.go")
	if len(got) != len(want) {
		t.Fatalf("allocations = %q, want %d lines", got, len(want))
	}
	for i, w := range want {
		if !strings.Contains(got[i], w) {
			t.Errorf("allocation %d = %q, want it to contain %q", i, got[i], w)
		}
	}
}

// TestEscapeSetsCoverEveryHelper holds the hand-listed escape sets to the
// list of all helpers: a helper added to one and not the other would go
// unchecked for allocation. Every file declares Active and Reached, and the
// other helpers call them.
func TestEscapeSetsCoverEveryHelper(t *testing.T) {
	t.Parallel()
	var union []string
	for _, names := range escapeSets {
		union = append(union, names...)
	}
	union = append(union, "Active", "Reached")
	slices.Sort(union)
	want := slices.Clone(allHelpers)
	slices.Sort(want)
	if !slices.Equal(union, want) {
		t.Errorf("escape sets plus Active and Reached = %v, allHelpers = %v", union, want)
	}
}

// TestHelperFileWithEveryHelperTypeChecks type-checks, without building, the
// helper file with every helper in it.
func TestHelperFileWithEveryHelperTypeChecks(t *testing.T) {
	t.Parallel()
	h := &schemata.HelperSet{}
	for _, n := range allHelpers {
		h.Use(n)
	}
	src := helperFile(t, h, "p", testPrefix)
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "helpers.go", src, 0)
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	conf := types.Config{Importer: importer.Default()}
	if _, err := conf.Check("p", fset, []*ast.File{f}, nil); err != nil {
		t.Errorf("%v\n%s", err, src)
	}
}

// TestBadMutantPanicIsWhatActivePanics holds BadMutantPanic, which the
// engine looks for in a schema binary's output, to the panic Active raises.
func TestBadMutantPanicIsWhatActivePanics(t *testing.T) {
	t.Parallel()
	h := &schemata.HelperSet{}
	h.Use("Xor")
	f, err := h.File("p", testPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(f), `panic("`+schemata.BadMutantPanic+`"`) {
		t.Errorf("Active does not panic with %q:\n%s", schemata.BadMutantPanic, f)
	}
}
