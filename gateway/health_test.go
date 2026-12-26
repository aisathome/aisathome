// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"io"
	"log/slog"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/heartbeat"
)

func rules(ws []healthWarning) []string {
	var out []string
	for _, w := range ws {
		out = append(out, w.Rule)
	}
	return out
}

func stored(st *runnerStatus, received time.Time) *storedStatus {
	return &storedStatus{Project: "lab", ReceivedAt: received, Status: st}
}

func tp(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

// Recorded case: trial 2's T2-NEW-1.a-A (from the project's internal records),
// replayed by the runner's reporter (tools/status_report.py --replay ... --at ...):
//   - 18:10 UTC, step 10: 2.38 min per step against the NEW median 0.344 (8 attempts): slow;
//     23.8 of 120 budget minutes: no budget warning yet;
//   - 19:31, step 26: 104.8 of 120 minutes (87%) with 26 of 80 steps: budget, and still slow;
//   - 19:44:30: no session event since 19:33:55 (the runner was down): stalled.
func TestHealthT2New1Recorded(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file      string
		want, not []string
	}{
		{"status-t2-new-1-1810.json", []string{ruleSlow}, []string{ruleBudget, ruleStalled}},
		{"status-t2-new-1-1931.json", []string{ruleSlow, ruleBudget}, []string{ruleStalled}},
		{"status-t2-new-1-1944.json", []string{ruleStalled, ruleBudget}, nil},
	} {
		st := loadStatusFixture(t, c.file)
		got := rules(health(stored(st, st.GeneratedAt), 1, st.GeneratedAt))
		for _, r := range c.want {
			if !slices.Contains(got, r) {
				t.Errorf("%s: %s did not fire: %v", c.file, r, got)
			}
		}
		for _, r := range c.not {
			if slices.Contains(got, r) {
				t.Errorf("%s: %s fired: %v", c.file, r, got)
			}
		}
	}
}

