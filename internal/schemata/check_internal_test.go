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

package schemata

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/tools/go/packages"
)

// TestLayoutSpansWithRepeatedText holds layoutSpans to what it can know: a
// child of a rewritten site is found by its text, searched forward from the
// end of the previous child. Siblings with equal text are told apart by the
// cursor; a child whose text the rewrite repeats (as an op= switch repeats
// its operands in every arm) is found at the first copy, so an error in a
// later copy is attributed to the parent. That costs the parent a drop
// (restoreChildren gives the child its retry), never a broken build.
func TestLayoutSpansWithRepeatedText(t *testing.T) {
	t.Parallel()
	const file = "p.go"
	child := func(text string) *siteNode { return &siteNode{site: Site{Node: &ast.Ident{}}, rendered: text} }
	cases := map[string]struct {
		parent    string
		children  []string
		wantStart []int // each child's span start, -1 for no span
		errAt     int   // an error offset, relative to the parent's start
		wantBlame int   // index in children of the site blamed, -1 for the parent
	}{
		"siblings_with_equal_text_each_found_in_order": {
			parent: "f(X, X)", children: []string{"X", "X"}, wantStart: []int{2, 5}, errAt: 5, wantBlame: 1,
		},
		"text_repeated_in_the_parent_is_found_at_the_first_copy": {
			parent: "case 1: X; default: X", children: []string{"X"}, wantStart: []int{8}, errAt: 20, wantBlame: -1,
		},
		"error_in_the_first_copy_blames_the_child": {
			parent: "case 1: X; default: X", children: []string{"X"}, wantStart: []int{8}, errAt: 8, wantBlame: 0,
		},
		"a_child_at_the_start": {
			parent: "X + Y", children: []string{"X"}, wantStart: []int{0}, errAt: 0, wantBlame: 0,
		},
		"three_siblings_with_equal_text": {
			parent: "f(X, X, X)", children: []string{"X", "X", "X"}, wantStart: []int{2, 5, 8}, errAt: 8, wantBlame: 2,
		},
		"a_child_after_an_absent_one_is_still_found": {
			parent: "f(Y, X)", children: []string{"Z", "X"}, wantStart: []int{-1, 5}, errAt: 5, wantBlame: 1,
		},
		"child_text_absent_from_the_parent_has_no_span": {
			parent: "f(Y)", children: []string{"X"}, wantStart: []int{-1}, errAt: 2, wantBlame: -1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := &siteNode{site: Site{Node: &ast.Ident{}}, rendered: tc.parent}
			for _, c := range tc.children {
				root.children = append(root.children, child(c))
			}
			const base = 10 // the parent's offset in its file
			var spans []renderedSpan
			layoutChildren(root.children, base, 0, true, root.rendered, &spans)
			spans = append(spans, renderedSpan{site: root.site, start: base, end: base + len(tc.parent)})

			for i, c := range root.children {
				start := -1
				for _, s := range spans {
					if s.site.Node == c.site.Node {
						start = s.start - base
					}
				}
				if start != tc.wantStart[i] {
					t.Errorf("child %d (%q) starts at %d, want %d", i, c.rendered, start, tc.wantStart[i])
				}
			}
			bad, unattributable := attribute([]typeError{{file: file, offset: base + tc.errAt, msg: "boom"}}, map[string][]renderedSpan{file: spans})
			if unattributable != "" {
				t.Fatalf("unattributable: %s", unattributable)
			}
			blamed := root.site.Node
			if tc.wantBlame >= 0 {
				blamed = root.children[tc.wantBlame].site.Node
			}
			if _, ok := bad[blamed]; !ok || len(bad) != 1 {
				t.Errorf("blamed %v, want only %v", bad, blamed)
			}
		})
	}
}

