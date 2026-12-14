// The public view of a project's task queue (2026-11-13: the prove2me page lagged behind its
// trial because it showed a list made when the site was built). GET /v1/projects/{id}/queue, without
// a key, for a project with public_queue on; any other project answers 404.
//
// The tasks themselves stay private (tasks.go: specs, prompts, diffs, workers, leases and errors are
// for the project key and the admins). The view copies only fields that are public anyway, each
// checked against a strict pattern and left out when it does not match:
//
//   - the task's id (t5-F01-h03, as the trial's pages name it), its state, when it was made and last
//     changed, and when its lease began while it runs;
//   - from the result: a short outcome word ("proved", "outline"), the steps, the token counts (the
//     prompt tokens computed, those re-read from the cache, and those written) and model minutes;
//   - while it runs, `live`: the gateway's own count of its model calls so far (live.go);
//   - the trial, the leaf and its group, the theorem's name, and for a hole task its role, outline
//     generation and hole number: from the task's typed fields (its role and its labels:
//     trial, leaf, group, theorem, outline and hole) when it has them, else, for a task made before
//     them, from its spec (prove2me's scaffold v5: spec.trial, .leaf, .group, .theorem, .v5).
//
// Never in it: the spec beyond those fields, the title, the worker, the lease id, the error text, the
// events, reviews, decisions and the raw evidence's location.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// publicQueueFinished: at most this many finished tasks, newest first (all open ones are listed).
const publicQueueFinished = 200

var (
	pubTrialRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,15}$`)
	// PublicLeafRe: a leaf's name as the public views show it.
	PublicLeafRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	pubGroupRe   = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	pubRoleRe    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	pubOutcomeRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	// A Lean declaration name: letters (any script), digits, subscripts and _ . ' ! ? -.
	pubTheoremRe = regexp.MustCompile(`^[\p{L}\p{N}_][\p{L}\p{N}_.'!?\x{2080}-\x{2089}-]{0,199}$`)
	// PublicIDRe: a task's id as the public views show it; a task with another id is never listed.
	PublicIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

// PublicTask is one task in the public view.
type PublicTask struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	Since     *time.Time `json:"since,omitempty"` // a running task's lease began
	// From the spec.
	Trial   string `json:"trial,omitempty"`
	Leaf    string `json:"leaf,omitempty"`
	Group   string `json:"group,omitempty"`
	Theorem string `json:"theorem,omitempty"`
	Role    string `json:"role,omitempty"`
	Gen     int    `json:"gen,omitempty"`
	Hole    int    `json:"hole,omitempty"` // a hole task's hole, from 1
	// From the result, once there is one.
	// CachedTokens is there only when the worker reported it (prove2me from 2026-11-14 on): a reader
	// must not take its absence for zero cache reads.
	Outcome          string  `json:"outcome,omitempty"`
	Steps            int     `json:"steps,omitempty"`
	PromptTokens     int64   `json:"prompt_tokens,omitempty"`
	CachedTokens     *int64  `json:"cached_tokens,omitempty"`
	CompletionTokens int64   `json:"completion_tokens,omitempty"`
	ModelMin         float64 `json:"model_min,omitempty"`
	// Live: while the task runs and once a model call counted (live.go).
	Live *PublicLive `json:"live,omitempty"`
}

// specRef is what the public view and the account page show of a task's place: from its typed
// fields, or from the spec of a task made before them (prove2me's fields).
type specRef struct {
	Trial, Leaf, Group, Theorem, Role string
	Gen, Hole                         int
}

// typed: the task was made with the typed fields; its spec is not read.
func (t *Task) typed() bool { return t.Role != "" || len(t.Labels) > 0 }

// keepPublic returns v when it matches re, else "".
func keepPublic(v string, re *regexp.Regexp) string {
	if re.MatchString(v) {
		return v
	}
	return ""
}

// labelNum reads a small number from a label ("3", "h03", "s2"): 1-999, else 0.
func labelNum(v string) int {
	v = strings.TrimLeft(v, "hs")
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 999 {
		return 0
	}
	return n
}

// ref is the task's place for the public views.
func (t *Task) ref() specRef {
	if !t.typed() {
		return readSpecRef(t.Spec)
	}
	l := t.Labels
	return specRef{Trial: keepPublic(l["trial"], pubTrialRe), Leaf: keepPublic(l["leaf"], PublicLeafRe),
		Group: keepPublic(l["group"], pubGroupRe), Theorem: keepPublic(l["theorem"], pubTheoremRe),
		Role: keepPublic(t.Role, pubRoleRe), Gen: labelNum(l["outline"]), Hole: labelNum(l["hole"])}
}

// legacySpec is the part of an older task's spec that the public views read.
type legacySpec struct {
	Trial   string        `json:"trial,omitempty"`
	Leaf    string        `json:"leaf,omitempty"`
	Group   string        `json:"group,omitempty"`
	Theorem string        `json:"theorem,omitempty"`
	V5      *legacySpecV5 `json:"v5,omitempty"`
}

type legacySpecV5 struct {
	Role  string `json:"role,omitempty"`
	Gen   int    `json:"gen,omitempty"`
	Index *int   `json:"index,omitempty"`
}

