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

// Package schemata rewrites Go source so that every mutant is compiled into
// one binary behind a runtime switch (mutant schemata), the technique of
// R. H. Untch, A. J. Offutt and M. J. Harrold, "Mutation Analysis Using Mutant
// Schemata", ISSTA 1993, pp. 139-148, https://doi.org/10.1145/154183.154265.
package schemata

import (
	"errors"
	"go/ast"
	"go/token"

	"github.com/go-gremlins/gremlins/internal/mutator"
)

// ErrUnsupported reports a mutation site the schemata rewrite cannot handle.
var ErrUnsupported = errors.New("schemata: unsupported site")

// Mutant is one mutation at a Site, identified by a binary-wide ID. IDs start
// at 1: the helpers read 0 as "no mutant", so a site with ID 0 is refused.
type Mutant struct {
	ID   int
	Type mutator.Type
	// Edits are what a mutant of a statement does to its source, in source
	// order: nil at an operator, whose Type and token say it.
	Edits []Edit
}

// Edit replaces the source from From to To, which lie in the site's node, with
// Text.
type Edit struct {
	Text     string
	From, To token.Pos
}

// Site is an AST node with the mutants that apply to it: at an operator, Tok,
// or at a statement, where Tok is ILLEGAL.
type Site struct {
	Node ast.Node
	Tok  token.Token
	Muts []Mutant
	// Members are the sites a constant expression's Site stands for, whose
	// Tok is token.ILLEGAL (see GroupConstantSites).
	Members []Site
}
