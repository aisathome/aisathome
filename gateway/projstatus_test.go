// SPDX-License-Identifier: Apache-2.0
package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testProjectKey  = "ak-lab-test-key-0123456789abcd"
	otherProjectKey = "ak-other-project-key-987654321"
)

// statusGateway: lab and other, in dir; cfg may set more (its StateDir and Projects are replaced).
func statusGateway(t *testing.T, dir string, cfg ...Config) *Gateway {
	t.Helper()
	var c Config
	if len(cfg) > 0 {
		c = cfg[0]
	}
	c.StateDir, c.Projects = dir, []Project{
		{ID: "lab", KeySHA256: []string{keyHash(testProjectKey)}, Kinds: []string{"p2m-v7"}},
		{ID: "other", KeySHA256: []string{keyHash(otherProjectKey)}},
	}
	return newTestGateway(t, c)
}

// minimalStatus is a valid status generated at now.
func minimalStatus(now time.Time) map[string]any {
	return map[string]any{
		"schema": 1, "generated_at": now.UTC().Format(time.RFC3339),
		"runner":     map[string]any{"paused": false, "service": "active", "free_gb": 21.5, "instance": "m7i.large spot eu-north-1c"},
		"attempts":   []any{map[string]any{"attempt": "T2-NS-2.a-A", "task_type": "NS", "size": "easy", "state": "running", "steps": 12, "step_cap": 80, "used_min": 9.5, "budget_min": 60, "budget_kind": "model", "awake_min": 14, "interruptions": 1}},
		"candidates": []any{}, "interruptions": []any{},
	}
}

func postStatus(t *testing.T, g *Gateway, project, key string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/v1/projects/"+project+"/status", bytes.NewReader(body))
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	g.Handler().ServeHTTP(w, r)
	return w
}

func statusJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// Only the project's own key may post its status: no key or an account-style key gets 401,
// another project's key 403. A valid status is stored and survives a restart.
func TestStatusPostKeys(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	g := statusGateway(t, dir)
	body := statusJSON(minimalStatus(time.Now()))
	for _, c := range []struct {
		name, key string
		want      int
	}{
		{"no key", "", http.StatusUnauthorized},
		{"wrong key", "ak-not-a-project-key-at-all-000", http.StatusUnauthorized},
		{"other project's key", otherProjectKey, http.StatusForbidden},
	} {
		if w := postStatus(t, g, "lab", c.key, body); w.Code != c.want {
			t.Errorf("%s: HTTP %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
	}
	if g.pstatus.get("lab") != nil {
		t.Fatal("a refused post was stored")
	}
	if w := postStatus(t, g, "lab", testProjectKey, body); w.Code != http.StatusOK {
		t.Fatalf("own key: HTTP %d: %s", w.Code, w.Body)
	}
	// A second post within 10 s is refused (the runner posts every minute).
	if w := postStatus(t, g, "lab", testProjectKey, body); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second post at once: HTTP %d", w.Code)
	}
	g.Close()
	if _, err := os.Stat(filepath.Join(dir, "status-lab.json")); err != nil {
		t.Fatal("status not kept in state_dir")
	}
	g = statusGateway(t, dir)
	defer g.Close()
	s := g.pstatus.get("lab")
	if s == nil || len(s.Status.Attempts) != 1 || s.Status.Attempts[0].Attempt != "T2-NS-2.a-A" || s.Status.Runner.Instance == "" {
		t.Fatalf("after a restart: %+v", s)
	}
	// GET with the project's key: the warnings (for the runner's summary), nothing else.
	r := httptest.NewRequest("GET", "/v1/projects/lab/status", nil)
	r.Header.Set("Authorization", "Bearer "+testProjectKey)
	w := httptest.NewRecorder()
	g.Handler().ServeHTTP(w, r)
	var got map[string]any
	if json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || got["warnings"] == nil || got["received_at"] == nil || got["status"] != nil {
		t.Fatalf("GET: HTTP %d %s", w.Code, w.Body)
	}
	r.Header.Set("Authorization", "Bearer "+otherProjectKey)
	w = httptest.NewRecorder()
	g.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("GET with another project's key: HTTP %d", w.Code)
	}
}

