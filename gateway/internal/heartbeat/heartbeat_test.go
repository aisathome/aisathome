// SPDX-License-Identifier: Apache-2.0
package heartbeat

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func f(v float64) *float64 { return &v }

func rule(t *testing.T, r Rule) Rule {
	t.Helper()
	rs, err := CheckRules([]Rule{r})
	if err != nil {
		t.Fatal(err)
	}
	return rs[0]
}

func TestValidate(t *testing.T) {
	t.Parallel()
	n := int64(3600)
	good := In{Name: "planner", Decision: "posted", Reason: "lead 3.0 h below 6 h", LeadH: f(3), NextCheckS: &n}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	big := int64(maxNextCheck + 1)
	for name, in := range map[string]In{
		"no name":       {Decision: "ok"},
		"upper name":    {Name: "Planner", Decision: "ok"},
		"long name":     {Name: strings.Repeat("a", 41), Decision: "ok"},
		"no decision":   {Name: "a"},
		"long reason":   {Name: "a", Decision: "ok", Reason: strings.Repeat("x", 301)},
		"control":       {Name: "a", Decision: "ok", Reason: "a\nb"},
		"key-shaped":    {Name: "a", Decision: "ok", Reason: "ghp_abcdefghijklmnop"},
		"negative lead": {Name: "a", Decision: "ok", LeadH: f(-1)},
		"next too far":  {Name: "a", Decision: "ok", NextCheckS: &big},
		"an address":    {Name: "a", Decision: "ok", Reason: "mail ops@example.org"},
	} {
		if in.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCheckRules(t *testing.T) {
	t.Parallel()
	if _, err := CheckRules([]Rule{{Name: "a", MaxAge: "36h", MinLeadH: f(6), Notify: "ops@example.org"}, {Name: "b", MaxAge: "90m"}}); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]Rule{
		"bad name":      {Name: "A", MaxAge: "1h"},
		"no max_age":    {Name: "a"},
		"bad max_age":   {Name: "a", MaxAge: "36"},
		"short max_age": {Name: "a", MaxAge: "10s"},
		"long max_age":  {Name: "a", MaxAge: "800h"},
		"bad address":   {Name: "a", MaxAge: "1h", Notify: "not an address"},
		"named address": {Name: "a", MaxAge: "1h", Notify: "Ops <ops@example.org>"},
		"bad lead":      {Name: "a", MaxAge: "1h", MinLeadH: f(-2)},
	} {
		if _, err := CheckRules([]Rule{r}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := CheckRules([]Rule{{Name: "a", MaxAge: "1h"}, {Name: "a", MaxAge: "2h"}}); err == nil {
		t.Error("a name twice: accepted")
	}
}

func TestFinding(t *testing.T) {
	t.Parallel()
	r := rule(t, Rule{Name: "planner", MaxAge: "2h", MinLeadH: f(6)})
	none := func(time.Time) (bool, error) { return false, nil }
	// Stale from the start: nothing received, counted from the gateway's start.
	if s := find(t, r, nil, t0, none, t0.Add(119*time.Minute)); s != "" {
		t.Errorf("before max_age: %q", s)
	}
	if s := find(t, r, nil, t0, none, t0.Add(2*time.Hour)); !strings.Contains(s, "none received since the gateway started") {
		t.Errorf("stale from start: %q", s)
	}
	// Stale after a heartbeat.
	b := &Beat{Name: "planner", Decision: "wait", LeadH: f(10), ReceivedAt: t0}
	if s := find(t, r, b, t0, none, t0.Add(time.Hour)); s != "" {
		t.Errorf("fresh: %q", s)
	}
	if s := find(t, r, b, t0, none, t0.Add(3*time.Hour)); !strings.Contains(s, "the last one is 3.0 h old") {
		t.Errorf("stale: %q", s)
	}
	// Low lead: fires without a campaign since, not with one.
	low := &Beat{Name: "planner", Decision: "posted", LeadH: f(2), ReceivedAt: t0}
	var asked time.Time
	since := func(at time.Time) (bool, error) { asked = at; return true, nil }
	if s := find(t, r, low, t0, none, t0.Add(time.Minute)); !strings.Contains(s, "below 6.0 h, and no campaign created since") {
		t.Errorf("low lead: %q", s)
	}
	if s := find(t, r, low, t0, since, t0.Add(time.Minute)); s != "" || !asked.Equal(t0) {
		t.Errorf("low lead with a newer campaign: %q (asked since %v)", s, asked)
	}
	// No lead reported, or no min_lead_h: only the age counts.
	if s := find(t, r, &Beat{Name: "planner", Decision: "error", ReceivedAt: t0}, t0, none, t0.Add(time.Minute)); s != "" {
		t.Errorf("no lead: %q", s)
	}
	// The campaigns cannot be read: no finding, an error.
	if s, err := r.Finding(low, t0, func(time.Time) (bool, error) { return false, errors.New("disk") }, t0.Add(time.Minute)); s != "" || err == nil {
		t.Errorf("unknown: %q %v", s, err)
	}
	plain := rule(t, Rule{Name: "planner", MaxAge: "2h"})
	if s := find(t, plain, low, t0, none, t0.Add(time.Minute)); s != "" {
		t.Errorf("no min_lead_h: %q", s)
	}
}

func find(t *testing.T, r Rule, last *Beat, started time.Time, since func(time.Time) (bool, error), now time.Time) string {
	t.Helper()
	s, err := r.Finding(last, started, since, now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func kinds(evs []Event) string {
	var ks []string
	for _, e := range evs {
		ks = append(ks, e.Kind)
	}
	return strings.Join(ks, ",")
}

// One mail when an incident starts, one a day while it holds, one when it clears; a restart keeps
// the incident (no second "started").
func TestSweepMails(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "heartbeats.json")
	s := Open(path, t0, quiet())
	r := rule(t, Rule{Name: "planner", MaxAge: "1h", Notify: "ops@example.org"})
	at := func(d time.Duration, finding string) []Event {
		return s.Sweep([]Result{{Project: "lab", Rule: r, Finding: finding}}, t0.Add(d))
	}
	if evs := at(0, ""); len(evs) != 0 {
		t.Fatalf("fine: %v", evs)
	}
	evs := at(time.Hour, "late")
	if kinds(evs) != Started || evs[0].Notify != "ops@example.org" || evs[0].Text != "late" || !evs[0].Since.Equal(t0.Add(time.Hour)) {
		t.Fatalf("start: %+v", evs)
	}
	for _, d := range []time.Duration{2 * time.Hour, 12 * time.Hour, 24*time.Hour + 59*time.Minute} {
		if evs := at(d, "late"); len(evs) != 0 {
			t.Fatalf("at %v: %v", d, evs)
		}
	}
	s = Open(path, t0.Add(25*time.Hour), quiet()) // a restart
	evs = at(25*time.Hour, "later")
	if kinds(evs) != Reminder || !evs[0].Since.Equal(t0.Add(time.Hour)) || evs[0].Text != "later" {
		t.Fatalf("reminder: %+v", evs)
	}
	if evs := at(26*time.Hour, "later"); len(evs) != 0 {
		t.Fatalf("after the reminder: %v", evs)
	}
	if kinds(at(49*time.Hour, "later")) != Reminder {
		t.Fatal("no second reminder a day later")
	}
	evs = at(50*time.Hour, "")
	if kinds(evs) != Recovered || evs[0].Text != "later" {
		t.Fatalf("recovered: %+v", evs)
	}
	if evs := at(51*time.Hour, ""); len(evs) != 0 {
		t.Fatalf("after recovery: %v", evs)
	}
	if kinds(at(52*time.Hour, "late")) != Started {
		t.Fatal("a new incident did not start")
	}
	// A rule no longer watched ends its incident without a mail.
	if evs := s.Sweep(nil, t0.Add(53*time.Hour)); len(evs) != 0 {
		t.Fatalf("unwatched: %v", evs)
	}
	if kinds(at(54*time.Hour, "late")) != Started {
		t.Fatal("the dropped incident was kept")
	}
	sub, body := evs[0].Mail("gw.example")
	if sub != "gw.example: heartbeat planner of project lab recovered" || !strings.Contains(body, "It was: later") {
		t.Errorf("mail: %q %q", sub, body)
	}
}

func TestPutKeepsLatest(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "heartbeats.json")
	s := Open(path, t0, quiet())
	if _, err := s.Put("lab", In{Name: "a", Decision: "wait", LeadH: f(9)}, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put("lab", In{Name: "a", Decision: "posted"}, t0.Add(5*time.Second)); err != ErrTooSoon {
		t.Fatalf("too soon: %v", err)
	}
	if _, err := s.Put("lab", In{Name: "a", Decision: "posted"}, t0.Add(MinInterval)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < MaxNames; i++ {
		if _, err := s.Put("lab", In{Name: strings.Repeat("b", i), Decision: "x"}, t0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Put("lab", In{Name: "too-many", Decision: "x"}, t0); err != ErrTooMany {
		t.Fatalf("past MaxNames: %v", err)
	}
	s = Open(path, t0, quiet()) // the latest survives a restart
	b := s.Last("lab", "a")
	if b == nil || b.Decision != "posted" || b.LeadH != nil || !b.ReceivedAt.Equal(t0.Add(MinInterval)) {
		t.Fatalf("after a restart: %+v", b)
	}
	if got := s.Latest("lab"); len(got) != MaxNames || got[0].Name != "a" {
		t.Fatalf("latest: %d, first %q", len(got), got[0].Name)
	}
	if s.Last("other", "a") != nil {
		t.Fatal("another project's")
	}
}

// An unknown finding keeps the incident; a heartbeat never received does not recover on the grace
// a restart gives it, only a heartbeat ends it.
func TestSweepKeepsIncident(t *testing.T) {
	t.Parallel()
	s := Open("", t0, quiet())
	r := rule(t, Rule{Name: "planner", MaxAge: "1h", Notify: "ops@example.org"})
	res := func(f string, unknown, never bool) []Result {
		return []Result{{Project: "lab", Rule: r, Finding: f, Unknown: unknown, NeverReceived: never}}
	}
	if kinds(s.Sweep(res("late", false, true), t0.Add(time.Hour))) != Started {
		t.Fatal("no start")
	}
	if evs := s.Sweep(res("", true, false), t0.Add(2*time.Hour)); len(evs) != 0 {
		t.Fatalf("unknown: %v", evs)
	}
	if evs := s.Sweep(res("", false, true), t0.Add(3*time.Hour)); len(evs) != 0 {
		t.Fatalf("grace after a restart: %v", evs)
	}
	if kinds(s.Sweep(res("", false, false), t0.Add(4*time.Hour))) != Recovered {
		t.Fatal("a heartbeat did not end it")
	}
}

// An unreadable file is moved aside, never overwritten; an older request never replaces a newer one.
func TestUnreadableAndOrder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), File)
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Open(path, t0, quiet())
	if raw, err := os.ReadFile(path + ".unreadable"); err != nil || string(raw) != "{broken" {
		t.Fatalf("not moved aside: %q %v", raw, err)
	}
	if _, err := s.Put("lab", In{Name: "a", Decision: "new"}, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put("lab", In{Name: "a", Decision: "old"}, t0); err != ErrTooSoon {
		t.Fatalf("an older request: %v", err)
	}
	if b := s.Last("lab", "a"); b.Decision != "new" {
		t.Fatalf("replaced by an older one: %+v", b)
	}
}
