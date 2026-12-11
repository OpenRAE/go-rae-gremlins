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

package workdir_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/hectane/go-acl"

	"github.com/OpenRAE/go-rae-gremlins/internal/engine/workdir"
)

// testWaitBound is the longest a bounded test wait allows before it fails with
// the blocked operation name. It is far below the package test timeout, so a
// join that never completes identifies the operation instead of consuming that
// timeout.
const testWaitBound = 30 * time.Second

// waitWithin waits for wg in its own goroutine. It fails with op when the join
// does not complete within testWaitBound. It owns the goroutine, so a blocked
// join reports op instead of consuming the package test timeout.
func waitWithin(t *testing.T, wg *sync.WaitGroup, op string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(testWaitBound):
		t.Fatalf("%s did not complete within %s", op, testWaitBound)
	}
}

func TestCopyFolder(t *testing.T) {
	srcDir := t.TempDir()
	populateSrcDir(t, srcDir, 3)
	wdDir := t.TempDir()

	dealer := workdir.NewCachedDealer(wdDir, srcDir)
	defer dealer.Clean()

	dstDir, err := dealer.Get("test")
	if err != nil {
		t.Fatal(err)
	}

	err = filepath.Walk(srcDir, checkForDifferentFile(t, srcDir, dstDir))
	if err != nil {
		t.Fatal(err)
	}
}

func checkForDifferentFile(t *testing.T, srcDir string, dstDir string) func(path string, srcFileInfo fs.FileInfo, err error) error {
	t.Helper()

	return func(path string, srcFileInfo fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relPath, err := filepath.Rel(srcDir, path)
		if err != nil {
			t.Fatal(err)
		}
		if relPath == "." {
			return nil
		}
		dstPath := filepath.Join(dstDir, relPath)
		dstFileInfo, err := os.Lstat(dstPath)
		if err != nil {
			t.Fatal(err)
		}

		sameFile := os.SameFile(dstFileInfo, srcFileInfo)
		if sameFile {
			t.Errorf("os.SameFile(%q, %q) = true, want a separate copy", dstPath, path)
		}

		if !cmp.Equal(dstFileInfo.Name(), srcFileInfo.Name()) {
			t.Errorf("copy %q Name() = %q, want %q", dstPath, dstFileInfo.Name(), srcFileInfo.Name())
		}
		if !cmp.Equal(dstFileInfo.Mode(), srcFileInfo.Mode()) {
			t.Errorf("copy %q Mode() = %v, want %v", dstPath, dstFileInfo.Mode(), srcFileInfo.Mode())
		}

		return nil
	}
}

func TestCachesFolder(t *testing.T) {
	t.Run("caches copy folders", func(t *testing.T) {
		srcDir := t.TempDir()
		populateSrcDir(t, srcDir, 0)
		dstDir := t.TempDir()

		mngr := workdir.NewCachedDealer(dstDir, srcDir)
		defer mngr.Clean()

		firstDir, err := mngr.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}

		secondDir, err := mngr.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}

		thirdDir, err := mngr.Get("worker-2")
		if err != nil {
			t.Fatal(err)
		}

		if firstDir != secondDir {
			t.Errorf(`second Get("worker-1") = %q, want the cached %q`, secondDir, firstDir)
		}
		if firstDir == thirdDir {
			t.Errorf(`Get("worker-2") = %q, want a directory other than %q`, thirdDir, firstDir)
		}
	})

	t.Run("cleans up all the folders", func(t *testing.T) {
		srcDir := t.TempDir()
		populateSrcDir(t, srcDir, 0)
		dstDir := t.TempDir()

		dealer := workdir.NewCachedDealer(dstDir, srcDir)

		firstDir, err := dealer.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}

		dealer.Clean()

		secondDir, err := dealer.Get("worker-1")
		if err != nil {
			t.Fatal(err)
		}

		if firstDir == secondDir {
			t.Errorf(`Get("worker-1") after Clean() = %q, want a new directory`, secondDir)
		}
	})

	t.Run("it works in parallel", func(t *testing.T) {
		srcDir := t.TempDir()
		populateSrcDir(t, srcDir, 0)
		dstDir := t.TempDir()

		dealer := workdir.NewCachedDealer(dstDir, srcDir)
		defer dealer.Clean()

		foldersLock := sync.Mutex{}
		var folders []string

		wg := sync.WaitGroup{}
		wg.Add(10)
		for i := 0; i < 10; i++ {
			i := i
			go func() {
				defer wg.Done()
				f, err := dealer.Get(fmt.Sprintf("test-%d", i))
				if err != nil {
					t.Errorf("Get(%q) error = %v, want nil", fmt.Sprintf("test-%d", i), err)
				}
				foldersLock.Lock()
				defer foldersLock.Unlock()
				folders = append(folders, f)
			}()
		}

		waitWithin(t, &wg, "parallel Get")

		occurred := make(map[string]bool)
		for _, v := range folders {
			if occurred[v] == true {
				t.Fatalf("parallel Get() returned directory %q more than once, want unique directories", v)
			}
			occurred[v] = true
		}
	})
}

