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
	"bytes"
	"errors"
	"fmt"
	"go/format"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"text/template"
)

// ErrUnknownHelper is the panic value of HelperSet.Use for a name that is not
// one of the shared declarations.
var ErrUnknownHelper = errors.New("schemata: unknown helper")

// MutantEnv is the environment variable that selects the active mutant of a
// schema test binary. Its value is the id of the mutant. A process without
// it, or with a value that is not a positive number, runs no mutant.
const MutantEnv = "GREMLINS_MUTANT"

// helperDef is one shared declaration of the helper file. Its template is
// executed with the identifier prefix as dot.
type helperDef struct {
	template *template.Template
	name     string
	imports  []string
}

func def(name string, imports []string, src string) helperDef {
	return helperDef{name: name, imports: imports, template: template.Must(template.New(name).Parse(src))}
}

// Every mutant id is 1 or more, and Active is 0 when no mutant is active, so
// a test of Active against an id is false in a run without a mutant.
var helperDefs = []helperDef{
	def("Active", []string{"os", "strconv"}, `
// {{.}}Active is the mutant that this process runs: `+MutantEnv+`, or 0 for none.
var {{.}}Active = func() int { n, _ := {{.}}strconv.Atoi({{.}}os.Getenv("`+MutantEnv+`")); return n }()
`),
	def("Bit", nil, `
// {{.}}Bit is 1 while mutant id is active, else 0.
func {{.}}Bit(id int) uint {
	if {{.}}Active == id {
		return 1
	}
	return 0
}
`),
	def("Xor", nil, `
// {{.}}Xor is !b while mutant id is active, else b.
func {{.}}Xor[B ~bool](id int, b B) B {
	if {{.}}Active == id {
		return !b
	}
	return b
}
`),
	def(constraintInteger, nil, `
type {{.}}Integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}
`),
	def(constraintNumber, nil, `
type {{.}}Number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64 | ~complex64 | ~complex128
}
`),
	def(constraintAddable, nil, `
type {{.}}Addable interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64 | ~complex64 | ~complex128 | ~string
}
`),
	def(constraintOrdered, nil, `
type {{.}}Ordered interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr | ~float32 | ~float64 | ~string
}
`),
}

// The names of the constraint declarations. A constraint with a higher
// strictness admits a subset of the types of one with a lower strictness:
// Integer is in Number, and Number is in Addable.
const (
	constraintAny     = ""
	constraintAddable = "Addable"
	constraintNumber  = "Number"
	constraintInteger = "Integer"
	constraintOrdered = "Ordered"
)

// strictness orders the arithmetic constraints.
var strictness = map[string]int{constraintAny: 0, constraintAddable: 1, constraintNumber: 2, constraintInteger: 3}

// operatorConstraint is the arithmetic constraint of the operand type of an
// arithmetic, bitwise, or assignment operator: the types that support it.
// ok is false for an operator outside these.
func operatorConstraint(tok token.Token) (string, bool) {
	switch tok { //nolint:exhaustive // other operators have no arithmetic constraint
	case token.ADD, token.ADD_ASSIGN:
		return constraintAddable, true
	case token.SUB, token.MUL, token.QUO, token.SUB_ASSIGN, token.MUL_ASSIGN, token.QUO_ASSIGN:
		return constraintNumber, true
	case token.REM, token.AND, token.OR, token.XOR, token.AND_NOT, token.SHL, token.SHR,
		token.REM_ASSIGN, token.AND_ASSIGN, token.OR_ASSIGN, token.XOR_ASSIGN, token.AND_NOT_ASSIGN,
		token.SHL_ASSIGN, token.SHR_ASSIGN:
		return constraintInteger, true
	case token.ASSIGN:
		return constraintAny, true
	}

	return "", false
}

// strictest returns the strictest arithmetic constraint of the operators,
// or false when one of them has none.
func strictest(toks ...token.Token) (string, bool) {
	out := constraintAny
	for _, t := range toks {
		c, ok := operatorConstraint(t)
		if !ok {
			return "", false
		}
		if strictness[c] > strictness[out] {
			out = c
		}
	}

	return out, true
}

