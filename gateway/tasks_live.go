// The gateway's side of the live counts of a running task's model calls (internal/taskq, live.go):
// the relay says when a call that named a task starts and ends, and which node served it.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

// taskNodeLabel is node's pseudonym in project: "n" and 16 hex digits of a keyed hash under the
// session secret. The same node gets the same label in the same project while the secret stays (a
// rotated secret starts new labels). "" without a secret (accounts off): a hash under a known key
// could be matched against guessed node ids.
func taskNodeLabel(secret, project, node string) string {
	if secret == "" || node == "" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("task-node|" + project + "|" + node))
	return "n" + hex.EncodeToString(m.Sum(nil)[:8])
}

// liveStart counts a relayed request as in flight for the task it names, when its project publishes
// its queue (as countLive); the returned func ends it. A nil a (a Gateway not built by New) counts
// nothing.
func (a *scienceAPI) liveStart(req *chatReq) (end func()) {
	if a == nil || req.task == "" || req.project == "" || a.tasks == nil {
		return func() {}
	}
	if pt := a.projects.Load(); pt == nil || pt.byID[req.project] == nil || !pt.byID[req.project].PublicQueue {
		return func() {}
	}
	return a.tasks.LiveBegin(req.project, req.task)
}

// countLive counts a relayed call's metered record for the task its request named, when the call
// ended ok and the task's project publishes its queue. A nil a counts nothing (liveStart).
func (a *scienceAPI) countLive(req *chatReq, rec *usageRecord) {
	if a == nil || rec.Outcome != "ok" || req.task == "" || req.project == "" || a.tasks == nil {
		return
	}
	if pt := a.projects.Load(); pt == nil || pt.byID[req.project] == nil || !pt.byID[req.project].PublicQueue {
		return
	}
	a.tasks.NoteLive(req.project, req.task, rec.Usage, rec.Time, taskq.Call{At: rec.Time.UTC(), Ms: max(rec.Usage.DurationMs, 0),
		Model: rec.Model, Node: taskNodeLabel(a.acfg.SessionSecret, req.project, rec.Node)})
}