func TestErrors(t *testing.T) {
	t.Run("dstDir is not a path", func(t *testing.T) {
		srcDir := "not a dir"
		dstDir := t.TempDir()

		dealer := workdir.NewCachedDealer(dstDir, srcDir)

		_, err := dealer.Get("test")
		if err == nil {
			t.Errorf("Get() with source %q error = nil, want an error", srcDir)
		}
	})

	t.Run("srcDir is not readable", func(t *testing.T) {
		srcDir := t.TempDir()
		denyAccess(t, srcDir, func(d string) error {
			_, err := os.ReadDir(d)

			return err
		})

		dstDir := t.TempDir()

		mngr := workdir.NewCachedDealer(dstDir, srcDir)

		_, err := mngr.Get("test")
		if err == nil {
			t.Error("Get() with an unreadable source error = nil, want an error")
		}
	})

	t.Run("dstDir is not writeable", func(t *testing.T) {
		srcDir := t.TempDir()
		dstDir := t.TempDir()
		denyAccess(t, dstDir, func(d string) error {
			f, err := os.CreateTemp(d, "probe-")
			if err != nil {
				return err
			}

			return f.Close()
		})

		dealer := workdir.NewCachedDealer(dstDir, srcDir)

		_, err := dealer.Get("test")
		if err == nil {
			t.Error("Get() with an unwritable destination error = nil, want an error")
		}
	})
}

// denyAccess removes all permissions from dir and registers the restore
// first. probe must fail with a permission error after the change; the case
// skips when the platform or user ignores the permission change.
func denyAccess(t *testing.T, dir string, probe func(string) error) {
	t.Helper()
	chmod := os.Chmod
	if runtime.GOOS == "windows" {
		chmod = acl.Chmod
	}
	t.Cleanup(func() {
		if err := chmod(dir, 0o700); err != nil {
			t.Errorf("restore permissions of %q: %v", dir, err)
		}
	})
	if err := chmod(dir, 0o000); err != nil {
		t.Fatalf("chmod %q error = %v", dir, err)
	}
	err := probe(dir)
	if err == nil {
		t.Skip("directory permissions do not block access on this platform or user")
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("probe error = %v, want a permission error", err)
	}
}

func TestWorkDirReturnsTheRootWorkingDir(t *testing.T) {
	srcDir := t.TempDir()
	populateSrcDir(t, srcDir, 0)
	wdDir := t.TempDir()

	dealer := workdir.NewCachedDealer(wdDir, srcDir)
	defer dealer.Clean()

	rootWorkingDir := dealer.WorkDir()
	if rootWorkingDir != wdDir {
		t.Errorf("WorkDir() = %q, want %q", rootWorkingDir, wdDir)
	}
}

