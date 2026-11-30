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
	"go/ast"
	"go/token"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// The schemata package does not know the mutation types: the engine gives
// each mutant as an edit. The tests of the package name the edits of their
// fixtures after the mutation types, with the replacements below. The engine
// tests hold the real mutation registry to the schema build.

// mutation names a group of fixture edits after the mutation type whose
// replacements they are.
type mutation string

// The fixture mutations.
const (
	arithmeticBase           mutation = "ARITHMETIC_BASE"
	conditionalsBoundary     mutation = "CONDITIONALS_BOUNDARY"
	conditionalsNegation     mutation = "CONDITIONALS_NEGATION"
	incrementDecrement       mutation = "INCREMENT_DECREMENT"
	invertAssignments        mutation = "INVERT_ASSIGNMENTS"
	invertBitwise            mutation = "INVERT_BITWISE"
	invertBitwiseAssignments mutation = "INVERT_BWASSIGN"
	invertLogical            mutation = "INVERT_LOGICAL"
	invertLoopCtrl           mutation = "INVERT_LOOPCTRL"
	invertNegatives          mutation = "INVERT_NEGATIVES"
	removeSelfAssignments    mutation = "REMOVE_SELF_ASSIGNMENTS"
)

func (m mutation) String() string { return string(m) }

// fixtureOrder is the order of the mutants of one operator.
var fixtureOrder = []mutation{
	invertNegatives, arithmeticBase, conditionalsBoundary, conditionalsNegation,
	incrementDecrement, invertAssignments, removeSelfAssignments, invertBitwise,
	invertBitwiseAssignments, invertLogical, invertLoopCtrl,
}

// fixtureReplacements holds the replacement token of each operator for each
// mutation type of the fixtures.
var fixtureReplacements = map[mutation]map[token.Token]token.Token{
	invertNegatives: {token.SUB: token.ADD},
	arithmeticBase: {
		token.ADD: token.SUB, token.SUB: token.ADD, token.MUL: token.QUO, token.QUO: token.MUL, token.REM: token.MUL,
	},
	conditionalsBoundary: {
		token.GEQ: token.GTR, token.GTR: token.GEQ, token.LEQ: token.LSS, token.LSS: token.LEQ,
	},
	conditionalsNegation: {
		token.EQL: token.NEQ, token.NEQ: token.EQL, token.GEQ: token.LSS,
		token.GTR: token.LEQ, token.LEQ: token.GTR, token.LSS: token.GEQ,
	},
	incrementDecrement: {token.INC: token.DEC, token.DEC: token.INC},
	invertAssignments: {
		token.ADD_ASSIGN: token.SUB_ASSIGN, token.SUB_ASSIGN: token.ADD_ASSIGN,
		token.MUL_ASSIGN: token.QUO_ASSIGN, token.QUO_ASSIGN: token.MUL_ASSIGN, token.REM_ASSIGN: token.MUL_ASSIGN,
	},
	removeSelfAssignments: {
		token.ADD_ASSIGN: token.ASSIGN, token.SUB_ASSIGN: token.ASSIGN, token.MUL_ASSIGN: token.ASSIGN,
		token.QUO_ASSIGN: token.ASSIGN, token.REM_ASSIGN: token.ASSIGN, token.AND_ASSIGN: token.ASSIGN,
		token.OR_ASSIGN: token.ASSIGN, token.XOR_ASSIGN: token.ASSIGN, token.AND_NOT_ASSIGN: token.ASSIGN,
		token.SHL_ASSIGN: token.ASSIGN, token.SHR_ASSIGN: token.ASSIGN,
	},
	invertBitwise: {
		token.AND: token.OR, token.OR: token.AND, token.XOR: token.AND, token.AND_NOT: token.AND,
		token.SHL: token.SHR, token.SHR: token.SHL,
	},
	invertBitwiseAssignments: {
		token.AND_ASSIGN: token.OR_ASSIGN, token.OR_ASSIGN: token.AND_ASSIGN, token.XOR_ASSIGN: token.AND_ASSIGN,
		token.AND_NOT_ASSIGN: token.AND_ASSIGN, token.SHL_ASSIGN: token.SHR_ASSIGN, token.SHR_ASSIGN: token.SHL_ASSIGN,
	},
	invertLogical:  {token.LAND: token.LOR, token.LOR: token.LAND},
	invertLoopCtrl: {token.BREAK: token.CONTINUE, token.CONTINUE: token.BREAK},
}

// replace returns the edit that replaces an operator with to.
func replace(to token.Token) schemata.Edit {
	return schemata.Edit{Kind: schemata.ReplaceToken, To: to}
}

// fixtureEdit returns the edit of mutation type mt at the operator tok, and
// false when mt does not mutate tok. unary says that tok is the operator of
// a unary expression: a unary - is INVERT_NEGATIVES only, a unary + is
// ARITHMETIC_BASE only, and the other unary operators have no edit here.
func fixtureEdit(mt mutation, tok token.Token, unary bool) (schemata.Edit, bool) {
	if unary {
		switch {
		case tok == token.SUB && mt == invertNegatives, tok == token.ADD && mt == arithmeticBase:
			return replace(fixtureReplacements[mt][tok]), true
		case tok == token.NOT && mt == invertLogical:
			return schemata.Edit{Kind: schemata.DoubleNegation}, true
		}

		return schemata.Edit{}, false
	}
	if mt == invertNegatives {
		return schemata.Edit{}, false
	}
	to, ok := fixtureReplacements[mt][tok]
	if !ok {
		return schemata.Edit{}, false
	}

	return replace(to), true
}

// fixtureTypes returns the mutation types of the fixtures at the operator
// node n, in fixtureOrder, with the operator, its position, and whether it is
// unary. ok is false for a node that is not an operator node.
func fixtureTypes(n ast.Node) (mts []mutation, tok token.Token, pos token.Pos, unary bool, ok bool) {
	switch n := n.(type) {
	case *ast.BinaryExpr:
		tok, pos = n.Op, n.OpPos
	case *ast.UnaryExpr:
		tok, pos, unary = n.Op, n.OpPos, true
	case *ast.IncDecStmt:
		tok, pos = n.Tok, n.TokPos
	case *ast.AssignStmt:
		tok, pos = n.Tok, n.TokPos
	case *ast.BranchStmt:
		tok, pos = n.Tok, n.TokPos
	default:
		return nil, 0, 0, false, false
	}
	for _, mt := range fixtureOrder {
		if _, has := fixtureEdit(mt, tok, unary); has {
			mts = append(mts, mt)
		}
	}

	return mts, tok, pos, unary, true
}

// fixtureMutant returns the mutant id of mutation type mt at the operator tok.
func fixtureMutant(id int, mt mutation, tok token.Token, unary bool) schemata.Mutant {
	edit, ok := fixtureEdit(mt, tok, unary)
	if !ok {
		panic("no fixture edit of " + mt.String() + " at " + tok.String())
	}

	return schemata.Mutant{ID: id, Edit: edit}
}
