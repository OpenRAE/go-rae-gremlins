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

// Package workdir manages temporary working directories for isolated mutation testing.
package workdir

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/OpenRAE/go-rae-gremlins/internal/log"
)

// Dealer is the responsible for creating and returning the reference
// to a workdir to use during mutation testing instead of the actual
// source code.
//
// The caller must call Clean to remove all the created folders.
type Dealer interface {
	// Get returns the folder of idf that Gremlins uses as workdir.
	Get(idf string) (string, error)
	// Discard removes the folder of idf. The next Get for idf returns a
	// new copy.
	Discard(idf string) error
	// Clean removes all the created folders.
	Clean()
	// WorkDir returns the root working directory.
	WorkDir() string
}

// CachedDealer is the implementation of the Dealer interface, responsible
// for creating a working directory of a source directory. It allows
// Gremlins not to work in the actual source directory messing up
// with the source code files.
type CachedDealer struct {
	mutex     *sync.RWMutex
	cache     map[string]string
	filesErr  error
	workDir   string
	srcDir    string
	files     []string
	filesOnce sync.Once
	useGit    bool
}

// NewCachedDealer instantiates a new Dealer that keeps a cache of the
// instantiated folders. Every time a new working directory is requested
// with the same identifier, the same folder reference is returned.
func NewCachedDealer(workDir, srcDir string) *CachedDealer {
	dealer := &CachedDealer{
		mutex:   &sync.RWMutex{},
		cache:   make(map[string]string),
		workDir: workDir,
		srcDir:  srcDir,
	}

	return dealer
}

// Get provides a working directory where all the files are full copies
// to the original files in the source directory.
func (cd *CachedDealer) Get(idf string) (string, error) {
	dstDir, ok := cd.fromCache(idf)
	if ok {
		return dstDir, nil
	}

	dstDir, err := os.MkdirTemp(cd.workDir, "wd-*")
	if err != nil {
		return "", err
	}
	if err := cd.copySource(dstDir); err != nil {
		if rmErr := os.RemoveAll(dstDir); rmErr != nil {
			return "", errors.Join(err, fmt.Errorf("remove partial workdir: %w", rmErr))
		}

		return "", err
	}

	cd.setCache(idf, dstDir)

	return dstDir, nil
}

// WorkDir provides the root working directory.
func (cd *CachedDealer) WorkDir() string {
	return cd.workDir
}

// Discard removes the cached folder of idf from the cache and from disk.
// The next Get for idf creates a new copy of the source directory, also when
// the removal from disk fails.
func (cd *CachedDealer) Discard(idf string) error {
	cd.mutex.Lock()
	dstDir, ok := cd.cache[idf]
	delete(cd.cache, idf)
	cd.mutex.Unlock()
	if !ok {
		return nil
	}

	return os.RemoveAll(dstDir)
}

// Clean frees all the cached folders and removes all of them from disk.
func (cd *CachedDealer) Clean() {
	for _, v := range cd.cache {
		err := os.RemoveAll(v)
		if err != nil {
			log.Errorf("impossible to remove temporary folder %s: %s\n", v, err)
		}
	}
	cd.cache = make(map[string]string)
}

func (cd *CachedDealer) fromCache(idf string) (string, bool) {
	cd.mutex.RLock()
	defer cd.mutex.RUnlock()
	dstDir, ok := cd.cache[idf]
	if ok {
		return dstDir, true
	}

	return "", false
}

func (cd *CachedDealer) setCache(idf, folder string) {
	cd.mutex.Lock()
	defer cd.mutex.Unlock()
	cd.cache[idf] = folder
}

func (cd *CachedDealer) copySource(dstDir string) error {
	cd.filesOnce.Do(func() {
		cd.files, cd.useGit, cd.filesErr = gitSourceFiles(cd.srcDir)
	})
	if cd.filesErr != nil {
		return cd.filesErr
	}
	if cd.useGit {
		return copyGitFiles(cd.srcDir, dstDir, cd.files)
	}

	return filepath.Walk(cd.srcDir, cd.copyTo(dstDir))
}

