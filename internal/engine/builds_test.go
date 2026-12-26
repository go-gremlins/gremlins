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

package engine_test

import (
	"context"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
)

// TestSkipsFilesTheBuildExcludes requires no mutants from files the go
// command would not compile on this platform, by file name or //go:build
// line; a file built only with a tag is mutated when --tags names it.
func TestSkipsFilesTheBuildExcludes(t *testing.T) {
	f, _ := os.Open("testdata/fixtures/geq_go")
	file, _ := io.ReadAll(f)
	otherOS, otherArch := "windows", "s390x"
	if runtime.GOOS == otherOS {
		otherOS = "linux"
	}
	if runtime.GOARCH == otherArch {
		otherArch = "amd64"
	}
	constrained := func(expr string) *fstest.MapFile {
		return &fstest.MapFile{Data: append([]byte("//go:build "+expr+"\n\n"), file...)}
	}
	sys := fstest.MapFS{
		"built.go":                          {Data: file},
		"thisos_" + runtime.GOOS + ".go":    {Data: file},
		"otheros_" + otherOS + ".go":        {Data: file},
		"otherarch_" + otherArch + ".go":    {Data: file},
		"_underscore.go":                    {Data: file},
		"nested/otheros_" + otherOS + ".go": {Data: file},
		"constrained_other.go":              constrained(otherOS),
		"constrained_this.go":               constrained(runtime.GOOS),
		"tagged.go":                         constrained("gremlinstag"),
	}
	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}

	testCases := map[string]struct {
		tags string
		want []string
	}{
		"no_tags":   {want: []string{"built.go", "constrained_this.go", "thisos_" + runtime.GOOS + ".go"}},
		"with_tags": {tags: "other,gremlinstag", want: []string{"built.go", "constrained_this.go", "tagged.go", "thisos_" + runtime.GOOS + ".go"}},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			viperSet(map[string]any{configuration.UnleashDryRunKey: true, configuration.UnleashTagsKey: tc.tags})
			defer viperReset()
			mut := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))
			res := mut.Run(context.Background())

			var got []string
			for _, m := range res.Mutants {
				if name := m.Position().Filename; !slices.Contains(got, name) {
					got = append(got, name)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("mutated files = %s, want %s", strings.Join(got, ", "), strings.Join(tc.want, ", "))
			}
		})
	}
}