// Each rule fires on a simulated case and stays quiet just inside its threshold; a warning
// clears when its cause is gone.
func TestHealthRules(t *testing.T) {
	t.Parallel()
	now := *tp("2026-10-24T20:40:00Z")
	base := func() *runnerStatus {
		return &runnerStatus{Schema: 1, GeneratedAt: now, Runner: statusRunner{Service: "active"},
			Baselines: map[string]statusBaseline{"NS": {MinPerStep: 0.5, Attempts: 3}}}
	}
	run := func(a statusAttempt) statusAttempt {
		a.State, a.Attempt, a.TaskType = "running", "T2-NS-2.a-A", "NS"
		return a
	}
	cases := []struct {
		name  string
		rule  string
		fires func(*runnerStatus)
		quiet func(*runnerStatus)
		nodes int
	}{
		{name: "stalled", rule: ruleStalled,
			fires: func(s *runnerStatus) {
				s.Attempts = []statusAttempt{run(statusAttempt{LastActivity: tp("2026-10-24T20:30:00Z")})}
			},
			quiet: func(s *runnerStatus) {
				s.Attempts = []statusAttempt{run(statusAttempt{LastActivity: tp("2026-10-24T20:31:00Z")})}
			}},
		{name: "stalled: an interrupted attempt is not", rule: ruleStalled,
			fires: func(s *runnerStatus) {
				s.Attempts = []statusAttempt{run(statusAttempt{LastActivity: tp("2026-10-24T19:00:00Z")})}
			},
			quiet: func(s *runnerStatus) {
				a := run(statusAttempt{LastActivity: tp("2026-10-24T19:00:00Z")})
				a.State = "interrupted"
				s.Attempts = []statusAttempt{a}
			}},
		{name: "slow", rule: ruleSlow,
			fires: func(s *runnerStatus) { s.Attempts = []statusAttempt{run(statusAttempt{Steps: 10, AwakeMin: 10.1})} },
			quiet: func(s *runnerStatus) { s.Attempts = []statusAttempt{run(statusAttempt{Steps: 10, AwakeMin: 10})} }},
		{name: "slow needs a few steps", rule: ruleSlow,
			fires: func(s *runnerStatus) { s.Attempts = []statusAttempt{run(statusAttempt{Steps: 5, AwakeMin: 20})} },
			quiet: func(s *runnerStatus) { s.Attempts = []statusAttempt{run(statusAttempt{Steps: 4, AwakeMin: 20})} }},
		{name: "budget", rule: ruleBudget,
			fires: func(s *runnerStatus) {
				s.Attempts = []statusAttempt{run(statusAttempt{Steps: 39, StepCap: 80, UsedMin: 48, BudgetMin: 60, AwakeMin: 1})}
			},
			quiet: func(s *runnerStatus) {
				s.Attempts = []statusAttempt{run(statusAttempt{Steps: 40, StepCap: 80, UsedMin: 48, BudgetMin: 60, AwakeMin: 1})}
			}},
		{name: "token budget", rule: ruleBudget,
			fires: func(s *runnerStatus) {
				s.Attempts = []statusAttempt{run(statusAttempt{Steps: 39, StepCap: 80, UsedMin: 60, BudgetMin: 220, UsedTokens: 264000, BudgetTokens: 330000, AwakeMin: 1})}
			},
			quiet: func(s *runnerStatus) {
				s.Attempts = []statusAttempt{run(statusAttempt{Steps: 39, StepCap: 80, UsedMin: 60, BudgetMin: 220, UsedTokens: 263999, BudgetTokens: 330000, AwakeMin: 1})}
			}},
		// Recorded times: three queue-service stops on 2026-10-24 (raw/2026-10-24/runner/service.jsonl).
		{name: "interruptions", rule: ruleInterrupted,
			fires: func(s *runnerStatus) {
				s.Interruptions = []statusInterruption{
					{At: *tp("2026-10-24T20:23:42Z"), Attempt: "T2-NS-2.a-A", By: "service stop"},
					{At: *tp("2026-10-24T20:23:43Z"), Attempt: "T2-GEN-1.a-A", By: "service stop"},
					{At: *tp("2026-10-24T20:30:32Z"), Attempt: "T2-NS-2.a-A", By: "service stop"},
					{At: *tp("2026-10-24T20:36:08Z"), Attempt: "T2-NS-2.a-A", By: "service stop"}}
			},
			quiet: func(s *runnerStatus) { // one stop (two attempts at once) and one older than 2 h
				s.Interruptions = []statusInterruption{
					{At: *tp("2026-10-24T18:30:00Z"), By: "reboot"},
					{At: *tp("2026-10-24T20:23:42Z"), Attempt: "T2-NS-2.a-A", By: "service stop"},
					{At: *tp("2026-10-24T20:23:43Z"), Attempt: "T2-GEN-1.a-A", By: "service stop"}}
			}},
		{name: "CI back-off", rule: ruleCIBackoff,
			fires: func(s *runnerStatus) {
				s.CI = &statusCI{Pause: true, Reasons: []string{"pr-build queue: 312 runs queued (last 6 h)"}, Since: tp("2026-10-24T17:39:00Z"), CheckedAt: now}
			},
			quiet: func(s *runnerStatus) {
				s.CI = &statusCI{Pause: true, Since: tp("2026-10-24T17:41:00Z"), CheckedAt: now}
			}},
		{name: "CI back-off cleared", rule: ruleCIBackoff,
			fires: func(s *runnerStatus) {
				s.CI = &statusCI{Pause: true, Since: tp("2026-10-24T10:00:00Z"), CheckedAt: now}
			},
			quiet: func(s *runnerStatus) {
				s.CI = &statusCI{Pause: false, Since: tp("2026-10-24T10:00:00Z"), CheckedAt: now}
			}},
		{name: "contract", rule: ruleContract,
			fires: func(s *runnerStatus) {
				s.Nodes = []statusNode{{Node: "n-55045025", ContractEnds: tp("2026-10-26T20:00:00Z")}}
			},
			quiet: func(s *runnerStatus) {
				s.Nodes = []statusNode{{Node: "n-55045025", ContractEnds: tp("2027-01-01T13:17:00Z")}}
			}},
		{name: "contract ended", rule: ruleContract,
			fires: func(s *runnerStatus) {
				s.Nodes = []statusNode{{Node: "n-f09b774b", ContractEnds: tp("2026-10-24T20:12:00Z")}}
			},
			quiet: func(s *runnerStatus) { s.Nodes = []statusNode{{Node: "n-f09b774b"}} }},
		{name: "candidate waiting", rule: ruleCandidate,
			fires: func(s *runnerStatus) {
				s.Candidates = []statusCandidate{{Attempt: "G1a.a-F3c", Since: *tp("2026-10-23T20:30:00Z")}}
			},
			quiet: func(s *runnerStatus) {
				s.Candidates = []statusCandidate{{Attempt: "G1a.a-F3c", Since: *tp("2026-10-23T20:50:00Z")}}
			}},
	}
	for _, c := range cases {
		nodes := 1
		s := base()
		c.fires(s)
		if got := rules(health(stored(s, now), nodes, now)); !slices.Contains(got, c.rule) {
			t.Errorf("%s: %s did not fire: %v", c.name, c.rule, got)
		}
		s = base()
		c.quiet(s)
		if got := rules(health(stored(s, now), nodes, now)); slices.Contains(got, c.rule) {
			t.Errorf("%s: %s fired on the quiet case: %v", c.name, c.rule, got)
		}
	}
	// From the gateway's own data: no node online.
	if got := rules(health(stored(base(), now), 0, now)); !slices.Contains(got, ruleNoNodes) {
		t.Errorf("no nodes: %v", got)
	}
	if got := health(stored(base(), now), 1, now); len(got) != 0 {
		t.Errorf("a healthy status warns: %v", got)
	}
	// No status yet, and a status that stopped coming.
	if got := rules(health(nil, 1, now)); !slices.Equal(got, []string{ruleStatusAbsent}) {
		t.Errorf("no status: %v", got)
	}
	if got := rules(health(stored(base(), now.Add(-11*time.Minute)), 1, now)); !slices.Contains(got, ruleStatusStale) {
		t.Errorf("stale status: %v", got)
	}
}

