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
	"go/ast"
	"testing"
)

func TestFeatureTargetInternalHelpers(t *testing.T) {
	t.Run("targetRegexpError quotes non-syntax errors", func(t *testing.T) {
		err := targetRegexpError{err: errors.New("raw\x1b\ntext")}
		if got, want := err.Error(), `"raw\x1b\ntext"`; got != want {
			t.Errorf("targetRegexpError.Error() = %s, want %s", got, want)
		}
	})

	t.Run("funcDeclName rejects malformed receiver ASTs", func(t *testing.T) {
		emptyRecv := &ast.FuncDecl{
			Recv: &ast.FieldList{},
			Name: ast.NewIdent("Method"),
		}
		if got := funcDeclName(emptyRecv); got != "" {
			t.Errorf("funcDeclName(empty receiver) = %q, want empty", got)
		}

		selectorRecv := &ast.FuncDecl{
			Recv: &ast.FieldList{
				List: []*ast.Field{{
					Type: &ast.SelectorExpr{X: ast.NewIdent("pkg"), Sel: ast.NewIdent("Type")},
				}},
			},
			Name: ast.NewIdent("Method"),
		}
		if got := funcDeclName(selectorRecv); got != "" {
			t.Errorf("funcDeclName(selector receiver) = %q, want empty", got)
		}
	})
}
