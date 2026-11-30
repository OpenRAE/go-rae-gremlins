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
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"
)

// Mirrors of the helper constraints, for checking an operand type against
// them before a call the compiler would reject is emitted.
var (
	integerKinds = []types.BasicKind{
		types.Int, types.Int8, types.Int16, types.Int32, types.Int64,
		types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uint64, types.Uintptr,
	}
	numberKinds  = append(integerKinds[:len(integerKinds):len(integerKinds)], types.Float32, types.Float64, types.Complex64, types.Complex128)
	addableKinds = append(numberKinds[:len(numberKinds):len(numberKinds)], types.String)
	orderedKinds = append(integerKinds[:len(integerKinds):len(integerKinds)], types.Float32, types.Float64, types.String)

	// constraintTypes holds the mirror of each helper constraint by name.
	constraintTypes = map[string]*types.Interface{
		constraintInteger: constraint(integerKinds...),
		constraintNumber:  constraint(numberKinds...),
		constraintAddable: constraint(addableKinds...),
		constraintOrdered: constraint(orderedKinds...),
	}
)

// constraint is the interface ~k1 | ~k2 | ... over basic kinds.
func constraint(kinds ...types.BasicKind) *types.Interface {
	terms := make([]*types.Term, len(kinds))
	for i, k := range kinds {
		terms[i] = types.NewTerm(true, types.Typ[k])
	}
	it := types.NewInterfaceType(nil, []types.Type{types.NewUnion(terms)})
	it.Complete()

	return it
}

// srcRange is a source range that is not itself a node, passed to inner to read
// the text between and around a site's operands.
type srcRange struct{ pos, end token.Pos }

// Pos returns the start of the range.
func (s srcRange) Pos() token.Pos { return s.pos }

// End returns the end of the range.
func (s srcRange) End() token.Pos { return s.end }

// NewRewriter returns the Rewriter of the operator sites: comparisons,
// binary and unary arithmetic, bitwise operators and shifts, && and ||, !,
// ++ and --, the assignment operators, and break and continue. Each mutant
// of a site has an Edit, and the rewrite gives, while that mutant is active,
// what the edit gives, and the original otherwise. An expression site
// becomes one call to a helper prefixed with prefix, recorded in h, whose
// arguments are the site's operands -- each appearing exactly once, in their
// original order, with their original line breaks. A constant-valued site
// takes one of the constant forms instead (see constantForm), which depend
// on the context the site is in: files are the package's syntax, where that
// context is looked up. A constant group (see GroupConstantSites) takes one
// constant form for its whole expression. info must hold the Types and Uses
// of the package the sites come from; sizes are the target platform's (the
// package's TypesSizes), against which a constant's mutant values are held
// to fit their type, nil meaning the host's. A site outside those forms, an
// edit that its form cannot give, or a site whose operand types the helper
// cannot take, is refused with ErrUnsupported.
func NewRewriter(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *HelperSet) Rewriter {
	r := &rewriter{info: info, sizes: sizes, files: files, prefix: prefix, h: h}

	return r.rewrite
}

type rewriter struct {
	info  *types.Info
	sizes types.Sizes
	h     *HelperSet

	// parents maps each node of files to its parent, built by the first
	// call of parent.
	parents map[ast.Node]ast.Node
	files   []*ast.File
	prefix  string
}

func (r *rewriter) rewrite(s Site, inner func(ast.Node) string) (string, error) {
	if len(s.Muts) == 0 {
		return "", fmt.Errorf("%w: site has no mutants", ErrUnsupported)
	}
	if len(s.Members) > 0 {
		return r.constantGroup(s, inner)
	}
	switch n := s.Node.(type) {
	case *ast.BinaryExpr:
		if err := checkTok(s, n.Op); err != nil {
			return "", err
		}
		// The | of a type union is a BinaryExpr too, but no value.
		if !r.info.Types[n].IsValue() {
			return "", fmt.Errorf("%w: %s not in a value expression", ErrUnsupported, n.Op)
		}
		if r.info.Types[n].Value != nil {
			return r.constant(s, n, inner)
		}

		return r.binary(s, n, inner)
	case *ast.UnaryExpr:
		if err := checkTok(s, n.Op); err != nil {
			return "", err
		}
		if r.info.Types[n].Value != nil {
			return r.constant(s, n, inner)
		}

		return r.unary(s, n, inner)
	case *ast.IncDecStmt:
		if err := checkTok(s, n.Tok); err != nil {
			return "", err
		}

		return r.incDec(s, n, inner)
	case *ast.AssignStmt:
		if err := checkTok(s, n.Tok); err != nil {
			return "", err
		}

		return r.assign(s, n, inner)
	case *ast.BranchStmt:
		if err := checkTok(s, n.Tok); err != nil {
			return "", err
		}

		return r.branch(s, n)
	case *ast.FuncDecl:
		if _, ok := returnSite(s); !ok {
			return "", fmt.Errorf("%w: function site without a body or the func token", ErrUnsupported)
		}

		return "", r.returns(s, n)
	}

	return "", fmt.Errorf("%w: %T site", ErrUnsupported, s.Node)
}

