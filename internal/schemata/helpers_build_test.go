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

// These tests build and run Go programs. The gremlins self-check runs a
// package's tests once per mutant, so .gremlins.yaml leaves them out.

package schemata_test

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// siteKind is the shape of the call the fixture makes for a site.
type siteKind int

const (
	kindBinary    siteKind = iota // helper(ids..., l, r) vs l tok r
	kindUnary                     // helper(ids..., x) vs tok x
	kindConst                     // Const(id, l tok r, l mutated r) vs l tok r
	kindXor                       // Xor(id, l tok r) vs l tok r
	kindIncDec                    // IncDec(id, &v, inc) vs v tok
	kindIncDecMap                 // IncDecMap(id, m, k, inc) vs m[k] tok, m a map[string]int or, if named, a myMap
)

// site is one helper call in the fixture. muts lists the mutator types in the
// helper's id-parameter order; zero passes 0 for every id (mutant absent).
type site struct {
	helper   string
	kind     siteKind
	tok      token.Token
	operands string // fixture variable holding the operand table
	wrap     string // optional conversion applied to Xor's operand
	named    bool   // IncDecMap on a named map type
	muts     []mutator.Type
	zero     bool
}

func helperSites() []site {
	var sites []site
	ordered := map[token.Token]string{token.LSS: "LSS", token.LEQ: "LEQ", token.GTR: "GTR", token.GEQ: "GEQ"}
	cmpTypes := []mutator.Type{mutator.ConditionalsBoundary, mutator.ConditionalsNegation}
	for _, tok := range []token.Token{token.LSS, token.LEQ, token.GTR, token.GEQ} {
		for _, ops := range []string{"ordI", "ordF", "ordN", "ordS"} {
			sites = append(sites, site{helper: ordered[tok], kind: kindBinary, tok: tok, operands: ops, muts: cmpTypes})
		}
		sites = append(sites, site{helper: ordered[tok], kind: kindBinary, tok: tok, operands: "ordI", muts: cmpTypes, zero: true})
	}
	arith := []struct {
		helper string
		tok    token.Token
		ops    []string
	}{
		{"ADD", token.ADD, []string{"ordI", "ordF", "ordN", "addU"}},
		{"SUB", token.SUB, []string{"ordI", "ordF", "addU"}},
		{"MUL", token.MUL, []string{"nzI", "nzF"}}, // MUL's mutant divides
		{"QUO", token.QUO, []string{"nzI", "nzF"}},
		{"REM", token.REM, []string{"nzI"}},
	}
	ab := []mutator.Type{mutator.ArithmeticBase}
	// The engine discovers INVERT_NEGATIVES at a binary - as well as at a
	// unary one, so SUB carries two ids, as NEG does.
	neg := []mutator.Type{mutator.ArithmeticBase, mutator.InvertNegatives}
	for _, a := range arith {
		muts := ab
		if a.tok == token.SUB {
			muts = neg
		}
		for _, ops := range a.ops {
			sites = append(sites, site{helper: a.helper, kind: kindBinary, tok: a.tok, operands: ops, muts: muts})
		}
		sites = append(sites, site{helper: a.helper, kind: kindBinary, tok: a.tok, operands: a.ops[0], muts: muts, zero: true})
	}
	ib := []mutator.Type{mutator.InvertBitwise}
	bitwise := []struct {
		helper string
		tok    token.Token
	}{
		{"AND", token.AND}, {"OR", token.OR}, {"XOR", token.XOR}, {"ANDNOT", token.AND_NOT},
		{"SHL", token.SHL}, {"SHR", token.SHR},
	}
	for _, bw := range bitwise {
		for _, ops := range []string{"bitI", "bitU", "bitN"} {
			sites = append(sites, site{helper: bw.helper, kind: kindBinary, tok: bw.tok, operands: ops, muts: ib})
		}
		sites = append(sites, site{helper: bw.helper, kind: kindBinary, tok: bw.tok, operands: "bitI", muts: ib, zero: true})
	}
	// unU: unary minus and plus are legal Go on unsigned operands too.
	for _, ops := range []string{"unI", "unF", "unU"} {
		sites = append(sites,
			site{helper: "NEG", kind: kindUnary, tok: token.SUB, operands: ops, muts: neg},
			site{helper: "POS", kind: kindUnary, tok: token.ADD, operands: ops, muts: ab})
	}
	sites = append(sites,
		site{helper: "NEG", kind: kindUnary, tok: token.SUB, operands: "unI", muts: neg, zero: true},
		site{helper: "POS", kind: kindUnary, tok: token.ADD, operands: "unI", muts: ab, zero: true})
	for _, ops := range []string{"ordI", "ordF", "ordN", "addU"} {
		sites = append(sites, site{helper: "Const", kind: kindConst, tok: token.ADD, operands: ops, muts: ab})
	}
	sites = append(sites, site{helper: "Const", kind: kindConst, tok: token.ADD, operands: "ordI", muts: ab, zero: true})
	cn := []mutator.Type{mutator.ConditionalsNegation}
	for _, tok := range []token.Token{token.EQL, token.NEQ} {
		for _, ops := range []string{"ordI", "ordF"} {
			sites = append(sites, site{helper: "Xor", kind: kindXor, tok: tok, operands: ops, muts: cn})
		}
		sites = append(sites,
			site{helper: "Xor", kind: kindXor, tok: tok, operands: "ordI", wrap: "myBool", muts: cn},
			site{helper: "Xor", kind: kindXor, tok: tok, operands: "ordI", muts: cn, zero: true})
	}
	id := []mutator.Type{mutator.IncrementDecrement}
	for _, tok := range []token.Token{token.INC, token.DEC} {
		for _, ops := range []string{"unI", "unF"} {
			sites = append(sites, site{helper: "IncDec", kind: kindIncDec, tok: tok, operands: ops, muts: id})
		}
		sites = append(sites,
			site{helper: "IncDec", kind: kindIncDec, tok: tok, operands: "unI", muts: id, zero: true},
			site{helper: "IncDecMap", kind: kindIncDecMap, tok: tok, operands: "unI", muts: id},
			site{helper: "IncDecMap", kind: kindIncDecMap, tok: tok, operands: "unI", muts: id, named: true},
			site{helper: "IncDecMap", kind: kindIncDecMap, tok: tok, operands: "unI", muts: id, zero: true})
	}

	return sites
}

