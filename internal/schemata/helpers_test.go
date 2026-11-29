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
	"fmt"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// testPrefix is deliberately not "_g": a template that forgot to substitute
// the prefix leaves "_g" names behind, and the fixture's calls to testPrefix
// names then fail to compile.
const testPrefix = "_zz"

// siteKind is the shape of the call the fixture makes for a site.
type siteKind int

const (
	kindBinary siteKind = iota // helper(ids..., p.l, p.r) vs p.l tok p.r
	kindShift                  // a binary helper whose count has a type of its own
	kindUnary                  // helper(ids..., p) vs tok p
	kindXor                    // Xor(id, p.l tok p.r) vs p.l tok p.r
	kindIncDec                 // helper(ids..., &v) vs v tok
	kindAssign                 // helper(ids..., &v, p.r) vs v tok p.r
	kindBit                    // Bit(id) vs 1 when active, else 0
)

// site is one helper call in the fixture: the operator orig, the
// replacement token of each mutant, and the operand table. onMap calls the
// statement helper on a map entry, of a named map type when named is set.
// zero passes ids that no run selects.
type site struct {
	operands string
	wrap     string // optional conversion applied to Xor's operand
	targets  []token.Token
	kind     siteKind
	orig     token.Token
	onMap    bool
	named    bool
	zero     bool
}

