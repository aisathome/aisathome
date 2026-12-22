// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bytes"
	"context"
	"regexp"
	"sync"
	"time"

	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/setup"
)

// An engine that cannot get the card's memory for the model or its context fails at every start
// while other programs hold that memory: a restart only fails again, and the volunteer is told no
// more than "exit status 1". So the first such failure before the pilot serves ends the pilot, with
// the reason ReasonGPUMemory and what other programs held on the card, and the task is postponed for
// memoryRetryAfter, as a slow card's is (postpone.go): the client gives the GPU to other projects and
// fetches no GPU work from this one meanwhile, instead of a pilot that fails again within a minute.
// On Linux the task then completes, and the next one tries again; on Windows the client runs it again.

// allocFailure matches the engine's lines (llama.cpp) for memory the card could not give it: CUDA's
// cudaMalloc and its errors, Vulkan's device allocations, and the model's, the context's and the
// compute graph's buffers on a GPU backend (CUDA0, Vulkan1). Not llama.cpp's "failed to allocate
// buffer for kv cache", which a buffer in the machine's RAM gives too: on the card, the backend's own
// line above comes first.
var allocFailure = regexp.MustCompile(`cudaMalloc failed: out of memory|CUDA error: out of memory|` +
	`ErrorOutOfDeviceMemory|[Dd]evice memory allocation of size \d+ failed|` +
	`(unable|failed) to allocate (CUDA|Vulkan)\d* buffer`)

// memoryRetryAfter is how long a task whose engine ran out of the card's memory is postponed: long
// enough for a game or another GPU task to end, short since loading the model again costs little.
const memoryRetryAfter = time.Hour

// allocWatchLine is the longest line allocWatch keeps whole; the rest of a longer one is not read.
const allocWatchLine = 4096

// allocWatch reads the engine's output, as a writer beside engine.log, for the first allocFailure line.
type allocWatch struct {
	mu   sync.Mutex
	part []byte // the line written so far
	line string // the first line that matched, fit for the public log; "" when none did
}

func (w *allocWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 && w.line == "" {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.part = append(w.part, p[:min(len(p), max(allocWatchLine-len(w.part), 0))]...)
			break
		}
		w.part = append(w.part, p[:min(i, max(allocWatchLine-len(w.part), 0))]...)
		p = p[i+1:]
		if l := bytes.TrimRight(w.part, "\r"); allocFailure.Match(l) {
			w.line = scrubPaths(string(l))
		}
		w.part = w.part[:0]
	}
	return n, nil
}

// failed is the first line of the engine's output that tells of an allocation on the card that failed.
func (w *allocWatch) failed() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.line, w.line != ""
}

// othersAfter: the other programs' memory was counted once the engine had ended (memoryOthers).
const othersAfter = "after"

// memoryOthers is the memory other programs hold on the card of an engine that ran out of it, and when
// that was counted (speedPass): with CUDA, once the engine has ended, from the engine's listing in a new process, or,
// when that fails, what the card did not offer before the engine started (othersOn). The engine is
// stopped by then. With Vulkan none is counted: the listing's free memory is the driver's budget for one
// process (VK_EXT_memory_budget), which can fall short of the card's memory by gigabytes that no other
// program holds, and a wrong cause is worse than none. It takes at most memoryListWait.
func (r *pilotRun) memoryOthers(ctx context.Context) speedPass {
	p := speedPass{At: r.d.Now()}
	ctx, cancel := context.WithTimeout(ctx, memoryListWait)
	defer cancel()
	c := r.cmd
	if d, err := r.d.Devices(ctx, engine.Command{Path: c.Path, Env: c.Env, Dir: c.Dir, Sandbox: c.Sandbox}); err == nil && d.TotalMiB > 0 {
		r.log.Info("gpu memory offered to a new process", "when", "after the engine ran out of it", "free_mib", d.FreeMiB, "total_mib", d.TotalMiB)
		if r.backend == setup.Vulkan {
			return p // not measured: see below
		}
		if mib := d.TotalMiB - d.FreeMiB; mib >= othersMaterialMiB {
			p.OthersMiB, p.OthersWhen = mib, othersAfter
		}
		return p
	} else if err != nil {
		r.log.Info("gpu memory offered to a new process: not available", "when", "after the engine ran out of it", "err", err)
	}
	if r.backend == setup.Vulkan {
		return p
	}
	p.OthersMiB, p.OthersWhen = othersOn(-1, r.dev)
	return p
}

// memoryListWait bounds memoryOthers' listing of the card.
const memoryListWait = 30 * time.Second
