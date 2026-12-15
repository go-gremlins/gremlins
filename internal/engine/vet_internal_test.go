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

package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// vetSource is what INVERT_LOGICAL makes of `name == a || name == b`: a
// conjunction of equalities against distinct constants, which compiles but
// which vet's bools analyzer, run by go test, calls "suspect and".
const (
	vetSource = `package vetzoo

const (
	first  = "first"
	second = "second"
)

func IsLabel(name string) bool { return name == first && name == second }
`
	vetTest = `package vetzoo

import "testing"

func TestIsLabel(t *testing.T) {
	if IsLabel("first") {
		t.Fatal("IsLabel reported true for a name that cannot equal both constants")
	}
}
`
	vetSuspectAnd = "suspect and"
	vetOff        = "-vet=off"
)

// TestMutantsAreRunWithVetDisabled runs the mutant both with gremlins' go test
// arguments and without -vet=off, and requires only the latter to fail on vet.
func TestMutantsAreRunWithVetDisabled(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":      "module example.com/vetzoo\n\ngo 1.25\n",
		"zoo.go":      vetSource,
		"zoo_test.go": vetTest,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("writing %s: %v", name, err)
		}
	}

	sut := &mutantExecutor{testExecutionTime: time.Minute}
	args := sut.getTestArgs("", testRun{pkgs: []string{"./..."}})
	if !slices.Contains(args, vetOff) {
		t.Fatalf("gremlins does not pass %s to go test; args were %v", vetOff, args)
	}
	if out, err := goTest(dir, args); err != nil {
		t.Errorf("go test %v rejected a mutant that compiles:\n%s", args, out)
	}

	withVet := slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == vetOff })
	out, err := goTest(dir, withVet)
	if err == nil || !strings.Contains(out, vetSuspectAnd) {
		t.Fatalf("go test %v did not fail on %q, so this test proves nothing:\n%s", withVet, vetSuspectAnd, out)
	}
}

func goTest(dir string, args []string) (string, error) {
	//nolint:gosec // args come from getTestArgs
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()

	return string(out), err
}
