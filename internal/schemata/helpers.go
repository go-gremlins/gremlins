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

package schemata

import (
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"slices"
	"strings"
	"text/template"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// BadMutantPanic starts the panic of a schema binary whose GREMLINS_MUTANT is
// no mutant ID, so that the run can be told apart from a kill.
const BadMutantPanic = "gremlins: GREMLINS_MUTANT="

// ReachNotRecorded starts the line a schema binary prints on its standard error
// when the mutant's code ran but the file that records it can't be written.
const ReachNotRecorded = "gremlins: GREMLINS_REACHED: "

// ErrUnknownHelper is the panic value of HelperSet.Use for a name that is not
// one of the fixed helpers.
var ErrUnknownHelper = errors.New("schemata: unknown helper")

// The two constraint helpers, by name: the arithmetic and bitwise helpers
// require one of them, and the statement forms name the one they need.
const (
	numberHelper  = "Number"
	integerHelper = "Integer"
)

// The two helpers that record whether a mutant's result is the original's.
const (
	compareHelper = "Compare"
	differHelper  = "Differ"
)

// helperDef is one generated declaration. Its template is executed with the
// identifier prefix as dot, standing for "_g" in the names it declares.
type helperDef struct {
	name     string
	public   bool     // a name Use accepts; false for shared constraint types
	needs    []string // other definitions it refers to
	imports  []string
	template *template.Template
}

func def(name string, public bool, needs, imports []string, src string) helperDef {
	return helperDef{
		name:     name,
		public:   public,
		needs:    needs,
		imports:  imports,
		template: template.Must(template.New(name).Parse(src)),
	}
}

// A helper's id is 0 when that mutant is absent. Mutant IDs start at 1 and
// Active is never 0, so one comparison tells. The compiler must be able to
// inline them (but for op= on a map, where the map costs more than the call),
// and the call that records reach takes most of its budget: keep to one. A
// helper whose mutant can give the original's result makes that call to a
// function of its own, <name>Mutant, which compares the two.
var helperDefs = slices.Concat([]helperDef{
	def("Active", true, nil, []string{"os", "strconv"}, `
// {{.}}Active is the mutant this process runs: GREMLINS_MUTANT, or -1
// for none. Gremlins sets it, so a value that is no mutant ID is a bug: running
// the original code instead would make every mutant look LIVED.
var {{.}}Active = func() int {
	s := {{.}}os.Getenv("GREMLINS_MUTANT")
	if s == "" || s == "0" {
		return -1
	}
	n, err := {{.}}strconv.Atoi(s)
	if err != nil || n < 1 {
		panic("gremlins: GREMLINS_MUTANT=" + {{.}}strconv.Quote(s) + " is not a mutant ID")
	}
	return n
}()
`),
	def("Reached", true, nil, []string{"os", "sync"}, `
// {{.}}ReachedFile and {{.}}ReachedErr are read at start, before a test can
// change the environment or os.Stderr.
var {{.}}ReachedFile = {{.}}os.Getenv("GREMLINS_REACHED")

var {{.}}ReachedErr = {{.}}os.Stderr

var {{.}}RanOnce, {{.}}ReachedOnce {{.}}sync.Once

// {{.}}Reached records, once per process, that the active mutant's code ran and
// may have done something the original does not: {{.}}ReachedFile is not empty.
func {{.}}Reached() {
	{{.}}ReachedOnce.Do(func() { {{.}}Record(true) })
}

// {{.}}Record creates {{.}}ReachedFile, and writes to it if differs. A test can make that impossible,
// with a chroot or by using up the file descriptors: Gremlins then reads from
// the output that the code ran.
func {{.}}Record(differs bool) {
	p := {{.}}ReachedFile
	if p == "" {
		return
	}
	f, err := {{.}}os.OpenFile(p, {{.}}os.O_CREATE|{{.}}os.O_WRONLY|{{.}}os.O_APPEND, 0o600)
	if err == nil {
		if differs {
			_, err = f.WriteString("differs")
		}
		_ = f.Close()
	}
	if err != nil {
		_, _ = {{.}}ReachedErr.WriteString("\ngremlins: GREMLINS_REACHED: cannot write the file\n")
	}
}
`),
	def(compareHelper, false, nil, nil, `
// {{.}}Compare records that the active mutant's code ran, by creating
// {{.}}ReachedFile, and calls {{.}}Reached if its result is not the original's.
// differs evaluates both: a panic in either counts as a difference.
func {{.}}Compare(differs func() bool) {
	{{.}}RanOnce.Do(func() { {{.}}Record(false) })
	defer func() {
		if recover() != nil {
			{{.}}Reached()
		}
	}()
	if differs() {
		{{.}}Reached()
	}
}
`),
	def(differHelper, false, nil, nil, `
// {{.}}Differ reports whether a program can tell a from b. A NaN differs from
// everything, and so does a zero that is not an integer, whose sign == ignores.
// The sign of a zero that is one part of a complex number goes unseen.
func {{.}}Differ[T {{.}}Number](a, b T) bool {
	one := T(1)

	return a != b || a == 0 && one/(one+one) != 0
}
`),
	def("ReachedAs", false, nil, nil, `
// {{.}}ReachedAs records reach in a helper of two mutants, and reports whether
// id is the active one. Inlined, it would cost its caller more than a call.
//
//go:noinline
func {{.}}ReachedAs(id int) bool {
	{{.}}Reached()
	return {{.}}Active == id
}
`),
	def("Xor", true, nil, nil, `
func {{.}}Xor[B ~bool](id int, b B) B {
	if {{.}}Active == id {
		{{.}}Reached()
		return !b
	}
	return b
}
`),
	def("Const", true, nil, nil, `
// {{.}}Const is a constant expression's value, c, or m with its mutant active.
func {{.}}Const[T any](id int, c, m T) T {
	if {{.}}Active == id {
		{{.}}Reached()
		return m
	}
	return c
}
`),
	ordered("LSS", "<", "<=", ">="),
	ordered("LEQ", "<=", "<", ">"),
	ordered("GTR", ">", ">=", "<="),
	ordered("GEQ", ">=", ">", "<"),
	def(numberHelper, false, nil, nil, `
type {{.}}Number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64 | ~complex64 | ~complex128
}
`),
	def(integerHelper, false, nil, nil, `
type {{.}}Integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}
`),
	arith("ADD", numberHelper, "+", "-"),
	def("SUB", true, []string{numberHelper, compareHelper, differHelper}, nil, `
// {{.}}SUB is binary minus. The engine discovers both ARITHMETIC_BASE (idA)
// and INVERT_NEGATIVES (idN) at a binary -, and both rewrite l - r to l + r.
func {{.}}SUB[T {{.}}Number](idA, idN int, l, r T) T {
	if {{.}}Active == idA || {{.}}Active == idN {
		return {{.}}SUBMutant(l, r)
	}
	return l - r
}

//go:noinline
func {{.}}SUBMutant[T {{.}}Number](l, r T) T {
	{{.}}Compare(func() bool { return {{.}}Differ(l+r, l-r) })
	return l + r
}
`),
	arith("MUL", numberHelper, "*", "/"),
	arith("QUO", numberHelper, "/", "*"),
	arith("REM", integerHelper, "%", "*"),
	def("NEG", true, []string{numberHelper, compareHelper, differHelper}, nil, `
// {{.}}NEG is unary minus; ARITHMETIC_BASE (idA) and INVERT_NEGATIVES (idN)
// both rewrite -x to +x. Every numeric type, unsigned included: -u is legal
// Go and wraps.
func {{.}}NEG[T {{.}}Number](idA, idN int, x T) T {
	if {{.}}Active == idA || {{.}}Active == idN {
		return {{.}}NEGMutant(x)
	}
	return -x
}

//go:noinline
func {{.}}NEGMutant[T {{.}}Number](x T) T {
	{{.}}Compare(func() bool { return {{.}}Differ(+x, -x) })
	return +x
}
`),
	def("POS", true, []string{numberHelper, compareHelper, differHelper}, nil, `
// {{.}}POS is unary plus; ARITHMETIC_BASE rewrites +x to -x.
func {{.}}POS[T {{.}}Number](id int, x T) T {
	if {{.}}Active == id {
		return {{.}}POSMutant(x)
	}
	return +x
}

//go:noinline
func {{.}}POSMutant[T {{.}}Number](x T) T {
	{{.}}Compare(func() bool { return {{.}}Differ(-x, +x) })
	return -x
}
`),
	def("IncDec", true, []string{numberHelper}, nil, `
func {{.}}IncDec[T {{.}}Number](id int, p *T, inc bool) {
	if {{.}}Active == id {
		{{.}}Reached()
		inc = !inc
	}
	if inc {
		*p++
	} else {
		*p--
	}
}
`),
	def("IncDecMap", true, []string{numberHelper}, nil, `
func {{.}}IncDecMap[M ~map[K]V, K comparable, V {{.}}Number](id int, m M, k K, inc bool) {
	if {{.}}Active == id {
		{{.}}Reached()
		inc = !inc
	}
	if inc {
		m[k]++
	} else {
		m[k]--
	}
}
`),
	arith("AND", integerHelper, "&", "|"),
	arith("OR", integerHelper, "|", "&"),
	arith("XOR", integerHelper, "^", "&"),
	arith("ANDNOT", integerHelper, "&^", "&"),
	shift("SHL", "<<", ">>"),
	shift("SHR", ">>", "<<"),
}, assignDefs())

// assignDefs returns the op= helpers, on *p and on m[k], plus a string variant
// for += and a mixed-count variant for the shifts.
func assignDefs() []helperDef {
	var defs []helperDef
	for _, tok := range assignTokens {
		f := assignForms[tok]
		specs := []assignSpec{{name: f.name + "Assign", tok: tok, mts: f.mts, elem: f.elem}}
		switch tok { //nolint:exhaustive // only += and the shifts have extra helpers
		case token.ADD_ASSIGN:
			specs = append(specs, assignSpec{name: "ADDAssignStr", tok: tok, mts: f.mts[1:], elem: "~string"})
		case token.SHL_ASSIGN, token.SHR_ASSIGN:
			specs = append(specs, assignSpec{name: f.name + "AssignX", tok: tok, mts: f.mts[1:], elem: f.elem, mixed: true})
		}
		for _, sp := range specs {
			defs = append(defs, sp.def(false), sp.def(true))
		}
	}

	return defs
}

// assignSpec is one op= helper, on *p or, as <name>Map, on m[k].
type assignSpec struct {
	name  string
	tok   token.Token
	mts   []mutator.Type
	elem  string // the operand's constraint: a helper constraint's name, or a literal ~T
	mixed bool   // a shift whose count has a type parameter of its own
}

func (s assignSpec) def(onMap bool) helperDef {
	var needs []string
	elem := s.elem
	if !strings.HasPrefix(elem, "~") {
		needs = append(needs, elem)
		elem = "{{.}}" + elem
	}
	tparams, vt := "T "+elem, "T"
	if s.mixed {
		needs = append(needs, integerHelper)
		tparams += ", U {{.}}Integer"
		vt = "U"
	}
	name, target, params := s.name, "*p", "p *T, v "+vt
	if onMap {
		name += "Map"
		tparams = "M ~map[K]T, K comparable, " + tparams
		target, params = "m[k]", "m M, k K, v "+vt
	}
	idNames := make([]string, len(s.mts))
	mutated := make([]string, len(s.mts))
	for i, mt := range s.mts {
		idNames[i] = assignIDNames[mt]
		to, _ := assignMutation(mt, s.tok)
		mutated[i] = fmt.Sprintf("%s %s v", target, to)
	}
	// The record comes first: the mutated statement can panic.
	arm := "{{.}}Reached()\n" + mutated[0]
	if len(mutated) == 2 {
		needs = append(needs, "ReachedAs")
		arm = fmt.Sprintf("if {{.}}ReachedAs(%s) {\n%s\n} else {\n%s\n}", idNames[0], mutated[0], mutated[1])
	}
	ids := strings.Join(idNames, ", ")
	src := fmt.Sprintf("\n// {{.}}%[1]s is %[2]s %[3]s v.\nfunc {{.}}%[1]s[%[4]s](%[5]s int, %[6]s) {\n\tswitch {{.}}Active {\n\tcase %[5]s:\n%[7]s\n\tdefault:\n\t\t%[2]s %[3]s v\n\t}\n}\n",
		name, target, s.tok, tparams, ids, params, arm)

	return def(name, true, needs, nil, src)
}

// ordered is a comparison helper: idB is CONDITIONALS_BOUNDARY, idN is
// CONDITIONALS_NEGATION, either 0 when that mutant is absent.
func ordered(name, op, boundary, negation string) helperDef {
	return def(name, true, []string{compareHelper}, []string{"cmp"}, `
func {{.}}`+name+`[T {{.}}cmp.Ordered](idB, idN int, l, r T) bool {
	switch {{.}}Active {
	case idB, idN:
		return {{.}}`+name+`Mutant(idB, l, r)
	}
	return l `+op+` r
}

//go:noinline
func {{.}}`+name+`Mutant[T {{.}}cmp.Ordered](idB int, l, r T) bool {
	mutated := l `+negation+` r
	if {{.}}Active == idB {
		mutated = l `+boundary+` r
	}
	{{.}}Compare(func() bool { return mutated != (l `+op+` r) })
	return mutated
}
`)
}

// arith is the helper of a binary operator with one mutant at its sites:
// ARITHMETIC_BASE, or INVERT_BITWISE for a bitwise operator.
func arith(name, constraint, op, mutated string) helperDef {
	needs, differ := []string{constraint, compareHelper}, "l "+mutated+" r != l "+op+" r"
	if constraint == numberHelper {
		needs, differ = append(needs, differHelper), "{{.}}Differ(l "+mutated+" r, l "+op+" r)"
	}

	return def(name, true, needs, nil, `
func {{.}}`+name+`[T {{.}}`+constraint+`](id int, l, r T) T {
	if {{.}}Active == id {
		return {{.}}`+name+`Mutant(l, r)
	}
	return l `+op+` r
}

//go:noinline
func {{.}}`+name+`Mutant[T {{.}}`+constraint+`](l, r T) T {
	{{.}}Compare(func() bool { return `+differ+` })
	return l `+mutated+` r
}
`)
}

// shift is an INVERT_BITWISE helper for a shift, whose count may be of any
// integer type.
func shift(name, op, mutated string) helperDef {
	return def(name, true, []string{integerHelper, compareHelper}, nil, `
func {{.}}`+name+`[T {{.}}Integer, U {{.}}Integer](id int, l T, r U) T {
	if {{.}}Active == id {
		return {{.}}`+name+`Mutant(l, r)
	}
	return l `+op+` r
}

//go:noinline
func {{.}}`+name+`Mutant[T {{.}}Integer, U {{.}}Integer](l T, r U) T {
	{{.}}Compare(func() bool { return l `+mutated+` r != l `+op+` r })
	return l `+mutated+` r
}
`)
}

// HelperSet collects the runtime helpers one package's rewritten files call,
// and generates the file that declares them. The zero value is ready to use.
// It is not safe for concurrent use: give each package its own.
type HelperSet struct {
	used map[string]bool
}

// Use marks the helper name (e.g. "LSS") as needed. An unknown name is a
// rewriter bug, so it panics with ErrUnknownHelper.
func (h *HelperSet) Use(name string) {
	i := slices.IndexFunc(helperDefs, func(d helperDef) bool { return d.public && d.name == name })
	if i < 0 {
		panic(fmt.Errorf("%w: %q (want one of %s)", ErrUnknownHelper, name, helperNames()))
	}
	if h.used == nil {
		h.used = map[string]bool{}
	}
	h.used[name] = true
	for _, n := range helperDefs[i].needs {
		h.used[n] = true
	}
}

// File returns the gofmt-formatted file declaring Active, Reached and the used
// helpers for package pkgName, every identifier and import name starting with
// prefix.
func (h *HelperSet) File(pkgName, prefix string) ([]byte, error) {
	var body bytes.Buffer
	var imports []string
	for _, d := range helperDefs {
		if d.name != "Active" && d.name != "Reached" && !h.used[d.name] {
			continue
		}
		if err := d.template.Execute(&body, prefix); err != nil {
			panic(err) // the templates are fixed and dot is a string: unreachable
		}
		imports = append(imports, d.imports...)
	}
	slices.Sort(imports)
	imports = slices.Compact(imports)

	var out bytes.Buffer
	out.WriteString("// Code generated by gremlins schemata. DO NOT EDIT.\n\npackage " + pkgName + "\n\nimport (\n")
	for _, imp := range imports {
		out.WriteString("\t" + prefix + imp + " \"" + imp + "\"\n")
	}
	out.WriteString(")\n")
	out.Write(body.Bytes())

	src, err := format.Source(out.Bytes())
	if err != nil {
		return out.Bytes(), fmt.Errorf("schemata: helper file for %s: %w", pkgName, err)
	}

	return src, nil
}

// helperNames lists the names Use accepts, for messages.
func helperNames() string {
	var names []string
	for _, d := range helperDefs {
		if d.public {
			names = append(names, d.name)
		}
	}

	return strings.Join(names, ", ")
}
