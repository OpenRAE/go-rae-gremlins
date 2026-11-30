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
	"syscall"
)

// errSignaled is the error of a test run that a signal terminated. A
// timeout and a stop by the memory watchdog have their own status, so the
// signal came from outside Gremlins, for example from a kernel OOM kill. The
// tests gave no result, so the mutant gets no status.
var errSignaled = errors.New("a signal terminated the test run, so the tests gave no result")

// maxSignal is the largest signal number of the supported systems.
const maxSignal = 64

// failLine is the start of the line where go test gives the failure of a
// package.
var failLine = []byte("FAIL\t")

// signalStatuses are the exit statuses that os/exec gives a process that a
// signal terminated, for example "signal: killed". signalKeep is the length
// of the longest status.
var signalStatuses, signalKeep = exitStatuses()

func exitStatuses() (statuses [][]byte, longest int) {
	for n := 1; n <= maxSignal; n++ {
		status := "signal: " + syscall.Signal(n).String()
		for _, s := range []string{status, status + " (core dumped)"} {
			statuses = append(statuses, []byte(s))
			longest = max(longest, len(s))
		}
	}

	return statuses, longest
}

// signalWriter scans the output of go test for the exit status of a process
// of the test run that a signal terminated. go test gives that status on the
// line before the FAIL line of the package, for the test binary and for the
// compiler or the linker of its build. When the output of the test binary
// does not end with a newline, the status continues that line, so the status
// is the end of the line. signalWriter keeps only the start and the end of
// each line, so its memory does not grow with the output of a mutant. exec.Cmd
// calls Write from one goroutine at a time when Stdout and Stderr are the
// same writer.
type signalWriter struct {
	status string
	head   []byte // the start of the current line, at most len(failLine)
	tail   []byte // the end of the current line, at most signalKeep
	prev   []byte // the end of the previous line, at most signalKeep
}

// Write scans p as the next part of the output. It never fails.
func (w *signalWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 && w.status == "" {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.add(p)

			break
		}
		w.add(p[:i])
		w.endLine()
		p = p[i+1:]
	}

	return n, nil
}

// add adds p to the current line.
func (w *signalWriter) add(p []byte) {
	if need := len(failLine) - len(w.head); need > 0 {
		w.head = append(w.head, p[:min(need, len(p))]...)
	}
	w.tail = keepEnd(w.tail, p, signalKeep)
}

// endLine ends the current line. A FAIL line after a line that ends with an
// exit status gives the status.
func (w *signalWriter) endLine() {
	if bytes.Equal(w.head, failLine) {
		for _, s := range signalStatuses {
			if bytes.HasSuffix(w.prev, s) {
				w.status = string(s)

				return
			}
		}
	}
	w.prev, w.tail = w.tail, w.prev[:0]
	w.head = w.head[:0]
}

// signaled returns the exit status of the process that a signal terminated,
// or "" when the output shows none.
func (w *signalWriter) signaled() string {
	return w.status
}

// keepEnd appends p to buf and keeps only the last keep bytes.
func keepEnd(buf, p []byte, keep int) []byte {
	if len(p) >= keep {
		return append(buf[:0], p[len(p)-keep:]...)
	}
	buf = append(buf, p...)
	if extra := len(buf) - keep; extra > 0 {
		buf = append(buf[:0], buf[extra:]...)
	}

	return buf
}
