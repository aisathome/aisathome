// The HTTP endpoints of campaigns and external results (campaigns.go), and the projects' heartbeats
// with their watchdog (internal/heartbeat): a project's scheduled job posts one each time it runs,
// and the heartbeats its config watches raise a health warning (health.go) and mail its notify address
// while one is late, or reports a low lead with no campaign created since.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/heartbeat"
	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

// projectLinks is a project's public_links.
func (a *scienceAPI) projectLinks(project string) []string {
	if t := a.projects.Load(); t != nil && t.byID[project] != nil {
		return t.byID[project].PublicLinks
	}
	return nil
}

// scienceReader allows anyone for a project with public_queue, else the project's key or an
// admin's session (tasksReader).
func (a *scienceAPI) scienceReader(w http.ResponseWriter, r *http.Request, id string) bool {
	t := a.projects.Load()
	if t == nil || t.byID[id] == nil {
		apiError(w, http.StatusNotFound, "no such project")
		return false
	}
	if t.byID[id].PublicQueue {
		return true
	}
	return a.tasksReader(w, r, id)
}

// readHeaders: a public project's reads may be cached for a few seconds; another's are its own.
func (a *scienceAPI) readHeaders(w http.ResponseWriter, project string) {
	cc := "no-store"
	if t := a.projects.Load(); t != nil && t.byID[project] != nil && t.byID[project].PublicQueue {
		cc = "public, max-age=15"
	}
	w.Header().Set("Cache-Control", cc)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func listLimit(w http.ResponseWriter, v string, def, hi int) (int, bool) {
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > hi {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("limit: 1 to %d", hi))
		return 0, false
	}
	return n, true
}

func (a *scienceAPI) handleCampaignList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.scienceReader(w, r, id) {
		return
	}
	q := r.URL.Query()
	limit, ok := listLimit(w, q.Get("limit"), campaignsListDefault, campaignsListMax)
	if !ok {
		return
	}
	after := q.Get("after")
	if _, _, ok := splitCursor(after, recordIDRe); after != "" && !ok {
		apiError(w, http.StatusBadRequest, "after: the next of the page before")
		return
	}
	cs, next, err := a.sci.campaigns(id, limit, after)
	if err != nil {
		taskError(w, err)
		return
	}
	a.readHeaders(w, id)
	writeJSON(w, http.StatusOK, map[string]any{"project": id, "campaigns": cs, "next": next})
}

func (a *scienceAPI) handleCampaignGet(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.scienceReader(w, r, id) {
		return
	}
	if !recordIDRe.MatchString(cid) {
		apiError(w, http.StatusNotFound, "no such campaign")
		return
	}
	c, err := a.sci.campaign(id, cid)
	if err != nil {
		taskError(w, err)
		return
	}
	if c == nil {
		apiError(w, http.StatusNotFound, "no such campaign")
		return
	}
	a.readHeaders(w, id)
	writeJSON(w, http.StatusOK, map[string]any{"campaign": c})
}

// handleCampaignPut creates or replaces a campaign (project key): 201 created, 200 otherwise. With
// If-None-Match: * it only creates: 412 when the campaign exists, which then stays as it was.
func (a *scienceAPI) handleCampaignPut(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.host.projectFor(w, r, id) {
		return
	}
	if !publicRef(recordIDRe, cid) {
		apiError(w, http.StatusBadRequest, "campaign: 1-64 letters, digits, '.', '_' or '-', nothing key-shaped")
		return
	}
	inm, createOnly := r.Header["If-None-Match"]
	if createOnly && (len(inm) != 1 || strings.TrimSpace(inm[0]) != "*") {
		apiError(w, http.StatusBadRequest, "If-None-Match: only * (create, never replace) is supported")
		return
	}
	var in campaignIn
	if !decodeTaskBody(w, r, maxCampaignBody, &in) {
		return
	}
	c := &Campaign{Project: id, ID: cid, Title: in.Title, Status: in.Status, StartedAt: in.StartedAt, EndedAt: in.EndedAt,
		Labels: in.Labels, Text: in.Text, Items: in.Items}
	if createOnly {
		stored, _, err := a.sci.createCampaign(c, a.projectLinks(id), time.Now())
		if err != nil {
			taskError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"created": true, "campaign": stored})
		return
	}
	a.writeCampaign(w, c, nil)
}

