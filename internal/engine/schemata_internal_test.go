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
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OpenRAE/go-rae-gremlins/internal/gomodule"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// specEditSource holds the function shapes of the extreme specs and the !
// of the logical spec, which the operator fixtures do not.
const specEditSource = `package p

import "errors"

func Void(x *int) { *x = 1 }

func Pair(x int) (int, error) {
	if x < 0 {
		return 0, errors.New("negative")
	}
	return x, nil
}

func Flag(s string) bool { return !(s == "") }

func Name(b bool) (string, bool) { return "n", !b }

func Ptr(x int) *int { return &x }
`

// TestFeatureSpecEditsAgreeWithMutate holds the edit of each spec to its AST edit,
// over the operator fixtures and the extreme shapes: a spec gives an edit
// exactly where it is eligible, and the edit describes what mutate does. The
// schema build compiles the edit, so a spec whose edit and mutate disagree
// would place a mutant that is not the mutant the go test path runs.
func TestFeatureSpecEditsAgreeWithMutate(t *testing.T) {
	t.Parallel()
	sources := map[string][]byte{"extreme.go": []byte(specEditSource)}
	entries, err := os.ReadDir("testdata/fixtures")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		src, err := os.ReadFile(filepath.Join("testdata/fixtures", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sources[e.Name()] = src
	}
	eligible := map[mutator.Type]int{}
	kinds := map[schemata.EditKind]int{}
	for name, src := range sources {
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, name, src, parser.ParseComments)
		if err != nil {
			continue // a fixture that is not Go source
		}
		names := pkgNames{}
		addPackageNames(names, file)
		scope := fileScope{pkg: fileNames(names, file)}
		inspectTokens(file, scope, func(n *NodeToken) bool {
			for _, s := range builtinSpecs() {
				checkSpecEdit(t, set, s, n)
				if edit, ok := s.edit(n); ok {
					eligible[s.mutationType()]++
					kinds[edit.Kind]++
				}
			}

			return true
		})
	}
	for _, mt := range mutator.Types {
		if eligible[mt] == 0 {
			t.Errorf("no node is eligible for %s: the test proves nothing for it", mt)
		}
	}
	for _, k := range []schemata.EditKind{schemata.ReplaceToken, schemata.DoubleNegation, schemata.AddReturn} {
		if kinds[k] == 0 {
			t.Errorf("no edit of kind %d", k)
		}
	}
}

// checkSpecEdit checks the edit of spec s at the node n against s.mutate.
func checkSpecEdit(t *testing.T, set *token.FileSet, s spec, n *NodeToken) {
	t.Helper()
	at := set.Position(n.TokPos)
	edit, ok := s.edit(n)
	if ok != s.eligible(n) {
		t.Errorf("%s at %s: edit %v, eligible %v", s.mutationType(), at, ok, s.eligible(n))

		return
	}
	if !ok {
		return
	}
	var operand ast.Expr
	if n.operand != nil {
		operand = *n.operand
	}
	orig := n.Tok()
	restore, err := s.mutate(n)
	if err != nil {
		t.Errorf("%s at %s: eligible, but mutate fails: %v", s.mutationType(), at, err)

		return
	}
	defer restore()
	switch edit.Kind {
	case schemata.ReplaceToken:
		if edit.To == orig || n.Tok() != edit.To {
			t.Errorf("%s at %s: edit replaces %s with %s, mutate gives %s", s.mutationType(), at, orig, edit.To, n.Tok())
		}
	case schemata.DoubleNegation:
		u, isNot := (*n.operand).(*ast.UnaryExpr)
		if orig != token.NOT || !isNot || u.Op != token.NOT || u.X != operand {
			t.Errorf("%s at %s: edit doubles the negation, mutate gives %s", s.mutationType(), at, types.ExprString(*n.operand))
		}
	case schemata.AddReturn:
		ret, isReturn := n.fn.decl.Body.List[0].(*ast.ReturnStmt)
		if !isReturn {
			t.Errorf("%s at %s: edit adds a return, mutate does not", s.mutationType(), at)

			break
		}
		got := make([]string, len(ret.Results))
		for i, r := range ret.Results {
			got[i] = types.ExprString(r)
		}
		if !slices.Equal(got, edit.Values) {
			t.Errorf("%s at %s: edit returns %q, mutate returns %q", s.mutationType(), at, edit.Values, got)
		}
	default:
		t.Errorf("%s at %s: unknown edit kind %d", s.mutationType(), at, edit.Kind)
	}
}

