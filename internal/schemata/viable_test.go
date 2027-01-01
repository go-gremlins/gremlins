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
	"context"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestRewritePackageDropsWhatDoesNotCompile hands over every mutant, as the
// engine does with --mutant: one the compiler rejects must not be placed, where
// it would compile, and the others at its site must be.
func TestRewritePackageDropsWhatDoesNotCompile(t *testing.T) {
	t.Parallel()
	testCases := map[string]struct {
		body    string
		dropped []string // "mutator: compiler error"
		placed  []string
	}{
		"duplicate_case": {
			body:    "switch x {\ncase -1:\n\treturn 1\ncase 1:\n\treturn 2\n}\nreturn 0",
			dropped: []string{"INVERT_NEGATIVES: duplicate case", "ARITHMETIC_BASE: duplicate case"},
		},
		"duplicate_map_key": {
			body:    "return map[int]int{-1: 3, 1: 4}[x]",
			dropped: []string{"INVERT_NEGATIVES: duplicate key 1", "ARITHMETIC_BASE: duplicate key 1"},
		},
		// Go refuses a repeated integer, float or string case, not a repeated boolean one.
		"repeated_bool_case": {
			body:   "switch x > 0 {\ncase true:\n\treturn 1\ncase false:\n\treturn 2\n}\nreturn 0",
			placed: []string{"CONDITIONALS_BOUNDARY", "CONDITIONALS_NEGATION", "FLIP_BOOLEANS", "FLIP_BOOLEANS"},
		},
		"duplicate_bool_map_key": {
			body:    "return map[bool]int{true: 3, (false): 4}[x > 0]",
			dropped: []string{"FLIP_BOOLEANS: duplicate key", "FLIP_BOOLEANS: duplicate key"},
			placed:  []string{"CONDITIONALS_BOUNDARY", "CONDITIONALS_NEGATION"},
		},
		"bool_value_of_a_map": {
			body:   "if map[int]bool{1: true, 2: true}[x] == false {\n\treturn 1\n}\nreturn 0",
			placed: []string{"FLIP_BOOLEANS", "FLIP_BOOLEANS", "CONDITIONALS_NEGATION", "FLIP_BOOLEANS"},
		},
		"division_by_zero": {
			body:    "return x / (4 | 1)",
			dropped: []string{"INVERT_BITWISE: invalid operation: division by zero"},
			placed:  []string{"ARITHMETIC_BASE"},
		},
		"index_out_of_bounds": {
			body:    "const k = 4\nvar a [4]int\nreturn a[k&1]",
			dropped: []string{"INVERT_BITWISE: invalid argument: index 5 out of bounds"},
		},
		"index_past_the_length": {
			body:    "var a [4]int\nreturn a[len(a)-1]",
			dropped: []string{"INVERT_NEGATIVES: invalid argument: index 5 out of bounds", "ARITHMETIC_BASE: invalid argument: index 5 out of bounds"},
		},
		"one_of_two_in_a_constant": {
			body:    "var a [4]int\nreturn a[2*2-1]",
			dropped: []string{"INVERT_NEGATIVES: invalid argument: index 5 out of bounds", "ARITHMETIC_BASE: invalid argument: index 5 out of bounds"},
			placed:  []string{"ARITHMETIC_BASE"},
		},
		"one_of_two_at_an_operator": {
			body:    "var a [1]int\nif 2 >= 1 {\n\treturn a[0]\n}\nreturn x * 0",
			dropped: []string{"ARITHMETIC_BASE: invalid operation: division by zero"},
			placed:  []string{"CONDITIONALS_BOUNDARY", "CONDITIONALS_NEGATION"},
		},
		"assignment_by_zero": {
			body:    "x *= 0\nreturn x",
			dropped: []string{"INVERT_ASSIGNMENTS: invalid operation: division by zero"},
			placed:  []string{"REMOVE_SELF_ASSIGNMENTS"},
		},
		"assignment_by_zero_outside_a_block": {
			body:    "if x *= 0; true {\n\treturn 1\n}\nreturn x",
			dropped: []string{"INVERT_ASSIGNMENTS: invalid operation: division by zero"},
			placed:  []string{"REMOVE_SELF_ASSIGNMENTS", "FLIP_BOOLEANS"},
		},
		"shift_count_overflows": {
			body:    "y := int8(x)\ny <<= 128\nreturn int(y)",
			dropped: []string{"REMOVE_SELF_ASSIGNMENTS: cannot use 128"},
			placed:  []string{"INVERT_BITWISE_ASSIGNMENTS"},
		},
		"shift_count_overflows_outside_a_block": {
			body:    "y := uint8(x)\nif y >>= 300; true {\n\treturn 1\n}\nreturn int(y)",
			dropped: []string{"REMOVE_SELF_ASSIGNMENTS: cannot use 300"},
			placed:  []string{"INVERT_BITWISE_ASSIGNMENTS", "FLIP_BOOLEANS"},
		},
		"unused_variable": {
			body:    "n := 0\nn += 1\nreturn x",
			dropped: []string{"REMOVE_SELF_ASSIGNMENTS: declared and not used: n"},
			placed:  []string{"INVERT_ASSIGNMENTS"},
		},
		"unused_variable_outside_a_block": {
			body:    "n := 0\nif (n) |= 1; true {\n\treturn 1\n}\nreturn x",
			dropped: []string{"REMOVE_SELF_ASSIGNMENTS: declared and not used: n"},
			placed:  []string{"INVERT_BITWISE_ASSIGNMENTS", "FLIP_BOOLEANS"},
		},
		"unused_variable_assigned_elsewhere": {
			body:    "n := 0\nn, m := 1, 2\n(n) = m\nfor n = range x {\n}\nfor _, n = range []int{} {\n}\nn += 1\nreturn x",
			dropped: []string{"REMOVE_SELF_ASSIGNMENTS: declared and not used: n"},
			placed:  []string{"INVERT_ASSIGNMENTS"},
		},
		"unused_variable_of_a_type_switch": {
			body:    "switch n := any(x).(type) {\ncase int:\n\tn += 1\n}\nreturn x",
			dropped: []string{"REMOVE_SELF_ASSIGNMENTS: declared and not used"},
			placed:  []string{"INVERT_ASSIGNMENTS"},
		},
		"variable_used_elsewhere": {
			body:   "n, m, s := 0, 0, 0\nn += 1\nm += 1\nm += 1\ns += s\nreturn n",
			placed: []string{"INVERT_ASSIGNMENTS", "REMOVE_SELF_ASSIGNMENTS", "INVERT_ASSIGNMENTS", "REMOVE_SELF_ASSIGNMENTS", "INVERT_ASSIGNMENTS", "REMOVE_SELF_ASSIGNMENTS", "INVERT_ASSIGNMENTS", "REMOVE_SELF_ASSIGNMENTS"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg := loadPkg(t, writeModule(t, map[string][]byte{
				"p.go": []byte("package p\n\nimport \"strings\"\n\nvar _ = strings.ToUpper\n\nfunc F(x int) int {\n" + tc.body + "\n}\n"),
			}), ".")
			sites := discover(pkg.Syntax[0])

			_, placed, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")

			var got []string
			for _, s := range placed {
				got = append(got, mutatorNames(s.Muts)...)
			}
			if !slices.Equal(got, tc.placed) {
				t.Errorf("placed %q, want %q", got, tc.placed)
			}
			if len(dropped) != len(tc.dropped) {
				t.Fatalf("dropped %v, want %q", dropped, tc.dropped)
			}
			for i, d := range dropped {
				mt, msg, _ := strings.Cut(tc.dropped[i], ": ")
				if names := mutatorNames(d.Site.Muts); !slices.Equal(names, []string{mt}) || !strings.Contains(d.Err.Error(), "does not compile: ") || !strings.Contains(d.Err.Error(), msg) {
					t.Errorf("dropped %q for %q, want %q", names, d.Err, tc.dropped[i])
				}
			}
			for _, site := range sites {
				if tn, ok := engine.NewTokenNode(site.Node); !ok || tn.Tok() != site.Tok {
					t.Errorf("the check left %s as %s in the syntax", site.Tok, tn.Tok())
				}
			}
		})
	}
}

// TestDropFailingChecksFew wants no check of an op= on a variable that Go lets go
// unused, or that has another use: each check covers the whole package.
func TestDropFailingChecksFew(t *testing.T) {
	t.Parallel()
	src := "package p\n\nvar g int\n\nfunc F(x int) (r int) {\n\tn := 0\n\tn += 1\n\tn += 1\n\tg += 1\n\tx += 1\n\tr += 1\n\n\treturn\n}\n"
	files, info, err := checkPackage(token.NewFileSet(), map[string][]byte{"p.go": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	checks := 0

	schemata.DropFailing(info, files, discover(files[0]), func() error {
		checks++

		return nil
	})

	if checks != 0 {
		t.Errorf("checked %d mutants, want none", checks)
	}
}

func mutatorNames(muts []schemata.Mutant) []string {
	var out []string
	for _, m := range muts {
		out = append(out, m.Type.String())
	}

	return out
}