// handleCampaignPatch changes some of a campaign's fields (project key).
func (a *scienceAPI) handleCampaignPatch(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.host.projectFor(w, r, id) {
		return
	}
	if !recordIDRe.MatchString(cid) {
		apiError(w, http.StatusNotFound, "no such campaign")
		return
	}
	var p campaignPatch
	if !decodeTaskBody(w, r, maxCampaignBody, &p) {
		return
	}
	a.writeCampaign(w, &Campaign{Project: id, ID: cid}, &p)
}

func (a *scienceAPI) writeCampaign(w http.ResponseWriter, c *Campaign, p *campaignPatch) {
	stored, created, err := a.sci.putCampaign(c, a.projectLinks(c.Project), time.Now(), p)
	if err != nil {
		taskError(w, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	writeJSON(w, code, map[string]any{"created": created, "campaign": stored})
}

func (a *scienceAPI) handleCampaignDelete(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.host.projectFor(w, r, id) {
		return
	}
	if !recordIDRe.MatchString(cid) {
		apiError(w, http.StatusNotFound, "no such campaign")
		return
	}
	if err := a.sci.deleteCampaign(id, cid); err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": cid})
}

func (a *scienceAPI) handleResultList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.scienceReader(w, r, id) {
		return
	}
	q := r.URL.Query()
	f := resultFilter{campaign: q.Get("campaign"), item: q.Get("item"), source: q.Get("source"), states: splitList(q.Get("state"))}
	switch {
	case f.campaign != "" && !recordIDRe.MatchString(f.campaign):
		apiError(w, http.StatusBadRequest, "campaign: a campaign's id")
		return
	case f.item != "" && !recordIDRe.MatchString(f.item):
		apiError(w, http.StatusBadRequest, "item: an item's id")
		return
	case f.source != "" && taskq.CheckKind("source", f.source) != nil:
		apiError(w, http.StatusBadRequest, "source: a source's name")
		return
	}
	for _, s := range f.states {
		if !slices.Contains(resultStates, s) {
			apiError(w, http.StatusBadRequest, "state: "+strings.Join(resultStates, ", "))
			return
		}
	}
	limit, ok := listLimit(w, q.Get("limit"), resultsListDefault, resultsListMax)
	if !ok {
		return
	}
	after := q.Get("after")
	if _, _, ok := splitCursor(after, resultIDRe); after != "" && !ok {
		apiError(w, http.StatusBadRequest, "after: the next of the page before")
		return
	}
	rs, counts, next, err := a.sci.results(id, f, limit, after)
	if err != nil {
		taskError(w, err)
		return
	}
	a.readHeaders(w, id)
	writeJSON(w, http.StatusOK, map[string]any{"project": id, "counts": counts, "results": rs, "next": next})
}

// handleResultPost creates or updates a result by (source, external_id) (project key): 201 created,
// 200 otherwise. The answer alone carries external_id.
func (a *scienceAPI) handleResultPost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return
	}
	var in resultIn
	if !decodeTaskBody(w, r, maxResultBody, &in) {
		return
	}
	if err := in.validate(a.projectLinks(id)); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, created, err := a.sci.putResult(id, &in, time.Now())
	if err != nil {
		taskError(w, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	writeJSON(w, code, map[string]any{"created": created, "result": res})
}

// handleResultPatch changes a result's reuse or labels by its public id (project key): 200, with
// "changed" false when it already was so. The answer is the public result (no external_id).
func (a *scienceAPI) handleResultPatch(w http.ResponseWriter, r *http.Request) {
	id, rid := r.PathValue("id"), r.PathValue("result")
	if !a.host.projectFor(w, r, id) {
		return
	}
	if !resultIDRe.MatchString(rid) {
		apiError(w, http.StatusNotFound, "no such result")
		return
	}
	var p resultPatch
	if !decodeTaskBody(w, r, maxResultBody, &p) {
		return
	}
	res, changed, err := a.sci.patchResult(id, rid, &p, a.projectLinks(id), time.Now())
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": changed, "result": res})
}

func (a *scienceAPI) handleResultDelete(w http.ResponseWriter, r *http.Request) {
	id, rid := r.PathValue("id"), r.PathValue("result")
	if !a.host.projectFor(w, r, id) {
		return
	}
	if !resultIDRe.MatchString(rid) {
		apiError(w, http.StatusNotFound, "no such result")
		return
	}
	if err := a.sci.deleteResult(id, rid); err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": rid})
}

func (a *scienceAPI) campaignRoutes(rt *routes.Table) {
	rt.Handle("GET /v1/projects/{id}/campaigns", routes.ProjectKey, a.handleCampaignList)
	rt.Handle("GET /v1/projects/{id}/campaigns/{campaign}", routes.ProjectKey, a.handleCampaignGet)
	rt.Handle("PUT /v1/projects/{id}/campaigns/{campaign}", routes.ProjectKey, a.handleCampaignPut)
	rt.Handle("PATCH /v1/projects/{id}/campaigns/{campaign}", routes.ProjectKey, a.handleCampaignPatch)
	rt.Handle("DELETE /v1/projects/{id}/campaigns/{campaign}", routes.ProjectKey, a.handleCampaignDelete)
	rt.Handle("GET /v1/projects/{id}/results", routes.ProjectKey, a.handleResultList)
	rt.Handle("POST /v1/projects/{id}/results", routes.ProjectKey, a.handleResultPost)
	rt.Handle("PATCH /v1/projects/{id}/results/{result}", routes.ProjectKey, a.handleResultPatch)
	rt.Handle("DELETE /v1/projects/{id}/results/{result}", routes.ProjectKey, a.handleResultDelete)
	rt.Handle("POST /v1/projects/{id}/heartbeat", routes.ProjectKey, a.handleHeartbeatPost)
}

// heartbeatSweepEvery: how often the watched heartbeats are checked for their mails.
const heartbeatSweepEvery = time.Minute

// handleHeartbeatPost serves POST /v1/projects/{id}/heartbeat (project key): {"name", "decision",
// "reason", "lead_h", "next_check_s"}. The latest of each name is kept, with when it came.
func (a *scienceAPI) handleHeartbeatPost(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
		return
	}
	var in heartbeat.In
	if !decodeTaskBody(w, r, heartbeat.MaxBody, &in) {
		return
	}
	if err := in.Validate(); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	b, err := a.beats.Put(id, in, time.Now())
	saved := true
	switch {
	case errors.Is(err, heartbeat.ErrTooSoon):
		w.Header().Set("Retry-After", "10")
		apiError(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, heartbeat.ErrTooMany):
		apiError(w, http.StatusConflict, err.Error())
		return
	case err != nil: // kept in memory, not on disk: a restart before the next write loses it
		a.log.Warn("saving heartbeats failed", "project", id, "err", err)
		saved = false
	}
	writeJSON(w, http.StatusOK, map[string]any{"stored": true, "saved": saved, "heartbeat": b})
}

