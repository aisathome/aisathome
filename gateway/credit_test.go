// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol*math.Max(1, math.Abs(b)) }

func TestCreditFormula(t *testing.T) {
	t.Parallel()
	cases := []struct {
		tok  creditTokens
		want float64
	}{
		{creditTokens{Completion: 8}, 1},            // 8 output tokens = 1 credit
		{creditTokens{Prompt: 80}, 1},               // a new prompt token is a tenth
		{creditTokens{Prompt: 800, Cached: 800}, 1}, // a cached one a hundredth
		{creditTokens{Prompt: 1000, Cached: 200, Completion: 100}, 800*0.0125 + 200*0.00125 + 100*0.125},
		{creditTokens{Prompt: 10, Cached: 50}, 10 * 0.00125}, // cached never more than the prompt
		{creditTokens{Prompt: -5, Completion: -1}, 0},
	}
	for _, c := range cases {
		if got := c.tok.credit(); !near(got, c.want, 1e-12) {
			t.Errorf("%+v: %v, want %v", c.tok, got, c.want)
		}
	}
}

// updateAverage is BOINC's: a steady rate converges to itself, and with no work the average
// halves in a week (the reader's decay).
func TestUpdateAverageLikeBOINC(t *testing.T) {
	t.Parallel()
	day := 86400.0
	var avg, at float64
	updateAverage(10*day, 9*day, 100, creditHalfLife, &avg, &at) // first grant: work over its duration
	if !near(avg, 100, 1e-12) || at != 10*day {
		t.Fatalf("first grant: avg %v at %v", avg, at)
	}
	for d := 11; d <= 80; d++ {
		updateAverage(float64(d)*day, 0, 100, creditHalfLife, &avg, &at)
	}
	if !near(avg, 100, 1e-9) {
		t.Fatalf("steady 100 a day: avg %v", avg)
	}
	// From 0 at a steady rate: about 94% after four weeks.
	avg, at = 0, 0
	updateAverage(day, 0, 1e-9, creditHalfLife, &avg, &at)
	for d := 2; d <= 29; d++ {
		updateAverage(float64(d)*day, 0, 100, creditHalfLife, &avg, &at)
	}
	if avg < 93 || avg > 95 {
		t.Fatalf("after four weeks: %v", avg)
	}
	// Two grants at the same instant use the limit (no division by zero).
	a2, t2 := 50.0, 5*day
	updateAverage(5*day, 0, 7, creditHalfLife, &a2, &t2)
	if math.IsInf(a2, 0) || math.IsNaN(a2) || !near(a2, 50+math.Ln2*7*day/creditHalfLife, 1e-12) {
		t.Fatalf("same instant: %v", a2)
	}
	now := time.Unix(int64(at+7*day), 0)
	if got := decayAverage(avg, at, now); !near(got, avg/2, 1e-9) {
		t.Fatalf("a week later: %v, want %v", got, avg/2)
	}
}

