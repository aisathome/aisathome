// What an operator's node is doing, for that operator's account page: its
// average speed and the requests it is serving right now.
//
// Speed: the output tokens of a node's last speedWindow answers that ended ok, over the time the
// gateway itself measured for them (from sending the request to its end: prefill and any wait on
// the node included, so it is lower than the engine's decode rate). The tokens are the clamped
// counts that credit uses, so a node cannot inflate its own speed. Kept in memory per node id, so a
// reconnect keeps it and a gateway restart clears it.
//
// Right now: per request in flight, its class and, for a science project, the task. Never its
// content and never who asked: a person's request is "chat" or "API" only. A project's runner may
// name its task in the X-Aisathome-Task header; the name counts only when it is one of the project's
// running tasks on the gateway's queue. Without it, a project with one running task is taken to be
// working on it; with several, the page says how many. The link goes to the project's page and the
// task's place on it as the project's configuration says (Project.Page, PageAnchor).
//
// The task's node_classes (internal/taskq): a named task's request notes the class of the node serving
// it, volunteer or pilot, never which node or whose. Its live count (tasks_live.go): a named
// task's call that ended ok adds its tokens and time, and it counts as in flight until it ends.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/taskq"
)

const (
	// speedWindow: the answers a node's speed is averaged over.
	speedWindow = 50
	// taskHeader: a project's request may name its task (a running task of the project, or ignored).
	taskHeader = "X-Aisathome-Task"
)

// nodeWork is one request in flight on a node (nodeConn.work, keyed by request id).
type nodeWork struct {
	class, project, task string
	since                time.Time
}

// nodeSpeeds keeps each node's last answers.
type nodeSpeeds struct {
	mu sync.Mutex
	m  map[string]*speedRing
}

type speedRing struct {
	tokens [speedWindow]int
	ms     [speedWindow]int64
	n      int // answers recorded, ever
}

// add records an answer of node: its output tokens and duration.
func (s *nodeSpeeds) add(node string, tokens int, ms int64) {
	if node == "" || tokens <= 0 || ms <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]*speedRing{}
	}
	r := s.m[node]
	if r == nil {
		r = &speedRing{}
		s.m[node] = r
	}
	i := r.n % speedWindow
	r.tokens[i], r.ms[i] = tokens, ms
	r.n++
}

// get returns a node's output tokens per second over its last answers, and how many answers that
// is (0: none recorded).
// forget drops a node's speeds (a pilot that ended: its id never comes back).
func (s *nodeSpeeds) forget(node string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, node)
}

func (s *nodeSpeeds) get(node string) (float64, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.m[node]
	if r == nil || r.n == 0 {
		return 0, 0
	}
	k := min(r.n, speedWindow)
	var tok, ms int64
	for i := range k {
		tok += int64(r.tokens[i])
		ms += r.ms[i]
	}
	if ms <= 0 {
		return 0, 0
	}
	return float64(tok) * 1000 / float64(ms), k
}

// requestTask is the task a project's request names in its header, if the name is well formed;
// whether it is one of the project's running tasks is checked when it is shown.
func requestTask(r *http.Request) string {
	if t := r.Header.Get(taskHeader); taskq.PublicIDRe.MatchString(t) {
		return t
	}
	return ""
}

// workItem is one line of "Working on" on the account page.
type workItem struct {
	Text   string // "Chat request", "prove2me · t5-F01-h03"
	Detail string // the theorem, or how many tasks it may be one of
	Href   string // the project's science page (a leaf's place on it), or ""
	People bool   // a person's request (chat or API): the live columns only count these
}

// nodeNow is what a node does right now, for its account (nodeWorkView).
type nodeNow struct {
	Connected bool       // it is connected, and the account's
	Paused    bool       // its last heartbeat said paused: it takes no new request, and ends those in flight
	Work      []workItem // its requests in flight, oldest first
	TPS       float64    // output tokens per second over its last Answers answers
	Answers   int        // 0: none recorded
}

// speedText is the speed as a node's Details say it, "" before any answer.
func (n nodeNow) speedText() string {
	if n.Answers == 0 {
		return ""
	}
	return fmt.Sprintf("%.1f tokens/s (output, last %d %s)", n.TPS, n.Answers, map[bool]string{true: "answer", false: "answers"}[n.Answers == 1])
}

// liveItem is a science task a node works on: the project and task label the gateway shows anyway, and
// the project's page.
type liveItem struct {
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
	Href   string `json:"href,omitempty"`
}