const fixtureOperands = `
type myInt int
type myBool bool
type myMap map[string]int

var (
	ordI = [][2]int{{3, 5}, {5, 3}, {5, 5}, {-2, 7}, {0, 0}}
	ordF = [][2]float64{{3, 5}, {5, 3}, {5, 5}, {-2, 7}, {0, 0}, {math.NaN(), 1}, {1, math.NaN()}, {math.NaN(), math.NaN()}}
	ordS = [][2]string{{"a", "b"}, {"b", "a"}, {"a", "a"}, {"", ""}, {"ab", "a"}}
	addU = [][2]uint8{{3, 5}, {5, 3}, {200, 100}, {250, 10}, {0, 1}}
	ordN = [][2]myInt{{3, 5}, {5, 3}, {5, 5}, {-2, 7}, {0, 0}}
	nzI  = [][2]int{{3, 5}, {5, 3}, {5, 5}, {-2, 7}}
	nzF  = [][2]float64{{3, 5}, {5, 3}, {5, 5}, {-2, 7}}
	unI  = []int{3, -2, 0, 5}
	unF  = []float64{3, -2, 0, 5}
	unU  = []uint8{3, 0, 200}
	bitI = [][2]int{{12, 10}, {0, 7}, {255, 1}, {-6, 3}}
	bitU = [][2]uint8{{12, 10}, {0, 7}, {255, 1}}
	bitN = [][2]myInt{{12, 10}, {0, 7}, {255, 1}, {-6, 3}}
)
`

