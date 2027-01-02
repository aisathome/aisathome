// Public network statistics for the website: aggregates only, never node names, operators,
// addresses or anything about users.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"
)

// dayStats counts today's (UTC) requests and all requests since the usage log began. On
// start both are rebuilt from the usage log, so a restart does not reset the numbers.
type dayStats struct {
	mu                       sync.Mutex
	day                      string
	requests, ok             int
	promptTok, completionTok int64
	classes                  map[string]*useCount // today's, by workload class
	projects                 map[string]*useCount // today's, by project

	allRequests, allOK         int
	allPromptTok, allCompleted int64
	allProjects                map[string]*useCount
	since                      time.Time // first record
}

// useCount is what one class or project used.
type useCount struct {
	Requests   int     `json:"requests"`
	Prompt     int64   `json:"prompt_tokens"`
	Completion int64   `json:"completion_tokens"`
	Seconds    float64 `json:"node_seconds,omitempty"` // time on nodes (projects only)
	// Preempted counts the requests stopped for a person's (preempt.go), of Requests; /v1/stats
	// only, not the daily history.
	Preempted int `json:"preempted,omitempty"`
	// Cached: the part of Prompt the nodes read from their cache; /v1/stats only (statsCount).
	Cached int64 `json:"-"`
}

// statsCount is a class's or a project's use in /v1/stats, with the explicit prompt counts (audit
// 2026-11-17, tokens): prompt_tokens includes the cached ones.
type statsCount struct {
	useCount
	CachedTokens         int64 `json:"cached_tokens"`
	UncachedPromptTokens int64 `json:"uncached_prompt_tokens"`
}

// copyStats copies a count map for /v1/stats (nil stays nil).
func copyStats(m map[string]*useCount) map[string]statsCount {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]statsCount, len(m))
	for k, c := range m {
		cached := min(max(c.Cached, 0), c.Prompt)
		out[k] = statsCount{useCount: *c, CachedTokens: cached, UncachedPromptTokens: c.Prompt - cached}
	}
	return out
}

func (c *useCount) add(prompt, completion int, ms int64, seconds bool) {
	c.Requests++
	c.Prompt += int64(max(prompt, 0))
	c.Completion += int64(max(completion, 0))
	if seconds {
		c.Seconds += float64(max(ms, 0)) / 1000
	}
}

// count adds record r to c, in /v1/stats.
func (c *useCount) count(r usageRecord, prompt, completion int, seconds bool) {
	c.add(prompt, completion, r.Usage.DurationMs, seconds)
	c.Cached += int64(recordCached(r, prompt))
	if r.Outcome == outcomePreempted {
		c.Preempted++
	}
}

func countIn(m *map[string]*useCount, k string) *useCount {
	if *m == nil {
		*m = map[string]*useCount{}
	}
	c := (*m)[k]
	if c == nil {
		c = &useCount{}
		(*m)[k] = c
	}
	return c
}

// recordTokens is what a record counts in the statistics: the gateway's own counts where it
// has them, otherwise the node's (clamped).
func recordTokens(r usageRecord) (prompt, completion int) {
	if r.Tokens != nil {
		return r.Tokens.Prompt, r.Tokens.Completion
	}
	return r.Usage.PromptTokens, r.Usage.CompletionTokens
}

// recordCached is the part of a record's prompt tokens (recordTokens) read from a cache, counted
// on the same basis: the gateway's own decision where it counted the tokens, else the node's.
func recordCached(r usageRecord, prompt int) int {
	cached := r.Usage.CachedTokens
	if r.Tokens != nil {
		cached = r.Tokens.Cached
	}
	return min(max(cached, 0), max(prompt, 0))
}