func helperSites() []site {
	var sites []site
	add := func(s site, tables ...string) {
		for _, tbl := range tables {
			s.operands = tbl
			sites = append(sites, s)
		}
		s.operands, s.zero = tables[0], true
		sites = append(sites, s)
	}
	cmp := []token.Token{token.LSS, token.LEQ, token.GTR, token.GEQ, token.EQL, token.NEQ}
	for _, tok := range cmp[:4] {
		var targets []token.Token
		for _, t := range cmp {
			if t != tok {
				targets = append(targets, t)
			}
		}
		add(site{kind: kindBinary, orig: tok, targets: targets}, "ordI", "ordF", "ordN", "ordS")
	}
	add(site{kind: kindBinary, orig: token.ADD, targets: []token.Token{token.SUB, token.MUL, token.QUO}}, tableNzI, tableNzF, "addU")
	add(site{kind: kindBinary, orig: token.ADD, targets: []token.Token{token.SUB, token.AND}}, tableNzI, "addU")
	add(site{kind: kindBinary, orig: token.SUB, targets: []token.Token{token.ADD}}, "ordI", "ordF", "addU")
	add(site{kind: kindBinary, orig: token.MUL, targets: []token.Token{token.QUO}}, tableNzI, tableNzF)
	add(site{kind: kindBinary, orig: token.QUO, targets: []token.Token{token.MUL}}, tableNzI, tableNzF)
	add(site{kind: kindBinary, orig: token.REM, targets: []token.Token{token.MUL}}, tableNzI)
	for _, bw := range [][2]token.Token{{token.AND, token.OR}, {token.OR, token.AND}, {token.XOR, token.AND}, {token.AND_NOT, token.AND}} {
		add(site{kind: kindBinary, orig: bw[0], targets: []token.Token{bw[1]}}, tableBitI, tableBitU, "bitN")
	}
	add(site{kind: kindShift, orig: token.SHL, targets: []token.Token{token.SHR}}, tableShI, tableShM)
	add(site{kind: kindShift, orig: token.SHR, targets: []token.Token{token.SHL}}, tableShI, tableShM)
	// unU: unary minus and plus are legal Go on unsigned operands too.
	add(site{kind: kindUnary, orig: token.SUB, targets: []token.Token{token.ADD}}, "unI", "unF", "unU")
	add(site{kind: kindUnary, orig: token.ADD, targets: []token.Token{token.SUB}}, "unI", "unF", "unU")
	for _, tok := range []token.Token{token.EQL, token.NEQ} {
		other := map[token.Token]token.Token{token.EQL: token.NEQ, token.NEQ: token.EQL}[tok]
		add(site{kind: kindXor, orig: tok, targets: []token.Token{other}}, "ordI", "ordF")
		sites = append(sites, site{kind: kindXor, orig: tok, targets: []token.Token{other}, operands: "ordI", wrap: "myBool"})
	}
	for _, tok := range [][2]token.Token{{token.INC, token.DEC}, {token.DEC, token.INC}} {
		add(site{kind: kindIncDec, orig: tok[0], targets: []token.Token{tok[1]}}, "unI", "unF")
		add(site{kind: kindIncDec, orig: tok[0], targets: []token.Token{tok[1]}, onMap: true}, "unI")
		sites = append(sites, site{kind: kindIncDec, orig: tok[0], targets: []token.Token{tok[1]}, onMap: true, named: true, operands: "unI"})
	}
	assign := []struct {
		orig    token.Token
		targets []token.Token
		tables  []string
	}{
		{token.ADD_ASSIGN, []token.Token{token.SUB_ASSIGN, token.ASSIGN}, []string{tableNzI, tableNzF}},
		{token.ADD_ASSIGN, []token.Token{token.ASSIGN}, []string{"strS"}},
		{token.SUB_ASSIGN, []token.Token{token.ADD_ASSIGN, token.ASSIGN}, []string{tableNzI, tableNzF}},
		{token.MUL_ASSIGN, []token.Token{token.QUO_ASSIGN, token.ASSIGN}, []string{tableNzI, tableNzF}},
		{token.QUO_ASSIGN, []token.Token{token.MUL_ASSIGN, token.ASSIGN}, []string{tableNzI, tableNzF}},
		{token.REM_ASSIGN, []token.Token{token.MUL_ASSIGN, token.ASSIGN}, []string{tableNzI}},
		{token.AND_ASSIGN, []token.Token{token.ASSIGN, token.OR_ASSIGN}, []string{tableBitI, tableBitU}},
		{token.OR_ASSIGN, []token.Token{token.ASSIGN, token.AND_ASSIGN}, []string{tableBitI, tableBitU}},
		{token.XOR_ASSIGN, []token.Token{token.ASSIGN, token.AND_ASSIGN}, []string{tableBitI, tableBitU}},
		{token.AND_NOT_ASSIGN, []token.Token{token.ASSIGN, token.AND_ASSIGN}, []string{tableBitI, tableBitU}},
		{token.SHL_ASSIGN, []token.Token{token.ASSIGN, token.SHR_ASSIGN}, []string{tableShI}},
		{token.SHR_ASSIGN, []token.Token{token.ASSIGN, token.SHL_ASSIGN}, []string{tableShI}},
		// A count of its own type: x = n would not compile, so no ASSIGN.
		{token.SHL_ASSIGN, []token.Token{token.SHR_ASSIGN}, []string{tableShM}},
		{token.SHR_ASSIGN, []token.Token{token.SHL_ASSIGN}, []string{tableShM}},
	}
	for _, a := range assign {
		add(site{kind: kindAssign, orig: a.orig, targets: a.targets}, a.tables...)
		add(site{kind: kindAssign, orig: a.orig, targets: a.targets, onMap: true}, a.tables[0])
	}
	sites = append(sites, site{kind: kindBit, targets: []token.Token{token.ILLEGAL}},
		site{kind: kindBit, targets: []token.Token{token.ILLEGAL}, zero: true})

	return sites
}

// operandTypes are the element types of the operand tables: the left and
// the right operand of a pair table, or the one operand of a single table.
var operandTypes = map[string][2]string{
	"ordI": {typeInt, typeInt}, "ordF": {typeFloat64, typeFloat64}, "ordS": {typeString, typeString}, "ordN": {typeMyInt, typeMyInt},
	"addU": {typeUint8, typeUint8}, tableNzI: {typeInt, typeInt}, tableNzF: {typeFloat64, typeFloat64}, "strS": {typeString, typeString},
	tableBitI: {typeInt, typeInt}, tableBitU: {typeUint8, typeUint8}, "bitN": {typeMyInt, typeMyInt},
	tableShI: {typeInt, typeInt}, tableShM: {"uint64", typeUint8},
	"unI": {typeInt}, "unF": {typeFloat64}, "unU": {typeUint8},
}