// The schema is strict: unknown fields, wrong types, bad values, secrets, oversized bodies and
// stale statuses are refused, and nothing is stored.
func TestStatusPostSchema(t *testing.T) {
	t.Parallel()
	g := statusGateway(t, "")
	defer g.Close()
	now := time.Now()
	mod := func(f func(m map[string]any)) []byte {
		m := minimalStatus(now)
		f(m)
		return statusJSON(m)
	}
	att := func(m map[string]any) map[string]any { return m["attempts"].([]any)[0].(map[string]any) }
	cases := map[string][]byte{
		"unknown top-level field":  mod(func(m map[string]any) { m["prompt"] = "the task text" }),
		"unknown attempt field":    mod(func(m map[string]any) { att(m)["session"] = "ses_x" }),
		"wrong schema":             mod(func(m map[string]any) { m["schema"] = 2 }),
		"wrong type":               mod(func(m map[string]any) { att(m)["steps"] = "twelve" }),
		"bad state":                mod(func(m map[string]any) { att(m)["state"] = "exploded" }),
		"bad attempt id":           mod(func(m map[string]any) { att(m)["attempt"] = "../../etc/passwd" }),
		"negative minutes":         mod(func(m map[string]any) { att(m)["used_min"] = -1 }),
		"negative tokens":          mod(func(m map[string]any) { att(m)["used_tokens"] = -1 }),
		"a token budget too large": mod(func(m map[string]any) { att(m)["budget_tokens"] = 2_000_000_000 }),
		"cache hit above 1":        mod(func(m map[string]any) { att(m)["cache_hit"] = 1.5 }),
		"an API key in a reason": mod(func(m map[string]any) {
			m["ci"] = map[string]any{"pause": true, "reasons": []any{"key ak-Zm9vYmFyYmF6cXV4cXV1eHh5eXp6MTIzNDU2Nzg5MA"}, "checked_at": now.UTC().Format(time.RFC3339)}
		}),
		"a GitHub token in an outcome": mod(func(m map[string]any) { att(m)["outcome"] = "token ghp_abcdefghijklmnop" }),
		"a long hash in the instance":  mod(func(m map[string]any) { m["runner"].(map[string]any)["instance"] = strings.Repeat("ab12", 12) }),
		"stale":                        mod(func(m map[string]any) { m["generated_at"] = now.Add(-2 * time.Hour).UTC().Format(time.RFC3339) }),
		"two objects":                  append(statusJSON(minimalStatus(now)), statusJSON(minimalStatus(now))...),
		// over 64 KiB (valid JSON padded with spaces): 413 before it is even parsed
		"too large": append(statusJSON(minimalStatus(now)), bytes.Repeat([]byte(" "), maxStatusBody)...),
	}
	for name, body := range cases {
		w := postStatus(t, g, "lab", testProjectKey, body)
		if w.Code != http.StatusBadRequest && w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: HTTP %d, want 400 or 413: %s", name, w.Code, w.Body)
		}
	}
	if g.pstatus.get("lab") != nil {
		t.Fatal("a refused status was stored")
	}
	// The T2-NEW-1 fixtures (made by the runner's reporter) are valid at their own time.
	for _, f := range []string{"status-t2-new-1-1810.json", "status-t2-new-1-1931.json", "status-t2-new-1-1944.json"} {
		st := loadStatusFixture(t, f)
		if _, err := decodeStatus(statusJSON(st), st.GeneratedAt); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func loadStatusFixture(t *testing.T, name string) *runnerStatus {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var st runnerStatus
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return &st
}

// A runner whose caps count generated tokens posts them beside the minutes; the estimate of the end and
// the page's cell read them, and a status without them reads as before.
func TestStatusTokenBudget(t *testing.T) {
	t.Parallel()
	now := time.Now()
	m := minimalStatus(now)
	a := m["attempts"].([]any)[0].(map[string]any)
	a["used_tokens"], a["budget_tokens"] = 120000, 330000
	st, err := decodeStatus(statusJSON(m), now)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Attempts[0]; got.UsedTokens != 120000 || got.BudgetTokens != 330000 {
		t.Fatalf("tokens %d of %d, want 120000 of 330000", got.UsedTokens, got.BudgetTokens)
	}
	// 30 steps in 60 awake minutes: the step cap ends it in 100 minutes, the time limit (60 of 220 model
	// minutes) in 160, the token budget (300k of 330k) in 6
	run := statusAttempt{State: "running", Steps: 30, StepCap: 80, UsedMin: 60, BudgetMin: 220, AwakeMin: 60,
		UsedTokens: 300000, BudgetTokens: 330000}
	if got := eta(run, now); !strings.HasSuffix(got, "(tokens)") {
		t.Errorf("eta %q, want the token budget to end it", got)
	}
	run.UsedTokens, run.BudgetTokens = 0, 0
	if got := eta(run, now); !strings.HasSuffix(got, "(steps)") {
		t.Errorf("eta without tokens %q, want the step cap to end it", got)
	}
	// a budget so large that its end is beyond any useful estimate: none, not a time in the past
	far := statusAttempt{State: "running", Steps: 1, UsedMin: 1, AwakeMin: 1, UsedTokens: 1, BudgetTokens: maxStatusTokens}
	if got := eta(far, now); got != "" {
		t.Errorf("eta of a far end %q, want none", got)
	}
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1k", 329600: "330k"} {
		if got := kTokens(n); got != want {
			t.Errorf("kTokens(%d) = %q, want %q", n, got, want)
		}
	}
}