const beatPath = "/v1/projects/lab/heartbeat"

func lead(v float64) *float64 { return &v }

// beatRig: project lab watches heartbeat "planner" (at most 2 h apart, lead at least 6 h, mail to
// ops@example.org); its mails go to the returned list.
func beatRig(t *testing.T, logTo *lockedBuf) (*taskRig, *[]heartbeat.Event, *sync.Mutex) {
	t.Helper()
	cfg := Config{StateDir: t.TempDir(), Projects: []Project{
		{ID: "other", KeySHA256: []string{keyHash(testProjectKey)}},
		{ID: "lab", KeySHA256: []string{keyHash(otherProjectKey)},
			Heartbeats: []heartbeat.Rule{{Name: "planner", MaxAge: "2h", MinLeadH: lead(6), Notify: "ops@example.org"}}},
	}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if logTo != nil {
		log = slog.New(slog.NewTextHandler(logTo, nil))
	}
	g, err := New(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Close() })
	var mu sync.Mutex
	var sent []heartbeat.Event
	if logTo == nil {
		g.sciAPI.notice = func(_ context.Context, e heartbeat.Event) error {
			mu.Lock()
			defer mu.Unlock()
			sent = append(sent, e)
			return nil
		}
	} else {
		g.sciAPI.notice = nil // no outgoing mail
	}
	return &taskRig{t: t, g: g, now: time.Now()}, &sent, &mu
}

func beatRules(g *Gateway, at time.Time) []string {
	var out []string
	for _, w := range g.healthOf("lab", at) {
		if w.Rule == ruleHeartbeat {
			out = append(out, w.Text)
		}
	}
	return out
}

