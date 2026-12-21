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

// The tests here load packages but build no test binary, so the gremlins
// self-check runs them.

package schemata_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestRewritePackageDropsEverySite checks the rewrites that drop every site
// before any type-check: a helper file of the chosen name already in the
// package, and a helper file that does not format, here for a package name
// no source could give.
func TestRewritePackageDropsEverySite(t *testing.T) {
	t.Parallel()
	t.Run("helper_file_exists", func(t *testing.T) {
		t.Parallel()
		dir := writeModule(t, map[string][]byte{"p/p.go": []byte("package p\n\nfunc Add(a, b int) int { return a + b }\n")})
		pkg := loadPkg(t, dir, "./p")
		helper := filepath.Join(pkg.Dir, schemata.HelperFileName(schemata.ChoosePrefix(pkg.Syntax)))
		if err := os.WriteFile(helper, []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		sites := pkgSites(pkg)
		files, placed, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")
		if files != nil || placed != nil || len(dropped) != len(sites) || !strings.Contains(dropped[0].Err.Error(), "already exists") {
			t.Errorf("RewritePackage = %v, %v, %v; want every site dropped for the helper file", files, placed, dropped)
		}
	})
	t.Run("helper_does_not_format", func(t *testing.T) {
		t.Parallel()
		dir := writeModule(t, map[string][]byte{"p/p.go": []byte("package p\n\nfunc Add(a, b int) int { return a + b }\n")})
		pkg := loadPkg(t, dir, "./p")
		pkg.Syntax[0].Name.Name = "not a name"
		sites := pkgSites(pkg)
		files, placed, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")
		if files != nil || placed != nil || len(dropped) != len(sites) || !errors.Is(dropped[0].Err, schemata.ErrUnattributable) {
			t.Errorf("RewritePackage = %v, %v, %v; want every site dropped as unattributable", files, placed, dropped)
		}
	})
}

// TestPrepareStopsWhenTheRunEnds checks that a run that ends during the
// build, or during the null runs, ends the prepare with the context's error.
func TestPrepareStopsWhenTheRunEnds(t *testing.T) {
	t.Parallel()
	files := map[string][]byte{
		"p/p.go":      []byte("package p\n\nfunc Add(a, b int) int { return a + b }\n"),
		"p/p_test.go": []byte("package p\n"),
		"q/q.go":      []byte("package q\n\nfunc Sub(a, b int) int { return a - b }\n"),
		"q/q_test.go": []byte("package q\n"),
	}
	for _, during := range []string{"build", "null_run"} {
		t.Run(during, func(t *testing.T) {
			t.Parallel()
			mod := gomodule.GoModule{Name: "fixture", Root: writeModule(t, files), CallingDir: "."}
			in := streamMutants(t, mod)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			build := func(_ context.Context, _, _, _, bin, _, _ string, _ int) error {
				if during == "build" {
					cancel()
				}

				return os.WriteFile(bin, nil, 0o600)
			}
			nulls := 0
			nullRun := func(*schemata.Build, string, string) error {
				nulls++
				cancel()

				return nil
			}
			_, err := schemata.PrepareWith(ctx, mod, t.TempDir(), "", in, ownPackage, time.Minute, 0, nullRun, build)
			if want := map[string]int{"build": 0, "null_run": 1}[during]; !errors.Is(err, context.Canceled) || nulls != want {
				t.Errorf("PrepareWith = %v after %d null runs; want context.Canceled after %d", err, nulls, want)
			}
		})
	}
}
