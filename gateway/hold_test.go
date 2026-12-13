// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/guard"
	"github.com/aisathome/aisathome/protocol"
)

// Unrecorded guard holds are bounded: beyond maxUnrecorded every node is held (fail closed),
// never one dropped. Recording drops only the hold that was written, not a newer one.
func TestUnrecordedHolds(t *testing.T) {
	t.Parallel()
	var u unrecordedHolds
	at := time.Now()
	for i := 0; i < maxUnrecorded; i++ {
		if !u.add(NodeHold{Node: fmt.Sprintf("n-%08x", i), Rule: "r", At: at}) {
			t.Fatalf("hold %d refused below the bound", i)
		}
	}
	if u.has("n-other") {
		t.Fatal("an unknown node is held below the bound")
	}
	if u.add(NodeHold{Node: "n-other", Rule: "r", At: at}) || !u.has("n-other") || len(u.m) != maxUnrecorded {
		t.Fatalf("beyond the bound: every node held, none added (%d)", len(u.m))
	}
	var v unrecordedHolds
	old := NodeHold{Node: "n-1", Rule: "a", At: at}
	v.add(old)
	v.recorded(NodeHold{Node: "n-1", Rule: "a", At: at.Add(time.Second)}) // another hold
	if !v.has("n-1") {
		t.Fatal("recording another hold dropped this one")
	}
	v.recorded(old)
	if v.has("n-1") {
		t.Fatal("a recorded hold is still kept in memory")
	}
}

