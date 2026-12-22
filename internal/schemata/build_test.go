//go:build !gremlins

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

// These tests build and run Go programs. The gremlins self-check runs a
// package's tests once per mutant, so .gremlins.yaml leaves them out.

package schemata_test

import (
	"context"
	"errors"
	"fmt"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/tools/go/packages"

	"github.com/go-gremlins/gremlins/internal/mutator"
	"github.com/go-gremlins/gremlins/internal/schemata"
)

// TestRewritePackage checks the type-check gate: which sites are placed,
// which are dropped and why, that placed and dropped together are exactly the
// input sites, and that the files returned type-check.
func TestRewritePackage(t *testing.T) {
	t.Parallel()
	type want struct {
		placed  []token.Token // tokens of the placed sites, in input order
		reason  string        // substring every dropped site's error holds
		dropped []token.Token
		helper  string // base name of the helper file
	}
	// The return of a bool is a site of its own.
	const statement = token.ILLEGAL
	testCases := map[string]struct {
		dir, pattern string
		factory      schemata.RewriterFactory
		want         want
	}{
		"all_placed": {
			dir: "testdata/twopkgs", pattern: "./ok",
			want: want{placed: []token.Token{token.ADD}, helper: "zz__gremlins_schema.go"},
		},
		"prefix_taken_by_a_test_file": {
			dir: "testdata/prefixclash", pattern: ".",
			want: want{placed: []token.Token{token.ADD, statement, token.LSS}, helper: "zz__gremlins2_schema.go"},
		},
		"nested_site_that_does_not_type_check_is_dropped_alone": {
			dir: "testdata/twopkgs", pattern: "./bad", factory: breakTok(token.MUL),
			want: want{
				placed: []token.Token{token.ADD, statement, token.LSS}, helper: "zz__gremlins_schema.go",
				dropped: []token.Token{token.MUL}, reason: "undefined: _gremlinsNope",
			},
		},
		"outer_site_that_does_not_type_check_is_dropped_alone": {
			dir: "testdata/twopkgs", pattern: "./bad", factory: breakTok(token.ADD),
			want: want{
				placed: []token.Token{token.MUL, statement, token.LSS}, helper: "zz__gremlins_schema.go",
				dropped: []token.Token{token.ADD}, reason: "undefined: _gremlinsNope",
			},
		},
		// The error is the outer site's; it is reported inside the nested
		// site's text, which is dropped first and restored once the outer
		// site is dropped.
		"nested_site_blamed_for_its_parents_error_is_retried": {
			dir: "testdata/twopkgs", pattern: "./bad", factory: blameChild(token.ADD),
			want: want{
				placed: []token.Token{token.MUL, statement, token.LSS}, helper: "zz__gremlins_schema.go",
				dropped: []token.Token{token.ADD}, reason: "cannot use",
			},
		},
		"refused_site_is_dropped_with_its_error": {
			dir: "testdata/twopkgs", pattern: "./bad", factory: refuseTok(token.LSS),
			want: want{
				placed: []token.Token{token.ADD, token.MUL, statement}, helper: "zz__gremlins_schema.go",
				dropped: []token.Token{token.LSS}, reason: schemata.ErrUnsupported.Error(),
			},
		},
		"unattributable_error_drops_package": {
			dir: "testdata/brokentest", pattern: ".",
			want: want{dropped: []token.Token{token.ADD}, reason: "unattributable type error: "},
		},
		"module_go_version_below_1_21": {
			dir: "testdata/oldgo", pattern: ".",
			want: want{dropped: []token.Token{token.ADD}, reason: "module go version < 1.21"},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg := loadPkg(t, tc.dir, tc.pattern)
			sites := pkgSites(pkg)
			factory := tc.factory
			if factory == nil {
				factory = schemata.NewRewriter
			}
			files, placed, dropped := schemata.RewritePackageWith(context.Background(), pkg, sites, "", factory)

			// placed + dropped is exactly the input, each site once.
			var got []string
			for _, s := range placed {
				got = append(got, siteKey(pkg.Fset, s))
			}
			for _, d := range dropped {
				got = append(got, siteKey(pkg.Fset, d.Site))
			}
			var in []string
			for _, s := range sites {
				in = append(in, siteKey(pkg.Fset, s))
			}
			slices.Sort(got)
			slices.Sort(in)
			if !slices.Equal(got, in) {
				t.Fatalf("placed+dropped = %v, input sites = %v", got, in)
			}

			var placedToks, droppedToks []token.Token
			for _, s := range placed {
				placedToks = append(placedToks, s.Tok)
			}
			for _, d := range dropped {
				droppedToks = append(droppedToks, d.Site.Tok)
				if d.Err == nil || !strings.Contains(d.Err.Error(), tc.want.reason) {
					t.Errorf("site %s dropped with %v, want reason containing %q", siteKey(pkg.Fset, d.Site), d.Err, tc.want.reason)
				}
			}
			slices.Sort(droppedToks)
			wantDropped := slices.Clone(tc.want.dropped)
			slices.Sort(wantDropped)
			if !slices.Equal(placedToks, tc.want.placed) || !slices.Equal(droppedToks, wantDropped) {
				t.Errorf("placed %v dropped %v, want placed %v dropped %v", placedToks, droppedToks, tc.want.placed, wantDropped)
			}

			if len(tc.want.placed) == 0 {
				if len(files) != 0 {
					t.Errorf("no site placed but %d files returned", len(files))
				}

				return
			}
			var helper string
			for path := range files {
				if !filepath.IsAbs(path) || filepath.Dir(path) != pkg.Dir {
					t.Errorf("file %s is not an absolute path in %s", path, pkg.Dir)
				}
				if strings.HasPrefix(filepath.Base(path), "zz_") {
					helper = filepath.Base(path)
				}
			}
			if helper != tc.want.helper {
				t.Errorf("helper file %q, want %q", helper, tc.want.helper)
			}
			checkOverlay(t, pkg.Dir, files)
		})
	}
}

