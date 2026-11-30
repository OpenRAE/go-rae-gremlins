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
	"strings"
	"syscall"
	"testing"
)

// TestFeatureSignalWriterFindsTheExitStatus checks that signalWriter finds
// the exit status that go test gives for a process that a signal terminated,
// and only that status. The outputs have the shape of real go test output.
func TestFeatureSignalWriterFindsTheExitStatus(t *testing.T) {
	killed := "signal: " + syscall.SIGKILL.String()
	testCases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "test binary terminated",
			output: "=== RUN   TestF\n" + killed + "\nFAIL\tprobe\t0.003s\nFAIL\n",
			want:   killed,
		},
		{
			name:   "test binary terminated with no output",
			output: killed + "\nFAIL\tprobe\t0.003s\nFAIL\n",
			want:   killed,
		},
		{
			name:   "test binary output without a final newline",
			output: "progress...." + killed + "\nFAIL\tprobe\t0.003s\n",
			want:   killed,
		},
		{
			name:   "core dump",
			output: killed + " (core dumped)\nFAIL\tprobe\t0.003s\n",
			want:   killed + " (core dumped)",
		},
		{
			name:   "linker terminated",
			output: "probe.test: /go/pkg/tool/linux_amd64/link: " + killed + "\nFAIL\tprobe [build failed]\nFAIL\n",
			want:   killed,
		},
		{
			name:   "other packages before the terminated one",
			output: "ok  \tprobe/a\t0.010s\n" + killed + "\nFAIL\tprobe/b\t0.003s\nFAIL\n",
			want:   killed,
		},
		{
			name:   "failed assertion",
			output: "--- FAIL: TestF (0.00s)\n    f_test.go:5: got 1, want 2\nFAIL\nFAIL\tprobe\t0.003s\nFAIL\n",
		},
		{
			name:   "build failure",
			output: "# probe\n./probe.go:3:40: invalid operation\nFAIL\tprobe [build failed]\nFAIL\n",
		},
		{
			name:   "status text in passing output",
			output: killed + "\nok  \tprobe\t0.003s\n",
		},
		{
			name:   "status text that is not the end of the line",
			output: killed + " later\nFAIL\tprobe\t0.003s\n",
		},
		{
			name:   "long line before the FAIL line",
			output: strings.Repeat("x", 4*signalKeep) + "\nFAIL\tprobe\t0.003s\n",
		},
		{
			name: "empty output",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			whole := &signalWriter{}
			if n, err := whole.Write([]byte(tc.output)); n != len(tc.output) || err != nil {
				t.Fatalf("Write() = %d, %v; want %d, nil", n, err, len(tc.output))
			}
			if got := whole.signaled(); got != tc.want {
				t.Errorf("signaled() after one write = %q, want %q", got, tc.want)
			}

			bytewise := &signalWriter{}
			for i := range len(tc.output) {
				if _, err := bytewise.Write([]byte{tc.output[i]}); err != nil {
					t.Fatalf("Write() of byte %d = %v, want nil", i, err)
				}
			}
			if got := bytewise.signaled(); got != tc.want {
				t.Errorf("signaled() after one write for each byte = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestFeatureSignalWriterFindsEachSignal checks that signalWriter finds the
// exit status of each signal up to 64, the largest signal number on Linux.
func TestFeatureSignalWriterFindsEachSignal(t *testing.T) {
	for n := 1; n <= 64; n++ {
		status := "signal: " + syscall.Signal(n).String()
		w := &signalWriter{}
		if _, err := w.Write([]byte(status + "\nFAIL\tprobe\t0.003s\n")); err != nil {
			t.Fatalf("Write() for signal %d = %v, want nil", n, err)
		}
		if got := w.signaled(); got != status {
			t.Errorf("signaled() for signal %d = %q, want %q", n, got, status)
		}
	}
}

// TestFeatureSignalWriterBoundsItsMemory checks that the kept bytes do not
// grow with the length of a line.
func TestFeatureSignalWriterBoundsItsMemory(t *testing.T) {
	w := &signalWriter{}
	chunk := []byte(strings.Repeat("y", 1000))
	for range 100 {
		if _, err := w.Write(chunk); err != nil {
			t.Fatalf("Write() = %v, want nil", err)
		}
	}
	if len(w.tail) > signalKeep || len(w.head) > len(failLine) {
		t.Errorf("kept %d head and %d tail bytes, want at most %d and %d",
			len(w.head), len(w.tail), len(failLine), signalKeep)
	}
}
