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

// TestNewRewriterKeepsTheOrder checks which sites are refused because a helper
// would run before a call or a panic that comes first in the original. The site is
// the operator after the mark /**/.
func TestNewRewriterKeepsTheOrder(t *testing.T) {
	t.Parallel()
	const call, panics = "a later call", "another operation"
	const decls = `package p

type node struct{ x int; f [2]int; sub struct{ y int }; next *node }

func (n *node) bump() int { n.x++; return n.x }
func (n node) get() int { return n.x }

var global int

const zero = 0

func g(...any) int { global++; return 1 }

func f(p *node, v node, xs []int, m map[string]int, ma map[any]int, i, j int, u uint, fl float64, ok bool, c chan int, e, e2 any) (r int, b bool) {
	`
	for name, tc := range map[string]struct {
		body    string
		refusal string // empty: placed
	}{
		// A call after a site that reads what it may change.
		"field":                 {body: "r = p.x /**/+ 1 - g()", refusal: call},
		"field, no call":        {body: "r = p.x /**/+ 1"},
		"field, call before":    {body: "r = g() - (p.x /**/+ 1)"},
		"call in the site":      {body: "r = p.x /**/+ g()"},
		"calls on both sides":   {body: "r = (g() /**/+ 1) - g()"},
		"parameter":             {body: "r = i /**/+ 1 - g()"},
		"global":                {body: "r = global /**/+ 1 - g()", refusal: call},
		"constant":              {body: "r = i /**/+ zero - g()"},
		"field of a value":      {body: "r = v.x /**/+ 1 - g()"},
		"nested field":          {body: "r = v.sub.y /**/+ v.next.x - g()", refusal: call},
		"map entry":             {body: "r = m[\"a\"] /**/+ 1 - g()", refusal: call},
		"element":               {body: "r = xs[0] /**/+ 1 - g()", refusal: call},
		"dereference":           {body: "q := &i; r = *q /**/+ 1 - g()", refusal: call},
		"assertion":             {body: "r = e.(int) /**/+ 1 - g()", refusal: call},
		"unary":                 {body: "r = /**/-p.x - g()", refusal: call},
		"receive after":         {body: "r = p.x /**/+ 1 - <-c", refusal: call},
		"function literal":      {body: "g(p.x /**/+ 1, func() int { return g() })"},
		"conversion after":      {body: "r = p.x /**/+ 1 - int(u)"},
		"len after":             {body: "r = p.x /**/+ 1 - len(xs)"},
		"len in the site":       {body: "r = len(xs) /**/+ 1 - g()"},
		"len of a field":        {body: "r = len(p.f[:i]) /**/+ 1 - g()", refusal: call},
		"append after":          {body: "g(p.x /**/+ 1, append(xs, 1))", refusal: call},
		"copy after":            {body: "r = xs[0] /**/+ 1 - copy(xs, xs)", refusal: call},
		"paren call":            {body: "r = p.x /**/+ 1 - (g)()", refusal: call},
		"taken by a call":       {body: "r = g(p.x /**/+ 1) - g()"},
		"beside an argument":    {body: "r = g(p.x /**/+ 1, g())", refusal: call},
		"inside a conversion":   {body: "r = int(p.x /**/+ 1) - g()", refusal: call},
		"left of and":           {body: "b = p.x /**/== 1 && g() > 0"},
		"right of and":          {body: "b = (ok && p.x /**/== 1) == (g() > 0)"},
		"and itself":            {body: "b = (p.x == 1 /**/&& ok) == (g() > 0)"},
		"or itself":             {body: "b = (p.x == 1 /**/|| ok) == (g() > 0)"},
		"in one operand of and": {body: "b = ok && p.x /**/+ 1 > g()", refusal: call},
		"return":                {body: "return p.x /**/+ 1, g() > 0", refusal: call},
		"assignment":            {body: "r, i = p.x /**/+ 1, g()", refusal: call},
		"op assignment":         {body: "xs[p.x /**/+ 1] += g()", refusal: call},
		"index of the stored":   {body: "xs[p.x /**/+ 1] = g()", refusal: call},
		"variable":              {body: "var s, q = p.x /**/+ 1, g(); _, _ = s, q", refusal: call},
		"if":                    {body: "if p.x /**/> 1 { g() }"},
		"if, both":              {body: "if p.x /**/+ 1 > g() { g() }", refusal: call},
		"for":                   {body: "for p.x /**/< 1 { g() }"},
		"switch":                {body: "switch p.x /**/+ 1 { case g(): }"},
		"index statement":       {body: "xs[p.x /**/+ 1]++; g()"},
		"send":                  {body: "c <- p.x /**/+ 1; g()"},
		"send in a select":      {body: "select { case c <- p.x /**/+ 1: g(); default: g() }"},
		"send, a later case":    {body: "select { case c <- p.x /**/+ 1: case c <- g(): }", refusal: call},
		"send, a receive case":  {body: "select { case c <- p.x /**/+ 1: case <-c: }", refusal: call},
		"send in a case body":   {body: "select { case <-c: c <- p.x /**/+ 1; case c <- g(): }"},
		// Variables a call can reach.
		"address taken":          {body: "q := &i; r = i /**/+ 1 - g(q)", refusal: call},
		"address of a part":      {body: "q := &v.f[1]; r = v.x /**/+ 1 - g(q)", refusal: call},
		"address of paren":       {body: "q := &(v); r = v.x /**/+ 1 - g(q)", refusal: call},
		"sliced":                 {body: "s := v.f[:]; r = v.x /**/+ 1 - g(s)", refusal: call},
		"pointer method":         {body: "r = v.x /**/+ 1 - v.bump()", refusal: call},
		"negation is no address": {body: "q := -i; r = i /**/+ 1 - g(q)"},
		"closure assigns":        {body: "h := func() int { i = 2; return 1 }; r = i /**/+ 1 - h()", refusal: call},
		"closure increments":     {body: "h := func() int { i++; return 1 }; r = i /**/+ 1 - h()", refusal: call},
		"closure ranges":         {body: "h := func() int { for i = range xs { }; return 1 }; r = i /**/+ 1 - h()", refusal: call},
		"closure ranges, value":  {body: "h := func() int { for _, i = range xs { }; return 1 }; r = i /**/+ 1 - h()", refusal: call},
		"closure reads":          {body: "h := func() int { return i }; r = i /**/+ 1 - h()"},
		"closure's own variable": {body: "h := func() int { k := 1; k = 2; return k /**/+ 1 - g() }; r = h()"},
		"closure within closure": {body: "h := func() int { k := 1; func() { k = 2 }(); return k /**/+ 1 - g() }; r = h()", refusal: call},
		"assigned outside":       {body: "i = 2; r = i /**/+ 1 - g()"},
		"parameter of closure":   {body: "h := func(k int) int { k++; return k /**/+ 1 - g() }; r = h(1)"},
		// A site that may panic, before a call.
		"division":              {body: "r = i /**// j - g()", refusal: call},
		"division, constant":    {body: "r = i /**// 2 - g()"},
		"division, float":       {body: "g(fl /**// fl, g())"},
		"remainder":             {body: "r = i /**/% j - g()", refusal: call},
		"product, its mutant":   {body: "r = i /**/* j - g()", refusal: call},
		"product by zero":       {body: "r = i /**/* zero - g()", refusal: call},
		"signed shift":          {body: "r = i /**/<< j - g()", refusal: call},
		"signed right shift":    {body: "r = i /**/>> j - g()", refusal: call},
		"unsigned shift":        {body: "r = i /**/<< u - g()"},
		"constant shift":        {body: "r = i /**/<< 2 - g()"},
		"interfaces":            {body: "g(e /**/== e2, g())", refusal: call},
		"interfaces, unequal":   {body: "g(e /**/!= e2, g())", refusal: call},
		"interface and nil":     {body: "g(e /**/== nil, g())"},
		"nil and interface":     {body: "g(nil /**/!= e, g())"},
		"interface and basic":   {body: "g(i /**/== e, g())", refusal: call},
		"pointers":              {body: "g(p /**/== v.next, g())"},
		"channels":              {body: "g(c /**/== c, g())"},
		"inside, an operand":    {body: "r = (i / j) /**/+ 1 - g()", refusal: call},
		"inside, a make":        {body: "r = len(make([]int, i)) /**/+ 1 - g()", refusal: call},
		"inside, a constant op": {body: "r = (i & j) /**/+ 1 - g()"},
		"inside, to an array":   {body: "r = len([2]int(xs)) /**/+ i - g()", refusal: call},
		"inside, array element": {body: "r = [2]int(xs)[0] /**/+ i - g()", refusal: call},
		"inside, a conversion":  {body: "r = len(string([]byte(\"a\"))) /**/+ i - g()"},
		"inside, a call's":      {body: "r = g(i / j) /**/+ 1 - g()"},
		"inside, an and's":      {body: "g((ok && i/j > 0) /**/== ok, g())"},
		"generic function":      {body: "r = len(one[int]()) /**/+ i - len(one[int]())"},
		// A site that may panic, after another operation that may.
		"index, division":       {body: "r = xs[i] + i /**// j", refusal: panics},
		"index, sum":            {body: "r = xs[i] + (i /**/+ j)"},
		"division, index":       {body: "r = i /**// j + xs[i]"},
		"call's index":          {body: "r = g(xs[i]) + i /**// j"},
		"field, division":       {body: "r = p.x + i /**// j", refusal: panics},
		"value field, division": {body: "r = v.x + i /**// j"},
		"map, division":         {body: "r = m[\"a\"] + i /**// j"},
		"any map, division":     {body: "r = ma[e] + i /**// j", refusal: panics},
		"and, division":         {body: "b = xs[i] > 0 && i /**// j > 0"},
		"value then division":   {body: "b = (xs[i] > 0 && ok) == (i /**// j > 0)"},
		"division, then and":    {body: "b = (i /**// j > 0) == (ok && xs[i] > 0)", refusal: call},
		"then and in the left":  {body: "b = (i /**// j > 0) == (xs[i] > 0 && ok)", refusal: call},
		"then a harmless and":   {body: "b = (i /**// j > 0) == (ok && i > 0)"},
		"then a harmless or":    {body: "b = (i /**// j > 0) == (ok || i > 0)"},
		"then a panicking or":   {body: "b = (i /**// j > 0) == (ok || xs[i] > 0)", refusal: call},
		"stored to an element":  {body: "xs[i] = i /**// j"},
		"defined":               {body: "q := i /**// j; _ = q"},
		"added to an element":   {body: "xs[i] += i /**// j", refusal: panics},
		"stored to two":         {body: "xs[i], r = 1, i /**// j", refusal: panics},
		"stored, after another": {body: "xs[i] = xs[j] + i /**// j", refusal: panics},
		"argument":              {body: "g(xs[i], i /**// j)", refusal: panics},
		"dereference first":     {body: "q := &i; r = *q + i /**// j", refusal: panics},
		"assertion first":       {body: "r = e.(int) + i /**// j", refusal: panics},
		"slice first":           {body: "g(xs[i:], i /**// j)", refusal: panics},
		"value method":          {body: "h := p.get; r = h() + i /**// j"},
		"function first":        {body: "g(func() int { return xs[i] }, i /**// j)"},
		"type argument first":   {body: "g(one[int], i /**// j)"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := []byte(decls + tc.body + "\n\treturn\n}\n\nfunc one[T any]() []T { return nil }\n")
			mark := len(decls) + strings.Index(tc.body, "/**/") + len("/**/")
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, "p.go", src)
			sites, _ := discover(f, info)
			for _, s := range sites {
				tn, _ := engine.NewTokenNode(s.Node)
				if fset.Position(tn.TokPos).Offset != mark {
					continue
				}
				_, err := schemata.NewRewriter(info, []*ast.File{f}, testPrefix, &schemata.HelperSet{})(s, func(ast.Node) string { return "x" })
				switch {
				case tc.refusal == "" && err != nil:
					t.Errorf("refused: %v", err)
				case tc.refusal != "" && (!errors.Is(err, schemata.ErrUnsupported) || !strings.Contains(err.Error(), tc.refusal)):
					t.Errorf("got %v, want a refusal for %q", err, tc.refusal)
				}

				return
			}
			t.Fatal("no site at the mark")
		})
	}
}
