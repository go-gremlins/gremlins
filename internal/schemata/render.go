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
	"cmp"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// errDuplicateSite reports a site whose range equals an earlier site's.
	errDuplicateSite = errors.New("schemata: duplicate site range")
	// errOverlap reports a site that partially overlaps another site.
	errOverlap = errors.New("schemata: site partially overlaps another site")
	// errBadRange reports a site whose node range lies outside the source.
	errBadRange = errors.New("schemata: site range outside source")
	// errForeignFile reports a site whose node is not in the file src holds.
	errForeignFile = errors.New("schemata: site is not in the rendered file")
	// errSourceSize reports a site not rendered because src is not file's size.
	errSourceSize = errors.New("schemata: src length differs from the file size")
	// errNewlineChanged reports a rewrite that would move the lines after it.
	errNewlineChanged = errors.New("schemata: rewrite changes the line count")
)

// Rewriter returns the replacement text for site s. inner(n) is n's source with
// the sites nested in n rendered, or "" for a node with no valid range.
type Rewriter func(s Site, inner func(ast.Node) string) (string, error)

// SiteError is a site that was left as its original text, and why.
type SiteError struct {
	Site Site
	Err  error
}

func (e SiteError) Error() string {
	return fmt.Sprintf("site %s: %v", e.Site.Tok, e.Err)
}

func (e SiteError) Unwrap() error { return e.Err }

// siteNode is a site in the containment forest.
type siteNode struct {
	site       Site
	start, end int
	children   []*siteNode
	rendered   string
	// fallback is set when the rewrite failed and rendered is the site's
	// original text, with its nested sites rendered.
	fallback bool
}

// Render returns src, the bytes of file, with each site replaced by its rewrite.
// No line outside a site changes its number; a site whose rewrite fails keeps its text and is reported.
// A space keeps a rewrite apart from an identifier or keyword it would fuse with.
// Each node is one site: the engine yields one mutant per type at a node
// (-x gives ARITHMETIC_BASE and INVERT_NEGATIVES), so the caller merges them
// into one Site's Muts, and a second Site on the same node is reported.
func Render(fset *token.FileSet, file *token.File, src []byte, sites []Site, rw Rewriter) ([]byte, []SiteError) {
	out, _, errs := render(fset, file, src, sites, rw)

	return out, errs
}

// render is Render, also returning the rendered byte range of every placed
// site.
func render(fset *token.FileSet, file *token.File, src []byte, sites []Site, rw Rewriter) ([]byte, []renderedSpan, []SiteError) {
	if file == nil || file.Size() != len(src) {
		errs := make([]SiteError, 0, len(sites))
		for _, s := range sites {
			errs = append(errs, SiteError{Site: s, Err: errSourceSize})
		}

		return src, nil, errs
	}
	roots, errs := buildForest(fset, file, sites)
	for _, r := range roots {
		errs = renderNode(fset, file, src, r, rw, errs)
	}

	return []byte(splice(src, 0, len(src), roots)), layoutSpans(roots), errs
}

// buildForest nests each site under the smallest site containing it.
func buildForest(fset *token.FileSet, file *token.File, sites []Site) ([]*siteNode, []SiteError) {
	var errs []SiteError
	nodes := make([]*siteNode, 0, len(sites))
	for _, s := range sites {
		start, end, err := nodeRange(fset, file, s.Node)
		if err != nil {
			errs = append(errs, SiteError{Site: s, Err: err})

			continue
		}
		nodes = append(nodes, &siteNode{site: s, start: start, end: end})
	}
	// Outer sites before the sites they contain; stable keeps caller order
	// among identical ranges so the later duplicate is the one reported. An
	// empty site is before the text at its position, not inside it.
	slices.SortStableFunc(nodes, func(a, b *siteNode) int {
		if a.start == b.start && (a.end == a.start) != (b.end == b.start) {
			return cmp.Compare(a.end, b.end)
		}

		return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end))
	})

	var roots, stack []*siteNode
	for _, n := range nodes {
		for len(stack) > 0 && stack[len(stack)-1].end <= n.start {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			roots = append(roots, n)
			stack = append(stack, n)

			continue
		}
		top := stack[len(stack)-1]
		switch {
		case top.start == n.start && top.end == n.end:
			errs = append(errs, SiteError{Site: n.site, Err: errDuplicateSite})
		case n.end > top.end:
			errs = append(errs, SiteError{Site: n.site, Err: errOverlap})
		default:
			top.children = append(top.children, n)
			stack = append(stack, n)
		}
	}

	return roots, errs
}

