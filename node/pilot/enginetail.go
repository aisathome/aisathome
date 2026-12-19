// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"strings"
	"sync"
	"unicode"
)

// Engine output kept for the pilot's log: the last engineTailLines lines, at most engineTailBytes.
// BOINC uploads the pilot's stderr and shows it on the public result page, where the 64 KiB the
// client keeps of it must still hold the rest of the run.
const (
	engineTailBytes = 2048
	engineTailLines = 20
)

// engineTail keeps the end of the engine's output (its stdout and stderr, as engine.log gets it)
// since the last take. engine.log stays in the task's slot folder, which the client deletes when
// the task ends, so an engine that fails at every start ("exit status 1") leaves nothing to read
// once the task is reported; the pilot logs the tail instead (engineExited).
type engineTail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *engineTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	// Keep twice the limit, so that take can cut at a line start within it.
	if over := len(t.buf) - 2*engineTailBytes; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

// take returns the kept output's last lines, fit for the public log, and starts over: whole lines
// only (a first line cut by the limit is left out), control characters dropped, and each absolute
// path cut to its last element (basePaths: the engine names its DLLs, the model and its socket by
// full path, which on Windows holds the volunteer's user name). "" when nothing was written.
func (t *engineTail) take() string {
	t.mu.Lock()
	b := t.buf
	t.buf = nil
	t.mu.Unlock()
	b = bytes.TrimRight(b, "\r\n")
	cut := false
	if len(b) > engineTailBytes {
		b, cut = b[len(b)-engineTailBytes:], true
	}
	lines := strings.Split(string(b), "\n")
	if cut && len(lines) > 1 {
		lines = lines[1:]
	}
	if len(lines) > engineTailLines {
		lines = lines[len(lines)-engineTailLines:]
	}
	out := lines[:0]
	for _, l := range lines {
		l = strings.Map(func(r rune) rune {
			if r == '\t' || !unicode.IsControl(r) {
				return r
			}
			return -1
		}, l)
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, basePaths(l))
		}
	}
	return strings.Join(out, "\n")
}
