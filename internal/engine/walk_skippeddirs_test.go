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
	"testing"
	"testing/fstest"

	"github.com/go-gremlins/gremlins/internal/configuration"
	"github.com/go-gremlins/gremlins/internal/engine"
	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/log"
)

// countMutants walks files and returns how many mutants the run found.
func countMutants(t *testing.T, files map[string]string) int {
	t.Helper()
	sys := fstest.MapFS{}
	for name, data := range files {
		sys[name] = &fstest.MapFile{Data: []byte(data)}
	}
	viperSet(map[string]any{configuration.UnleashDryRunKey: true})
	defer viperReset()
	out, errBuf := &bytes.Buffer{}, &bytes.Buffer{}
	log.Init(out, errBuf)
	defer log.Reset()

	mod := gomodule.GoModule{Name: "example.com", Root: ".", CallingDir: "."}
	eng := engine.New(mod, engine.CodeData{}, newJobDealerStub(t), engine.WithDirFs(sys))
	res := eng.Run(context.Background())
	if res.WalkErr != nil {
		t.Fatalf("walk error: %v", res.WalkErr)
	}

	return len(res.Mutants)
}

// The go command's ./... leaves out directories whose name starts with a dot
// or an underscore, so their Go files are not part of the build. The walk has
// to leave them out too: they are a module cache or an example folder, not the
// module's own code, and mutants from them would only add NOT COVERED noise.
func TestTheWalkSkipsDotAndUnderscoreDirectories(t *testing.T) {
	const src = "package p\n\nfunc F(a, b int) bool { return a > b }\n"
	plain := countMutants(t, map[string]string{"ok/ok.go": src})
	if plain == 0 {
		t.Fatal("want mutants from the module's own directory, got none")
	}
	withHidden := countMutants(t, map[string]string{
		"ok/ok.go":        src,
		".cache/cache.go": src,
		"_examples/ex.go": src,
	})
	if withHidden != plain {
		t.Errorf("want %d mutants, the same as without the hidden directories, got %d", plain, withHidden)
	}
}