const fixtureOperands = `
type myInt int
type myBool bool
type myMap map[string]int

type pair[L, R any] struct {
	l L
	r R
}

var (
	ordI = []pair[int, int]{{3, 5}, {5, 3}, {5, 5}, {-2, 7}, {0, 0}}
	ordF = []pair[float64, float64]{{3, 5}, {5, 3}, {5, 5}, {-2, 7}, {0, 0}, {math.NaN(), 1}, {1, math.NaN()}, {math.NaN(), math.NaN()}}
	ordS = []pair[string, string]{{"a", "b"}, {"b", "a"}, {"a", "a"}, {"", ""}, {"ab", "a"}}
	ordN = []pair[myInt, myInt]{{3, 5}, {5, 3}, {5, 5}, {-2, 7}, {0, 0}}
	addU = []pair[uint8, uint8]{{3, 5}, {5, 3}, {200, 100}, {250, 10}, {0, 1}}
	nzI  = []pair[int, int]{{3, 5}, {5, 3}, {5, 5}, {-2, 7}}
	nzF  = []pair[float64, float64]{{3, 5}, {5, 3}, {5, 5}, {-2, 7}}
	strS = []pair[string, string]{{"a", "b"}, {"", "c"}}
	bitI = []pair[int, int]{{12, 10}, {0, 7}, {255, 1}, {-6, 3}}
	bitU = []pair[uint8, uint8]{{12, 10}, {0, 7}, {255, 1}}
	bitN = []pair[myInt, myInt]{{12, 10}, {0, 7}, {255, 1}, {-6, 3}}
	shI  = []pair[int, int]{{12, 2}, {1, 3}, {-8, 1}}
	shM  = []pair[uint64, uint8]{{12, 2}, {1, 63}, {255, 1}}
	unI  = []int{3, -2, 0, 5}
	unF  = []float64{3, -2, 0, 5}
	unU  = []uint8{3, 0, 200}
)
`

// fixtureCall is the code of one site in a fixture: the helper's expression
// and the expression of the original operator and of each replacement, or,
// for a statement, the statements that compute it into v. noAny writes them
// as statements whose results go to the blank identifier, which passes
// nothing to an interface.
func fixtureCall(t *testing.T, h *schemata.HelperSet, s site, ids []int, idArgs string) (string, []string) {
	t.Helper()
	toks := append([]token.Token{s.orig}, s.targets...)
	types := operandTypes[s.operands]
	switch s.kind {
	case kindBinary, kindShift:
		var name string
		if s.kind == kindShift {
			name = schemata.ShiftHelper(h, testPrefix, s.orig, ids, s.targets)
		} else {
			c := declOrdered
			if s.orig != token.LSS && s.orig != token.LEQ && s.orig != token.GTR && s.orig != token.GEQ {
				var ok bool
				if c, ok = schemata.Strictest(toks...); !ok {
					t.Fatalf("no constraint for %v", toks)
				}
			}
			name = schemata.BinaryHelper(h, testPrefix, s.orig, ids, s.targets, c)
		}
		ops := make([]string, len(toks))
		for i, tk := range toks {
			ops[i] = fmt.Sprintf("p.l %s p.r", tk)
		}

		return fmt.Sprintf("%s(%sp.l, p.r)", name, idArgs), ops
	case kindUnary:
		name := schemata.UnaryHelper(h, testPrefix, s.orig, ids, s.targets)
		ops := make([]string, len(toks))
		for i, tk := range toks {
			ops[i] = fmt.Sprintf("%sp", tk)
		}

		return fmt.Sprintf("%s(%sp)", name, idArgs), ops
	case kindXor:
		h.Use(declXor)
		wrap := func(e string) string {
			if s.wrap == "" {
				return e
			}

			return s.wrap + "(" + e + ")"
		}
		ops := make([]string, len(toks))
		for i, tk := range toks {
			ops[i] = wrap(fmt.Sprintf("p.l %s p.r", tk))
		}

		return fmt.Sprintf("%sXor(%s%s)", testPrefix, idArgs, wrap(fmt.Sprintf("p.l %s p.r", s.orig))), ops
	case kindIncDec, kindAssign:
		elem, value, arg, init := types[0], "", "", "p"
		typeParams := "T " + schemata.ConstraintRef(h, testPrefix, declNumber)
		if s.kind == kindAssign {
			elem, value, arg, init = types[0], "T", ", p.r", "p.l"
			c, ok := schemata.Strictest(toks...)
			if !ok {
				t.Fatalf("no constraint for %v", toks)
			}
			typeParams = "T " + schemata.ConstraintRef(h, testPrefix, c)
			if types[0] != types[1] {
				typeParams, value = "T, U "+schemata.ConstraintRef(h, testPrefix, declInteger), "U"
			}
		}
		name := schemata.StatementHelper(h, testPrefix, s.orig, ids, s.targets, s.onMap, typeParams, value)
		target, call, decl := "v", fmt.Sprintf("%s(%s&v%s)", name, idArgs, arg), "v := "+init
		if s.onMap {
			mapType := "map[string]" + elem
			if s.named {
				mapType = "myMap"
			}
			target, call = `m["k"]`, fmt.Sprintf(`%s(%sm, "k"%s)`, name, idArgs, arg)
			decl = fmt.Sprintf(`m := %s{"k": %s}`, mapType, init)
		}
		stmt := func(tk token.Token) string {
			if s.kind == kindIncDec {
				return target + tk.String()
			}

			return target + " " + tk.String() + " p.r"
		}
		ops := make([]string, len(toks))
		for i, tk := range toks {
			ops[i] = fmt.Sprintf("func() any { %s; %s; return %s }()", decl, stmt(tk), target)
		}

		return fmt.Sprintf("func() any { %s; %s; return %s }()", decl, call, target), ops
	case kindBit:
	}
	h.Use("Bit")

	return fmt.Sprintf("%sBit(%s)", testPrefix, strings.TrimSuffix(idArgs, ", ")), []string{"0", "1"}
}

