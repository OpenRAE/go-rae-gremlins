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
	"go/token"

	"golang.org/x/tools/go/packages"
)

// RewriterFactory exposes rewriterFactory, for tests that force a rewrite.
type RewriterFactory = rewriterFactory

// RewritePackageWith is RewritePackage with an injected rewriter.
func RewritePackageWith(ctx context.Context, pkg *packages.Package, sites []Site, tags string, newRW RewriterFactory) (map[string][]byte, []Site, []SiteError) {
	return rewritePackage(ctx, pkg, sites, tags, newRW, typeCheck)
}

// BinaryNames exposes binaryNames.
var BinaryNames = binaryNames

// BreakDupMutant returns err, a rewriter's request to duplicate a site's
// function, with mutant id's duplicate made not to type-check: its operator
// becomes &&, which no constant operand of an arithmetic site accepts. Any
// other err is returned as it is.
func BreakDupMutant(err error, id int) error {
	var d *dupError
	if errors.As(err, &d) {
		d.mutated[id] = Edit{Kind: ReplaceToken, To: token.LAND}
	}

	return err
}

// Mirrors of the helper constraints, which the external tests hold against
// the constraints the generated helpers declare.
var (
	NumberConstraint  = constraintTypes[constraintNumber]
	IntegerConstraint = constraintTypes[constraintInteger]
	OrderedConstraint = constraintTypes[constraintOrdered]
	AddableConstraint = constraintTypes[constraintAddable]
)

// ErrNewlineChanged exposes errNewlineChanged.
var ErrNewlineChanged = errNewlineChanged

// BuildFunc exposes buildFunc, the seam a test builds a package through.
type BuildFunc = buildFunc

// BuildTest returns the build that BuildAll uses with the build cache cache.
func BuildTest(cache string) BuildFunc { return goBuilder{cache: cache}.build }

// BuildAllWith exposes buildAll, BuildAll with an injected build.
var BuildAllWith = buildAll

// PrepareWith is Prepare with an injected build.
func PrepareWith(ctx context.Context, cfg BuildConfig, candidates []Candidate, nullRun NullRunFunc, build BuildFunc) (Plan, error) {
	return prepare(ctx, cfg, candidates, nullRun, prepareDeps{load: loadPackages, rewrite: RewritePackage, build: build})
}

// OutOfMemoryMarkers exposes outOfMemoryMarkers.
var OutOfMemoryMarkers = outOfMemoryMarkers

// ShowsOutOfMemory exposes showsOutOfMemory.
var ShowsOutOfMemory = showsOutOfMemory

// testArms returns the arms with ids and targets.
func testArms(ids []int, targets []token.Token) []arm {
	arms := make([]arm, len(ids))
	for i := range ids {
		arms[i] = arm{id: ids[i], to: targets[i]}
	}

	return arms
}

// BinaryHelper exposes HelperSet.binaryHelper, with the arm ids and targets.
func BinaryHelper(h *HelperSet, prefix string, orig token.Token, ids []int, targets []token.Token, c string) string {
	return h.binaryHelper(prefix, orig, testArms(ids, targets), c)
}

// ShiftHelper exposes HelperSet.shiftHelper.
func ShiftHelper(h *HelperSet, prefix string, orig token.Token, ids []int, targets []token.Token) string {
	return h.shiftHelper(prefix, orig, testArms(ids, targets))
}

// UnaryHelper exposes HelperSet.unaryHelper.
func UnaryHelper(h *HelperSet, prefix string, orig token.Token, ids []int, targets []token.Token) string {
	return h.unaryHelper(prefix, orig, testArms(ids, targets))
}

// StatementHelper exposes HelperSet.statementHelper.
func StatementHelper(h *HelperSet, prefix string, orig token.Token, ids []int, targets []token.Token,
	onMap bool, typeParams, value string,
) string {
	variant := ""
	if value == "U" {
		variant = "X"
	}

	return h.statementHelper(prefix, variant, orig, testArms(ids, targets), onMap, typeParams, value)
}

// ConstraintRef exposes HelperSet.constraintRef.
func ConstraintRef(h *HelperSet, prefix, c string) string { return h.constraintRef(prefix, c) }

// Strictest exposes strictest.
var Strictest = strictest
