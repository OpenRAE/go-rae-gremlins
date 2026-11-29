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
	"bytes"
	"errors"
	"go/ast"
	"go/token"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// addReturn returns the AddReturn edit with values.
func addReturn(values ...string) schemata.Edit {
	return schemata.Edit{Kind: schemata.AddReturn, Values: values}
}

// funcSite returns the AddReturn site of the function declaration name of f,
// with a mutant for each edit, from id 1.
func funcSite(t *testing.T, f *ast.File, name string, edits ...schemata.Edit) schemata.Site {
	t.Helper()
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == name {
			s := schemata.Site{Node: fn, Tok: token.FUNC}
			for i, e := range edits {
				s.Muts = append(s.Muts, schemata.Mutant{ID: i + 1, Edit: e})
			}

			return s
		}
	}
	t.Fatalf("no function %s", name)

	return schemata.Site{}
}

// TestFeatureRenderAddReturn checks the text of an AddReturn site: the statement of
// each mutant spliced after the opening brace of the function, on that line,
// and the operator sites of the body rendered as without it.
func TestFeatureRenderAddReturn(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		src     string // a file after "package p\n\n"
		fn      string
		edits   []schemata.Edit
		ops     bool // render the operator sites of the file too
		want    string
		refusal string
	}{
		"void": {
			src: "var sink int\n\nfunc f(x int) {\n\tsink = x\n}\n", fn: "f", edits: []schemata.Edit{addReturn()},
			want: "var sink int\n\nfunc f(x int) {if _zzActive == 1 { return };\n\tsink = x\n}\n",
		},
		"two_return_mutants": {
			src: "func f(x int) (int, error) {\n\treturn x, nil\n}\n", fn: "f",
			edits: []schemata.Edit{addReturn("0", "nil"), addReturn("1", "nil")},
			want:  "func f(x int) (int, error) {if _zzActive == 1 { return 0, nil };if _zzActive == 2 { return 1, nil };\n\treturn x, nil\n}\n",
		},
		"with_an_operator_site": {
			src: "func f(x int) int {\n\treturn x + 1\n}\n", fn: "f", edits: []schemata.Edit{addReturn("0")}, ops: true,
			want: "func f(x int) int {if _zzActive == 2 { return 0 };\n\treturn _zzADD_SUB(1, x, 1)\n}\n",
		},
		"method_one_line": {
			src: "type T struct{}\n\nfunc (T) M() string { return \"a\" }\n", fn: "M", edits: []schemata.Edit{addReturn(`""`)},
			want: "type T struct{}\n\nfunc (T) M() string {if _zzActive == 1 { return \"\" }; return \"a\" }\n",
		},
		"token_edit": {
			src: "func f() int { return 1 }\n", fn: "f", edits: []schemata.Edit{replace(token.ADD)},
			refusal: "edit of kind",
		},
		"value_over_lines": {
			src: "func f() int { return 1 }\n", fn: "f", edits: []schemata.Edit{addReturn("1 +\n2")},
			refusal: "over several lines",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := []byte("package p\n\n" + tc.src)
			fset := token.NewFileSet()
			f, info := typeCheck(t, fset, pkgFile, src)
			sites := []schemata.Site{funcSite(t, f, tc.fn, tc.edits...)}
			if tc.ops {
				ops, _ := discover(f)
				for i := range ops {
					for j := range ops[i].Muts {
						ops[i].Muts[j].ID += len(tc.edits)
					}
				}
				// The operator site first: the ids are not in source order.
				sites = append(ops, sites...)
				for i := range sites[0].Muts {
					sites[0].Muts[i].ID = i + 1
				}
				sites[1].Muts[0].ID = len(sites[0].Muts) + 1
			}
			out, errs := schemata.Render(fset, fset.File(f.Pos()), src, sites,
				schemata.NewRewriter(info, nil, []*ast.File{f}, testPrefix, &schemata.HelperSet{}))
			if tc.refusal != "" {
				if len(errs) != 1 || !errors.Is(errs[0].Err, schemata.ErrUnsupported) || !strings.Contains(errs[0].Err.Error(), tc.refusal) {
					t.Errorf("errors %v; want one ErrUnsupported holding %q", errs, tc.refusal)
				}
				if !bytes.Equal(out, src) {
					t.Errorf("refused site changed the file:\n%s", out)
				}

				return
			}
			if len(errs) != 0 {
				t.Fatalf("sites refused: %v", errs)
			}
			if got := strings.TrimPrefix(string(out), "package p\n\n"); got != tc.want {
				t.Errorf("rendered\n%s\nwant\n%s", got, tc.want)
			}
			if got, want := bytes.Count(out, []byte("\n")), bytes.Count(src, []byte("\n")); got != want {
				t.Errorf("rendered file has %d lines, the original %d", got, want)
			}
		})
	}
}