// fixtureMain writes a main that, for every site and operand, prints the
// helper's result, the original operator's result and each replacement's
// result, the operators applied directly. It returns each site's mutant ids,
// the ids a run selects.
func fixtureMain(t *testing.T, h *schemata.HelperSet, sites []site) (string, [][]int) {
	t.Helper()
	b := []string{"package main\n\nimport (\n\t\"fmt\"\n\t\"math\"\n)\n", fixtureOperands, "\nfunc main() {\n"}
	ids := make([][]int, len(sites))
	next := 1
	for si, s := range sites {
		args := make([]int, len(s.targets))
		idArgs := ""
		for i := range s.targets {
			args[i] = next
			if s.zero {
				// Ids past every run's selection: absent mutants.
				args[i] = 100000 + next
			} else {
				ids[si] = append(ids[si], next)
			}
			next++
			idArgs += strconv.Itoa(args[i]) + ", "
		}
		call, ops := fixtureCall(t, h, s, args, idArgs)
		if s.kind == kindBit {
			b = append(b, fmt.Sprintf("\tfmt.Println(%d, 0, %s, %s)\n", si, call, strings.Join(ops, ", ")))

			continue
		}
		b = append(b, fmt.Sprintf("\tfor i, p := range %s {\n\t\tfmt.Println(%d, i, %s, %s)\n\t}\n", s.operands, si, call, strings.Join(ops, ", ")))
	}

	return strings.Join(append(b, "}\n"), ""), ids
}