// TestBuildAll builds schemata in the module itself: every package that
// builds has a test binary running the schema, a package that does not build
// is reported without costing the others theirs, and the module is untouched.
func TestBuildAll(t *testing.T) {
	t.Parallel()
	type pkgCase struct {
		pattern, importPath string
		broken              []byte // replaces the package's one source file
		wantErr             bool
		addTok              bool // the package has a + site whose mutant fails its test
	}
	testCases := map[string]struct {
		dir  string
		pkgs []pkgCase
	}{
		"prefix_taken": {
			dir:  "testdata/prefixclash",
			pkgs: []pkgCase{{pattern: ".", importPath: "prefixclash", addTok: true}},
		},
		"one_package_fails_build": {
			dir: "testdata/twopkgs",
			pkgs: []pkgCase{
				{pattern: "./ok", importPath: "twopkgs/ok", addTok: true},
				{pattern: "./bad", importPath: "twopkgs/bad", broken: []byte("package bad\n\nfunc F() int { return undefined }\n"), wantErr: true},
			},
		},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			modRoot, err := filepath.Abs(tc.dir)
			if err != nil {
				t.Fatal(err)
			}
			rewritten := map[string]map[string][]byte{}
			ids := map[string]int{}
			var testPkgs, wantRewritten []string
			for _, p := range tc.pkgs {
				pkg := loadPkg(t, tc.dir, p.pattern)
				testPkgs = append(testPkgs, p.importPath)
				var files map[string][]byte
				if p.broken != nil {
					files = map[string][]byte{pkg.GoFiles[0]: p.broken}
				} else {
					sites := pkgSites(pkg)
					var dropped []schemata.SiteError
					files, _, dropped = schemata.RewritePackage(context.Background(), pkg, sites, "")
					if len(dropped) > 0 {
						t.Fatalf("%s: sites dropped: %v", p.importPath, dropped)
					}
					if p.addTok {
						ids[p.importPath] = mutantID(t, sites, token.ADD, mutator.ArithmeticBase)
					}
				}
				rewritten[p.importPath] = files
				for path := range files {
					rel, err := filepath.Rel(modRoot, path)
					if err != nil {
						t.Fatal(err)
					}
					wantRewritten = append(wantRewritten, rel)
				}
			}
			before := snapshot(t, modRoot)

			b, errs := schemata.BuildAll(context.Background(), modRoot, symlinkedDir(t), "", rewritten, testPkgs, 5*time.Minute)

			if after := snapshot(t, modRoot); !maps.Equal(before, after) {
				t.Error("BuildAll changed the original module")
			}
			if b.Dir != modRoot {
				t.Errorf("Dir = %s, want the module root %s", b.Dir, modRoot)
			}
			slices.Sort(wantRewritten)
			if !slices.Equal(b.Rewritten, wantRewritten) {
				t.Errorf("Rewritten = %v, want %v", b.Rewritten, wantRewritten)
			}
			for _, p := range tc.pkgs {
				bin, built := b.Binaries[p.importPath]
				if gotErr := errs[p.importPath] != nil; gotErr != p.wantErr || built == p.wantErr {
					t.Errorf("%s: error %v, binary %q; want error %v", p.importPath, errs[p.importPath], bin, p.wantErr)

					continue
				}
				if p.wantErr {
					continue
				}
				pkgDir := filepath.Join(b.Dir, filepath.FromSlash(strings.TrimPrefix(p.pattern, "./")))
				if out, err := runTestBinary(t, bin, pkgDir, 0); err != nil {
					t.Errorf("%s with no mutant: %v\n%s", p.importPath, err, out)
				}
				if p.addTok {
					if out, err := runTestBinary(t, bin, pkgDir, ids[p.importPath]); err == nil {
						t.Errorf("%s with the + mutant active passed; the binary is not the schema\n%s", p.importPath, out)
					}
				}
			}
			for p, err := range errs {
				if !slices.ContainsFunc(tc.pkgs, func(c pkgCase) bool { return c.importPath == p }) {
					t.Errorf("error for unrequested package %q: %v", p, err)
				}
			}
		})
	}
}

