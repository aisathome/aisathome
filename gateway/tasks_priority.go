// Campaign priority: which campaign's tasks a project's workers claim first, changeable after the
// tasks are posted (trial-pipeline plan, phase 1, 2026-12-06).
//
// A task belongs to a campaign by the project's campaign labels (campaign_labels, else
// campaign_auto_finish's labels: prove2me's "trial" and "campaign"); a task without them belongs to
// none. The priority is kept per campaign id, the label value, so it needs no campaign record: a bench
// that posts none can be ranked too, and a campaign can be ranked before its tasks are posted.
//
// Priority is an integer from minCampaignPriority to maxCampaignPriority, HIGHER CLAIMED FIRST (the
// opposite of a task's order, which is lower first). The claim order (claimOrder) is:
//
//  1. tasks that came back from a lease (requeued), as before;
//  2. the priority of the task's campaign, higher first;
//  3. the task's order, lower first;
//  4. creation (seq), oldest first.
//
// A campaign's priority, from its record (state_dir/priorities-<project>.json):
//
//   - no record: 0, so every task ranks as it did before priorities, and the claim order is the old
//     one until an operator sets a priority;
//   - a record with a priority: that number;
//   - a record without one: its class's default (classPriority: trial 0, bench -100, probe -200), so
//     trials go before benches, and benches before probes, by default.
//
// The class is set with the record ("class"); a record made without one takes it from the campaign's
// id: "bench-" first is a bench, anything else a trial. A task that names more than one campaign with
// a record takes the highest of their priorities.
//
// Writes take the project's key and name who made them (by, and an optional reason); each is logged
// ("campaign priority set", "campaign priority cleared", "task order set") and the record keeps its
// last maxPriorityChanges changes. A task's own order can be changed too while it is open (an event on
// the task, "order"); a repeated create of it with the order it was posted with is still the same task.
//
//	GET    /v1/projects/{id}/priorities                     every record (project key or an admin)
//	GET    /v1/projects/{id}/campaigns/{campaign}/priority  one campaign's priority, record or not
//	PUT    /v1/projects/{id}/campaigns/{campaign}/priority  {"priority": N|null, "class": "...", "by": "...", "reason": "..."}
//	DELETE /v1/projects/{id}/campaigns/{campaign}/priority  {"by": "...", "reason": "..."}: no record, as before
//	POST   /v1/projects/{id}/tasks/{task}/order             {"order": N, "by": "...", "reason": "..."}
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const (
	minCampaignPriority = -1000
	maxCampaignPriority = 1000
	// maxPriorityRecords bounds a project's campaign priority records (as maxCampaignsPerProj).
	maxPriorityRecords = 1000
	// maxPriorityChanges: the changes a record keeps, newest last.
	maxPriorityChanges = 10
	maxPriorityReason  = 200
	maxPriorityBody    = 4 << 10

	classTrial = "trial"
	classBench = "bench"
	classProbe = "probe"
)

// classPriority is each class's default priority (higher first): a trial ranks as a task of no
// campaign, a bench after it, a probe after a bench.
var classPriority = map[string]int{classTrial: 0, classBench: -100, classProbe: -200}

// campaignClasses lists the classes for messages.
var campaignClasses = []string{classTrial, classBench, classProbe}

// classFromID is the class of a campaign whose record names none: "bench-" first is a bench.
func classFromID(id string) string {
	if strings.HasPrefix(id, "bench-") {
		return classBench
	}
	return classTrial
}

// campaignPriority is a campaign's priority record.
type campaignPriority struct {
	Class string `json:"class"`
	// Priority: the operator's number; nil: the class's default.
	Priority *int             `json:"priority,omitempty"`
	SetAt    time.Time        `json:"set_at"`
	SetBy    string           `json:"set_by"`
	Changes  []priorityChange `json:"changes,omitempty"`
}

