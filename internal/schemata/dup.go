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
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"
)

// A compile-time site -- in a const declaration, an array length or a
// constant composite literal key -- cannot switch at run time: its value is
// folded, and may be needed, by the compiler. Inside a function
// declaration's body its scope is that one function, so each of its mutants
// k is placed by a copy of the function with the plain mutant's edit,
// named prefix_D<k>_<name> and appended after the file's last line, and a
// jump into it spliced after the original's opening brace:
//
//	func F(x int) int {if _gremlinsActive == 3 { return _gremlins_D3_F(x) }; ...
//
// While mutant k is active, code inside the copy runs in one extra stack
// frame, under the copy's name; nothing else differs.

// dupError is what a rewriter returns, as its error, for a compile-time
// site in the body of the function declaration fn: the site keeps its text
// and render places each of its mutants by duplicating fn. It wraps
// ErrUnsupported, so that a caller that does not duplicate refuses the site.
type dupError struct {
	fn     *ast.FuncDecl
	prefix string
	// mutated maps each of the site's mutant ids to the edit of the plain
	// mutant.
	mutated map[int]Edit
}

func (d *dupError) Error() string {
	return fmt.Sprintf("%v: compile-time site, placed by duplicating %s", ErrUnsupported, d.fn.Name.Name)
}

func (d *dupError) Unwrap() error { return ErrUnsupported }

// dupSite returns the request to duplicate fn for the compile-time site s,
// whose node is e, or refuses it: in init, which nothing can call; in a
// function with a //go: directive other than //go:noinline, which a copy
// would lose; with a blank type parameter, which the jump cannot forward;
// and a mutant whose edit the copy cannot make (see dupEdit).
func (r *rewriter) dupSite(s Site, e ast.Expr, fn *ast.FuncDecl) error {
	if fn.Recv == nil && fn.Name.Name == "init" {
		return fmt.Errorf("%w: compile-time site in init", ErrUnsupported)
	}
	if fn.Doc != nil {
		for _, c := range fn.Doc.List {
			if d, ok := strings.CutPrefix(c.Text, "//go:"); ok && strings.TrimSpace(d) != "noinline" {
				return fmt.Errorf("%w: compile-time site in a function with the directive %s", ErrUnsupported, c.Text)
			}
		}
	}
	if r.callsRecover(fn.Body) {
		return fmt.Errorf("%w: compile-time site in a function that calls recover", ErrUnsupported)
	}
	if fn.Type.TypeParams != nil {
		for _, f := range fn.Type.TypeParams.List {
			for _, n := range f.Names {
				if n.Name == "_" {
					return fmt.Errorf("%w: compile-time site in a function with a blank type parameter", ErrUnsupported)
				}
			}
		}
	}
	d := &dupError{fn: fn, prefix: r.prefix, mutated: map[int]Edit{}}
	for _, m := range s.Muts {
		if _, err := dupEdit(siteOp(e), m.Edit); err != nil {
			return err
		}
		d.mutated[m.ID] = m.Edit
	}

	return d
}

// callsRecover reports whether body calls the builtin recover outside any
// nested function literal. Such a function may be deferred itself, and
// recover stops a panic only when called directly by the deferred function:
// through the jump, the copy's recover would be a frame too deep and return
// nil. A recover inside a closure the function defers is unaffected. Without
// Uses to resolve the name, any call of a function named recover counts.
func (r *rewriter) callsRecover(body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			id, ok := ast.Unparen(n.Fun).(*ast.Ident)
			if ok && id.Name == "recover" && (r.info.Uses == nil || r.info.Uses[id] == types.Universe.Lookup("recover")) {
				found = true
			}
		}

		return !found
	})

	return found
}

// textEdit replaces del bytes at off with text.
type textEdit struct {
	off, del int
	text     string
}

// applyEdits returns src with edits applied. The edits must not overlap.
func applyEdits(src []byte, edits []textEdit) ([]byte, error) {
	edits = slices.Clone(edits)
	slices.SortStableFunc(edits, func(a, b textEdit) int { return a.off - b.off })
	out := make([]byte, 0, len(src))
	pos := 0
	for _, e := range edits {
		if e.off < pos || e.off+e.del > len(src) {
			return nil, fmt.Errorf("%w: overlapping duplication edits", ErrUnsupported)
		}
		out = append(out, src[pos:e.off]...)
		out = append(out, e.text...)
		pos = e.off + e.del
	}

	return append(out, src[pos:]...), nil
}

// signature is how a duplicate's jump calls it: the receiver and argument
// names, after naming the unnamed and blank ones, and the edits to fn's
// signature that name them.
type signature struct {
	recv  string
	args  []string
	edits []textEdit
}