// tokenNames names the operator tokens in helper names.
var tokenNames = map[token.Token]string{
	token.ADD: "ADD", token.SUB: "SUB", token.MUL: "MUL", token.QUO: "QUO", token.REM: "REM",
	token.AND: "AND", token.OR: "OR", token.XOR: "XOR", token.AND_NOT: "ANDNOT",
	token.SHL: "SHL", token.SHR: "SHR",
	token.LSS: "LSS", token.LEQ: "LEQ", token.GTR: "GTR", token.GEQ: "GEQ", token.EQL: "EQL", token.NEQ: "NEQ",
	token.INC: "INC", token.DEC: "DEC",
	token.ADD_ASSIGN: "ADDA", token.SUB_ASSIGN: "SUBA", token.MUL_ASSIGN: "MULA", token.QUO_ASSIGN: "QUOA",
	token.REM_ASSIGN: "REMA", token.AND_ASSIGN: "ANDA", token.OR_ASSIGN: "ORA", token.XOR_ASSIGN: "XORA",
	token.AND_NOT_ASSIGN: "ANDNOTA", token.SHL_ASSIGN: "SHLA", token.SHR_ASSIGN: "SHRA", token.ASSIGN: "SET",
}

// arm is one mutant of a site in a generated helper: the id parameter of the
// mutant and the replacement token of its edit.
type arm struct {
	id int
	to token.Token
}

// helperName is the name, without the prefix, of the helper of the operator
// orig with the replacement tokens of arms, in order. kind separates helpers
// of one operator with different parameters, for example "U" for a unary
// operator or "Map" for a map entry.
func helperName(kind string, orig token.Token, arms []arm) string {
	names := []string{kind + tokenNames[orig]}
	for _, a := range arms {
		names = append(names, tokenNames[a.to])
	}

	return strings.Join(names, "_")
}

// idParams returns the id parameters of a helper with n arms: "i0, i1 int".
func idParams(n int) string {
	names := make([]string, n)
	for i := range names {
		names[i] = "i" + strconv.Itoa(i)
	}

	return strings.Join(names, ", ") + " int"
}

// switchArms returns the switch on Active with one case for each arm. body
// returns the statements of an arm for its replacement token.
func switchArms(prefix string, arms []arm, body func(to token.Token) string) string {
	var b text
	b.addf("\tswitch %sActive {\n", prefix)
	for i, a := range arms {
		b.addf("\tcase i%d:\n\t\t%s\n", i, body(a.to))
	}
	b.add("\t}\n")

	return b.String()
}

// HelperSet collects the declarations that one package's rewritten files
// use, and generates the file that declares them. The zero value is ready to
// use.
type HelperSet struct {
	used map[string]bool
	raw  []string
}

// Use marks the shared declaration name (the suffix after the prefix, for
// example "Xor") as needed. It panics with ErrUnknownHelper for any other
// name: a misspelt name is a bug in the rewriter, better caught here than as
// an undefined identifier in a package that then fails to build.
func (h *HelperSet) Use(name string) {
	if !slices.ContainsFunc(helperDefs, func(d helperDef) bool { return d.name == name }) {
		panic(fmt.Errorf("%w: %q (want one of %s)", ErrUnknownHelper, name, helperNames()))
	}
	if h.used == nil {
		h.used = map[string]bool{}
	}
	h.used[name] = true
}

// AddRaw appends a generated declaration, already carrying the prefix. It
// may refer to Active, which every file declares, and to the shared
// declarations passed to Use, but not to any import. Code identical to code
// already added is dropped, so that sites sharing a helper may each add it.
func (h *HelperSet) AddRaw(code string) {
	if !slices.Contains(h.raw, code) {
		h.raw = append(h.raw, code)
	}
}

// File returns the helper file for package pkgName with every generated
// identifier starting with prefix -- import names included, so that a
// package-level os or strconv in the user's package cannot collide with the
// file's imports. It declares Active, the declarations passed to Use (in a
// fixed order, whatever the order of the calls) and the AddRaw code, and
// imports only what those need. The result is gofmt-formatted. If it does
// not format -- AddRaw code that does not parse -- the error is returned
// with the unformatted source, for the message.
func (h *HelperSet) File(pkgName, prefix string) ([]byte, error) {
	var body bytes.Buffer
	var imports []string
	for _, d := range helperDefs {
		if d.name != "Active" && !h.used[d.name] {
			continue
		}
		if err := d.template.Execute(&body, prefix); err != nil {
			panic(err) // the templates are fixed and dot is a string: unreachable
		}
		imports = append(imports, d.imports...)
	}
	slices.Sort(imports)
	imports = slices.Compact(imports)

	var out text
	out.add("// Code generated by gremlins schemata. DO NOT EDIT.\n\npackage ", pkgName, "\n\nimport (\n")
	for _, imp := range imports {
		out.add("\t", prefix, imp, " \"", imp, "\"\n")
	}
	out.add(")\n", body.String())
	for _, r := range h.raw {
		out.add("\n", r, "\n")
	}

	unformatted := []byte(out.String())
	src, err := format.Source(unformatted)
	if err != nil {
		return unformatted, fmt.Errorf("schemata: helper file for %s: %w", pkgName, err)
	}

	return src, nil
}