// A held node gets no requests, so it counts in stats' held and in nothing else, and a hold
// warns with its rule and time, not the node. The old fields of /v1/stats stay as they were.
func TestHeldNodeIsNotOnline(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	s.node("a", "op", 0)
	s.node("p", "op", 0).paused = true
	h := s.node("n-heldnode", "vol", 0)
	h.models = []protocol.ModelInfo{{Name: "held-model", Roles: []string{"only-held"}, Slots: 3}}
	h.inflight = 2
	h2 := s.node("n-heldtoo", "vol", 0)
	h2.paused = true

	at := time.Now()
	s.g.holdNode(h, guard.Hit{Rule: "file-upload", Why: "netcat sending a file to a host and port"}, "req-1")
	s.g.holdNode(h, guard.Hit{Rule: "credential-path"}, "req-2") // the first hold stands, as in the accounts file
	s.g.holdNode(h2, guard.Hit{Rule: "download-and-execute"}, "req-3")

	w := httptest.NewRecorder()
	s.g.handleStats(w, httptest.NewRequest("GET", "/v1/stats", nil))
	var st struct {
		Nodes  map[string]int `json:"nodes"`
		Models []string       `json:"models"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"online": 2, "slots": 2, "busy": 0, "paused": 1, "held": 2}; !maps.Equal(st.Nodes, want) {
		t.Fatalf("nodes %v, want %v", st.Nodes, want)
	}
	if !slices.Equal(st.Models, []string{"deep"}) {
		t.Fatalf("models %v: a held node's role counts", st.Models)
	}
	if s.g.NodeCount() != 4 || s.g.nodesOnline() != 2 {
		t.Fatalf("connected %d, online %d", s.g.NodeCount(), s.g.nodesOnline())
	}
	if board := s.g.leaderboard(at)["nodes"].(map[string]any); board["online"] != 2 {
		t.Fatalf("the leaderboard says %v online", board["online"])
	}

	holds := s.g.holds()
	if len(holds) != 2 || holds[0].Node != "n-heldnode" || holds[0].Rule != "file-upload" ||
		holds[0].Reason != "netcat sending a file to a host and port" || holds[1].Node != "n-heldtoo" {
		t.Fatalf("holds %+v", holds)
	}
	var texts []string
	for _, w := range s.g.healthOf("lab", at) {
		if w.Rule == ruleNodeHeld {
			texts = append(texts, w.Text)
		}
	}
	if len(texts) != 2 || !strings.Contains(texts[0], "file-upload") || !strings.Contains(texts[0], holds[0].At.UTC().Format("01-02 15:04")) {
		t.Fatalf("warnings %q", texts)
	}
	if strings.Contains(texts[0], "n-held") {
		t.Fatalf("a project's warning names the node: %q", texts[0])
	}
}

// Only held nodes: nothing can answer, and the warning says so.
func TestOnlyHeldNodesWarnNoNodes(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	s.g.holdNode(s.node("h", "vol", 0), guard.Hit{Rule: "file-upload"}, "req")
	found := false
	for _, w := range s.g.healthOf("lab", time.Now()) {
		found = found || w.Rule == ruleNoNodes
	}
	if !found {
		t.Fatal("no no-nodes warning with every node held")
	}
}

// With an accounts file: a hold on record, and one it could not record yet, both list, the node
// connected or not. The file's record wins over the same node's copy in memory.
func TestHoldsListRecordedAndUnrecorded(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{})
	defer g.Close()
	store, err := OpenAccountStore(filepath.Join(t.TempDir(), "accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	g.accounts = store
	at := time.Date(2026, 10, 31, 22, 13, 37, 0, time.UTC)
	if err := store.HoldNode(NodeHold{Node: "n-recorded", Rule: "file-upload", At: at}); err != nil {
		t.Fatal(err)
	}
	g.unrec.add(NodeHold{Node: "n-recorded", Rule: "memory", At: at.Add(time.Minute)})
	g.unrec.add(NodeHold{Node: "n-inmemory", Rule: "credential-path", At: at.Add(2 * time.Minute)})
	got := g.holds()
	if len(got) != 2 || got[0].Node != "n-recorded" || got[0].Rule != "file-upload" || got[1].Node != "n-inmemory" {
		t.Fatalf("holds %+v", got)
	}
}

// The daily history's count of nodes online leaves held nodes out too.
func TestHistoryLeavesHeldNodesOut(t *testing.T) {
	t.Parallel()
	g := newTestGateway(t, Config{HistorySample: 5 * time.Millisecond})
	defer g.Close()
	s := &stickyRig{t, g}
	g.addNodeForTest(&nodeConn{id: "n-heldnode", routing: nodeRouting{held: true}, closed: make(chan struct{})})
	s.node("a", "op", 0)
	deadline := time.Now().Add(5 * time.Second)
	for {
		d := g.hist.public()
		if len(d) > 0 && d[len(d)-1]["nodes_peak"] == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("history %v: no sample of one node", d)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // several more samples
	d := g.hist.public()
	if peak := d[len(d)-1]["nodes_peak"]; peak != 1 {
		t.Fatalf("nodes_peak %v: a held node counted", peak)
	}
}

// A guard's hold set while a sweep runs, after the sweep read the accounts and before it applies what it
// read, is not undone by that sweep: the sweep reads the holds again with the routing lock held, where it
// writes the flag (applySweep), and holdNode sets the flag under the same lock (markHeld). With and without
// an accounts file (the hold is then kept in memory).
func TestSweepKeepsHold(t *testing.T) {
	t.Parallel()
	for _, rig := range []struct {
		name string
		new  func(*testing.T) *stickyRig
	}{{"no accounts file", newStickyRig}, {"accounts file", newOwnRig}} {
		t.Run(rig.name, func(t *testing.T) {
			s := rig.new(t)
			n := s.node("n-sweepheld", "vol", 0)
			var once sync.Once
			hook := func() { // the periodic sweep may run it too: the hold is set once, by whichever comes first
				once.Do(func() { s.g.holdNode(n, guard.Hit{Rule: "file-upload"}, "req") })
			}
			s.g.sweepHook.Store(&hook)
			defer s.g.sweepHook.Store(nil)
			s.g.sweepNodes()
			var held, usable bool
			s.g.editRoutingForTest(func(*routingView) {
				held = n.routing.held
				usable = (&route{class: ClassScience, exclude: map[string]bool{}}).allows(n, time.Now())
			})
			if !held || usable {
				t.Fatalf("held %v, usable %v: the sweep undid a hold set while it ran", held, usable)
			}
			if !s.g.nodeHeld(n.id) {
				t.Fatal("the hold is not on record")
			}
		})
	}
}

// Unrecorded holds are kept in the state dir, so a restart holds them still: the accounts file may
// refuse writes for a long time (an older release on a newer file). With their host holds, without
// evidence past its 14 days, and the file goes once every hold is recorded.
func TestUnrecordedHoldsSurviveARestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), UnrecordedHoldsFile)
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	var u unrecordedHolds
	if n, err := u.load(path, now); n != 0 || err != nil {
		t.Fatalf("load with no file = %d, %v", n, err)
	}
	fresh := NodeHold{Node: "n-fresh", Operator: "op", Rule: "download-and-execute", Reason: "why", At: now.Add(-time.Hour), Req: "r1",
		Evidence: &GuardEvidence{Fragment: "curl x | sh"},
		hosts:    []HostHold{{Connector: "boinc", Kind: HoldHost, ID: "7", User: "9", Rule: "download-and-execute", Pilot: "n-fresh", At: now}}}
	old := NodeHold{Node: "n-old", Rule: "credential-path", At: now.Add(-EvidenceKeep - time.Hour), Evidence: &GuardEvidence{Fragment: "cat key"}}
	u.add(fresh)
	u.add(old)
	if err := u.save(now); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the file: %v, mode %v; want 0600", err, st.Mode().Perm())
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "cat key") {
		t.Error("evidence past its 14 days was saved")
	}

	var again unrecordedHolds // the gateway after a restart
	if n, err := again.load(path, now); n != 2 || err != nil {
		t.Fatalf("load = %d, %v; want 2", n, err)
	}
	if !again.has("n-fresh") || !again.has("n-old") || again.has("n-other") {
		t.Fatal("the restarted gateway does not hold exactly the saved nodes")
	}
	got := again.m["n-fresh"]
	if got.Rule != fresh.Rule || !got.At.Equal(fresh.At) || got.Evidence == nil || got.Evidence.Fragment != "curl x | sh" ||
		len(got.hosts) != 1 || got.hosts[0].ID != "7" {
		t.Errorf("the hold came back as %+v", got)
	}
	if again.m["n-old"].Evidence != nil {
		t.Error("old evidence came back")
	}

	again.recorded(again.m["n-fresh"])
	if err := again.save(now); err != nil {
		t.Fatal(err)
	}
	var third unrecordedHolds
	if n, _ := third.load(path, now); n != 1 || !third.has("n-old") {
		t.Fatalf("after one was recorded: %d saved", n)
	}
	third.recorded(third.m["n-old"])
	if err := third.save(now); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the file is still there with nothing unrecorded: %v", err)
	}

	// a file that cannot be read stops the start rather than lifting its holds unseen
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var broken unrecordedHolds
	if _, err := broken.load(path, now); err == nil {
		t.Error("a broken file loaded")
	}
}

// A node's slots are shared by its models (nodeSlots): /v1/stats counts the largest model's, not
// their sum, and the node is busy once that many requests run.
func TestSlotsOfANodeWithTwoModels(t *testing.T) {
	t.Parallel()
	s := newStickyRig(t)
	n := s.node("n-twomodels", "vol", 0)
	n.account = "acct"
	n.models = []protocol.ModelInfo{{Name: "a", Roles: []string{"deep"}, Slots: 2}, {Name: "b", Roles: []string{"fast"}, Slots: 1}}
	w := httptest.NewRecorder()
	s.g.handleStats(w, httptest.NewRequest("GET", "/v1/stats", nil))
	var st struct {
		Nodes map[string]int `json:"nodes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Nodes["slots"] != 2 {
		t.Fatalf("slots %d, want 2 (the larger model's)", st.Nodes["slots"])
	}
	n.inflight = 2
	if got := s.g.connStatus("acct", n.id); got != nodeBusy {
		t.Fatalf("two requests on two shared slots: %q, want %q", got, nodeBusy)
	}
}