// liveRow is one row of "Your nodes" in its columns Status, Working on now and Speed: what the account
// page renders and what GET /account/nodes/live answers, so the page's refresh shows what a reload would.
// People's requests are a count in words and nothing else: no content, no class, nobody's identity.
type liveRow struct {
	Key       string     `json:"key"`               // the row: an installer node's id, or "<connector>:<host>"
	Status    string     `json:"status"`            // the badge's text
	Badge     string     `json:"badge"`             // the badge's class
	Note      string     `json:"note,omitempty"`    // a second line under the status (a computer's last task)
	Connected bool       `json:"connected"`         // false: both columns show a dash
	Science   []liveItem `json:"science,omitempty"` // science tasks in flight
	People    string     `json:"people,omitempty"`  // "2 chat or API requests"
	Speed     string     `json:"speed,omitempty"`   // "42.5 tokens/s", the average of its last answers; only while it works
	Test      bool       `json:"test,omitempty"`    // a test node (AccountNode.Test): it earns no credit
	working   bool       // it counts in the summary's working nodes: set before add
	serving   bool       // a node added takes requests, or has one in flight (a computer's tasks: idle)
	people    int
	tps       float64
	answers   int
}

// add puts a connected node's work and speed into the row: an installer node's own, or those of each
// connected task of a BOINC computer (their speeds averaged by answers).
func (l *liveRow) add(n nodeNow) {
	if !n.Connected {
		return
	}
	l.Connected = true
	if !n.Paused || len(n.Work) > 0 {
		l.serving = true
	}
	for _, w := range n.Work {
		if w.People {
			l.people++
			l.People = peopleText(l.people)
		} else {
			l.Science = append(l.Science, liveItem{Text: w.Text, Detail: w.Detail, Href: w.Href})
		}
	}
	if n.Answers > 0 && !n.Paused { // a paused node's old answers say nothing of what it gives now
		l.tps = (l.tps*float64(l.answers) + n.TPS*float64(n.Answers)) / float64(l.answers+n.Answers)
		l.answers += n.Answers
		if l.working { // a paused or held node is connected and does not work: no speed, as in the summary
			l.Speed = speedShort(l.tps)
		}
	}
}

func peopleText(n int) string {
	if n == 1 {
		return "1 chat or API request"
	}
	return fmt.Sprintf("%d chat or API requests", n)
}

// speedShort is a speed in the Speed column and the summary.
func speedShort(tps float64) string { return fmt.Sprintf("%.1f tokens/s", tps) }

// liveView is the answer of GET /account/nodes/live: the summary line and every row of the table.
type liveView struct {
	Summary string    `json:"summary"` // "2 of 3 nodes are working"
	Working int       `json:"working"` // the two numbers of the summary
	Total   int       `json:"total"`
	Speed   string    `json:"speed,omitempty"` // the connected nodes' speeds added up, "" when none has one
	Nodes   []liveRow `json:"nodes"`
}

// liveSummary says how many of an account's nodes work, as the account page's summary line does.
func liveSummary(working, total int) string {
	switch {
	case total == 1 && working > 0:
		return "Your node is working"
	case total == 1:
		return "Your node is not working now"
	}
	return fmt.Sprintf("%d of %d nodes are working", working, total)
}

// live is the page's data as the refresh needs it.
func (d *pageData) live() liveView {
	v := liveView{Summary: liveSummary(d.NodeWorking, d.NodeTotal), Working: d.NodeWorking, Total: d.NodeTotal, Speed: d.NodeSpeed, Nodes: []liveRow{}}
	for _, n := range d.Nodes {
		v.Nodes = append(v.Nodes, n.Live)
	}
	for _, h := range d.Hosts {
		v.Nodes = append(v.Nodes, h.Live)
	}
	return v
}

// sumSpeed sets NodeSpeed: the speeds of the rows that count as working (NodeWorking) added up, the
// figures their Speed cells show. Each is an average per answer, so the sum is what they give together
// with one request each, not a measured rate.
func (d *pageData) sumSpeed() {
	var sum float64
	add := func(l liveRow) {
		if l.Connected && l.working {
			sum += l.tps
		}
	}
	for _, n := range d.Nodes {
		add(n.Live)
	}
	for _, h := range d.Hosts {
		add(h.Live)
	}
	if d.NodeSpeed = ""; sum > 0 {
		d.NodeSpeed = speedShort(sum)
	}
}

// The classes of node a task's public node_classes names. "trusted" (the maintainer's config tokens) is
// only in tasks recorded before 2026-11-20, when trusted nodes were removed: every node since is a
// volunteer's or a pilot.
const (
	nodeClassTrusted   = "trusted"
	nodeClassVolunteer = "volunteer"
	nodeClassPilot     = "pilot" // a connector's pilot (connector.go)
)

