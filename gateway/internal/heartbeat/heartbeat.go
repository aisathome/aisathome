// Package heartbeat keeps the latest heartbeat of each of a project's scheduled jobs, and the watchdog
// over them. A job (a cron that decides whether the project needs new work, say) posts a heartbeat
// each time it runs: its name, what it decided and why, and optionally the lead it measured (hours of
// queued work) and when it runs next. The gateway keeps the latest one per (project, name) with its
// receive time, in memory and in one file in state_dir.
//
// A project's config lists the heartbeats to watch (Rule): a heartbeat is late when it is older than
// max_age (counted from the gateway's start when none was ever received), and low when min_lead_h is
// set, its last lead_h is below it, and no campaign of the project was created since. Either is a
// finding: a health warning while it holds, and an incident that mails the rule's notify address once
// when it starts, once a day while it holds and once when it clears (Store.Sweep returns those mails;
// the gateway sends them).
//
// SPDX-License-Identifier: Apache-2.0
package heartbeat

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/mail"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/fieldcheck"
	"github.com/aisathome/aisathome/internal/atomicfile"
)

const (
	// File is the store's file in the gateway's state_dir.
	File = "heartbeats.json"
	// MaxBody bounds a posted heartbeat.
	MaxBody = 4 << 10
	// MinInterval: one (project, name) posts at most this often.
	MinInterval = 10 * time.Second
	// MaxNames bounds the heartbeats a project keeps (each name is one).
	MaxNames = 16
	// ReminderEvery: an incident that holds mails again this long after its last mail.
	ReminderEvery = 24 * time.Hour
	// MaxRules bounds the heartbeats a project's config watches.
	MaxRules = MaxNames

	maxDecision  = 40
	maxReason    = 300
	maxLeadH     = 1e5
	maxNextCheck = 30 * 24 * 3600
	minMaxAge    = time.Minute
	maxMaxAge    = 30 * 24 * time.Hour
	fileSchema   = 1
)

// NameRe is a heartbeat's name: 1-40 lower-case letters, digits and dashes.
var NameRe = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// Errors of Put.
var (
	ErrTooSoon  = errors.New("one heartbeat of a name every 10 seconds at most")
	ErrTooMany  = fmt.Errorf("at most %d heartbeat names per project", MaxNames)
	ErrNotSaved = errors.New("heartbeats not saved")
)

// In is a posted heartbeat. LeadH and NextCheckS may be null or left out.
type In struct {
	Name       string   `json:"name"`
	Decision   string   `json:"decision"`
	Reason     string   `json:"reason"`
	LeadH      *float64 `json:"lead_h"`
	NextCheckS *int64   `json:"next_check_s"`
}

// Validate checks a posted heartbeat. Its text is shown on the operations page, in the log and in
// mails: short, printable, nothing key-shaped, no email address.
func (in *In) Validate() error {
	var errs []error
	if !NameRe.MatchString(in.Name) {
		errs = append(errs, errors.New("name: 1-40 lower-case letters, digits or '-'"))
	}
	if in.Decision == "" {
		errs = append(errs, errors.New("decision: required"))
	}
	errs = append(errs, fieldcheck.Text("decision", in.Decision, maxDecision), fieldcheck.Text("reason", in.Reason, maxReason))
	if fieldcheck.PublicEmail.MatchString(in.Decision) || fieldcheck.PublicEmail.MatchString(in.Reason) {
		errs = append(errs, errors.New("decision, reason: no email addresses (they go into the log and mails)"))
	}
	if in.LeadH != nil {
		errs = append(errs, fieldcheck.Num("lead_h", *in.LeadH, maxLeadH))
	}
	if in.NextCheckS != nil && (*in.NextCheckS < 0 || *in.NextCheckS > maxNextCheck) {
		errs = append(errs, fmt.Errorf("next_check_s: from 0 to %d", maxNextCheck))
	}
	return errors.Join(errs...)
}

// Beat is a stored heartbeat: what was posted and when the gateway got it.
type Beat struct {
	Name       string    `json:"name"`
	Decision   string    `json:"decision"`
	Reason     string    `json:"reason,omitempty"`
	LeadH      *float64  `json:"lead_h"`
	NextCheckS *int64    `json:"next_check_s"`
	ReceivedAt time.Time `json:"received_at"`
}

