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

package engine_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// unreadableDir is an fs.FS whose ReadDir fails for one directory.
type unreadableDir struct {
	fstest.MapFS
	dir string
}

var errNoListing = errors.New("permission denied")

func (u unreadableDir) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == u.dir {
		return nil, errNoListing
	}

	return u.MapFS.ReadDir(name)
}

func walkRun(t *testing.T, dir string) (int, string, error) {
	t.Helper()
	src := []byte("package p\n\nfunc F(a, b int) bool { return a > b }\n")
	sys := unreadableDir{MapFS: fstest.MapFS{"ok/ok.go": {Data: src}, "locked/l.go": {Data: src}}, dir: dir}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	out, errBuf := &bytes.Buffer{}, &bytes.Buffer{}
	log.Init(out, errBuf)
	defer log.Reset()

	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	eng := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))
	res := eng.Run(context.Background())

	return len(res.Mutants), errBuf.String(), res.WalkErr
}

// A directory the walk can't list loses its mutants: say so, and go on.
func TestADirectoryTheWalkCannotReadIsLogged(t *testing.T) {
	n, errOut, walkErr := walkRun(t, "locked")
	if !strings.Contains(errOut, "locked") || !strings.Contains(errOut, errNoListing.Error()) {
		t.Errorf("want the directory and its error logged, got %q", errOut)
	}
	if n == 0 || walkErr != nil {
		t.Errorf("want the other directory's mutants and no walk error, got %d mutants, %v", n, walkErr)
	}
}

// A root the walk can't list means nothing was looked at: the run stops.
func TestARootTheWalkCannotReadStopsTheRun(t *testing.T) {
	n, _, walkErr := walkRun(t, ".")
	if !errors.Is(walkErr, errNoListing) || n != 0 {
		t.Errorf("want the walk error and no mutants, got %v and %d mutants", walkErr, n)
	}
}