func TestFeatureSchemataSkipReason(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		dealer MutantExecutorDealer
		want   string
	}{
		"off":              {dealer: MutantExecutorDealer{}, want: "off"},
		"on":               {dealer: MutantExecutorDealer{schemata: true}, want: ""},
		"dry_run":          {dealer: MutantExecutorDealer{schemata: true, dryRun: true}, want: "a dry run"},
		"integration_mode": {dealer: MutantExecutorDealer{schemata: true, integrationMode: true}, want: "integration mode"},
		"cross_package": {
			dealer: MutantExecutorDealer{schemata: true, selection: selection{dependents: dependentsMap{}}},
			want:   "cross-package testing",
		},
		"test_selection": {dealer: MutantExecutorDealer{schemata: true, selection: selection{tests: mappedStub{}}}, want: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := tc.dealer.schemataSkipReason(); got != tc.want {
				t.Errorf("schemataSkipReason() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFeaturePackageDir(t *testing.T) {
	t.Parallel()
	d := MutantExecutorDealer{mod: gomodule.GoModule{Name: modulePath}}
	root := filepath.Join(string(filepath.Separator), "copy")
	cases := map[string]struct {
		pkg  string
		want string
		ok   bool
	}{
		"module_root":    {pkg: modulePath, want: root, ok: true},
		"subpackage":     {pkg: "example.com/m/a", want: filepath.Join(root, "a"), ok: true},
		"nested":         {pkg: "example.com/m/a/b", want: filepath.Join(root, "a", "b"), ok: true},
		"other_module":   {pkg: "example.com/other"},
		"sibling_prefix": {pkg: "example.com/mx/a"},
		"trailing_slash": {pkg: "example.com/m/"},
		"escape":         {pkg: "example.com/m/../x"},
		"empty":          {pkg: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := d.packageDir(root, tc.pkg)
			if got != tc.want || ok != tc.ok {
				t.Errorf("packageDir(%q) = %q, %v, want %q, %v", tc.pkg, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestFeatureShortReason(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", 150) // 300 bytes, two to a rune
	cases := map[string]struct {
		reason, want string
	}{
		"one_line":   {reason: "the build failed", want: "the build failed"},
		"first_line": {reason: "a build error\n./x.go:1: undefined", want: "a build error"},
		"cut":        {reason: long + "\nmore", want: strings.Repeat("é", 100)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := shortReason(tc.reason); got != tc.want {
				t.Errorf("shortReason() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestFeatureSchemaEnv checks the environment of a schema test binary: the active
// mutant once, whatever the environment of Gremlins holds, the overlay after
// the GOFLAGS of the user, and the GOTMPDIR and GOCACHE of a go test run.
func TestFeatureSchemaEnv(t *testing.T) {
	t.Setenv(schemata.MutantEnv, "99")
	t.Setenv("GOFLAGS", "-mod=mod")
	d := MutantExecutorDealer{wdDealer: workDirStub("/work"), buildCache: "/cache"}
	last := func(env []string, key string) (string, int) {
		value, n := "", 0
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, key+"="); ok {
				value, n = v, n+1
			}
		}

		return value, n
	}
	env := d.schemaEnv("/o.json", 7)
	if v, n := last(env, schemata.MutantEnv); v != "7" || n != 1 {
		t.Errorf("%s = %q in %d entries, want 7 in one", schemata.MutantEnv, v, n)
	}
	for key, want := range map[string]string{"GOFLAGS": "-mod=mod -overlay=/o.json", "GOTMPDIR": "/work", "GOCACHE": "/cache"} {
		if v, _ := last(env, key); v != want {
			t.Errorf("%s = %q, want %q", key, v, want)
		}
	}
	if _, n := last(d.schemaEnv("/o.json", 0), schemata.MutantEnv); n != 0 {
		t.Error("a null run's environment selects a mutant")
	}
}

func TestFeatureTestBinaryArgs(t *testing.T) {
	t.Parallel()
	d := MutantExecutorDealer{testCPU: 3}
	got := d.testBinaryArgs(10 * time.Second)
	want := []string{"-test.timeout=" + (testTimeoutGrace + 10*time.Second).String(), "-test.failfast", "-test.paniconexit0", "-test.cpu=3"}
	if !slices.Equal(got, want) {
		t.Errorf("testBinaryArgs() = %q, want %q", got, want)
	}
	if got := (MutantExecutorDealer{}).testBinaryArgs(time.Second); slices.ContainsFunc(got, func(a string) bool { return strings.HasPrefix(a, "-test.cpu") }) {
		t.Errorf("testBinaryArgs() = %q, want no -test.cpu without a test CPU setting", got)
	}
}

// TestFeatureRunBinaryClassifies runs stand-ins for a test binary and requires each
// classified as runTests classifies a go test run.
func TestFeatureRunBinaryClassifies(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the stand-ins are /bin/sh scripts and the memory limit reads /proc")
	}
	// Each case but times_out has a timeout far beyond its run, which a
	// loaded machine can slow down.
	const long = time.Minute
	cases := map[string]struct {
		command execContext
		wantErr error
		timeout time.Duration
		want    mutator.Status
		missing bool
		sample  bool
	}{
		"passes": {timeout: long, want: mutator.Lived, sample: true, command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "/bin/sh", "-c", "exit 0")
		}},
		"fails": {timeout: long, want: mutator.Killed, command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "/bin/sh", "-c", "exit 1")
		}},
		"panics": {timeout: long, want: mutator.Killed, command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "/bin/sh", "-c", "exit 2")
		}},
		// A signal from outside Gremlins gives no result (issue #253).
		"signalled":  {timeout: long, wantErr: errSignaled, command: shellCommand("kill -KILL $$")},
		"terminated": {timeout: long, wantErr: errSignaled, command: shellCommand("kill -TERM $$")},
		"times_out": {timeout: time.Second, want: mutator.TimedOut, command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 30")
		}},
		"over_memory": {timeout: long, want: mutator.MemoryError, command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "/bin/sh", "-c", `x=$(head -c 200000000 /dev/zero | tr '\0' a); sleep 5`)
		}},
		"no_binary": {timeout: long, missing: true, command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "/nonexistent/gremlins-test-binary")
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := MutantExecutorDealer{
				memory:         memoryPlan{limit: 50 << 20, slots: make(chan struct{}, 1)},
				schemaTimeouts: newTimeoutPlan(tc.timeout, 0, 1, 0, true),
				execContext:    tc.command,
			}
			got, err := d.runBinary(context.Background(), "p", "bin", t.TempDir(), os.Environ(), nil)
			if tc.missing {
				if err == nil {
					t.Errorf("runBinary() = %s, nil; want the error of a binary that does not start", got)
				}

				return
			}
			if !errors.Is(err, tc.wantErr) || got != tc.want {
				t.Errorf("runBinary() = %s, %v; want %s, %v", got, err, tc.want, tc.wantErr)
			}
			if sampled := d.schemaTimeouts.samples["p"] > 0; sampled != tc.sample {
				t.Errorf("timeout sample recorded: %v, want %v", sampled, tc.sample)
			}
		})
	}
}

