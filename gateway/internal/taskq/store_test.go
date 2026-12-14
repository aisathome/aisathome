// SPDX-License-Identifier: Apache-2.0
package taskq

import (
	"testing"
	"time"
)

// Each piece of evidence of a run alone keeps a cancelled task from being replaced.
func TestTaskCancelledUnrunStrict(t *testing.T) {
	t.Parallel()
	at := time.Now()
	base := func() *Task {
		return &Task{State: TaskCancelled, Events: []Event{{What: "created"}, {What: "max_tries"}, {What: "cancelled"}}}
	}
	if !cancelledUnrun(base()) {
		t.Fatal("a cancelled task that never ran")
	}
	for name, mark := range map[string]func(*Task){
		"queued":        func(t *Task) { t.State = TaskQueued },
		"tries":         func(t *Task) { t.Tries = 1 },
		"started":       func(t *Task) { t.StartedAt = &at },
		"lease":         func(t *Task) { t.Lease = &Lease{Worker: "w1"} },
		"result":        func(t *Task) { t.Result = &TaskResult{Outcome: "proved"} },
		"interruptions": func(t *Task) { t.Interruptions = 1 },
		"interrupted":   func(t *Task) { t.Interrupted = interruptGivenBack },
		"requeued":      func(t *Task) { t.Requeued = true },
		"prefer_worker": func(t *Task) { t.PreferWorker = "w1" },
		"prefer_until":  func(t *Task) { t.PreferUntil = &at },
		"live":          func(t *Task) { t.Live = &Live{} },
		"node_classes":  func(t *Task) { t.NodeClasses = []string{"volunteer"} },
		"compacted":     func(t *Task) { t.CompactedAt = &at },
		"claimed event": func(t *Task) { t.Events = append(t.Events, Event{What: "claimed"}) },
		"a worker":      func(t *Task) { t.Events[2].Worker = "w1" },
	} {
		tk := base()
		mark(tk)
		if cancelledUnrun(tk) {
			t.Errorf("%s: taken for a task that never ran", name)
		}
	}
}
