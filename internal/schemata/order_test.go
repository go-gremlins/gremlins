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
	"errors"
	"go/ast"
	"go/token"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// orderDecls comes before the function orderSource makes of each order case. g
// changes what a call can reach, through change.
const orderDecls = `package p

type node struct{ x int; s string; f [2]int; sub struct{ y int }; next *node }

type raw []byte

func (n *node) bump() int { n.x++; return n.x }
func (n node) get() int { return n.x }
func (n *node) add(d int) int { n.x += d; return n.x }

var global int

const zero = 0

var change = func() {}

func g(...any) int { global++; change(); return 1 }

func one[T any]() []T { return nil }
`

// orderSource returns the function name with the given body.
func orderSource(name, body string) string {
	return "\nfunc " + name + "(p *node, v node, xs []int, bs []byte, rs []rune, m map[string]int, ma map[any]int, i, j int, u uint, " +
		"fl float64, ok bool, c chan int, e, e2 any) (r int, b bool) {\n\t" + body + "\n\treturn\n}\n"
}

// orderCases are statements with an operator, the one after the mark /**/, whose
// helper may run before a call that comes first in the original.
var orderCases = map[string]struct {
	body    string
	refused bool
}{
	// A call after a site that reads what it may change.
	"field":                 {body: "r = p.x /**/+ 1 - g()", refused: true},
	"field, no call":        {body: "r = p.x /**/+ 1"},
	"field, call before":    {body: "r = g() - (p.x /**/+ 1)"},
	"call in the site":      {body: "r = p.x /**/+ g()"},
	"calls on both sides":   {body: "r = (g() /**/+ 1) - g()"},
	"parameter":             {body: "r = i /**/+ 1 - g()"},
	"global":                {body: "r = global /**/+ 1 - g()", refused: true},
	"constant":              {body: "r = i /**/+ zero - g()"},
	"field of a value":      {body: "r = v.x /**/+ 1 - g()"},
	"nested field":          {body: "r = v.sub.y /**/+ v.next.x - g()", refused: true},
	"map entry":             {body: "r = m[\"a\"] /**/+ 1 - g()", refused: true},
	"element":               {body: "r = xs[0] /**/+ 1 - g()", refused: true},
	"dereference":           {body: "q := &i; r = *q /**/+ 1 - g()", refused: true},
	"assertion":             {body: "r = e.(int) /**/+ 1 - g()", refused: true},
	"unary":                 {body: "r = /**/-p.x - g()", refused: true},
	"receive after":         {body: "r = p.x /**/+ 1 - <-c", refused: true},
	"function literal":      {body: "g(p.x /**/+ 1, func() int { return g() })"},
	"conversion after":      {body: "r = p.x /**/+ 1 - int(u)"},
	"len after":             {body: "r = p.x /**/+ 1 - len(xs)"},
	"len in the site":       {body: "r = len(xs) /**/+ 1 - g()"},
	"len of a field":        {body: "r = len(p.f[:i]) /**/+ 1 - g()", refused: true},
	"append after":          {body: "g(p.x /**/+ 1, append(xs, 1))", refused: true},
	"copy after":            {body: "r = xs[0] /**/+ 1 - copy(xs, xs)", refused: true},
	"paren call":            {body: "r = p.x /**/+ 1 - (g)()", refused: true},
	"taken by a call":       {body: "r = g(p.x /**/+ 1) - g()"},
	"beside an argument":    {body: "r = g(p.x /**/+ 1, g())", refused: true},
	"inside a conversion":   {body: "r = int(p.x /**/+ 1) - g()", refused: true},
	"left of and":           {body: "b = p.x /**/== 1 && g() > 0"},
	"right of and":          {body: "b = (ok && p.x /**/== 1) == (g() > 0)"},
	"and itself":            {body: "b = (p.x == 1 /**/&& ok) == (g() > 0)"},
	"or itself":             {body: "b = (p.x == 1 /**/|| ok) == (g() > 0)"},
	"in one operand of and": {body: "b = ok && p.x /**/+ 1 > g()", refused: true},
	"return":                {body: "return p.x /**/+ 1, g() > 0", refused: true},
	"assignment":            {body: "r, i = p.x /**/+ 1, g()", refused: true},
	"op assignment":         {body: "xs[p.x /**/+ 1] += g()", refused: true},
	"index of the stored":   {body: "xs[p.x /**/+ 1] = g()", refused: true},
	"variable":              {body: "var s, q = p.x /**/+ 1, g(); _, _ = s, q", refused: true},
	"if":                    {body: "if p.x /**/> 1 { g() }"},
	"if, both":              {body: "if p.x /**/+ 1 > g() { g() }", refused: true},
	"for":                   {body: "for p.x /**/< 1 { g() }"},
	"switch":                {body: "switch p.x /**/+ 1 { case g(): }"},
	"index statement":       {body: "xs[p.x /**/+ 1]++; g()"},
	"send":                  {body: "c <- p.x /**/+ 1; g()"},
	"send in a select":      {body: "select { case c <- p.x /**/+ 1: g(); default: g() }"},
	"send, a later case":    {body: "select { case c <- p.x /**/+ 1: case c <- g(): }", refused: true},
	"send, a receive case":  {body: "select { case c <- p.x /**/+ 1: case <-c: }", refused: true},
	"send in a case body":   {body: "select { case <-c: c <- p.x /**/+ 1; case c <- g(): }"},
	"argument of a method":  {body: "r = p.add(p.x /**/+ 1)"},
	"method value":          {body: "g(p.x /**/+ 1, p.add)"},
	"field through a value": {body: "r = v.next.x /**/+ 1 - g()", refused: true},
	// A string made from a slice reads its memory. The compiler makes a len in
	// order with the calls.
	"string of bytes":        {body: "b = (string(bs) /**/== \"x\") == (g() > 0)", refused: true},
	"string of runes":        {body: "b = (string(rs) /**/== \"x\") == (g() > 0)", refused: true},
	"string of a number":     {body: "b = (string(rune(i)) /**/== \"x\") == (g() > 0)"},
	"string of a string":     {body: "b = (string(\"x\"+v.s) /**/== \"x\") == (g() > 0)"},
	"bytes as bytes":         {body: "r = len(raw(bs)) /**/+ 1 - g()"},
	"bytes as any":           {body: "g(any(bs) /**/== nil, g())"},
	"string of a type param": {body: "return text(bs)\n}\n\nfunc text[T ~[]byte](t T) (r int, b bool) {\n\tb = (string(t) /**/== \"x\") == (g() > 0)", refused: true},
	"to a type param":        {body: "return as[string](bs)\n}\n\nfunc as[T ~string](bs []byte) (r int, b bool) {\n\tb = (T(bs) /**/== \"x\") == (g() > 0)", refused: true},
	"number of a type param": {body: "return 0, num(i)\n}\n\nfunc num[T ~int](t T) (b bool) {\n\tb = (float64(t) /**/== 1) == (g() > 0)"},
	"len of a map":           {body: "r = len(m) /**/+ 1 - g()"},
	"len of a channel":       {body: "r = len(c) /**/+ 1 - g()"},
	"len of a type param":    {body: "return size(m), false\n}\n\nfunc size[T ~map[string]int](t T) (r int) {\n\tr = len(t) /**/+ 1 - g()"},
	"len of a string":        {body: "r = len(v.s) /**/+ 1 - g()"},
	"cap":                    {body: "r = cap(c) /**/+ 1 - g()"},
	// Variables a call can reach.
	"address taken":          {body: "q := &i; r = i /**/+ 1 - g(q)", refused: true},
	"address of a part":      {body: "q := &v.f[1]; r = v.x /**/+ 1 - g(q)", refused: true},
	"address of paren":       {body: "q := &(v); r = v.x /**/+ 1 - g(q)", refused: true},
	"sliced":                 {body: "s := v.f[:]; r = v.x /**/+ 1 - g(s)", refused: true},
	"pointer method":         {body: "r = v.x /**/+ 1 - v.bump()", refused: true},
	"negation is no address": {body: "q := -i; r = i /**/+ 1 - g(q)"},
	"closure assigns":        {body: "h := func() int { i = 2; return 1 }; r = i /**/+ 1 - h()", refused: true},
	"closure increments":     {body: "h := func() int { i++; return 1 }; r = i /**/+ 1 - h()", refused: true},
	"closure ranges":         {body: "h := func() int { for i = range xs { }; return 1 }; r = i /**/+ 1 - h()", refused: true},
	"closure ranges, value":  {body: "h := func() int { for _, i = range xs { }; return 1 }; r = i /**/+ 1 - h()", refused: true},
	"closure reads":          {body: "h := func() int { return i }; r = i /**/+ 1 - h()"},
	"closure's own variable": {body: "h := func() int { k := 1; k = 2; return k /**/+ 1 - g() }; r = h()"},
	"closure within closure": {body: "h := func() int { k := 1; func() { k = 2 }(); return k /**/+ 1 - g() }; r = h()", refused: true},
	"assigned outside":       {body: "i = 2; r = i /**/+ 1 - g()"},
	"parameter of closure":   {body: "h := func(k int) int { k++; return k /**/+ 1 - g() }; r = h(1)"},
	// A site that may panic, before a call.
	"division":              {body: "r = i /**// j - g()", refused: true},
	"division, constant":    {body: "r = i /**// 2 - g()"},
	"division, float":       {body: "g(fl /**// fl, g())"},
	"remainder":             {body: "r = i /**/% j - g()", refused: true},
	"product, its mutant":   {body: "r = i /**/* j - g()", refused: true},
	"product by zero":       {body: "r = i /**/* zero - g()", refused: true},
	"signed shift":          {body: "r = i /**/<< j - g()", refused: true},
	"signed right shift":    {body: "r = i /**/>> j - g()", refused: true},
	"unsigned shift":        {body: "r = i /**/<< u - g()"},
	"constant shift":        {body: "r = i /**/<< 2 - g()"},
	"interfaces":            {body: "g(e /**/== e2, g())", refused: true},
	"interfaces, unequal":   {body: "g(e /**/!= e2, g())", refused: true},
	"interface and nil":     {body: "g(e /**/== nil, g())"},
	"nil and interface":     {body: "g(nil /**/!= e, g())"},
	"interface and basic":   {body: "g(i /**/== e, g())", refused: true},
	"pointers":              {body: "g(p /**/== v.next, g())"},
	"channels":              {body: "g(c /**/== c, g())"},
	"inside, an operand":    {body: "r = (i / j) /**/+ 1 - g()", refused: true},
	"inside, a make":        {body: "r = len(make([]int, i)) /**/+ 1 - g()", refused: true},
	"inside, a constant op": {body: "r = (i & j) /**/+ 1 - g()"},
	"inside, to an array":   {body: "r = len([2]int(xs)) /**/+ i - g()", refused: true},
	"inside, array element": {body: "r = [2]int(xs)[0] /**/+ i - g()", refused: true},
	"inside, a conversion":  {body: "r = len(string([]byte(\"a\"))) /**/+ i - g()", refused: true},
	"inside, a call's":      {body: "r = g(i / j) /**/+ 1 - g()"},
	"inside, an and's":      {body: "g((ok && i/j > 0) /**/== ok, g())"},
	"generic function":      {body: "r = len(one[int]()) /**/+ i - len(one[int]())"},
	// Which of two panics comes first does not matter.
	"index, division":       {body: "r = xs[i] + i /**// j"},
	"index, sum":            {body: "r = xs[i] + (i /**/+ j)"},
	"division, index":       {body: "r = i /**// j + xs[i]"},
	"call's index":          {body: "r = g(xs[i]) + i /**// j"},
	"field, division":       {body: "r = p.x + i /**// j"},
	"value field, division": {body: "r = v.x + i /**// j"},
	"map, division":         {body: "r = m[\"a\"] + i /**// j"},
	"any map, division":     {body: "r = ma[e] + i /**// j"},
	"and, division":         {body: "b = xs[i] > 0 && i /**// j > 0"},
	"value then division":   {body: "b = (xs[i] > 0 && ok) == (i /**// j > 0)"},
	"division, then and":    {body: "b = (i /**// j > 0) == (ok && xs[i] > 0)"},
	"then and in the left":  {body: "b = (i /**// j > 0) == (xs[i] > 0 && ok)"},
	"then a harmless and":   {body: "b = (i /**// j > 0) == (ok && i > 0)"},
	"then a harmless or":    {body: "b = (i /**// j > 0) == (ok || i > 0)"},
	"then a panicking or":   {body: "b = (i /**// j > 0) == (ok || xs[i] > 0)"},
	"stored to an element":  {body: "xs[i] = i /**// j"},
	"defined":               {body: "q := i /**// j; _ = q"},
	"added to an element":   {body: "xs[i] += i /**// j"},
	"stored to two":         {body: "xs[i], r = 1, i /**// j"},
	"stored, after another": {body: "xs[i] = xs[j] + i /**// j"},
	"argument":              {body: "g(xs[i], i /**// j)"},
	"dereference first":     {body: "q := &i; r = *q + i /**// j"},
	"assertion first":       {body: "r = e.(int) + i /**// j"},
	"slice first":           {body: "g(xs[i:], i /**// j)"},
	"value method":          {body: "h := p.get; r = h() + i /**// j"},
	"function first":        {body: "g(func() int { return xs[i] }, i /**// j)"},
	"type argument first":   {body: "g(one[int], i /**// j)"},
}

// TestNewRewriterKeepsTheOrder checks which of the order cases are refused.
func TestNewRewriterKeepsTheOrder(t *testing.T) {
	t.Parallel()
	for name, tc := range orderCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := orderDecls + orderSource("f", tc.body)
			mark := strings.Index(src, "/**/") + len("/**/")
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, "p.go", []byte(src))
			sites, _ := discover(f, info)
			for _, s := range sites {
				tn, _ := engine.NewTokenNode(s.Node)
				if fset.Position(tn.TokPos).Offset != mark {
					continue
				}
				_, err := schemata.NewRewriter(info, []*ast.File{f}, testPrefix, &schemata.HelperSet{})(s, func(ast.Node) string { return "x" })
				if tc.refused != errors.Is(err, schemata.ErrUnsupported) || !tc.refused && err != nil || tc.refused && !strings.Contains(err.Error(), "a later call") {
					t.Errorf("got %v, want a refusal for a later call: %t", err, tc.refused)
				}

				return
			}
			t.Fatal("no site at the mark")
		})
	}
}
