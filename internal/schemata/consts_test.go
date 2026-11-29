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

// The names, paths, and texts that several tests use.
const (
	pkgFile         = "p.go"
	pkgTestFile     = "p_test.go"
	goModFile       = "go.mod"
	mainFile        = "main.go"
	helpersFile     = "helpers.go"
	formsFile       = "forms.go"
	formsTestFile   = "forms_test.go"
	schemataFile    = "gremlins_schemata.go"
	twoPkgsDir      = "testdata/twopkgs"
	oldGoDir        = "testdata/oldgo"
	okPkg           = "twopkgs/ok"
	badPkg          = "twopkgs/bad"
	okPattern       = "./ok"
	badPattern      = "./bad"
	gremlinsHelper  = "zz__gremlins_schema.go"
	undefinedNope   = "undefined: _gremlinsNope"
	unattributable  = "unattributable type error: "
	notNameable     = "not nameable"
	noLoopContinues = "no loop continues"
	blankMath       = "import _ \"math\"\n"
	site1Float64    = "_zzSite1[float64]()"
	funcAdd         = "func f(a, b int) int { return a + b }"
	funcLess        = "func f(a, b int) bool { return a < b }"
	funcBreak       = "func f() { for { break } }"
	breakForm       = "if _zzActive == 1 { continue } else { break }"
	addPlus         = "ARITHMETIC_BASE +"
	prefix2         = "_gremlins2"

	// The names of the helper declarations.
	declNumber  = "Number"
	declInteger = "Integer"
	declOrdered = "Ordered"
	declXor     = "Xor"
	zzNumber    = "_zzNumber"

	// The operand types and tables of the helper fixture.
	typeInt     = "int"
	typeFloat64 = "float64"
	typeString  = "string"
	typeUint8   = "uint8"
	typeMyInt   = "myInt"
	tableNzI    = "nzI"
	tableNzF    = "nzF"
	tableBitI   = "bitI"
	tableBitU   = "bitU"
	tableShI    = "shI"
	tableShM    = "shM"
)