// heartbeatRules are the heartbeats a project's config watches.
func (a *scienceAPI) heartbeatRules(project string) []heartbeat.Rule {
	if t := a.projects.Load(); t != nil && t.byID[project] != nil {
		return t.byID[project].Heartbeats
	}
	return nil
}

// heartbeatFindings is each watched heartbeat's finding at now ("" = fine). None for a gateway
// without the science endpoints (a test's).
func (a *scienceAPI) heartbeatFindings(project string, now time.Time) []heartbeat.Result {
	if a == nil || a.beats == nil {
		return nil
	}
	var out []heartbeat.Result
	since := func(t time.Time) (bool, error) { return a.sci.campaignCreatedSince(project, t) } // a failure is logged there
	for _, r := range a.heartbeatRules(project) {
		last := a.beats.Last(project, r.Name)
		f, err := r.Finding(last, a.beats.Started(), since, now)
		out = append(out, heartbeat.Result{Project: project, Rule: r, Finding: f, Unknown: err != nil, NeverReceived: last == nil})
	}
	return out
}

// heartbeatWarnings are the health warnings of a project's watched heartbeats at now.
func (a *scienceAPI) heartbeatWarnings(project string, now time.Time) []healthWarning {
	var out []healthWarning
	for _, f := range a.heartbeatFindings(project, now) {
		switch {
		case f.Unknown:
			out = append(out, healthWarning{Rule: ruleHeartbeat, Text: "Heartbeat " + f.Rule.Name + ": its lead cannot be checked (the science records cannot be read)."})
		case f.Finding != "":
			out = append(out, healthWarning{Rule: ruleHeartbeat, Text: f.Finding})
		}
	}
	return out
}

// sweepHeartbeats checks every project's watched heartbeats at now and sends the mails that are due:
// one when an incident starts, one a day while it holds, one when it clears. Without outgoing mail
// (accounts.email) the log says what would have gone out. The log never names the address.
func (a *scienceAPI) sweepHeartbeats(ctx context.Context, now time.Time) {
	t := a.projects.Load()
	if t == nil {
		return
	}
	var all []heartbeat.Result
	for _, id := range t.ids {
		all = append(all, a.heartbeatFindings(id, now)...)
	}
	for _, e := range a.beats.Sweep(all, now) {
		attrs := []any{"project", e.Project, "heartbeat", e.Name, "event", e.Kind, "since", fmtTime(e.Since)}
		if e.Kind == heartbeat.Recovered {
			a.log.Info("heartbeat incident over", attrs...)
		} else {
			a.log.Warn("heartbeat incident: "+e.Text, attrs...)
		}
		switch {
		case e.Notify == "":
		case a.notice == nil:
			a.log.Warn("heartbeat mail not sent: no outgoing mail is configured (accounts.email)", attrs...)
		default:
			if err := a.notice(ctx, e); err != nil {
				a.log.Warn("heartbeat mail not sent", append(attrs, "err", redactSMTP(err, e.Notify))...)
			}
		}
	}
}