// fixtureMain writes a main that, for every site and operand, prints the
// helper's result, the original operator's result and each mutated
// operator's result (the operators applied directly, mutated tokens taken
// from engine.TokenMutation). It returns each site's mutant ids.
func fixtureMain(t *testing.T, sites []site) (string, [][]int) {
	t.Helper()
	var b strings.Builder
	b.WriteString("package main\n\nimport (\n\t\"fmt\"\n\t\"math\"\n)\n")
	b.WriteString(fixtureOperands)
	b.WriteString("\nfunc main() {\n")
	ids := make([][]int, len(sites))
	next := 1
	for si, s := range sites {
		args := make([]string, len(s.muts))
		for i := range s.muts {
			if s.zero {
				args[i] = "0"

				continue
			}
			ids[si] = append(ids[si], next)
			args[i] = strconv.Itoa(next)
			next++
		}
		idArgs := strings.Join(args, ", ")
		toks := []token.Token{s.tok}
		for _, mt := range s.muts {
			to, ok := engine.TokenMutation(mt, s.tok)
			if !ok {
				t.Fatalf("site %d: engine has no %s mutation for %s", si, mt, s.tok)
			}
			toks = append(toks, to)
		}
		exprs := make([]string, 0, len(toks)+1)
		h := testPrefix + s.helper
		switch s.kind {
		case kindBinary:
			exprs = append(exprs, fmt.Sprintf("%s(%s, p[0], p[1])", h, idArgs))
			for _, tk := range toks {
				exprs = append(exprs, fmt.Sprintf("p[0] %s p[1]", tk))
			}
		case kindConst:
			exprs = append(exprs, fmt.Sprintf("%s(%s, p[0] %s p[1], p[0] %s p[1])", h, idArgs, toks[0], toks[1]))
			for _, tk := range toks {
				exprs = append(exprs, fmt.Sprintf("p[0] %s p[1]", tk))
			}
		case kindXor:
			wrap := func(e string) string {
				if s.wrap == "" {
					return e
				}

				return s.wrap + "(" + e + ")"
			}
			exprs = append(exprs, fmt.Sprintf("%s(%s, %s)", h, idArgs, wrap(fmt.Sprintf("p[0] %s p[1]", s.tok))))
			for _, tk := range toks {
				exprs = append(exprs, wrap(fmt.Sprintf("p[0] %s p[1]", tk)))
			}
		case kindUnary:
			exprs = append(exprs, fmt.Sprintf("%s(%s, p)", h, idArgs))
			for _, tk := range toks {
				exprs = append(exprs, fmt.Sprintf("%sp", tk))
			}
		case kindIncDec:
			inc := s.tok == token.INC
			exprs = append(exprs, fmt.Sprintf("func() any { v := p; %s(%s, &v, %t); return v }()", h, idArgs, inc))
			for _, tk := range toks {
				exprs = append(exprs, fmt.Sprintf("func() any { v := p; v%s; return v }()", tk))
			}
		case kindIncDecMap:
			inc := s.tok == token.INC
			mapType := "map[string]int"
			if s.named {
				mapType = "myMap"
			}
			exprs = append(exprs, fmt.Sprintf(
				"func() any { m := %s{\"k\": p}; %s(%s, m, \"k\", %t); return m[\"k\"] }()", mapType, h, idArgs, inc))
			for _, tk := range toks {
				exprs = append(exprs, fmt.Sprintf("func() any { m := %s{\"k\": p}; m[\"k\"]%s; return m[\"k\"] }()", mapType, tk))
			}
		}
		fmt.Fprintf(&b, "\tfor i, p := range %s {\n\t\tfmt.Println(%d, i, %s)\n\t}\n", s.operands, si, strings.Join(exprs, ", "))
	}
	b.WriteString("}\n")

	return b.String(), ids
}

// goCmd runs the go tool in dir with a clean module environment.
func goCmd(t *testing.T, dir string, env []string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command("go", args...) //nolint:gosec // G204: the args are this test's own literals
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GREMLINS_MUTANT=")
	cmd.Env = append(cmd.Env, env...)

	return cmd.CombinedOutput()
}

// TestHelpersMatchTokenMutations runs every helper with its mutant inactive,
// absent (id 0, with GREMLINS_MUTANT unset, empty and "0") and active,
// and requires the result to equal the original operator, or -- for exactly
// the active id -- the operator engine.TokenMutation rewrites it to. The run
// must report its mutant reached exactly when one is active.
func TestHelpersMatchTokenMutations(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	sites := helperSites()
	for i, s := range sites {
		if s.zero {
			continue
		}
		want := slices.Clone(engine.TokenMutantType[s.tok])
		got := slices.Clone(s.muts)
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("site %d (%s %s): helper carries %v, engine discovers %v", i, s.helper, s.tok, got, want)
		}
	}
	main, ids := fixtureMain(t, sites)
	h := &schemata.HelperSet{}
	for _, name := range allHelpers {
		h.Use(name)
	}
	dir := writeModule(t, map[string][]byte{"main.go": []byte(main), "helpers.go": helperFile(t, h, "main", testPrefix)})
	// With the platform's suffix: Windows runs a program named without an
	// extension only as name.exe, which go build -o does not add.
	bin := filepath.Join(dir, "fixture"+exeSuffix())
	if out, err := goCmd(t, dir, nil, "build", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	maxID := 0
	for _, s := range ids {
		for _, id := range s {
			maxID = max(maxID, id)
		}
	}
	runs := map[string]string{"unset": "", "empty": "=", "zero": "=0"}
	for id := 1; id <= maxID; id++ {
		runs["id"+strconv.Itoa(id)] = "=" + strconv.Itoa(id)
	}
	for name, env := range runs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			active, _ := strconv.Atoi(strings.TrimPrefix(env, "="))
			cmd := exec.Command(bin)
			cmd.Env = withoutMutant()
			if env != "" {
				cmd.Env = append(cmd.Env, "GREMLINS_MUTANT"+env)
			}
			reach := filepath.Join(t.TempDir(), "reached")
			cmd.Env = append(cmd.Env, "GREMLINS_REACHED="+reach)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			checkLines(t, sites, ids, active, out)
			if _, err := os.Stat(reach); (err == nil) != (active != 0) {
				t.Errorf("reach file: %v, with mutant %d active", err, active)
			}
		})
	}
}