// TestBuildAllReportsMissingTestFiles checks that a package without tests
// is recorded as having none, with neither an error nor a binary path that
// does not exist.
func TestBuildAllReportsMissingTestFiles(t *testing.T) {
	t.Parallel()
	modRoot, err := filepath.Abs("testdata/oldgo")
	if err != nil {
		t.Fatal(err)
	}
	b, errs := schemata.BuildAll(context.Background(), modRoot, t.TempDir(), "", nil, []string{"oldgo"}, 5*time.Minute)
	if _, ok := b.Binaries["oldgo"]; ok || errs["oldgo"] != nil || !b.NoTests["oldgo"] {
		t.Errorf("binary %v, error %v, NoTests %v; want oldgo recorded as having no tests", b.Binaries, errs["oldgo"], b.NoTests)
	}
}

// TestBuildAllEmbedsOriginalSourcePaths builds a package whose test reads the
// file runtime.Caller names for a function of the rewritten file, and runs it
// with no mutant and under a mutant of that file: the file it reads must hold
// the original source, as it does without schemata, not the rewrite.
func TestBuildAllEmbedsOriginalSourcePaths(t *testing.T) {
	t.Parallel()
	modRoot := writeModule(t, map[string][]byte{
		"caller/caller.go": []byte("package caller\n\nimport \"runtime\"\n\n" +
			"// Add returns a plus b.\nfunc Add(a, b int) int { return a + b }\n\n" +
			"// Here is the file it is declared in, as runtime.Caller reports it.\n" +
			"func Here() string {\n\t_, file, _, _ := runtime.Caller(0)\n\n\treturn file\n}\n"),
		"caller/caller_test.go": []byte("package caller\n\nimport (\n\t\"os\"\n\t\"strings\"\n\t\"testing\"\n)\n\n" +
			"func TestHere(t *testing.T) {\n\tsrc, err := os.ReadFile(Here())\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n" +
			"\tif strings.Contains(string(src), \"_gremlins\") || !strings.Contains(string(src), \"return a + b\") {\n" +
			"\t\tt.Fatalf(\"%s does not hold the original source:\\n%s\", Here(), src)\n\t}\n}\n"),
	})
	pkg := loadPkg(t, modRoot, "./caller")
	sites := pkgSites(pkg)
	files, _, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")
	if len(dropped) > 0 {
		t.Fatalf("sites dropped: %v", dropped)
	}
	b, errs := schemata.BuildAll(context.Background(), modRoot, t.TempDir(), "",
		map[string]map[string][]byte{"fixture/caller": files}, []string{"fixture/caller"}, 5*time.Minute)
	if err := errs["fixture/caller"]; err != nil {
		t.Fatal(err)
	}
	id := mutantID(t, sites, token.ADD, mutator.ArithmeticBase)
	for name, active := range map[string]int{"no_mutant": 0, "caller_reads_original_source": id} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if out, err := runTestBinary(t, b.Binaries["fixture/caller"], filepath.Join(b.Dir, "caller"), active); err != nil {
				t.Errorf("mutant %d: %v\n%s", active, err, out)
			}
		})
	}
}

