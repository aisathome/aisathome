// Public credit statistics: the leaderboard (GET /v1/stats/credit, JSON for the website) and
// BOINC-format exports under /stats/ (tables.xml, user.gz, host.gz, team.gz; the format of
// BOINC's db_dump). Only accounts with a username appear,
// by that name and a numeric id; the rest count in totals only. No CPIDs yet: a CPID a user
// typed in proves nothing, and publishing one next to a verification path would make the
// project a CPID-theft vector.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aisathome/aisathome/gateway/internal/count"
	"github.com/aisathome/aisathome/gateway/internal/overlap"
	"github.com/aisathome/aisathome/protocol"
)

const (
	boardTop     = 100              // names on the leaderboard
	boardEvery   = time.Minute      // the leaderboard is recomputed at most this often
	exportsEvery = time.Hour        // the exports are regenerated at most this often
	exportsApp   = "chat-inference" // the one "application" in tables.xml
)

type statsCache struct {
	mu      sync.Mutex
	boardAt time.Time
	board   []byte
	filesAt time.Time
	files   map[string]exportFile
}

type exportFile struct {
	body  []byte
	etag  string
	ctype string
}

// grantCredit credits answer rec by n (relay.commit, and a replay check's answer: replay.go): a pilot's
// into its record, which applies its caps (the ledger gets it once, when final: pilot_ledger.go); any
// other node's into the ledger. Nothing for a node without an account (anon.go), a test node
// (AccountNode.Test), or for a self-served, failed or blocked answer. A test node's answer is recorded
// with no credit and test_node, so no statistic counts its credit; the checks ran on it as on any answer.
func (g *Gateway) grantCredit(n *nodeConn, rec *usageRecord) {
	if n.anon {
		rec.Credit = 0
	}
	if n.pilot != "" {
		g.pilotServed(n, rec)
		return
	}
	var acctSince, nodeSince time.Time
	test := false
	if n.account != "" && g.accounts != nil {
		if a, _, ok := g.accounts.Get(n.account); ok {
			acctSince = a.Created
			for _, an := range a.Nodes {
				if an.ID == n.id {
					nodeSince, test = an.Created, an.Test != nil
				}
			}
		}
	}
	if test {
		rec.Credit, rec.TestNode = 0, true
		return
	}
	if n.anon || !credited(rec.Outcome) || rec.SelfServed {
		return
	}
	operator := n.operator
	if n.account != "" {
		operator = ""
	}
	granted, bound, first := g.credit.grant(n.id, n.account, operator, rec.Credit, acctSince, nodeSince, rec.Time)
	if !bound {
		return
	}
	// The daily cap bound: the record keeps what the formula gave and what was granted.
	rec.MeteredCredit, rec.Credit = rec.Credit, granted
	if first {
		who := operator // a config token's operator name; an account is named as in the other node logs
		if n.account != "" {
			who = g.pseudonym(n.account)
		}
		g.log.Warn("daily credit cap reached; no more credit for these nodes today", "operator", who,
			"day", utcDay(rec.Time), "cap", g.credit.maxDay)
	}
}

// delivered is the part of an answer that reached the client: what a cancelled answer earns
// credit for (2026-10-18: no credit if no value is delivered).
type delivered struct {
	count.Output
	chunks int // chunks with generated text, for credit from node-reported counts
}

// meterRecord fills in the tokens credit is based on and the credit (relay.commit grants it). nodeU is what
// the node reported (clamped); it is used only when the gateway does not count rec.Model's tokens itself
// (no tokenizer, or the model is counted by its nodes: models.go). sent is what reached the client.
func (g *Gateway) meterRecord(rec *usageRecord, mt *count.Meter, sent *delivered, n *nodeConn, who string, nodeU protocol.Usage, maxTokens int, now time.Time) {
	mt.Wait()
	_, next := mt.Text()
	ended := rec.Outcome == "ok"
	// A replay check's answer (replay.go) is no turn of the requester's conversation: it is not
	// remembered as served, so it steers neither the cache credit of later requests nor their routing.
	turn := rec.ReplayOf == ""
	var t creditTokens
	gw := g.models.gatewayCounts(g.tok, rec.Model)
	if gw {
		rec.Counted = CountGateway
		t.Prompt = len(mt.PromptIDs)
	} else {
		rec.Counted = CountNode
		t.Prompt = nodeU.PromptTokens
		if g.tok != nil { // a model counted by its nodes: bounded by the gateway's own count of the same prompt
			if b := nodeCountBound(len(mt.PromptIDs), 256); t.Prompt > b {
				t.Prompt, rec.Clamped = b, true
			}
		}
	}
	tail := ""
	if ended && turn {
		tail = next
	}
	matched := g.pcache.servedHashed(n.id, keyHash(who), mt.Hashes, mt.Prompt, tail, now, turn && rec.Outcome != outcomeBlocked)
	if ended && turn {
		mt.Forms = mt.Conversations(tail)
		g.binds.bind(keyHash(who), mt.Forms, n.modelInfo(rec.Model), now)
	}
	if gw {
		b := 0
		for _, id := range mt.PromptIDs {
			if b += g.tok.TokenBytes(id); b > matched {
				break
			}
			t.Cached++
		}
	} else if len(mt.Prompt) > 0 {
		// The node's prompt count, cached in the share of the rendered prompt's bytes the cache matched.
		t.Cached = int(float64(t.Prompt) * float64(matched) / float64(len(mt.Prompt)))
	}
	t.Cached = min(t.Cached, t.Prompt)
	rec.Tokens = &t
	g.countOutput(rec, mt, sent, nodeU, maxTokens)
}

