// The bridge's client against the connector API's golden files (protocol/testdata/connector/). The answers
// there are the gateway's own, written by its real handlers (gateway/connector_json_test.go); here the
// bridge's client decodes each one. Each request body the bridge sends must be its file byte for byte: the
// gateway's test posts those files to its handlers. So a field renamed, retyped or dropped on either side
// fails one of the two tests in the same change.
//
// After a deliberate change to what the bridge sends: go test ./boinc/bridge -run TestConnectorContract
// -update-connector, read the diff, then run the gateway's TestConnectorJSON.
//
// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/protocol"
)

var updateConnector = flag.Bool("update-connector", false, "rewrite the request bodies in protocol/testdata/connector/ from what the bridge sends")

const connectorDir = "../../protocol/testdata/connector"

// contractGW answers each call with one golden file and keeps the call.
type contractGW struct {
	t      *testing.T
	mu     sync.Mutex
	status int
	file   string
	method string
	uri    string
	ctype  string
	auth   string
	body   []byte
}

func newContractGW(t *testing.T) (*contractGW, *Gateway) {
	c := &contractGW{t: t}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.method, c.uri, c.ctype, c.auth, c.body = r.Method, r.URL.RequestURI(), r.Header.Get("Content-Type"), r.Header.Get("Authorization"), body
		b, err := os.ReadFile(filepath.Join(connectorDir, c.file))
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(c.status)
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return c, NewGateway(srv.URL, "boinc", testKey)
}

// answer makes the next call get file with status.
func (c *contractGW) answer(status int, file string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status, c.file = status, file
}

// want checks the last call: its method and URI, the key, and its body, which must be the golden file body
// byte for byte ("": no body). With -update-connector it writes the body there instead.
func (c *contractGW) want(method, uri, body string) {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.method != method || c.uri != uri || c.auth != "Bearer "+testKey {
		c.t.Errorf("call %s %s (%q), want %s %s with the key", c.method, c.uri, c.auth, method, uri)
	}
	if body == "" {
		if len(c.body) != 0 || c.ctype != "" {
			c.t.Errorf("%s %s: a body (%s) or content type (%q) where none was due", method, uri, c.body, c.ctype)
		}
		return
	}
	if c.ctype != "application/json" {
		c.t.Errorf("%s %s: content type %q", method, uri, c.ctype)
	}
	sent := append(bytes.Clone(c.body), '\n')
	path := filepath.Join(connectorDir, body)
	if *updateConnector {
		if err := os.WriteFile(path, sent, 0o644); err != nil {
			c.t.Fatal(err)
		}
		return
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		c.t.Fatal(err)
	}
	if !bytes.Equal(sent, saved) {
		c.t.Errorf("%s %s: the bridge sends\n%s\nnot %s:\n%s", method, uri, sent, path, saved)
	}
}

func utc(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, time.UTC)
}

// contractHost is the reported host in the golden files: what reported() makes of a BOINC 8.2 host.
var contractHost = hostRecord{HostInfo: HostInfo{OS: "Microsoft Windows", Misc: misc("NVIDIA GeForce RTX 4060 Ti", 16380, "57260")},
	OSVersion: "Professional x64 Edition, (10.00.22631.00)", PlanClass: "cuda_std", VersionNum: 113, Platform: "windows_x86_64"}.reported().Clean()

