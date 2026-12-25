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
	"go/build"
	"io"
	pathpkg "path"
	"strings"
)

// buildContext is go/build's default context (GOOS, GOARCH, cgo) plus the
// run's comma-separated --tags.
func buildContext(tags string) build.Context {
	ctx := build.Default
	ctx.BuildTags = strings.FieldsFunc(tags, func(r rune) bool { return r == ',' || r == ' ' })

	return ctx
}

// builds reports whether the go command compiles path (slash-separated, in
// the engine's fs.FS) on this platform with the run's tags. A file whose
// header cannot be read is kept.
func (mu *Engine) builds(path string) bool {
	ctx := mu.build
	ctx.JoinPath = pathpkg.Join
	ctx.OpenFile = func(p string) (io.ReadCloser, error) { return mu.fs.Open(p) }
	ok, err := ctx.MatchFile(pathpkg.Dir(path), pathpkg.Base(path))
	if err != nil {
		return true
	}

	return ok
}
