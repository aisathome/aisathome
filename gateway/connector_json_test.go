// Golden files of the connector API (protocol/connector.go; PROTOCOL.md, "Connector API"): each answer a
// connector gets, built here through the gateway's real handlers with a fixed clock and fixed ids, and kept in
// ../protocol/testdata/connector/<file> byte for byte as the handler writes it. The request bodies there are
// the BOINC bridge's (boinc/bridge/contract_test.go checks that the bridge sends exactly them); this test posts
// them to the handlers. The bridge's test decodes these answers with the bridge's client, and the protocol
// package's test decodes every file into its type and encodes it back to the same bytes.
//
// After a deliberate change to an answer: go test ./gateway -run TestConnectorJSON -update-connector, read the
// diff, then run the bridge's and the protocol package's tests.
//
// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var updateConnector = flag.Bool("update-connector", false, "rewrite the answers in ../protocol/testdata/connector/ from the handlers")

const connectorGoldenDir = "../protocol/testdata/connector"

// connectorGolden compares an answer, its ids made fixed by fix (if not nil), with the file byte for byte, or
// with -update-connector writes it there.
func connectorGolden(t *testing.T, file string, body []byte, fix *strings.Replacer) {
	t.Helper()
	if fix != nil {
		body = []byte(fix.Replace(string(body)))
	}
	path := filepath.Join(connectorGoldenDir, file)
	if *updateConnector {
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (-update-connector writes it)", err)
	}
	if !bytes.Equal(body, want) {
		t.Errorf("%s is not what the handler answers now (-update-connector rewrites it). The answer:\n%s", path, body)
	}
}

// connectorBody is a request body the bridge sends, from the golden files.
func connectorBody(t *testing.T, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(connectorGoldenDir, file))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// connectorCall runs one call to h with the boinc connector's key, as the bridge makes it (a JSON body only
// with a body), and returns the answer, which must have status code.
func connectorCall(t *testing.T, h http.Handler, code int, method, path string, body []byte) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.7:4000"
	req.Header.Set("Authorization", "Bearer "+testConnectorKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != code {
		t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, w.Code, code, w.Body)
	}
	return w.Body.Bytes()
}

// fixedCredential is a pilot credential for the golden files: the pilot's hex, a fixed secret.
func fixedCredential(hex string) string {
	return "pc-" + hex + ".AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
}

// The pilots' calls and the demand, on a tiered connector with chat pilots. Pilot a (standard) ran on host h6 and ended,
// its credit withheld; a minute later b is created in the big tier, bound, serves one answer for 10 minutes, drops, and is
// reported; c is a chat pilot for h6.
func TestConnectorJSON(t *testing.T) {
	t.Parallel()
	r := pilotTierRig(t, func(c *Config) { c.Connectors[0].PilotsChatEnabled, c.Connectors[0].ChatHeadroom = true, 1 })
	h := r.g.Handler()
	r.optIn("gh:6", "6", true)
	r.ranPilotOf("6", "standard")
	ended, err := r.g.sci.pilots("boinc", PilotEnded, 10)
	if err != nil || len(ended) != 1 {
		t.Fatalf("pilots: %v %v", ended, err)
	}
	a := ended[0].ID
	if err := r.g.sci.withholdPilot(a, "guard: download-and-execute"); err != nil {
		t.Fatal(err)
	}
	r.advance(time.Minute) // the pilot list is newest first
	var created struct {
		Pilot struct {
			ID string `json:"id"`
		} `json:"pilot"`
		Credential string `json:"credential"`
	}
	createB := connectorCall(t, h, 201, "POST", pilotsPath, connectorBody(t, "pilot-create-request.json"))
	if err := json.Unmarshal(createB, &created); err != nil {
		t.Fatal(err)
	}
	b, credB := created.Pilot.ID, created.Credential
	createC := connectorCall(t, h, 201, "POST", pilotsPath, connectorBody(t, "pilot-create-chat-request.json"))
	if err := json.Unmarshal(createC, &created); err != nil {
		t.Fatal(err)
	}
	c, credC := created.Pilot.ID, created.Credential
	fix := strings.NewReplacer(credB, fixedCredential("00000000000b"), credC, fixedCredential("00000000000c"),
		a, "p-00000000000a", b, "p-00000000000b", c, "p-00000000000c")
	connectorGolden(t, "pilot-create.json", createB, fix)
	connectorGolden(t, "pilot-create-chat.json", createC, fix)
	connectorGolden(t, "pilot-bind.json", connectorCall(t, h, 200, "POST", pilotsPath+"/"+b+"/bind", connectorBody(t, "bind-request.json")), fix)
	if out := connectorCall(t, h, 204, "POST", pilotsPath+"/"+b+"/reported-host", connectorBody(t, "reported-host-request.json")); len(out) != 0 {
		t.Errorf("reported host: %s", out)
	}

	since := r.clock()
	if ok, err := r.g.sci.pilotConnected(b, "aisathome-node/0.9.0", since); !ok || err != nil {
		t.Fatalf("connect: %v %v", ok, err)
	}
	use := pilotUse{ok: true, tokens: creditTokens{Prompt: 1200, Cached: 1024, Completion: 64}, credit: 2.5}
	if _, err := r.g.sci.meterPilot(b, "", use, 10, 15, since); err != nil {
		t.Fatal(err)
	}
	r.advance(10 * time.Minute)
	if err := r.g.sci.pilotDisconnected(b, "pilot: sigterm", since, r.clock()); err != nil {
		t.Fatal(err)
	}
	connectorGolden(t, "pilot-reported.json", connectorCall(t, h, 200, "POST", pilotsPath+"/"+b+"/reported", connectorBody(t, "reported-request.json")), fix)
	connectorGolden(t, "credit-pending.json", connectorCall(t, h, 200, "GET", pilotsPath+"/"+b+"/credit", nil), fix)
	connectorGolden(t, "demand.json", connectorCall(t, h, 200, "GET", "/v1/connectors/boinc/demand", nil), fix)
	if b := connectorCall(t, h, 204, "POST", "/v1/connectors/boinc/hosts", connectorBody(t, "hosts-request.json")); len(b) != 0 {
		t.Errorf("hosts: %s", b)
	}
	connectorGolden(t, "pilots.json", connectorCall(t, h, 200, "GET", pilotsPath+"?limit=500&state=ended", nil), fix)
	r.advance(25 * time.Hour)
	connectorGolden(t, "credit-final.json", connectorCall(t, h, 200, "GET", pilotsPath+"/"+b+"/credit", nil), fix)
	connectorGolden(t, "credit-withheld.json", connectorCall(t, h, 200, "GET", pilotsPath+"/"+a+"/credit", nil), fix)
	connectorGolden(t, "error.json", connectorCall(t, h, 404, "GET", pilotsPath+"/p-000000000000/credit", nil), nil)

	// A connector without tiers: no "tiers" in its demand.
	u := newPilotRig(t, nil)
	connectorGolden(t, "demand-untiered.json", connectorCall(t, u.g.Handler(), 200, "GET", "/v1/connectors/boinc/demand", nil), nil)
}