// paramNames names fn's receiver and parameters. An unnamed or blank one
// is named prefix_a<i>, i its index counting the receiver first; the same
// edits apply to the original and the copy, on the same line, so the
// renaming changes nothing the function's callers or body can see.
func paramNames(file *token.File, fn *ast.FuncDecl, prefix string) signature {
	var sig signature
	i := 0
	name := func(f *ast.Field) []string {
		var out []string
		if len(f.Names) == 0 {
			n := prefix + "_a" + strconv.Itoa(i)
			i++
			sig.edits = append(sig.edits, textEdit{off: file.Offset(f.Type.Pos()), text: n + " "})

			return []string{n}
		}
		for _, id := range f.Names {
			n := id.Name
			if n == "_" {
				n = prefix + "_a" + strconv.Itoa(i)
				sig.edits = append(sig.edits, textEdit{off: file.Offset(id.Pos()), del: 1, text: n})
			}
			i++
			out = append(out, n)
		}

		return out
	}
	if fn.Recv != nil {
		for _, f := range fn.Recv.List {
			sig.recv = name(f)[0]
		}
	}
	for _, f := range fn.Type.Params.List {
		names := name(f)
		if _, variadic := f.Type.(*ast.Ellipsis); variadic {
			names[len(names)-1] += "..."
		}
		sig.args = append(sig.args, names...)
	}

	return sig
}

// dupName is the name of fn's duplicate for mutant id.
func dupName(prefix string, id int, fn *ast.FuncDecl) string {
	return prefix + "_D" + strconv.Itoa(id) + "_" + fn.Name.Name
}

// dupEdit returns the text change of the plain mutant with edit at the
// operator op: its replacement token, or the ! added in front of the
// operand of a double negation, which the copy writes at the operator.
func dupEdit(op token.Token, edit Edit) (textEdit, error) {
	switch {
	case edit.Kind == ReplaceToken && edit.To != op && edit.To.IsOperator():
		return textEdit{del: len(op.String()), text: edit.To.String()}, nil
	case edit.Kind == DoubleNegation && op == token.NOT:
		return textEdit{text: "!"}, nil
	}

	return textEdit{}, fmt.Errorf("%w: no copy makes the edit of kind %d at %s", ErrUnsupported, edit.Kind, op)
}

// duplicate returns, for the one mutant of s -- a compile-time site in fn's
// body, in the file src holds -- the jump to splice after fn's opening brace
// and the duplicate to append after the file's last line: fn's text with
// the edit of the mutant made, renamed, its unnamed and blank parameters
// named, after a line directive that gives it fn's position. It refuses a
// file with line directives of its own, which the copy's would interleave
// with, and a site whose source text is not its operator.
func duplicate(fset *token.FileSet, src []byte, fn *ast.FuncDecl, s Site, edit Edit, prefix string) (string, string, error) {
	file := fset.File(fn.Pos())
	if len(s.Muts) != 1 || file == nil || file.Size() != len(src) || fn.Body == nil {
		return "", "", fmt.Errorf("%w: duplication needs one mutant and the source of %s", ErrUnsupported, fn.Name.Name)
	}
	if bytes.HasPrefix(src, []byte("//line ")) || bytes.Contains(src, []byte("\n//line ")) || bytes.Contains(src, []byte("/*line ")) {
		return "", "", fmt.Errorf("%w: compile-time site in a file with line directives", ErrUnsupported)
	}
	var opPos token.Pos
	switch n := s.Node.(type) {
	case *ast.BinaryExpr:
		opPos = n.OpPos
	case *ast.UnaryExpr:
		opPos = n.OpPos
	}
	if opPos <= fn.Body.Lbrace || opPos >= fn.Body.Rbrace {
		return "", "", fmt.Errorf("%w: compile-time site not in the body of %s", ErrUnsupported, fn.Name.Name)
	}
	op := file.Offset(opPos)
	if !bytes.HasPrefix(src[op:], []byte(s.Tok.String())) {
		return "", "", fmt.Errorf("%w: source at the site is not its operator %s", ErrUnsupported, s.Tok)
	}
	change, err := dupEdit(s.Tok, edit)
	if err != nil {
		return "", "", err
	}
	change.off = op

	id := s.Muts[0].ID
	name := dupName(prefix, id, fn)
	sig := paramNames(file, fn, prefix)
	start := file.Offset(fn.Pos())
	edits := append(slices.Clone(sig.edits),
		textEdit{off: file.Offset(fn.Name.Pos()), del: len(fn.Name.Name), text: name}, change)
	for i := range edits {
		edits[i].off -= start
	}
	text, err := applyEdits(src[start:file.Offset(fn.End())], edits)
	if err != nil {
		return "", "", err
	}
	at := fset.PositionFor(fn.Pos(), false)
	copyText := fmt.Sprintf("//line :%d:%d\n%s", at.Line, at.Column, text)

	return jump(prefix, id, name, fn, sig), copyText, nil
}

