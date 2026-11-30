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
	"context"
	"fmt"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// TestFeatureConstantGroupsBehave is TestFeatureFormsBehave for the sites inside a
// constant-valued operand of a non-constant expression: every site of
// testdata/constgroup is placed -- each maximal constant operand as one
// constant site -- and under each mutant id the schema prints what the plain
// mutant prints.
func TestFeatureConstantGroupsBehave(t *testing.T) {
	t.Parallel()
	fx := renderFixture(t, "constgroup", formsMutators)
	// The fixture must hold what it is there for: in Room, the mutant of
	// each of the two - folded into the constant, and the third - outside it.
	roomLine := 0
	for i, l := range strings.Split(string(fx.src), "\n") {
		if strings.Contains(l, "return maxIdentifier - len(databaseNamePrefix)") {
			roomLine = i + 1
		}
	}
	var room []string
	for _, p := range fx.plain {
		if fx.fset.Position(p.pos).Line == roomLine {
			room = append(room, fmt.Sprintf("%s@%d", p.mt, fx.fset.Position(p.pos).Column))
		}
	}
	if want := []string{"ARITHMETIC_BASE@23", "ARITHMETIC_BASE@49", "ARITHMETIC_BASE@60"}; !slices.Equal(room, want) {
		t.Errorf("Room has mutants %v, want %v: ARITHMETIC_BASE at each of three -", room, want)
	}
	// Wide's / -> * overflows int: the plain mutant does not compile, and is
	// never generated.
	if !slices.ContainsFunc(fx.gone, func(p plainMutant) bool { return p.tok == token.QUO }) {
		t.Error("Wide's overflowing / mutant was not dropped as not viable")
	}
	fx.runBehave(t, []string{
		"Room: 51\n", "Paren: 17\n", "NegSum: -21\n", "Compare: true false\n", "FloatOperand: 6\n", "FloatGroup: 5\n",
		"FloatNamed: 7.5\n", "Converted: 17\n", "Wide: 2305843009213693953\n",
		"LenArrayLength: 13\n", "LenArrayLengthGroup: 12\n", "LenElements: 7\n",
	})
}

// TestFeatureRewritePackagePlacesAGroupInPart checks the accounting of a constant
// group some of whose mutants are refused, through RewritePackage: each
// input mutant ends in exactly one of placed and dropped, the refused one
// dropped with its reason and the group placed with the rest.
func TestFeatureRewritePackagePlacesAGroupInPart(t *testing.T) {
	t.Parallel()
	dir := writeModule(t, map[string][]byte{pkgFile: []byte("package p\n\nfunc F(n int) int { return n + 6/(1*0+1) }\n")})
	pkg := loadPkg(t, dir, ".")
	sites := pkgSites(pkg)
	_, placed, dropped := schemata.RewritePackage(context.Background(), pkg, sites, "")
	ends := map[int]int{}
	for _, s := range placed {
		for _, m := range s.Muts {
			ends[m.ID]++
		}
	}
	var refused []schemata.Site
	for _, d := range dropped {
		refused = append(refused, d.Site)
		for _, m := range d.Site.Muts {
			ends[m.ID]++
		}
		if !strings.Contains(d.Err.Error(), "divides by zero") {
			t.Errorf("dropped with %v", d.Err)
		}
	}
	total := 0
	for _, s := range sites {
		for _, m := range s.Muts {
			total++
			if ends[m.ID] != 1 {
				t.Errorf("mutant %d ends in %d of placed and dropped, want 1", m.ID, ends[m.ID])
			}
		}
	}
	if len(refused) != 1 || len(refused[0].Muts) != 1 || len(refused[0].Members) != 1 || refused[0].Members[0].Tok != token.MUL {
		t.Fatalf("dropped %+v, want the one * mutant", refused)
	}
	if len(placed) != 2 || total != 4 {
		t.Errorf("placed %d sites of %d mutants, want the + site and the group", len(placed), total)
	}
}