// checkTok refuses a site whose token is not its node's.
func checkTok(s Site, op token.Token) error {
	if s.Tok != op {
		return fmt.Errorf("%w: site token %s is not the node's %s", ErrUnsupported, s.Tok, op)
	}

	return nil
}

// tokenArms returns the arms of the site's mutants, in their order. Each
// mutant must replace the operator with a token that allowed accepts.
func tokenArms(s Site, allowed func(token.Token) bool) ([]arm, error) {
	arms := make([]arm, 0, len(s.Muts))
	for _, m := range s.Muts {
		if m.Edit.Kind != ReplaceToken {
			return nil, fmt.Errorf("%w: edit of kind %d at %s", ErrUnsupported, m.Edit.Kind, s.Tok)
		}
		if m.Edit.To == s.Tok || !allowed(m.Edit.To) {
			return nil, fmt.Errorf("%w: no form replaces %s with %s", ErrUnsupported, s.Tok, m.Edit.To)
		}
		arms = append(arms, arm{id: m.ID, to: m.Edit.To})
	}

	return arms, nil
}

// armTokens returns the replacement tokens of arms.
func armTokens(arms []arm) []token.Token {
	toks := make([]token.Token, len(arms))
	for i, a := range arms {
		toks[i] = a.to
	}

	return toks
}

// only returns the check that accepts exactly the tokens toks.
func only(toks ...token.Token) func(token.Token) bool {
	return func(t token.Token) bool {
		for _, x := range toks {
			if t == x {
				return true
			}
		}

		return false
	}
}

// negation is the comparison operator whose result is the negation of
// tok's, for == and !=.
var negation = map[token.Token]token.Token{token.EQL: token.NEQ, token.NEQ: token.EQL}

// otherLogical is the other logical operator of && and ||.
var otherLogical = map[token.Token]token.Token{token.LAND: token.LOR, token.LOR: token.LAND}

// otherBranch is the other branch statement of break and continue.
var otherBranch = map[token.Token]token.Token{token.BREAK: token.CONTINUE, token.CONTINUE: token.BREAK}

// xor wraps text in one Xor call for each id: while one of the mutants is
// active, the result is the negation of text, else text.
func (r *rewriter) xor(ids []int, text string) string {
	for _, id := range ids {
		text = r.callShared("Xor", []int{id}, text)
	}

	return text
}

// armIDs returns the ids of arms.
func armIDs(arms []arm) []int {
	out := make([]int, len(arms))
	for i, a := range arms {
		out[i] = a.id
	}

	return out
}

// callShared returns the call of the shared declaration name, which it
// marks as used, with the arguments ids and args.
func (r *rewriter) callShared(name string, ids []int, args ...string) string {
	r.h.Use(name)

	return r.call(r.prefix+name, ids, args...)
}

// call returns name(ids..., args...) for the helper name, which carries the
// prefix. An argument that starts on a new line follows its comma directly.
func (r *rewriter) call(name string, ids []int, args ...string) string {
	parts := make([]string, 0, len(ids)+len(args))
	for _, id := range ids {
		parts = append(parts, strconv.Itoa(id))
	}
	parts = append(parts, args...)
	var b text
	b.add(name, "(")
	for i, p := range parts {
		switch {
		case i == 0:
		case strings.HasPrefix(p, "\n"):
			b.add(",")
		default:
			b.add(", ")
		}
		b.add(p)
	}
	b.add(")")

	return b.String()
}

