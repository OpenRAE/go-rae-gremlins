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
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/printer"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sync"

	"github.com/OpenRAE/go-rae-gremlins/internal/coverage"
	"github.com/OpenRAE/go-rae-gremlins/internal/mutator"
	"github.com/OpenRAE/go-rae-gremlins/internal/schemata"
)

// snippetContext is the number of lines before and after the mutated line in
// a snippet.
const snippetContext = 3

// parsedFile is a parsed Go source file. All the mutants of the file share
// its AST.
type parsedFile struct {
	set  *token.FileSet
	file *ast.File
	// name is the slash-separated path of the file, relative to the calling
	// directory of the module. It is the physical name: //line directives
	// do not change it.
	name string
	// text is the original source of the file. It is nil when the run
	// writes no HTML report, because only that report needs it.
	text []byte
	// mu serializes the AST edits of the mutants of the file. Mutants of
	// different files apply in parallel.
	mu sync.Mutex
}

// readWork returns the bytes of the file in the module copy at workDir.
func (f *parsedFile) readWork(workDir string) ([]byte, error) {
	var data []byte
	err := f.inWork(workDir, func(root *os.Root, name string) error {
		var err error
		data, err = root.ReadFile(name)

		return err
	})

	return data, err
}

// writeWork writes data to the file in the module copy at workDir.
func (f *parsedFile) writeWork(workDir string, data []byte) error {
	return f.inWork(workDir, func(root *os.Root, name string) error {
		return root.WriteFile(name, data, 0o600)
	})
}

// inWork calls fn with the module copy at workDir as an os.Root, and with
// the name of the file in it. The root confines the file access to the copy,
// also for a name with .. or a symbolic link. An empty workDir is the
// current directory.
func (f *parsedFile) inWork(workDir string, fn func(root *os.Root, name string) error) error {
	if workDir == "" {
		workDir = "."
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return err
	}
	err = fn(root, filepath.FromSlash(f.name))
	if closeErr := root.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("close %s: %w", workDir, closeErr))
	}

	return err
}

// line returns the physical line of pos. //line directives do not change it.
func (f *parsedFile) line(pos token.Pos) int {
	return f.set.PositionFor(pos, false).Line
}

// source returns the Go source of the AST.
func (f *parsedFile) source() ([]byte, error) {
	var w bytes.Buffer
	if err := printer.Fprint(&w, f.set, f.file); err != nil {
		return nil, err
	}

	return w.Bytes(), nil
}

// mutant is the mutator.Mutator of one mutation type at one original
// operator of a parsed file. The registry creates it.
type mutant struct {
	reg  *registry
	src  *parsedFile
	node *NodeToken

	pkg              string
	workDir          string
	equivalentReason string
	covering         []coverage.TestID
	testsRun         []string
	origFile         []byte
	origSnippet      []byte
	mutatedSnippet   []byte
	status           mutator.Status
	mt               mutator.Type
}

// Type returns the mutator.Type of the mutant.
func (m *mutant) Type() mutator.Type {
	return m.mt
}

// SetType sets the mutator.Type of the mutant.
func (m *mutant) SetType(mt mutator.Type) {
	m.mt = mt
}

// Status returns the mutator.Status of the mutant.
func (m *mutant) Status() mutator.Status {
	return m.status
}

// SetStatus sets the mutator.Status of the mutant.
func (m *mutant) SetStatus(s mutator.Status) {
	m.status = s
}

// Position returns the token.Position of the operator. //line directives
// change it, so use it only to report the mutant.
func (m *mutant) Position() token.Position {
	return m.src.set.Position(m.node.TokPos)
}

// EndPosition returns the token.Position after the source text that the
// mutant rewrites. //line directives change it, as they change Position. A
// directive in a function can put the end in a different file or before the
// start. EndPosition then returns the zero token.Position, because the two
// positions are not a range.
func (m *mutant) EndPosition() token.Position {
	start, end := m.Position(), m.src.set.Position(m.node.TokEnd)
	if end.Filename != start.Filename || end.Line < start.Line ||
		(end.Line == start.Line && end.Column < start.Column) {
		return token.Position{}
	}

	return end
}

// Pos returns the token.Pos of the operator.
func (m *mutant) Pos() token.Pos {
	return m.node.TokPos
}

// Pkg returns the import path of the package of the mutant.
func (m *mutant) Pkg() string {
	return m.pkg
}

// SetWorkdir sets the module copy in which Apply and Rollback change the
// file. By default, it is the current directory.
func (m *mutant) SetWorkdir(path string) {
	m.workDir = path
}

// Workdir returns the module copy in which Apply and Rollback change the
// file.
func (m *mutant) Workdir() string {
	return m.workDir
}

