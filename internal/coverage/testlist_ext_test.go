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

package coverage_test

import (
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/go-gremlins/gremlins/internal/coverage"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

func TestBuildTestMapKeepsTestsHiddenByTestMainOutput(t *testing.T) {
	testCases := map[string]struct {
		before string
		after  string
	}{
		"output without a newline before the tests": {before: "starting..."},
		"output without a newline after the tests":  {after: "finished"},
		"ordinary diagnostic lines":                 {before: "starting TestCheck\n", after: "finished\n"},
		"no output":                                 {},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			files := map[string]string{
				"go.mod": "module example.org/m\n\ngo 1.22\n",
				"f.go":   "package m\n\nfunc F(x int) int {\n\treturn x + 1\n}\n",
				"f_test.go": fmt.Sprintf(`package m

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	fmt.Print(%s)
	code := m.Run()
	fmt.Print(%s)
	os.Exit(code)
}

func TestCheck(t *testing.T) {
	if F(1) != 2 {
		t.Fail()
	}
}

func TestTouch(t *testing.T) { F(1) }
`, strconv.Quote(tc.before), strconv.Quote(tc.after)),
			}
			for file, data := range files {
				if err := os.WriteFile(filepath.Join(root, file), []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(root)
			cache := t.TempDir()
			for range 2 {
				cov := coverage.New(t.TempDir(), gomodule.GoModule{Name: "example.org/m", Root: root, CallingDir: "."},
					coverage.WithTestMapCacheDir(cache))
				tm, err := cov.BuildTestMap()
				if err != nil {
					t.Fatal(err)
				}
				if !tm.Mapped("example.org/m") {
					t.Fatal("expected the package to be mapped")
				}
				var got []string
				for _, id := range tm.TestsFor(token.Position{Filename: "f.go", Line: 4, Column: 2}) {
					got = append(got, id.Name)
				}
				want := []string{"TestCheck", "TestTouch"}
				if !slices.Equal(got, want) {
					t.Errorf("tests covering F = %v, want %v", got, want)
				}
			}
		})
	}
}