// People's requests, one of each kind (create_link with and without a chosen password, claim by account key
// and by address and password, show_password), and the answers the bridge gives to three of them.
func TestConnectorJSONRequests(t *testing.T) {
	t.Parallel()
	r := newLinkRig(t, func(c *Config) { c.Connectors[0].Accounts.TermsURL = "https://boinc.test/proj/info.php#terms-of-use" })
	h := r.g.Handler()
	hash := strings.Repeat("5f4dcc3b", 4)
	for i, q := range []*connRequest{
		{Kind: reqCreateLink, Account: "gh:1", UserName: "Ada", Email: "ada@example.org", PasswdHash: hash, OwnEmail: true, OwnPassword: true, Consent: true},
		{Kind: reqCreateLink, Account: "gh:2", UserName: "Bo", Email: "bo@example.org", OwnEmail: true},
		{Kind: reqClaim, Account: "gh:3", AttachKey: acctKey("901")},
		{Kind: reqClaim, Account: "gh:4", Email: "cy@example.org", PasswdHash: hash},
		{Kind: reqShowPW, Account: "gh:5", User: "902", Email: "902@nomail.test", CreateRequest: "r-00000000000000c1"},
	} {
		r.addAccount(q.Account, StatusActive)
		q.Connector = "boinc"
		if err := r.g.sci.addRequest(q, r.clock()); err != nil {
			t.Fatal(err)
		}
		if _, err := r.g.sci.db.Exec(`UPDATE connector_requests SET id = ? WHERE id = ?`, fmt.Sprintf("r-%016x", i+1), q.ID); err != nil {
			t.Fatal(err)
		}
		r.advance(time.Minute)
	}
	connectorGolden(t, "requests.json", connectorCall(t, h, 200, "GET", requestsPath, nil), nil)
	connectorGolden(t, "request-result.json", connectorCall(t, h, 200, "POST", requestsPath+"/r-0000000000000001", connectorBody(t, "answer-link.json")), nil)
	connectorGolden(t, "request-result-failed.json", connectorCall(t, h, 200, "POST", requestsPath+"/r-0000000000000002", connectorBody(t, "answer-email-taken.json")), nil)
	connectorGolden(t, "request-result-password.json", connectorCall(t, h, 200, "POST", requestsPath+"/r-0000000000000005", connectorBody(t, "answer-password.json")), nil)
}

// Ban notices: the list of an account banned with a rule and linked to two users, and the bridge's post of
// one user's real address (sent), then a pseudonymous one for the other (not sent).
func TestConnectorJSONBanNotices(t *testing.T) {
	t.Parallel()
	r := newBanRig(t, true)
	r.linked("gh:1", "5", "6")
	if err := r.g.accounts.BanAccount("gh:1", "the terms of use, 4.2: keeping prompts", r.clock()); err != nil {
		t.Fatal(err)
	}
	connectorGolden(t, "ban-notices.json", connectorCall(t, r.mux, 200, "GET", banNoticesPath, nil), nil)
	connectorGolden(t, "ban-notice-sent.json", connectorCall(t, r.mux, 200, "POST", banNoticesPath+"/5", connectorBody(t, "ban-notice-request.json")), nil)
	pseudonymous := []byte(`{"banned_at":"2026-12-07T12:00:00Z","email":"6@nomail.test"}`)
	connectorGolden(t, "ban-notice-unsent.json", connectorCall(t, r.mux, 200, "POST", banNoticesPath+"/6", pseudonymous), nil)
}
