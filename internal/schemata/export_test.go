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

// AssignMutation exposes assignMutation, which the tests hold to the engine's table.
var AssignMutation = assignMutation

// ConstMutation exposes constMutation, held to the same table.
var ConstMutation = constMutation

// Mirrors of the helper constraints, held against the generated helpers.
var (
	NumberConstraint  = numberConstraint
	IntegerConstraint = integerConstraint
	OrderedConstraint = orderedConstraint
	StringConstraint  = stringConstraint
)

// ErrNewlineChanged exposes errNewlineChanged.
var ErrNewlineChanged = errNewlineChanged

// RewriterFactory exposes rewriterFactory, for tests that force a rewrite.
type RewriterFactory = rewriterFactory

// RewritePackageWith exposes rewritePackage with an injected rewriter.
var RewritePackageWith = rewritePackage

// DropFailing exposes dropFailing, for a source that is no package on disk.
var DropFailing = dropFailing

// BinaryNames exposes binaryNames.
var BinaryNames = binaryNames

// BuildFunc exposes buildFunc, the seam a test builds a package through.
type BuildFunc = buildFunc

// BuildTest exposes buildTest, the build BuildAll uses.
var BuildTest BuildFunc = buildTest

// BuildAllWith exposes buildAll, BuildAll with an injected build.
var BuildAllWith = buildAll

// PrepareWith exposes prepare, Prepare with an injected build.
var PrepareWith = prepare
