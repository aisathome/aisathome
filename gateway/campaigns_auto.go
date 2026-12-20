// Campaigns that finish by themselves: for a project with campaign_auto_finish, the gateway finishes
// a running campaign once its work is over, and reopens a finished one that gets new work.
//
// Which tasks belong to a campaign is the project's own naming: the config names the task labels
// whose value is a campaign's id (prove2me: "trial" on its proof tasks, "campaign" on its submission
// tasks). A task with none of them belongs to no campaign; a task made before labels has none.
//
// The sweep (every campaignSweepEvery) finishes a running campaign when
//
//   - none of its tasks is queued or leased,
//   - at least one of its tasks has finished (done, failed or cancelled),
//   - the last of them ended at least idle_hours ago (default 6), and
//   - the campaign itself has not changed for idle_hours either (so a campaign the project has just
//     put back to running, by hand or with a new plan, is not finished under it).
//
// Its ended_at is the last task's end (a done task's result finished_at, else the time the task
// ended), never before its started_at; its updated_at is the sweep's time. A submission is an
// ordinary task, so one that is still queued or leased keeps its campaign open. A campaign the sweep
// has read and that changes before the sweep writes is left alone (the write is conditional on
// updated_at), and a campaign that is preparing is never touched.
//
// Reopening: a task created (a new one, or one that replaced a cancelled task that never ran with repost_cancelled; a
// repeated create changes nothing) whose labels name a
// finished campaign of the project puts that campaign back to running and clears its ended_at
// (started_at stays); the sweep finishes it again once that work is over. The sweep and the reopen
// are serialised, so a task created while a sweep runs either keeps the campaign open (the sweep saw
// it) or reopens it right after (it did not). A failed reopen is logged; the task stands.
//
// Except a task whose role is one of keep_finished_roles (prove2me: "submit"): it belongs to its
// campaigns as any task does (while one runs, the task keeps it open and its end counts for ended_at),
// but it never reopens a finished one, which keeps its status and its ended_at. Such a task adds an
// after-the-fact step to finished work (a late resubmission of a proof the campaign already made); its
// outcome reaches the campaign as an external result, which does not touch the campaign's status. A
// task with any other role (a late proof task) still reopens it: that is new work for the campaign.
// Such a task created while the campaign is running and idle can land between the sweep's read of the
// queue and its write: the campaign is then finished at the earlier end with that task still open,
// which is the outcome the role asks for (a moment earlier, the task would have kept it open).
//
// Finishing by hand (PATCH {"status": "finished"}) still works and is an override: the sweep only
// ever finishes running campaigns, and only the next new task reopens one.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

// campaignSweepEvery: how often idle campaigns are looked for; the idle time is hours, so a few
// minutes late is fine. Config.CampaignSweepEvery replaces it in tests.
const campaignSweepEvery = 5 * time.Minute

const (
	// defaultAutoFinishIdle: a campaign_auto_finish without idle_hours.
	defaultAutoFinishIdle = 6 * time.Hour
	// maxAutoFinishIdleHours bounds idle_hours (30 days).
	maxAutoFinishIdleHours = 720
	// maxAutoFinishLabels bounds campaign_auto_finish.labels.
	maxAutoFinishLabels = 4
	// maxKeepFinishedRoles bounds campaign_auto_finish.keep_finished_roles.
	maxKeepFinishedRoles = 8
)

// keepRoleRe: a role in keep_finished_roles (as a task's public role is, taskq).
var keepRoleRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// check validates a project's campaign_auto_finish.
func (a *CampaignAutoFinish) check() error {
	if len(a.Labels) == 0 || len(a.Labels) > maxAutoFinishLabels {
		return fmt.Errorf("labels: 1 to %d label names", maxAutoFinishLabels)
	}
	for i, l := range a.Labels {
		if !taskq.LabelKeyRe.MatchString(l) || slices.Contains(a.Labels[:i], l) {
			return fmt.Errorf("labels: %q: a label name (lower-case letters, digits and _, a letter first), once", l)
		}
	}
	if len(a.KeepFinishedRoles) > maxKeepFinishedRoles {
		return fmt.Errorf("keep_finished_roles: at most %d roles", maxKeepFinishedRoles)
	}
	for i, r := range a.KeepFinishedRoles {
		if !keepRoleRe.MatchString(r) || slices.Contains(a.KeepFinishedRoles[:i], r) {
			return fmt.Errorf("keep_finished_roles: %q: a task role (lower-case letters, digits, _ and -, a letter first), once", r)
		}
	}
	if math.IsNaN(a.IdleHours) || a.IdleHours < 0 || a.IdleHours > maxAutoFinishIdleHours {
		return fmt.Errorf("idle_hours: more than 0, at most %d (0: %g)", maxAutoFinishIdleHours, defaultAutoFinishIdle.Hours())
	}
	return nil
}

// idle is how long a campaign's tasks must have been idle before it is finished.
func (a *CampaignAutoFinish) idle() time.Duration {
	if a.IdleHours == 0 {
		return defaultAutoFinishIdle
	}
	return time.Duration(a.IdleHours * float64(time.Hour))
}

