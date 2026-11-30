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
	"slices"
	"strconv"
	"strings"
)

// assign rewrites the op= statement n. In a block -- a block statement, a
// case or comm clause body, behind any labels -- it becomes a switch on the
// active mutant on the statement's one line, each arm the statement with its
// operator replaced, its operands' text repeated: only one arm runs, so each
// operand is evaluated once, as before. In a simple-statement position (an
// if, switch or for clause), or where an operand spans lines, it becomes a
// call to a generated helper, which reaches the operand as &x or, for a map
// entry, as the map and the key.
func (r *rewriter) assign(s Site, n *ast.AssignStmt, inner func(ast.Node) string) (string, error) {
	if !assignOperator(n.Tok) || len(n.Lhs) != 1 || len(n.Rhs) != 1 {
		return "", fmt.Errorf("%w: assignment %s", ErrUnsupported, n.Tok)
	}
	arms, err := tokenArms(s, func(t token.Token) bool { return t == token.ASSIGN || assignOperator(t) })
	if err != nil {
		return "", err
	}
	lhs, rhs := n.Lhs[0], n.Rhs[0]
	lt, rt := r.info.Types[lhs].Type, r.info.Types[rhs].Type
	if lt == nil || rt == nil {
		return "", fmt.Errorf("%w: operand without type information", ErrUnsupported)
	}
	toks := append([]token.Token{n.Tok}, armTokens(arms)...)
	c, _ := strictest(toks...)
	if c != constraintAny {
		if err := satisfies(lt, constraintTypes[c]); err != nil {
			return "", err
		}
	}
	// A shift count of its own type: x = n would not compile.
	mixed := shiftAssign(n.Tok) && !untyped(rt) && !types.Identical(lt, rt)
	if mixed && slices.Contains(toks, token.ASSIGN) {
		return "", fmt.Errorf("%w: %s with a count of type %v, not %v, replaced with =", ErrUnsupported, n.Tok, rt, lt)
	}
	block, err := r.inBlock(n)
	if err != nil {
		return "", err
	}
	tokEnd := n.TokPos + token.Pos(len(n.Tok.String()))
	l := strings.TrimRight(inner(srcRange{n.Pos(), n.TokPos}), " \t")
	v := strings.TrimLeft(inner(srcRange{tokEnd, n.End()}), " \t")
	if block && !strings.Contains(l+v, "\n") {
		return r.assignSwitch(n.Tok, arms, l, v), nil
	}

	typeParams, value, variant := "T "+r.h.constraintRef(r.prefix, c), "T", ""
	if mixed {
		if err := r.shiftCount(rt); err != nil {
			return "", err
		}
		typeParams, value, variant = "T, U "+r.h.constraintRef(r.prefix, constraintInteger), "U", "X"
	}
	args, onMap, ok := r.target(lhs, inner)
	if !ok {
		where := "a simple statement"
		if block {
			where = "a statement over several lines"
		}

		return "", fmt.Errorf("%w: op-assign in %s, neither addressable nor a map entry", ErrUnsupported, where)
	}
	name := r.h.statementHelper(r.prefix, variant, n.Tok, arms, onMap, typeParams, value)

	return r.call(name, armIDs(arms), append(args, v)...), nil
}

// assignOperator reports whether tok is an op= operator.
func assignOperator(tok token.Token) bool {
	return token.ADD_ASSIGN <= tok && tok <= token.AND_NOT_ASSIGN
}

// shiftAssign reports whether tok is <<= or >>=.
func shiftAssign(tok token.Token) bool {
	return tok == token.SHL_ASSIGN || tok == token.SHR_ASSIGN
}

// assignSwitch is the one-line switch form: an arm per mutant of the site,
// in order, then the original statement.
func (r *rewriter) assignSwitch(tok token.Token, arms []arm, l, v string) string {
	var b text
	b.add("switch ", r.prefix, "Active {")
	for _, a := range arms {
		b.addf(" case %d: %s %s %s;", a.id, l, a.to, v)
	}
	b.addf(" default: %s %s %s }", l, tok, v)

	return b.String()
}