// renderNode renders n's children, then n itself, into n.rendered.
func renderNode(fset *token.FileSet, file *token.File, src []byte, n *siteNode, rw Rewriter, errs []SiteError) []SiteError {
	for _, c := range n.children {
		errs = renderNode(fset, file, src, c, rw, errs)
	}
	inner := func(x ast.Node) string {
		start, end, err := nodeRange(fset, file, x)
		if err != nil {
			return ""
		}

		return splice(src, start, end, n.children)
	}
	original := splice(src, n.start, n.end, n.children)
	text, err := rw(n.site, inner)
	switch {
	case err != nil:
		errs = append(errs, SiteError{Site: n.site, Err: err})
		text = original
		n.fallback = true
	case !isBodyStart(n.site) && strings.Count(text, "\n") != strings.Count(original, "\n"):
		errs = append(errs, SiteError{Site: n.site, Err: errNewlineChanged})
		text = original
		n.fallback = true
	}
	n.rendered = text

	return errs
}

// splice returns src[start:end] with every site in sites (sorted, disjoint)
// that lies within the range replaced by its rendered text. A range that lies
// strictly inside a site is spliced from that site's children instead.
func splice(src []byte, start, end int, sites []*siteNode) string {
	var b strings.Builder
	pos := start
	for _, s := range sites {
		// A site wholly outside the range matches neither case.
		switch {
		case s.start >= start && s.end <= end:
			b.Write(src[pos:s.start])
			writeApart(&b, s.rendered)
			pos = s.end
		case s.start <= start && s.end >= end:
			return splice(src, start, end, s.children)
		}
	}
	// Source chunks only ever meet a rendered site, so this also keeps the
	// text after a site apart from it.
	writeApart(&b, string(src[pos:end]))

	return b.String()
}

// writeApart appends text to b, with a space between them when b ends and text
// starts with an identifier character, which would fuse the two into one
// token (#595: if+a became if_zzXor(...)).
func writeApart(b *strings.Builder, text string) {
	last, _ := utf8.DecodeLastRuneInString(b.String())
	first, _ := utf8.DecodeRuneInString(text)
	if b.Len() > 0 && text != "" && isIdentRune(last) && isIdentRune(first) {
		b.WriteByte(' ')
	}
	b.WriteString(text)
}

func isIdentRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// nodeRange returns n's byte range within file, unadjusted by //line
// directives. A node whose start or end is not in file is foreign.
func nodeRange(fset *token.FileSet, file *token.File, n ast.Node) (int, int, error) {
	if n == nil || !n.Pos().IsValid() || !n.End().IsValid() || n.End() < n.Pos() {
		return 0, 0, errBadRange
	}
	if fset.File(n.Pos()) != file || int(n.End()) > file.Base()+file.Size() {
		return 0, 0, errForeignFile
	}

	return file.Offset(n.Pos()), file.Offset(n.End()), nil
}

// renderedSpan is a placed site's byte range in its rendered file.
type renderedSpan struct {
	site       Site
	start, end int
}

// layoutSpans returns the rendered byte range of every placed site of a
// file rendered from roots. Text outside the sites is unchanged by Render, so
// a root, or a site nested in a site whose rewrite failed (and which kept its
// original text), lies at its original offset moved by the length change of
// the sites before it. A site nested in a rewritten site lies wherever the
// rewrite put its rendered text: the rewrite forms pass operands in their
// original order, so each child is found by searching the parent's text from
// the end of the previous child. A child that is not found gets no span, nor
// do its descendants, and an error in its text falls to the parent.
func layoutSpans(roots []*siteNode) []renderedSpan {
	var out []renderedSpan
	layoutChildren(roots, 0, 0, false, "", &out)

	return out
}

// layoutChildren places nodes, the children of a site rendered at base whose
// original text started at origStart. rewritten says the parent's text is a
// rewrite (text), not its original text with the children spliced in.
func layoutChildren(nodes []*siteNode, base, origStart int, rewritten bool, text string, out *[]renderedSpan) {
	delta, cursor := 0, 0
	for _, n := range nodes {
		var start int
		if rewritten {
			i := strings.Index(text[cursor:], n.rendered)
			if i < 0 {
				continue
			}
			start = base + cursor + i
			cursor += i + len(n.rendered)
		} else {
			start = base + n.start - origStart + delta
			delta += len(n.rendered) - (n.end - n.start)
		}
		if !n.fallback {
			*out = append(*out, renderedSpan{site: n.site, start: start, end: start + len(n.rendered)})
		}
		layoutChildren(n.children, start, n.start, !n.fallback, n.rendered, out)
	}
}
