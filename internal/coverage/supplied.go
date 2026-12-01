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

package coverage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ErrInvalidProfile tells that a supplied file is not a Go coverage profile.
var ErrInvalidProfile = errors.New("not a Go coverage profile")

// SuppliedProfile is a Go coverage profile that a test run outside Gremlins
// wrote, with the measurements of that test run.
type SuppliedProfile struct {
	// Path is the profile file. A relative path starts at the current
	// directory of the process.
	Path string
	// Elapsed is the time of the test run. The mutant timeouts use it.
	Elapsed time.Duration
	// Peak is the peak memory in bytes of the largest process of the test
	// run, or 0 when it is not known. The mutant memory limit uses it.
	Peak uint64
}

// WithProfile makes Run read the supplied profile in place of the coverage
// run.
func WithProfile(p SuppliedProfile) Option {
	return func(c *Coverage) *Coverage {
		c.supplied = &p

		return c
	}
}

// profileHeader starts each Go coverage profile.
var profileHeader = []byte("mode: ")

// readSupplied reads and parses the supplied profile. The errors name the
// path, but they do not contain the contents of the file: the operator can
// give the path of a file that is not a profile, and the error can go to a
// shared log.
func (c *Coverage) readSupplied() (Profile, error) {
	path, err := filepath.Abs(c.supplied.Path)
	if err != nil {
		return nil, fmt.Errorf("impossible to resolve the coverage profile path %q: %w", c.supplied.Path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("impossible to read the coverage profile: %w", err)
	}
	// A read of a named pipe or a device can block or not end.
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("the coverage profile %q is not a regular file: %w", path, ErrInvalidProfile)
	}
	data, err := os.ReadFile(path) //nolint:gosec // G304: the operator selects the profile; no privilege boundary.
	if err != nil {
		return nil, fmt.Errorf("impossible to read the coverage profile: %w", err)
	}
	if !bytes.HasPrefix(data, profileHeader) {
		return nil, fmt.Errorf("the coverage profile %q has no mode line: %w", path, ErrInvalidProfile)
	}
	profile, err := c.parse(bytes.NewReader(data))
	if err != nil {
		// The parser error quotes the line, so it is not in the error.
		return nil, fmt.Errorf("the coverage profile %q has a line that is not valid: %w", path, ErrInvalidProfile)
	}

	return profile, nil
}
