//go:build integration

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

package schemata_test

import (
	"bytes"
	"fmt"
	"go/token"
	"slices"
	"testing"
)

// TestFeatureStmtFormsBehave is TestFeatureFormsBehave for the statement forms: every
// site of testdata/stmt, of every mutator with a form, rendered into one
// schema binary that must print, under each mutant id, exactly what the plain
// mutant prints.
func TestFeatureStmtFormsBehave(t *testing.T) {
	t.Parallel()
	fx := renderFixture(t, "stmt", stmtMutators)
	covered := map[mutation]bool{}
	for _, p := range fx.plain {
		covered[p.mt] = true
	}
	for _, mt := range assignMutators {
		if !covered[mt] {
			t.Errorf("fixture has no %s mutant", mt)
		}
	}
	// The fixture must hold the sites a mutant is missing from: s -= t on a
	// string, and x = n for a count of another type than the value.
	var goneAssign []string
	for _, p := range fx.gone {
		if slices.Contains(assignMutators, p.mt) {
			goneAssign = append(goneAssign, fmt.Sprintf("%s %s line %d", p.mt, p.tok, fx.fset.Position(p.pos).Line))
		}
	}
	if len(goneAssign) == 0 {
		t.Error("no assignment mutant was dropped as not viable")
	}
	t.Logf("not viable: %v", goneAssign)

	// The fixture must hold the helper form of a shift whose count is a
	// constant, with its x = count mutant: SimpleShiftConst's nine sites.
	start := bytes.Index(fx.src, []byte("\nfunc SimpleShiftConst("))
	// The end of the function, also with the CRLF line ends of a Windows
	// checkout.
	end := start + bytes.Index(fx.src[start:], []byte("\n}"))
	if start < 0 || end < start {
		t.Fatal("fixture has no SimpleShiftConst")
	}
	constShifts := 0
	for _, p := range fx.plain {
		off := fx.fset.Position(p.pos).Offset
		if p.mt == removeSelfAssignments && off > start && off < end {
			constShifts++
		}
	}
	if constShifts != 9 {
		t.Errorf("SimpleShiftConst has %d viable REMOVE_SELF_ASSIGNMENTS mutants, want 9", constShifts)
	}

	// The fixture must exercise what it is there for: each side effect
	// once, the label taken, the closures per iteration.
	fx.runBehave(t, []string{
		"AddAssignSideEffectLHS: [[1 4 3] 1]\n", "AddAssignSideEffectRHS: [6 1]\n",
		"MapAssignNamedMap: [map[a:9 b:9] 2]\n", "LabelledAssign: [4 13]\n", "ForPostAddAssign: [0 3 6 9]\n",
		"SimpleShiftConst: [[48 6 96 6] map[0:48 1:1 2:24] 128 33]\n",
	})
}

// TestFeatureLoopCtrlFormsBehave is TestFeatureStmtFormsBehave for the break and continue
// form, over testdata/loopctrl.
func TestFeatureLoopCtrlFormsBehave(t *testing.T) {
	t.Parallel()
	fx := renderFixture(t, "loopctrl", []mutation{invertLoopCtrl})
	var breaks, continues, gone int
	for _, p := range fx.plain {
		if p.tok == token.BREAK {
			breaks++
		} else {
			continues++
		}
	}
	gone = len(fx.gone)
	// Five breaks and three continues compile as their opposite, and the two
	// breaks outside a loop do not.
	if breaks != 5 || continues != 3 || gone != 2 {
		t.Errorf("fixture has %d break, %d continue mutants, %d not viable; want 5, 3 and 2", breaks, continues, gone)
	}
	fx.runBehave(t, []string{
		"BreakInFor: [0 1 2]\n", "ContinueInFor: [0 2 4]\n", "BreakInSwitchInLoop: [0 0 10 2 20 3 30]\n",
		"BreakInSelectInLoop: [0 0 10 2 20]\n", "LabelledBreak: [0]\n", "LabelledContinueOuter: [0 10 20]\n",
		"RangeOverFuncBreak: [0 1 2]\n", "RangeOverFuncContinue: [1 3]\n",
	})
}