// shellCommand returns the execContext that runs script with /bin/sh in
// place of the command.
func shellCommand(script string) execContext {
	return func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		return exec.CommandContext(ctx, "/bin/sh", "-c", script) //nolint:gosec // G204: script is a constant of the test.
	}
}

// TestFeatureTakeSnippetsMatchesApply takes the snippets of a mutant without Apply,
// and requires them to be the snippets Apply takes, with the file unchanged
// and the shared AST put back.
func TestFeatureTakeSnippetsMatchesApply(t *testing.T) {
	t.Parallel()
	src := []byte("package p\n\nfunc F(a, b int) bool {\n\treturn a < b\n}\n")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, moduleFile), src, 0o600); err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, moduleFile, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	pf := &parsedFile{set: set, file: file, name: moduleFile}
	var node *NodeToken
	inspectTokens(file, fileScope{}, func(n *NodeToken) bool {
		if n.fn == nil && node == nil {
			node = n
		}

		return true
	})
	before, err := pf.source()
	if err != nil {
		t.Fatal(err)
	}
	taken := builtins.newMutant(pf, "p", node, mutator.ConditionalsBoundary)
	taken.SetWorkdir(dir)
	if err := taken.takeSnippets(); err != nil {
		t.Fatal(err)
	}
	after, err := pf.source()
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Errorf("takeSnippets changed the shared AST:\n%s", after)
	}
	onDisk, err := fs.ReadFile(os.DirFS(dir), moduleFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != string(src) {
		t.Errorf("takeSnippets wrote the file:\n%s", onDisk)
	}
	applied := builtins.newMutant(pf, "p", node, mutator.ConditionalsBoundary)
	applied.SetWorkdir(dir)
	if err := applied.Apply(); err != nil {
		t.Fatal(err)
	}
	if err := applied.Rollback(); err != nil {
		t.Fatal(err)
	}
	if string(taken.OrigSnippet()) != string(applied.OrigSnippet()) || string(taken.MutatedSnippet()) != string(applied.MutatedSnippet()) {
		t.Errorf("snippets %q / %q, Apply takes %q / %q",
			taken.OrigSnippet(), taken.MutatedSnippet(), applied.OrigSnippet(), applied.MutatedSnippet())
	}
	if !strings.Contains(string(taken.MutatedSnippet()), "a <= b") {
		t.Errorf("mutated snippet %q lacks the mutation", taken.MutatedSnippet())
	}
}