// The endpoint takes the project's own key and a strict body; it keeps the latest per name.
func TestHeartbeatPost(t *testing.T) {
	t.Parallel()
	r, _, _ := beatRig(t, nil)
	body := map[string]any{"name": "planner", "decision": "wait", "reason": "lead 9.0 h", "lead_h": 9.0, "next_check_s": 3600}
	r.want(401, "POST", beatPath, "", body)
	r.want(403, "POST", beatPath, testProjectKey, body)
	for name, bad := range map[string]any{
		"unknown field": map[string]any{"name": "planner", "decision": "wait", "extra": 1},
		"bad name":      map[string]any{"name": "Planner!", "decision": "wait"},
		"no decision":   map[string]any{"name": "planner"},
		"long reason":   map[string]any{"name": "planner", "decision": "wait", "reason": strings.Repeat("x", 301)},
		"lead a string": map[string]any{"name": "planner", "decision": "wait", "lead_h": "9"},
		"too big":       map[string]any{"name": "planner", "decision": "wait", "reason": strings.Repeat("x", heartbeat.MaxBody)},
		"an address":    map[string]any{"name": "planner", "decision": "wait", "reason": "ask ops@example.org"},
	} {
		if w, _ := r.call("POST", beatPath, otherProjectKey, bad); w.Code != 400 && w.Code != 413 {
			t.Errorf("%s: HTTP %d %s", name, w.Code, w.Body)
		}
	}
	out := r.want(200, "POST", beatPath, otherProjectKey, body)
	if hb, _ := out["heartbeat"].(map[string]any); hb["decision"] != "wait" || hb["lead_h"] != 9.0 || out["saved"] != true {
		t.Fatalf("answer %v", out)
	}
	r.want(429, "POST", beatPath, otherProjectKey, body) // one every 10 s per name
	r.want(200, "POST", beatPath, otherProjectKey, map[string]any{"name": "other-job", "decision": "ok", "lead_h": nil})
	if bs := r.g.sciAPI.beats.Latest("lab"); len(bs) != 2 || bs[0].Name != "other-job" || bs[1].Reason != "lead 9.0 h" {
		t.Fatalf("stored %+v", bs)
	}
	// Shown on the operations page: the watched one first, then the other.
	d := r.g.opsData("lab", opsTabScience, time.Now())
	if len(d.Heartbeats) != 2 || d.Heartbeats[0].Name != "planner" || d.Heartbeats[0].LeadH != "9.0 h" || d.Heartbeats[0].Decision != "wait" ||
		!strings.Contains(d.Heartbeats[0].Watch, "lead at least 6.0 h") || d.Heartbeats[1].Name != "other-job" || d.Heartbeats[1].Watch != "" {
		t.Fatalf("ops rows %+v", d.Heartbeats)
	}
	var page strings.Builder
	d.shell = shell{Title: "Operations"}
	if err := opsTmpl.Execute(&page, d); err != nil || !strings.Contains(page.String(), `data-heartbeat="planner"`) {
		t.Fatalf("ops page: %v", err)
	}
}

// The rule: stale from the start, stale after a heartbeat, low lead without a newer campaign, and
// not with one.
func TestHeartbeatHealthRule(t *testing.T) {
	t.Parallel()
	r, _, _ := beatRig(t, nil)
	start := r.g.sciAPI.beats.Started()
	if ws := beatRules(r.g, start.Add(119*time.Minute)); len(ws) != 0 {
		t.Fatalf("before max_age: %v", ws)
	}
	if ws := beatRules(r.g, start.Add(2*time.Hour)); len(ws) != 1 || !strings.Contains(ws[0], "none received since the gateway started") {
		t.Fatalf("stale from the start: %v", ws)
	}
	// A campaign older than the heartbeat does not count.
	if _, _, err := r.g.sci.putCampaign(&Campaign{Project: "lab", ID: "t1", Status: CampaignRunning}, nil, time.Now().Add(-time.Hour), nil); err != nil {
		t.Fatal(err)
	}
	r.want(200, "POST", beatPath, otherProjectKey, map[string]any{"name": "planner", "decision": "post", "reason": "lead below 6 h", "lead_h": 2.5})
	at := r.g.sciAPI.beats.Last("lab", "planner").ReceivedAt
	if ws := beatRules(r.g, at.Add(time.Minute)); len(ws) != 1 || !strings.Contains(ws[0], "lead 2.5 h") {
		t.Fatalf("low lead without a newer campaign: %v", ws)
	}
	if ws := beatRules(r.g, at.Add(3*time.Hour)); len(ws) != 1 || !strings.Contains(ws[0], "the last one is 3.0 h old") {
		t.Fatalf("stale after a heartbeat: %v", ws)
	}
	r.want(201, "PUT", "/v1/projects/lab/campaigns/t2", otherProjectKey, map[string]any{"title": "Next", "status": "preparing"})
	if ws := beatRules(r.g, at.Add(time.Minute)); len(ws) != 0 {
		t.Fatalf("low lead with a newer campaign: %v", ws)
	}
	// Another project's heartbeats are not lab's.
	if ws := r.g.healthOf("other", start.Add(3*time.Hour)); slices.Contains(rules(ws), ruleHeartbeat) {
		t.Fatalf("other watches none: %v", ws)
	}
}