// writeModule creates a throwaway module holding files and returns its dir.
func writeModule(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	if _, ok := files[goModFile]; !ok {
		files[goModFile] = []byte("module fixture\n\ngo 1.22\n")
	}
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// goCmd runs the go tool in dir with a clean module environment.
func goCmd(t *testing.T, dir string, env []string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", args...) //nolint:gosec // G204: the args are this test's own literals
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-buildvcs=false", "GREMLINS_MUTANT=")
	cmd.Env = append(cmd.Env, env...)

	return cmd.CombinedOutput()
}

func checkLines(t *testing.T, sites []site, ids [][]int, active int, out []byte) {
	t.Helper()
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			t.Fatalf("bad line %q", line)
		}
		si, err := strconv.Atoi(f[0])
		if err != nil || si < 0 || si >= len(sites) || len(f) < 4+len(ids[si]) {
			t.Fatalf("bad line %q", line)
		}
		lines++
		s := sites[si]
		want := f[3] // the original operator
		for i, id := range ids[si] {
			if id == active {
				want = f[4+i]
			}
		}
		if f[2] != want {
			t.Errorf("site %d (%s %v on %s, map=%v, zero=%v) operand %s: helper gave %s, want %s (line %q)",
				si, s.orig, s.targets, s.operands, s.onMap, s.zero, f[1], f[2], want, line)
		}
	}
	if lines == 0 {
		t.Fatal("fixture printed nothing")
	}
}

// helperFile returns h's file, failing the test if it does not format.
func helperFile(t *testing.T, h *schemata.HelperSet, pkgName, prefix string) []byte {
	t.Helper()
	src, err := h.File(pkgName, prefix)
	if err != nil {
		t.Fatalf("helper file: %v\n%s", err, src)
	}

	return src
}

// TestFeatureHelperFileReportsUnparsableRaw checks that AddRaw code that does not
// parse is an error of File, with the unformatted source returned for the
// message, rather than a file handed on to fail at compile time.
func TestFeatureHelperFileReportsUnparsableRaw(t *testing.T) {
	t.Parallel()
	h := &schemata.HelperSet{}
	h.AddRaw("func _zzBroken( {")
	src, err := h.File("p", testPrefix)
	if err == nil {
		t.Fatalf("File accepted unparsable raw code:\n%s", src)
	}
	if !bytes.Contains(src, []byte("func _zzBroken( {")) {
		t.Errorf("unformatted source not returned:\n%s", src)
	}
}

// TestFeatureAddRawDeduplicates checks that the same raw declaration added twice
// -- as two sites needing one helper do -- is declared once.
func TestFeatureAddRawDeduplicates(t *testing.T) {
	t.Parallel()
	h := &schemata.HelperSet{}
	name := schemata.BinaryHelper(h, testPrefix, token.LSS, []int{1}, []token.Token{token.LEQ}, declOrdered)
	if again := schemata.BinaryHelper(h, testPrefix, token.LSS, []int{2}, []token.Token{token.LEQ}, declOrdered); again != name {
		t.Errorf("one shape got the names %s and %s", name, again)
	}
	src := helperFile(t, h, "p", testPrefix)
	if n := bytes.Count(src, []byte("func "+name+"[")); n != 1 {
		t.Errorf("declared %d times:\n%s", n, src)
	}
}

// TestFeatureHelperFileIsDeterministic checks that output depends on the set of
// declarations used, not on the order or repetition of Use calls.
func TestFeatureHelperFileIsDeterministic(t *testing.T) {
	t.Parallel()
	a, b := &schemata.HelperSet{}, &schemata.HelperSet{}
	for _, n := range []string{declNumber, declXor, declOrdered} {
		a.Use(n)
	}
	for _, n := range []string{declOrdered, declXor, declNumber, declXor, "Active"} {
		b.Use(n)
	}
	if fa, fb := helperFile(t, a, "p", "_g"), helperFile(t, b, "p", "_g"); !bytes.Equal(fa, fb) {
		t.Errorf("Use order changed the file:\n%s\n---\n%s", fa, fb)
	}
}

// TestFeatureUseRejectsUnknownHelper checks that a misspelt helper name fails loudly
// at generation time rather than as an undefined name at compile time.
func TestFeatureUseRejectsUnknownHelper(t *testing.T) {
	t.Parallel()
	defer func() {
		r := recover()
		err, ok := r.(error)
		if !ok || !errors.Is(err, schemata.ErrUnknownHelper) {
			t.Errorf("recovered %v, want ErrUnknownHelper", r)
		}
	}()
	(&schemata.HelperSet{}).Use("Lss")
}