func BenchmarkDealerGet(b *testing.B) {
	srcDir := b.TempDir()
	populateSrcDir(b, srcDir, 5)

	var wIdx = -1
	var workers = []int{1, 2, 3, 4, 5, 6, 7, 8}

	getNextWorker := func() string {
		wIdx++
		if wIdx > 7 {
			wIdx = 0
		}

		return "worker-" + strconv.Itoa(workers[wIdx])
	}

	for i := 0; i < b.N; i++ {
		runTest(b, srcDir, getNextWorker())
	}
}

func runTest(b *testing.B, srcDir, workerName string) {
	b.Helper()
	dstDir := b.TempDir()

	mngr := workdir.NewCachedDealer(dstDir, srcDir)
	defer mngr.Clean()

	_, err := mngr.Get(workerName)
	if err != nil {
		b.Fatal(err)
	}
}

type testT interface {
	Helper()
	Fatal(args ...any)
}

func populateSrcDir(t testT, srcDir string, depth int) {
	t.Helper()
	if depth == 0 {
		return
	}

	for i := 0; i < 10; i++ {
		dirName := filepath.Join(srcDir, fmt.Sprintf("srcdir-%d", i))
		err := os.Mkdir(dirName, 0700)
		if err != nil {
			t.Fatal(err)
		}
		populateSrcDir(t, dirName, depth-1)
	}

	for i := 0; i < 10; i++ {
		fileName := filepath.Join(srcDir, fmt.Sprintf("srcfile-%d", i))
		err := os.WriteFile(fileName, getFileBytes(t), 0400)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func getFileBytes(t testT) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/filetocopy_go")
	if err != nil {
		t.Fatal("read the copy fixture: ", err)
	}

	return b
}

// TestFeatureDiscardGivesNewCopy proves that a discarded worker directory
// cannot be used again (issue #106). After Discard, the old directory is
// removed, and the next Get returns a new copy with the original source.
func TestFeatureDiscardGivesNewCopy(t *testing.T) {
	const name = "source.go"
	const original = "package main\n"
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, name), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	dealer := workdir.NewCachedDealer(t.TempDir(), srcDir)
	defer dealer.Clean()

	firstDir, err := dealer.Get("worker-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(firstDir, name), []byte("package changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := dealer.Discard("worker-1"); err != nil {
		t.Fatalf("Discard() error = %v, want nil", err)
	}

	if _, err := os.Stat(firstDir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat(discarded directory) error = %v, want %v", err, fs.ErrNotExist)
	}
	secondDir, err := dealer.Get("worker-1")
	if err != nil {
		t.Fatal(err)
	}
	if secondDir == firstDir {
		t.Errorf("Get() after Discard() = %s, want a new directory", secondDir)
	}
	//nolint:gosec // test code reading the test copy
	got, err := os.ReadFile(filepath.Join(secondDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Errorf("copied source = %q, want %q", got, original)
	}
	if err := dealer.Discard("unknown"); err != nil {
		t.Errorf("Discard(unknown) error = %v, want nil", err)
	}
}

func TestRegressionSkipsGitignoredAndGitMetadata(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not available: %v", err)
	}
	isolateGitEnv(t)

	repo := t.TempDir()
	writeTestFile(t, filepath.Join(repo, ".gitignore"), ".local/\n*.log\n!keep.log\n")
	writeTestFile(t, filepath.Join(repo, "go.mod"), "module example.com/repro\n\ngo 1.26\n")
	writeTestFile(t, filepath.Join(repo, "main.go"), "package main\n")
	writeTestFile(t, filepath.Join(repo, "deleted.go"), "package main\n")
	writeTestFile(t, filepath.Join(repo, "sub", ".gitignore"), "*.tmp\n")

	runGitIn(t, repo, "init", "--quiet")
	runGitIn(t, repo, "add", ".gitignore", "go.mod", "main.go", "deleted.go", filepath.Join("sub", ".gitignore"))
	runGitIn(t, repo, "commit", "--quiet", "-m", "init")

	if err := os.Remove(filepath.Join(repo, "deleted.go")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(repo, "untracked.go"), "package main\n")
	writeTestFile(t, filepath.Join(repo, "keep.log"), "keep\n")
	writeTestFile(t, filepath.Join(repo, "ignored.log"), "ignored\n")
	writeTestFile(t, filepath.Join(repo, ".local", "cache.bin"), "large-ignored-cache")
	writeTestFile(t, filepath.Join(repo, "sub", "pkg.go"), "package sub\n")
	writeTestFile(t, filepath.Join(repo, "sub", "scratch.tmp"), "scratch\n")
	if err := os.Symlink("main.go", filepath.Join(repo, "link.go")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	dealer := workdir.NewCachedDealer(t.TempDir(), repo)
	defer dealer.Clean()

	dstDir, err := dealer.Get("worker-1")
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}

	wantCopied := []string{
		".gitignore",
		"go.mod",
		"main.go",
		"untracked.go",
		"keep.log",
		filepath.Join("sub", ".gitignore"),
		filepath.Join("sub", "pkg.go"),
	}
	for _, rel := range wantCopied {
		srcInfo, err := os.Lstat(filepath.Join(repo, rel))
		if err != nil {
			t.Fatalf("Lstat source %s: %v", rel, err)
		}
		dstInfo, err := os.Lstat(filepath.Join(dstDir, rel))
		if err != nil {
			t.Errorf("copied file %s missing: %v", rel, err)

			continue
		}
		if os.SameFile(srcInfo, dstInfo) {
			t.Errorf("copied file %s shares inode with source", rel)
		}
		if dstInfo.Mode() != srcInfo.Mode() {
			t.Errorf("copied file %s mode = %v, want %v", rel, dstInfo.Mode(), srcInfo.Mode())
		}
	}

	wantSkipped := []string{
		".git",
		".local",
		filepath.Join(".local", "cache.bin"),
		"ignored.log",
		filepath.Join("sub", "scratch.tmp"),
		"deleted.go",
		"link.go",
	}
	for _, rel := range wantSkipped {
		if _, err := os.Lstat(filepath.Join(dstDir, rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("skipped path %s exists in workdir (err = %v), want %v", rel, err, fs.ErrNotExist)
		}
	}
}

func TestRegressionCopiesGitignoredSubdirModule(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not available: %v", err)
	}
	isolateGitEnv(t)

	repo := t.TempDir()
	writeTestFile(t, filepath.Join(repo, ".gitignore"), "ignored_mod/\n")
	runGitIn(t, repo, "init", "--quiet")
	runGitIn(t, repo, "add", ".gitignore")
	runGitIn(t, repo, "commit", "--quiet", "-m", "init")

	modDir := filepath.Join(repo, "ignored_mod", "mod")
	writeTestFile(t, filepath.Join(modDir, "go.mod"), "module example.com/ignoredmod\n\ngo 1.26\n")
	writeTestFile(t, filepath.Join(modDir, "main.go"), "package main\n")

	dealer := workdir.NewCachedDealer(t.TempDir(), modDir)
	defer dealer.Clean()

	dstDir, err := dealer.Get("worker-1")
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	for _, rel := range []string{"go.mod", "main.go"} {
		if _, err := os.Lstat(filepath.Join(dstDir, rel)); err != nil {
			t.Errorf("copied file %s missing: %v", rel, err)
		}
	}
}

func TestRegressionFallbackWalkSkipsGitDirectory(t *testing.T) {
	t.Setenv("PATH", "")

	srcDir := t.TempDir()
	writeTestFile(t, filepath.Join(srcDir, "main.go"), "package main\n")
	writeTestFile(t, filepath.Join(srcDir, ".git", "config"), "[core]\n")

	dealer := workdir.NewCachedDealer(t.TempDir(), srcDir)
	defer dealer.Clean()

	dstDir, err := dealer.Get("worker-1")
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	if _, err := os.Lstat(filepath.Join(dstDir, "main.go")); err != nil {
		t.Errorf("copied file main.go missing: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dstDir, ".git")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("copied .git directory (err = %v), want %v", err, fs.ErrNotExist)
	}
}

func isolateGitEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func runGitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // Test helper running fixed git setup commands.
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