// branch rewrites the break or continue n as an if on the active mutant, the
// original statement in the else arm and the other one, with the same label,
// in the then arm. An if is not a breakable statement, so an unlabelled break
// still leaves the switch, select or loop it did, and the whole form is one
// line.
func (r *rewriter) branch(s Site, n *ast.BranchStmt) (string, error) {
	other, ok := otherBranch[n.Tok]
	if !ok {
		return "", fmt.Errorf("%w: branch statement %s", ErrUnsupported, n.Tok)
	}
	arms, err := tokenArms(s, only(other))
	if err != nil {
		return "", err
	}
	// A continue is always in a loop, so a break is a mutant that compiles;
	// a break need not be, so refuse a continue that would not.
	if n.Tok == token.BREAK && !r.continuable(n) {
		return "", fmt.Errorf("%w: continue where no loop continues", ErrUnsupported)
	}
	label := ""
	if n.Label != nil {
		label = " " + n.Label.Name
	}
	tests := make([]string, len(arms))
	for i, a := range arms {
		tests[i] = r.prefix + "Active == " + strconv.Itoa(a.id)
	}

	return fmt.Sprintf("if %s { %s%s } else { %s%s }", strings.Join(tests, " || "), other, label, n.Tok, label), nil
}

// continuable reports whether a continue could stand where the break n does:
// for a labelled break, the label is a loop's; otherwise some loop of the
// same function encloses it.
func (r *rewriter) continuable(n *ast.BranchStmt) bool {
	for c, ok := ast.Node(n), true; ok; c, ok = r.parent(c) {
		switch c := c.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			return false
		case *ast.ForStmt, *ast.RangeStmt:
			if n.Label == nil {
				return true
			}
		case *ast.LabeledStmt:
			if n.Label != nil && c.Label.Name == n.Label.Name {
				switch c.Stmt.(type) {
				case *ast.ForStmt, *ast.RangeStmt:
					return true
				}

				return false
			}
		}
	}

	return false
}

// shiftCount refuses a count the helper's U cannot be inferred as an integer
// type from: an untyped constant is inferred as its default type, int or rune
// for an integer constant, but float64 for 2.0, legal Go as a count.
func (r *rewriter) shiftCount(t types.Type) error {
	if k := basicKind(t); untyped(t) && k != types.UntypedInt && k != types.UntypedRune {
		return fmt.Errorf("%w: shift count of type %v", ErrUnsupported, t)
	} else if !untyped(t) {
		return satisfies(t, constraintTypes[constraintInteger])
	}

	return nil
}

// inBlock reports whether the statement st is in a block -- where the switch
// form is a legal statement -- rather than in a simple-statement position,
// where only an expression statement is. Labels are looked through.
func (r *rewriter) inBlock(st ast.Stmt) (bool, error) {
	child := ast.Node(st)
	p, ok := r.parent(child)
	for ok {
		l, label := p.(*ast.LabeledStmt)
		if !label {
			break
		}
		child = l
		p, ok = r.parent(l)
	}
	if !ok {
		return false, fmt.Errorf("%w: statement outside the package's files", ErrUnsupported)
	}
	switch p := p.(type) {
	case *ast.BlockStmt, *ast.CaseClause:
		return true, nil
	case *ast.CommClause:
		if p.Comm != child {
			return true, nil
		}
	case *ast.ForStmt:
		if p.Init == child || p.Post == child {
			return false, nil
		}
	case *ast.IfStmt:
		if p.Init == child {
			return false, nil
		}
	case *ast.SwitchStmt:
		if p.Init == child {
			return false, nil
		}
	case *ast.TypeSwitchStmt:
		if p.Init == child {
			return false, nil
		}
	}

	return false, fmt.Errorf("%w: statement in a %T", ErrUnsupported, p)
}

// target returns the helper arguments that reach the assigned operand x, and
// whether they are a map entry's: &x for an addressable x, or the map and the
// key for a map entry, which is not addressable. The last result is false
// for anything else.
func (r *rewriter) target(x ast.Expr, inner func(ast.Node) string) ([]string, bool, bool) {
	if r.info.Types[x].Addressable() {
		return []string{"&" + inner(x)}, false, true
	}
	ix, isIndex := ast.Unparen(x).(*ast.IndexExpr)
	if !isIndex || !r.isMap(ix.X) {
		return nil, false, false
	}
	k := strings.Trim(inner(srcRange{ix.Lbrack + 1, ix.Rbrack}), " \t")

	return []string{inner(ix.X), k}, true, true
}

// parent returns n's parent in the package's files, building the parent
// map on first use.
func (r *rewriter) parent(n ast.Node) (ast.Node, bool) {
	if r.parents == nil {
		r.parents = map[ast.Node]ast.Node{}
		for _, f := range r.files {
			var stack []ast.Node
			ast.Inspect(f, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]

					return false
				}
				if len(stack) > 0 {
					r.parents[n] = stack[len(stack)-1]
				}
				stack = append(stack, n)

				return true
			})
		}
	}
	p, ok := r.parents[n]

	return p, ok
}