// helperNames lists the names Use accepts, for messages.
func helperNames() string {
	names := make([]string, 0, len(helperDefs))
	for _, d := range helperDefs {
		names = append(names, d.name)
	}

	return strings.Join(names, ", ")
}

// constraintRef is the reference to the constraint c in a helper of the
// prefix, marking it as used. The empty constraint is any.
func (h *HelperSet) constraintRef(prefix, c string) string {
	if c == constraintAny {
		return "any"
	}
	h.Use(c)

	return prefix + c
}

// binaryHelper adds the helper of the binary operator orig, whose operands
// have one type that satisfies constraint c, and returns its name. While the
// mutant of an arm is active, the helper returns l <to> r. A comparison
// returns bool, and any other operator the operand type.
func (h *HelperSet) binaryHelper(prefix string, orig token.Token, arms []arm, c string) string {
	name := prefix + helperName("", orig, arms)
	result := "T"
	if comparison(orig) {
		result = "bool"
	}
	body := switchArms(prefix, arms, func(to token.Token) string { return "return l " + to.String() + " r" })
	h.AddRaw(fmt.Sprintf("func %s[T %s](%s, l, r T) %s {\n%s\treturn l %s r\n}",
		name, h.constraintRef(prefix, c), idParams(len(arms)), result, body, orig))

	return name
}

// shiftHelper adds the helper of the shift orig, whose left operand has an
// integer type T and whose count has an integer type U, and returns its
// name.
func (h *HelperSet) shiftHelper(prefix string, orig token.Token, arms []arm) string {
	name := prefix + helperName("", orig, arms)
	integer := h.constraintRef(prefix, constraintInteger)
	body := switchArms(prefix, arms, func(to token.Token) string { return "return l " + to.String() + " r" })
	h.AddRaw(fmt.Sprintf("func %s[T, U %s](%s, l T, r U) T {\n%s\treturn l %s r\n}",
		name, integer, idParams(len(arms)), body, orig))

	return name
}

// unaryHelper adds the helper of the unary operator orig, + or -, of a
// numeric operand, and returns its name.
func (h *HelperSet) unaryHelper(prefix string, orig token.Token, arms []arm) string {
	name := prefix + helperName("U", orig, arms)
	body := switchArms(prefix, arms, func(to token.Token) string { return "return " + to.String() + "x" })
	h.AddRaw(fmt.Sprintf("func %s[T %s](%s, x T) T {\n%s\treturn %sx\n}",
		name, h.constraintRef(prefix, constraintNumber), idParams(len(arms)), body, orig))

	return name
}

// statementHelper adds the helper of the statement orig, an increment, a
// decrement or an assignment operator, on the operand that target names, and
// returns its name. onMap selects the operand m[k] of a map, else *p. value
// is the type of the right operand of an assignment operator, "" for an
// increment or decrement. typeParams are the type parameters of the operand
// and of value. variant separates the names of helpers of one statement with
// other type parameters, for example "X" for a shift count of its own type.
func (h *HelperSet) statementHelper(prefix, variant string, orig token.Token, arms []arm, onMap bool, typeParams, value string) string {
	kind, target, params := "", "*p", "p *T"
	if onMap {
		kind, target, params = "Map", "m[k]", "m M, k K"
		typeParams = "M ~map[K]T, K comparable, " + typeParams
	}
	if value != "" {
		params += ", v " + value
	}
	stmt := func(tok token.Token) string {
		if value == "" {
			return target + tok.String()
		}

		return target + " " + tok.String() + " v"
	}
	name := prefix + variant + kind + helperName("", orig, arms)
	body := switchArms(prefix, arms, func(to token.Token) string { return stmt(to) + "\n\t\treturn" })
	h.AddRaw(fmt.Sprintf("func %s[%s](%s, %s) {\n%s\t%s\n}", name, typeParams, idParams(len(arms)), params, body, stmt(orig)))

	return name
}

// comparison reports whether tok is a comparison operator.
func comparison(tok token.Token) bool {
	return tok.IsOperator() && tok.Precedence() == token.EQL.Precedence()
}
