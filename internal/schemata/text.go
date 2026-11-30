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
	"fmt"
	"strings"
)

// text collects generated source in parts. Its writes cannot fail: the
// writes of strings.Builder return an error that is always nil.
type text struct {
	parts []string
}

// add appends parts.
func (t *text) add(parts ...string) {
	t.parts = append(t.parts, parts...)
}

// addf appends the formatted text.
func (t *text) addf(format string, args ...any) {
	t.parts = append(t.parts, fmt.Sprintf(format, args...))
}

// String returns the collected text.
func (t *text) String() string {
	return strings.Join(t.parts, "")
}
