// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/heartbeat"
)

const (
	testProjectKey  = "ak-lab-test-key-0123456789abcd"
	otherProjectKey = "ak-other-project-key-987654321"
)

// statusGateway: lab and other, in dir; cfg may set more (its StateDir and Projects are replaced).
func statusGateway(t *testing.T, dir string, cfg ...Config) *Gateway {
	t.Helper()
	var c Config
	if len(cfg) > 0 {
		c = cfg[0]
	}
	c.StateDir, c.Projects = dir, []Project{
		{ID: "lab", KeySHA256: []string{keyHash(testProjectKey)}, Kinds: []string{"p2m-v7"}},
		{ID: "other", KeySHA256: []string{keyHash(otherProjectKey)}},
	}
	return newTestGateway(t, c)
}

func statusJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func rules(ws []healthWarning) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Rule
	}
	return out
}

// A project's own key reads the active warnings: no key gets 401, another project's key 403. Nothing
// can be posted there: the gateway takes no status report.
func TestStatusGetWarnings(t *testing.T) {
	t.Parallel()
	g := statusGateway(t, t.TempDir())
	defer g.Close()
	get := func(method, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/v1/projects/lab/status", strings.NewReader("{}"))
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		g.Handler().ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		name, key string
		want      int
	}{
		{"no key", "", http.StatusUnauthorized},
		{"wrong key", "ak-not-a-project-key-at-all-000", http.StatusUnauthorized},
		{"other project's key", otherProjectKey, http.StatusForbidden},
	} {
		if w := get("GET", c.key); w.Code != c.want {
			t.Errorf("%s: HTTP %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
	}
	w := get("GET", testProjectKey)
	var got struct {
		Project  string          `json:"project"`
		Warnings []healthWarning `json:"warnings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.Project != "lab" {
		t.Fatalf("GET: HTTP %d %s (%v)", w.Code, w.Body, err)
	}
	// No node is connected, and that is all there is to warn about: no runner status is expected.
	if rs := rules(got.Warnings); !slices.Equal(rs, []string{ruleNoNodes}) {
		t.Errorf("warnings %v, want only %s", rs, ruleNoNodes)
	}
	if w := get("POST", testProjectKey); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: HTTP %d, want 405: %s", w.Code, w.Body)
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
	// The warning's card on the operations page links to the heartbeats card, and the Science tab has
	// that card for a watched heartbeat, also before any was received.
	link := ""
	for _, n := range r.g.opsData("lab", opsTabNow, start.Add(2*time.Hour)).Needs {
		if n.Rule == ruleHeartbeat {
			link = n.Link
		}
	}
	sci := r.g.opsData("lab", opsTabScience, start.Add(2*time.Hour))
	sci.shell = shell{Title: "Operations"}
	var page strings.Builder
	if err := opsTmpl.Execute(&page, sci); err != nil {
		t.Fatal(err)
	}
	if link != "/account/ops?project=lab&tab=science#heartbeats" || !strings.Contains(page.String(), `<div class="card" id="heartbeats">`) ||
		!strings.Contains(page.String(), `data-heartbeat="planner"`) {
		t.Fatalf("the heartbeat warning links to %q; the Science tab has the card: %v", link, strings.Contains(page.String(), `id="heartbeats"`))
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

// The operations page lists the campaigns a scheduled job created, newest first: not those created by
// hand or another project's, a voided one marked without its bundle, a label that fails the checks left out.
func TestOpsAutoPosts(t *testing.T) {
	t.Parallel()
	r, _, _ := beatRig(t, nil)
	page := func() (opsData, string) {
		t.Helper()
		d := r.g.opsData("lab", opsTabScience, time.Now())
		d.shell = shell{Title: "Operations"}
		var b strings.Builder
		if err := opsTmpl.Execute(&b, d); err != nil {
			t.Fatal(err)
		}
		return d, b.String()
	}
	if d, html := page(); len(d.AutoPosts) != 0 || !d.AutoPostsOK || !strings.Contains(html, `No automatic post yet.`) {
		t.Fatalf("empty: %+v ok %v", d.AutoPosts, d.AutoPostsOK)
	}
	base := time.Now().Add(-4 * time.Hour)
	put := func(project, id, status string, labels map[string]string, items int, at time.Time) {
		t.Helper()
		c := &Campaign{Project: project, ID: id, Title: "Trial <" + id + ">", Status: status, Labels: labels}
		for i := range items {
			c.Items = append(c.Items, CampaignItem{ID: fmt.Sprintf("leaf-%d", i)})
		}
		if _, _, err := r.g.sci.putCampaign(c, nil, at, nil); err != nil {
			t.Fatal(err)
		}
	}
	auto := func(run string, more ...string) map[string]string {
		m := map[string]string{"posted_by": "replenisher", "run": run, "bundle": "b-" + run}
		for i := 0; i+1 < len(more); i += 2 {
			m[more[i]] = more[i+1]
		}
		return m
	}
	put("lab", "t1", CampaignFinished, auto("r1"), 3, base)
	put("lab", "t7", CampaignFinished, auto("r7", "voided", "r7"), 6, base.Add(30*time.Minute)) // voided, reopened, then finished again
	put("lab", "t2", CampaignFinished, auto("r2", "voided", "r2"), 0, base.Add(time.Hour))
	put("lab", "t3", CampaignRunning, auto("r3"), 4, base.Add(2*time.Hour))
	put("lab", "t9", CampaignRunning, map[string]string{"posted_by": "hand"}, 1, base.Add(150*time.Minute)) // not the job's
	put("other", "t4", CampaignRunning, auto("r4"), 1, base.Add(2*time.Hour))                               // another project's
	put("lab", "t6", CampaignRunning, auto("r6", "voided", "r6"), 5, base.Add(160*time.Minute))             // voided, then reopened by a new task
	put("lab", "t5", CampaignPreparing, auto("r5"), 0, base.Add(170*time.Minute))
	// A stored label that fails today's checks is not shown.
	if _, err := r.g.sci.db.Exec(`UPDATE campaigns SET labels = ? WHERE project = 'lab' AND id = 't5'`,
		`{"posted_by":"replenisher","run":"bad\u0001","bundle":"ops@example.org"}`); err != nil {
		t.Fatal(err)
	}
	d, html := page()
	var got []string
	for _, p := range d.AutoPosts {
		got = append(got, fmt.Sprintf("%s %s %d run=%s bundle=%s voided=%s reopened=%s", p.ID, p.Status, p.Items, p.Run, p.Bundle, p.Voided, p.Reopened))
	}
	want := []string{"t5 preparing 0 run= bundle= voided= reopened=", "t6 running 5 run=r6 bundle=b-r6 voided= reopened=r6",
		"t3 running 4 run=r3 bundle=b-r3 voided= reopened=", "t2 finished 0 run=r2 bundle= voided=r2 reopened=",
		"t7 finished 6 run=r7 bundle=b-r7 voided= reopened=r7", "t1 finished 3 run=r1 bundle=b-r1 voided= reopened="}
	if !slices.Equal(got, want) {
		t.Fatalf("rows\n got %q\nwant %q", got, want)
	}
	if d.AutoPosts[2].Created != "2.0 h ago" || d.AutoPosts[2].URL != "/v1/projects/lab/campaigns/t3" {
		t.Errorf("t3: %+v", d.AutoPosts[2])
	}
	for _, s := range []string{`<tr data-auto-post="t2" class="warn">`, `<a href="/v1/projects/lab/campaigns/t2"><code>t2</code></a> <span class="badge held" data-voided>voided</span>`,
		`voided by run <code>r2</code>`, `Trial &lt;t3&gt;`, `bundle <code>b-r3</code>`, `<tr data-auto-post="t6"><td`, `<tr data-auto-post="t7"><td`,
		`voided by run <code>r7</code>, then reopened</span><br><span class="mut small">bundle <code>b-r7</code></span>`,
		`<span class="mut small" data-reopened>voided by run <code>r6</code>, then reopened</span><br><span class="mut small">bundle <code>b-r6</code></span>`} {
		if !strings.Contains(html, s) {
			t.Errorf("page lacks %s", s)
		}
	}
	if strings.Contains(html, `b-r2`) || strings.Contains(html, `data-auto-post="t9"`) || strings.Contains(html, `data-auto-post="t4"`) ||
		strings.Contains(html, `<a href="/v1/projects/lab/campaigns/t6"><code>t6</code></a> <span class="badge held" data-voided>`) {
		t.Error("page shows a voided post's bundle, a campaign made by hand or another project's, or a reopened one as voided")
	}
	// The newest ten of 17: u11 down to u02.
	for i := range 12 {
		put("lab", fmt.Sprintf("u%02d", i), CampaignRunning, auto(fmt.Sprintf("u%d", i)), 1, base.Add(time.Duration(171+i)*time.Minute))
	}
	d, _ = page()
	got = nil
	for _, p := range d.AutoPosts {
		got = append(got, p.ID)
	}
	if want := []string{"u11", "u10", "u09", "u08", "u07", "u06", "u05", "u04", "u03", "u02"}; !slices.Equal(got, want) {
		t.Fatalf("newest ten\n got %q\nwant %q", got, want)
	}
}
