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
	"go/types"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// dropTok returns a rewriter factory that wraps NewRewriter but rewrites
// every binary site whose token is tok to 0, dropping its operands.
func dropTok(tok token.Token) schemata.RewriterFactory {
	return func(info *types.Info, sizes types.Sizes, files []*ast.File, prefix string, h *schemata.HelperSet) schemata.Rewriter {
		rw := schemata.NewRewriter(info, sizes, files, prefix, h)

		return func(s schemata.Site, inner func(ast.Node) string) (string, error) {
			if _, ok := s.Node.(*ast.BinaryExpr); ok && s.Tok == tok {
				return "0", nil
			}

			return rw(s, inner)
		}
	}
}