func (s *dayStats) add(r usageRecord) {
	prompt, completion := recordTokens(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allRequests++
	if r.Outcome == "ok" {
		s.allOK++
	}
	s.allPromptTok += int64(max(prompt, 0))
	s.allCompleted += int64(max(completion, 0))
	if r.Project != "" {
		countIn(&s.allProjects, r.Project).count(r, prompt, completion, true)
	}
	if s.since.IsZero() || r.Time.Before(s.since) {
		s.since = r.Time.UTC()
	}
	day := r.Time.UTC().Format(time.DateOnly)
	if day != s.day {
		if day < s.day {
			return // an old record (log replay out of order)
		}
		s.day, s.requests, s.ok, s.promptTok, s.completionTok = day, 0, 0, 0, 0 // not *s = …: that would reset the held mutex
		s.classes, s.projects = nil, nil
	}
	s.requests++
	if r.Outcome == "ok" {
		s.ok++
	}
	s.promptTok += int64(max(prompt, 0))
	s.completionTok += int64(max(completion, 0))
	if r.Class != "" {
		countIn(&s.classes, r.Class).count(r, prompt, completion, false)
	}
	if r.Project != "" {
		countIn(&s.projects, r.Project).count(r, prompt, completion, true)
	}
}

// maxUsageLine bounds a usage log line the replay reads; a record is a few hundred bytes, so a longer
// line is damage (a write cut off and joined to the next), skipped like a line that is not JSON.
const maxUsageLine = 1 << 20

// replayUsage passes every record of the usage log (JSON lines) to f, in order. A line too long or
// not a record is skipped and counted, and the replay goes on past it; what it could not read is
// logged, since the statistics and history it rebuilds then miss those records.
func replayUsage(path string, log *slog.Logger, f func(usageRecord)) {
	if path == "" {
		return
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return
	} else if err != nil {
		log.Error("usage log not replayed: statistics start from zero", "file", path, "err", err)
		return
	}
	defer file.Close()
	rd := bufio.NewReaderSize(file, 64<<10)
	var line []byte
	skipped, long := 0, false
	for {
		part, err := rd.ReadSlice('\n')
		if !long && len(line)+len(part) <= maxUsageLine {
			line = append(line, part...)
		} else {
			long, line = true, line[:0]
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue // the line goes on
		}
		if len(line) > 0 || long {
			var r usageRecord
			if !long && json.Unmarshal(line, &r) == nil {
				f(r)
			} else if long || len(bytes.TrimSpace(line)) > 0 {
				skipped++
			}
		}
		line, long = line[:0], false
		if err == io.EOF {
			break
		}
		if err != nil {
			log.Error("usage log replay stopped early: statistics miss the rest of the file", "file", path, "err", err)
			break
		}
	}
	if skipped > 0 {
		log.Warn("usage log: lines skipped on replay (too long or not a record)", "file", path, "lines", skipped)
	}
}

// copyCounts copies a count map for the JSON answer (nil stays nil).
func copyCounts(m map[string]*useCount) map[string]useCount {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]useCount, len(m))
	for k, c := range m {
		out[k] = *c
	}
	return out
}

// roleSlots is one role's entry in /v1/stats `model_slots`: the slots of the nodes online (not
// held) that serve the role, and of those the requests in flight.
type roleSlots struct {
	Slots int `json:"slots"`
	Busy  int `json:"busy"`
}

// nodeRoleSlots is how many requests for each of n's roles n can run at once: the most slots of a
// model of n that serves the role (a node's slots are shared by its models).
func nodeRoleSlots(n *nodeConn) map[string]int {
	out := map[string]int{}
	for _, m := range n.models {
		for _, r := range m.Roles {
			out[r] = max(out[r], m.Slots)
		}
	}
	return out
}

// nodeRoleSet is one entry in /v1/stats `node_roles`: the nodes online (not held) that serve the
// same roles with the same slots (Roles: role -> the node's slots for it, nodeRoleSlots), alike
// paused or not and with as many requests in flight (each node's at most its slots); Busy is their
// requests in flight, so each node has Busy/Nodes. A runner
// whose task may run on any of several roles counts their distinct slots from it: a node that
// serves two of them lists its slots under each role in `model_slots`.
type nodeRoleSet struct {
	Roles  map[string]int `json:"roles"`
	Nodes  int            `json:"nodes"`
	Busy   int            `json:"busy"`
	Paused bool           `json:"paused"`
}

// roleSetKey names a node's entry in `node_roles`: paused or not, its requests in flight, then its
// roles and slots (JSON: sorted and escaped, so no two role maps share a key).
func roleSetKey(rs map[string]int, paused bool, inflight int) string {
	js, _ := json.Marshal(rs)
	return strconv.FormatBool(paused) + "/" + strconv.Itoa(inflight) + "/" + string(js)
}