// TestActivePanicsOnAValueThatIsNoMutantID runs a helper with GREMLINS_MUTANT
// set to what no mutant ID parses from: running the original code instead
// would make every mutant look LIVED.
func TestActivePanicsOnAValueThatIsNoMutantID(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	h := &schemata.HelperSet{}
	h.Use("Xor")
	main := "package main\n\nfunc main() { println(" + testPrefix + "Xor(1, true)) }\n"
	dir := writeModule(t, map[string][]byte{"main.go": []byte(main), "helpers.go": helperFile(t, h, "main", testPrefix)})
	bin := filepath.Join(dir, "fixture"+exeSuffix())
	if out, err := goCmd(t, dir, nil, "build", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, v := range []string{"x1", "7\n", "-1"} {
		cmd := exec.Command(bin) //nolint:gosec // G204: the binary this test just built
		cmd.Env = append(withoutMutant(), "GREMLINS_MUTANT="+v)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "is not a mutant ID") {
			t.Errorf("GREMLINS_MUTANT=%q: got %v\n%s\nwant a panic naming the value", v, err, out)
		}
	}
}

// TestReachedSaysWhenItCannotRecord runs an active mutant whose reach file
// can't be created, with os.Stderr taken by the program as a test may do.
func TestReachedSaysWhenItCannotRecord(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	h := &schemata.HelperSet{}
	h.Use("Xor")
	main := "package main\n\nimport \"os\"\n\nfunc main() {\n\tprintln(\"unfinished\")\n\tos.Stderr = nil\n\t" +
		testPrefix + "Xor(1, true)\n\t" + testPrefix + "Xor(1, true)\n}\n"
	dir := writeModule(t, map[string][]byte{"main.go": []byte(main), "helpers.go": helperFile(t, h, "main", testPrefix)})
	bin := filepath.Join(dir, "fixture"+exeSuffix())
	if out, err := goCmd(t, dir, nil, "build", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for name, tc := range map[string]struct {
		id, reach string
		want      int
	}{
		"a missing directory": {id: "1", reach: filepath.Join(dir, "missing", "reached"), want: 1},
		"another mutant":      {id: "2", reach: filepath.Join(dir, "missing", "reached")},
		"a place for it":      {id: "1", reach: filepath.Join(dir, "reached")},
		"nothing to record":   {id: "1"},
	} {
		cmd := exec.Command(bin) //nolint:gosec // G204: the binary this test just built
		cmd.Env = append(withoutMutant(), "GREMLINS_MUTANT="+tc.id, "GREMLINS_REACHED="+tc.reach)
		out, err := cmd.CombinedOutput()
		if got := strings.Count(string(out), "\n"+schemata.ReachNotRecorded); err != nil || got != tc.want {
			t.Errorf("%s: %d lines say so, want %d (%v)\n%s", name, got, tc.want, err, out)
		}
	}
}

// TestHelpersRecordADifference calls each helper with one set of operands and
// its mutant active. The reach file must stay empty exactly when the mutant
// gives the original's result, and no program could tell the two apart.
func TestHelpersRecordADifference(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	const same, differs = false, true
	cases := []struct {
		call string // in a function of z = 0, one = 1, f = 0.0, nan and s = "a"
		want bool
	}{
		{"LSS(1, 0, z, one)", same}, {"LSS(1, 0, one, one)", differs}, {"LSS(0, 1, z, one)", differs},
		{"LEQ(1, 0, z, one)", same}, {"LEQ(1, 0, one, one)", differs}, {"LEQ(0, 1, nan, nan)", same},
		{"GTR(1, 0, z, one)", same}, {"GTR(1, 0, s, s)", differs}, {"GTR(0, 1, z, one)", differs},
		{"GEQ(1, 0, z, one)", same}, {"GEQ(1, 0, nan, nan)", same}, {"GEQ(1, 0, one, one)", differs},
		{"ADD(1, one, z)", same}, {"ADD(1, one, one)", differs}, {"ADD(1, f, f)", differs},
		{"SUB(1, 0, one, z)", same}, {"SUB(0, 1, one, z)", same}, {"SUB(0, 1, one, one)", differs},
		{"MUL(1, z, one)", same}, {"MUL(1, one, 2*one)", differs}, {"MUL(1, one, z)", differs},
		{"MUL(1, nan, nan)", differs}, {"MUL(1, one+f, one+f)", same},
		{"QUO(1, one, one)", same}, {"QUO(1, one, z)", differs},
		{"REM(1, z, one)", same}, {"REM(1, one, one)", differs},
		{"NEG(1, 0, z)", same}, {"NEG(0, 1, one)", differs}, {"NEG(1, 0, f)", differs},
		{"POS(1, z)", same}, {"POS(1, one)", differs},
		{"AND(1, one, one)", same}, {"AND(1, one, z)", differs},
		{"OR(1, z, z)", same}, {"XOR(1, z, z)", same}, {"ANDNOT(1, z, one)", same},
		{"ANDNOT(1, one, one)", differs},
		{"SHL(1, one, z)", same}, {"SHL(1, one, one)", differs}, {"SHL(1, one, -one)", differs},
		{"SHR(1, z, one)", same}, {"SHR(1, one, one)", differs},
		// These don't compare: the mutant is taken to make a difference.
		{"Xor(1, z == one)", differs}, {"Const(1, z, z)", differs},
	}
	h := &schemata.HelperSet{}
	var main strings.Builder
	main.WriteString("package main\n\nimport \"os\"\n\nfunc main() {\n\tdefer func() { _ = recover() }()\n" +
		"\tz, s := len(os.Args)-2, \"a\"\n\tone, f := z+1, float64(z)\n\tnan := f / f\n\t_, _, _, _ = one, s, f, nan\n\tswitch os.Args[1] {\n")
	for i, c := range cases {
		name, _, _ := strings.Cut(c.call, "(")
		h.Use(name)
		call := strings.ReplaceAll(c.call, "one+f", "float64(one)+f")
		fmt.Fprintf(&main, "\tcase \"%d\":\n\t\t_ = %s%s\n", i, testPrefix, call)
	}
	main.WriteString("\t}\n}\n")
	dir := writeModule(t, map[string][]byte{"main.go": []byte(main.String()), "helpers.go": helperFile(t, h, "main", testPrefix)})
	bin := filepath.Join(dir, "fixture"+exeSuffix())
	if out, err := goCmd(t, dir, nil, "build", "-o", bin, "."); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for i, c := range cases {
		t.Run(c.call, func(t *testing.T) {
			t.Parallel()
			reach := filepath.Join(t.TempDir(), "reached")
			cmd := exec.Command(bin, strconv.Itoa(i)) //nolint:gosec // G204: the binary this test just built
			cmd.Env = append(withoutMutant(), "GREMLINS_MUTANT=1", "GREMLINS_REACHED="+reach)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("run: %v\n%s", err, out)
			}
			info, err := os.Stat(reach)
			if err != nil {
				t.Fatalf("no reach recorded: %v", err)
			}
			if got := info.Size() > 0; got != c.want {
				t.Errorf("recorded a difference: %t, want %t", got, c.want)
			}
		})
	}
}

