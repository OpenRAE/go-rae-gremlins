/*
 * Copyright 2022 The Gremlins Authors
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

package coverage

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// testLogHeader is the first line of the test log that a test binary writes
// with -test.testlogfile. The go command reads the same log to decide if it
// can reuse a cached test result.
const testLogHeader = "# test log"

// maxTestLogLine is the longest record of a test log that Gremlins reads. A
// longer record makes the inputs unknown.
const maxTestLogLine = 1 << 20

// testInputs are the environment variables and the files in the module that
// the tests of one package read, as their test logs record them. The build ID
// of a test binary does not cover them, so the cache checks them too.
type testInputs struct {
	Env  []string `json:"env"`
	Open []string `json:"open"`
	Stat []string `json:"stat"`
}

// inputCollector collects the test inputs of the test runs of one package.
// The go command checks the same records, with the same limit: only the files
// in the module root, so a temporary file of a test does not change the
// result.
type inputCollector struct {
	env      map[string]struct{}
	open     map[string]struct{}
	stat     map[string]struct{}
	root     string
	complete bool
}

func newInputCollector(root string) *inputCollector {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}

	return &inputCollector{
		env:      make(map[string]struct{}),
		open:     make(map[string]struct{}),
		stat:     make(map[string]struct{}),
		root:     abs,
		complete: true,
	}
}

// add records the inputs of one test log. dir is the directory that the test
// binary started in. A log that is missing or that has an unknown record
// makes the inputs incomplete.
func (c *inputCollector) add(testLog []byte, dir string) {
	if !bytes.HasPrefix(testLog, []byte(testLogHeader+"\n")) {
		c.complete = false

		return
	}
	pwd := dir
	sc := bufio.NewScanner(bytes.NewReader(testLog[len(testLogHeader)+1:]))
	sc.Buffer(nil, maxTestLogLine)
	for sc.Scan() {
		op, name, ok := strings.Cut(sc.Text(), " ")
		if !ok {
			c.complete = false

			return
		}
		switch op {
		case "getenv":
			c.env[name] = struct{}{}
		case "chdir":
			pwd = resolve(pwd, name)
		case "open":
			c.addPath(c.open, resolve(pwd, name))
		case "stat":
			c.addPath(c.stat, resolve(pwd, name))
		default:
			c.complete = false

			return
		}
	}
	if sc.Err() != nil {
		c.complete = false
	}
}

// addPath records path in set when it is in the module root.
func (c *inputCollector) addPath(set map[string]struct{}, path string) {
	rel, err := filepath.Rel(c.root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return
	}
	set[path] = struct{}{}
}

func resolve(pwd, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}

	return filepath.Join(pwd, name)
}

// inputs returns the collected inputs in a stable order. It returns false
// when a test log was missing or unknown.
func (c *inputCollector) inputs() (testInputs, bool) {
	if !c.complete {
		return testInputs{}, false
	}

	return testInputs{Env: sortedKeys(c.env), Open: sortedKeys(c.open), Stat: sortedKeys(c.stat)}, true
}

func sortedKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	return keys
}

// hash returns the hash of the current values of the inputs. env gives the
// value of an environment variable as the test binary sees it. It returns
// false when an input cannot be read.
func (in testInputs) hash(env func(string) (string, bool)) (string, bool) {
	var b []byte
	for _, name := range in.Env {
		if v, ok := env(name); ok {
			b = fmt.Appendf(b, "getenv %q=%q\n", name, v)
		} else {
			b = fmt.Appendf(b, "getenv %q unset\n", name)
		}
	}
	for _, path := range in.Open {
		sum, err := hashOpen(path)
		if err != nil {
			return "", false
		}
		b = fmt.Appendf(b, "open %q %s\n", path, sum)
	}
	for _, path := range in.Stat {
		b = fmt.Appendf(b, "stat %q %s\n", path, describeStat(path))
	}
	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:]), true
}

// hashOpen describes the contents of path: the hash of a file, the names of
// the entries of a directory, or "missing".
func hashOpen(path string) (string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		entries, err := os.ReadDir(path)
		if err != nil {
			return "", err
		}
		var b []byte
		for _, e := range entries {
			b = fmt.Appendf(b, "%q %v\n", e.Name(), e.IsDir())
		}
		sum := sha256.Sum256(b)

		return "dir " + hex.EncodeToString(sum[:]), nil
	}
	sum, err := hashFile(path)
	if err != nil {
		return "", err
	}

	return "file " + sum, nil
}

// hashFile returns the SHA-256 hash of the contents of the file path.
func hashFile(path string) (_ string, err error) {
	f, err := os.Open(path) //nolint:gosec // G304: a file in the module that a test read
	if err != nil {
		return "", err
	}
	defer func() {
		err = errors.Join(err, f.Close())
	}()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

// describeStat describes what a stat of path returns: the mode, the size and
// the modification time, or "missing".
func describeStat(path string) string {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "missing"
	}
	if err != nil {
		return "error " + err.Error()
	}

	return fmt.Sprintf("%v %d %d", info.Mode(), info.Size(), info.ModTime().UnixNano())
}