// bindSession records that model m answered the conversation mt metered (tail: the answer as
// the next prompt shows it after a tool result), so that the session stays on m (session.go).
func (g *Gateway) bindSession(who string, mt *count.Meter, tail string, m protocol.ModelInfo, now time.Time) {
	g.binds.bind(who, mt.Conversations(tail), m, now)
}

// countOutput sets rec's completion tokens and credit. An answer that ended counts all the
// node generated and its end of turn. A cancelled one counts only what reached the client, and
// earns nothing if nothing did (not even for its prompt). Failed and blocked answers are
// metered in full and earn nothing. The model's credit factor (models.go) applies here, the one
// place every answer's credit is computed: live answers, pilots' answers and replays.
func (g *Gateway) countOutput(rec *usageRecord, mt *count.Meter, sent *delivered, nodeU protocol.Usage, maxTokens int) {
	// A preempted answer counts as a cancelled one: the node is credited for what reached the client.
	ended, cancelled := rec.Outcome == "ok", rec.Outcome == "cancelled" || rec.Outcome == outcomePreempted
	out, closeThink := &mt.Output, true
	if cancelled {
		out = &sent.Output
		closeThink = out.Content.Len() > 0 || len(out.Calls) > 0
	}
	t := *rec.Tokens
	rec.facts.reasoning = -1
	gen := mt.Generated(out, closeThink)
	rec.facts.copy = nil
	if credited(rec.Outcome) { // the signal is of the text that earns credit (internal/overlap)
		rec.facts.copy = overlap.Measure(mt.Prompt, gen, degenMaxBytes)
	}
	if g.models.gatewayCounts(g.tok, rec.Model) {
		t.Completion = g.tok.Count(gen)
		if ended {
			t.Completion++ // <|im_end|>
		}
		rec.facts.out = t.Completion
		t.Completion = min(t.Completion, maxTokens+1)
		if mt.Thinking() {
			rec.facts.reasoning = g.tok.Count(mt.GeneratedReasoning(out))
		}
	} else {
		t.Completion = nodeU.CompletionTokens
		if cancelled {
			t.Completion = min(t.Completion, sent.chunks) // about a token per chunk
		}
		if g.tok != nil { // a model counted by its nodes: bounded by the gateway's own count of the same text
			if b := nodeCountBound(g.tok.Count(gen)+1, 32); t.Completion > b {
				t.Completion, rec.Clamped = b, true
			}
		}
		rec.facts.out = t.Completion
	}
	rec.Tokens = &t
	rec.Credit = 0
	factor := g.models.of(rec.Model).factor
	rec.CreditFactor = 0
	if factor != 1 {
		rec.CreditFactor = factor
	}
	// A continued message streamed back is the client's own text: delivering only that is nothing.
	if (ended || (cancelled && !sent.Empty() && gen != "")) && !rec.SelfServed {
		rec.Credit = math.Round(t.credit()*factor*1e6) / 1e6
	}
}

// nodeCountBound is the most a node may report for text the gateway's tokenizer counts as n tokens,
// for a model counted by its nodes (models.go): another tokenizer and chat template, so not the same
// count, but not one and a half times it plus slack (the template's own tokens) either. Without it the
// node's count would be bounded only by clampUsage, loose enough to inflate prompt credit severalfold.
func nodeCountBound(n, slack int) int { return n + n/2 + slack }

// ---------------------------------------------------------------- leaderboard

// handleCreditStats serves GET /v1/stats/credit without authentication.
func (g *Gateway) handleCreditStats(w http.ResponseWriter, _ *http.Request) {
	now := time.Now()
	g.statsOut.mu.Lock()
	if g.statsOut.board == nil || now.Sub(g.statsOut.boardAt) >= cmp.Or(g.cfg.StatsRefresh, boardEvery) {
		g.statsOut.board, g.statsOut.boardAt = mustJSON(g.leaderboard(now)), now
	}
	b := g.statsOut.board
	g.statsOut.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.Write(b)
}