// A project's scheduled job that creates campaigns by itself (prove2me's trial replenisher) labels
// each posted_by=replenisher, with its run id in run; one it gave up on it finishes with voided=<run>.
const (
	autoPostLabel, autoPostBy = "posted_by", "replenisher"
	autoPostsShown            = 10
)

// opsAutoPost is one campaign a scheduled job created, on the operations page.
type opsAutoPost struct {
	ID, Title, URL, Created, CreatedAt, Status, Run, Bundle string
	Voided                                                  string // the run that voided it, while it is finished
	Reopened                                                string // the run that voided it, when it ran again since
	Items                                                   int
}

// opsAutoPosts are the newest campaigns of the project that a scheduled job created, newest first;
// ok is false when the science records cannot be read. The labels shown passed the gateway's label
// checks (readLabels), and the link is the campaign's own read, which takes an admin's session.
func (a *scienceAPI) opsAutoPosts(project string, now time.Time) (out []opsAutoPost, ok bool) {
	if a == nil || a.sci == nil {
		return nil, true
	}
	cs, err := a.sci.campaignsLabelled(project, autoPostLabel, autoPostBy, autoPostsShown)
	if err != nil {
		return nil, false
	}
	for _, c := range cs {
		o := opsAutoPost{ID: c.ID, Title: c.Title, URL: "/v1/projects/" + project + "/campaigns/" + c.ID,
			Created: ago(now.Sub(c.CreatedAt)), CreatedAt: c.CreatedAt.UTC().Format("01-02 15:04"),
			Status: c.Status, Run: c.Labels["run"], Items: c.NItems}
		// The job voids only a campaign with nothing in it. A new task can reopen it (campaign_auto_finish)
		// and the idle sweep finish it again, both keeping the label: voided only while it is finished
		// and still empty.
		switch v, voided := c.Labels["voided"]; {
		case voided && c.Status == CampaignFinished && c.NItems == 0:
			o.Voided = v
		case voided:
			o.Reopened, o.Bundle = v, c.Labels["bundle"]
		default:
			o.Bundle = c.Labels["bundle"]
		}
		out = append(out, o)
	}
	return out, true
}

// opsHeartbeat is one heartbeat on the operations page: a watched one (received or not) or one
// received without a rule.
type opsHeartbeat struct {
	Name, Age, Decision, Reason, LeadH, Watch string
	Warn                                      bool
}

// opsHeartbeats are a project's heartbeats for the operations page: the watched ones in the
// config's order, then the others by name.
func (a *scienceAPI) opsHeartbeats(project string, now time.Time) []opsHeartbeat {
	if a == nil || a.beats == nil {
		return nil
	}
	latest, beats := a.beats.Latest(project), map[string]heartbeat.Beat{}
	for _, b := range latest {
		beats[b.Name] = b
	}
	row := func(name string) opsHeartbeat {
		o := opsHeartbeat{Name: name, Age: "none since the gateway started"}
		if b, ok := beats[name]; ok {
			o.Age, o.Decision, o.Reason = ago(now.Sub(b.ReceivedAt)), b.Decision, b.Reason
			if b.LeadH != nil {
				o.LeadH = fmt.Sprintf("%.1f h", *b.LeadH)
			}
			delete(beats, name)
		}
		return o
	}
	var out []opsHeartbeat
	for _, f := range a.heartbeatFindings(project, now) {
		o := row(f.Rule.Name)
		o.Watch, o.Warn = "at most "+f.Rule.MaxAge+" apart", f.Finding != "" || f.Unknown
		if f.Rule.MinLeadH != nil {
			o.Watch += fmt.Sprintf(", lead at least %.1f h", *f.Rule.MinLeadH)
		}
		if f.Rule.Notify == "" {
			o.Watch += ", no mail"
		}
		out = append(out, o)
	}
	for _, b := range latest {
		if _, ok := beats[b.Name]; ok {
			out = append(out, row(b.Name))
		}
	}
	return out
}
