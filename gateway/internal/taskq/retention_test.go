// Compaction of finished tasks (tasks.go, Retention): what a compacted task keeps, in memory and on
// disk, and the bounds of one compaction pass. That the public views do not change is tested in
// package gateway, which builds them.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

const typedID = "t9-p2m-aaaaaa-s1-h02"

func newRetentionRig(t *testing.T, dir string) *rig {
	t.Helper()
	r := newRig(t, dir)
	r.now = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	return r
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

// typedNew is a task with the typed fields and a private spec.
func typedNew() *NewTask {
	return &NewTask{ID: typedID, Kind: "p2m-v7", Title: "secret title", CreatedBy: "owner",
		Role: "hole", Parent: "t9-p2m-aaaaaa-s1", Needs: []string{"t9-p2m-aaaaaa-s1-h01"}, HoleID: "h-0123456789ab",
		Labels: map[string]string{"trial": "t9", "leaf": "p2m-aaaaaa", "outline": "1", "hole": "2"},
		Spec:   mustJSON(map[string]any{"prompt": "secret prompt " + strings.Repeat("x", 4000), "path": "/srv/runner/x"})}
}

// legacyNew is a task from before the typed fields, whose spec gives its public place among private
// fields.
func legacyNew() *NewTask {
	return &NewTask{ID: "t5-F01-h02", Kind: KindOther, Title: "secret title", CreatedBy: "owner",
		Spec: mustJSON(map[string]any{"trial": "t5", "leaf": "F01", "group": "open",
			"theorem": "CodedSorting.proposition_7_1_transpose", "selection": "2026-11-13", "scaffold": "v5",
			"caps": map[string]any{"steps": 90}, "private_note": "runner path /srv/runner/x",
			"v5": map[string]any{"role": "hole", "gen": 1, "index": 1}})}
}

func retentionResult() *TaskResult {
	passed, cached := true, int64(800)
	return &TaskResult{Outcome: "proved", ChecksPassed: &passed, Steps: 12, PromptTokens: 1000, CachedTokens: &cached,
		CompletionTokens: 100, ModelMin: 3.5, AwakeMin: 9, Score: json.RawMessage(`{"leaf":"p2m-aaaaaa","provenance":"kept"}`),
		RawRef: "raw/t9"}
}

// retentionTasks makes three finished tasks of prove2me: the typed one done, the legacy one failed
// and t9-C cancelled.
func (r *rig) retentionTasks() {
	r.t.Helper()
	for _, n := range []*NewTask{typedNew(), legacyNew(),
		{ID: "t9-C", Kind: "p2m-v7", CreatedBy: "owner", Role: "outline", Spec: json.RawMessage(`{"x":1}`)}} {
		if _, _, err := r.s.Create("prove2me", n); err != nil {
			r.t.Fatal(err)
		}
	}
	r.advance(time.Minute)
	lease := r.claim("prove2me", "runner-host-7", typedID, 600)
	r.s.NoteNode("prove2me", typedID, "trusted")
	r.s.NoteLive("prove2me", typedID, protocol.Usage{PromptTokens: 10, CompletionTokens: 5}, r.now,
		Call{At: r.now, Ms: 900, Model: "m"}) // call history, which compaction drops
	r.advance(time.Minute)
	if _, err := r.s.Complete("prove2me", typedID, "runner-host-7", lease, retentionResult(), ""); err != nil {
		r.t.Fatal(err)
	}
	r.advance(time.Minute) // distinct ends: the queue view orders finished tasks by them
	lease = r.claim("prove2me", "runner-host-7", "t5-F01-h02", 600)
	if _, err := r.s.Fail("prove2me", "t5-F01-h02", "runner-host-7", lease, "secret failure", false); err != nil {
		r.t.Fatal(err)
	}
	r.advance(time.Minute)
	if _, err := r.s.Cancel("prove2me", "t9-C", "secret cancel", ""); err != nil {
		r.t.Fatal(err)
	}
}

// A finished task is compacted once it ended DefaultCompactDays ago: its spec, events, lease and
// error go; its public fields, result, updated_at and export mark stay; a task from before the typed
// fields keeps only the public part of its spec; its file loses every private field; a repeated
// create is still recognised by the spec's hash; and the compacted task reads back the same after a
// restart, without being compacted again.
func TestCompaction(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := newRetentionRig(t, dir)
	r.retentionTasks()
	ended := r.now
	before := r.s.Get("prove2me", typedID)
	if before.Live == nil {
		t.Fatal("the fixture's done task has no live calls to compact away")
	}
	file := filepath.Join(dir, "tasks-prove2me", typedID+".json")
	fileBefore, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// an export mark stays, and gates nothing
	if _, err := r.s.Exported("prove2me", "t9-C", r.s.Get("prove2me", "t9-C").UpdatedAt); err != nil {
		t.Fatalf("exported: %v", err)
	}

	r.now = before.UpdatedAt.Add(DefaultCompactDays*24*time.Hour - time.Minute)
	if got := r.s.Get("prove2me", typedID); got.CompactedAt != nil || got.Spec == nil || len(got.Events) == 0 {
		t.Fatalf("compacted too early: %+v", got)
	}
	r.now = ended.Add(DefaultCompactDays*24*time.Hour + time.Minute) // the next call compacts

	check := func(s *Store, when string) {
		t.Helper()
		got := s.Get("prove2me", typedID)
		if got.CompactedAt == nil || got.Spec != nil || got.Events != nil || got.Lease != nil || got.Live != nil || got.SpecSHA256 == "" {
			t.Fatalf("%s: not compacted: %+v", when, got)
		}
		gr, _ := json.Marshal(got.Result)
		br, _ := json.Marshal(before.Result)
		if string(gr) != string(br) || !strings.Contains(string(gr), "provenance") || !got.UpdatedAt.Equal(before.UpdatedAt) ||
			got.Title != before.Title || got.CreatedBy != before.CreatedBy || got.StartedAt == nil {
			t.Fatalf("%s: lost the result or a kept field: %s / %+v", when, gr, got)
		}
		for id, want := range map[string]string{"t5-F01-h02": TaskFailed, "t9-C": TaskCancelled} {
			got := s.Get("prove2me", id)
			if got.State != want || got.CompactedAt == nil || got.Error != "" || got.Events != nil {
				t.Fatalf("%s: %s not compacted: %+v", when, id, got)
			}
		}
		if c := s.Get("prove2me", "t9-C"); c.ExportedAt == nil {
			t.Fatalf("%s: the export mark went", when)
		}
		// the older task keeps the public part of its spec only
		if l := s.Get("prove2me", "t5-F01-h02"); strings.Contains(string(l.Spec), "private_note") || strings.Contains(string(l.Spec), "selection") ||
			!strings.Contains(string(l.Spec), "CodedSorting") {
			t.Fatalf("%s: the older task's spec: %s", when, l.Spec)
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, gone := range []string{"secret prompt", "/srv/runner", `"events"`, `"lease"`, "runner-host-7"} {
			if strings.Contains(string(raw), gone) {
				t.Fatalf("%s: the file still has %q: %s", when, gone, raw)
			}
		}
		if len(raw) >= len(fileBefore)/2 {
			t.Fatalf("%s: the file is %d bytes, was %d", when, len(raw), len(fileBefore))
		}
		// a repeated create is still the same task; other content is still a conflict
		for _, n := range []*NewTask{typedNew(), legacyNew()} {
			if _, created, err := s.Create("prove2me", n); err != nil || created {
				t.Fatalf("%s: repeated create of %s: created %v, %v", when, n.ID, created, err)
			}
		}
		other := typedNew()
		other.Spec = json.RawMessage(`{"prompt":"another"}`)
		if _, _, err := s.Create("prove2me", other); code(err) != http.StatusConflict {
			t.Fatalf("%s: create with another spec: %v", when, err)
		}
	}
	check(r.s, "compacted")
	at := *r.s.Get("prove2me", typedID).CompactedAt

	// a restart reads the compacted tasks back as they were, and does not compact them again
	r.advance(time.Hour)
	s2 := r.store()
	check(s2, "after a restart")
	if got := s2.Get("prove2me", typedID); !got.CompactedAt.Equal(at) {
		t.Fatalf("compacted again at %s (first at %s)", got.CompactedAt, at)
	}
}

// compacted is the number of a project's tasks in memory that are compacted, without opening the
// queue (which would compact more).
func compacted(s *Store, project string) (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tk := range s.byPr[project].byID {
		if tk.CompactedAt != nil {
			n++
		}
	}
	return n
}

// pass opens a project's queue once: one compaction pass.
func pass(t *testing.T, s *Store, project string) {
	t.Helper()
	opened(t, s, project)
}

// Finished tasks not yet compacted are bounded in bytes: beyond maxFull the oldest are compacted
// early. One pass compacts at most MaxCompactPerPass tasks; the next goes on. An open task is never
// compacted.
func TestCompactionBounds(t *testing.T) {
	t.Parallel()
	r := newRetentionRig(t, "")
	n := MaxCompactPerPass + 50
	pad := json.RawMessage(`{"pad":"` + strings.Repeat("x", 1000) + `"}`)
	for i := range n {
		id := fmt.Sprintf("t9-%04d", i)
		if _, _, err := r.s.Create("prove2me", &NewTask{ID: id, Kind: "p2m-v7", CreatedBy: "owner", Spec: pad}); err != nil {
			t.Fatal(err)
		}
		r.advance(time.Second)
		if _, err := r.s.Cancel("prove2me", id, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := r.s.Create("prove2me", &NewTask{ID: "t9-open", Kind: "p2m-v7", CreatedBy: "owner", Spec: pad}); err != nil {
		t.Fatal(err)
	}
	if c := compacted(r.s, "prove2me"); c != 0 {
		t.Fatalf("%d compacted while young and small", c)
	}
	// bytes: allow about 10 full tasks; the oldest go first, in passes of MaxCompactPerPass
	size := r.s.Get("prove2me", "t9-0000").Size()
	r.s.mu.Lock()
	r.s.maxFull = 10 * size
	r.s.mu.Unlock()
	pass(t, r.s, "prove2me")
	if c := compacted(r.s, "prove2me"); c != MaxCompactPerPass {
		t.Fatalf("first pass compacted %d, want %d", c, MaxCompactPerPass)
	}
	pass(t, r.s, "prove2me")
	if c := compacted(r.s, "prove2me"); c < n-10 || c >= n {
		t.Fatalf("after the second pass %d compacted, want the oldest %d to %d", c, n-10, n-1)
	}
	if r.s.Get("prove2me", "t9-0000").CompactedAt == nil || r.s.Get("prove2me", fmt.Sprintf("t9-%04d", n-1)).CompactedAt != nil {
		t.Fatal("not the oldest first")
	}
	// age: everything finished; the open task stays whole
	r.advance(31 * 24 * time.Hour)
	pass(t, r.s, "prove2me")
	if c := compacted(r.s, "prove2me"); c != n {
		t.Fatalf("after 31 days %d compacted, want %d", c, n)
	}
	if got := r.s.Get("prove2me", "t9-open"); got.CompactedAt != nil || got.Spec == nil || got.State != TaskQueued {
		t.Fatalf("an open task was compacted: %+v", got)
	}
}