// Apply writes the mutated source to the file in the module copy. It keeps
// the original bytes of the file for Rollback.
//
// The AST is shared among the mutants of the file, so Apply holds the lock
// of the file during the edit and puts back the original AST on every path
// before it returns. When the spec of the mutant has no mutation for the
// operator, Apply returns an error that wraps ErrNoMutation and writes
// nothing. When the mutated file cannot be printed or written, Apply writes
// back the original file and returns the error, joined with any restoration
// error.
func (m *mutant) Apply() error {
	s, ok := m.reg.byType[m.mt]
	if !ok {
		return noMutation(m.mt, m.node.Tok())
	}
	m.src.mu.Lock()
	defer m.src.mu.Unlock()

	origFile, err := m.src.readWork(m.workDir)
	if err != nil {
		return err
	}
	m.origFile = origFile
	line := m.src.line(m.node.snippetPos())
	m.origSnippet = extractSnippet(origFile, line, snippetContext)

	restore, err := s.mutate(m.node)
	if err != nil {
		return err
	}
	defer restore()

	payload, err := m.src.source()
	if err == nil {
		err = m.src.writeWork(m.workDir, payload)
	}
	if err != nil {
		defer m.resetOrigFile()
		if restoreErr := m.src.writeWork(m.workDir, origFile); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restore %s: %w", m.src.name, restoreErr))
		}

		return err
	}
	m.mutatedSnippet = extractSnippet(payload, line, snippetContext)

	return nil
}

// takeSnippets sets the original and the mutated snippets of the mutant from
// its file in the module copy, and does not write the file. The schema path
// runs the mutant without Apply, so its report gets the snippets that Apply
// gives on the go test path. The AST is shared, so takeSnippets holds the
// lock of the file and puts back the original AST before it returns.
func (m *mutant) takeSnippets() error {
	s, ok := m.reg.byType[m.mt]
	if !ok {
		return noMutation(m.mt, m.node.Tok())
	}
	m.src.mu.Lock()
	defer m.src.mu.Unlock()

	origFile, err := m.src.readWork(m.workDir)
	if err != nil {
		return err
	}
	line := m.src.line(m.node.snippetPos())
	restore, err := s.mutate(m.node)
	if err != nil {
		return err
	}
	defer restore()
	payload, err := m.src.source()
	if err != nil {
		return err
	}
	m.origSnippet = extractSnippet(origFile, line, snippetContext)
	m.mutatedSnippet = extractSnippet(payload, line, snippetContext)

	return nil
}

// candidate returns the mutant as a candidate of the schema build. root is
// the absolute directory that the file names of the module are relative to:
// the calling directory of the module. It returns false when the spec of the
// mutant gives no edit.
func (m *mutant) candidate(root string) (schemata.Candidate, bool) {
	s, ok := m.reg.byType[m.mt]
	if !ok {
		return schemata.Candidate{}, false
	}
	edit, ok := s.edit(m.node)
	if !ok {
		return schemata.Candidate{}, false
	}
	at := m.src.set.PositionFor(m.node.TokPos, false)

	return schemata.Candidate{
		Edit:   edit,
		File:   filepath.Join(root, filepath.FromSlash(m.src.name)),
		Pkg:    m.pkg,
		Line:   at.Line,
		Column: at.Column,
		Tok:    m.node.Tok(),
	}, true
}

// fileDir returns the slash-separated directory of the file of the mutant,
// relative to the calling directory of the module.
func (m *mutant) fileDir() string {
	return path.Dir(m.src.name)
}

// Rollback writes back the original file after the test and frees the
// original bytes.
func (m *mutant) Rollback() error {
	defer m.resetOrigFile()

	return m.src.writeWork(m.workDir, m.origFile)
}

func (m *mutant) resetOrigFile() {
	m.origFile = nil
}

// OrigSnippet returns the original code snippet around the mutation point.
func (m *mutant) OrigSnippet() []byte {
	return m.origSnippet
}

// Source returns the original source of the file and the byte range of the
// source text that the mutant rewrites. The offsets come from the token file,
// so //line directives do not change them. It returns the zero Source when the
// engine did not keep the source.
func (m *mutant) Source() mutator.Source {
	if m.src.text == nil {
		return mutator.Source{}
	}
	tf := m.src.set.File(m.node.TokPos)

	return mutator.Source{
		File:  m.src.name,
		Text:  m.src.text,
		Start: tf.Offset(m.node.TokPos),
		End:   tf.Offset(m.node.TokEnd),
	}
}

// MutatedSnippet returns the mutated code snippet around the mutation point.
func (m *mutant) MutatedSnippet() []byte {
	return m.mutatedSnippet
}

// EquivalentReason returns the review reason of the annotation that marks
// the mutant as equivalent, or an empty string.
func (m *mutant) EquivalentReason() string {
	return m.equivalentReason
}

// CoveringTests returns the tests of the test map that execute the coverage
// position of the mutant, or nil without a test map.
func (m *mutant) CoveringTests() []coverage.TestID {
	return m.covering
}

// TestsRun returns the tests that ran against the mutant. It is empty when
// the whole test suites of the tested packages ran.
func (m *mutant) TestsRun() []string {
	return m.testsRun
}

// SetTestsRun records the tests that ran against the mutant.
func (m *mutant) SetTestsRun(tests []string) {
	m.testsRun = tests
}

// SetEquivalentReason sets the review reason of the annotation that marks
// the mutant as equivalent.
func (m *mutant) SetEquivalentReason(reason string) {
	m.equivalentReason = reason
}

// extractSnippet extracts lines around the target line with the given context size.
func extractSnippet(content []byte, targetLine, contextLines int) []byte {
	lines := bytes.Split(content, []byte("\n"))

	start := max(targetLine-contextLines-1, 0)
	end := min(targetLine+contextLines, len(lines))
	start = min(start, end)

	return bytes.Join(lines[start:end], []byte("\n"))
}