// One mail when an incident starts, a reminder a day later while it holds, one when it clears.
func TestHeartbeatMails(t *testing.T) {
	t.Parallel()
	r, sent, mu := beatRig(t, nil)
	a := r.g.sciAPI
	start := a.beats.Started()
	kinds := func() string {
		mu.Lock()
		defer mu.Unlock()
		var ks []string
		for _, e := range *sent {
			ks = append(ks, e.Kind)
		}
		return strings.Join(ks, ",")
	}
	ctx := context.Background()
	a.sweepHeartbeats(ctx, start.Add(time.Hour))
	if k := kinds(); k != "" {
		t.Fatalf("before max_age: %s", k)
	}
	a.sweepHeartbeats(ctx, start.Add(2*time.Hour))
	a.sweepHeartbeats(ctx, start.Add(3*time.Hour))
	a.sweepHeartbeats(ctx, start.Add(25*time.Hour+59*time.Minute))
	if k := kinds(); k != "started" {
		t.Fatalf("one incident: %s", k)
	}
	a.sweepHeartbeats(ctx, start.Add(26*time.Hour))
	if k := kinds(); k != "started,reminder" {
		t.Fatalf("a day later: %s", k)
	}
	if _, err := a.beats.Put("lab", heartbeat.In{Name: "planner", Decision: "wait", LeadH: lead(9)}, start.Add(26*time.Hour+time.Minute)); err != nil {
		t.Fatal(err)
	}
	a.sweepHeartbeats(ctx, start.Add(26*time.Hour+2*time.Minute))
	a.sweepHeartbeats(ctx, start.Add(27*time.Hour))
	if k := kinds(); k != "started,reminder,recovered" {
		t.Fatalf("recovered: %s", k)
	}
	mu.Lock()
	e := (*sent)[0]
	mu.Unlock()
	if e.Project != "lab" || e.Name != "planner" || e.Notify != "ops@example.org" || !strings.Contains(e.Text, "none received") {
		t.Fatalf("event %+v", e)
	}
	subject, _ := e.Mail("gw.example")
	msg := string(plainMessage(&mail.Address{Address: "gateway@gw.example"}, e.Notify, subject, "x", start))
	if !strings.Contains(msg, "Subject: gw.example: heartbeat planner of project lab failing\r\n") || !strings.Contains(msg, "To: <ops@example.org>") {
		t.Fatalf("message:\n%s", msg)
	}
}

// Without outgoing mail nothing is sent and the log says so, without the address.
func TestHeartbeatNoMailLogs(t *testing.T) {
	t.Parallel()
	var log lockedBuf
	r, _, _ := beatRig(t, &log)
	r.g.sciAPI.sweepHeartbeats(context.Background(), r.g.sciAPI.beats.Started().Add(2*time.Hour))
	if s := log.String(); !strings.Contains(s, "heartbeat mail not sent: no outgoing mail") || strings.Contains(s, "ops@example.org") {
		t.Fatalf("log:\n%s", s)
	}
}

// A bad heartbeat config fails at load.
func TestHeartbeatConfig(t *testing.T) {
	t.Parallel()
	for name, h := range map[string]heartbeat.Rule{
		"bad address":  {Name: "a", MaxAge: "1h", Notify: "nobody"},
		"bad duration": {Name: "a", MaxAge: "a day"},
		"bad name":     {Name: "A B", MaxAge: "1h"},
	} {
		if _, err := newProjectTable([]Project{{ID: "lab", KeySHA256: []string{keyHash(otherProjectKey)}, Heartbeats: []heartbeat.Rule{h}}}); err == nil ||
			!strings.Contains(err.Error(), "heartbeats") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