// jump is the statement that runs fn's duplicate name while mutant id is
// active, on one line.
func jump(prefix string, id int, name string, fn *ast.FuncDecl, sig signature) string {
	call := name
	if sig.recv != "" {
		call = sig.recv + "." + name
	}
	if fn.Type.TypeParams != nil {
		var tps []string
		for _, f := range fn.Type.TypeParams.List {
			for _, n := range f.Names {
				tps = append(tps, n.Name)
			}
		}
		call += "[" + strings.Join(tps, ", ") + "]"
	}
	call += "(" + strings.Join(sig.args, ", ") + ")"
	body := "return " + call
	if fn.Type.Results == nil || len(fn.Type.Results.List) == 0 {
		body = call + "; return"
	}

	return fmt.Sprintf("if %sActive == %d { %s };", prefix, id, body)
}

// entry is one mutant placed by a statement spliced after the opening
// brace of its function: the jump into the mutant's duplicate, or the added
// return statement of an AddReturn mutant.
type entry struct {
	fn   *ast.FuncDecl
	site Site // the site, with this one mutant
	stmt string
	// copy is the duplicate the jump calls, appended after the file's last
	// line, or "" for an added return statement.
	copy string
	// prefix is the identifier prefix of the duplicate's names.
	prefix string
}

// returnError is what a rewriter returns, as its error, for an AddReturn
// site: render places each of its mutants by an entry statement of fn. It
// wraps ErrUnsupported, so that a caller that does not place entries refuses
// the site.
type returnError struct {
	fn *ast.FuncDecl
	// stmts maps each of the site's mutant ids to its statement.
	stmts map[int]string
}

func (e *returnError) Error() string {
	return fmt.Sprintf("%v: added return statement, placed at the start of %s", ErrUnsupported, e.fn.Name.Name)
}

func (e *returnError) Unwrap() error { return ErrUnsupported }

// returns returns the request to place the AddReturn site s of the function
// declaration fn, or refuses it. While the mutant of a statement is active,
// the statement returns the values of its edit before any other statement of
// the body runs, as the plain mutant does.
func (r *rewriter) returns(s Site, fn *ast.FuncDecl) error {
	stmts := make(map[int]string, len(s.Muts))
	for _, m := range s.Muts {
		if m.Edit.Kind != AddReturn {
			return fmt.Errorf("%w: edit of kind %d at a function", ErrUnsupported, m.Edit.Kind)
		}
		ret := "return"
		if len(m.Edit.Values) > 0 {
			ret += " " + strings.Join(m.Edit.Values, ", ")
		}
		if strings.ContainsAny(ret, "\n\r") {
			return fmt.Errorf("%w: return value over several lines", ErrUnsupported)
		}
		stmts[m.ID] = fmt.Sprintf("if %sActive == %d { %s };", r.prefix, m.ID, ret)
	}

	return &returnError{fn: fn, stmts: stmts}
}