// TestUniquePackages checks that BuildAll's list of packages to build holds
// each path once, in first-seen order: a repeat would start two
// `go test -c` writing the one binary.
func TestUniquePackages(t *testing.T) {
	t.Parallel()
	cases := map[string]struct{ in, want []string }{
		"none":        {in: nil, want: []string{}},
		"distinct":    {in: []string{"m/b", "m/a"}, want: []string{"m/b", "m/a"}},
		"repeats":     {in: []string{"m/b", "m/a", "m/b", "m/a", "m/b"}, want: []string{"m/b", "m/a"}},
		"only_repeat": {in: []string{"m/a", "m/a"}, want: []string{"m/a"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := uniquePackages(tc.in); !slices.Equal(got, tc.want) {
				t.Errorf("uniquePackages(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

// TestRemoveSite checks that a SiteError removes one entry of the site it
// names, by node and token, and leaves its input alone.
func TestRemoveSite(t *testing.T) {
	t.Parallel()
	n, other := &ast.BasicLit{}, &ast.BasicLit{}
	cases := map[string]struct {
		sites []Site
		drop  Site
		want  []int // the remaining sites' first mutant ids
	}{
		"whole":        {sites: []Site{{Node: n, Tok: token.ADD, Muts: []Mutant{{ID: 1}}}}, drop: Site{Node: n, Tok: token.ADD}, want: []int{}},
		"listed_twice": {sites: []Site{{Node: n, Muts: []Mutant{{ID: 1}}}, {Node: n, Muts: []Mutant{{ID: 2}}}}, drop: Site{Node: n}, want: []int{2}},
		"other_token":  {sites: []Site{{Node: n, Tok: token.ADD, Muts: []Mutant{{ID: 1}}}}, drop: Site{Node: n, Tok: token.SUB}, want: []int{1}},
		"absent":       {sites: []Site{{Node: n, Muts: []Mutant{{ID: 1}}}}, drop: Site{Node: other}, want: []int{1}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			before := slices.Clone(tc.sites)
			got := removeSite(tc.sites, tc.drop)
			if !slices.EqualFunc(tc.sites, before, func(a, b Site) bool { return a.Node == b.Node && a.Muts[0].ID == b.Muts[0].ID }) {
				t.Error("removeSite changed its input")
			}
			ids := []int{}
			for _, s := range got {
				ids = append(ids, s.Muts[0].ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Errorf("remaining %v, want %v", ids, tc.want)
			}
		})
	}
}

// TestErrorPos checks the conversion of a "file:line:col" position into a
// byte offset of the file's overlay content.
func TestErrorPos(t *testing.T) {
	t.Parallel()
	overlay := map[string][]byte{
		"/p/a.go":   []byte("ab\ncdef\ng"),
		"c:/p/b.go": []byte("xy\nz\n"),
	}
	cases := map[string]struct {
		pos      string
		wantFile string
		wantOff  int
	}{
		"first_line_first_column":     {pos: "/p/a.go:1:1", wantFile: "/p/a.go", wantOff: 0},
		"second_line":                 {pos: "/p/a.go:2:3", wantFile: "/p/a.go", wantOff: 5},
		"last_line_unterminated":      {pos: "/p/a.go:3:1", wantFile: "/p/a.go", wantOff: 8},
		"no_column":                   {pos: "/p/a.go:2", wantFile: "/p/a.go", wantOff: 3},
		"colon_in_the_path":           {pos: "c:/p/b.go:2:1", wantFile: "c:/p/b.go", wantOff: 3},
		"colon_in_the_path_no_column": {pos: "c:/p/b.go:2", wantFile: "c:/p/b.go", wantOff: 3},
		"past_the_last_line":          {pos: "/p/a.go:4:1", wantOff: -1},
		"line_zero":                   {pos: "/p/a.go:0:1", wantOff: -1},
		"column_zero":                 {pos: "/p/a.go:1:0", wantOff: -1},
		"not_a_number":                {pos: "/p/a.go:x:1", wantOff: -1},
		"no_line":                     {pos: "/p/a.go", wantOff: -1},
		"not_in_the_overlay":          {pos: "/p/c.go:1:1", wantOff: -1},
		"empty":                       {pos: "", wantOff: -1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, off := errorPos(tc.pos, overlay)
			if file != tc.wantFile || off != tc.wantOff {
				t.Errorf("errorPos(%q) = %q, %d; want %q, %d", tc.pos, file, off, tc.wantFile, tc.wantOff)
			}
		})
	}
}

// TestAttribute checks which site an error is blamed on: the innermost span
// holding its offset, the deeper of two equal spans, and none for an error
// outside every span, at a span's end, without a position or in a file no
// site was rendered into.
func TestAttribute(t *testing.T) {
	t.Parallel()
	outer, inner, twin, other := &ast.Ident{Name: "outer"}, &ast.Ident{Name: "inner"}, &ast.Ident{Name: "twin"}, &ast.Ident{Name: "other"}
	spans := map[string][]renderedSpan{"/a.go": {
		{site: Site{Node: outer}, start: 0, end: 10},
		{site: Site{Node: inner}, start: 2, end: 5},
		{site: Site{Node: twin}, start: 2, end: 5},
		{site: Site{Node: other}, start: 10, end: 12},
	}}
	cases := map[string]struct {
		e    typeError
		want ast.Node // nil: unattributable
	}{
		"at_the_start":        {e: typeError{file: "/a.go", offset: 0}, want: outer},
		"innermost":           {e: typeError{file: "/a.go", offset: 3}, want: twin},
		"last_byte":           {e: typeError{file: "/a.go", offset: 9}, want: outer},
		"at_the_end":          {e: typeError{file: "/a.go", offset: 10}, want: other},
		"past_every_span":     {e: typeError{file: "/a.go", offset: 12}},
		"no_position":         {e: typeError{file: "/a.go", offset: -1}},
		"file_without_a_site": {e: typeError{file: "/b.go", offset: 0}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tc.e.msg = "boom"
			bad, unattributable := attribute([]typeError{tc.e}, spans)
			if tc.want == nil {
				if unattributable != "boom" || bad != nil {
					t.Errorf("attribute = %v, %q; want it unattributable", bad, unattributable)
				}

				return
			}
			if _, ok := bad[tc.want]; !ok || len(bad) != 1 || unattributable != "" {
				t.Errorf("attribute = %v, %q; want %v blamed", bad, unattributable, tc.want)
			}
		})
	}
}

// TestRestoreChildren checks which sites dropped for a type error get one
// more round when a site holding them is dropped: each one inside the
// parent, its edges included, once, back in its input order.
func TestRestoreChildren(t *testing.T) {
	t.Parallel()
	site := func(pos, end token.Pos) Site { return Site{Node: &srcRange{pos, end}} }
	parent := site(10, 20)
	cases := map[string]struct {
		children []Site
		retried  []int // indexes of children already retried
		want     []int // indexes of the children restored
	}{
		"inside":               {children: []Site{site(12, 15)}, want: []int{0}},
		"same_range":           {children: []Site{site(10, 20)}, want: []int{0}},
		"before_the_parent":    {children: []Site{site(9, 15)}},
		"past_the_parent":      {children: []Site{site(12, 21)}},
		"already_retried":      {children: []Site{site(12, 15)}, retried: []int{0}},
		"the_parent_itself":    {children: []Site{parent}},
		"several":              {children: []Site{site(12, 13), site(14, 15), site(16, 17)}, want: []int{0, 1, 2}},
		"after_one_left_alone": {children: []Site{site(1, 2), site(12, 13)}, want: []int{1}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &sourceFile{}
			rank := map[ast.Node]int{}
			retried := map[ast.Node]bool{}
			var typeDrops []typeDrop
			var dropped []SiteError
			for i, c := range tc.children {
				rank[c.Node] = len(tc.children) - i // restored sites sort in reverse
				se := SiteError{Site: c, Err: errors.New(name)}
				typeDrops = append(typeDrops, typeDrop{f: f, err: se})
				dropped = append(dropped, se)
			}
			for _, i := range tc.retried {
				retried[tc.children[i].Node] = true
			}
			pe := SiteError{Site: parent, Err: errors.New("parent")}
			gotDropped, gotDrops := restoreChildren([]typeDrop{{f: f, err: pe}}, dropped, typeDrops, retried, rank)

			var want []Site
			for _, i := range tc.want {
				want = append(want, tc.children[i])
			}
			slices.Reverse(want)
			same := func(a, b Site) bool { return a.Node == b.Node }
			if !slices.EqualFunc(f.sites, want, same) {
				t.Errorf("restored %v, want %v", f.sites, want)
			}
			if len(gotDropped) != len(tc.children)-len(tc.want) || len(gotDrops) != len(gotDropped) {
				t.Errorf("still dropped %d (%d type drops), want %d", len(gotDropped), len(gotDrops), len(tc.children)-len(tc.want))
			}
			for _, s := range want {
				if !retried[s.Node] {
					t.Errorf("%v restored but not marked retried", s.Node)
				}
			}
		})
	}
}

// TestGroupSites checks that a site outside the package's directory, with no
// position, or in a file that cannot be read is dropped, and that the sites
// after it are still grouped.
func TestGroupSites(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := "package p\n\nvar x = 1 + 2\n"
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	inDir := fset.AddFile(filepath.Join(dir, "p.go"), -1, len(src))
	gone := fset.AddFile(filepath.Join(dir, "gone.go"), -1, len(src))
	outside := fset.AddFile(filepath.Join(dir, "sub", "q.go"), -1, len(src))
	at := func(f *token.File) Site { return Site{Node: srcRange{f.Pos(18), f.Pos(23)}} }
	good := at(inDir)
	pkg := &packages.Package{Dir: dir, Fset: fset}
	cases := map[string]struct {
		bad     Site
		wantErr error
	}{
		"no_node":     {bad: Site{}, wantErr: errNotInPackageDir},
		"no_position": {bad: Site{Node: srcRange{token.NoPos, token.NoPos}}, wantErr: errNotInPackageDir},
		"outside_dir": {bad: at(outside), wantErr: errNotInPackageDir},
		"unreadable":  {bad: at(gone), wantErr: os.ErrNotExist},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files, dropped := groupSites(pkg, []Site{tc.bad, good})
			if len(dropped) != 1 || !errors.Is(dropped[0].Err, tc.wantErr) {
				t.Errorf("dropped %v, want the bad site with %v", dropped, tc.wantErr)
			}
			if len(files) != 1 || files[0].path != filepath.Join(dir, "p.go") || len(files[0].sites) != 1 || string(files[0].src) != src {
				t.Errorf("files %+v, want p.go with the good site", files)
			}
		})
	}
}

// TestRewritePackageWithoutSyntax checks that a package with no directory,
// syntax, file set or type information drops every site.
func TestRewritePackageWithoutSyntax(t *testing.T) {
	t.Parallel()
	full := func() *packages.Package {
		return &packages.Package{Dir: "/p", Syntax: []*ast.File{{}}, Fset: token.NewFileSet(), TypesInfo: &types.Info{}}
	}
	cases := map[string]func(*packages.Package){
		"no_dir":        func(p *packages.Package) { p.Dir = "" },
		"no_syntax":     func(p *packages.Package) { p.Syntax = nil },
		"no_file_set":   func(p *packages.Package) { p.Fset = nil },
		"no_types_info": func(p *packages.Package) { p.TypesInfo = nil },
	}
	sites := []Site{{Node: &ast.Ident{}}, {Node: &ast.BasicLit{}}}
	for name, unset := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pkg := full()
			unset(pkg)
			files, placed, dropped := RewritePackage(context.Background(), pkg, sites, "")
			if files != nil || placed != nil || len(dropped) != len(sites) || !errors.Is(dropped[0].Err, errNoPackageFiles) {
				t.Errorf("RewritePackage = %v, %v, %v; want every site dropped", files, placed, dropped)
			}
		})
	}
}