func TestLedgerGrantAndPersist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := newCreditLedger()
	l.path = filepath.Join(dir, "credit.json")
	now := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	created := now.Add(-10 * 24 * time.Hour)
	l.grant("n-00000001", "gh:1", "", 10, created, created, now)
	l.grant("n-00000001", "gh:1", "", 5, created, created, now.Add(time.Hour))
	l.grant("n-00000002", "gh:2", "", 1, time.Time{}, time.Time{}, now)
	l.grant("home", "", "owner", 7, time.Time{}, time.Time{}, now)
	l.grant("home", "", "owner", 0, time.Time{}, time.Time{}, now)          // nothing
	l.grant("home", "", "owner", math.NaN(), time.Time{}, time.Time{}, now) // nothing
	a := l.account("gh:1")
	if a.Total != 15 || a.TodayAt(now) != 15 || a.TodayAt(now.Add(24*time.Hour)) != 0 || a.ID != 1 {
		t.Fatalf("account: %+v", a)
	}
	// First grant: credit per day since the account was created (10 days), not per second.
	if r := l.account("gh:2").RAC(now); !near(r, 1, 1e-9) {
		t.Fatalf("a new account's first grant gives %v a day, want 1 (over at least a day)", r)
	}
	if n := l.node("home"); n.Operator != "owner" || n.Account != "" || n.Total != 7 {
		t.Fatalf("maintainer node: %+v", n)
	}
	if l.f.Accounts["owner"] != nil || l.f.Operators["gh:1"] != nil {
		t.Fatal("operators and accounts must stay apart")
	}
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	l2 := newCreditLedger()
	l2.path = l.path
	l2.load(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got := l2.account("gh:1"); got == nil || got.Total != 15 || got.Avg != a.Avg || l2.f.NextUserID != 3 {
		t.Fatalf("after reload: %+v", got)
	}
	// A broken file is kept aside, not overwritten.
	os.WriteFile(l.path, []byte("{broken"), 0o600)
	l3 := newCreditLedger()
	l3.path = l.path
	l3.load(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := os.Stat(l.path + ".bad"); err != nil || len(l3.f.Accounts) != 0 {
		t.Fatal("broken ledger not set aside")
	}
}

func TestPrefixCache(t *testing.T) {
	t.Parallel()
	c := newPrefixCache()
	now := time.Now()
	sys := strings.Repeat("s", 600)
	p1 := sys + strings.Repeat("a", 1000)
	if m := c.served("n1", "alice", p1, "ANSWER", now, true); m != 0 {
		t.Fatalf("first request cached %d", m)
	}
	p2 := p1 + "ANSWER" + strings.Repeat("b", 500)
	if m := c.served("n1", "alice", p2, "", now.Add(time.Minute), true); m != (len(p1)+6)/cacheBlock*cacheBlock {
		t.Fatalf("follow-up cached %d bytes", m)
	}
	if m := c.served("n1", "bob", p2, "", now, false); m != 0 {
		t.Fatalf("another requester got %d cached bytes", m)
	}
	if m := c.served("n2", "alice", p2, "", now, false); m != 0 {
		t.Fatalf("another node got %d cached bytes", m)
	}
	// The continued conversation replaced its entry; a different one adds an entry.
	if n := len(c.nodes["n1"].convs); n != 1 {
		t.Fatalf("%d entries after a continued conversation", n)
	}
	c.served("n1", "alice", sys+strings.Repeat("z", 900), "", now.Add(2*time.Minute), true)
	if n := len(c.nodes["n1"].convs); n != 2 {
		t.Fatalf("%d entries after a second conversation", n)
	}
	if m := c.served("n1", "alice", p2, "", now.Add(2*time.Minute+cacheWindow+time.Second), false); m != 0 {
		t.Fatalf("after the window: %d cached bytes", m)
	}
	// Bounds: conversations per node, nodes, blocks per entry.
	for i := 0; i < 3*cacheConvsPerNode; i++ {
		c.served("n1", "who"+strings.Repeat("x", i), strings.Repeat("q", 300), "", now, true)
	}
	if n := len(c.nodes["n1"].convs); n > cacheConvsPerNode {
		t.Fatalf("%d conversations on one node", n)
	}
	for i := 0; i < cacheMaxNodes+20; i++ {
		c.served("node"+strings.Repeat("y", i), "a", "x", "", now.Add(time.Duration(i)), true)
	}
	if len(c.nodes) > cacheMaxNodes {
		t.Fatalf("%d nodes remembered", len(c.nodes))
	}
	if h := c.blockHashes(strings.Repeat("x", (cacheMaxBlocks+10)*cacheBlock)); len(h) != cacheMaxBlocks {
		t.Fatalf("%d blocks kept", len(h))
	}
}

func TestCleanUsername(t *testing.T) {
	t.Parallel()
	ok := map[string]string{
		"  Crunch   Queen ": "Crunch Queen", "O'Neil": "O'Neil", "J.R. Smith": "J.R. Smith", "bjørn_42": "bjørn_42",
		"नमस्ते": "नमस्ते", "a-b": "a-b", "v1.2": "v1.2", "": "", "   ": "",
	}
	for in, want := range ok {
		if got, err := cleanUsername(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	bad := []string{"ab", strings.Repeat("x", 33), "example.com", "visit www.x", "http://x", "a@b", "a/b",
		"tab\there", "new\nline", "zero\u200bwidth", "rtl\u202eoverride", "<script>", "Anonymous", "ADMIN",
		"x.y.org", "\u0301mark", "a&b", "a\x00b"}
	for _, in := range bad {
		if got, err := cleanUsername(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestUsernameUniqueAndActiveOnly(t *testing.T) {
	t.Parallel()
	s, err := OpenAccountStore(filepath.Join(t.TempDir(), "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.SetMaxActive(2)
	for _, id := range []string{"gh:1", "gh:2", "gh:3"} {
		s.SignIn(id, time.Now())
	}
	if err := s.SetUsername("gh:1", "Alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetUsername("gh:2", "aLiCe"); err != errUsernameTaken {
		t.Fatalf("case-insensitive duplicate: %v", err)
	}
	if err := s.SetUsername("gh:1", "ALICE"); err != nil {
		t.Fatalf("changing one's own case: %v", err)
	}
	if err := s.SetUsername("gh:3", "Carol"); err == nil {
		t.Fatal("a waitlisted account set a username")
	}
	s.SetUsername("gh:2", "Bob")
	if n := s.publicNames(); len(n) != 2 || n["gh:1"].Name != "ALICE" {
		t.Fatalf("public names: %+v", n)
	}
	s.SetStatus("gh:2", StatusBanned) // banned accounts leave the public names, but keep theirs taken
	if _, ok := s.publicNames()["gh:2"]; ok {
		t.Fatal("a banned account is public")
	}
	s.SetUsername("gh:1", "")
	if len(s.publicNames()) != 0 {
		t.Fatal("clearing the username kept the account public")
	}
}

func TestFmtCredit(t *testing.T) {
	t.Parallel()
	for in, want := range map[float64]string{0: "0", 1.234: "1.2", 12.34: "12.3", 0.04: "0.0", 999.94: "999.9", 1234.5: "1,235",
		1234567: "1,234,567", 100000: "100,000"} {
		if got := fmtCredit(in); got != want {
			t.Errorf("%v: %q, want %q", in, got, want)
		}
	}
}

// The exports hold only accounts with a username, in db_dump's format, with a stable ETag.
func TestExports(t *testing.T) {
	t.Parallel()
	s, _ := OpenAccountStore(filepath.Join(t.TempDir(), "a.json"))
	s.SetMaxActive(10)
	for _, id := range []string{"gh:1", "gh:2"} {
		s.SignIn(id, time.Now())
		s.AddNode(id, "private label", time.Now(), nil)
	}
	s.SetUsername("gh:1", "O'Neil")
	snapNodes := s.Snapshot()
	g := withRoutingForTest(&Gateway{accounts: s, credit: newCreditLedger()})
	now := time.Now()
	for i, a := range snapNodes.Accounts {
		g.credit.grant(a.Nodes[0].ID, a.ID, "", float64(10*(i+1)), a.Created, a.Nodes[0].Created, now)
	}
	g.credit.grant("home", "", "owner", 99, time.Time{}, time.Time{}, now)
	files := g.exports(now)
	gun := func(f exportFile) string {
		z, err := gzip.NewReader(bytes.NewReader(f.body))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(z)
		return string(b)
	}
	users, hosts, teams, tables := gun(files["user.gz"]), gun(files["host.gz"]), gun(files["team.gz"]), string(files["tables.xml"].body)
	named := snapNodes.Accounts[0]
	for _, want := range []string{"<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<users>\n<user>\n <id>1</id>\n <name>O&#39;Neil</name>\n",
		" <total_credit>10.000000</total_credit>\n", " <expavg_time>", "</user>\n</users>\n"} {
		if !strings.Contains(users, want) {
			t.Errorf("user.gz lacks %q:\n%s", want, users)
		}
	}
	if strings.Count(users, "<user>") != 1 || strings.Contains(users, "gh:") || strings.Contains(users, "cpid") {
		t.Errorf("user.gz holds the anonymous account, an account id or a CPID:\n%s", users)
	}
	if strings.Count(hosts, "<host>") != 1 || !strings.Contains(hosts, "<userid>1</userid>") ||
		strings.Contains(hosts, named.Nodes[0].ID) || strings.Contains(hosts, "private label") || strings.Contains(hosts, "owner") {
		t.Errorf("host.gz:\n%s", hosts)
	}
	if teams != "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<teams>\n</teams>\n" {
		t.Errorf("team.gz: %q", teams)
	}
	if !strings.Contains(tables, "<nusers_total>1</nusers_total>") || !strings.Contains(tables, "<nhosts_total>1</nhosts_total>") ||
		!strings.Contains(tables, "<total_credit>10.000000</total_credit>") {
		t.Errorf("tables.xml:\n%s", tables)
	}
	// Same data, same bytes and ETag (gzip without a time stamp).
	if again := g.exports(now); again["user.gz"].etag != files["user.gz"].etag {
		t.Error("user.gz ETag changes without a change")
	}
	// Over HTTP: ETag, 304, unknown files.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("file", strings.TrimPrefix(r.URL.Path, "/stats/"))
		g.handleExport(w, r)
	}))
	defer srv.Close()
	resp, _ := http.Get(srv.URL + "/stats/user.gz")
	etag := resp.Header.Get("ETag")
	resp.Body.Close()
	if resp.StatusCode != 200 || etag == "" || resp.Header.Get("Content-Type") != "application/gzip" {
		t.Fatalf("user.gz: %d %q %q", resp.StatusCode, etag, resp.Header.Get("Content-Type"))
	}
	req, _ := http.NewRequest("GET", srv.URL+"/stats/user.gz", nil)
	req.Header.Set("If-None-Match", etag)
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusNotModified {
		t.Fatalf("If-None-Match: %d", resp.StatusCode)
	}
	if resp, _ := http.Get(srv.URL + "/stats/credit.json"); resp.StatusCode != 404 {
		t.Fatalf("unknown export: %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------- per model (models.go)

func factorOf(f float64) *float64 { return &f }

// The models block is checked at start: a factor above 0 and at most 2, count gateway or node.
func TestModelsConfig(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"models": {"other-family-30b": {"credit_factor": 1.25, "count": "node"}, "qwen3.8-27b": {}}}`)
	cfg, err := ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	g, err := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if p := g.models.of("other-family-30b"); p.factor != 1.25 || p.count != CountNode {
		t.Errorf("listed: %+v", p)
	}
	if p := g.models.of("qwen3.8-27b"); p.factor != 1 || p.count != CountGateway {
		t.Errorf("listed without settings: %+v, want the defaults", p)
	}
	if p := g.models.of("other"); p.factor != 1 || p.count != CountGateway {
		t.Errorf("not listed: %+v, want the defaults", p)
	}
	if _, err := ParseConfig([]byte(`{"models": {"m": {"credit_factr": 1}}}`)); err == nil || !strings.Contains(err.Error(), "models.*.credit_factr") {
		t.Errorf("a misspelt key: %v", err)
	}
	for name, models := range map[string]map[string]ModelSettings{
		"factor 0":     {"m": {CreditFactor: factorOf(0)}},
		"negative":     {"m": {CreditFactor: factorOf(-1)}},
		"above 2":      {"m": {CreditFactor: factorOf(2.01)}},
		"NaN":          {"m": {CreditFactor: factorOf(math.NaN())}},
		"infinite":     {"m": {CreditFactor: factorOf(math.Inf(1))}},
		"count":        {"m": {Count: "engine"}},
		"no name":      {"": {}},
		"one bad name": {"a": {}, "b": {Count: "Node"}},
	} {
		if g, err := New(Config{Models: models}, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
			g.Close()
			t.Errorf("%s: the gateway started", name)
		} else if !strings.Contains(err.Error(), "models") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if g, err := New(Config{Models: map[string]ModelSettings{"m": {CreditFactor: factorOf(2)}}}, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Errorf("factor 2: %v", err)
	} else {
		g.Close()
	}
}

// meterTest meters one answer of model for the requester "key" on node n-1, as relay.meter does.
type meterTest struct {
	t    *testing.T
	g    *Gateway
	body map[string]any
	now  time.Time
}

func newMeterTest(t *testing.T, models map[string]ModelSettings) *meterTest {
	t.Helper()
	g := newTestGateway(t, Config{TokenizerFile: "testdata/qwen38-mini-tokenizer.json", Models: models})
	t.Cleanup(func() { g.Close() })
	var body map[string]any
	// A prompt of several cache blocks (256 bytes each), so that a second request is cached.
	msg := "Summarise the notes. " + strings.Repeat("The notes say to buy milk and bread. ", 30)
	if err := json.Unmarshal([]byte(`{"messages":[{"role":"user","content":`+mustJSONString(msg)+`}],"reasoning_budget_tokens":8}`), &body); err != nil {
		t.Fatal(err)
	}
	return &meterTest{t: t, g: g, body: body, now: time.Now()}
}

func (m *meterTest) meter(model, outcome string, nodeU protocol.Usage, got int, chunks ...string) *usageRecord {
	m.t.Helper()
	mt := newMeter(m.body, nil, m.g.tok)
	mt.Wait()
	sent := &delivered{}
	for i, c := range chunks {
		mt.Chunk([]byte(c))
		if i < got {
			sent.Chunk([]byte(c))
			sent.chunks++
		}
	}
	m.now = m.now.Add(time.Second)
	rec := &usageRecord{Time: m.now, Node: "n-1", Model: model, Outcome: outcome, Usage: nodeU}
	m.g.meterRecord(rec, mt, sent, &nodeConn{id: "n-1"}, "key", nodeU, 4096, m.now)
	m.g.checkAnswer(rec, m.body, 4096)
	return rec
}

func reasoningChunks() []string {
	delta := func(field, s string) string {
		return `{"choices":[{"delta":{` + mustJSONString(field) + `:` + mustJSONString(s) + `}}]}`
	}
	return []string{delta("reasoning_content", strings.Repeat("Let me think about the milk. ", 20)), delta("content", "Buy"),
		delta("content", " milk and bread.")}
}

// A model counted by its nodes is metered from the node's reported counts with a tokenizer loaded,
// as without one; a model not listed is counted by the gateway as before.
func TestModelCountedByNode(t *testing.T) {
	t.Parallel()
	m := newMeterTest(t, map[string]ModelSettings{"mg": {Count: CountNode}})
	nodeU := protocol.Usage{PromptTokens: 500, CompletionTokens: 40}

	rec := m.meter("mg", "ok", nodeU, 3, reasoningChunks()...)
	if rec.Counted != CountNode || rec.Tokens.Prompt != 500 || rec.Tokens.Cached != 0 || rec.Tokens.Completion != 40 {
		t.Errorf("node-counted: counted %q tokens %+v", rec.Counted, rec.Tokens)
	}
	if want := 500*CreditPerPromptToken + 40*CreditPerOutputToken; math.Abs(rec.Credit-want) > 1e-9 {
		t.Errorf("credit %v, want %v", rec.Credit, want)
	}
	// The reasoning-budget rule needs the gateway's count of the reasoning: skipped (the budget is 8).
	if rec.facts.reasoning != -1 || slices.Contains(rec.Checks, checkReasoning) || rec.facts.out != 40 {
		t.Errorf("checks on the node's count: reasoning %d, out %d, checks %v", rec.facts.reasoning, rec.facts.out, rec.Checks)
	}

	// The same prompt again on the same node: cached in the share of the prompt the cache matched.
	rec = m.meter("mg", "ok", nodeU, 3, reasoningChunks()...)
	if rec.Tokens.Cached <= 0 || rec.Tokens.Cached >= 500 {
		t.Errorf("cached share of the node's count: %+v", rec.Tokens)
	}

	// Cancelled: at most a token per chunk the client got; nothing if it got none.
	rec = m.meter("mg", "cancelled", nodeU, 2, reasoningChunks()...)
	if rec.Counted != CountNode || rec.Tokens.Completion != 2 || rec.Credit <= 0 {
		t.Errorf("cancelled after two chunks: %+v credit %v", rec.Tokens, rec.Credit)
	}
	rec = m.meter("mg", "cancelled", nodeU, 0, reasoningChunks()...)
	if rec.Credit != 0 {
		t.Errorf("cancelled before any chunk: credit %v", rec.Credit)
	}

	// Inflated counts are bounded by the gateway's own count of the same text (another tokenizer, so
	// one and a half times it plus slack), and the record says clamped.
	rec = m.meter("mg", "ok", protocol.Usage{PromptTokens: 90000, CompletionTokens: 4000}, 3, reasoningChunks()...)
	mt := newMeter(m.body, nil, m.g.tok)
	mt.Wait()
	for _, c := range reasoningChunks() {
		mt.Chunk([]byte(c))
	}
	ownOut := m.g.tok.Count(mt.Generated(&mt.Output, true)) + 1
	if want := nodeCountBound(len(mt.PromptIDs), 256); rec.Tokens.Prompt != want || !rec.Clamped {
		t.Errorf("inflated prompt: %d (clamped %v), want %d", rec.Tokens.Prompt, rec.Clamped, want)
	}
	if want := nodeCountBound(ownOut, 32); rec.Tokens.Completion != want || want >= 4000 {
		t.Errorf("inflated output: %d, want %d", rec.Tokens.Completion, want)
	}

	// Not listed: the gateway's count, and its reasoning rule, as before.
	rec = m.meter("qwen", "ok", nodeU, 3, reasoningChunks()...)
	if rec.Counted != CountGateway || rec.Tokens.Prompt == 500 || rec.Tokens.Completion == 40 || rec.CreditFactor != 0 {
		t.Errorf("not listed: counted %q tokens %+v factor %v", rec.Counted, rec.Tokens, rec.CreditFactor)
	}
	if rec.facts.reasoning <= 8 || !slices.Contains(rec.Checks, checkReasoning) {
		t.Errorf("not listed: reasoning %d, checks %v; the rule should run (and fail)", rec.facts.reasoning, rec.Checks)
	}
}

// A model's credit factor multiplies the credit in one place, recorded on the usage record.
func TestModelCreditFactor(t *testing.T) {
	t.Parallel()
	m := newMeterTest(t, map[string]ModelSettings{"m15": {CreditFactor: factorOf(1.5)},
		"half": {CreditFactor: factorOf(0.5), Count: CountNode}, "one": {CreditFactor: factorOf(1)}})
	nodeU := protocol.Usage{PromptTokens: 500, CompletionTokens: 40}
	// Each on a node of its own requester's cache: a fresh meter test per model.
	base := m.meter("plain", "ok", nodeU, 3, reasoningChunks()...)
	m2 := newMeterTest(t, m.g.cfg.Models)
	rec := m2.meter("m15", "ok", nodeU, 3, reasoningChunks()...)
	if want := math.Round(base.Tokens.credit()*1.5*1e6) / 1e6; rec.Credit != want || rec.CreditFactor != 1.5 || *rec.Tokens != *base.Tokens {
		t.Errorf("factor 1.5: credit %v (factor %v), want %v; tokens %+v, %+v", rec.Credit, rec.CreditFactor, want, rec.Tokens, base.Tokens)
	}
	if b, _ := json.Marshal(base); strings.Contains(string(b), "credit_factor") {
		t.Errorf("factor 1 recorded: %s", b)
	}
	if b, _ := json.Marshal(rec); !strings.Contains(string(b), `"credit_factor":1.5`) {
		t.Errorf("factor not recorded: %s", b)
	}
	m3 := newMeterTest(t, m.g.cfg.Models)
	if rec := m3.meter("one", "ok", nodeU, 3, reasoningChunks()...); rec.Credit != base.Credit || rec.CreditFactor != 0 {
		t.Errorf("factor 1 listed: %v (factor %v), want %v", rec.Credit, rec.CreditFactor, base.Credit)
	}
	m4 := newMeterTest(t, m.g.cfg.Models)
	rec = m4.meter("half", "ok", nodeU, 3, reasoningChunks()...)
	if want := (500*CreditPerPromptToken + 40*CreditPerOutputToken) * 0.5; math.Abs(rec.Credit-want) > 1e-9 || rec.CreditFactor != 0.5 {
		t.Errorf("node-counted at 0.5: %v (factor %v), want %v", rec.Credit, rec.CreditFactor, want)
	}
	// An answer whose end never reached the client is counted again as cancelled: the factor still applies.
	rec = m2.meter("m15", "ok", nodeU, 2, reasoningChunks()...)
	rec.Outcome = "cancelled"
	mt := newMeter(m2.body, nil, m2.g.tok)
	mt.Wait()
	sent := &delivered{}
	for i, c := range reasoningChunks() {
		mt.Chunk([]byte(c))
		if i < 2 {
			sent.Chunk([]byte(c))
			sent.chunks++
		}
	}
	m2.g.countOutput(rec, mt, sent, nodeU, 4096)
	if want := math.Round(rec.Tokens.credit()*1.5*1e6) / 1e6; rec.Credit != want || want == 0 {
		t.Errorf("undelivered, counted again: %v, want %v", rec.Credit, want)
	}
}

// The factor applies to replays as to any answer, and to a pilot's metered credit.
func TestModelCreditFactorReplayAndPilot(t *testing.T) {
	t.Parallel()
	usage := filepath.Join(t.TempDir(), "usage.jsonl")
	r := newPilotRig(t, func(c *Config) {
		c.TokenizerFile, c.UsageLog = "testdata/qwen38-mini-tokenizer.json", usage
		c.Models = map[string]ModelSettings{"m": {CreditFactor: factorOf(2)}}
	})
	g := r.g
	now := time.Now()
	r.advance(now.Sub(r.clock()))
	rp := testReplay(t, ReplayConfig{}, "", &now)
	src := rp.sourceFor("m")

	node := func(n *nodeConn) (*nodeConn, func(...[]byte)) {
		srv, cli := wsBoth(t)
		n.mu.Lock()
		n.conn, n.pending = srv, map[string]*pendingReq{}
		if n.closed == nil {
			n.closed = make(chan struct{})
		}
		if n.models == nil {
			n.models = []protocol.ModelInfo{{Name: "m", Slots: 1}}
		}
		n.mu.Unlock()
		if n.pilot == "" {
			g.addNodeForTest(n)
		}
		answer := func(chunks ...[]byte) {
			go func() {
				_, b, err := cli.Read(context.Background())
				if err != nil {
					return
				}
				var req protocol.Msg
				json.Unmarshal(b, &req)
				n.mu.Lock()
				p := n.pending[req.ReqID]
				n.mu.Unlock()
				for _, c := range chunks {
					p.deliver(protocol.Msg{Type: protocol.TypeChunk, ReqID: req.ReqID, Data: c})
				}
				p.deliver(protocol.Msg{Type: protocol.TypeDone, ReqID: req.ReqID, Usage: &protocol.Usage{PromptTokens: 90, CompletionTokens: 3}})
			}()
		}
		return n, answer
	}
	acct, answerAcct := node(&nodeConn{id: "n-b", account: "gh:2", operator: "op-b", ip: "192.0.2.1"})
	id1, cred1 := r.create()
	r.bind(id1, "5")
	p1, answerP1 := node(r.pilotNode(cred1, 1))

	checked := &nodeConn{id: "n-a", account: "gh:1", operator: "op-a", ip: "203.0.113.5"}
	raw := []byte(`{"model":"m","messages":[{"role":"user","content":"Prove that two plus two is four."}],` +
		`"chat_template_kwargs":{"enable_thinking":false},"temperature":0.6,"n_probs":20,"stream":true}`)
	rt := &route{want: "m", class: ClassScience, project: "lab", exclude: map[string]bool{}}
	c := &replayCapture{n: checked, model: "m", reqID: "req-1", raw: raw, toks: replayToks(3, 0.9), sampled: true, toolAt: -1,
		project: "lab", who: "lab-key", rt: rt}
	answer := [][]byte{chunkJSON("Two", "", false, "", "Two"), chunkJSON(" plus two is four.", "", false, "stop", " plus", " two", " is", " four.")}
	for _, n := range []*nodeConn{acct, p1} {
		if !reserveCheckSlot(g, n, "m") {
			t.Fatalf("no free slot on %s", n.id)
		}
	}
	answerAcct(answer...)
	answerP1(answer...)
	replayRun(g, rp, c, src, []replayCand{candOf(acct), candOf(p1)}, func() bool { return false })

	body, _ := replayBody(raw, "m")
	var nb map[string]any
	json.Unmarshal(body, &nb)
	mt := newMeter(nb, nil, g.tok)
	mt.Wait()
	wantTok := creditTokens{Prompt: len(mt.PromptIDs), Completion: g.tok.Count("Two plus two is four.") + 1}
	want := math.Round(wantTok.credit()*2*1e6) / 1e6

	g.use.mu.Lock()
	g.use.f.Sync()
	g.use.mu.Unlock()
	b, err := os.ReadFile(usage)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var rec usageRecord
		if json.Unmarshal([]byte(l), &rec) != nil || rec.ReplayOf != "req-1" {
			continue
		}
		seen++
		if rec.Tokens == nil || *rec.Tokens != wantTok || rec.Credit != want || rec.CreditFactor != 2 {
			t.Errorf("%s: tokens %+v credit %v factor %v, want %+v %v 2", rec.Node, rec.Tokens, rec.Credit, rec.CreditFactor, wantTok, want)
		}
	}
	if seen != 2 {
		t.Fatalf("%d replay records, want 2", seen)
	}
	if e := g.credit.node("n-b"); e == nil || math.Abs(e.total()-want) > 1e-9 {
		t.Errorf("the node's ledger: %+v, want %v", e, want)
	}
	if pr, _ := g.sci.pilot("boinc", id1); math.Abs(pr.Metered-want) > 1e-9 {
		t.Errorf("the pilot's metered credit: %v, want %v", pr.Metered, want)
	}
}

// A test node's answer grants no credit, to the ledger or the account, and is recorded with credit 0 and
// test_node; a normal node's answer is credited as before. Clearing the mark credits it again.
func TestTestNodeEarnsNoCredit(t *testing.T) {
	t.Parallel()
	s, err := OpenAccountStore(filepath.Join(t.TempDir(), "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.SetMaxActive(10)
	s.SignIn("gh:1", time.Now())
	_, testID, _ := s.AddNode("gh:1", "dev box", time.Now(), nil)
	_, plainID, _ := s.AddNode("gh:1", "rig", time.Now(), nil)
	if changed, err := s.SetTestNode(testID, true, "staging", time.Now()); err != nil || !changed {
		t.Fatalf("marking: %v %v", changed, err)
	}
	g := withRoutingForTest(&Gateway{accounts: s, credit: newCreditLedger()})
	answer := func(id string) *usageRecord {
		rec := &usageRecord{Time: time.Now(), Node: id, Outcome: "ok", Credit: 5}
		g.grantCredit(&nodeConn{id: id, account: "gh:1", operator: "op-1"}, rec)
		return rec
	}
	if rec := answer(testID); rec.Credit != 0 || !rec.TestNode {
		t.Errorf("a test node's record: credit %v, test_node %v", rec.Credit, rec.TestNode)
	}
	if e := g.credit.node(testID); e != nil && e.total() != 0 {
		t.Errorf("a test node got %v credit in the ledger", e.total())
	}
	if rec := answer(plainID); rec.Credit != 5 || rec.TestNode {
		t.Errorf("a normal node's record: credit %v, test_node %v", rec.Credit, rec.TestNode)
	}
	if got := g.credit.node(plainID).total(); got != 5 {
		t.Errorf("a normal node's ledger credit %v, want 5", got)
	}
	if got := g.credit.account("gh:1").Total; got != 5 {
		t.Errorf("the account's credit %v, want 5 (the normal node's only)", got)
	}
	raw, _ := json.Marshal(usageRecord{Node: testID, TestNode: true})
	if !bytes.Contains(raw, []byte(`"test_node":true`)) {
		t.Errorf("the usage record lacks test_node: %s", raw)
	}
	if _, err := s.SetTestNode(testID, false, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if rec := answer(testID); rec.Credit != 5 || rec.TestNode {
		t.Errorf("after the mark is cleared: credit %v, test_node %v", rec.Credit, rec.TestNode)
	}
}

// The mark is kept in the accounts file: a store opened afresh (a restart) reads it, reason and time.
// Pilots, unknown nodes and reasons with control characters are refused; a marked node is not revoked.
func TestTestNodeSurvivesRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "a.json")
	s, _ := OpenAccountStore(path)
	s.SignIn("gh:1", time.Now())
	_, id, _ := s.AddNode("gh:1", "dev box", time.Now(), nil)
	at := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	if _, err := s.SetTestNode(id, true, "  dev build  ", at); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.SetTestNode(id, true, "dev build", at.Add(time.Hour)); err != nil || changed {
		t.Errorf("marking again with the same reason: changed %v, %v", changed, err)
	}
	for _, bad := range []string{"p-0123456789ab", "n-00000000", "home-1", ""} {
		if _, err := s.SetTestNode(bad, true, "", at); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := s.SetTestNode(id, true, "line\nbreak", at); err == nil {
		t.Error("a reason with a control character accepted")
	}
	test := func(s *AccountStore) *NodeTest {
		a, _, _ := s.Get("gh:1")
		return a.Nodes[0].Test
	}
	again, err := OpenAccountStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := test(again); got == nil || *got != (NodeTest{At: at, Reason: "dev build"}) {
		t.Fatalf("after a restart: %+v", got)
	}
	if err := again.RevokeNode("gh:1", id); err == nil || !strings.Contains(err.Error(), "test node") {
		t.Errorf("revoking a marked node: %v", err)
	}
	if _, err := again.SetTestNode(id, false, "", at); err != nil {
		t.Fatal(err)
	}
	if test(again) != nil {
		t.Error("still a test node after off")
	}
	if _, err := again.SetTestNode(id, false, "", at); err == nil {
		t.Error("clearing a node that is no test node accepted")
	}
	if err := again.RevokeNode("gh:1", id); err != nil {
		t.Errorf("revoking after the mark is cleared: %v", err)
	}
}

// The account page's row of a test node says it earns no credit; the live answer carries the mark; a normal
// node's row says nothing of it.
func TestTestNodeOnAccountPage(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, nil)
	r.addAccount("gh:1", StatusActive)
	_, testID, err := r.g.accounts.AddNode("gh:1", "dev box", r.clock(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, plainID, _ := r.g.accounts.AddNode("gh:1", "rig", r.clock(), nil)
	if _, err := r.g.accounts.SetTestNode(testID, true, "", r.clock()); err != nil {
		t.Fatal(err)
	}
	d := r.g.accountData("gh:1")
	for _, n := range d.Nodes {
		if want := n.ID == testID; n.Test != want || n.Live.Test != want {
			t.Errorf("%s: Test %v, live %v, want %v", n.ID, n.Test, n.Live.Test, want)
		}
	}
	raw, _ := json.Marshal(d.live())
	if strings.Count(string(raw), `"test":true`) != 1 {
		t.Errorf("the live answer: %s", raw)
	}
	page := r.page("gh:1")
	if strings.Count(page, "Test node: earns no credit") != 1 {
		t.Errorf("the page has %d test-node marks, want 1", strings.Count(page, "Test node: earns no credit"))
	}
	i, j := strings.Index(page, `data-node-id="`+testID+`"`), strings.Index(page, `data-node-id="`+plainID+`"`)
	k := strings.Index(page, "data-node-test")
	if i < 0 || j < 0 || k < 0 || !((i < j && i < k && k < j) || (j < i && i < k)) {
		t.Errorf("the mark is not in the test node's row (test %d, plain %d, mark %d)", i, j, k)
	}
}

// The nodes of one account share one cap a UTC day: credit above it is not granted, another account
// and the next day are untouched, and a cap of 0 is no cap.
func TestLedgerDayCap(t *testing.T) {
	t.Parallel()
	l := newCreditLedger()
	if l.maxDay != defaultMaxCreditPerDay {
		t.Fatalf("the default cap is %v, want the pilot accounts' %v", l.maxDay, float64(defaultMaxCreditPerDay))
	}
	l.maxDay = 100
	now := time.Date(2026, 3, 4, 23, 0, 0, 0, time.UTC)
	grant := func(node, account, operator string, c float64, at time.Time) (float64, bool, bool) {
		return l.grant(node, account, operator, c, time.Time{}, time.Time{}, at)
	}
	if got, bound, _ := grant("n-1", "gh:1", "", 60, now); got != 60 || bound {
		t.Fatalf("below the cap: granted %v, bound %v", got, bound)
	}
	// A second node of the account gets what is left, and the first time is reported once.
	if got, bound, first := grant("n-2", "gh:1", "", 60, now); got != 40 || !bound || !first {
		t.Fatalf("across the cap: granted %v, bound %v, first %v; want 40, true, true", got, bound, first)
	}
	if got, bound, first := grant("n-1", "gh:1", "", 60, now); got != 0 || !bound || first {
		t.Fatalf("at the cap: granted %v, bound %v, first %v; want 0, true, false", got, bound, first)
	}
	if a := l.account("gh:1"); a.Total != 100 || a.TodayAt(now) != 100 {
		t.Fatalf("the account has %v (today %v), want 100", a.Total, a.TodayAt(now))
	}
	if n1, n2 := l.node("n-1"), l.node("n-2"); n1.Total != 60 || n2.Total != 40 {
		t.Fatalf("the nodes have %v and %v, want 60 and 40", n1.Total, n2.Total)
	}
	// A node that earned nothing under the cap gets no entry.
	if got, _, _ := grant("n-3", "gh:1", "", 5, now); got != 0 || l.node("n-3") != nil {
		t.Fatalf("a capped node: granted %v, entry %+v", got, l.node("n-3"))
	}
	// Another account has its own count.
	if got, bound, _ := grant("n-9", "gh:2", "", 70, now); got != 70 || bound {
		t.Fatalf("another account: granted %v, bound %v", got, bound)
	}
	// The next UTC day starts at 0, and its first binding is reported again.
	next := now.Add(2 * time.Hour)
	if got, bound, _ := grant("n-1", "gh:1", "", 90, next); got != 90 || bound {
		t.Fatalf("the next day: granted %v, bound %v", got, bound)
	}
	if got, bound, first := grant("n-2", "gh:1", "", 90, next); got != 10 || !bound || !first {
		t.Fatalf("the next day's cap: granted %v, bound %v, first %v; want 10, true, true", got, bound, first)
	}
	if a := l.account("gh:1"); a.Total != 200 {
		t.Fatalf("the account's total %v, want 200: earlier credit is untouched", a.Total)
	}
	l.maxDay = 0
	if got, bound, _ := grant("n-1", "gh:1", "", 1000, next); got != 1000 || bound {
		t.Fatalf("no cap: granted %v, bound %v", got, bound)
	}
}

// An answer metered before midnight and granted after another node of the account has moved to the
// next day counts against that day: it finds no fresh allowance. An answer that fits exactly is
// granted whole, whatever the sum's rounding.
func TestLedgerDayCapLateAnswerAndExactFit(t *testing.T) {
	t.Parallel()
	l := newCreditLedger()
	l.maxDay = 100
	late := time.Date(2026, 3, 4, 23, 59, 59, 0, time.UTC)
	next := late.Add(2 * time.Second)
	grant := func(node string, c float64, at time.Time) (float64, bool) {
		got, bound, _ := l.grant(node, "gh:1", "", c, time.Time{}, time.Time{}, at)
		return got, bound
	}
	grant("n-1", 100, late)
	grant("n-2", 100, next)
	if got, bound := grant("n-1", 50, late); got != 0 || !bound {
		t.Fatalf("a late answer after the day turned: granted %v, bound %v; want 0, true", got, bound)
	}
	l = newCreditLedger()
	l.maxDay = 1_800_000
	grant("n-1", 1799999.99875, next)
	if got, bound := grant("n-1", 0.00125, next); got != 0.00125 || bound {
		t.Fatalf("an answer that fits exactly: granted %v, bound %v; want 0.00125, false", got, bound)
	}
	if got, bound := grant("n-1", 0.00125, next); got != 0 || !bound {
		t.Fatalf("the next one: granted %v, bound %v; want 0, true", got, bound)
	}
}

// max_node_credit_per_account_day sets the cap: unset is the default, -1 none, other negatives refused.
func TestNodeDayCapConfig(t *testing.T) {
	t.Parallel()
	for v, want := range map[float64]float64{0: defaultMaxCreditPerDay, 250: 250, -1: 0} {
		g, err := New(Config{MaxNodeCreditPerAccountDay: v}, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatalf("%v: %v", v, err)
		}
		if g.credit.maxDay != want {
			t.Errorf("%v: the cap is %v, want %v", v, g.credit.maxDay, want)
		}
		g.Close()
	}
	if _, err := New(Config{MaxNodeCreditPerAccountDay: -5}, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Error("a cap of -5 was accepted")
	}
}

// Nodes of a config token have no account: the cap counts per operator name, apart from any account's.
func TestLedgerDayCapPerOperator(t *testing.T) {
	t.Parallel()
	l := newCreditLedger()
	l.maxDay = 100
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	grant := func(node, account, operator string, c float64) float64 {
		got, _, _ := l.grant(node, account, operator, c, time.Time{}, time.Time{}, now)
		return got
	}
	if a, b := grant("home-1", "", "owner", 80), grant("home-2", "", "owner", 80); a != 80 || b != 20 {
		t.Fatalf("one operator's nodes: %v and %v, want 80 and 20", a, b)
	}
	if got := grant("lab-1", "", "other", 80); got != 80 {
		t.Fatalf("another operator: %v, want 80", got)
	}
	// An account named like an operator is another owner.
	if got := grant("n-1", "owner", "", 80); got != 80 {
		t.Fatalf("an account named like the operator: %v, want 80", got)
	}
	if o := l.f.Operators["owner"]; o.Total != 100 {
		t.Fatalf("the operator has %v, want 100", o.Total)
	}
}

// The day's count is the ledger's own: after a save and a load (a restart) the cap still holds, and
// credit granted before the cap existed stays as it was.
func TestLedgerDayCapSurvivesRestart(t *testing.T) {
	t.Parallel()
	l := newCreditLedger()
	l.path = filepath.Join(t.TempDir(), "credit.json")
	l.maxDay = 0 // as before the cap
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	l.grant("n-1", "gh:1", "", 250, time.Time{}, time.Time{}, now.Add(-24*time.Hour))
	l.maxDay = 100
	l.grant("n-1", "gh:1", "", 70, time.Time{}, time.Time{}, now)
	if err := l.save(); err != nil {
		t.Fatal(err)
	}
	l2 := newCreditLedger()
	l2.path, l2.maxDay = l.path, 100
	l2.load(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if got, bound, _ := l2.grant("n-2", "gh:1", "", 70, time.Time{}, time.Time{}, now.Add(time.Hour)); got != 30 || !bound {
		t.Fatalf("after a restart: granted %v, bound %v; want 30, true", got, bound)
	}
	if a := l2.account("gh:1"); a.Total != 350 {
		t.Fatalf("the account's total %v, want 350 (250 from before the cap, 100 today)", a.Total)
	}
}

// Final pilot credit in the ledger does not count against the installed nodes' cap, and the cap does
// not cut it.
func TestLedgerDayCapApartFromPilots(t *testing.T) {
	t.Parallel()
	l := newCreditLedger()
	l.maxDay = 100
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	if !l.grantPilot("p-1", "boinc:7:gh:1", "gh:1", 500, time.Time{}, time.Time{}, now, now) {
		t.Fatal("the pilot was not added")
	}
	if got, bound, _ := l.grant("n-1", "gh:1", "", 100, time.Time{}, time.Time{}, now); got != 100 || bound {
		t.Fatalf("a node next to pilot credit: granted %v, bound %v; want 100, false", got, bound)
	}
	if !l.grantPilot("p-2", "boinc:7:gh:1", "gh:1", 500, time.Time{}, time.Time{}, now, now) {
		t.Fatal("the second pilot was not added")
	}
	if a := l.account("gh:1"); a.Total != 1100 {
		t.Fatalf("the account's total %v, want 1100", a.Total)
	}
}

// grantCredit writes what was metered and what was granted into the usage record when the cap binds,
// logs it once a day for the account, and leaves a record the cap did not cut as it was.
func TestGrantCreditRecordsDayCap(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	g := withRoutingForTest(&Gateway{credit: newCreditLedger()})
	g.log = slog.New(slog.NewTextHandler(&logs, nil))
	g.credit.maxDay = 12
	now := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	answer := func(id string) *usageRecord {
		rec := &usageRecord{Time: now, Node: id, Outcome: "ok", Credit: 5}
		g.grantCredit(&nodeConn{id: id, account: "gh:1", operator: "op-1"}, rec)
		return rec
	}
	for range 2 {
		if rec := answer("n-1"); rec.Credit != 5 || rec.MeteredCredit != 0 {
			t.Fatalf("below the cap: credit %v, metered %v", rec.Credit, rec.MeteredCredit)
		}
	}
	rec := answer("n-2")
	if rec.Credit != 2 || rec.MeteredCredit != 5 {
		t.Fatalf("across the cap: credit %v, metered %v; want 2 and 5", rec.Credit, rec.MeteredCredit)
	}
	raw, _ := json.Marshal(rec)
	if !bytes.Contains(raw, []byte(`"credit":2`)) || !bytes.Contains(raw, []byte(`"metered_credit":5`)) {
		t.Errorf("the usage record: %s", raw)
	}
	for range 3 {
		if rec := answer("n-1"); rec.Credit != 0 || rec.MeteredCredit != 5 {
			t.Fatalf("at the cap: credit %v, metered %v; want 0 and 5", rec.Credit, rec.MeteredCredit)
		}
	}
	if got := g.credit.account("gh:1").Total; got != 12 {
		t.Errorf("the account has %v, want the cap, 12", got)
	}
	if n := strings.Count(logs.String(), "daily credit cap reached"); n != 1 {
		t.Errorf("%d log lines for one account on one day, want 1:\n%s", n, logs.String())
	}
	if strings.Contains(logs.String(), "gh:1") || !strings.Contains(logs.String(), g.pseudonym("gh:1")) {
		t.Errorf("the log names the account by its id, not its pseudonym:\n%s", logs.String())
	}
	// Nothing granted: the record has metered_credit and no credit.
	if raw, _ := json.Marshal(answer("n-1")); bytes.Contains(raw, []byte(`"credit":`)) || !bytes.Contains(raw, []byte(`"metered_credit":5`)) {
		t.Errorf("the usage record of an answer at the cap: %s", raw)
	}
	// A failed answer earns nothing and is no cap record.
	failed := &usageRecord{Time: now, Node: "n-1", Outcome: "failed", Credit: 5}
	g.grantCredit(&nodeConn{id: "n-1", account: "gh:1"}, failed)
	if failed.MeteredCredit != 0 {
		t.Errorf("a failed answer has metered_credit %v", failed.MeteredCredit)
	}
}