// escapeFixture returns a main that calls the helper of every site with
// operands from package variables, each result to the blank identifier, so
// that each generic helper is instantiated and compiled and nothing passes
// to an interface.
func escapeFixture(t *testing.T, h *schemata.HelperSet, sites []site) string {
	t.Helper()
	b := []string{"package main\n\nimport \"math\"\n", fixtureOperands, "\nfunc main() {\n"}
	for si, s := range sites {
		idArgs := ""
		ids := make([]int, len(s.targets))
		for i := range s.targets {
			ids[i] = si*10 + i + 1
			idArgs += strconv.Itoa(ids[i]) + ", "
		}
		call, _ := fixtureCall(t, h, s, ids, idArgs)
		if s.kind == kindBit {
			b = append(b, fmt.Sprintf("\t_ = %s\n", call))

			continue
		}
		// A statement helper's call is a closure returning any: unwrap it
		// into plain statements.
		if strings.HasPrefix(call, "func() any { ") {
			body := strings.TrimSuffix(strings.TrimPrefix(call, "func() any { "), " }()")
			i := strings.LastIndex(body, "; return ")
			call = body[:i] + "; _ = " + body[i+len("; return "):]
			b = append(b, fmt.Sprintf("\tfor _, p := range %s {\n\t\t%s\n\t}\n", s.operands, call))

			continue
		}
		b = append(b, fmt.Sprintf("\tfor _, p := range %s {\n\t\t_ = %s\n\t}\n", s.operands, call))
	}

	return strings.Join(append(b, "}\n"), "")
}

// escapeLine is a -gcflags=-m=1 diagnostic: "file.go:12:34: message".
var escapeLine = regexp.MustCompile(`^(?:\./)?([^:\s]+\.go):(\d+):\d+: (.*)$`)

// allocations returns the -m=1 lines that show a helper allocating. In the
// helper file: "escapes to heap", "moved to heap", and any "leaking param"
// that does not flow to a result -- a parameter leaking to the heap makes the
// caller's argument allocate, and the compiler reports that only at the
// caller. In the caller's file: "escapes to heap" and "moved to heap", where
// that allocation shows. "leaking param: p to result ~r0 level=0" is a value
// passed through, which allocates nothing.
func allocations(out, helperFile, callerFile string) []string {
	var found []string
	for _, line := range strings.Split(out, "\n") {
		m := escapeLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		file, msg := filepath.Base(m[1]), m[3]
		alloc := strings.Contains(msg, "escapes to heap") || strings.Contains(msg, "moved to heap")
		switch file {
		case helperFile:
			if alloc || strings.HasPrefix(msg, "leaking param") && !strings.Contains(msg, " to result ") {
				found = append(found, line)
			}
		case callerFile:
			if alloc {
				found = append(found, line)
			}
		}
	}

	return found
}

// TestFeatureAllocationsParsing checks the parser the escape test rests on: an
// allocation line is found, a leaking parameter and a line of another file
// are not.
func TestFeatureAllocationsParsing(t *testing.T) {
	t.Parallel()
	out := strings.Join([]string{
		"# fixture",
		"./helpers.go:10:6: leaking param content: m",
		"./helpers.go:11:6: leaking param: p to result ~r0 level=0",
		"./helpers.go:12:3: moved to heap: x",
		"./helpers.go:14:9: func literal escapes to heap",
		"./main.go:5:2: n escapes to heap",
		"./other.go:5:2: n escapes to heap",
		"./main.go:6:2: leaking param: q",
		"./helpers.go:16:2: inlining call to os.Getenv",
		"./helpers.go:17:6: leaking param: p",
	}, "\n")
	want := []string{"leaking param content: m", "moved to heap: x", "func literal escapes", "main.go:5:2: n escapes", "leaking param: p"}
	got := allocations(out, helpersFile, mainFile)
	if len(got) != len(want) {
		t.Fatalf("allocations = %q, want %d lines", got, len(want))
	}
	for i, w := range want {
		if !strings.Contains(got[i], w) {
			t.Errorf("allocation %d = %q, want it to contain %q", i, got[i], w)
		}
	}
}