func TestFeatureCollect(t *testing.T) {
	t.Parallel()
	muts := []mutator.Mutator{&mutant{mt: mutator.ArithmeticBase}, &mutant{mt: mutator.InvertNegatives}}
	got, ok := collect(context.Background(), feed(muts))
	if !ok || !slices.Equal(got, muts) {
		t.Errorf("collect() = %v, %v; want the stream, true", got, ok)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, ok := collect(ctx, make(chan mutator.Mutator)); ok || got != nil {
		t.Errorf("collect() on a done context = %v, %v; want nil, false", got, ok)
	}
}

// TestFeatureWriteOverlayFile checks the overlay of a module copy: each rewritten
// file under the copy and under the build directory points at the rewritten
// source, and a path that GOFLAGS cannot hold is refused.
func TestFeatureWriteOverlayFile(t *testing.T) {
	t.Parallel()
	b := &schemata.Build{Dir: "/build", Src: "/src", Rewritten: []string{filepath.Join("a", "a.go"), "zz_g_schema.go"}}
	p, err := writeOverlayFile(b, "/copy", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(os.DirFS(filepath.Dir(p)), filepath.Base(p))
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Replace map[string]string }
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		filepath.Join("/copy", "a", "a.go"):       filepath.Join("/src", "a", "a.go"),
		filepath.Join("/build", "a", "a.go"):      filepath.Join("/src", "a", "a.go"),
		filepath.Join("/copy", "zz_g_schema.go"):  filepath.Join("/src", "zz_g_schema.go"),
		filepath.Join("/build", "zz_g_schema.go"): filepath.Join("/src", "zz_g_schema.go"),
	}
	if len(got.Replace) != len(want) {
		t.Errorf("overlay %v, want %v", got.Replace, want)
	}
	for k, v := range want {
		if got.Replace[k] != v {
			t.Errorf("overlay[%s] = %q, want %q", k, got.Replace[k], v)
		}
	}
	spaced := filepath.Join(t.TempDir(), "with space")
	if err := os.Mkdir(spaced, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := writeOverlayFile(b, "/copy", spaced); err == nil {
		t.Error("an overlay path with white space was accepted")
	}
}

// workDirStub is a workdir.Dealer whose work directory is its value.
type workDirStub string

func (w workDirStub) Get(string) (string, error) { return string(w), nil }
func (workDirStub) Discard(string) error         { return nil }
func (workDirStub) Clean()                       {}
func (w workDirStub) WorkDir() string            { return string(w) }

// dependentsMap is a DependentFinder with fixed dependents.
type dependentsMap map[string][]string

func (d dependentsMap) Dependents(pkg string) []string { return d[pkg] }