// idle makes the row of a BOINC computer whose connected tasks are all paused with nothing in flight a
// paused one: connected, not working, no speed. A task ending its last requests keeps the row working.
func (l *liveRow) idle() bool {
	if !l.working || !l.Connected || l.serving {
		return false
	}
	l.working, l.Speed, l.tps, l.answers = false, "", 0, 0
	l.Status, l.Badge, l.Note = hostPaused, hostBadges[hostPaused], "Paused on the computer"
	return true
}

// accountWork is what an account's connected nodes do now (nodeWorkView).
type accountWork struct {
	speeds *nodeSpeeds
	nodes  map[string]nodeNow  // the connected ones, by node id (a pilot's is its pilot id)
	hosts  map[string][]string // the connected pilots' ids, by "<connector>:<host>"
}

// node says what the account's node id is serving now (not Connected when it is offline or not the
// account's), and its speed, which outlives a connection.
func (a accountWork) node(id string) nodeNow {
	if now, ok := a.nodes[id]; ok {
		return now
	}
	var now nodeNow
	if a.speeds != nil {
		now.TPS, now.Answers = a.speeds.get(id)
	}
	return now
}

// host lists what the connected tasks of the account's computer key ("<connector>:<host>") do, by pilot id.
func (a accountWork) host(key string) []nodeNow {
	ids := slices.Sorted(slices.Values(a.hosts[key]))
	out := make([]nodeNow, 0, len(ids))
	for _, id := range ids {
		out = append(out, a.nodes[id])
	}
	return out
}

// nodeWorkView reads what an account's connected nodes do now. It goes over the connected nodes once,
// whatever the account has, and holds the gateway's lock only to pick the account's own: their work is
// read after it is released.
func (g *Gateway) nodeWorkView(account string) accountWork {
	type own struct {
		id, host string
		n        *nodeConn
	}
	var mine []own
	g.mu.Lock()
	for id, n := range g.node {
		if n.account != account {
			continue
		}
		o := own{id: id, n: n}
		if n.pilot != "" && n.extHost != "" {
			o.host = n.connector + ":" + n.extHost
		}
		mine = append(mine, o)
	}
	g.mu.Unlock()
	a := accountWork{speeds: &g.speeds, nodes: make(map[string]nodeNow, len(mine)), hosts: map[string][]string{}}
	for _, o := range mine {
		now := nodeNow{Connected: true}
		now.TPS, now.Answers = g.speeds.get(o.id)
		o.n.mu.Lock()
		now.Paused = o.n.paused
		work := make([]nodeWork, 0, len(o.n.work))
		for _, w := range o.n.work {
			work = append(work, w)
		}
		o.n.mu.Unlock()
		sort.Slice(work, func(i, j int) bool { return work[i].since.Before(work[j].since) })
		for _, w := range work {
			switch w.class {
			case ClassChat:
				now.Work = append(now.Work, workItem{Text: "Chat request", People: true})
			case ClassScience:
				now.Work = append(now.Work, g.scienceWork(w))
			default:
				now.Work = append(now.Work, workItem{Text: "API request", People: true})
			}
		}
		a.nodes[o.id] = now
		if o.host != "" {
			a.hosts[o.host] = append(a.hosts[o.host], o.id)
		}
	}
	return a
}

// scienceWork names a science request's task: the one its header named when that task runs, else
// the project's only running task, else how many it may be one of.
func (g *Gateway) scienceWork(w nodeWork) workItem {
	it := workItem{Text: w.project}
	var anchor string
	if pt := g.projects.Load(); pt != nil && pt.byID[w.project] != nil {
		it.Href, anchor = pt.byID[w.project].Page, pt.byID[w.project].PageAnchor
	}
	if g.tasks == nil {
		return it
	}
	running := g.tasks.LeasedRefs(w.project)
	var t *taskq.LeasedRef
	for i := range running {
		if running[i].ID == w.task {
			t = &running[i]
		}
	}
	if t == nil && len(running) == 1 {
		t = &running[0]
	}
	switch {
	case t != nil:
		it.Text += " · " + t.ID
		it.Detail = t.Theorem
		if v := t.Labels[anchor]; anchor != "" && it.Href != "" && taskq.PublicLeafRe.MatchString(v) {
			it.Href += "#" + anchor + "-" + v
		}
	case len(running) > 1:
		it.Detail = fmt.Sprintf("one of %d running tasks", len(running))
	}
	return it
}
