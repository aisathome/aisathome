// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// userDir matches a home folder's owner in a path, with the separator after it: C:\Users\<name>\,
// /home/<name>/, /Users/<name>/. The name may hold spaces or quotes ("Alice Smith", "O'Connor"), so it
// runs to the next separator, not to the next space.
var userDir = regexp.MustCompile(`(?i)\b(Users|home|Documents and Settings)([\\/])[^\\/\r\n]+([\\/]|$)`)

// scrubPaths makes one line of engine output fit for the public log: home folders' owners become
// <user>, absolute paths are cut to their last element (basePaths), and then every word that still
// holds a path separator keeps only its last element, so that a relative path or the rest of a path
// split at a space names no folder.
func scrubPaths(l string) string {
	l = basePaths(userDir.ReplaceAllString(l, "$1$2<user>$3"))
	f := strings.Fields(l)
	for i, w := range f {
		rest := strings.TrimPrefix(strings.TrimPrefix(w, `...\`), ".../") // basePaths' own mark stays
		if j := strings.LastIndexAny(rest, `\/`); j >= 0 && j < len(rest)-1 {
			f[i] = rest[j+1:]
		}
	}
	return strings.Join(f, " ")
}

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
	} else if cut {
		// one line longer than the limit: its start is cut inside a word, which may be part of a path
		// (a user name), so the first word goes too
		if i := strings.IndexAny(lines[0], " \t"); i >= 0 {
			lines[0] = lines[0][i+1:]
		} else {
			lines = nil
		}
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
			out = append(out, scrubPaths(l))
		}
	}
	return strings.Join(out, "\n")
}
