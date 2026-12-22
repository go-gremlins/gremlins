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
	"go/token"
	"testing"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// assignMutators are the mutators with a statement form.
var assignMutators = []mutator.Type{
	mutator.InvertAssignments, mutator.InvertBitwiseAssignments, mutator.RemoveSelfAssignments,
}

// TestAssignMutationsMatchEngine holds the statement forms' table to the
// engine's: for every assignment mutator and every token, both rewrite it to
// the same token, or neither applies.
func TestAssignMutationsMatchEngine(t *testing.T) {
	t.Parallel()
	for _, mt := range assignMutators {
		for tok := token.ILLEGAL; tok <= token.TILDE; tok++ {
			want, wok := engine.TokenMutation(mt, tok)
			got, gok := schemata.AssignMutation(mt, tok)
			if got != want || gok != wok {
				t.Errorf("%s %s: statement forms rewrite to %s (%v), engine to %s (%v)", mt, tok, got, gok, want, wok)
			}
		}
	}
}

// TestConstMutationsMatchEngine is TestAssignMutationsMatchEngine for the
// operators of constants.
func TestConstMutationsMatchEngine(t *testing.T) {
	t.Parallel()
	for _, mt := range formsMutators {
		if mt == mutator.IncrementDecrement {
			continue
		}
		for tok := token.ILLEGAL; tok <= token.TILDE; tok++ {
			want, wok := engine.TokenMutation(mt, tok)
			got, gok := schemata.ConstMutation(mt, tok)
			if got != want || gok != wok {
				t.Errorf("%s %s: constants rewrite to %s (%v), engine to %s (%v)", mt, tok, got, gok, want, wok)
			}
		}
	}
}

