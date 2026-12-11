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

package engine

import (
	"errors"
	"fmt"
	"go/ast"
	"regexp"
	"regexp/syntax"

	"github.com/OpenRAE/go-rae-gremlins/internal/configuration"
)

// ErrInvalidTarget reports an invalid include-files or include-functions expression.
var ErrInvalidTarget = errors.New("invalid target expression")

// Targets holds the compiled regular-expression filters for file and function
// selection during mutant discovery. The zero value disables both filters.
type Targets struct {
	files     []*regexp.Regexp
	functions []*regexp.Regexp
}

// NewTargets compiles the file and function target regular expressions. An
// empty slice disables its filter. An empty string item or a malformed regular
// expression returns an error that names the configuration key and zero-based
// item index and wraps ErrInvalidTarget.
func NewTargets(includeFiles, includeFunctions []string) (Targets, error) {
	files, fileErrs := compileTargetList(configuration.UnleashIncludeFilesKey, includeFiles)
	funcs, funcErrs := compileTargetList(configuration.UnleashIncludeFunctionsKey, includeFunctions)
	if err := errors.Join(append(fileErrs, funcErrs...)...); err != nil {
		return Targets{}, err
	}

	return Targets{files: files, functions: funcs}, nil
}

func compileTargetList(key string, exprs []string) ([]*regexp.Regexp, []error) {
	if len(exprs) == 0 {
		return nil, nil
	}
	compiled := make([]*regexp.Regexp, 0, len(exprs))
	var errs []error
	for i, expr := range exprs {
		if expr == "" {
			errs = append(errs, fmt.Errorf(
				"invalid value for configuration key %q item #%d: %w: empty regular expression",
				key, i, ErrInvalidTarget,
			))

			continue
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			errs = append(errs, fmt.Errorf(
				"invalid value for configuration key %q item #%d (%q): %w",
				key, i, expr, targetRegexpError{err: err},
			))

			continue
		}
		compiled = append(compiled, re)
	}

	return compiled, errs
}

type targetRegexpError struct {
	err error
}

func (e targetRegexpError) Error() string {
	var synErr *syntax.Error
	if errors.As(e.err, &synErr) {
		return fmt.Sprintf("error parsing regexp: %s: %q", synErr.Code, synErr.Expr)
	}

	return fmt.Sprintf("%q", e.err.Error())
}

func (e targetRegexpError) Unwrap() []error {
	return []error{ErrInvalidTarget, e.err}
}

// MatchFile reports whether the slash-separated physical file path matches the
// file filter, or true when file filtering is disabled.
func (t Targets) MatchFile(name string) bool {
	return matchAny(t.files, name)
}

// MatchFunction reports whether a normalized function or Type.Method name
// matches the function filter, or true when function filtering is disabled.
func (t Targets) MatchFunction(name string) bool {
	return matchAny(t.functions, name)
}

func matchAny(list []*regexp.Regexp, value string) bool {
	if len(list) == 0 {
		return true
	}
	for _, re := range list {
		if re.MatchString(value) {
			return true
		}
	}

	return false
}

// funcSelection holds the selected function declarations of one parsed file.
type funcSelection struct {
	decls  map[*ast.FuncDecl]bool
	filter bool
}

func (t Targets) selectedDecls(file *ast.File) funcSelection {
	if len(t.functions) == 0 {
		return funcSelection{}
	}
	decls := make(map[*ast.FuncDecl]bool)
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		if name := funcDeclName(fn); name != "" && t.MatchFunction(name) {
			decls[fn] = true
		}
	}

	return funcSelection{decls: decls, filter: true}
}

func (s funcSelection) includes(n *NodeToken) bool {
	return !s.filter || s.decls[n.owner]
}

// funcDeclName returns Name for a free function and BaseType.Name for a method.
func funcDeclName(decl *ast.FuncDecl) string {
	if decl.Recv == nil {
		return decl.Name.Name
	}
	if len(decl.Recv.List) == 0 {
		return ""
	}
	recv := receiverTypeName(decl.Recv.List[0].Type)
	if recv == "" {
		return ""
	}

	return recv + "." + decl.Name.Name
}

func receiverTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.ParenExpr:
		return receiverTypeName(e.X)
	case *ast.StarExpr:
		return receiverTypeName(e.X)
	case *ast.IndexExpr:
		return receiverTypeName(e.X)
	case *ast.IndexListExpr:
		return receiverTypeName(e.X)
	default:
		return ""
	}
}