// handleStats serves GET /v1/stats without authentication.
func (g *Gateway) handleStats(w http.ResponseWriter, _ *http.Request) {
	// A held node gets no requests, so it counts in held and in nothing else: online, slots and
	// busy are what really serves, and what a runner may size its work by.
	nodes, slots, busy, paused, held := 0, 0, 0, 0, 0
	models := map[string]bool{}
	perRole := map[string]*roleSlots{}
	sets := map[string]*nodeRoleSet{}
	g.mu.Lock()
	for _, n := range g.node {
		if n.routing.held {
			held++
			continue
		}
		nodes++
		n.mu.Lock()
		inflight, isPaused := n.inflight, n.paused
		if isPaused {
			paused++
		}
		n.mu.Unlock()
		busy += inflight
		slots += nodeSlots(n) // shared by its models: the largest count, not their sum
		rs := nodeRoleSlots(n)
		if len(rs) > 0 {
			nb := min(inflight, nodeSlots(n))
			k := roleSetKey(rs, isPaused, nb)
			e := sets[k]
			if e == nil {
				e = &nodeRoleSet{Roles: rs, Paused: isPaused}
				sets[k] = e
			}
			e.Nodes++
			e.Busy += nb
		}
		for r, s := range rs {
			models[r] = true
			c := perRole[r]
			if c == nil {
				c = &roleSlots{}
				perRole[r] = c
			}
			c.Slots += s
			c.Busy += min(inflight, s)
		}
	}
	g.mu.Unlock()
	roles := make([]string, 0, len(models))
	for r := range models {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	setKeys := make([]string, 0, len(sets))
	for k := range sets {
		setKeys = append(setKeys, k)
	}
	sort.Strings(setKeys)
	roleSets := make([]nodeRoleSet, 0, len(setKeys))
	for _, k := range setKeys {
		roleSets = append(roleSets, *sets[k])
	}

	now := g.countsNow().UTC() // today's date; what may serve right now goes by the wall clock, as routing does
	// What may serve whom right now (servecap.go): a network with nodes online and 0 for chat refuses
	// every chat (2026-11-20). Counts only.
	serve, _, _ := g.serveCapacity(time.Now())
	g.stats.mu.Lock()
	today := map[string]any{"date": now.Format(time.DateOnly), "requests": 0, "completed": 0,
		"prompt_tokens": 0, "completion_tokens": 0}
	if g.stats.day == now.Format(time.DateOnly) {
		today["requests"], today["completed"] = g.stats.requests, g.stats.ok
		today["prompt_tokens"], today["completion_tokens"] = g.stats.promptTok, g.stats.completionTok
		if c := copyStats(g.stats.classes); c != nil {
			today["classes"] = c
		}
		if p := copyStats(g.stats.projects); p != nil {
			today["projects"] = p
		}
	}
	total := map[string]any{"requests": g.stats.allRequests, "completed": g.stats.allOK,
		"prompt_tokens": g.stats.allPromptTok, "completion_tokens": g.stats.allCompleted,
		"tokens": g.stats.allPromptTok + g.stats.allCompleted}
	if !g.stats.since.IsZero() {
		total["since"] = g.stats.since.Format(time.DateOnly)
	}
	if p := copyStats(g.stats.allProjects); p != nil {
		total["projects"] = p
	}
	g.stats.mu.Unlock()

	w.Header().Set("Cache-Control", "public, max-age=15")
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": now.Format(time.RFC3339),
		"nodes":   map[string]any{"online": nodes, "slots": slots, "busy": busy, "paused": paused, "held": held},
		"serve":   serve, // a top-level key: clients read nodes as a map of numbers
		"models":  roles,
		// Per role, the slots and busy of the nodes that serve it, for a runner whose tasks name a role
		// (a top-level key for the reason serve is one). Counts only.
		"model_slots": perRole,
		// The nodes grouped by the roles they serve, for a runner whose task may run on any of
		// several roles (their distinct slots). Counts only.
		"node_roles": roleSets,
		"today":      today,
		"total":      total,
	})
}
