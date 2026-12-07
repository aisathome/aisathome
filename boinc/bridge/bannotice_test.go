// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// addrBOINC is fakeBOINC with users' addresses (the user table).
type addrBOINC struct {
	*fakeBOINC
	emails map[int64]string
}

func (a *addrBOINC) UserEmail(_ context.Context, id int64) (string, error) { return a.emails[id], nil }

// banGW is the gateway's ban-notice endpoints: pending users, and the addresses posted, once each.
type banGW struct {
	mu      sync.Mutex
	pending []string
	posted  map[string]string
	off     bool            // a gateway from before ban notices: 404
	broken  map[string]bool // users whose post fails (500)
	relist  bool            // list settled users again (an answer the bridge lost)
}

func newBanGW(t *testing.T) (*banGW, string) {
	f := &banGW{posted: map[string]string{}, broken: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/connectors/boinc/ban-notices", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.off || r.Header.Get("Authorization") != "Bearer "+testKey {
			jsonErr(w, 404, "404 page not found")
			return
		}
		var out []map[string]string
		for _, u := range f.pending {
			if _, done := f.posted[u]; done && !f.relist {
				continue
			}
			out = append(out, map[string]string{"user": u, "banned_at": "2026-12-07T12:00:00Z"})
		}
		writeJ(w, 200, map[string]any{"notices": out})
	})
	mux.HandleFunc("POST /v1/connectors/boinc/ban-notices/{user}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body struct {
			Email string `json:"email"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		u := r.PathValue("user")
		if f.broken[u] {
			jsonErr(w, 500, "accounts unavailable")
			return
		}
		if _, done := f.posted[u]; done {
			jsonErr(w, 404, "no pending ban notice for that user")
			return
		}
		f.posted[u] = body.Email
		sent := !strings.HasSuffix(body.Email, "@nomail.test") && body.Email != ""
		writeJ(w, 200, map[string]any{"sent": sent})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func TestBridgeBanNotices(t *testing.T) {
	gw, url := newBanGW(t)
	gw.pending = []string{"5", "6", "7", "not-boinc"}
	store := &addrBOINC{fakeBOINC: newFakeBOINC(), emails: map[int64]string{5: "crunch@example.org", 6: "u6.x@nomail.test"}}
	logs := &bytes.Buffer{}
	b, err := New(testConfig(t, url), testKey, store, store.fakeBOINC, store.fakeBOINC, slog.New(slog.NewTextHandler(&lockedWriter{w: logs}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // banNoticesPerPass a pass
		if err := b.BanNotices(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(gw.posted) != 3 || gw.posted["5"] != "crunch@example.org" || gw.posted["6"] != "u6.x@nomail.test" || gw.posted["7"] != "" {
		t.Fatalf("posted: %v", gw.posted)
	}
	// The gateway lists them again (its answer was lost): a settled one is done, not an error.
	gw.relist = true
	if err := b.BanNotices(t.Context()); err != nil {
		t.Fatalf("a settled notice: %v", err)
	}
	if s := logs.String(); strings.Contains(s, "crunch@example.org") || strings.Contains(s, "nomail.test") || !strings.Contains(s, "boinc_user=5") {
		t.Fatalf("log: %s", s)
	}
	// A gateway from before ban notices.
	gw.off = true
	if err := b.BanNotices(t.Context()); err != nil {
		t.Fatalf("an older gateway: %v", err)
	}
	// A store without addresses does nothing.
	b2, _ := New(testConfig(t, url), testKey, store.fakeBOINC, store.fakeBOINC, store.fakeBOINC, slog.New(slog.DiscardHandler))
	gw.off, gw.pending = false, []string{"8"}
	if err := b2.BanNotices(t.Context()); err != nil || len(gw.posted) != 3 {
		t.Fatalf("without addresses: %v %v", err, gw.posted)
	}
}

func TestBridgeBanNoticesChannelAndPass(t *testing.T) {
	for url, ok := range map[string]bool{"https://gw.test": true, "http://127.0.0.1:8080": true, "http://localhost": true,
		"http://[::1]:80": true, "http://gw.internal": false, "http://10.0.0.5": false} {
		if privateChannel(url) != ok {
			t.Errorf("privateChannel(%s) = %v", url, !ok)
		}
	}
	gw, url := newBanGW(t)
	for i := 1; i <= banNoticesPerPass+2; i++ {
		gw.pending = append(gw.pending, fmt.Sprint(i))
	}
	store := &addrBOINC{fakeBOINC: newFakeBOINC(), emails: map[int64]string{}}
	b, err := New(testConfig(t, url), testKey, store, store.fakeBOINC, store.fakeBOINC, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.BanNotices(t.Context()); err != nil || len(gw.posted) != banNoticesPerPass {
		t.Fatalf("one pass: %v, %d posted, want %d", err, len(gw.posted), banNoticesPerPass)
	}
	if err := b.BanNotices(t.Context()); err != nil || len(gw.posted) != banNoticesPerPass+2 {
		t.Fatalf("the next pass: %v, %d posted", err, len(gw.posted))
	}
}

func TestBridgeBanNoticesRotate(t *testing.T) {
	gw, url := newBanGW(t)
	// "005" is not BOINC user 5; user 1's post keeps failing and must not starve user 2.
	gw.pending = []string{"005", "1", "2"}
	gw.broken["1"] = true
	store := &addrBOINC{fakeBOINC: newFakeBOINC(), emails: map[int64]string{5: "five@example.org"}}
	clk := &clock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	b, err := New(testConfig(t, url), testKey, store, store.fakeBOINC, store.fakeBOINC, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	b.Now = clk.now
	if err := b.BanNotices(t.Context()); err == nil {
		t.Fatal("a failing post reported no error")
	}
	if _, ok := gw.posted["005"]; ok || gw.posted["2"] != "" {
		t.Fatalf("posted: %v", gw.posted)
	}
	if _, ok := gw.posted["2"]; !ok {
		t.Fatalf("user 2 never tried: %v", gw.posted)
	}
	// User 1 waits banNoticeRetry before its next try.
	gw.broken["1"] = false
	b.BanNotices(t.Context())
	if _, ok := gw.posted["1"]; ok {
		t.Fatal("user 1 retried at once")
	}
	clk.add(banNoticeRetry)
	b.BanNotices(t.Context())
	if _, ok := gw.posted["1"]; !ok {
		t.Fatal("user 1 not retried after banNoticeRetry")
	}
}