type boardRow struct {
	Rank  int     `json:"rank"`
	Name  string  `json:"name"`
	Total float64 `json:"total_credit"`
	Today float64 `json:"today"`
	RAC   float64 `json:"recent_average"` // per day, BOINC's expavg_credit decayed to now
	Nodes int     `json:"nodes"`
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

func (g *Gateway) publicNames() map[string]publicAccount {
	if g.accounts == nil {
		return map[string]publicAccount{}
	}
	return g.accounts.publicNames()
}

func (g *Gateway) leaderboard(now time.Time) map[string]any {
	snap := g.credit.snapshot()
	names := g.publicNames()
	type sum struct {
		credit, today, rac float64
		people, nodes      int
	}
	var vol, anon, maint sum
	nodesOf := map[string]int{}
	for _, m := range []map[string]*creditEntry{snap.Nodes, snap.PilotHosts} { // pilot hosts: pilot_ledger.go
		for _, e := range m {
			if e.Total <= 0 {
				continue
			}
			if e.Account != "" {
				vol.nodes++
				nodesOf[e.Account]++
			} else {
				maint.nodes++
			}
		}
	}
	var rows []boardRow
	for id, e := range snap.Accounts {
		if e.Total <= 0 {
			continue
		}
		vol.credit += e.Total
		vol.today += e.TodayAt(now)
		vol.rac += e.RAC(now)
		vol.people++
		pa, named := names[id]
		if !named {
			anon.credit += e.Total
			anon.today += e.TodayAt(now)
			anon.people++
			continue
		}
		rows = append(rows, boardRow{Name: pa.Name, Total: round1(e.Total), Today: round1(e.TodayAt(now)),
			RAC: round1(e.RAC(now)), Nodes: nodesOf[id]})
	}
	for _, e := range snap.Operators {
		maint.credit += e.Total
		maint.today += e.TodayAt(now)
		maint.rac += e.RAC(now)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Total != rows[j].Total {
			return rows[i].Total > rows[j].Total
		}
		return strings.ToLower(rows[i].Name) < strings.ToLower(rows[j].Name)
	})
	if len(rows) > boardTop {
		rows = rows[:boardTop]
	}
	for i := range rows {
		rows[i].Rank = i + 1
	}
	if rows == nil {
		rows = []boardRow{}
	}
	online := g.nodesOnline()
	return map[string]any{
		"updated": now.UTC().Format(time.RFC3339),
		"credit_per_token": map[string]any{"output": CreditPerOutputToken, "prompt": CreditPerPromptToken,
			"cached_prompt": CreditPerCachedToken},
		"nodes": map[string]any{"online": online, "with_credit": vol.nodes + maint.nodes},
		"total": map[string]any{"credit": round1(vol.credit + maint.credit), "today": round1(vol.today + maint.today),
			"recent_average": round1(vol.rac + maint.rac)},
		"volunteers": map[string]any{"count": vol.people, "nodes": vol.nodes, "credit": round1(vol.credit),
			"today": round1(vol.today), "recent_average": round1(vol.rac)},
		"anonymous":   map[string]any{"count": anon.people, "credit": round1(anon.credit), "today": round1(anon.today)},
		"maintainer":  map[string]any{"nodes": maint.nodes, "credit": round1(maint.credit), "today": round1(maint.today)},
		"top":         rows,
		"corrections": publicCorrections(snap.Corrections), // credit taken back or given after a mistake, with why
	}
}

// ---------------------------------------------------------------- BOINC-format exports

// handleExport serves /stats/<file>, regenerated at most once an hour, with an ETag (which
// Gridcoin's scraper requires).
func (g *Gateway) handleExport(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	g.statsOut.mu.Lock()
	if g.statsOut.files == nil || now.Sub(g.statsOut.filesAt) >= cmp.Or(g.cfg.StatsRefresh, exportsEvery) {
		g.statsOut.files, g.statsOut.filesAt = g.exports(now), now
	}
	f, ok := g.statsOut.files[r.PathValue("file")]
	g.statsOut.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.ctype)
	h.Set("ETag", f.etag)
	h.Set("Cache-Control", "public, max-age=600")
	h.Set("X-Content-Type-Options", "nosniff")
	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, f.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Write(f.body)
}

// handleExportIndex serves /stats/.
func handleExportIndex(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, "AIs@home credit in BOINC's db_dump format, regenerated at most hourly:\n"+
		"tables.xml user.gz host.gz team.gz\nOnly volunteers who set a username appear. No CPIDs yet.\n"+
		"How credit works: /node/credit/ on the project's website.\n")
}

