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
// one binary behind a runtime switch (mutant schemata).
//
// The package does not know the mutation types. The caller gives each mutant
// as an Edit: the change that the mutant makes to the original source. The
// rewrite compiles that change in behind a test of the active mutant.
package schemata

import (
	"errors"
	"go/ast"
	"go/token"
)

// ErrUnsupported reports a mutation site the schemata rewrite cannot handle.
var ErrUnsupported = errors.New("schemata: unsupported site")

// EditKind is the kind of change that one mutant makes.
type EditKind int

const (
	// ReplaceToken replaces the operator token of the site with Edit.To.
	ReplaceToken EditKind = iota + 1
	// DoubleNegation changes the unary expression !x of the site to !!x.
	DoubleNegation
	// AddReturn adds the statement return Edit.Values before the statements
	// of the body of the function declaration of the site.
	AddReturn
)

// Edit is the change that one mutant makes to the original source.
type Edit struct {
	// Values are the Go expressions of the added return statement of an
	// AddReturn edit, in the order of the results. Each value is one line.
	Values []string
	Kind   EditKind
	// To is the replacement token of a ReplaceToken edit.
	To token.Token
}

// Mutant is one mutation at a Site, identified by a binary-wide ID.
type Mutant struct {
	Edit Edit
	ID   int
}

// Site is an AST node with the mutants that apply to it.
//
// The node of an operator site is the expression or statement of the
// operator, and Tok is the operator. The node of an AddReturn site is the
// function declaration, and Tok is token.FUNC.
//
// A constant group (see GroupConstantSites) is one Site for the sites inside
// a maximal constant-valued expression: Node is that expression, Tok is
// token.ILLEGAL, Members are the operator sites inside it, and Muts are all
// their mutants.
type Site struct {
	Node    ast.Node
	Muts    []Mutant
	Members []Site
	Tok     token.Token
}

// returnSite reports whether s is an AddReturn site: a function declaration
// whose mutants add a return statement at the start of the body.
func returnSite(s Site) (*ast.FuncDecl, bool) {
	fn, ok := s.Node.(*ast.FuncDecl)

	return fn, ok && s.Tok == token.FUNC && fn.Body != nil
}