func (cd *CachedDealer) copyTo(dstDir string) func(srcPath string, info fs.FileInfo, err error) error {
	return func(srcPath string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relPath, err := filepath.Rel(cd.srcDir, srcPath)
		if err != nil {
			return err
		}
		if relPath == "." {
			return nil
		}
		if info.Name() == ".git" {
			if info.IsDir() {
				return filepath.SkipDir
			}

			return nil
		}
		dstPath := filepath.Join(dstDir, relPath)

		return copyPath(srcPath, dstPath, info)
	}
}

func gitSourceFiles(srcDir string) ([]string, bool, error) {
	if !isGitWorkTree(srcDir) || isGitIgnored(srcDir) {
		return nil, false, nil
	}
	out, err := gitOutput(srcDir, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, false, fmt.Errorf("list git files in %s: %w", srcDir, err)
	}

	return parseNullPaths(out), true, nil
}

func isGitWorkTree(srcDir string) bool {
	out, err := gitOutput(srcDir, "rev-parse", "--is-inside-work-tree")

	return err == nil && strings.TrimSpace(string(out)) == "true"
}

func isGitIgnored(srcDir string) bool {
	_, err := gitOutput(srcDir, "check-ignore", "-q", ".")

	return err == nil
}

func gitOutput(dir string, args ...string) ([]byte, error) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return nil, err
	}
	fixed := append([]string{"-C", dir, "--no-pager", "-c", "core.fsmonitor=false"}, args...)
	//nolint:gosec // Fixed read-only git subcommands using the resolved git executable.
	cmd := exec.CommandContext(context.Background(), gitPath, fixed...)

	return cmd.Output()
}

func parseNullPaths(out []byte) []string {
	var files []string
	for raw := range bytes.SplitSeq(out, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		rel := filepath.FromSlash(string(raw))
		if !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		files = append(files, rel)
	}

	return files
}

func copyGitFiles(srcDir, dstDir string, files []string) error {
	createdDirs := map[string]struct{}{".": {}}
	for _, rel := range files {
		srcPath := filepath.Join(srcDir, rel)
		info, err := os.Lstat(srcPath)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}

			return err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if err := ensureParentDirs(srcDir, dstDir, filepath.Dir(rel), createdDirs); err != nil {
			return err
		}
		dstPath := filepath.Join(dstDir, rel)
		if err := doCopy(srcPath, dstPath, info.Mode()); err != nil {
			return err
		}
	}

	return nil
}

func ensureParentDirs(srcDir, dstDir, relDir string, created map[string]struct{}) error {
	if _, ok := created[relDir]; ok {
		return nil
	}
	if err := ensureParentDirs(srcDir, dstDir, filepath.Dir(relDir), created); err != nil {
		return err
	}
	srcPath := filepath.Join(srcDir, relDir)
	info, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	dstPath := filepath.Join(dstDir, relDir)
	if err := os.Mkdir(dstPath, info.Mode().Perm()); err != nil && !os.IsExist(err) {
		return err
	}
	created[relDir] = struct{}{}

	return nil
}

func copyPath(srcPath, dstPath string, info fs.FileInfo) error {
	switch mode := info.Mode(); {
	case mode.IsDir():
		if err := os.Mkdir(dstPath, mode); err != nil && !os.IsExist(err) {
			return err
		}
	case mode.IsRegular():
		if err := doCopy(srcPath, dstPath, mode); err != nil {
			return err
		}
	}

	return nil
}

func doCopy(srcPath, dstPath string, fileMode fs.FileMode) (err error) {
	//nolint:gosec // srcPath is internally controlled, not user input
	s, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { err = closeJoin(s, "source", err) }()
	//nolint:gosec // dstPath is internally controlled, not user input
	d, err := os.OpenFile(dstPath, os.O_CREATE|os.O_RDWR, fileMode)
	if err != nil {
		return err
	}
	defer func() { err = closeJoin(d, "destination", err) }()

	_, err = io.Copy(d, s)

	return err
}

// closeJoin closes c and returns err joined with any close error.
func closeJoin(c io.Closer, role string, err error) error {
	if closeErr := c.Close(); closeErr != nil {
		return errors.Join(err, fmt.Errorf("close %s: %w", role, closeErr))
	}

	return err
}