// priorityChange is one write of a record (or its removal: Cleared).
type priorityChange struct {
	At       time.Time `json:"at"`
	By       string    `json:"by"`
	Class    string    `json:"class,omitempty"`
	Priority *int      `json:"priority,omitempty"`
	Cleared  bool      `json:"cleared,omitempty"`
	Reason   string    `json:"reason,omitempty"`
}

func (c *campaignPriority) effective() int {
	if c.Priority != nil {
		return *c.Priority
	}
	return classPriority[c.Class]
}

// priorityFile is state_dir/priorities-<project>.json.
type priorityFile struct {
	Campaigns map[string]*campaignPriority `json:"campaigns"`
}

func (s *taskStore) priorityName(project string) string { return "priorities-" + project }

// readPriorities reads a project's records; a file that does not parse is left out (logged), as a
// task file is; a disk that does not answer is an error.
func (s *taskStore) readPriorities(project string) (map[string]*campaignPriority, error) {
	out := map[string]*campaignPriority{}
	if s.dir == "" || !projectID.MatchString(project) {
		return out, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, s.priorityName(project)+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	// Record by record, so that one damaged record loses only itself. A file that does not parse at
	// all is kept aside (priorities-<project>.json.unreadable) before a later write replaces it.
	var f struct {
		Campaigns map[string]json.RawMessage `json:"campaigns"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		s.log.Warn("campaign priorities unreadable, ignoring them; kept aside", "project", project, "err", err)
		if err := s.write(filepath.Join(s.dir, s.priorityName(project)+".json.unreadable"), raw); err != nil {
			s.log.Error("campaign priorities could not be kept aside", "project", project, "err", err)
		}
		return out, nil
	}
	for id, rec := range f.Campaigns {
		var c campaignPriority
		if json.Unmarshal(rec, &c) != nil || !recordIDRe.MatchString(id) || !slices.Contains(campaignClasses, c.Class) ||
			(c.Priority != nil && (*c.Priority < minCampaignPriority || *c.Priority > maxCampaignPriority)) {
			s.log.Warn("campaign priority unreadable, ignoring it", "project", project, "campaign", id)
			continue
		}
		out[id] = &c
	}
	return out, nil
}

// priorityOf returns how a project's tasks rank by their campaigns' priorities (see the top of the
// file). Holds s.mu.
func (s *taskStore) priorityOf(project string, p *projectTasks) func(*Task) int {
	var labels []string
	if s.campaignLabels != nil {
		labels = s.campaignLabels(project)
	}
	if len(p.prio) == 0 || len(labels) == 0 {
		return func(*Task) int { return 0 }
	}
	return func(t *Task) int {
		best, found := 0, false
		for _, id := range taskCampaigns(t.Labels, labels) {
			if c := p.prio[id]; c != nil && (!found || c.effective() > best) {
				best, found = c.effective(), true
			}
		}
		return best
	}
}

// claimOrder sorts queued tasks into the claim order (see the top of the file); prio is the task's
// campaign priority (priorityOf).
func claimOrder(ts []*Task, prio func(*Task) int) {
	pr := make(map[*Task]int, len(ts))
	for _, t := range ts {
		pr[t] = prio(t)
	}
	sort.Slice(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if a.Requeued != b.Requeued {
			return a.Requeued
		}
		if pr[a] != pr[b] {
			return pr[a] > pr[b]
		}
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.Seq < b.Seq
	})
}

// priorityIn is the body of a priority's PUT. Priority: absent, kept (a new record: the class's
// default); null, the class's default; a number, that.
type priorityIn struct {
	Priority json.RawMessage `json:"priority"`
	Class    string          `json:"class"`
	By       string          `json:"by"`
	Reason   string          `json:"reason"`
}

// priorityWho is the body of a priority's DELETE.
type priorityWho struct {
	By     string `json:"by"`
	Reason string `json:"reason"`
}

// checkWho checks who made a change and why: both are logged and kept, so nothing key-shaped.
func checkWho(by, reason string) error {
	err := checkID("by", by)
	if err == nil && publicSecret.MatchString(by) {
		err = errors.New("by: looks like a key; name who made the change")
	}
	return errors.Join(err, checkText("reason", reason, maxPriorityReason))
}

// priorityView is a campaign's priority as the API shows it.
type priorityView struct {
	Campaign string `json:"campaign"`
	Class    string `json:"class"`
	Priority int    `json:"priority"` // the one claims use
	// Source: "set" (the record's number), "class" (the record's class's default) or "none" (no
	// record: 0, as before priorities).
	Source  string           `json:"source"`
	SetAt   *time.Time       `json:"set_at,omitempty"`
	SetBy   string           `json:"set_by,omitempty"`
	Changes []priorityChange `json:"changes,omitempty"`
	// Queued: the project's queued tasks that belong to the campaign now.
	Queued int `json:"queued"`
}

// queuedByCampaign counts a project's queued tasks per campaign, in one pass. Holds s.mu.
func (s *taskStore) queuedByCampaign(project string, p *projectTasks) map[string]int {
	out := map[string]int{}
	var labels []string
	if s.campaignLabels != nil {
		labels = s.campaignLabels(project)
	}
	if len(labels) == 0 {
		return out
	}
	for _, t := range p.byID {
		if t.State == TaskQueued {
			for _, id := range taskCampaigns(t.Labels, labels) {
				out[id]++
			}
		}
	}
	return out
}

// priorityView shows a campaign's record (nil: none) with its queued tasks (queuedByCampaign).
// Holds s.mu.
func (s *taskStore) priorityView(p *projectTasks, id string, queued map[string]int) *priorityView {
	v := &priorityView{Campaign: id, Class: classFromID(id), Source: "none"}
	if c := p.prio[id]; c != nil {
		at := c.SetAt
		v.Class, v.Priority, v.SetAt, v.SetBy = c.Class, c.effective(), &at, c.SetBy
		v.Changes = slices.Clone(c.Changes)
		v.Source = "class"
		if c.Priority != nil {
			v.Source = "set"
		}
	}
	v.Queued = queued[id]
	return v
}

// campaignPriority returns a campaign's priority, record or not.
func (s *taskStore) campaignPriority(project, id string) (*priorityView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.open(project)
	if err != nil {
		return nil, err
	}
	return s.priorityView(p, id, s.queuedByCampaign(project, p)), nil
}

// priorities returns every record of a project, by campaign id.
func (s *taskStore) priorities(project string) ([]*priorityView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.open(project)
	if err != nil {
		return nil, err
	}
	out := []*priorityView{}
	queued := s.queuedByCampaign(project, p)
	for _, id := range slices.Sorted(maps.Keys(p.prio)) {
		out = append(out, s.priorityView(p, id, queued))
	}
	return out, nil
}

// savePriorities writes a project's records as next; on success they are the project's. Holds s.mu.
func (s *taskStore) savePriorities(project string, p *projectTasks, next map[string]*campaignPriority) error {
	if _, err := s.put(project, s.dir, s.priorityName(project), priorityFile{Campaigns: next}); err != nil {
		return err
	}
	p.prio = next
	return nil
}

// setCampaignPriority creates or changes a campaign's record (in checked by the caller, priority
// decoded). It reports whether anything changed; an unchanged record is not written.
func (s *taskStore) setCampaignPriority(project, id string, in *priorityIn, prio *int, clear bool) (*priorityView, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, false, err
	}
	old := p.prio[id]
	n := &campaignPriority{}
	if old != nil {
		*n = *old
	} else {
		if len(p.prio) >= maxPriorityRecords {
			return nil, false, terr(http.StatusConflict, "at most %d campaign priorities per project", maxPriorityRecords)
		}
		n.Class = classFromID(id)
	}
	if in.Class != "" {
		n.Class = in.Class
	}
	switch {
	case clear:
		n.Priority = nil
	case prio != nil:
		v := *prio
		n.Priority = &v
	}
	if old != nil && old.Class == n.Class && samePriority(old.Priority, n.Priority) {
		return s.priorityView(p, id, s.queuedByCampaign(project, p)), false, nil
	}
	at := now.UTC().Truncate(time.Second)
	n.SetAt, n.SetBy = at, in.By
	n.Changes = append(slices.Clone(n.Changes), priorityChange{At: at, By: in.By, Class: n.Class, Priority: n.Priority, Reason: in.Reason})
	if k := len(n.Changes) - maxPriorityChanges; k > 0 {
		n.Changes = n.Changes[k:]
	}
	next := maps.Clone(p.prio)
	if next == nil {
		next = map[string]*campaignPriority{}
	}
	next[id] = n
	if err := s.savePriorities(project, p, next); err != nil {
		return nil, false, err
	}
	was := "none"
	if old != nil {
		was = fmt.Sprint(old.effective())
	}
	s.log.Info("campaign priority set", "project", project, "campaign", id, "class", n.Class, "priority", n.effective(),
		"explicit", n.Priority != nil, "was", was, "by", in.By, "reason", in.Reason)
	return s.priorityView(p, id, s.queuedByCampaign(project, p)), true, nil
}

func samePriority(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// clearCampaignPriority removes a campaign's record: its tasks rank as before priorities (0).
func (s *taskStore) clearCampaignPriority(project, id string, who *priorityWho) (*priorityView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.open(project)
	if err != nil {
		return nil, err
	}
	old := p.prio[id]
	if old == nil {
		return nil, terr(http.StatusNotFound, "campaign %s has no priority record", id)
	}
	next := maps.Clone(p.prio)
	delete(next, id)
	if err := s.savePriorities(project, p, next); err != nil {
		return nil, err
	}
	s.log.Info("campaign priority cleared", "project", project, "campaign", id, "was", old.effective(),
		"by", who.By, "reason", who.Reason)
	return s.priorityView(p, id, s.queuedByCampaign(project, p)), nil
}

// setOrder changes an open task's order. The order it was created with stays the one a repeated
// create compares (Task.PostedOrder).
func (s *taskStore) setOrder(project, id string, order int, who *priorityWho) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, now, err := s.open(project)
	if err != nil {
		return nil, err
	}
	t, ok := p.byID[id]
	switch {
	case !ok:
		return nil, terr(http.StatusNotFound, "no task %s", id)
	case finished(t.State):
		return nil, terr(http.StatusConflict, "task %s is %s already", id, t.State)
	}
	if order != t.Order {
		was := t.Order
		if t.PostedOrder == nil {
			t.PostedOrder = &was
		}
		note := fmt.Sprintf("%d -> %d by %s", was, order, who.By)
		if who.Reason != "" {
			note += ": " + who.Reason
		}
		t.Order = order
		t.event(now, "order", "", note)
		if err := s.save(t); err != nil {
			return nil, err
		}
		s.log.Info("task order set", "project", project, "task", id, "order", order, "was", was, "by", who.By, "reason", who.Reason)
	}
	return t.view(false), nil
}

// priorityAPI serves the endpoints above, over the gateway's task store and project table (its own
// type: TestGatewayRatchets).
type priorityAPI struct{ g *Gateway }

// campaignLabels is a project's campaign labels: campaign_labels, else campaign_auto_finish's.
func (a priorityAPI) campaignLabels(project string) []string {
	if t := a.g.projects.Load(); t != nil && t.byID[project] != nil {
		p := t.byID[project]
		if len(p.CampaignLabels) > 0 {
			return p.CampaignLabels
		}
		if p.CampaignAutoFinish != nil {
			return p.CampaignAutoFinish.Labels
		}
	}
	return nil
}

// priorityCampaign checks a campaign id in a path (404 otherwise).
func priorityCampaign(w http.ResponseWriter, cid string) bool {
	if !publicRef(recordIDRe, cid) {
		apiError(w, http.StatusNotFound, "no such campaign: 1-64 letters, digits, '.', '_' or '-'")
		return false
	}
	return true
}

func (a priorityAPI) handlePriorityList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.g.tasksReader(w, r, id) {
		return
	}
	ps, err := a.g.tasks.priorities(id)
	if err != nil {
		taskError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"project": id, "labels": nonNil(a.campaignLabels(id)),
		"class_priority": classPriority, "priorities": ps})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (a priorityAPI) handlePriorityGet(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.g.tasksReader(w, r, id) || !priorityCampaign(w, cid) {
		return
	}
	v, err := a.g.tasks.campaignPriority(id, cid)
	if err != nil {
		taskError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"priority": v})
}

// handlePriorityPut creates or changes a campaign's priority record (project key).
func (a priorityAPI) handlePriorityPut(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.g.projectFor(w, r, id) || !priorityCampaign(w, cid) {
		return
	}
	var in priorityIn
	if !decodeTaskBody(w, r, maxPriorityBody, &in) {
		return
	}
	errs := []error{checkWho(in.By, in.Reason)}
	if in.Class != "" && !slices.Contains(campaignClasses, in.Class) {
		errs = append(errs, fmt.Errorf("class: %s", strings.Join(campaignClasses, ", ")))
	}
	var prio *int
	clear := false
	switch raw := strings.TrimSpace(string(in.Priority)); raw {
	case "":
	case "null":
		clear = true
	default:
		var v int
		if err := json.Unmarshal(in.Priority, &v); err != nil || v < minCampaignPriority || v > maxCampaignPriority {
			errs = append(errs, fmt.Errorf("priority: an integer from %d to %d (higher is claimed first), or null for the class's default",
				minCampaignPriority, maxCampaignPriority))
		} else {
			prio = &v
		}
	}
	if err := errors.Join(errs...); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	v, changed, err := a.g.tasks.setCampaignPriority(id, cid, &in, prio, clear)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": changed, "priority": v})
}

// handlePriorityDelete removes a campaign's priority record (project key).
func (a priorityAPI) handlePriorityDelete(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.g.projectFor(w, r, id) || !priorityCampaign(w, cid) {
		return
	}
	var who priorityWho
	if !decodeTaskBody(w, r, maxPriorityBody, &who) {
		return
	}
	if err := checkWho(who.By, who.Reason); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	v, err := a.g.tasks.clearCampaignPriority(id, cid, &who)
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": true, "priority": v})
}

// handleTaskOrder changes an open task's order (project key).
func (a priorityAPI) handleTaskOrder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.g.projectFor(w, r, id) {
		return
	}
	var body struct {
		Order  *int   `json:"order"`
		By     string `json:"by"`
		Reason string `json:"reason"`
	}
	if !decodeTaskBody(w, r, maxTaskControlBody, &body) {
		return
	}
	err := checkWho(body.By, body.Reason)
	if body.Order == nil || *body.Order < -maxTaskOrder || *body.Order > maxTaskOrder {
		err = errors.Join(err, fmt.Errorf("order: %d to %d (lower is claimed first)", -maxTaskOrder, maxTaskOrder))
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	t, err := a.g.tasks.setOrder(id, r.PathValue("task"), *body.Order, &priorityWho{By: body.By, Reason: body.Reason})
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State, "order": t.Order})
}

func (a priorityAPI) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/projects/{id}/priorities", a.handlePriorityList)
	mux.HandleFunc("GET /v1/projects/{id}/campaigns/{campaign}/priority", a.handlePriorityGet)
	mux.HandleFunc("PUT /v1/projects/{id}/campaigns/{campaign}/priority", a.handlePriorityPut)
	mux.HandleFunc("DELETE /v1/projects/{id}/campaigns/{campaign}/priority", a.handlePriorityDelete)
	mux.HandleFunc("POST /v1/projects/{id}/tasks/{task}/order", a.handleTaskOrder)
}