func xmlEsc(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// exports builds the files from the ledger and the accounts' usernames.
func (g *Gateway) exports(now time.Time) map[string]exportFile {
	snap := g.credit.snapshot()
	names := g.publicNames()
	type user struct {
		e  *creditEntry
		pa publicAccount
	}
	var users []user
	userID := map[string]int64{}
	total := 0.0
	for id, e := range snap.Accounts {
		pa, ok := names[id]
		if !ok || e.Total <= 0 {
			continue
		}
		users = append(users, user{e, pa})
		userID[id] = e.ID
		total += e.Total
	}
	sort.Slice(users, func(i, j int) bool { return users[i].e.ID < users[j].e.ID })
	var u bytes.Buffer
	u.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<users>\n")
	for _, x := range users {
		fmt.Fprintf(&u, "<user>\n <id>%d</id>\n <name>%s</name>\n <create_time>%d</create_time>\n"+
			" <total_credit>%f</total_credit>\n <expavg_credit>%f</expavg_credit>\n <expavg_time>%f</expavg_time>\n</user>\n",
			x.e.ID, xmlEsc(x.pa.Name), x.pa.Created, x.e.Total, x.e.Avg, x.e.AvgTime)
	}
	u.WriteString("</users>\n")

	type host struct {
		id string // a node id; "" for a pilot host (pilot_ledger.go)
		e  *creditEntry
	}
	var hosts []host
	for id, e := range snap.Nodes {
		if _, ok := userID[e.Account]; ok && e.Account != "" && e.Total > 0 {
			hosts = append(hosts, host{id, e})
		}
	}
	for _, e := range snap.PilotHosts {
		if _, ok := userID[e.Account]; ok && e.Account != "" && e.Total > 0 {
			hosts = append(hosts, host{"", e})
		}
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].e.ID < hosts[j].e.ID })
	var h bytes.Buffer
	h.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<hosts>\n")
	for _, x := range hosts {
		created, ok := names[x.e.Account].Nodes[x.id]
		if !ok {
			created = x.e.First.Unix()
		}
		fmt.Fprintf(&h, "<host>\n    <id>%d</id>\n    <userid>%d</userid>\n    <total_credit>%f</total_credit>\n"+
			"    <expavg_credit>%f</expavg_credit>\n    <expavg_time>%f</expavg_time>\n    <p_vendor></p_vendor>\n"+
			"    <p_model></p_model>\n    <os_name></os_name>\n    <os_version></os_version>\n    <misc><![CDATA[]]></misc>\n"+
			"  <create_time>%d</create_time>\n  <rpc_time>%d</rpc_time>\n</host>\n",
			x.e.ID, userID[x.e.Account], x.e.Total, x.e.Avg, x.e.AvgTime, created, x.e.Last.Unix())
	}
	h.WriteString("</hosts>\n")

	team := []byte("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<teams>\n</teams>\n")
	var t bytes.Buffer
	t.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<tables>\n")
	fmt.Fprintf(&t, "    <update_time>%d</update_time>\n", now.Unix())
	if len(users) > 0 {
		fmt.Fprintf(&t, "    <nusers_total>%d</nusers_total>\n", len(users))
	}
	if len(hosts) > 0 {
		fmt.Fprintf(&t, "    <nhosts_total>%d</nhosts_total>\n", len(hosts))
	}
	if total > 0 {
		fmt.Fprintf(&t, "    <total_credit>%f</total_credit>\n", total)
	}
	fmt.Fprintf(&t, "    <applications>\n        <application><name>%s</name><results_unsent>0</results_unsent>"+
		"<results_in_progress>0</results_in_progress><results_over>0</results_over></application>\n    </applications>\n", exportsApp)
	t.WriteString("</tables>\n")

	files := map[string]exportFile{
		"user.gz":    gzFile(u.Bytes()),
		"host.gz":    gzFile(h.Bytes()),
		"team.gz":    gzFile(team),
		"tables.xml": newExportFile(t.Bytes(), "text/xml; charset=utf-8"),
	}
	return files
}

func newExportFile(b []byte, ctype string) exportFile {
	sum := sha256.Sum256(b)
	return exportFile{body: b, etag: `"` + hex.EncodeToString(sum[:16]) + `"`, ctype: ctype}
}

// gzFile compresses b without a name or time in the header, so the same content always gives
// the same bytes and ETag.
func gzFile(b []byte) exportFile {
	var buf bytes.Buffer
	z, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	z.Write(b)
	z.Close()
	return newExportFile(buf.Bytes(), "application/gzip")
}