func (r *rewriter) binary(s Site, e *ast.BinaryExpr, inner func(ast.Node) string) (string, error) {
	switch e.Op { //nolint:exhaustive // only the operators with a form; default refuses the rest
	case token.EQL, token.NEQ:
		arms, err := tokenArms(s, only(negation[e.Op]))
		if err != nil {
			return "", err
		}
		conv, err := r.boolResult(e)
		if err != nil {
			return "", err
		}
		// The negated comparison is the comparison as written, negated:
		// no operand types to match, and nothing to re-parenthesise.
		return convert(conv, r.xor(armIDs(arms), inner(e))), nil
	case token.LSS, token.LEQ, token.GTR, token.GEQ:
		arms, err := tokenArms(s, comparison)
		if err != nil {
			return "", err
		}
		conv, err := r.boolResult(e)
		if err != nil {
			return "", err
		}
		if err := r.operands(e, constraintTypes[constraintOrdered]); err != nil {
			return "", err
		}
		name := r.h.binaryHelper(r.prefix, e.Op, arms, constraintOrdered)

		return convert(conv, r.call(name, armIDs(arms), operandText(e, inner)...)), nil
	case token.SHL, token.SHR:
		arms, err := tokenArms(s, only(token.SHL, token.SHR))
		if err != nil {
			return "", err
		}

		return r.shift(e, arms, inner)
	case token.LAND, token.LOR:
		arms, err := tokenArms(s, only(otherLogical[e.Op]))
		if err != nil {
			return "", err
		}
		if err := r.logicalOperands(e); err != nil {
			return "", err
		}
		// l && r is Xor(id, Xor(id, l) && Xor(id, r)): with the mutant
		// active, !(!l && !r), which is l || r and, like it, evaluates r
		// only when l is false; and l || r likewise becomes l && r.
		ops := operandText(e, inner)
		x, y := r.xor(armIDs(arms), ops[0]), r.xor(armIDs(arms), ops[1])

		return r.xor(armIDs(arms), x+" "+e.Op.String()+" "+y), nil
	}
	c, ok := operatorConstraint(e.Op)
	if !ok || c == constraintAny {
		return "", fmt.Errorf("%w: binary %s", ErrUnsupported, e.Op)
	}
	arms, err := tokenArms(s, only(token.ADD, token.SUB, token.MUL, token.QUO, token.REM,
		token.AND, token.OR, token.XOR, token.AND_NOT))
	if err != nil {
		return "", err
	}
	c, _ = strictest(append([]token.Token{e.Op}, armTokens(arms)...)...)
	if err := r.operands(e, constraintTypes[c]); err != nil {
		return "", err
	}
	name := r.h.binaryHelper(r.prefix, e.Op, arms, c)

	return r.call(name, armIDs(arms), operandText(e, inner)...), nil
}