// autoFinish is a project's campaign_auto_finish, or nil.
func (a *scienceAPI) autoFinish(project string) *CampaignAutoFinish {
	if t := a.projects.Load(); t != nil && t.byID[project] != nil {
		return t.byID[project].CampaignAutoFinish
	}
	return nil
}

// runningCampaigns returns a project's running campaigns (without items and counts).
func (s *scienceDB) runningCampaigns(project string) ([]*Campaign, error) {
	ctx, cancel := scienceCtx()
	defer cancel()
	rows, err := s.db.QueryContext(ctx, `SELECT `+campaignCols+` FROM campaigns WHERE project = ? AND status = ?`, project, CampaignRunning)
	if err != nil {
		return nil, s.fail("running campaigns", project, err)
	}
	var out []*Campaign
	for rows.Next() {
		c, err := scanCampaign(project, rows)
		if err != nil {
			rows.Close()
			return nil, s.fail("running campaigns: scan", project, err)
		}
		out = append(out, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, s.fail("running campaigns: rows", project, err)
	}
	return out, nil
}

// finishCampaign finishes a running campaign that has not changed since updated, ended at end; it
// reports whether it did (false: it changed or is not running any more).
func (s *scienceDB) finishCampaign(project, id string, end, updated, now time.Time) (bool, error) {
	ctx, cancel := scienceCtx()
	defer cancel()
	res, err := s.db.ExecContext(ctx, `UPDATE campaigns SET status = ?, ended_at = ?, updated_at = ?
		WHERE project = ? AND id = ? AND status = ? AND updated_at = ?`,
		CampaignFinished, fmtTime(end), fmtTime(now), project, id, CampaignRunning, fmtTime(updated))
	if err != nil {
		return false, s.fail("finish campaign", project, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, s.fail("finish campaign: rows", project, err)
	}
	return n > 0, nil
}

// reopenCampaigns puts those of the given campaigns that are finished back to running, without an
// ended_at (started_at stays, or is now when it had none), and returns their ids.
func (s *scienceDB) reopenCampaigns(project string, ids []string, now time.Time) ([]string, error) {
	ctx, cancel := scienceCtx()
	defer cancel()
	var out []string
	for _, id := range ids {
		res, err := s.db.ExecContext(ctx, `UPDATE campaigns SET status = ?, ended_at = NULL, started_at = COALESCE(started_at, ?),
			updated_at = ? WHERE project = ? AND id = ? AND status = ?`,
			CampaignRunning, fmtTime(now), fmtTime(now), project, id, CampaignFinished)
		if err != nil {
			return out, s.fail("reopen campaign", project, err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return out, s.fail("reopen campaign: rows", project, err)
		} else if n > 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

// sweepCampaigns finishes the idle running campaigns of every project with campaign_auto_finish
// (see the top of the file), at now.
func (a *scienceAPI) sweepCampaigns(now time.Time) {
	t := a.projects.Load()
	if t == nil {
		return
	}
	a.campMu.Lock()
	defer a.campMu.Unlock()
	for _, id := range t.ids {
		if af := t.byID[id].CampaignAutoFinish; af != nil {
			a.finishIdleCampaigns(id, af, now)
		}
	}
}

// finishIdleCampaigns finishes a project's idle running campaigns. Holds a.campMu.
func (a *scienceAPI) finishIdleCampaigns(project string, af *CampaignAutoFinish, now time.Time) {
	cs, err := a.sci.runningCampaigns(project)
	if err != nil || len(cs) == 0 {
		return // a failure is logged by the science database
	}
	work, err := a.tasks.CampaignWork(project, af.Labels)
	if err != nil {
		a.log.Warn("campaign sweep: the task queue cannot be read; campaigns left as they are", "project", project, "err", err)
		return
	}
	idle := af.idle()
	for _, c := range cs {
		w := work[c.ID]
		if w == nil || w.Open > 0 || w.Finished == 0 || now.Sub(w.LastEnd) < idle || now.Sub(c.UpdatedAt) < idle {
			continue
		}
		end := w.LastEnd.UTC().Truncate(time.Second)
		if c.StartedAt != nil && end.Before(*c.StartedAt) {
			end = *c.StartedAt
		}
		done, err := a.sci.finishCampaign(project, c.ID, end, c.UpdatedAt, now)
		if err != nil {
			return
		}
		if done {
			a.log.Info("campaign finished by itself", "project", project, "campaign", c.ID, "ended_at", fmtTime(end),
				"finished_tasks", w.Finished, "idle", idle.String())
		}
	}
}

// campaignTaskCreated reopens the finished campaigns a project's new task belongs to, for a project
// with campaign_auto_finish, unless the task's role is one of its keep_finished_roles. A failure is
// logged; the task stands.
func (a *scienceAPI) campaignTaskCreated(project, role string, labels map[string]string) {
	af := a.autoFinish(project)
	if af == nil || (role != "" && slices.Contains(af.KeepFinishedRoles, role)) {
		return
	}
	ids := taskq.Campaigns(labels, af.Labels)
	if len(ids) == 0 {
		return
	}
	a.campMu.Lock()
	defer a.campMu.Unlock()
	reopened, _ := a.sci.reopenCampaigns(project, ids, a.tasks.Now())
	if len(reopened) > 0 {
		a.log.Info("campaign reopened by a new task", "project", project, "campaigns", strings.Join(reopened, ","))
	}
}