// placeEntries splices into out, the file src rendered from roots, whose
// placed sites lie at spans, the entry statements of the mutants that the
// dup nodes of the forest and the return requests place. Each statement
// goes after the opening brace of its function, on that line, so no line
// moves. A duplicated function also gets names for its unnamed and blank
// parameters, on their lines, and its duplicates are appended after the
// last line. placeEntries returns the file, the spans moved by the splices,
// and a span for each statement, renamed parameter, and duplicate,
// attributed to its mutant. A dup site none of whose mutants can be
// duplicated is reported, keeping its text.
func placeEntries(fset *token.FileSet, src, out []byte, roots []*siteNode, spans []renderedSpan,
	returns []returnRequest,
) ([]byte, []renderedSpan, []SiteError) {
	var nodes []*siteNode
	var walk func([]*siteNode)
	walk = func(ns []*siteNode) {
		for _, n := range ns {
			if n.dup != nil {
				nodes = append(nodes, n)
			}
			walk(n.children)
		}
	}
	walk(roots)

	var errs []SiteError
	var entries []entry
	for _, n := range nodes {
		var made []entry
		var err error
		for _, m := range n.site.Muts {
			one := Site{Node: n.site.Node, Tok: n.site.Tok, Muts: []Mutant{m}}
			var jmp, cp string
			jmp, cp, err = duplicate(fset, src, n.dup.fn, one, n.dup.mutated[m.ID], n.dup.prefix)
			if err != nil {
				break
			}
			made = append(made, entry{site: one, fn: n.dup.fn, stmt: jmp, copy: cp, prefix: n.dup.prefix})
		}
		if err != nil {
			errs = append(errs, SiteError{Site: n.site, Err: err})

			continue
		}
		entries = append(entries, made...)
	}
	for _, req := range returns {
		for _, m := range req.site.Muts {
			one := Site{Node: req.site.Node, Tok: req.site.Tok, Muts: []Mutant{m}}
			entries = append(entries, entry{site: one, fn: req.err.fn, stmt: req.err.stmts[m.ID]})
		}
	}
	if len(entries) == 0 {
		return out, spans, errs
	}

	file := fset.File(entries[0].fn.Pos())
	var edits []ownedEdit
	var fns []*ast.FuncDecl
	for _, e := range entries {
		if !slices.Contains(fns, e.fn) {
			fns = append(fns, e.fn)
		}
	}
	for _, fn := range fns {
		var dupOwners []Site
		prefix := ""
		for _, e := range entries {
			if e.fn == fn && e.copy != "" {
				dupOwners = append(dupOwners, e.site)
				prefix = e.prefix
			}
		}
		if len(dupOwners) > 0 {
			for _, pe := range paramNames(file, fn, prefix).edits {
				pe.off = renderedOffset(roots, pe.off)
				edits = append(edits, ownedEdit{pe, dupOwners})
			}
		}
		off := renderedOffset(roots, file.Offset(fn.Body.Lbrace)+1)
		for _, e := range entries {
			if e.fn == fn {
				edits = append(edits, ownedEdit{textEdit{off: off, text: e.stmt}, []Site{e.site}})
			}
		}
	}
	b, moved := spliceOwned(out, edits, spans)
	copies := slices.ContainsFunc(entries, func(e entry) bool { return e.copy != "" })
	if copies && !bytes.HasSuffix(b, []byte("\n")) {
		b = append(b, '\n')
	}
	for _, e := range entries {
		if e.copy == "" {
			continue
		}
		b = append(b, '\n')
		start := len(b)
		b = append(b, e.copy...)
		moved = append(moved, renderedSpan{site: e.site, id: e.site.Muts[0].ID, start: start, end: len(b)})
		b = append(b, '\n')
	}

	return b, moved, errs
}

// returnRequest is an AddReturn site and the rewriter's request to place it.
type returnRequest struct {
	err  *returnError
	site Site
}

// ownedEdit is an edit and the mutants a type error in its text is put on.
type ownedEdit struct {
	textEdit
	owners []Site
}

// spliceOwned applies edits -- none inside a span -- to out, returning the
// result, spans moved by the edits before them, and a span per owner of
// each edit's text.
func spliceOwned(out []byte, edits []ownedEdit, spans []renderedSpan) ([]byte, []renderedSpan) {
	edits = slices.Clone(edits)
	slices.SortStableFunc(edits, func(a, b ownedEdit) int { return a.off - b.off })
	sorted := slices.Clone(spans)
	slices.SortStableFunc(sorted, func(a, b renderedSpan) int { return a.start - b.start })
	b := make([]byte, 0, len(out))
	var moved []renderedSpan
	pos, shift, si := 0, 0, 0
	for _, e := range edits {
		for ; si < len(sorted) && sorted[si].start < e.off; si++ {
			moved = append(moved, shifted(sorted[si], shift))
		}
		b = append(b, out[pos:e.off]...)
		start := len(b)
		b = append(b, e.text...)
		for _, o := range e.owners {
			moved = append(moved, renderedSpan{site: o, id: o.Muts[0].ID, start: start, end: len(b)})
		}
		pos = e.off + e.del
		shift += len(e.text) - e.del
	}
	for ; si < len(sorted); si++ {
		moved = append(moved, shifted(sorted[si], shift))
	}

	return append(b, out[pos:]...), moved
}

// shifted is s moved by shift bytes.
func shifted(s renderedSpan, shift int) renderedSpan {
	s.start += shift
	s.end += shift

	return s
}

// renderedOffset maps off, an offset of the original file that lies in no
// site, to the file rendered from roots: text outside the sites is
// unchanged, so it moves by the length change of the sites before it.
func renderedOffset(roots []*siteNode, off int) int {
	out := off
	for _, r := range roots {
		if r.end > off {
			break
		}
		out += len(r.rendered) - (r.end - r.start)
	}

	return out
}