// TestOtherFiles checks that a file already in the package's syntax is left
// out without ending the search, and that one that does not parse is kept.
func TestOtherFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, src := range map[string]string{
		"a.go":      "package p\n",
		"b.go":      "package other\n",
		"c_test.go": "package broken\n\nfunc {\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fset := token.NewFileSet()
	a, err := parser.ParseFile(fset, filepath.Join(dir, "a.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range otherFiles(&packages.Package{Dir: dir, Fset: fset, Syntax: []*ast.File{a}}) {
		got = append(got, f.Name.Name)
	}
	if want := []string{"other", "broken"}; !slices.Equal(got, want) {
		t.Errorf("packages of the other files = %v, want %v", got, want)
	}
}

// TestLayoutSpansOutsideRewrites checks the spans of sites whose text is not
// a rewrite's: roots, each moved by how much the roots before it grew, and the
// children of a site whose rewrite failed, at their offset in its original
// text. A failed site has no span.
func TestLayoutSpansOutsideRewrites(t *testing.T) {
	t.Parallel()
	node := func(start, end int, rendered string) *siteNode {
		return &siteNode{site: Site{Node: &ast.Ident{}}, start: start, end: end, rendered: rendered}
	}
	r1, r2, r3 := node(0, 3, "abcdef"), node(5, 6, "xy"), node(8, 9, "z")
	failed := node(20, 30, "0123QQ56789")
	failed.fallback = true
	child := node(24, 25, "QQ")
	failed.children = []*siteNode{child}
	spans := layoutSpans([]*siteNode{r1, r2, r3, failed})

	got := map[*siteNode][2]int{}
	for _, s := range spans {
		for _, n := range []*siteNode{r1, r2, r3, failed, child} {
			if s.site.Node == n.site.Node {
				got[n] = [2]int{s.start, s.end}
			}
		}
	}
	want := map[*siteNode][2]int{r1: {0, 6}, r2: {8, 10}, r3: {12, 13}, child: {28, 30}}
	if len(spans) != len(want) {
		t.Errorf("%d spans, want %d", len(spans), len(want))
	}
	for n, w := range want {
		if got[n] != w {
			t.Errorf("%q at %v, want %v", n.rendered, got[n], w)
		}
	}
}
