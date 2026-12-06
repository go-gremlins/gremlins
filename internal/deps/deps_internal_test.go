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

package deps

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParse(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		out  string
		pkg  string
		want []string
	}{
		// A -> B -> C. Mutating B can break A, so A is B's dependent; C has no
		// dependents through B because the arrow points the other way.
		"a package is the dependent of everything it imports": {
			out: "m/a|m/b,m/c||\n" +
				"m/b|m/c||\n" +
				"m/c|||\n",
			pkg:  "m/b",
			want: []string{"m/a"},
		},
		"transitive dependents come through Deps, which go list already flattens": {
			out: "m/a|m/b,m/c||\n" +
				"m/b|m/c||\n" +
				"m/c|||\n",
			pkg:  "m/c",
			want: []string{"m/a", "m/b"},
		},
		// The one that is easy to miss: nothing in m/a's own code imports m/b,
		// but its tests do, so a mutation in m/b can break m/a's tests.
		"a package whose TESTS import it is a dependent too": {
			out: "m/a||m/b|\n" +
				"m/b|||\n",
			pkg:  "m/b",
			want: []string{"m/a"},
		},
		"an external test package counts the same way": {
			out: "m/a|||m/b\n" +
				"m/b|||\n",
			pkg:  "m/b",
			want: []string{"m/a"},
		},
		// A test import drags in its own dependencies: m/a's tests import m/b,
		// and m/b uses m/c, so mutating m/c can break m/a's tests.
		"a test import brings its own dependencies with it": {
			out: "m/a||m/b|\n" +
				"m/b|m/c||\n" +
				"m/c|||\n",
			pkg:  "m/c",
			want: []string{"m/a", "m/b"},
		},
		"a package is never its own dependent": {
			out:  "m/a|m/a||\n",
			pkg:  "m/a",
			want: nil,
		},
		// Only module packages are reported: the standard library and the module
		// cache are not things this run can mutate.
		"packages outside the listing are not reported": {
			out:  "m/a|fmt,strings||\n",
			pkg:  "fmt",
			want: nil,
		},
		"a package nothing depends on has no dependents": {
			out:  "m/a|||\nm/b|||\n",
			pkg:  "m/a",
			want: nil,
		},
		"lines that are not package lines are skipped": {
			out:  "go: downloading example.com v1.0.0\nm/a|m/b||\nm/b|||\n",
			pkg:  "m/b",
			want: []string{"m/a"},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if diff := cmp.Diff(tc.want, parse(tc.out).Dependents(tc.pkg)); diff != "" {
				t.Errorf("Dependents(%s) mismatch (-want +got):\n%s", tc.pkg, diff)
			}
		})
	}
}

// TestParseKeepsEveryDependent checks that the package itself and packages
// outside the module do not hide the dependents listed with them. Map order
// is random, so it parses many times to meet them in every order.
func TestParseKeepsEveryDependent(t *testing.T) {
	t.Parallel()

	const out = "m/a|fmt,m/a,m/b,strings||\nm/b|||\n"
	for range 100 {
		if diff := cmp.Diff([]string{"m/a"}, parse(out).Dependents("m/b")); diff != "" {
			t.Fatalf("Dependents(m/b) mismatch (-want +got):\n%s", diff)
		}
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	testCases := map[string]struct {
		buildTags string
		wantArgs  []string
	}{
		"lists the whole module from its root": {
			wantArgs: []string{"go", "list", "-f", listFormat, "./..."},
		},
		"passes the build tags, which decide which imports exist": {
			buildTags: "integration",
			wantArgs:  []string{"go", "list", "-tags", "integration", "-f", listFormat, "./..."},
		},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			var gotArgs []string
			var cmd *exec.Cmd
			g, err := New(func(name string, args ...string) *exec.Cmd {
				gotArgs = append([]string{name}, args...)
				cmd = fakeGoList("m/a|m/b||\nm/b|||\n", false)

				return cmd
			}, root, tc.buildTags)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.wantArgs, gotArgs); diff != "" {
				t.Errorf("command mismatch (-want +got):\n%s", diff)
			}
			if cmd.Dir != root {
				t.Errorf("want go list to run in the module root, ran in %q", cmd.Dir)
			}
			if diff := cmp.Diff([]string{"m/a"}, g.Dependents("m/b")); diff != "" {
				t.Errorf("Dependents mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNewFailsWhenGoListFails(t *testing.T) {
	t.Parallel()

	_, err := New(func(string, ...string) *exec.Cmd {
		return fakeGoList("no Go files", true)
	}, t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "no Go files") {
		t.Errorf("want an error carrying go list's output, got %v", err)
	}
}

// TestGoListProcess stands in for go list when run by fakeGoList.
func TestGoListProcess(*testing.T) {
	if os.Getenv("GO_TEST_PROCESS") != "1" {
		return
	}
	fmt.Fprint(os.Stdout, os.Getenv("GO_LIST_OUT"))
	if os.Getenv("GO_LIST_FAIL") == "true" {
		os.Exit(1)
	}
	os.Exit(0)
}

func fakeGoList(out string, fail bool) *exec.Cmd {
	// #nosec G204 G702 - the test binary re-runs itself
	cmd := exec.Command(os.Args[0], "-test.run=TestGoListProcess")
	cmd.Env = []string{"GO_TEST_PROCESS=1", "GO_LIST_OUT=" + out, fmt.Sprintf("GO_LIST_FAIL=%t", fail)}

	return cmd
}