// TestBuildAllHonoursTimeout checks that the timeout bounds the build and its
// retry: a timeout already spent fails every package, as timed out.
func TestBuildAllHonoursTimeout(t *testing.T) {
	t.Parallel()
	modRoot, err := filepath.Abs("testdata/twopkgs")
	if err != nil {
		t.Fatal(err)
	}
	_, errs := schemata.BuildAll(context.Background(), modRoot, t.TempDir(), "", nil, []string{"twopkgs/ok", "twopkgs/bad"}, time.Nanosecond)
	for _, p := range []string{"twopkgs/ok", "twopkgs/bad"} {
		if !errors.Is(errs[p], context.DeadlineExceeded) {
			t.Errorf("%s: error %v, want the deadline", p, errs[p])
		}
		if want := "schemata: build " + p + " timed out after a retry\n"; !strings.HasPrefix(fmt.Sprint(errs[p]), want) {
			t.Errorf("%s: error %q, want it to start %q", p, errs[p], want)
		}
	}
}

// TestBinaryNamesDoNotCollide checks that import paths that sanitise alike
// still get distinct binaries.
func TestBinaryNamesDoNotCollide(t *testing.T) {
	t.Parallel()
	names := schemata.BinaryNames([]string{"a/b", "a_b", "a.b", "a/b/c", "a_b_c", "x"})
	seen := map[string]string{}
	for p, n := range names {
		if strings.ContainsAny(n, `/\`) {
			t.Errorf("%s: name %q holds a separator", p, n)
		}
		if q, dup := seen[n]; dup {
			t.Errorf("%s and %s share binary name %q", p, q, n)
		}
		seen[n] = p
	}
	if len(names) != 6 {
		t.Errorf("got %d names, want 6", len(names))
	}
}

// TestRewritePackageGoVersionFromTheLoadedModule checks the module's go
// version where Prepare reads it: from pkg.Module, which a NeedModule load
// fills -- not from the go.mod on disk, which is the fallback for a package
// loaded without it.
func TestRewritePackageGoVersionFromTheLoadedModule(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		dir, pattern string
		moduleGoVer  string // overrides the loaded Module.GoVersion, if set
		wantDropped  string // the reason every site is dropped with, or "" when placed
	}{
		"loaded_old_module":            {dir: "testdata/oldgo", pattern: ".", wantDropped: "module go version < 1.21 (go 1.20)"},
		"loaded_current_module":        {dir: "testdata/twopkgs", pattern: "./ok"},
		"module_version_beats_go_mod":  {dir: "testdata/twopkgs", pattern: "./ok", moduleGoVer: "1.20", wantDropped: "module go version < 1.21 (go 1.20)"},
		"module_version_beats_old_mod": {dir: "testdata/oldgo", pattern: ".", moduleGoVer: "1.22"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg := loadPkgMode(t, tc.dir, tc.pattern, packages.NeedModule)
			if pkg.Module == nil || pkg.Module.GoVersion == "" {
				t.Fatalf("a NeedModule load gave no go version: %+v", pkg.Module)
			}
			if tc.moduleGoVer != "" {
				pkg.Module.GoVersion = tc.moduleGoVer
			}
			sites := pkgSites(pkg)
			_, placed, dropped := schemata.RewritePackageWith(context.Background(), pkg, sites, "", schemata.NewRewriter)
			if tc.wantDropped == "" {
				for _, d := range dropped {
					if errors.Is(d.Err, schemata.ErrOldGoVersion) {
						t.Errorf("dropped for the go version: %v", d.Err)
					}
				}
				if len(placed) == 0 {
					t.Errorf("nothing placed; dropped %v", dropped)
				}

				return
			}
			if len(placed) != 0 || len(dropped) != len(sites) {
				t.Fatalf("placed %d dropped %d, want all %d dropped", len(placed), len(dropped), len(sites))
			}
			for _, d := range dropped {
				if !errors.Is(d.Err, schemata.ErrOldGoVersion) || !strings.Contains(d.Err.Error(), tc.wantDropped) {
					t.Errorf("dropped with %v, want %q", d.Err, tc.wantDropped)
				}
			}
		})
	}
}

// TestRewritePackageDropsASiteThatDoesNotParse checks that a parse error, which
// is no type error, is seen and blamed on its site like one.
func TestRewritePackageDropsASiteThatDoesNotParse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"go.mod": "module parse\n\ngo 1.21\n",
		"p.go":   "package parse\n\nfunc F(a, b int) int { return a * b }\n\nfunc G(a, b int) int { return a + b }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pkg := loadPkg(t, dir, ".")
	_, placed, dropped := schemata.RewritePackageWith(context.Background(), pkg, pkgSites(pkg), "", unparsableTok(token.MUL))
	if len(placed) != 1 || placed[0].Tok != token.ADD || len(dropped) != 1 || !errors.Is(dropped[0].Err, schemata.ErrTypeCheck) {
		t.Errorf("placed %v, dropped %v; want + placed and * dropped for its parse error", placed, dropped)
	}
}
