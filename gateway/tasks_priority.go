// The endpoints of campaign priority and of a task's order (internal/taskq, priority.go: what a
// priority is and how claims use it):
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
	"net/http"
	"slices"
	"strings"

	"github.com/aisathome/aisathome/gateway/internal/fieldcheck"
	"github.com/aisathome/aisathome/gateway/internal/routes"
	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

// priorityIn is the body of a priority's PUT. Priority: absent, kept (a new record: the class's
// default); null, the class's default; a number, that.
type priorityIn struct {
	Priority json.RawMessage `json:"priority"`
	Class    string          `json:"class"`
	By       string          `json:"by"`
	Reason   string          `json:"reason"`
}

// The bounds of a priority's request.
const (
	maxPriorityReason = 200
	maxPriorityBody   = 4 << 10
)

// priorityWho is the body of a priority's DELETE.
type priorityWho struct {
	By     string `json:"by"`
	Reason string `json:"reason"`
}

// checkWho checks who made a change and why: both are logged and kept, so nothing key-shaped.
func checkWho(by, reason string) error {
	err := fieldcheck.ID("by", by)
	if err == nil && fieldcheck.PublicSecret.MatchString(by) {
		err = errors.New("by: looks like a key; name who made the change")
	}
	return errors.Join(err, fieldcheck.Text("reason", reason, maxPriorityReason))
}

// campaignLabels is a project's campaign labels: campaign_labels, else campaign_auto_finish's.
func (a *scienceAPI) campaignLabels(project string) []string {
	return campaignLabels(a.projects.Load(), project)
}

// campaignLabels is the campaign labels of a project of t, the gateway's project table (nil: none).
func campaignLabels(t *projectTable, project string) []string {
	if t != nil && t.byID[project] != nil {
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

func (a *scienceAPI) handlePriorityList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.tasksReader(w, r, id) {
		return
	}
	ps, err := a.tasks.Priorities(id)
	if err != nil {
		taskError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"project": id, "labels": nonNil(a.campaignLabels(id)),
		"class_priority": taskq.ClassPriority, "priorities": ps})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (a *scienceAPI) handlePriorityGet(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.tasksReader(w, r, id) || !priorityCampaign(w, cid) {
		return
	}
	v, err := a.tasks.CampaignPriority(id, cid)
	if err != nil {
		taskError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"priority": v})
}

// handlePriorityPut creates or changes a campaign's priority record (project key).
func (a *scienceAPI) handlePriorityPut(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.host.projectFor(w, r, id) || !priorityCampaign(w, cid) {
		return
	}
	var in priorityIn
	if !decodeTaskBody(w, r, maxPriorityBody, &in) {
		return
	}
	errs := []error{checkWho(in.By, in.Reason)}
	if in.Class != "" && !slices.Contains(taskq.CampaignClasses, in.Class) {
		errs = append(errs, fmt.Errorf("class: %s", strings.Join(taskq.CampaignClasses, ", ")))
	}
	var prio *int
	clear := false
	switch raw := strings.TrimSpace(string(in.Priority)); raw {
	case "":
	case "null":
		clear = true
	default:
		var v int
		if err := json.Unmarshal(in.Priority, &v); err != nil || v < taskq.MinCampaignPriority || v > taskq.MaxCampaignPriority {
			errs = append(errs, fmt.Errorf("priority: an integer from %d to %d (higher is claimed first), or null for the class's default",
				taskq.MinCampaignPriority, taskq.MaxCampaignPriority))
		} else {
			prio = &v
		}
	}
	if err := errors.Join(errs...); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	v, changed, err := a.tasks.SetCampaignPriority(id, cid, in.Class, prio, clear, taskq.Who{By: in.By, Reason: in.Reason})
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": changed, "priority": v})
}

// handlePriorityDelete removes a campaign's priority record (project key).
func (a *scienceAPI) handlePriorityDelete(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("campaign")
	if !a.host.projectFor(w, r, id) || !priorityCampaign(w, cid) {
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
	v, err := a.tasks.ClearCampaignPriority(id, cid, taskq.Who(who))
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"changed": true, "priority": v})
}

// handleTaskOrder changes an open task's order (project key).
func (a *scienceAPI) handleTaskOrder(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.host.projectFor(w, r, id) {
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
	if body.Order == nil || *body.Order < -taskq.MaxTaskOrder || *body.Order > taskq.MaxTaskOrder {
		err = errors.Join(err, fmt.Errorf("order: %d to %d (lower is claimed first)", -taskq.MaxTaskOrder, taskq.MaxTaskOrder))
	}
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	t, err := a.tasks.SetOrder(id, r.PathValue("task"), *body.Order, taskq.Who{By: body.By, Reason: body.Reason})
	if err != nil {
		taskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": t.State, "order": t.Order})
}

func (a *scienceAPI) priorityRoutes(rt *routes.Table) {
	rt.Handle("GET /v1/projects/{id}/priorities", routes.ProjectKey, a.handlePriorityList)
	rt.Handle("GET /v1/projects/{id}/campaigns/{campaign}/priority", routes.ProjectKey, a.handlePriorityGet)
	rt.Handle("PUT /v1/projects/{id}/campaigns/{campaign}/priority", routes.ProjectKey, a.handlePriorityPut)
	rt.Handle("DELETE /v1/projects/{id}/campaigns/{campaign}/priority", routes.ProjectKey, a.handlePriorityDelete)
	rt.Handle("POST /v1/projects/{id}/tasks/{task}/order", routes.ProjectKey, a.handleTaskOrder)
}
