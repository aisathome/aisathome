// SPDX-License-Identifier: Apache-2.0
package localui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/node"
	"github.com/aisathome/aisathome/node/engine"
	"github.com/aisathome/aisathome/node/release"
	"github.com/aisathome/aisathome/node/updater"
	"github.com/aisathome/aisathome/protocol"
)

const testPassword = "correct-horse-battery-staple"

type fakeAgent struct {
	mu        sync.Mutex
	paused    bool
	connected bool
	restarts  int
	canRestar bool
	// ControlNode: allowed, and what it was asked
	canControl bool
	actions    []string
}

func (f *fakeAgent) Status() node.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	st := node.Status{NodeID: "my-4090", Gateway: "api.aisathome.org", Connected: f.connected, Paused: f.paused,
		Engine: node.EngineHealthy, Agent: node.AgentVersion(), SlotsTotal: 2, CanRestart: f.canRestar,
		Models: []protocol.ModelInfo{{Name: "qwen3.8-27b", Slots: 2, Ctx: 32768}},
		Today:  node.Counters{Requests: 3, PromptTokens: 1200, CompletionTokens: 345}}
	st.State = node.StateConnected
	if !f.connected {
		st.State = node.StateDisconnected
		st.Refused = "node protocol version 2 not supported (gateway supports 3-4): update the node agent"
	}
	if f.paused {
		st.State = node.StatePaused
	}
	return st
}
func (f *fakeAgent) Pause()  { f.mu.Lock(); f.paused = true; f.mu.Unlock() }
func (f *fakeAgent) Resume() { f.mu.Lock(); f.paused = false; f.mu.Unlock() }
func (f *fakeAgent) RestartEngine() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.canRestar {
		return node.ErrRestartUnavailable
	}
	f.restarts++
	return nil
}
func (f *fakeAgent) StopEngine() error  { return node.ErrNoEngineControl }
func (f *fakeAgent) StartEngine() error { return node.ErrNoEngineControl }
func (f *fakeAgent) ControlNode(action string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.canControl {
		return node.ErrNoNodeControl
	}
	f.actions = append(f.actions, action)
	return nil
}
func (f *fakeAgent) isPaused() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.paused }

// fakeSMIEnv makes this test binary act as nvidia-smi (TestMain), so the stand-in runs on
// Windows too, where a shell script cannot.
const fakeSMIEnv = "AISATHOME_TEST_FAKE_NVIDIA_SMI"

func TestMain(m *testing.M) {
	switch os.Getenv(fakeSMIEnv) {
	case "4090":
		fmt.Println("0, NVIDIA GeForce RTX 4090, 23545, 24564, 39, 9, 56.75, 450.00")
		os.Exit(0)
	case "broken":
		fmt.Fprintln(os.Stderr, "Failed to initialize NVML")
		os.Exit(9)
	}
	os.Exit(m.Run())
}