// withoutMutant is the environment with any GREMLINS_MUTANT and
// GREMLINS_REACHED left out.
func withoutMutant() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GREMLINS_MUTANT=") || strings.HasPrefix(kv, "GREMLINS_REACHED=")
	})
}

func checkLines(t *testing.T, sites []site, ids [][]int, active int, out []byte) {
	t.Helper()
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			t.Fatalf("bad line %q", line)
		}
		si, err := strconv.Atoi(f[0])
		if err != nil || si < 0 || si >= len(sites) || len(f) < 4+len(ids[si]) {
			t.Fatalf("bad line %q", line)
		}
		lines++
		s := sites[si]
		want := f[3] // the original operator
		for i, id := range ids[si] {
			if id == active {
				want = f[4+i]
			}
		}
		if f[2] != want {
			t.Errorf("site %d (%s %s on %s, zero=%v) operand %s: helper gave %s, want %s (line %q)",
				si, s.helper, s.tok, s.operands, s.zero, f[1], f[2], want, line)
		}
	}
	if lines == 0 {
		t.Fatal("fixture printed nothing")
	}
}

// TestHelperFileCompilesWithOnlyUsedHelpers checks that File emits only what
// Use asked for, imports only what that needs, and vets clean either way.
func TestHelperFileCompilesWithOnlyUsedHelpers(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	cases := map[string]struct {
		use     []string
		present []string
		absent  []string
		user    string
	}{
		"xor_only": {
			use:     []string{"Xor"},
			present: []string{"func _zzXor[", "var _zzActive ="},
			absent:  []string{`"cmp"`, "_zzNumber", "_zzLSS", "func _g", "_gActive"},
		},
		"ordered_only": {
			use:     []string{"GEQ"},
			present: []string{`"cmp"`, "func _zzGEQ["},
			absent:  []string{"_zzNumber", "_zzLSS"},
		},
		"rem_only": {
			use:     []string{"REM"},
			present: []string{"type _zzInteger interface", "func _zzREM["},
			absent:  []string{`"cmp"`, "_zzNumber"},
		},
		"nothing_used": {
			present: []string{"var _zzActive ="},
			absent:  []string{`"cmp"`, "_zzXor"},
		},
		"all": {
			use: allHelpers,
			// A user package may declare cmp, os, sync or strconv itself.
			user:    "package fixture\n\nfunc cmp() {}\n\nvar os, sync, strconv = 1, 2, 3\n",
			present: []string{`"cmp"`, "_zzNumber", "_zzInteger", "func _zzIncDecMap["},
			absent:  []string{"_zzSigned"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := &schemata.HelperSet{}
			for _, n := range tc.use {
				h.Use(n)
			}
			src := helperFile(t, h, "fixture", testPrefix)
			if !bytes.HasPrefix(src, []byte("// Code generated by gremlins schemata. DO NOT EDIT.\n\npackage fixture\n")) {
				t.Errorf("missing generated header or package clause:\n%s", src)
			}
			for _, s := range tc.present {
				if !bytes.Contains(src, []byte(s)) {
					t.Errorf("missing %q in:\n%s", s, src)
				}
			}
			for _, s := range tc.absent {
				if bytes.Contains(src, []byte(s)) {
					t.Errorf("unexpected %q in:\n%s", s, src)
				}
			}
			files := map[string][]byte{"helpers.go": src}
			if tc.user != "" {
				files["user.go"] = []byte(tc.user)
			}
			dir := writeModule(t, files)
			if out, err := goCmd(t, dir, nil, "vet", "."); err != nil {
				t.Errorf("go vet: %v\n%s\n%s", err, out, src)
			}
		})
	}
}