func TestConnectorContract(t *testing.T) {
	c, gw := newContractGW(t)
	ctx := context.Background()
	const base = "/v1/connectors/boinc"
	const b = "p-00000000000b"

	c.answer(200, "demand.json")
	d, err := gw.Demand(ctx)
	c.want("GET", base+"/demand", "")
	if err != nil || !d.Chat.Enabled || d.Chat.Tier != "standard" || d.Chat.Cancel == nil || len(d.Tiers) != 2 ||
		d.Pilots["created"] != 1 || d.Pilots["outstanding"] != 1 {
		t.Errorf("demand: %+v %v", d, err)
	}
	if _, ok := d.Tiers["big"]; !ok {
		t.Errorf("demand: no big tier: %+v", d.Tiers)
	}
	c.answer(200, "demand-untiered.json")
	if d, err := gw.Demand(ctx); err != nil || d.Tiers != nil || d.Chat.Enabled {
		t.Errorf("demand without tiers: %+v %v", d, err)
	}

	deadline := utc(2026, 11, 20, 12, 0)
	c.answer(201, "pilot-create.json")
	p, cred, err := gw.CreatePilot(ctx, deadline, "big", false)
	c.want("POST", base+"/pilots", "pilot-create-request.json")
	if err != nil || p.ID != b || cred != "pc-00000000000b.AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8" || p.State != protocol.PilotCreated ||
		p.Tier != "big" || !p.Deadline.Equal(deadline) || !p.Created.Equal(utc(2026, 11, 18, 12, 1)) || p.TargetHost != "" {
		t.Errorf("create: %+v %q %v", p, cred, err)
	}
	c.answer(201, "pilot-create-chat.json")
	p, _, err = gw.CreatePilot(ctx, deadline, "standard", true)
	c.want("POST", base+"/pilots", "pilot-create-chat-request.json")
	if err != nil || p.ID != "p-00000000000c" || p.Tier != "standard" || p.TargetUser != "6" || p.TargetHost != "h6" {
		t.Errorf("create a chat pilot: %+v %v", p, err)
	}

	c.answer(200, "pilot-bind.json")
	p, err = gw.Bind(ctx, b, "6", "8", "3")
	c.want("POST", base+"/pilots/"+b+"/bind", "bind-request.json")
	if err != nil || p.ID != b || p.State != protocol.PilotBound || p.User != "6" || p.Host != "8" || p.Team != "3" || p.EndReason != "" {
		t.Errorf("bind: %+v %v", p, err)
	}
	c.answer(204, "error.json") // 204: no body goes out
	err = gw.ReportHost(ctx, b, contractHost)
	c.want("POST", base+"/pilots/"+b+"/reported-host", "reported-host-request.json")
	if err != nil {
		t.Errorf("reported host: %v", err)
	}
	c.answer(200, "pilot-reported.json")
	err = gw.Reported(ctx, b, "success")
	c.want("POST", base+"/pilots/"+b+"/reported", "reported-request.json")
	if err != nil {
		t.Errorf("reported: %v", err)
	}
	c.answer(204, "error.json") // 204: no body goes out
	err = gw.HostReport(ctx, protocol.HostReport{WindowMinutes: 15, Asked: 9, Busy: 3, EligibleIdle: 2,
		Ineligible: map[string]int{"gpu_memory": 2, "no_nvidia_gpu": 1, "platform": 1}})
	c.want("POST", base+"/hosts", "hosts-request.json")
	if err != nil {
		t.Errorf("hosts: %v", err)
	}

	c.answer(200, "pilot-reported.json") // GET .../pilots/{pid} answers the same PilotAnswer
	p, err = gw.Pilot(ctx, b)
	c.want("GET", base+"/pilots/"+b, "")
	if err != nil || p.ID != b || p.State != protocol.PilotEnded || p.Bound == nil || p.User != "6" || p.Host != "8" {
		t.Errorf("pilot: %+v %v", p, err)
	}
	if p.ReportedHost == nil || !reflect.DeepEqual(*p.ReportedHost, contractHost) {
		t.Errorf("pilot's reported host: %+v, want %+v", p.ReportedHost, contractHost)
	}
	if _, err := gw.Pilot(ctx, "p-00000000000a"); err == nil {
		t.Error("no error for an answer about another pilot")
	}

	c.answer(200, "pilots.json")
	ps, err := gw.Pilots(ctx, protocol.PilotEnded)
	c.want("GET", base+"/pilots?limit=500&state=ended", "")
	if err != nil || len(ps) != 2 || ps[0].ID != b || ps[0].State != protocol.PilotEnded || ps[0].EndReason != "reported: success" ||
		ps[1].ID != "p-00000000000a" || ps[1].Host != "h6" {
		t.Errorf("pilots: %+v %v", ps, err)
	}

	c.answer(200, "credit-pending.json")
	cr, err := gw.Credit(ctx, b)
	c.want("GET", base+"/pilots/"+b+"/credit", "")
	if err != nil || cr.Final || cr.FinalAt == nil || !cr.FinalAt.Equal(utc(2026, 11, 19, 12, 11)) || cr.Credit != nil || cr.Withheld != "" {
		t.Errorf("credit not final yet: %+v %v", cr, err)
	}
	c.answer(200, "credit-final.json")
	if cr, err := gw.Credit(ctx, b); err != nil || !cr.Final || cr.Credit == nil || *cr.Credit != 2.5 || cr.Withheld != "" {
		t.Errorf("final credit: %+v %v", cr, err)
	}
	c.answer(200, "credit-withheld.json")
	if cr, err := gw.Credit(ctx, "p-00000000000a"); err != nil || !cr.Final || cr.Credit == nil || *cr.Credit != 0 ||
		cr.Withheld != "guard: download-and-execute" {
		t.Errorf("withheld credit: %+v %v", cr, err)
	}
	c.answer(404, "error.json")
	_, err = gw.Credit(ctx, "p-000000000000")
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusNotFound || ae.Message != "no such pilot" {
		t.Errorf("an unknown pilot's credit: %v", err)
	}

	c.answer(200, "requests.json")
	qs, err := gw.Requests(ctx)
	c.want("GET", base+"/requests", "")
	if err != nil || len(qs) != 5 {
		t.Fatalf("requests: %+v %v", qs, err)
	}
	if q := qs[0]; q.ID != "r-0000000000000001" || q.Kind != "create_link" || q.UserName != "Ada" || q.Email != "ada@example.org" ||
		q.PasswdHash == "" || !q.OwnEmail || !q.Consent || !q.Created.Equal(utc(2026, 11, 18, 12, 0)) {
		t.Errorf("create_link: %+v", q)
	}
	if q := qs[2]; q.Kind != "claim" || q.AccountKey == "" || q.Email != "" {
		t.Errorf("claim by account key: %+v", q)
	}
	if q := qs[3]; q.Kind != "claim" || q.AccountKey != "" || q.Email != "cy@example.org" || q.PasswdHash == "" {
		t.Errorf("claim by address and password: %+v", q)
	}
	if q := qs[4]; q.Kind != "show_password" || q.User != "902" || q.Email != "902@nomail.test" || q.CreateRequest != "r-00000000000000c1" {
		t.Errorf("show_password: %+v", q)
	}

	c.answer(200, "request-result.json")
	err = gw.Answer(ctx, qs[0].ID, Answer{OK: true, User: "900", Key: "900_0123456789abcdef0123456789abcdef"})
	c.want("POST", base+"/requests/r-0000000000000001", "answer-link.json")
	if err != nil {
		t.Errorf("answer: %v", err)
	}
	refusal, _ := createRefusal(&RPCError{Num: errDBNotUnique})
	c.answer(200, "request-result-failed.json")
	err = gw.Answer(ctx, qs[1].ID, refusal)
	c.want("POST", base+"/requests/r-0000000000000002", "answer-email-taken.json")
	if err != nil {
		t.Errorf("refusal: %v", err)
	}
	c.answer(200, "request-result-password.json")
	err = gw.Answer(ctx, qs[4].ID, Answer{OK: true, Password: "0123456789abcdef0123456789abcdef"})
	c.want("POST", base+"/requests/r-0000000000000005", "answer-password.json")
	if err != nil {
		t.Errorf("password: %v", err)
	}

	c.answer(200, "ban-notices.json")
	ns, err := gw.BanNotices(ctx)
	c.want("GET", base+"/ban-notices", "")
	if err != nil || len(ns) != 2 || ns[0].User != "5" || !ns[0].BannedAt.Equal(utc(2026, 12, 7, 12, 0)) {
		t.Fatalf("ban notices: %+v %v", ns, err)
	}
	c.answer(200, "ban-notice-sent.json")
	sent, why, err := gw.SendBanNotice(ctx, ns[0].User, "crunch@example.org", ns[0].BannedAt)
	c.want("POST", base+"/ban-notices/5", "ban-notice-request.json")
	if err != nil || !sent || why != "" {
		t.Errorf("ban notice sent: %v %q %v", sent, why, err)
	}
	c.answer(200, "ban-notice-unsent.json")
	if sent, why, err := gw.SendBanNotice(ctx, ns[1].User, "6@nomail.test", ns[1].BannedAt); err != nil || sent || why != "pseudonymous" {
		t.Errorf("ban notice not sent: %v %q %v", sent, why, err)
	}
}
