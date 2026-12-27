/*
 * Copyright 2022 The Gremlins Authors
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
	"fmt"
	"strings"

	"github.com/aymanbagabas/go-udiff"

	"github.com/go-gremlins/gremlins/internal/log"
	"github.com/go-gremlins/gremlins/internal/mutator"
)

// MutantDiff logs the unified diff between the original and mutated code snippets.
// This function uses the log package in gremlins to write to the
// chosen io.Writer, so it is necessary to call log.Init before
// the report generation.
func MutantDiff(m mutator.Mutator) {
	diff, err := generateDiff(m)
	if err != nil {
		log.Errorf("failed to generate diff for mutant: %s", err.Error())

		return
	}
	for _, line := range diff {
		switch line[0] {
		case '-':
			line = fgRed(line)
		case '+':
			line = fgGreen(line)
		default:
			line = fgHiBlack(line)
		}
		log.Infof("%s%s\n", padding(m.Status()), line)
	}
}

// changedLines returns the lines the mutant rewrites, before and after, or
// empty strings when it was never applied.
func changedLines(m mutator.Mutator) (string, string) {
	// A diff of two in-memory snippets has nothing to fail on.
	diff, _ := generateDiff(m)
	var original, mutated []string
	for _, line := range diff {
		switch line[0] {
		// A CRLF file's \r is no part of the code.
		case '-':
			original = append(original, strings.TrimSuffix(line[1:], "\r"))
		case '+':
			mutated = append(mutated, strings.TrimSuffix(line[1:], "\r"))
		}
	}

	return strings.Join(original, "\n"), strings.Join(mutated, "\n")
}

// generateDiff returns the lines of the unified diff between the snippets of
// a mutant, without headers, or none if no diff is available.
func generateDiff(m mutator.Mutator) ([]string, error) {
	original := m.OrigSnippet()
	mutated := m.MutatedSnippet()
	if len(original) == 0 || len(mutated) == 0 {
		return nil, nil
	}

	diffText, err := udiff.ToUnified("Original", "Mutated", string(original), udiff.Bytes(original, mutated), 3)
	if err != nil {
		return nil, fmt.Errorf("failed to generate diff: %w", err)
	}

	lines := strings.Split(diffText, "\n")
	diffBuilder := make([]string, 0, len(lines))
	for _, line := range lines {
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "---"):
			continue
		case strings.HasPrefix(line, "+++"):
			continue
		case strings.HasPrefix(line, "@@"):
			continue
		case strings.Contains(line, "No newline at end of file"):
			continue
		default:
			diffBuilder = append(diffBuilder, line)
		}
	}

	return diffBuilder, nil
}