// escapeFixture returns a main that calls every helper of the set with
// concrete types, so that each generic helper is instantiated and compiled.
// Operands come from the command line so that nothing is constant-folded.
func escapeFixture(set string) string {
	var b strings.Builder
	b.WriteString("package main\n\nimport \"os\"\n\nfunc main() {\n")
	b.WriteString("\tn := len(os.Args)\n\tf := float64(n)\n\ts := os.Args[0]\n\tu := uint8(n)\n")
	b.WriteString("\tmi := map[string]int{\"k\": n}\n\tmu := map[string]uint8{\"k\": u}\n\tms := map[string]string{\"k\": s}\n\tmf := map[string]float64{\"k\": f}\n")
	b.WriteString("\t_, _, _, _, _, _, _, _ = n, f, s, u, mi, mu, ms, mf\n")
	call := func(format string, args ...any) { b.WriteString("\t" + fmt.Sprintf(format, args...) + "\n") }
	for _, name := range escapeSets[set] {
		h := testPrefix + name
		ids := strings.Repeat("0, ", assignIDCount(name))
		switch {
		case name == "Const":
			call("_ = %s(0, n, n)", h)
			call("_ = %s(0, f, f)", h)
			call("_ = %s(0, s, s)", h)
		case name == "Xor":
			call("_ = %s(0, n < 1)", h)
		case slices.Contains([]string{"LSS", "LEQ", "GTR", "GEQ"}, name):
			call("_ = %s(0, 0, n, n)", h)
			call("_ = %s(0, 0, f, f)", h)
			call("_ = %s(0, 0, s, s)", h)
		case slices.Contains([]string{"ADD", "SUB", "MUL", "QUO", "REM"}, name):
			ids = "0, "
			if name == "SUB" {
				ids = "0, 0, "
			}
			call("_ = %s(%sn, n)", h, ids)
			if name != "REM" {
				call("_ = %s(%sf, f)", h, ids)
			}
		case name == "NEG":
			call("_ = %s(0, 0, n)", h)
			call("_ = %s(0, 0, f)", h)
		case name == "POS":
			call("_ = %s(0, n)", h)
			call("_ = %s(0, f)", h)
		case name == "IncDec":
			call("%s(0, &n, true)", h)
			call("%s(0, &f, false)", h)
		case name == "IncDecMap":
			call("%s(0, mi, \"k\", true)", h)
			call("%s(0, mf, \"k\", false)", h)
		case slices.Contains([]string{"AND", "OR", "XOR", "ANDNOT"}, name):
			call("_ = %s(0, n, n)", h)
			call("_ = %s(0, u, u)", h)
		case name == "SHL" || name == "SHR":
			call("_ = %s(0, n, n)", h)
			call("_ = %s(0, u, n)", h)
		default:
			call("%s", assignCall(h, name, ids))
		}
	}
	b.WriteString("}\n")

	return b.String()
}