// TestNewRewriterAssign is TestNewRewriter for the op= statement forms.
func TestNewRewriterAssign(t *testing.T) {
	t.Parallel()
	ia := mutator.InvertAssignments
	ib := mutator.InvertBitwiseAssignments
	rs := mutator.RemoveSelfAssignments
	cases := map[string]rewriterCase{
		"add_block":            {src: "func f(x, y int) { x += y }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia, rs}, want: "switch _zzActive { case 1: _zzReached(); x -= y; case 2: _zzReached(); x = y; default: x += y }"},
		"rem_block_remove":     {src: "func f(x, y int) { x %= y }", tok: token.REM_ASSIGN, muts: []mutator.Type{rs}, want: "switch _zzActive { case 1: _zzReached(); x = y; default: x %= y }"},
		"and_block":            {src: "func f(x, y int) { x &= /* c */ y }", tok: token.AND_ASSIGN, muts: []mutator.Type{ib, rs}, want: "switch _zzActive { case 2: _zzReached(); x = /* c */ y; case 1: _zzReached(); x |= /* c */ y; default: x &= /* c */ y }"},
		"andnot_block":         {src: "func f(x, y int) { x &^= y }", tok: token.AND_NOT_ASSIGN, muts: []mutator.Type{ib}, want: "switch _zzActive { case 1: _zzReached(); x &= y; default: x &^= y }"},
		"string_block":         {src: "func f(s, t string) { s += t }", tok: token.ADD_ASSIGN, muts: []mutator.Type{rs}, want: "switch _zzActive { case 1: _zzReached(); s = t; default: s += t }"},
		"generic_block":        {src: "func f[T ~int | ~string](x, y T) { x += y }", tok: token.ADD_ASSIGN, muts: []mutator.Type{rs}, want: "switch _zzActive { case 1: _zzReached(); x = y; default: x += y }"},
		"case_body":            {src: "func f(x int) { switch { case x > 0: x += 1 } }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia}, want: "switch _zzActive { case 1: _zzReached(); x -= 1; default: x += 1 }"},
		"comm_body":            {src: "func f(x int) { select { default: x *= 2 } }", tok: token.MUL_ASSIGN, muts: []mutator.Type{ia}, want: "switch _zzActive { case 1: _zzReached(); x /= 2; default: x *= 2 }"},
		"labelled":             {src: "func f(x int) int { goto L\nL:\n\tx -= 1\n\treturn x }", tok: token.SUB_ASSIGN, muts: []mutator.Type{ia}, want: "switch _zzActive { case 1: _zzReached(); x += 1; default: x -= 1 }"},
		"block_multiline":      {src: "func f(x, y int) {\n\tx +=\n\t\ty\n}", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia, rs}, want: "_zzADDAssign(1, 2, &x,\n\t\ty)"},
		"float_mul_helper":     {src: "func f(x, y float64) { for z := 0.0; z < 1; z += x * y {} }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia, rs}, refusal: "floating-point += of a *"},
		"float_neg_mul_helper": {src: "func f(x, y float64) { for z := 0.0; z < 1; z -= -(x * y) {} }", tok: token.SUB_ASSIGN, muts: []mutator.Type{ia, rs}, refusal: "floating-point -= of a *"},
		"float_conv_helper":    {src: "func f(x, y float64) { for z := 0.0; z < 1; z += float64(x * y) {} }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia, rs}, want: "_zzADDAssign(1, 2, &z, float64(x * y))"},
		"float_mul_block":      {src: "func f(x, y, z float64) { z += x * y }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia, rs}, want: "switch _zzActive { case 1: _zzReached(); z -= x * y; case 2: _zzReached(); z = x * y; default: z += x * y }"},
		"for_post":             {src: "func f() { for i := 0; i < 3; i += 2 {} }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia, rs}, want: "_zzADDAssign(1, 2, &i, 2)"},
		"for_init":             {src: "func f(x float64) { for x /= 2; ; { break } }", tok: token.QUO_ASSIGN, muts: []mutator.Type{ia}, want: "_zzQUOAssign(1, 0, &x, 2)"},
		"if_init":              {src: "func f(x int) bool { if x %= 3; x > 0 { return true }; return false }", tok: token.REM_ASSIGN, muts: []mutator.Type{rs, ia}, want: "_zzREMAssign(2, 1, &x, 3)"},
		"switch_init_map":      {src: "func f(m map[string]uint, k string) { switch m[k] ^= 1; {} }", tok: token.XOR_ASSIGN, muts: []mutator.Type{rs, ib}, want: "_zzXORAssignMap(1, 2, m, k, 1)"},
		"type_switch_init":     {src: "func f(x int, v any) { switch x |= 1; v.(type) {} }", tok: token.OR_ASSIGN, muts: []mutator.Type{ib}, want: "_zzORAssign(0, 1, &x, 1)"},
		"simple_string":        {src: "func f(s string) { if s += \"x\"; s != \"\" {} }", tok: token.ADD_ASSIGN, muts: []mutator.Type{rs}, want: "_zzADDAssignStr(1, &s, \"x\")"},
		"simple_string_map":    {src: "type ns map[int]string\nfunc f(m ns) { if m[0] += \"x\"; true {} }", tok: token.ADD_ASSIGN, muts: []mutator.Type{rs}, want: "_zzADDAssignStrMap(1, m, 0, \"x\")"},
		"simple_shl_same":      {src: "func f(x, n uint) { for ; x < 9; x <<= n {} }", tok: token.SHL_ASSIGN, muts: []mutator.Type{rs, ib}, want: "_zzSHLAssign(1, 2, &x, n)"},
		"simple_shl_const":     {src: "func f(x int8) { for ; x < 9; x <<= 1 {} }", tok: token.SHL_ASSIGN, muts: []mutator.Type{rs, ib}, want: "_zzSHLAssign(1, 2, &x, 1)"},
		"simple_shr_mixed":     {src: "func f(x uint64, n uint8) { for ; x > 0; x >>= n {} }", tok: token.SHR_ASSIGN, muts: []mutator.Type{ib}, want: "_zzSHRAssignX(1, &x, n)"},
		"simple_shl_map":       {src: "func f(m map[int]int, n uint8) { for ; m[0] < 9; m[0] <<= n {} }", tok: token.SHL_ASSIGN, muts: []mutator.Type{ib}, want: "_zzSHLAssignXMap(1, m, 0, n)"},
		"simple_named":         {src: "type c float32\nfunc f(x c) { if x *= 2; x > 0 {} }", tok: token.MUL_ASSIGN, muts: []mutator.Type{ia, rs}, want: "_zzMULAssign(1, 2, &x, 2)"},
		"nested_lhs":           {src: "func f(a []int, i int) { for ; ; a[i+1] -= 1 {} }", tok: token.SUB_ASSIGN, muts: []mutator.Type{ia}, want: "_zzSUBAssign(1, 0, &a[i+1], 1)"},
		// Refused: a mutant whose arm would not compile, a foreign mutator,
		// and an operand neither form can reach.
		"string_invert":       {src: "func f(s, t string) { s += t }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia, rs}, refusal: "INVERT_ASSIGNMENTS"},
		"generic_invert":      {src: "func f[T ~int | ~string](x, y T) { x += y }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia}, refusal: "INVERT_ASSIGNMENTS"},
		"shl_mixed_remove":    {src: "func f(x uint64, n uint8) { x <<= n }", tok: token.SHL_ASSIGN, muts: []mutator.Type{rs}, refusal: "REMOVE_SELF_ASSIGNMENTS"},
		"shl_float_count":     {src: "func f(x int) { for ; ; x <<= 2.0 {} }", tok: token.SHL_ASSIGN, muts: []mutator.Type{ib}},
		"wrong_mutator":       {src: "func f(x, y int) { x %= y }", tok: token.REM_ASSIGN, muts: []mutator.Type{ib}},
		"generic_map_simple":  {src: "func f[M ~map[string]int](m M) { for ; ; m[\"a\"] += 1 {} }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia}, refusal: "op-assign in a simple statement, neither addressable nor a map entry"},
		"generic_map_multiln": {src: "func f[M ~map[string]int](m M) {\n\tm[\"a\"] +=\n\t\t1\n}", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia}, refusal: "neither addressable nor a map entry"},
		"simple_generic_str":  {src: "func f[T ~int | ~string](x, y T) { for ; ; x += y {} }", tok: token.ADD_ASSIGN, muts: []mutator.Type{rs}},
		"no_files":            {src: "func f(x, y int) { x += y }", tok: token.ADD_ASSIGN, muts: []mutator.Type{ia}, noFiles: true},
	}
	runRewriterCases(t, cases)
}

// TestNewRewriterBranch is TestNewRewriter for the break and continue form.
func TestNewRewriterBranch(t *testing.T) {
	t.Parallel()
	lc := mutator.InvertLoopControl
	cases := map[string]rewriterCase{
		"break_in_for":      {src: "func f() { for { break } }", tok: token.BREAK, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { continue } else { break }"},
		"continue_in_for":   {src: "func f(x int) { for x < 3 { continue } }", tok: token.CONTINUE, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { break } else { continue }"},
		"break_in_range":    {src: "func f(s []int) { for range s { break } }", tok: token.BREAK, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { continue } else { break }"},
		"break_switch_loop": {src: "func f(x int) { for { switch x { case 1: break } } }", tok: token.BREAK, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { continue } else { break }"},
		"break_select_loop": {src: "func f() { for { select { default: break } } }", tok: token.BREAK, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { continue } else { break }"},
		"label_break_loop":  {src: "func f() {\nL:\n\tfor { break L } }", tok: token.BREAK, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { continue L } else { break L }"},
		"label_continue":    {src: "func f() {\nL:\n\tfor { for { continue L } } }", tok: token.CONTINUE, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { break L } else { continue L }"},
		// Refused: a break whose continue would not compile, a goto, a foreign
		// mutator, and a site token that is not the node's.
		"break_outside_loop":    {src: "func f(x int) { switch x { case 1: break } }", tok: token.BREAK, muts: []mutator.Type{lc}, refusal: "no loop continues"},
		"break_loop_in_funclit": {src: "func f() { for { _ = func() { switch { default: break } } } }", tok: token.BREAK, muts: []mutator.Type{lc}, refusal: "no loop continues"},
		"label_break_switch":    {src: "func f(x int) {\nL:\n\tswitch x { case 1: break L } }", tok: token.BREAK, muts: []mutator.Type{lc}, refusal: "no loop continues"},
		"break_labelled_switch": {src: "func f(x int) {\n\tfor {\n\tL:\n\t\tswitch x { case 1: break }\n\t\tgoto L\n\t}\n}", tok: token.BREAK, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { continue } else { break }"},
		"label_break_other":     {src: "func f() {\nL:\n\tfor { for { break L } }\n}", tok: token.BREAK, muts: []mutator.Type{lc}, want: "if _zzXor(1, false) { continue L } else { break L }"},
		"goto":                  {src: "func f() {\nL:\n\tgoto L }", tok: token.GOTO, muts: []mutator.Type{lc}, refusal: "branch statement goto"},
		"wrong_mutator":         {src: "func f() { for { break } }", tok: token.BREAK, muts: []mutator.Type{mutator.InvertLogical}},
		"wrong_site_token":      {src: "func f() { for { break } }", tok: token.BREAK, siteTok: token.CONTINUE, muts: []mutator.Type{lc}},
		"no_files":              {src: "func f() { for { break } }", tok: token.BREAK, muts: []mutator.Type{lc}, noFiles: true},
	}
	runRewriterCases(t, cases)
}
