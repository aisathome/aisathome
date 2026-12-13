// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The replay reads past a damaged line: one longer than maxUsageLine or not JSON is skipped and
// counted, and the records after it still count (it used to stop at a long line, without a word).
func TestReplayUsageGoesPastDamage(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "usage.jsonl")
	rec := func(id string) string { return `{"req_id":"` + id + `","outcome":"ok"}` + "\n" }
	body := rec("r1") + strings.Repeat("x", maxUsageLine+10) + "\n" + rec("r2") + "{not json\n\n" + rec("r3") +
		`{"req_id":"r4"}` // the last line, without its newline
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	var got []string
	replayUsage(path, slog.New(slog.NewTextHandler(&logs, nil)), func(r usageRecord) { got = append(got, r.ReqID) })
	if !slices.Equal(got, []string{"r1", "r2", "r3", "r4"}) {
		t.Fatalf("replayed %v", got)
	}
	if !strings.Contains(logs.String(), "lines=2") {
		t.Fatalf("the skipped lines are not logged: %s", logs.String())
	}
	replayUsage(filepath.Join(t.TempDir(), "none"), slog.New(slog.NewTextHandler(&logs, nil)), func(usageRecord) { t.Fatal("a record from no file") })
}