// assignIDCount is the number of id parameters of the op= helper name: two
// for every one but the string and shift-count variants, which have one. The
// other helpers' calls spell their ids out.
func assignIDCount(name string) int {
	if strings.HasSuffix(strings.TrimSuffix(name, "Map"), "Str") || strings.Contains(name, "AssignX") {
		return 1
	}

	return 2
}

// assignCall is a call of the op= helper h, on a pointer or, for a Map
// helper, a map entry, with operands of a type the helper accepts.
func assignCall(h, name, ids string) string {
	base := strings.TrimSuffix(name, "Map")
	isMap := base != name
	switch {
	case strings.HasSuffix(base, "Str"):
		if isMap {
			return fmt.Sprintf("%s(%sms, \"k\", s)", h, ids)
		}

		return fmt.Sprintf("%s(%s&s, s)", h, ids)
	case strings.HasSuffix(base, "AssignX"):
		if isMap {
			return fmt.Sprintf("%s(%smu, \"k\", n)", h, ids)
		}

		return fmt.Sprintf("%s(%s&u, n)", h, ids)
	}
	if isMap {
		return fmt.Sprintf("%s(%smi, \"k\", n)", h, ids)
	}

	return fmt.Sprintf("%s(%s&n, n)", h, ids)
}

// TestHelpersDoNotEscape builds each helper set's fixture with
// -gcflags=-m=1 and requires the compiler to report no heap allocation at
// any position of the helper file, no parameter leaking to the heap, and none
// in the fixture's calls of them: a helper runs on every evaluation of a
// mutated operator, and an allocation there is a cost on user hot paths.
func TestHelpersDoNotEscape(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	for set, names := range escapeSets {
		t.Run(set, func(t *testing.T) {
			t.Parallel()
			h := &schemata.HelperSet{}
			for _, n := range names {
				h.Use(n)
			}
			helpers := helperFile(t, h, "main", testPrefix)
			dir := writeModule(t, map[string][]byte{
				"main.go":    []byte(escapeFixture(set)),
				"helpers.go": helpers,
			})
			out, err := goCmd(t, dir, nil, "build", "-gcflags=-m=1", "-o", filepath.Join(dir, "fixture"), ".")
			if err != nil {
				t.Fatalf("build: %v\n%s\n%s", err, out, escapeFixture(set))
			}
			if !bytes.Contains(out, []byte("helpers.go:")) {
				t.Fatalf("no diagnostic mentions helpers.go: the test proves nothing:\n%s", out)
			}
			// Active runs once, at init: its panic on a bad value may allocate.
			first, last := declLines(t, helpers, testPrefix+"Active")
			got := slices.DeleteFunc(allocations(string(out), "helpers.go", "main.go"), func(line string) bool {
				_, rest, ok := strings.Cut(line, "helpers.go:")
				n, err := strconv.Atoi(strings.SplitN(rest, ":", 2)[0])

				return ok && err == nil && first <= n && n <= last
			})
			if len(got) > 0 {
				t.Errorf("helper allocations:\n%s", strings.Join(got, "\n"))
			}
		})
	}
}