// fakeSMI returns a stand-in nvidia-smi for this test: "4090" prints one RTX 4090, "broken"
// fails as a broken driver does.
func fakeSMI(t *testing.T, mode string) string {
	t.Setenv(fakeSMIEnv, mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

type env struct {
	srv   *httptest.Server
	agent *fakeAgent
	ui    *Server
	pw    string // password file
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pw := filepath.Join(t.TempDir(), "ui-password")
	if err := os.WriteFile(pw, []byte(testPassword+"\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	a := &fakeAgent{connected: true}
	ui := New(a, Options{PasswordFile: pw, NvidiaSMI: fakeSMI(t, "4090")})
	srv := httptest.NewServer(ui.Handler()) // listens on 127.0.0.1
	t.Cleanup(srv.Close)
	return &env{srv: srv, agent: a, ui: ui, pw: pw}
}

// req sends a request as a same-origin page would, unless hdr overrides headers ("" deletes).
func (e *env) req(t *testing.T, method, path, body string, hdr map[string]string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	r, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", e.srv.URL)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	for k, v := range hdr {
		if k == "Host" {
			r.Host = v
		} else if v == "" {
			r.Header.Del(k)
		} else {
			r.Header.Set(k, v)
		}
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func (e *env) login(t *testing.T) *http.Cookie {
	t.Helper()
	resp := e.req(t, "POST", "/api/login", `{"password":"`+testPassword+`"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("login: %d", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == cookieName {
			return c
		}
	}
	t.Fatal("no session cookie")
	return nil
}

func body(resp *http.Response) string { b, _ := io.ReadAll(resp.Body); return string(b) }

// The UI listens on the loopback interface only: another address of this machine gets nothing.
func TestListensOnLoopbackOnly(t *testing.T) {
	if Addr(7381) != "127.0.0.1:7381" {
		t.Fatalf("Addr = %s", Addr(7381))
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0") // find a free port
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	ui := New(&fakeAgent{}, Options{Port: port})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ui.ListenAndServe(ctx)
	var ok bool
	for i := 0; i < 100 && !ok; i++ {
		c, err := net.Dial("tcp", Addr(port))
		if ok = err == nil; ok {
			c.Close()
		} else {
			time.Sleep(10 * time.Millisecond)
		}
	}
	if !ok {
		t.Fatal("UI not reachable on 127.0.0.1")
	}
	addrs, _ := net.InterfaceAddrs()
	tried := 0
	for _, a := range addrs {
		ip, _, _ := net.ParseCIDR(a.String())
		if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		tried++
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), itoa(port)), time.Second); err == nil {
			c.Close()
			t.Fatalf("the UI answers on %s, not only on the loopback", ip)
		}
	}
	if tried == 0 {
		t.Log("no non-loopback address to check against")
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

// DNS rebinding: a page on evil.example that resolves to 127.0.0.1 sends Host: evil.example.
func TestRejectsForeignHost(t *testing.T) {
	e := newEnv(t)
	for _, path := range []string{"/", "/api/status", "/app.js"} {
		if resp := e.req(t, "GET", path, "", map[string]string{"Host": "evil.example:7381"}); resp.StatusCode != http.StatusMisdirectedRequest {
			t.Fatalf("GET %s with a foreign Host: %d", path, resp.StatusCode)
		}
	}
	resp := e.req(t, "POST", "/api/login", `{"password":"`+testPassword+`"}`,
		map[string]string{"Host": "evil.example:7381", "Origin": "http://evil.example:7381"})
	if resp.StatusCode != http.StatusMisdirectedRequest || len(resp.Cookies()) != 0 {
		t.Fatalf("login with a foreign Host: %d %v", resp.StatusCode, resp.Cookies())
	}
	// Any loopback name and port passes (an SSH tunnel may use another local port).
	for _, h := range []string{"127.0.0.1:7381", "localhost:7381", "localhost:8000", "[::1]:7381", "LOCALHOST:7381", "localhost"} {
		if resp := e.req(t, "GET", "/api/status", "", map[string]string{"Host": h}); resp.StatusCode != 200 {
			t.Fatalf("Host %s: %d", h, resp.StatusCode)
		}
	}
	for _, h := range []string{"127.0.0.2:7381", "localhost.evil.example:7381", "0.0.0.0:7381", "192.168.1.5:7381"} {
		if resp := e.req(t, "GET", "/api/status", "", map[string]string{"Host": h}); resp.StatusCode != http.StatusMisdirectedRequest {
			t.Fatalf("Host %s accepted: %d", h, resp.StatusCode)
		}
	}
}

// Cross-site requests cannot use the controls, even with a valid session cookie (which a
// browser would not send cross-site anyway: SameSite=Strict).
func TestRejectsCrossSiteRequests(t *testing.T) {
	e := newEnv(t)
	e.agent.canControl = true
	cookie := e.login(t)
	cases := map[string]map[string]string{
		"foreign Origin":            {"Origin": "http://evil.example"},
		"other local port (Origin)": {"Origin": "http://localhost:3000"},
		"Sec-Fetch-Site cross-site": {"Sec-Fetch-Site": "cross-site", "Origin": ""},
		"Sec-Fetch-Site same-site":  {"Sec-Fetch-Site": "same-site", "Origin": ""},
		"form post":                 {"Content-Type": "application/x-www-form-urlencoded"},
		"text/plain":                {"Content-Type": "text/plain"},
		"no Content-Type":           {"Content-Type": ""},
	}
	for name, hdr := range cases {
		for _, path := range []string{"/api/pause", "/api/login", "/api/restart-engine", "/api/stop-node", "/api/uninstall"} {
			resp := e.req(t, "POST", path, `{"password":"`+testPassword+`","confirm":"uninstall"}`, hdr, cookie)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s to %s: %d, want 403", name, path, resp.StatusCode)
			}
			if len(resp.Cookies()) != 0 {
				t.Fatalf("%s to %s set a cookie", name, path)
			}
		}
	}
	if e.agent.isPaused() || e.agent.restarts != 0 || len(e.agent.actions) != 0 {
		t.Fatal("a cross-site request changed the node")
	}
	// A command-line client (no Origin, no Sec-Fetch-Site) with a session works.
	if resp := e.req(t, "POST", "/api/pause", "{}", map[string]string{"Origin": "", "Sec-Fetch-Site": ""}, cookie); resp.StatusCode != 200 || !e.agent.isPaused() {
		t.Fatalf("same-origin pause: %d", resp.StatusCode)
	}
}

// Controls need a session cookie issued for the password; forged and stale cookies fail.
func TestControlsNeedSession(t *testing.T) {
	e := newEnv(t)
	e.agent.canControl = true
	for _, path := range []string{"/api/pause", "/api/resume", "/api/restart-engine", "/api/stop-node", "/api/uninstall"} {
		if resp := e.req(t, "POST", path, `{"confirm":"uninstall"}`, nil); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s without session: %d", path, resp.StatusCode)
		}
	}
	if len(e.agent.actions) != 0 {
		t.Fatalf("a node action without a session: %v", e.agent.actions)
	}
	exp := time.Now().Add(time.Hour).Unix()
	forged := []*http.Cookie{
		{Name: cookieName, Value: "1"},
		{Name: cookieName, Value: itoa(int(exp)) + "." + strings.Repeat("0", 64)},
		{Name: cookieName, Value: itoa(int(exp)) + "." + sign("another-password-123", exp)},
		{Name: cookieName, Value: itoa(int(exp)) + "." + sign(testPassword, exp+1)}, // MAC of another expiry
	}
	for _, c := range forged {
		if resp := e.req(t, "POST", "/api/pause", "{}", nil, c); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("forged cookie %q: %d", c.Value, resp.StatusCode)
		}
	}
	if e.agent.isPaused() {
		t.Fatal("paused without a session")
	}
	cookie := e.login(t)
	if resp := e.req(t, "POST", "/api/pause", "{}", nil, cookie); resp.StatusCode != 200 || !e.agent.isPaused() {
		t.Fatalf("pause with session: %d", resp.StatusCode)
	}
	if resp := e.req(t, "POST", "/api/resume", "{}", nil, cookie); resp.StatusCode != 200 || e.agent.isPaused() {
		t.Fatalf("resume with session: %d", resp.StatusCode)
	}
	var st StatusResponse
	json.NewDecoder(e.req(t, "GET", "/api/status", "", nil, cookie).Body).Decode(&st)
	if !st.Controls.Enabled || !st.Controls.SignedIn {
		t.Fatalf("status with session: %+v", st.Controls)
	}
	// A new password ends all sessions.
	os.WriteFile(e.pw, []byte("a-brand-new-password-456\n"), 0o640)
	if resp := e.req(t, "POST", "/api/pause", "{}", nil, cookie); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session after password change: %d", resp.StatusCode)
	}
	// An expired session fails.
	e.ui.auth.now = func() time.Time { return time.Now().Add(-sessionTTL - time.Hour) }
	old, _, err := e.ui.auth.login("a-brand-new-password-456")
	e.ui.auth.now = time.Now
	if err != nil {
		t.Fatal(err)
	}
	if resp := e.req(t, "POST", "/api/pause", "{}", nil, old); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired session: %d", resp.StatusCode)
	}
}

// The session cookie is HttpOnly and SameSite=Strict; wrong passwords get no cookie and slow
// down the next attempt.
func TestLogin(t *testing.T) {
	e := newEnv(t)
	resp := e.req(t, "POST", "/api/login", `{"password":"`+testPassword+`"}`, nil)
	sc := resp.Header.Get("Set-Cookie")
	if resp.StatusCode != 200 || !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Strict") ||
		!strings.Contains(sc, "Path=/") || !strings.Contains(sc, "Max-Age=") {
		t.Fatalf("login: %d, Set-Cookie %q", resp.StatusCode, sc)
	}
	resp = e.req(t, "POST", "/api/login", `{"password":"wrong-password-000"}`, nil)
	if resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
		t.Fatalf("wrong password: %d %v", resp.StatusCode, resp.Cookies())
	}
	resp = e.req(t, "POST", "/api/login", `{"password":"`+testPassword+`"}`, nil)
	if resp.StatusCode != http.StatusTooManyRequests || len(resp.Cookies()) != 0 {
		t.Fatalf("attempt right after a failure: %d", resp.StatusCode)
	}
	time.Sleep(failDelay)
	if resp := e.req(t, "POST", "/api/login", `{"password":" `+testPassword+` "}`, nil); resp.StatusCode != 200 {
		t.Fatalf("after the delay (spaces trimmed): %d", resp.StatusCode)
	}
	if resp := e.req(t, "POST", "/api/logout", `{}`, nil); !strings.Contains(resp.Header.Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("logout must clear the cookie: %q", resp.Header.Get("Set-Cookie"))
	}
}

// Without a readable password file the controls are off, and say why.
func TestNoPasswordFile(t *testing.T) {
	for name, pw := range map[string]string{"missing": "/nonexistent/ui-password", "unset": ""} {
		a := &fakeAgent{}
		srv := httptest.NewServer(New(a, Options{PasswordFile: pw}).Handler())
		defer srv.Close()
		e := &env{srv: srv, agent: a}
		var st StatusResponse
		json.NewDecoder(e.req(t, "GET", "/api/status", "", nil).Body).Decode(&st)
		if st.Controls.Enabled || st.Controls.Note == "" {
			t.Fatalf("%s: controls %+v", name, st.Controls)
		}
		if resp := e.req(t, "POST", "/api/login", `{"password":""}`, nil); resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("%s: login %d", name, resp.StatusCode)
		}
	}
	// A short password counts as none.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "pw"), []byte("short\n"), 0o640)
	if _, err := newAuth(filepath.Join(dir, "pw")).password(); err == nil {
		t.Fatal("short password accepted")
	}
}

// The page loads nothing from elsewhere, sets data as text only, and is not framable.
func TestPageIsSelfContained(t *testing.T) {
	e := newEnv(t)
	resp := e.req(t, "GET", "/", "", nil)
	csp := resp.Header.Get("Content-Security-Policy")
	if resp.StatusCode != 200 || !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") ||
		resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("headers: %d %v", resp.StatusCode, resp.Header)
	}
	ext := regexp.MustCompile(`(?i)(https?:)?//[a-z0-9.-]+\.[a-z]{2,}`)
	fs.WalkDir(assets, "assets", func(p string, d fs.DirEntry, err error) error {
		if d.IsDir() || !strings.HasSuffix(p, ".html") && !strings.HasSuffix(p, ".css") && !strings.HasSuffix(p, ".js") {
			return nil
		}
		b, _ := assets.ReadFile(p)
		for _, m := range ext.FindAllString(string(b), -1) {
			// Links, not loads: the account and update pages, and a new release's notes (the CSP allows no load).
			if m != "https://aisathome.org" && m != "http://www.w3.org" && m != "https://github.com" {
				t.Errorf("%s references %s", p, m)
			}
		}
		if strings.HasSuffix(p, ".js") && regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|eval\(`).Match(b) {
			t.Errorf("%s writes HTML; set text only", p)
		}
		return nil
	})
	for _, f := range []string{"/app.css", "/app.js", "/favicon.svg", "/fonts/public-sans-latin-wght-normal.woff2",
		"/fonts/big-shoulders-display-latin-wght-normal.woff2", "/fonts/jetbrains-mono-latin-wght-normal.woff2"} {
		if resp := e.req(t, "GET", f, "", nil); resp.StatusCode != 200 {
			t.Errorf("%s: %d", f, resp.StatusCode)
		}
	}
	if b := body(e.req(t, "GET", "/", "", nil)); !strings.Contains(b, `href="https://aisathome.org/account"`) {
		t.Error("no link to the account page")
	}
}

// The status carries the node, GPU and counters; without nvidia-smi the GPU panel degrades.
func TestStatusAndGPU(t *testing.T) {
	e := newEnv(t)
	var st StatusResponse
	json.NewDecoder(e.req(t, "GET", "/api/status", "", nil).Body).Decode(&st)
	if st.NodeID != "my-4090" || st.State != "connected" || st.AccountURL != AccountURL || len(st.GPU.GPUs) != 1 ||
		st.GPU.GPUs[0].Name != "NVIDIA GeForce RTX 4090" || *st.GPU.GPUs[0].TempC != 39 || st.Controls.SignedIn ||
		st.Controls.RestartCommand != node.RestartCommand {
		t.Fatalf("status: %+v", st)
	}
	g := newGPUProbe(filepath.Join(t.TempDir(), "no-such-nvidia-smi")).get(context.Background())
	if len(g.GPUs) != 0 || g.Note == "" {
		t.Fatalf("missing nvidia-smi: %+v", g)
	}
	if g := newGPUProbe(fakeSMI(t, "broken")).get(context.Background()); len(g.GPUs) != 0 || !strings.Contains(g.Note, "failed") {
		t.Fatalf("failing nvidia-smi: %+v", g)
	}
	gs := parseGPUs("0, NVIDIA GeForce RTX 3090, 100, 24576, 45, [N/A], [N/A], 350.00\n1, RTX A4000, 5, 16376, 30, 0, 14.1, 140.00\ngarbage\n")
	if len(gs) != 2 || gs[0].UtilPct != nil || gs[0].PowerW != nil || *gs[1].PowerW != 14.1 || gs[1].Index != 1 {
		t.Fatalf("parse: %+v", gs)
	}
}

// Restart: when the agent may not, the answer carries the command to run by hand.
func TestRestartEngine(t *testing.T) {
	e := newEnv(t)
	cookie := e.login(t)
	resp := e.req(t, "POST", "/api/restart-engine", "{}", nil, cookie)
	if b := body(resp); resp.StatusCode != http.StatusConflict || !strings.Contains(b, node.RestartCommand) {
		t.Fatalf("unavailable restart: %d %s", resp.StatusCode, b)
	}
	e.agent.mu.Lock()
	e.agent.canRestar = true
	e.agent.mu.Unlock()
	if resp := e.req(t, "POST", "/api/restart-engine", "{}", nil, cookie); resp.StatusCode != http.StatusAccepted || e.agent.restarts != 1 {
		t.Fatalf("restart: %d", resp.StatusCode)
	}
}

// Stop and uninstall (Linux): the agent asks its root control unit; the uninstall needs its confirm step;
// without a way to do it, the answer carries the command to run by hand.
func TestNodeActions(t *testing.T) {
	e := newEnv(t)
	cookie := e.login(t)
	resp := e.req(t, "POST", "/api/stop-node", "{}", nil, cookie)
	if b := body(resp); resp.StatusCode != http.StatusConflict || (node.StopCommand != "" && !strings.Contains(b, node.StopCommand)) {
		t.Fatalf("stop without control: %d %s", resp.StatusCode, b)
	}
	resp = e.req(t, "POST", "/api/uninstall", `{"confirm":"uninstall","purge":true}`, nil, cookie)
	if b := body(resp); resp.StatusCode != http.StatusConflict || (node.UninstallCommand != "" && !strings.Contains(b, node.UninstallCommand+" --purge")) {
		t.Fatalf("uninstall without control: %d %s", resp.StatusCode, b)
	}
	e.agent.mu.Lock()
	e.agent.canControl = true
	e.agent.mu.Unlock()
	resp = e.req(t, "POST", "/api/stop-node", "{}", nil, cookie)
	if b := body(resp); resp.StatusCode != http.StatusAccepted || !strings.Contains(b, "goes away") || !strings.Contains(b, node.StartCommand) {
		t.Fatalf("stop: %d %s", resp.StatusCode, b)
	}
	// The confirm step is not optional: no body, another word, or not JSON.
	for _, bad := range []string{"{}", `{"confirm":"yes"}`, `{"confirm":"Uninstall"}`, `{"purge":true}`, `uninstall`} {
		if resp := e.req(t, "POST", "/api/uninstall", bad, nil, cookie); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("uninstall with %s: %d", bad, resp.StatusCode)
		}
	}
	for _, c := range []struct{ body, want string }{
		{`{"confirm":"uninstall"}`, node.NodeUninstall},
		{`{"confirm":"uninstall","purge":false}`, node.NodeUninstall},
		{`{"confirm":"uninstall","purge":true}`, node.NodeUninstallPurge},
	} {
		if resp := e.req(t, "POST", "/api/uninstall", c.body, nil, cookie); resp.StatusCode != http.StatusAccepted {
			t.Fatalf("uninstall %s: %d", c.body, resp.StatusCode)
		}
		if got := e.agent.actions[len(e.agent.actions)-1]; got != c.want {
			t.Fatalf("uninstall %s asked for %q, want %q", c.body, got, c.want)
		}
	}
	if want := []string{node.NodeStop, node.NodeUninstall, node.NodeUninstall, node.NodeUninstallPurge}; !slices.Equal(e.agent.actions, want) {
		t.Fatalf("actions %v, want %v", e.agent.actions, want)
	}
	// The status tells the page which commands to show (no agent-run engine here).
	var st StatusResponse
	json.Unmarshal([]byte(body(e.req(t, "GET", "/api/status?gpu=0", "", nil, cookie))), &st)
	if st.Controls.StopCommand != node.StopCommand || st.Controls.StartCommand != node.StartCommand || st.Controls.UninstallCommand != node.UninstallCommand {
		t.Fatalf("controls: %+v", st.Controls)
	}
}

// The page has the controls for stop, start (as a command) and uninstall with its confirm step.
func TestPageNodeControls(t *testing.T) {
	html, err := assets.ReadFile("assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := assets.ReadFile("assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`id="stop-node"`, `id="uninstall"`, `id="uninstall-confirm"`, `id="uninstall-purge"`, `id="uninstall-go"`, `id="start-cmd"`} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	for _, want := range []string{"/api/stop-node", "/api/uninstall", "confirm: 'uninstall'", "purge: "} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}

// `aisathome-node status` says how to remove the node when the installer put its uninstaller in place.
func TestStatusRemoveLine(t *testing.T) {
	var out bytes.Buffer
	printRemove(&out, filepath.Join(t.TempDir(), "none"))
	printRemove(&out, "")
	if out.Len() != 0 {
		t.Fatalf("no uninstaller: %q", out.String())
	}
	f := filepath.Join(t.TempDir(), "aisathome-node-uninstall")
	os.WriteFile(f, []byte("#!/bin/sh\n"), 0o755)
	printRemove(&out, f)
	if !strings.Contains(out.String(), "remove") || !strings.Contains(out.String(), "--purge") {
		t.Fatalf("with an uninstaller: %q", out.String())
	}
}

// `aisathome-node status` prints the status and exits 0 only when connected.
func TestStatusCommand(t *testing.T) {
	e := newEnv(t)
	port := e.srv.Listener.Addr().(*net.TCPAddr).Port
	var out, errb bytes.Buffer
	if code := RunStatus([]string{"-port", itoa(port)}, &out, &errb); code != ExitConnected {
		t.Fatalf("connected: exit %d, %s", code, errb.String())
	}
	for _, want := range []string{"my-4090: CONNECTED", "api.aisathome.org", "qwen3.8-27b, 2 slot(s) x 32768 tokens",
		"NVIDIA GeForce RTX 4090", "39 °C", "3 requests, 1200 tokens in, 345 out", "http://127.0.0.1:"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	e.agent.mu.Lock()
	e.agent.connected = false
	e.agent.mu.Unlock()
	out.Reset()
	if code := RunStatus([]string{"-port", itoa(port)}, &out, &errb); code != ExitNotConnected || !strings.Contains(out.String(), "not connected") ||
		!strings.Contains(out.String(), "refused    node protocol version 2 not supported (gateway supports 3-4): update the node agent") {
		t.Fatalf("disconnected (refused by the gateway): exit %d\n%s", code, out.String())
	}
	out.Reset()
	if code := RunStatus([]string{"-port", itoa(port), "-json"}, &out, &errb); code != ExitNotConnected || !json.Valid(out.Bytes()) {
		t.Fatalf("json: exit %d %s", code, out.String())
	}
	e.srv.Close()
	if code := RunStatus([]string{"-port", itoa(port)}, &out, &errb); code != ExitUnreachable {
		t.Fatalf("no agent: exit %d", code)
	}
	if code := RunStatus([]string{"-bogus"}, &out, &errb); code != ExitUsage {
		t.Fatalf("bad flag: exit %d", code)
	}
}

func TestPortFromEnv(t *testing.T) {
	for v, want := range map[string]int{"": DefaultPort, "8123": 8123, "off": 0, "0": 0} {
		t.Setenv("AISATHOME_UI_PORT", v)
		if p, err := PortFromEnv(DefaultPort); err != nil || p != want {
			t.Fatalf("%q: %d %v", v, p, err)
		}
	}
	for _, v := range []string{"x", "70000", "-1"} {
		t.Setenv("AISATHOME_UI_PORT", v)
		if _, err := PortFromEnv(DefaultPort); err == nil {
			t.Fatalf("%q accepted", v)
		}
	}
}

// Durations: a total under a second that is not zero shows "<1s", not "0s" (2026-10-20), in the
// status command and on the page; the page's lifetime counters are headed "Total".
func TestShortDurations(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "0s", time.Millisecond: "<1s", 999 * time.Millisecond: "<1s",
		time.Second: "1s", 59 * time.Second: "59s", time.Minute: "1m", 3 * time.Hour: "3h 0m"} {
		if got := ago(d); got != want {
			t.Errorf("ago(%v) = %q, want %q", d, got, want)
		}
	}
	if got := counters(node.Counters{Requests: 1, BusyMs: 400}); !strings.Contains(got, "<1s serving") {
		t.Errorf("counters: %q", got)
	}
	if got := counters(node.Counters{}); strings.Contains(got, "serving") {
		t.Errorf("counters without serving time: %q", got)
	}
	page, _ := assets.ReadFile("assets/index.html")
	if !strings.Contains(string(page), "<h2>Total</h2>") || strings.Contains(string(page), "Since install") {
		t.Error(`the lifetime counters are not headed "Total"`)
	}
	// The page's own dur() in app.js, run with Node.js where it is installed (CI's runner has it).
	nodejs, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH: app.js dur() not checked")
	}
	js, _ := assets.ReadFile("assets/app.js")
	fn := regexp.MustCompile(`(?s)const dur = \(ms\) => \{.*?\n\t\};`).Find(js)
	if fn == nil {
		t.Fatal("dur() not found in app.js")
	}
	out, err := exec.Command(nodejs, "-e", string(fn)+`
for (const ms of [0, 1, 400, 999, 1000, 59999, 60000]) console.log(dur(ms));`).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if got := strings.Fields(string(out)); strings.Join(got, " ") != "0s <1s <1s <1s 1s 59s 1m" {
		t.Errorf("app.js dur: %q", got)
	}
}

// fakeReleases is a release.Cache stand-in.
type fakeReleases struct {
	rel release.Release
	ok  bool
}

func (f fakeReleases) Known() (release.Release, bool) { return f.rel, f.ok }

// setVersion sets this agent's version for the test.
func setVersion(t *testing.T, v string) {
	old := node.Version
	node.Version = v
	t.Cleanup(func() { node.Version = old })
}

// The status tells the page about a newer release and how to update: on Linux the one-line install and the
// update page, on Windows the installer's download page; nothing while the release is unknown or the check
// is off, and never "available" for the same, an older, or a development version. The page gets no new
// control for it.
func TestReleaseNotice(t *testing.T) {
	setVersion(t, "v0.7.0")
	was := goos
	goos = "linux" // the Linux notice, whatever the runner's platform
	t.Cleanup(func() { goos = was })
	e := newEnv(t)
	notice := func() *ReleaseNotice {
		var st StatusResponse
		json.Unmarshal([]byte(body(e.req(t, "GET", "/api/status?gpu=0", "", nil))), &st)
		return st.Release
	}
	if n := notice(); n != nil {
		t.Fatalf("no release check: %+v", n)
	}
	e.ui.opt.Releases = fakeReleases{}
	if n := notice(); n != nil {
		t.Fatalf("release not known yet: %+v", n)
	}
	rel := release.Release{Version: "v0.8.0", URL: "https://github.com/aisathome/aisathome/releases/tag/v0.8.0"}
	e.ui.opt.Releases = fakeReleases{rel, true}
	if n := notice(); n == nil || *n != (ReleaseNotice{Latest: "v0.8.0", Current: "v0.7.0", Available: true, URL: rel.URL,
		Platform: "linux", Command: "curl -fsSL https://aisathome.org/node.sh | sh", DocsURL: "https://aisathome.org/node/update/"}) {
		t.Fatalf("Linux: %+v", n)
	}
	e.ui.SetAgent(&engineRunning{e.agent}) // the Windows node's agent runs its engine
	if n := notice(); n == nil || n.Platform != "windows" || n.Command != "" || n.DocsURL != "https://aisathome.org/node/windows/" || !n.Available {
		t.Fatalf("Windows: %+v", n)
	}
	e.ui.SetAgent(e.agent)
	for _, v := range []string{"v0.7.0", "v0.6.0"} {
		e.ui.opt.Releases = fakeReleases{release.Release{Version: v}, true}
		if n := notice(); n == nil || n.Available {
			t.Fatalf("latest %s: %+v", v, n)
		}
	}
	setVersion(t, "dev")
	e.ui.opt.Releases = fakeReleases{rel, true}
	if n := notice(); n == nil || n.Available {
		t.Fatalf("a development build: %+v", n)
	}
	cookie := e.login(t)
	for _, path := range []string{"/api/update", "/api/release"} {
		if resp := e.req(t, "POST", path, `{"confirm":"update"}`, nil, cookie); resp.StatusCode < 400 {
			t.Fatalf("POST %s: %d, want no such control", path, resp.StatusCode)
		}
	}
}

// engineRunning is an agent that runs its engine, as the Windows node's does.
type engineRunning struct{ *fakeAgent }

func (a *engineRunning) Status() node.Status {
	st := a.fakeAgent.Status()
	st.EngineProcess = &engine.Status{State: engine.StateRunning}
	return st
}

// The page has the notice, the command with its copy button, and the links.
func TestPageReleaseNotice(t *testing.T) {
	html, _ := assets.ReadFile("assets/index.html")
	js, _ := assets.ReadFile("assets/app.js")
	for _, want := range []string{`id="update-panel"`, `id="update-text"`, `id="update-cmd-text"`, `id="update-copy"`, `id="update-link"`, `id="update-notes"`} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	for _, want := range []string{"release(s.release)", "'https://aisathome.org/'", "'https://github.com/aisathome/aisathome/releases/'"} {
		if !strings.Contains(string(js), want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}

// The updater's status reaches the page when an updater writes one; none without its file.
func TestUpdatesStatus(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	e.ui.opt.UpdatesDir = dir
	updates := func() *updater.Status {
		var st StatusResponse
		json.Unmarshal([]byte(body(e.req(t, "GET", "/api/status?gpu=0", "", nil))), &st)
		return st.Updates
	}
	if u := updates(); u != nil {
		t.Fatalf("no status file: %+v", u)
	}
	os.WriteFile(filepath.Join(dir, updater.StatusFile), []byte(`{"enabled":true,"installed":"v1.0.0","waiting":"v1.1.0 changes the model (tier big): update by hand"}`), 0o644)
	if u := updates(); u == nil || !u.Enabled || u.Installed != "v1.0.0" || !strings.Contains(u.Waiting, "changes the model") {
		t.Fatalf("status %+v", u)
	}
}
