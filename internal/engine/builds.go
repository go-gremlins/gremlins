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
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os/exec"
	pathpkg "path"
	"slices"
	"strings"

	"github.com/go-gremlins/gremlins/internal/log"
)

// contextFormat prints the go command's build context, one field after another.
const contextFormat = `{{with context}}{{.GOOS}}|{{.GOARCH}}|{{.CgoEnabled}}|{{join .BuildTags ","}}|{{join .ToolTags ","}}|{{join .ReleaseTags ","}}{{end}}`

// buildContext is what the go command builds the module at root with. It asks
// the go command, since go/build knows nothing of GOFLAGS or go env -w. tags,
// the run's --tags, win over the ones in GOFLAGS.
func buildContext(root, tags string) build.Context {
	ctx := build.Default
	fields, err := goContext(root, tags)
	if err != nil {
		log.Warnf("cannot read the go command's build context, so files are chosen without GOFLAGS: %v\n", err)
		ctx.BuildTags = splitTags(tags)

		return ctx
	}
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = fields[0], fields[1], fields[2] == "true"
	ctx.BuildTags, ctx.ToolTags, ctx.ReleaseTags = splitTags(fields[3]), splitTags(fields[4]), splitTags(fields[5])

	return ctx
}

// goContext returns the fields of contextFormat.
func goContext(root, tags string) ([]string, error) {
	// GOFLAGS may have -json, which go list refuses beside -f.
	args := []string{"list", "-json=false", "-f", contextFormat}
	if tags != "" {
		// An empty -tags would replace the one in GOFLAGS.
		args = append(args, "-tags", tags)
	}
	// unsafe needs no package of the module to load.
	cmd := exec.Command("go", append(args, "unsafe")...) //nolint:gosec // G204: a fixed tool, the tags are the user's
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	fields := strings.Split(strings.TrimSpace(string(out)), "|")
	if want := strings.Count(contextFormat, "|") + 1; len(fields) != want {
		return nil, fmt.Errorf("go list printed %q", out)
	}

	return fields, nil
}

func splitTags(tags string) []string {
	return strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ' ' })
}

// builds reports whether the go command compiles path (slash-separated, in
// the engine's fs.FS) on this platform with the run's tags. A file whose
// header cannot be read is kept.
func (mu *Engine) builds(path string) bool {
	ctx := mu.build()
	ctx.JoinPath = pathpkg.Join
	ctx.OpenFile = func(p string) (io.ReadCloser, error) { return mu.fs.Open(p) }
	ok, err := ctx.MatchFile(pathpkg.Dir(path), pathpkg.Base(path))
	if err != nil {
		return true
	}

	return ok && (ctx.CgoEnabled || !mu.importsC(path))
}

// importsC reports whether path imports "C". The go command leaves such a file
// out when cgo is off, which MatchFile doesn't check.
func (mu *Engine) importsC(path string) bool {
	// A file that can't be read or parsed is kept, as builds does.
	src, _ := fs.ReadFile(mu.fs, path)
	file, _ := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)

	return slices.ContainsFunc(file.Imports, func(i *ast.ImportSpec) bool { return i.Path.Value == `"C"` })
}