// TestHelpersInline requires the compiler to inline every helper of an
// expression or statement: a call per comparison slows down every loop of the
// tests, with or without a mutant switched on. The op= helpers on a map are
// left out: next to the map access a call costs little.
func TestHelpersInline(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	for set, names := range escapeSets {
		t.Run(set, func(t *testing.T) {
			t.Parallel()
			h := &schemata.HelperSet{}
			for _, n := range names {
				h.Use(n)
			}
			dir := writeModule(t, map[string][]byte{
				"main.go":    []byte(escapeFixture(set)),
				"helpers.go": helperFile(t, h, "main", testPrefix),
			})
			out, err := goCmd(t, dir, nil, "build", "-gcflags=-m=2", "-o", filepath.Join(dir, "fixture"), ".")
			if err != nil {
				t.Fatalf("build: %v\n%s", err, out)
			}
			for _, n := range names {
				if strings.HasSuffix(n, "AssignMap") {
					continue
				}
				// The calls go to the instantiation by shape.
				fn := "inline " + testPrefix + n + "[go.shape"
				if !bytes.Contains(out, []byte("can "+fn)) {
					t.Errorf("%s is never inlined", n)
				}
				for line := range strings.Lines(string(out)) {
					if strings.Contains(line, "cannot "+fn) {
						t.Error(strings.TrimSpace(line))
					}
				}
			}
		})
	}
}

// declLines returns the first and last line of the declaration of name in src.
func declLines(t *testing.T, src []byte, name string) (int, int) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "helpers.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && len(g.Specs) == 1 {
			if v, ok := g.Specs[0].(*ast.ValueSpec); ok && v.Names[0].Name == name {
				return fset.Position(g.Pos()).Line, fset.Position(g.End()).Line
			}
		}
	}
	t.Fatalf("no declaration of %s", name)

	return 0, 0
}

// TestEscapeCheckSeesAnAllocation builds a helper file with a helper that
// does allocate, and requires the escape test's check to report
// it: a check that cannot fail would let a real regression through.
func TestEscapeCheckSeesAnAllocation(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	helpers := "package main\n\nfunc " + testPrefix + "Leak(x int) *int { return &x }\n"
	main := "package main\n\nimport \"os\"\n\nvar sink *int\n\nfunc main() { sink = " + testPrefix + "Leak(len(os.Args)) }\n"
	dir := writeModule(t, map[string][]byte{"main.go": []byte(main), "helpers.go": []byte(helpers)})
	out, err := goCmd(t, dir, nil, "build", "-gcflags=-m=1", "-o", filepath.Join(dir, "fixture"), ".")
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	got := allocations(string(out), "helpers.go", "main.go")
	if len(got) == 0 || !strings.Contains(got[0], "helpers.go") || !strings.Contains(got[0], "moved to heap: x") {
		t.Errorf("allocations = %q, want the moved parameter x first, in helpers.go\n%s", got, out)
	}
}

// TestEscapeCheckSeesALeakedPointer is the positive control for the blind
// spot of an allocation test that looks only at the helper file: a helper
// that stores its pointer parameter in a global leaks it, so the caller's
// variable moves to the heap, which the compiler reports at the call, and in
// the helper only as "leaking param". Both must be flagged.
func TestEscapeCheckSeesALeakedPointer(t *testing.T) {
	skipBuilds(t)
	t.Parallel()
	helpers := "package main\n\nvar " + testPrefix + "Sink *int\n\nfunc " + testPrefix + "LeakPtr(id int, p *int) { " + testPrefix + "Sink = p }\n"
	main := "package main\n\nimport \"os\"\n\nfunc main() {\n\tn := len(os.Args)\n\t" + testPrefix + "LeakPtr(0, &n)\n}\n"
	dir := writeModule(t, map[string][]byte{"main.go": []byte(main), "helpers.go": []byte(helpers)})
	out, err := goCmd(t, dir, nil, "build", "-gcflags=-m=1", "-o", filepath.Join(dir, "fixture"), ".")
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	got := strings.Join(allocations(string(out), "helpers.go", "main.go"), "\n")
	for _, want := range []string{"helpers.go", "leaking param: p", "main.go", "moved to heap: n"} {
		if !strings.Contains(got, want) {
			t.Errorf("flagged lines lack %q:\n%s\nfull output:\n%s", want, got, out)
		}
	}
}

// exeSuffix is the extension an executable needs to be run by its name.
func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}

	return ""
}
