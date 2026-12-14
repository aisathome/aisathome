// A task's campaigns: the campaigns a task belongs to by the project's own label names, and what a
// campaign's tasks are doing, for the gateway's campaigns that finish by themselves.
//
// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"regexp"
	"slices"
	"time"
)

// CampaignIDRe: a campaign's id ("t8", "p2m-3ad60f"), as a task's label names it and as a priority
// record is kept under it.
var CampaignIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Campaigns: the campaign ids a task's labels name under the given label names, each once; a
// value that is no campaign id names none.
func Campaigns(labels map[string]string, names []string) []string {
	var out []string
	for _, n := range names {
		if v := labels[n]; v != "" && CampaignIDRe.MatchString(v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// taskEnd is when a finished task ended: its result's finished_at, else its last change (as the
// public views show it, public.go).
func taskEnd(t *Task) time.Time {
	if t.Result != nil && !t.Result.FinishedAt.IsZero() {
		return t.Result.FinishedAt
	}
	return t.UpdatedAt
}

// CampaignWork is what a campaign's tasks are doing: how many are open (queued or leased), how many
// have finished, and the latest end of the finished ones.
type CampaignWork struct {
	Open, Finished int
	LastEnd        time.Time
}

// CampaignWork returns, per campaign named by the given labels, its tasks' work in a project's queue.
func (s *Store) CampaignWork(project string, labels []string) (map[string]*CampaignWork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, _, err := s.open(project)
	if err != nil {
		return nil, err
	}
	out := map[string]*CampaignWork{}
	for _, t := range p.byID {
		for _, id := range Campaigns(t.Labels, labels) {
			w := out[id]
			if w == nil {
				w = &CampaignWork{}
				out[id] = w
			}
			if !Finished(t.State) {
				w.Open++
				continue
			}
			w.Finished++
			if end := taskEnd(t); end.After(w.LastEnd) {
				w.LastEnd = end
			}
		}
	}
	return out, nil
}