// Rule is one heartbeat a project's config watches (projects[].heartbeats).
type Rule struct {
	// Name is the heartbeat's name, as the job posts it.
	Name string `json:"name"`
	// MaxAge: the heartbeat is late when it is older than this (a Go duration: "36h"), from 1 minute
	// to 30 days.
	MaxAge string `json:"max_age"`
	// MinLeadH, if set: the heartbeat is low when its last lead_h is below this and no campaign of
	// the project was created since it came.
	MinLeadH *float64 `json:"min_lead_h,omitempty"`
	// Notify is the address that gets the incident's mails; none: the health warning only.
	Notify string `json:"notify,omitempty"`

	maxAge time.Duration // MaxAge, parsed by CheckRules
}

// CheckRules checks a project's heartbeats and returns them parsed: a bad name, duration or address
// fails the config's load.
func CheckRules(rs []Rule) ([]Rule, error) {
	if len(rs) > MaxRules {
		return nil, fmt.Errorf("at most %d", MaxRules)
	}
	out := make([]Rule, 0, len(rs))
	for i, r := range rs {
		if !NameRe.MatchString(r.Name) {
			return nil, fmt.Errorf("%q: name must be 1-40 lower-case letters, digits or '-'", r.Name)
		}
		if slices.ContainsFunc(rs[:i], func(o Rule) bool { return o.Name == r.Name }) {
			return nil, fmt.Errorf("%q is listed twice", r.Name)
		}
		d, err := time.ParseDuration(r.MaxAge)
		if err != nil || d < minMaxAge || d > maxMaxAge {
			return nil, fmt.Errorf("%q: max_age must be a duration such as 36h, from 1m to 720h", r.Name)
		}
		r.maxAge = d
		if r.MinLeadH != nil {
			if err := fieldcheck.Num("min_lead_h", *r.MinLeadH, maxLeadH); err != nil {
				return nil, fmt.Errorf("%q: %w", r.Name, err)
			}
			v := *r.MinLeadH
			r.MinLeadH = &v
		}
		if r.Notify != "" {
			a, err := mail.ParseAddress(r.Notify)
			if err != nil || a.Address != r.Notify || len(r.Notify) > 254 || strings.ContainsAny(r.Notify, "\r\n") {
				return nil, fmt.Errorf("%q: notify must be one bare email address", r.Name)
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// Finding is what the rule finds at now, given the last heartbeat (nil: none since the gateway's
// state began), when the gateway started, and whether a campaign of the project was created at or
// after a time. "" when nothing is wrong. An error of campaignSince is returned: the finding is then
// unknown, not "fine".
func (r *Rule) Finding(last *Beat, started time.Time, campaignSince func(time.Time) (bool, error), now time.Time) (string, error) {
	if last == nil {
		if age := now.Sub(started); age >= r.maxAge {
			return fmt.Sprintf("Heartbeat %s: none received since the gateway started %s ago (at most %s apart).",
				r.Name, dur(age), dur(r.maxAge)), nil
		}
		return "", nil
	}
	if age := now.Sub(last.ReceivedAt); age >= r.maxAge {
		return fmt.Sprintf("Heartbeat %s: the last one is %s old (at most %s apart; last decision %q at %s UTC).",
			r.Name, dur(age), dur(r.maxAge), last.Decision, last.ReceivedAt.UTC().Format("01-02 15:04")), nil
	}
	if r.MinLeadH != nil && last.LeadH != nil && *last.LeadH < *r.MinLeadH {
		created, err := campaignSince(last.ReceivedAt)
		if err != nil {
			return "", err
		}
		if !created {
			return fmt.Sprintf("Heartbeat %s: lead %.1f h at %s UTC, below %.1f h, and no campaign created since (decision %q).",
				r.Name, *last.LeadH, last.ReceivedAt.UTC().Format("01-02 15:04"), *r.MinLeadH, last.Decision), nil
		}
	}
	return "", nil
}

// dur writes a duration in minutes below 2 hours, else in hours.
func dur(d time.Duration) string {
	if d >= 2*time.Hour {
		return fmt.Sprintf("%.1f h", d.Hours())
	}
	return fmt.Sprintf("%.0f min", math.Floor(d.Minutes()))
}

// Incident is a finding that holds: since when, when it last mailed, and the text of that mail.
type Incident struct {
	Since  time.Time `json:"since"`
	Mailed time.Time `json:"mailed"`
	Text   string    `json:"text"`
}

// Kinds of Event.
const (
	Started   = "started"
	Reminder  = "reminder"
	Recovered = "recovered"
)

// Event is a mail that is due: an incident started, still holds a day after its last mail, or
// cleared.
type Event struct {
	Project, Name, Kind string
	Notify              string // the rule's address; "" sends nothing
	Text                string // the finding (started, reminder) or the one that cleared (recovered)
	Since               time.Time
	At                  time.Time
}

// Mail is the event's subject and plain-text body, for a gateway known as site.
func (e Event) Mail(site string) (subject, body string) {
	head := fmt.Sprintf("%s: heartbeat %s of project %s", site, e.Name, e.Project)
	since := e.Since.UTC().Format("2006-01-02 15:04 UTC")
	switch e.Kind {
	case Recovered:
		return head + " recovered", fmt.Sprintf("Heartbeat %s of project %s is fine again at %s (the incident began %s).\n\nIt was: %s\n",
			e.Name, e.Project, e.At.UTC().Format("2006-01-02 15:04 UTC"), since, e.Text)
	case Reminder:
		return head + " still failing", fmt.Sprintf("Still failing since %s:\n\n%s\n\nThe next reminder comes in a day while it holds.\n", since, e.Text)
	}
	return head + " failing", fmt.Sprintf("Since %s:\n\n%s\n\nA reminder comes once a day while it holds, and a mail when it clears.\n", since, e.Text)
}

// Store keeps the latest heartbeats and the open incidents.
type Store struct {
	mu        sync.Mutex // guards beats and incidents; its own file is written under it
	path      string     // the state file; "" = memory only
	log       *slog.Logger
	started   time.Time
	beats     map[string]map[string]*Beat // project → name → latest
	incidents map[string]*Incident        // key(project, name) → open incident
}

type fileState struct {
	Schema    int                         `json:"schema"`
	Beats     map[string]map[string]*Beat `json:"beats"`
	Incidents map[string]*Incident        `json:"incidents"`
}

func key(project, name string) string { return project + "/" + name }

// Open loads the store from path ("" = memory only); started is the gateway's start, from which a
// heartbeat never received is counted. An unreadable file is logged and the store starts empty.
func Open(path string, started time.Time, log *slog.Logger) *Store {
	s := &Store{path: path, log: log, started: started, beats: map[string]map[string]*Beat{}, incidents: map[string]*Incident{}}
	if path == "" {
		return s
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	var st fileState
	if err == nil {
		err = json.Unmarshal(raw, &st)
	}
	if err == nil && st.Schema != fileSchema {
		err = fmt.Errorf("schema %d, want %d", st.Schema, fileSchema)
	}
	if err != nil {
		// moved aside, so the next write does not replace what may still be recovered from it
		aside := path + ".unreadable"
		if rerr := os.Rename(path, aside); rerr != nil {
			log.Error("heartbeats file unreadable and not moved aside; heartbeats are kept in memory only", "file", path, "err", err, "rename", rerr)
			s.path = ""
			return s
		}
		log.Error("heartbeats file unreadable, moved aside; starting without it", "file", path, "to", aside, "err", err)
		return s
	}
	for p, m := range st.Beats {
		for n, b := range m {
			if b == nil || n != b.Name || !NameRe.MatchString(n) {
				continue
			}
			if s.beats[p] == nil {
				s.beats[p] = map[string]*Beat{}
			}
			s.beats[p][n] = b
		}
	}
	for k, in := range st.Incidents {
		if in != nil {
			s.incidents[k] = in
		}
	}
	return s
}

// Started is when the gateway started.
func (s *Store) Started() time.Time { return s.started }

// save writes the state file. Holds s.mu.
func (s *Store) save() error {
	if s.path == "" {
		return nil
	}
	raw, err := json.Marshal(fileState{Schema: fileSchema, Beats: s.beats, Incidents: s.incidents})
	if err != nil {
		return err
	}
	if err := atomicfile.Write(s.path, raw, 0o600); err != nil {
		return fmt.Errorf("%w: %w", ErrNotSaved, err)
	}
	return nil
}

// Put stores a project's heartbeat (validated by the caller) received at now. It refuses one sooner
// than MinInterval after the last of its name (ErrTooSoon) and a name past MaxNames (ErrTooMany). A
// heartbeat that is kept but whose file write failed returns it and the write's error.
func (s *Store) Put(project string, in In, now time.Time) (Beat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.beats[project]
	// Within MinInterval either way: a request that took its time before a newer one but got the lock
	// after it is refused too, so the receive time never moves back (a clock stepped back further than
	// that is let through).
	if prev := m[in.Name]; prev != nil {
		if d := now.Sub(prev.ReceivedAt); d < MinInterval && d > -MinInterval {
			return Beat{}, ErrTooSoon
		}
	}
	if m[in.Name] == nil && len(m) >= MaxNames {
		return Beat{}, ErrTooMany
	}
	if m == nil {
		m = map[string]*Beat{}
		s.beats[project] = m
	}
	b := &Beat{Name: in.Name, Decision: in.Decision, Reason: in.Reason, LeadH: in.LeadH, NextCheckS: in.NextCheckS, ReceivedAt: now.UTC()}
	m[in.Name] = b
	return *b, s.save()
}

// Latest is a project's heartbeats, by name.
func (s *Store) Latest(project string) []Beat {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Beat, 0, len(s.beats[project]))
	for _, b := range s.beats[project] {
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b Beat) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Last is a project's latest heartbeat of a name, or nil.
func (s *Store) Last(project, name string) *Beat {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.beats[project][name]; b != nil {
		c := *b
		return &c
	}
	return nil
}

// Result is a rule's finding in one sweep ("" = fine).
type Result struct {
	Project string
	Rule    Rule
	Finding string
	// Unknown: the finding could not be made (the campaigns could not be read); the incident stays as
	// it is.
	Unknown bool
	// NeverReceived: no heartbeat of the rule's name was ever kept. An open incident then does not
	// end on a "fine" (only a heartbeat ends it): after a restart the count from the gateway's start
	// begins again, and that grace is no recovery.
	NeverReceived bool
}

// Sweep moves the incidents on with every watched rule's finding at now and returns the mails due: a
// finding without an incident starts one (Started), an incident whose last mail is ReminderEvery old
// mails again (Reminder), and one whose rule finds nothing any more ends (Recovered). An incident of a
// rule no longer watched ends without a mail. Each mail is returned once, whether or not it is then
// delivered (one mail per event, not a guaranteed one).
func (s *Store) Sweep(results []Result, now time.Time) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Event
	changed := false
	watched := map[string]bool{}
	for _, r := range results {
		k := key(r.Project, r.Rule.Name)
		watched[k] = true
		in := s.incidents[k]
		ev := Event{Project: r.Project, Name: r.Rule.Name, Notify: r.Rule.Notify, At: now.UTC()}
		switch {
		case r.Unknown, r.Finding == "" && in != nil && r.NeverReceived:
			// kept as it is
		case r.Finding != "" && in == nil:
			s.incidents[k] = &Incident{Since: now.UTC(), Mailed: now.UTC(), Text: r.Finding}
			ev.Kind, ev.Text, ev.Since = Started, r.Finding, now.UTC()
			out, changed = append(out, ev), true
		case r.Finding != "" && now.Sub(in.Mailed) >= ReminderEvery:
			in.Mailed, in.Text = now.UTC(), r.Finding
			ev.Kind, ev.Text, ev.Since = Reminder, r.Finding, in.Since
			out, changed = append(out, ev), true
		case r.Finding != "":
			// holds, no mail due: the text kept is the last mailed one (a finding's text names its age,
			// so it changes every sweep, and is not worth a write each time)
		case in != nil:
			delete(s.incidents, k)
			ev.Kind, ev.Text, ev.Since = Recovered, in.Text, in.Since
			out, changed = append(out, ev), true
		}
	}
	for k := range s.incidents {
		if !watched[k] {
			delete(s.incidents, k)
			changed = true
		}
	}
	if changed {
		if err := s.save(); err != nil {
			s.log.Warn("saving heartbeat incidents failed", "err", err)
		}
	}
	return out
}
