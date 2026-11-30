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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/OpenRAE/go-rae-gremlins/internal/process"
)

// cacheVersion is the shape of the cache file. A cache written by a different
// version is discarded rather than migrated: it costs one rebuild, and the
// alternative is reading a map whose meaning has changed.
const cacheVersion = 2

// cachedPackage is one package's mapping, the build ID of the test binary it
// was produced from, and the inputs that its tests read with their hash.
type cachedPackage struct {
	Tests      map[string]Profile `json:"tests"`
	BuildID    string             `json:"build_id"`
	InputsHash string             `json:"inputs_hash"`
	Inputs     testInputs         `json:"inputs"`
}

// mapCache is the on-disk test map.
//
// A package entry holds the build ID of its test binary, which Go computes
// over the package's own source AND every dependency's, transitively. So an
// unchanged build ID means that no code that the tests execute has changed.
//
// The build ID does not cover what a test reads when it runs: a file in
// testdata, or an environment variable. The test log of each test run records
// these inputs, as the go command records them for its own test cache, and the
// entry holds the hash of their contents. An entry is reused only when both
// the build ID and that hash are the same.
//
// What neither can see is state outside the module: a test whose coverage
// depends on a database, a clock, or the network, a file outside the module,
// or a file that only a subprocess of the test reads. That is the same
// non-determinism the map has without a cache, held for longer.
type mapCache struct {
	Packages map[string]cachedPackage `json:"packages"`
	Key      string                   `json:"key"`
	Version  int                      `json:"version"`
}

func newMapCache(key string) *mapCache {
	return &mapCache{Version: cacheVersion, Key: key, Packages: map[string]cachedPackage{}}
}

// reusable returns the entry of pkg when it was made from a binary with the
// build ID id and from test inputs whose contents did not change. env gives
// the environment of the test binaries of pkg.
func (c *mapCache) reusable(pkg, id string, env func(string) (string, bool)) (cachedPackage, bool) {
	if id == "" {
		return cachedPackage{}, false
	}
	entry, ok := c.Packages[pkg]
	if !ok || entry.BuildID != id || entry.InputsHash == "" {
		return cachedPackage{}, false
	}
	sum, ok := entry.Inputs.hash(env)
	if !ok || sum != entry.InputsHash {
		return cachedPackage{}, false
	}

	return entry, true
}

// cacheKey covers what changes the meaning of every entry at once rather than
// per package: how much of the module was mapped, the build tags that decide
// which files exist at all, the coverage packages, and whether the map covers
// the code of other packages.
func cacheKey(scope, buildTags, coverPkg string, crossPackage bool) string {
	sum := sha256.Sum256([]byte(scope + "\x00" + buildTags + "\x00" + coverPkg + "\x00" + strconv.FormatBool(crossPackage)))

	return hex.EncodeToString(sum[:])
}

// cachePath is where the map for this module lives. It is outside the module,
// under the user's cache directory unless a caller names another, so that a
// checkout stays clean and two checkouts of the same module do not share a map.
func (c *Coverage) cachePath() (string, error) {
	base := c.cacheDir
	if base == "" {
		var err error
		base, err = os.UserCacheDir()
		if err != nil {
			return "", err
		}
	}
	modName, modRoot := c.mod.Name, c.mod.Root
	root, err := filepath.Abs(modRoot)
	if err != nil {
		root = modRoot
	}
	sum := sha256.Sum256([]byte(modName + "\x00" + root))

	return filepath.Join(base, "gremlins", "testmap", hex.EncodeToString(sum[:])+".json"), nil
}

// loadCache reads the cache, or returns an empty one.
//
// Every failure returns an empty cache rather than an error: a missing,
// unreadable, corrupt, or stale-versioned cache costs a rebuild, which is
// exactly what happens without a cache at all. There is no failure here worth
// stopping a run for.
func loadCache(path, key string) *mapCache {
	empty := newMapCache(key)

	data, err := os.ReadFile(path) //nolint:gosec // G304: the path is Gremlins' own cache directory
	if err != nil {
		return empty
	}
	var c mapCache
	if err := json.Unmarshal(data, &c); err != nil {
		return empty
	}
	if c.Version != cacheVersion || c.Key != key || c.Packages == nil {
		return empty
	}

	return &c
}

// save writes the cache through a temporary file, so that an interrupted run
// leaves the previous cache rather than a half-written one.
func (c *mapCache) save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "testmap-*.json")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		return errors.Join(err, tmp.Close(), os.Remove(name))
	}
	if err := tmp.Close(); err != nil {
		return errors.Join(err, os.Remove(name))
	}

	return os.Rename(name, path)
}

// buildID asks Go for the identity of a compiled binary. It is the hash Go
// itself uses to decide whether a build is up to date, which is precisely the
// question the cache needs answered.
func (c *Coverage) buildID(ctx context.Context, binary string) (string, error) {
	cmd := c.goCommand(ctx, "tool", "buildid", binary)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := process.Run(cmd); err != nil {
		return "", fmt.Errorf("%w\n%s", err, stderr.String())
	}
	id := strings.TrimSpace(out.String())
	if id == "" {
		return "", fmt.Errorf("go tool buildid returned nothing for %s", binary)
	}

	return id, nil
}
