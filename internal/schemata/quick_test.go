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
// self-check runs them; the build and prepare tests that do are left out.

package schemata_test

import (
	"context"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/gomodule"
	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestRewritePackageTypeChecksWithTheTags checks a package whose every file
// needs a build tag: without the tag the type-check sees only the helper file,
// and a rewrite that does not type-check would be placed. The site after the
// dropped one keeps its place.
func TestRewritePackageTypeChecksWithTheTags(t *testing.T) {
	t.Parallel()
	rewriteTagged(t, "schematag")
}

// TestRewritePackageTypeChecksWithTheTagsInGOFLAGS is the same with the tag in
// GOFLAGS alone.
func TestRewritePackageTypeChecksWithTheTagsInGOFLAGS(t *testing.T) {
	t.Setenv("GOFLAGS", "-tags=schematag")
	rewriteTagged(t, "")
}

func rewriteTagged(t *testing.T, tags string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod": "module tagged\n\ngo 1.21\n",
		"add.go": "//go:build schematag\n\npackage tagged\n\nfunc Add(a, b int) int { return a + b }\n\nfunc Sub(a, b int) int { return a - b }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &packages.Config{
		Mode:       packages.NeedName | packages.NeedFiles | packages.NeedTypes | packages.NeedTypesInfo | packages.NeedSyntax,
		Dir:        dir,
		BuildFlags: []string{"-tags=schematag"},
	}
	pkgs, err := packages.Load(cfg, ".")
	if err != nil || len(pkgs) != 1 || len(pkgs[0].Errors) > 0 {
		t.Fatalf("load: %v %v", err, pkgs)
	}
	_, placed, dropped := schemata.RewritePackageWith(context.Background(), pkgs[0], pkgSites(pkgs[0]), tags, breakTok(token.ADD))
	if len(placed) != 1 || placed[0].Tok != token.SUB || len(dropped) != 1 || !strings.Contains(dropped[0].Err.Error(), "undefined: _gremlinsNope") {
		t.Errorf("placed %v, dropped %v; want the - placed and the broken + dropped for its type error", placed, dropped)
	}
}

// TestPrepareWithoutBuilding prepares a module through a build that only
// writes an empty binary, and a null run that passes: the mutant is placed,
// and its package's binary is the one the build wrote. A mutant outside the
// module, listed first, does not stop the others.
func TestPrepareWithoutBuilding(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string][]byte{
		"p/p.go":      []byte("package p\n\nfunc Add(a, b int) int { return a + b }\n"),
		"p/p_test.go": []byte("package p\n"),
		"q/q.go":      []byte("package q\n\nfunc Sub(a, b int) int { return a - b }\n"),
	})
	mod := gomodule.GoModule{Name: "fixture", Root: dir, CallingDir: "."}
	in := streamMutants(t, mod)
	outside := movedMutant{Mutator: in[0], pkg: "elsewhere", file: filepath.Join(t.TempDir(), "x.go")}
	in = slices.Insert(in, 0, mutator.Mutator(outside))
	build := func(_ context.Context, _, _, overlay, bin, _, _ string, _ int) error {
		if _, err := os.Stat(overlay); err != nil {
			return err
		}

		return os.WriteFile(bin, nil, 0o600)
	}
	var nulls []string
	nullRun := func(_ *schemata.Build, _, pkgDir string) error {
		nulls = append(nulls, pkgDir)

		return nil
	}
	testPkgs := func(pkg string) []string {
		if pkg == "fixture/q" {
			return nil
		}

		return []string{pkg}
	}

	plan, err := schemata.PrepareWith(context.Background(), mod, t.TempDir(), "", in, testPkgs, time.Minute, 0, nullRun, build)
	if err != nil {
		t.Fatal(err)
	}
	checkAccounting(t, in, plan)
	g := byPkg(plan)
	if got := strings.Join(g.placed["fixture/p"], ","); got != "ARITHMETIC_BASE" {
		t.Errorf("placed in p = %s, want ARITHMETIC_BASE", got)
	}
	for _, r := range g.reasons["fixture/q"] {
		if r != "no test package selected" {
			t.Errorf("q's mutant netted with %q, want no test package", r)
		}
	}
	if r := g.reasons["elsewhere"]; len(r) != 1 || !strings.Contains(r[0], "is not under the module root") {
		t.Errorf("mutant outside the module netted with %q, want it refused for that", r)
	}
	if len(g.netted["fixture/q"]) == 0 {
		t.Error("q's mutants are not netted")
	}
	if want := []string{filepath.Join(dir, "p")}; !slices.Equal(nulls, want) || plan.Build.Binaries["fixture/p"] == "" {
		t.Errorf("null runs in %v, binaries %v; want p's binary null-run in %v", nulls, plan.Build.Binaries, want)
	}
}
