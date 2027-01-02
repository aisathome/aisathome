// SPDX-License-Identifier: Apache-2.0
package failures

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The counts are per UTC day, node and model; they survive a save and a load, old days go, and a day
// holds at most maxRows rows (the rest under "(other)").
func TestFailureCountsKeepAndBound(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 28, 23, 59, 0, 0, time.UTC)
	f := New()
	f.path = filepath.Join(dir, File)
	f.Now = func() time.Time { return now } // Save prunes by this clock, not the real one
	f.Add("n-a", "qwen3.8-27b-q3", 81920, now, "ok", "bad_tool_calls")
	f.Add("n-a", "qwen3.8-27b-q3", 81920, now, "failed:context_length_exceeded")
	f.Add("n-a", "qwen3.8-27b-q3", 81920, now.Add(2*time.Minute), "ok") // the next UTC day
	f.Add("n-old", "qwen3.8-27b", 196608, now.AddDate(0, 0, -keepDays-1), "ok")
	for i := 0; i < maxRows+5; i++ {
		f.Add(fmt.Sprintf("n-%04d", i), "qwen3.8-27b", 196608, now, "ok")
	}
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	g := New()
	g.Load(f.path, slog.New(slog.NewTextHandler(io.Discard, nil)), now)
	days := g.Snapshot()
	if len(days) != 2 || days[0].Day != "2026-11-28" || days[1].Day != "2026-11-29" {
		t.Fatalf("days %+v", days)
	}
	var a, other *Row
	for _, r := range days[0].Rows {
		switch r.Node {
		case "n-a":
			a = r
		case otherName:
			other = r
		case "n-old":
			t.Fatal("a day past keepDays was kept")
		}
	}
	if len(days[0].Rows) != maxRows+1 || a == nil || a.Ctx != 81920 || a.Kinds["ok"] != 1 ||
		a.Kinds["bad_tool_calls"] != 1 || a.Kinds["failed:context_length_exceeded"] != 1 {
		t.Fatalf("%d rows, n-a %+v", len(days[0].Rows), a)
	}
	if other == nil || other.Kinds["ok"] != 6 { // n-a took a row before the 1000 others filled the day
		t.Fatalf("other %+v", other)
	}
	f.Add("n-\x1b[2J", strings.Repeat("m", 200)+"\n", 1, now, "ok")
	f.mu.Lock()
	for _, r := range f.days["2026-11-28"] {
		if strings.ContainsAny(r.Node+r.Model, "\x1b\n") || len(r.Model) > 128 {
			t.Fatalf("unprintable or long name kept: %q %q", r.Node, r.Model)
		}
	}
	f.mu.Unlock()
	var nilCounts *Counts // a gateway part that is off
	nilCounts.Add("n", "m", 1, now, "ok")
	if nilCounts.Save() != nil {
		t.Fatal("nil save")
	}
}

// The state file's format does not change: what the counts save, and what they save again after
// loading that file, is testdata/failures.json byte for byte. A new format is a new version, not an
// edit of that file.
func TestFailuresFileFormat(t *testing.T) {
	golden := filepath.Join("testdata", "failures.json")
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	// Days far ahead: a save drops the days more than keepDays before today.
	day := time.Date(2099, 1, 2, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	f := New()
	f.path = filepath.Join(dir, "a.json")
	f.Add("n-b", "qwen3.8-27b", 196608, day, "ok", "ok", "bad_tool_calls")
	f.Add("n-a", "qwen3.8-27b-q3", 81920, day, "length_context", "failed:context_length_exceeded")
	f.Add("n-a", "qwen3.8-27b-q3", 81920, day.AddDate(0, 0, -1), "redone")
	f.Add("-", "(unknown)", 0, day, "refused:too_long")
	f.Add("n-\x1b[2J", "m\n", 0, day, "cancelled")
	if err := f.Save(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(f.path); string(got) != string(want) {
		t.Fatalf("saved\n%s\nwant\n%s", got, want)
	}

	g := New()
	g.Load(golden, slog.New(slog.NewTextHandler(io.Discard, nil)), day)
	g.path = filepath.Join(dir, "b.json")
	g.dirty = true
	if err := g.Save(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(g.path); string(got) != string(want) {
		t.Fatalf("saved after a load\n%s\nwant\n%s", got, want)
	}
}
