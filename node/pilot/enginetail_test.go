// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"fmt"
	"strings"
	"testing"
)

// take keeps whole lines within the limits, cuts paths and drops control characters, and starts
// over each time.
func TestEngineTail(t *testing.T) {
	var tl engineTail
	if got := tl.take(); got != "" {
		t.Fatalf("empty tail %q", got)
	}
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&tl, "line %03d of /home/someone/boinc/slots/0/engine.log\r\n", i)
	}
	tl.Write([]byte("\x1b[31mlast\x1b[0m\n"))
	got := strings.Split(tl.take(), "\n")
	if len(got) != engineTailLines {
		t.Fatalf("%d lines, want %d: %q", len(got), engineTailLines, got)
	}
	if got[0] != "line 481 of .../engine.log" {
		t.Errorf("first line %q, want line 481", got[0])
	}
	if got[len(got)-1] != "[31mlast[0m" {
		t.Errorf("last line %q", got[len(got)-1])
	}
	for _, l := range got {
		if strings.Contains(l, "someone") || strings.ContainsAny(l, "\r\x1b") {
			t.Errorf("line %q keeps a folder or a control character", l)
		}
	}
	if s := tl.take(); s != "" {
		t.Errorf("take did not start over: %q", s)
	}
	// One line longer than the limit: its cut start is left out, nothing else is there.
	tl.Write([]byte(strings.Repeat("x", 3*engineTailBytes) + "\nend\n"))
	if s := tl.take(); s != "end" {
		t.Errorf("after a long line %q", s)
	}
	if n := len(tl.buf); n != 0 {
		t.Errorf("buffer holds %d bytes after take", n)
	}
}

// A home folder's owner never reaches the public log, whatever its name holds, nor does a path cut
// at a space or by the limit.
func TestEngineTailUserNames(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, leak string }{
		{`load_backend: loaded CUDA backend from C:\Users\O'Connor\AppData\Local\boinc\ggml-cuda.dll`, "Connor"},
		{`error: failed to open /home/Alice Smith/boinc/slots/3/model.gguf`, "Alice"},
		{`error: failed to open /home/Alice Smith/boinc/slots/3/model.gguf`, "Smith"},
		{`opening C:\Users\Bob Jones\BOINC\slots\2\engine.sock failed`, "Jones"},
		{`model: /Users/carol/Library/boinc/model.gguf`, "carol"},
		{`relative path Smith\boinc\slots\x.dll`, "boinc"},
	} {
		var tl engineTail
		_, _ = tl.Write([]byte(c.in + "\n"))
		if got := tl.take(); strings.Contains(got, c.leak) {
			t.Errorf("%q kept %q: %q", c.in, c.leak, got)
		}
	}
	// one line over the limit, cut inside a user name: the cut word goes
	var tl engineTail
	_, _ = tl.Write([]byte(strings.Repeat("x", engineTailBytes) + "ice Smith\\boinc\\ggml.dll not found\n"))
	tl.buf = []byte("Alice Smith\\boinc\\ggml.dll not found " + strings.Repeat("y", engineTailBytes))
	if got := tl.take(); strings.Contains(got, "Alice") || strings.Contains(got, "boinc") {
		t.Errorf("a cut line kept a path: %q", got)
	}
}
