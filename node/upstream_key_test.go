// SPDX-License-Identifier: Apache-2.0
package node

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// With UpstreamKey the agent sends the engine's API key on every request to it, as llama-server
// --api-key-file requires on all but /health; without it, the engine refuses /slots and completions.
func TestUpstreamKey(t *testing.T) {
	const key = "0123456789abcdef"
	var mu sync.Mutex
	seen := map[string]string{}
	eng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		if r.URL.Path != "/health" && r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, `{"error":{"message":"Invalid API Key","code":401}}`, http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/health":
			io.WriteString(w, `{"status":"ok"}`)
		case "/slots":
			io.WriteString(w, `[{"is_processing":true},{"is_processing":false}]`)
		default:
			io.WriteString(w, "data: [DONE]\n\n")
		}
	}))
	defer eng.Close()
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()

	a := New(Config{NodeID: "n", Upstream: eng.URL, UpstreamKey: key}, quiet)
	if !a.healthy(ctx) {
		t.Error("not healthy")
	}
	if busy, err := a.engineBusy(ctx); err != nil || busy != 1 {
		t.Errorf("/slots with the key: %d %v", busy, err)
	}
	req, err := a.engineRequest(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := a.client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Errorf("completion with the key: %v %v", resp, err)
	}
	if resp != nil {
		resp.Body.Close()
	}
	mu.Lock()
	for _, p := range []string{"/health", "/slots", "/v1/chat/completions"} {
		if seen[p] != "Bearer "+key {
			t.Errorf("%s: Authorization %q", p, seen[p])
		}
	}
	mu.Unlock()

	// The same engine without the key: /health still answers, /slots is refused (not "no slots",
	// which would end a cancel's wait at once).
	b := New(Config{NodeID: "n", Upstream: eng.URL}, quiet)
	if !b.healthy(ctx) {
		t.Error("/health needs no key")
	}
	if _, err := b.engineBusy(ctx); err == nil || err == errNoSlots || !strings.Contains(err.Error(), "401") {
		t.Errorf("/slots without the key: %v", err)
	}
}