// readSpecRef reads the public fields of an older task's spec; a field that does not match its
// pattern is left empty, a spec that is not an object gives nothing.
func readSpecRef(spec json.RawMessage) specRef {
	var s legacySpec
	if len(spec) == 0 || json.Unmarshal(spec, &s) != nil {
		return specRef{}
	}
	keep := keepPublic
	r := specRef{Trial: keep(s.Trial, pubTrialRe), Leaf: keep(s.Leaf, PublicLeafRe), Group: keep(s.Group, pubGroupRe),
		Theorem: keep(s.Theorem, pubTheoremRe)}
	if v := s.V5; v != nil {
		r.Role = keep(v.Role, pubRoleRe)
		if v.Gen > 0 && v.Gen < 1000 {
			r.Gen = v.Gen
		}
		if v.Index != nil && *v.Index >= 0 && *v.Index < 1000 {
			r.Hole = *v.Index + 1
		}
	}
	return r
}

// legacySpecRef is what a compacted task made before the typed fields keeps of its spec: only the
// public fields readSpecRef reads, so the public views show it as before (tasks.go, Retention); nil
// when there are none.
func legacySpecRef(spec json.RawMessage) json.RawMessage {
	r := readSpecRef(spec)
	s := legacySpec{Trial: r.Trial, Leaf: r.Leaf, Group: r.Group, Theorem: r.Theorem}
	if r.Role != "" || r.Gen > 0 || r.Hole > 0 {
		s.V5 = &legacySpecV5{Role: r.Role, Gen: r.Gen}
		if r.Hole > 0 {
			i := r.Hole - 1
			s.V5.Index = &i
		}
	}
	if s == (legacySpec{}) {
		return nil
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return nil
	}
	return raw
}

// public copies the public fields of a task (see the top of the file); inFlight: its calls in flight.
func (t *Task) public(inFlight int64) PublicTask {
	ref := t.ref()
	p := PublicTask{ID: t.ID, State: t.State, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Trial: ref.Trial, Leaf: ref.Leaf,
		Group: ref.Group, Theorem: ref.Theorem, Role: ref.Role, Gen: ref.Gen, Hole: ref.Hole, Live: t.publicLive(inFlight)}
	if t.State == TaskLeased && t.Lease != nil {
		since := t.Lease.Since
		p.Since = &since
	}
	if r := t.Result; r != nil {
		if pubOutcomeRe.MatchString(r.Outcome) {
			p.Outcome = r.Outcome
		} else if r.Outcome != "" {
			p.Outcome = "other"
		}
		p.PromptTokens, p.CompletionTokens = max(r.PromptTokens, 0), max(r.CompletionTokens, 0)
		if r.CachedTokens != nil {
			c := max(*r.CachedTokens, 0)
			p.CachedTokens = &c
		}
		if r.Steps > 0 && r.Steps <= 100000 {
			p.Steps = r.Steps
		}
		if r.ModelMin > 0 && r.ModelMin < 1e6 {
			p.ModelMin = r.ModelMin
		}
	}
	return p
}

// PublicList returns the public view of a project's queue: the open tasks (running ones first, by
// when they began, then the queued ones in claim order), then up to publicQueueFinished finished ones,
// newest first; and the count of tasks per state. A task whose id does not match PublicIDRe is
// counted but not listed. An unreadable queue is an error (a 503), not an empty one.
func (s *Store) PublicList(project string) ([]PublicTask, map[string]int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := map[string]int{}
	// load, not open: a public read never sweeps (and so never writes); the sweep runs every
	// SweepEvery anyway.
	p, err := s.load(project)
	if err != nil {
		return nil, nil, err
	}
	var queued, leased, fin []*Task
	for _, t := range p.byID {
		counts[t.State]++
		if !PublicIDRe.MatchString(t.ID) {
			continue
		}
		switch {
		case t.State == TaskQueued:
			queued = append(queued, t)
		case t.State == TaskLeased && t.Lease != nil:
			leased = append(leased, t)
		case Finished(t.State):
			fin = append(fin, t)
		}
	}
	claimOrder(queued, s.priorityOf(project, p))
	sort.Slice(leased, func(i, j int) bool { return leased[i].Lease.Since.Before(leased[j].Lease.Since) })
	sort.Slice(fin, func(i, j int) bool { return fin[i].UpdatedAt.After(fin[j].UpdatedAt) })
	out := make([]PublicTask, 0, len(leased)+len(queued)+min(len(fin), publicQueueFinished))
	for _, t := range leased {
		out = append(out, t.public(s.inFlight(t)))
	}
	for _, t := range queued {
		out = append(out, t.public(s.inFlight(t)))
	}
	for _, t := range fin[:min(len(fin), publicQueueFinished)] {
		out = append(out, t.public(s.inFlight(t)))
	}
	return out, counts, nil
}

// LeasedRef is a running task as the account page names it: its id, theorem and public labels.
type LeasedRef struct {
	ID, Theorem string
	Labels      map[string]string
}

// LeasedRefs returns the public reference of each running task of a project, by when it began.
func (s *Store) LeasedRefs(project string) []LeasedRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load(project)
	if err != nil {
		return nil
	}
	var ts []*Task
	for _, t := range p.byID {
		if t.State == TaskLeased && t.Lease != nil && PublicIDRe.MatchString(t.ID) {
			ts = append(ts, t)
		}
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].Lease.Since.Before(ts[j].Lease.Since) })
	out := make([]LeasedRef, 0, len(ts))
	for _, t := range ts {
		out = append(out, LeasedRef{ID: t.ID, Theorem: t.ref().Theorem, Labels: t.publicLabels()})
	}
	return out
}