// shift rewrites a non-constant shift. Its result has the left operand's
// type, which the helper's T is inferred from, and its count may be of any
// integer type U. A constant left operand (1 << n) takes the type of the
// context, which inference would not give it, so the helper is instantiated
// with that type explicitly -- if it is a predeclared integer type, the only
// kind this can spell without an import.
func (r *rewriter) shift(e *ast.BinaryExpr, arms []arm, inner func(ast.Node) string) (string, error) {
	l, c := r.info.Types[e.X], r.info.Types[e.Y]
	if l.Type == nil || c.Type == nil {
		return "", fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	integer := constraintTypes[constraintInteger]
	// An untyped constant count is inferred as its default type: int or
	// rune, both integers; a float (x << 2.0, legal Go) would not be.
	if k := basicKind(c.Type); untyped(c.Type) && k != types.UntypedInt && k != types.UntypedRune {
		return "", fmt.Errorf("%w: shift count of type %v", ErrUnsupported, c.Type)
	} else if !untyped(c.Type) {
		if err := satisfies(c.Type, integer); err != nil {
			return "", err
		}
	}
	name := r.h.shiftHelper(r.prefix, e.Op, arms)
	out := r.call(name, armIDs(arms), operandText(e, inner)...)
	if l.Value == nil {
		if err := satisfies(l.Type, integer); err != nil {
			return "", err
		}

		return out, nil
	}
	t, ok := r.info.Types[e].Type.(*types.Basic)
	if !ok || t.Info()&types.IsInteger == 0 || t.Info()&types.IsUntyped != 0 {
		return "", fmt.Errorf("%w: shift of an untyped constant in a %s context", ErrUnsupported, r.info.Types[e].Type)
	}

	return name + "[" + t.Name() + "]" + strings.TrimPrefix(out, name), nil
}

// logicalOperands refuses a && or || whose rewrite would not have its type.
// Xor returns its operand's type, which for an untyped operand (a
// comparison, a constant) is bool: in a context of a named boolean type the
// rewrite would then not compile. go/types records the context's type even
// for such an operand, so whether an operand is typed is read from its
// syntax instead.
func (r *rewriter) logicalOperands(e *ast.BinaryExpr) error {
	t := r.info.Types[e].Type
	if t == nil {
		return fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	if types.Identical(t, types.Typ[types.Bool]) || types.Identical(t, types.Typ[types.UntypedBool]) {
		return nil
	}
	if !r.typedBool(e.X) || !r.typedBool(e.Y) {
		return fmt.Errorf("%w: %s of type %v with an operand that may be untyped", ErrUnsupported, e.Op, t)
	}

	return nil
}

// typedBool reports whether the boolean x is certainly typed: a variable, a
// typed constant, a field, a call, an index, a dereference, a type
// assertion, or ! or a logical operator over such operands.
func (r *rewriter) typedBool(x ast.Expr) bool {
	switch x := ast.Unparen(x).(type) {
	case *ast.Ident:
		return r.typedObject(x)
	case *ast.SelectorExpr:
		if _, ok := r.info.Selections[x]; ok {
			return true
		}

		return r.typedObject(x.Sel)
	case *ast.CallExpr:
		return !r.info.Types[x.Fun].IsBuiltin()
	case *ast.IndexExpr, *ast.StarExpr, *ast.TypeAssertExpr:
		return true
	case *ast.UnaryExpr:
		return x.Op == token.NOT && r.typedBool(x.X)
	case *ast.BinaryExpr:
		return (x.Op == token.LAND || x.Op == token.LOR) && r.typedBool(x.X) && r.typedBool(x.Y)
	}

	return false
}

// typedObject reports whether id names a variable or a typed constant.
func (r *rewriter) typedObject(id *ast.Ident) bool {
	switch obj := r.info.Uses[id].(type) {
	case *types.Var:
		return true
	case *types.Const:
		return !untyped(obj.Type())
	}

	return false
}

// operandText splits e's text at its operator: the left operand with the
// space before the operator dropped, and the right operand with the space
// after it dropped -- but any line break or comment kept, so the call has
// the lines the expression had.
func operandText(e *ast.BinaryExpr, inner func(ast.Node) string) []string {
	opEnd := e.OpPos + token.Pos(len(e.Op.String()))

	return []string{
		strings.TrimRight(inner(srcRange{e.Pos(), e.OpPos}), " \t"),
		strings.TrimLeft(inner(srcRange{opEnd, e.End()}), " \t"),
	}
}

// boolResult returns the type a comparison's helper call, which returns
// bool, is converted to (see namedBool).
func (r *rewriter) boolResult(e ast.Expr) (string, error) {
	return namedBool(r.info, e, r.nonParenParent(e), r.spellAt(e.Pos()))
}

// nonParenParent returns e's nearest ancestor that is not a parenthesis, or nil.
func (r *rewriter) nonParenParent(e ast.Expr) ast.Node {
	n, _ := r.parent(e)
	for {
		p, paren := n.(*ast.ParenExpr)
		if !paren {
			return n
		}
		n = r.parents[p]
	}
}

// operands refuses a binary site unless both operands have one type, which
// satisfies c, for the helper's single type parameter to be inferred as. An
// untyped constant operand takes the other operand's type, as it did in the
// original expression.
func (r *rewriter) operands(e *ast.BinaryExpr, c *types.Interface) error {
	l, rt := r.info.Types[e.X], r.info.Types[e.Y]
	var t types.Type
	switch {
	case l.Type == nil || rt.Type == nil:
		return fmt.Errorf("%w: operand without type information", ErrUnsupported)
	case !untyped(l.Type) && !untyped(rt.Type):
		if !types.Identical(l.Type, rt.Type) {
			return fmt.Errorf("%w: operand types %v and %v differ", ErrUnsupported, l.Type, rt.Type)
		}
		t = l.Type
	case !untyped(l.Type) && rt.Value != nil:
		t = l.Type
	case !untyped(rt.Type) && l.Value != nil:
		t = rt.Type
	default:
		return fmt.Errorf("%w: untyped operands %v and %v", ErrUnsupported, l.Type, rt.Type)
	}

	return satisfies(t, c)
}

func satisfies(t types.Type, c *types.Interface) error {
	if !types.Satisfies(t, c) {
		return fmt.Errorf("%w: operand type %v outside the helper's constraint %v", ErrUnsupported, t, c)
	}

	return nil
}

func untyped(t types.Type) bool {
	b, ok := t.(*types.Basic)

	return ok && b.Info()&types.IsUntyped != 0
}

func (r *rewriter) unary(s Site, e *ast.UnaryExpr, inner func(ast.Node) string) (string, error) {
	if e.Op == token.NOT {
		return r.not(s, e, inner)
	}
	if e.Op != token.SUB && e.Op != token.ADD {
		return "", fmt.Errorf("%w: unary %s", ErrUnsupported, e.Op)
	}
	arms, err := tokenArms(s, only(token.SUB, token.ADD))
	if err != nil {
		return "", err
	}
	t := r.info.Types[e.X].Type
	if t == nil || untyped(t) {
		return "", fmt.Errorf("%w: unary operand of type %v", ErrUnsupported, t)
	}
	if err := satisfies(t, constraintTypes[constraintNumber]); err != nil {
		return "", err
	}
	// The operand with any space after the operator dropped, line breaks and
	// comments kept.
	x := strings.TrimLeft(inner(srcRange{e.OpPos + 1, e.End()}), " \t")
	name := r.h.unaryHelper(r.prefix, e.Op, arms)

	return r.call(name, armIDs(arms), x), nil
}

// not rewrites !x, whose mutants double the negation: !!x is the negation
// of !x, so the rewrite is !x as written, negated while a mutant is active.
// A typed x gives !x its type, which Xor keeps; an untyped x gives an
// untyped !x, which Xor makes bool, converted to the type of the context.
func (r *rewriter) not(s Site, e *ast.UnaryExpr, inner func(ast.Node) string) (string, error) {
	muts := make([]int, 0, len(s.Muts))
	for _, m := range s.Muts {
		if m.Edit.Kind != DoubleNegation {
			return "", fmt.Errorf("%w: edit of kind %d at %s", ErrUnsupported, m.Edit.Kind, token.NOT)
		}
		muts = append(muts, m.ID)
	}
	conv := ""
	if !r.typedBool(e.X) {
		var err error
		if conv, err = r.boolResult(e); err != nil {
			return "", err
		}
	}

	return convert(conv, r.xor(muts, inner(e))), nil
}

// incDec rewrites x++ / x-- as a call statement, legal wherever the
// statement was, a for post statement included. The operand is evaluated
// once, by the call's arguments: &x for an addressable x, or the map and the
// key for a map entry, which is not addressable.
func (r *rewriter) incDec(s Site, st *ast.IncDecStmt, inner func(ast.Node) string) (string, error) {
	arms, err := tokenArms(s, only(token.INC, token.DEC))
	if err != nil {
		return "", err
	}
	t := r.info.Types[st.X].Type
	if t == nil {
		return "", fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	if err := satisfies(t, constraintTypes[constraintNumber]); err != nil {
		return "", err
	}
	args, onMap, ok := r.target(st.X, inner)
	if !ok {
		return "", fmt.Errorf("%w: %s operand neither addressable nor a map entry", ErrUnsupported, st.Tok)
	}
	name := r.h.statementHelper(r.prefix, "", st.Tok, arms, onMap, "T "+r.h.constraintRef(r.prefix, constraintNumber), "")

	return r.call(name, armIDs(arms), args...), nil
}

// isMap reports whether x has a map type. An operand of type-parameter
// type is refused even when its core type is a map: the helper's
// type arguments cannot be inferred from it.
func (r *rewriter) isMap(x ast.Expr) bool {
	t := r.info.Types[x].Type
	if t == nil {
		return false
	}
	if _, ok := t.(*types.TypeParam); ok {
		return false
	}
	_, ok := t.Underlying().(*types.Map)

	return ok
}
