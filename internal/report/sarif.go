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

package report

import (
	"cmp"
	"fmt"
	"go/token"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-gremlins/gremlins/internal/diff"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

const mutationDocs = "https://gremlins.dev/latest/usage/mutations/"

// sarifRules describes each mutator, with the name of its page in the docs.
var sarifRules = map[mutator.Type]struct{ page, title, change string }{
	mutator.ArithmeticBase:           {"arithmetic_base", "Arithmetic base", "Replaces an arithmetic operator with another, such as + with -."},
	mutator.ConditionalsBoundary:     {"conditionals_boundary", "Conditionals boundary", "Moves the boundary of a comparison, such as > to >=."},
	mutator.ConditionalsNegation:     {"conditionals_negation", "Conditionals negation", "Negates a comparison, such as == to !=."},
	mutator.IncrementDecrement:       {"increment_decrement", "Increment decrement", "Swaps ++ and --."},
	mutator.InvertAssignments:        {"invert_assignments", "Invert assignments", "Replaces an arithmetic assignment with another, such as += with -=."},
	mutator.InvertBitwise:            {"invert_bitwise", "Invert bitwise", "Replaces a bitwise operator with another, such as & with |."},
	mutator.InvertBitwiseAssignments: {"invert_bitwise_assignments", "Invert bitwise assignments", "Replaces a bitwise assignment with another, such as &= with |=."},
	mutator.InvertLogical:            {"invert_logical", "Invert logical operators", "Swaps && and ||."},
	mutator.InvertLoopControl:        {"invert_loop", "Invert loop control", "Swaps break and continue."},
	mutator.InvertNegatives:          {"invert_negatives", "Invert negatives", "Replaces a minus sign with a plus, such as -x with +x."},
	mutator.RemoveSelfAssignments:    {"remove_self_assignments", "Remove self-assignments", "Drops the operation from an assignment, such as += to =."},
	mutator.ReturnBool:               {"return_bool", "Return bool", "Replaces a returned bool with true, or with false."},
}

type sarifObject map[string]any

func sarifText(text string) sarifObject {
	return sarifObject{"text": text}
}

// sarifReport is the run's LIVED mutants in the SARIF format.
func (r *reportStatus) sarifReport() sarifObject {
	rules := make([]sarifObject, 0, len(mutator.Types))
	for _, mt := range mutator.Types {
		rules = append(rules, sarifRule(mt))
	}
	dir := r.sarifDir()
	// The workers finish the mutants in another order in each run.
	mutants := slices.SortedFunc(slices.Values(r.results.Mutants), func(a, b mutator.Mutator) int { return cmp.Compare(a.ID(), b.ID()) })
	survivors := []any{}
	for _, m := range mutants {
		if m.Status() == mutator.Lived {
			survivors = append(survivors, sarifResult(dir, m))
		}
	}

	return sarifObject{
		"$schema": "https://json.schemastore.org/sarif-2.1.0.json",
		"version": "2.1.0",
		"runs": []sarifObject{{
			"tool":       sarifObject{"driver": sarifObject{"name": "Gremlins", "rules": rules}},
			"columnKind": "utf16CodeUnits",
			"results":    survivors,
		}},
	}
}

// sarifDir is the directory the mutants' file names are relative to. Code
// scanning reads paths from the root of the repository. Outside one, they start
// at the module root.
func (r *reportStatus) sarifDir() string {
	dir, _ := diff.RepoDir(r.results.Root)

	return filepath.Join(dir, r.results.CallingDir)
}

func sarifRule(mt mutator.Type) sarifObject {
	const help = "The tests pass with this change. Add one that fails with it."
	rule := sarifRules[mt]
	link := mutationDocs + rule.page + "/"

	return sarifObject{
		"id":               mt.String(),
		"shortDescription": sarifText(rule.title),
		"fullDescription":  sarifText(rule.change),
		"helpUri":          link,
		"help": sarifObject{
			"text":     fmt.Sprintf("%s See %s", help, link),
			"markdown": fmt.Sprintf("%s See [%s](%s).", help, rule.title, link),
		},
	}
}

// sarifSource is source code as the text of a message shows it: on one line,
// and escaped where SARIF would read a placeholder, as in T{0}, or a link, as in
// f[i](x).
func sarifSource(src string) string {
	src = strings.Join(strings.Fields(src), " ")
	src = strings.NewReplacer("{", "{{", "}", "}}").Replace(src)
	if strings.Contains(src, "](") {
		src = strings.NewReplacer("[", `\[`, "]", `\]`).Replace(src)
	}

	return src
}

// sarifResult is m as the SARIF report writes it.
func sarifResult(dir string, m mutator.Mutator) any {
	if r, ok := m.(reportedMutant); ok {
		return r.sarif
	}
	change := m.Change()
	// An offset is the one in the file, whatever a //line directive says.
	from := m.Position().Offset
	to := from + len(change.Old.String())
	before, after := change.Old.String(), change.New.String()
	if change.Old == token.ILLEGAL {
		from, to = change.From, change.To
		before, after = sarifSource(string(change.Source[from:to])), sarifSource(change.Text)
	}
	start, end := elementsPosition(change.Source, from), elementsPosition(change.Source, to)
	uri := url.URL{Path: filepath.ToSlash(filepath.Join(dir, change.File))}

	return sarifObject{
		"ruleId":              m.Type().String(),
		"message":             sarifText(fmt.Sprintf("Tests passed after changing %s to %s.", before, after)),
		"partialFingerprints": sarifObject{"primaryLocationLineHash": m.ID()},
		"locations": []sarifObject{{"physicalLocation": sarifObject{
			"artifactLocation": sarifObject{"uri": uri.String()},
			"region": sarifObject{
				"startLine": start.Line, "startColumn": start.Column,
				"endLine": end.Line, "endColumn": end.Column,
			},
		}}},
	}
}
