// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aisathome/aisathome/protocol"
)

// /v1/stats `model_slots`: per role, the slots and busy of the nodes that serve it, so a runner
// whose tasks name a second model can see that model's free node behind a full default one. A
// node's slots for a role are its largest model's that serves it; busy is capped at them; a held
// node counts in none; the old `nodes` stays a map of numbers.
func TestStatsModelSlots(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	for _, id := range []string{"a1", "a2", "a3"} {
		n := s.node(id, "op", 0)
		n.models = []protocol.ModelInfo{{Name: "qwen", Roles: []string{"agent", "deep"}, Slots: 2}}
		n.inflight = 2
	}
	m := s.node("muse", "vol", 0)
	m.models = []protocol.ModelInfo{{Name: "muse-1", Roles: []string{"agent-muse"}, Slots: 1}}
	two := s.node("two", "vol", 0) // two models sharing the node's slots
	two.models = []protocol.ModelInfo{{Name: "x", Roles: []string{"deep"}, Slots: 3}, {Name: "y", Roles: []string{"agent-muse"}, Slots: 1}}
	two.inflight = 2
	big := s.node("big", "vol", 0) // two models with the same role: the larger count, not their sum
	big.models = []protocol.ModelInfo{{Name: "p", Roles: []string{"deep"}, Slots: 1}, {Name: "q", Roles: []string{"deep"}, Slots: 2}}
	h := s.node("held", "vol", 0)
	h.models = []protocol.ModelInfo{{Name: "muse-1", Roles: []string{"agent-muse"}, Slots: 4}}
	h.routing.held = true

	w := httptest.NewRecorder()
	s.g.handleStats(w, httptest.NewRequest("GET", "/v1/stats", nil))
	var st struct {
		Nodes      map[string]int       `json:"nodes"`
		ModelSlots map[string]roleSlots `json:"model_slots"`
		NodeRoles  []nodeRoleSet        `json:"node_roles"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Nodes["slots"] != 12 || st.Nodes["busy"] != 8 {
		t.Fatalf("nodes %v", st.Nodes)
	}
	want := map[string]roleSlots{"agent": {6, 6}, "deep": {11, 8}, "agent-muse": {2, 1}}
	if !maps.Equal(st.ModelSlots, want) {
		t.Fatalf("model_slots %v, want %v", st.ModelSlots, want)
	}
	// node_roles: the same nodes grouped by their roles and slots and requests in flight (held left
	// out; sorted by paused, in flight, then roles), so a runner can
	// count a pool of roles by distinct slots: agent+deep is 6+3+2 = 11, not 6+11 (or the 12 of all nodes).
	sets := []nodeRoleSet{
		{Roles: map[string]int{"agent-muse": 1}, Nodes: 1},
		{Roles: map[string]int{"deep": 2}, Nodes: 1},
		{Roles: map[string]int{"agent": 2, "deep": 2}, Nodes: 3, Busy: 6},
		{Roles: map[string]int{"agent-muse": 1, "deep": 3}, Nodes: 1, Busy: 2},
	}
	if !slices.EqualFunc(st.NodeRoles, sets, func(a, b nodeRoleSet) bool {
		return maps.Equal(a.Roles, b.Roles) && a.Nodes == b.Nodes && a.Busy == b.Busy && a.Paused == b.Paused
	}) {
		t.Fatalf("node_roles %+v, want %+v", st.NodeRoles, sets)
	}
}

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
