// SPDX-License-Identifier: Apache-2.0
package setupflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/nodeconf"
	"github.com/aisathome/aisathome/node/setup"
	"github.com/aisathome/aisathome/protocol"
)

// smi answers the setup's nvidia-smi query with fixed CSV lines.
type smi string

func (s smi) Query(context.Context, ...string) (string, error) { return string(s), nil }

// fakeEngine is llama-server for the speed test: /health, /tokenize and /completion with
// timings at tps, on the settings' port, until ctx ends.
type fakeEngine struct {
	s      setup.EngineSettings
	tps    float64
	fail   bool // exit at once, as an engine that cannot load
	onExit func(error, time.Duration)
	starts *atomic.Int32
}

func (e fakeEngine) Run(ctx context.Context) error {
	e.starts.Add(1)
	if e.fail {
		e.onExit(fmt.Errorf("exit status 1"), 2*time.Second)
		<-ctx.Done()
		return ctx.Err()
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(e.s.Host, strconv.Itoa(e.s.Port)))
	if err != nil {
		e.onExit(err, time.Second)
		<-ctx.Done()
		return ctx.Err()
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
		case "/tokenize":
			fmt.Fprint(w, `{"tokens":[1,2,3,4,5]}`)
		case "/completion":
			fmt.Fprintf(w, `{"timings":{"prompt_n":%d,"prompt_ms":900,"predicted_n":16,"predicted_per_second":%g}}`, 64, e.tps)
		}
	})}
	go srv.Serve(ln)
	<-ctx.Done()
	srv.Close()
	return ctx.Err()
}

// freePort is a port free now that no listener on port 0 is handed before the test uses it (testkit).
func freePort(t *testing.T) int { return testkit.FreePort(t) }

type env struct {
	f      *Flow
	dir    string
	cfg    string
	model  []byte
	draft  []byte
	tier   setup.Tier
	muse   []setup.Tier // withMuse: the Muse tiers, their files on the test server
	last   atomic.Pointer[setup.EngineSettings]
	reload chan bool
	starts atomic.Int32
	tps    float64
	fail   bool
}

// newEnv is a flow over a fake card (16 GB), a tiny pinned "model" on a local TLS server
// and a fake engine; card is nvidia-smi's CSV line.
func newEnv(t *testing.T, card string) *env { return newEnvFamilies(t, card, false) }

// newEnvFamilies is newEnv, with withMuse the Muse tiers too (each model as the test's, the drafter
// a file of its own) and a Muse engine, muse-llama-server.
func newEnvFamilies(t *testing.T, card string, withMuse bool) *env {
	e := &env{dir: t.TempDir(), model: []byte(strings.Repeat("gguf", 4096)), draft: []byte(strings.Repeat("dflash", 1000)), reload: make(chan bool, 4), tps: 30}
	sum, dsum := sha256.Sum256(e.model), sha256.Sum256(e.draft)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := e.model
		if strings.Contains(r.URL.Path, "draft") {
			b = e.draft
		}
		http.ServeContent(w, r, "m.gguf", time.Time{}, strings.NewReader(string(b)))
	}))
	t.Cleanup(srv.Close)
	e.tier = setup.Tiers[0]
	e.tier.Model = setup.Model{URL: srv.URL + "/m.gguf", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(e.model))}
	e.tier.Family = "" // as a caller's own table may have it: the default family's
	tiers := []setup.Tier{e.tier}
	var engines map[setup.Family]string
	if withMuse {
		for _, mt := range setup.FamilyTiers(setup.FamilyMuse) {
			mt.Model = setup.Model{URL: srv.URL + "/" + mt.Name + ".gguf", SHA256: e.tier.Model.SHA256, Size: e.tier.Model.Size}
			if mt.Draft != nil {
				d := *mt.Draft
				d.Model = setup.Model{URL: srv.URL + "/" + mt.Name + "-draft.gguf", SHA256: hex.EncodeToString(dsum[:]), Size: int64(len(e.draft))}
				mt.Draft = &d
			}
			e.muse = append(e.muse, mt)
		}
		tiers = append(tiers, e.muse...)
		engines = map[setup.Family]string{setup.FamilyMuse: "muse-llama-server"}
	}
	e.cfg = filepath.Join(e.dir, "node.json")
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.f = New(ctx, Deps{
		ConfigPath: e.cfg, StateFile: filepath.Join(e.dir, "setup-state.json"),
		Model: filepath.Join(e.dir, "models", "model.gguf"), Engine: "llama-server", FamilyEngines: engines,
		SMI: smi(card), Driver: setup.WindowsCUDA124, Tiers: tiers,
		Download: setup.DownloadOptions{Client: srv.Client(), Reserve: 1, RetryDelay: time.Millisecond},
		Port:     port,
		NewEngine: func(s setup.EngineSettings, onExit func(error, time.Duration)) Runner {
			e.last.Store(&s)
			return fakeEngine{s: s, tps: e.tps, fail: e.fail, onExit: onExit, starts: &e.starts}
		},
		Ready:  5 * time.Second,
		Reload: func(setupMode bool) { e.reload <- setupMode },
	}, "setup")
	return e
}

const card4080 = "0, GPU-aaa, NVIDIA GeForce RTX 4080, 16376, 15800, 566.36, 8.9\n"

func (e *env) step(t *testing.T, do func() error) State {
	t.Helper()
	if err := do(); err != nil {
		t.Fatal(err)
	}
	e.f.Wait()
	return e.f.State()
}

// The whole setup: card, download, speed test, then the token starts the node with node.json
// written as the agent reads it.
func TestSetupFlow(t *testing.T) {
	e := newEnv(t, card4080)
	if st := e.f.State(); st.Configured || st.Mode != "setup" || st.Gateway != DefaultGatewayURL {
		t.Fatalf("fresh state %+v", st)
	}
	if err := e.f.Start("nt-n-0000000a.secret", ""); err == nil {
		t.Fatal("started before the card check")
	}
	st := e.step(t, e.f.CheckCard)
	if st.CardError != "" || st.Card == nil || st.Card.Tier != "standard" || st.Card.Several {
		t.Fatalf("card %+v %q", st.Card, st.CardError)
	}
	if err := e.f.SpeedTest(); err == nil {
		t.Fatal("speed test before the download")
	}
	st = e.step(t, e.f.Download)
	if !st.Download.Complete || st.Download.Error != "" {
		t.Fatalf("download %+v", st.Download)
	}
	if b, _ := os.ReadFile(e.f.d.Model); string(b) != string(e.model) {
		t.Fatal("model file not in place")
	}
	if err := e.f.Start("nt-n-0000000a.secret", ""); err == nil {
		t.Fatal("started before the speed test")
	}
	st = e.step(t, e.f.SpeedTest)
	if !st.Speed.Passed || st.Speed.TPS != 30 || st.Speed.Error != "" {
		t.Fatalf("speed %+v", st.Speed)
	}
	if s := e.last.Load(); s == nil || s.Exe != "llama-server" || s.Model != e.f.d.Model {
		t.Fatalf("speed test engine %+v", s)
	}
	for _, bad := range []string{"", "secret", "nt-n-0000000a.se cret", "nt-xyz.abc"} {
		if err := e.f.Start(bad, ""); err == nil {
			t.Errorf("token %q accepted", bad)
		}
	}
	if err := e.f.Start("nt-n-0000000a.secret", "https://evil.example/"); err == nil {
		t.Error("an https gateway URL accepted")
	}
	os.WriteFile(e.cfg, []byte(`{"upstream":"http://x","models":[],"preset":"keep me"}`), 0o600)
	if err := e.f.Start(" nt-n-0000000a.secret\n", "wss://staging.example.org/v1/node/connect"); err != nil {
		t.Fatal(err)
	}
	if mode := <-e.reload; mode {
		t.Fatal("Start reloaded into setup mode")
	}
	var cfg map[string]any
	b, _ := os.ReadFile(e.cfg)
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["token"] != "nt-n-0000000a.secret" || cfg["token_gateway"] != "wss://staging.example.org/v1/node/connect" || cfg["node_id"] != "n-0000000a" || cfg["gateway_url"] != "wss://staging.example.org/v1/node/connect" ||
		cfg["preset"] != "keep me" || cfg["upstream"] != nil || cfg["models"] != nil {
		t.Fatalf("node.json %s", b)
	}
	if eng, _ := cfg["engine"].(map[string]any); eng["tier"] != "standard" || eng["cuda_device"] != nil || len(eng) != 1 {
		t.Fatalf("engine %v", cfg["engine"])
	}
	st = e.f.State()
	if !st.Configured || st.Mode != "run" || st.NodeID != "n-0000000a" {
		t.Fatalf("after start %+v", st)
	}
	// The state kept for diagnostics never holds the token.
	if b, _ := os.ReadFile(e.f.d.StateFile); !strings.Contains(string(b), `"tier": "standard"`) || strings.Contains(string(b), "secret") {
		t.Fatalf("setup state file %s", b)
	}
	// In run mode the steps wait for "Run the setup again".
	if err := e.f.CheckCard(); err == nil {
		t.Fatal("a setup step ran while the node runs")
	}
	if err := e.f.ChangeToken("nt-n-0000000b.other", ""); err != nil {
		t.Fatal(err)
	}
	<-e.reload
	b, _ = os.ReadFile(e.cfg)
	if !strings.Contains(string(b), `"nt-n-0000000b.other"`) || !strings.Contains(string(b), `"tier": "standard"`) ||
		!strings.Contains(string(b), `"token_gateway": "`+DefaultGatewayURL+`"`) {
		t.Fatalf("after the token change: %s", b)
	}
}

// The Muse family, chosen in the setup: the card's Muse tier (a 24 GB card: muse-big, with its
// drafter), the model and the drafter downloaded beside the default family's model under their own
// names, the speed test on the Muse engine with the drafter, and node.json naming the family and the
// model. A setup run again starts from the family node.json serves.
func TestSetupMuseFamily(t *testing.T) {
	e := newEnvFamilies(t, "0, GPU-4090, NVIDIA GeForce RTX 4090, 24564, 23000, 566.36, 8.9\n", true)
	st := e.f.State()
	if st.Family != "qwen" || strings.Join(st.Families, ",") != "qwen,muse" {
		t.Fatalf("fresh: family %q of %q", st.Family, st.Families)
	}
	for _, bad := range []string{"llama", "MUSE2"} {
		if err := e.f.ChooseFamily(bad); err == nil {
			t.Errorf("family %q accepted", bad)
		}
	}
	// A Qwen check first; choosing Muse clears it.
	if st = e.step(t, e.f.CheckCard); st.Card.Tier != "standard" {
		t.Fatalf("qwen card %+v", st.Card)
	}
	if err := e.f.ChooseFamily("Muse"); err != nil {
		t.Fatal(err)
	}
	if st = e.f.State(); st.Family != "muse" || st.Card != nil || st.Download != (Progress{}) {
		t.Fatalf("after the choice: %+v", st)
	}
	if err := e.f.Download(); err == nil {
		t.Fatal("download before the Muse card check")
	}
	st = e.step(t, e.f.CheckCard)
	big := e.muse[len(e.muse)-1]
	if st.CardError != "" || st.Card.Tier != "muse-big" || st.Card.Model != big.Alias || st.Card.Size != int64(len(e.model)+len(e.draft)) {
		t.Fatalf("muse card %+v %q", st.Card, st.CardError)
	}
	models := filepath.Dir(e.f.d.Model)
	model, draft := filepath.Join(models, "muse-big.gguf"), filepath.Join(models, "muse-big-draft.gguf")
	if st.ModelPath != model {
		t.Errorf("model path %q", st.ModelPath)
	}
	st = e.step(t, e.f.Download)
	if !st.Download.Complete || st.Download.Total != int64(len(e.model)+len(e.draft)) {
		t.Fatalf("download %+v", st.Download)
	}
	if b, _ := os.ReadFile(model); string(b) != string(e.model) {
		t.Error("muse model not in place")
	}
	if b, _ := os.ReadFile(draft); string(b) != string(e.draft) {
		t.Error("drafter not in place")
	}
	if _, err := os.Stat(e.f.d.Model); err == nil {
		t.Error("the default family's model file was written")
	}
	st = e.step(t, e.f.SpeedTest)
	s := e.last.Load()
	if !st.Speed.Passed || s == nil || s.Exe != "muse-llama-server" || s.Model != model || s.Draft != draft || s.SpecType != "draft-dflash" || s.Alias != big.Alias {
		t.Fatalf("speed %+v, engine %+v", st.Speed, s)
	}
	if err := e.f.Start("nt-n-0000000a.secret", ""); err != nil {
		t.Fatal(err)
	}
	<-e.reload
	var cfg struct {
		Engine map[string]any `json:"engine"`
	}
	b, _ := os.ReadFile(e.cfg)
	if err := json.Unmarshal(b, &cfg); err != nil || cfg.Engine["tier"] != "muse-big" || cfg.Engine["model_family"] != "muse" || cfg.Engine["model"] != model || len(cfg.Engine) != 3 {
		t.Fatalf("node.json %s", b)
	}
	if !Configured(e.cfg, e.f.d.Model) {
		t.Error("not configured")
	}
	// Run again: the flow starts from Muse; choosing Qwen back writes a plain Qwen engine.
	e2 := New(context.Background(), e.f.d, "setup")
	if st := e2.State(); st.Family != "muse" {
		t.Errorf("setup again: family %q", st.Family)
	}
	if err := e2.ChooseFamily("qwen"); err != nil {
		t.Fatal(err)
	}
	for _, do := range []func() error{e2.CheckCard, e2.Download, e2.SpeedTest} {
		if err := do(); err != nil {
			t.Fatal(err)
		}
		e2.Wait()
	}
	if err := e2.Start("nt-n-0000000a.secret", ""); err != nil {
		t.Fatal(err)
	}
	<-e.reload
	cfg.Engine = nil
	b, _ = os.ReadFile(e.cfg)
	if err := json.Unmarshal(b, &cfg); err != nil || cfg.Engine["tier"] != "standard" || len(cfg.Engine) != 1 {
		t.Fatalf("back to qwen: node.json %s", b)
	}
}

// A 12 GB card is below every Qwen tier but takes Muse's smallest; a card below Muse's too is refused
// with the family's own minimum. Without a Muse engine the family cannot be chosen.
func TestSetupMuseCards(t *testing.T) {
	const card3060 = "0, GPU-x, RTX 3060, 12288, 12000, 566.36, 8.6\n"
	e := newEnvFamilies(t, card3060, true)
	if st := e.step(t, e.f.CheckCard); !strings.Contains(st.CardError, "16 GB or more") {
		t.Errorf("qwen on 12 GB: %q", st.CardError)
	}
	if err := e.f.ChooseFamily("muse"); err != nil {
		t.Fatal(err)
	}
	if st := e.step(t, e.f.CheckCard); st.CardError != "" || st.Card.Tier != "muse-small" {
		t.Errorf("muse on 12 GB: %+v %q", st.Card, st.CardError)
	}
	e = newEnvFamilies(t, "0, GPU-x, RTX 3050, 8192, 8000, 566.36, 8.6\n", true)
	e.f.ChooseFamily("muse")
	if st := e.step(t, e.f.CheckCard); !strings.Contains(st.CardError, "the muse model family needs a card with at least 11500 MiB") {
		t.Errorf("muse on 8 GB: %q", st.CardError)
	}
	e = newEnv(t, card3060)
	if st := e.f.State(); strings.Join(st.Families, ",") != "qwen" {
		t.Errorf("families without a Muse engine: %q", st.Families)
	}
	if err := e.f.ChooseFamily("muse"); err == nil {
		t.Error("muse chosen without its engine")
	}
	if err := e.f.ChooseFamily(""); err != nil {
		t.Errorf("default family: %v", err)
	}
}

// A card older than the RTX 30 series (compute capability 7.0, 7.5, 8.0) passes the card check with the
// driver the Windows engine's PTX needs.
func TestCardCheckOlderGenerations(t *testing.T) {
	for line, cap := range map[string]string{
		"0, GPU-v, Tesla V100-SXM2-32GB, 32768, 32000, 551.78, 7.0\n":  "7.0",
		"0, GPU-t, NVIDIA TITAN RTX, 24576, 24000, 566.36, 7.5\n":      "7.5",
		"0, GPU-q, Quadro RTX 5000, 16384, 15900, 551.78, 7.5\n":       "7.5",
		"0, GPU-a, NVIDIA A100-SXM4-40GB, 40960, 40000, 572.83, 8.0\n": "8.0",
	} {
		e := newEnv(t, line)
		if st := e.step(t, e.f.CheckCard); st.CardError != "" || st.Card.Cap != cap || st.Card.Tier == "" {
			t.Errorf("%q: card %+v, error %q", line, st.Card, st.CardError)
		}
	}
}

// Two cards: the larger is chosen and the engine pinned to it; a card below every tier, an old
// driver and too little free memory are refused with the reason.
func TestCardChecks(t *testing.T) {
	e := newEnv(t, "0, GPU-small, RTX 3060, 12288, 12000, 566.36, 8.6\n1, GPU-big, RTX 4080, 16376, 15800, 566.36, 8.9\n")
	st := e.step(t, e.f.CheckCard)
	if st.CardError != "" || st.Card.Index != 1 || !st.Card.Several {
		t.Fatalf("two cards: %+v %q", st.Card, st.CardError)
	}
	e.step(t, e.f.Download)
	e.step(t, e.f.SpeedTest)
	if err := e.f.Start("nt-n-0000000a.secret", ""); err != nil {
		t.Fatal(err)
	}
	<-e.reload
	if b, _ := os.ReadFile(e.cfg); !strings.Contains(string(b), `"cuda_device": "GPU-big"`) {
		t.Fatalf("node.json %s", b)
	}
	for line, want := range map[string]string{
		"0, GPU-x, RTX 3060, 12288, 12000, 566.36, 8.6\n": "16 GB or more",
		"0, GPU-x, RTX 4080, 16376, 15800, 512.15, 8.9\n": "too old",
		"0, GPU-x, RTX 4080, 16376, 9000, 566.36, 8.9\n":  "MiB free",
		// A card older than the RTX 30 series with a driver too old to compile the engine's PTX.
		"0, GPU-x, NVIDIA TITAN RTX, 24576, 24000, 538.78, 7.5\n": "needs NVIDIA driver 551.78 or newer",
	} {
		e := newEnv(t, line)
		if st := e.step(t, e.f.CheckCard); !strings.Contains(st.CardError, want) {
			t.Errorf("%q: card error %q, want %q", line, st.CardError, want)
		}
		if err := e.f.Download(); err == nil {
			t.Errorf("%q: download allowed after a failed card check", line)
		}
	}
}

// A slow card is refused; an engine that cannot load ends the test with that reason at once
// (no restarts), and the engine is gone when the step ends; a taken port is refused before
// the engine starts.
func TestSpeedTestFailures(t *testing.T) {
	e := newEnv(t, card4080)
	e.tps = 11
	e.step(t, e.f.CheckCard)
	e.step(t, e.f.Download)
	st := e.step(t, e.f.SpeedTest)
	if st.Speed.Passed || !strings.Contains(st.Speed.Error, "11.0 tokens/s") {
		t.Fatalf("slow card: %+v", st.Speed)
	}
	if err := e.f.Start("nt-n-0000000a.secret", ""); err == nil {
		t.Fatal("started after a failed speed test")
	}
	e.fail = true
	start := time.Now()
	st = e.step(t, e.f.SpeedTest)
	if st.Speed.Passed || !strings.Contains(st.Speed.Error, "ended while loading") || time.Since(start) > 3*time.Second {
		t.Fatalf("engine that cannot load: %+v after %v", st.Speed, time.Since(start))
	}
	// The engine's port taken by another program.
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(e.f.d.Port)))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	n := e.starts.Load()
	st = e.step(t, e.f.SpeedTest)
	if !strings.Contains(st.Speed.Error, fmt.Sprintf("port %d", e.f.d.Port)) || e.starts.Load() != n {
		t.Fatalf("taken port: %+v, engine starts %d -> %d", st.Speed, n, e.starts.Load())
	}
}

// Cancel stops a download; the part stays and the next download resumes from it.
func TestDownloadCancelResumes(t *testing.T) {
	e := newEnv(t, card4080)
	e.step(t, e.f.CheckCard)
	e.f.mu.Lock()
	e.f.st.Busy = "x" // a step runs
	e.f.mu.Unlock()
	if err := e.f.Download(); err != ErrBusy {
		t.Fatalf("second step: %v", err)
	}
	e.f.mu.Lock()
	e.f.st.Busy = ""
	e.f.mu.Unlock()
	part := e.f.d.Model + ".part"
	os.MkdirAll(filepath.Dir(part), 0o755)
	os.WriteFile(part, e.model[:1000], 0o644)
	st := e.step(t, e.f.Download)
	if !st.Download.Complete {
		t.Fatalf("resume: %+v", st.Download)
	}
}

// Configured: a token, and the engine's model on disk when there is an engine.
func TestConfigured(t *testing.T) {
	dir := t.TempDir()
	cfg, model := filepath.Join(dir, "node.json"), filepath.Join(dir, "model.gguf")
	for body, want := range map[string]bool{
		"":                                    false,
		`{"token":""}`:                        false,
		`{"token":"t","upstream":"http://x"}`: true,
		`{"token":"t","engine":{"tier":"standard"}}`: false, // no model yet
		`{broken`: false,
	} {
		os.Remove(cfg)
		if body != "" {
			os.WriteFile(cfg, []byte(body), 0o600)
		}
		if got := Configured(cfg, model); got != want {
			t.Errorf("%q: %v", body, got)
		}
	}
	os.WriteFile(model, []byte("x"), 0o600)
	os.WriteFile(cfg, []byte(`{"token":"t","engine":{"tier":"standard"}}`), 0o600)
	if !Configured(cfg, model) {
		t.Error("with the model")
	}
}

// fakeLinker stands in for the gateway's link calls: Wait answers with result once released.
type fakeLinker struct {
	token   string // SetToken's
	base    string
	info    protocol.LinkInfo
	release chan protocol.LinkPoll
	err     error
	late    bool // Wait answers from release even after a cancel, like a poll already on its way back
}

func (l *fakeLinker) Start(_ context.Context, info protocol.LinkInfo) (protocol.LinkStart, error) {
	l.info = info
	return protocol.LinkStart{DeviceCode: "dev-secret", UserCode: "KXQT-4821", VerificationURI: "https://site.test/link",
		VerificationURIComplete: "https://site.test/link?code=KXQT-4821", ExpiresIn: 600, Interval: 5}, nil
}

func (l *fakeLinker) Wait(ctx context.Context, _ protocol.LinkStart) (protocol.LinkPoll, error) {
	if l.late {
		return <-l.release, l.err
	}
	select {
	case p := <-l.release:
		return p, l.err
	case <-ctx.Done():
		return protocol.LinkPoll{}, ctx.Err()
	}
}

func (e *env) linker() *fakeLinker {
	l := &fakeLinker{release: make(chan protocol.LinkPoll, 1)}
	e.f.d.NewLinker = func(base string) Linker { l.base = base; return l }
	e.f.d.LinkInfo = func(context.Context) protocol.LinkInfo { return protocol.LinkInfo{Name: "box"} }
	return l
}

func (e *env) waitLink(t *testing.T, status string) *Link {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if l := e.f.State().Link; l != nil && l.Status == status {
			return l
		}
	}
	t.Fatalf("link state never %s: %+v", status, e.f.State().Link)
	return nil
}

// "Link to my account" in place of the token: only once the steps Start needs have passed; the page gets
// the code and the approval link (never the device code), the state file neither; the approval starts the
// node with the gateway's token, as Start does.
func TestSetupLink(t *testing.T) {
	e := newEnv(t, card4080)
	l := e.linker()
	if err := e.f.Link(""); err == nil {
		t.Fatal("linked before the card check")
	}
	e.step(t, e.f.CheckCard)
	e.step(t, e.f.Download)
	if err := e.f.Link(""); err == nil {
		t.Fatal("linked before the speed test")
	}
	e.step(t, e.f.SpeedTest)
	if err := e.f.Link("https://evil.example/"); err == nil {
		t.Fatal("an https gateway URL accepted")
	}
	if err := e.f.Link("wss://staging.example.org/v1/node/connect"); err != nil {
		t.Fatal(err)
	}
	if l.base != "https://staging.example.org" || l.info.Name != "box" {
		t.Errorf("asked %q with %+v", l.base, l.info)
	}
	st := e.f.State()
	if st.Link == nil || st.Link.Status != LinkWaiting || st.Link.Code != "KXQT-4821" || st.Link.URL != "https://site.test/link?code=KXQT-4821" {
		t.Fatalf("link state %+v", st.Link)
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), "dev-secret") {
		t.Fatal("the state shows the device code")
	}
	if b, _ := os.ReadFile(e.f.d.StateFile); strings.Contains(string(b), "KXQT-4821") || !strings.Contains(string(b), `"status": "waiting"`) {
		t.Fatalf("setup state file %s", b)
	}
	if st.Mode != "setup" {
		t.Fatal("left the setup before the approval")
	}
	l.release <- protocol.LinkPoll{Status: protocol.LinkApproved, Token: "nt-n-0000000c.fromgateway", NodeID: "n-0000000c"}
	if mode := <-e.reload; mode {
		t.Fatal("the approval reloaded into setup mode")
	}
	if got := e.waitLink(t, LinkLinked); got.NodeID != "n-0000000c" || got.Code != "" {
		t.Fatalf("linked state %+v", got)
	}
	var cfg map[string]any
	b, _ = os.ReadFile(e.cfg)
	json.Unmarshal(b, &cfg)
	if cfg["token"] != "nt-n-0000000c.fromgateway" || cfg["token_gateway"] != "wss://staging.example.org/v1/node/connect" || cfg["node_id"] != "n-0000000c" || cfg["gateway_url"] != "wss://staging.example.org/v1/node/connect" {
		t.Fatalf("node.json %s", b)
	}
	if fi, _ := os.Stat(e.cfg); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("node.json mode %o", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(e.f.d.StateFile); strings.Contains(string(b), "fromgateway") {
		t.Fatal("the state file holds the token")
	}

	// Set up already: a denied link changes nothing and says why; an approved one replaces the token.
	l = e.linker()
	if err := e.f.Link(""); err != nil {
		t.Fatal(err)
	}
	if l.token != "" {
		t.Fatal("an account's node sent its token with the link")
	}
	l.err = errors.New("the link was denied in the browser; nothing was changed")
	l.release <- protocol.LinkPoll{Status: protocol.LinkDenied}
	if got := e.waitLink(t, LinkFailed); !strings.Contains(got.Error, "denied") {
		t.Fatalf("denied: %+v", got)
	}
	if b2, _ := os.ReadFile(e.cfg); string(b2) != string(b) {
		t.Fatal("a denied link changed node.json")
	}
	l = e.linker()
	if err := e.f.Link(""); err != nil {
		t.Fatal(err)
	}
	l.release <- protocol.LinkPoll{Status: protocol.LinkApproved, Token: "nt-n-0000000d.again", NodeID: "n-0000000d"}
	<-e.reload
	e.waitLink(t, LinkLinked)
	if b, _ := os.ReadFile(e.cfg); !strings.Contains(string(b), "nt-n-0000000d.again") || !strings.Contains(string(b), DefaultGatewayURL) {
		t.Fatalf("after the second link: %s", b)
	}

	// Cancel: the waiting link is gone, and a late approval changes nothing.
	l = e.linker()
	l.late = true
	if err := e.f.Link(""); err != nil {
		t.Fatal(err)
	}
	e.f.LinkCancel()
	if e.f.State().Link != nil {
		t.Fatal("the cancelled link is still shown")
	}
	before, _ := os.ReadFile(e.cfg)
	l.release <- protocol.LinkPoll{Status: protocol.LinkApproved, Token: "nt-n-0000000e.late", NodeID: "n-0000000e"}
	select {
	case <-e.reload:
		t.Fatal("a late approval reloaded the node")
	case <-testkit.After(200 * time.Millisecond):
	}
	if after, _ := os.ReadFile(e.cfg); string(after) != string(before) || e.f.State().Link != nil {
		t.Fatalf("a late approval changed the node: %s, link %+v", after, e.f.State().Link)
	}
}

type fakeRegistrar struct {
	base  string
	calls int
	err   error
}

func (r *fakeRegistrar) Register(_ context.Context, accept bool) (protocol.Register, error) {
	r.calls++
	if !accept {
		return protocol.Register{}, errors.New("accept_terms")
	}
	return protocol.Register{Token: "nt-a-0000000e." + strings.Repeat("A", 43), NodeID: "a-0000000e"}, r.err
}

func (l *fakeLinker) SetToken(token string) { l.token = token }

// "Start without an account": only with the 18+ and terms tick, only once the steps Start needs passed (a
// machine that cannot serve never registers), never over a token; it starts the node with the gateway's
// token. Linking it later sends that token.
func TestSetupAnonymous(t *testing.T) {
	e := newEnv(t, card4080)
	reg := &fakeRegistrar{}
	e.f.d.NewRegistrar = func(base string) Registrar { reg.base = base; return reg }
	if err := e.f.Anonymous("", true); err == nil || reg.calls != 0 {
		t.Fatalf("registered before the steps: %v, %d calls", err, reg.calls)
	}
	e.step(t, e.f.CheckCard)
	e.step(t, e.f.Download)
	e.step(t, e.f.SpeedTest)
	if err := e.f.Anonymous("", false); err == nil || reg.calls != 0 {
		t.Fatalf("registered without the tick: %v", err)
	}
	if err := e.f.Anonymous("wss://staging.example.org/v1/node/connect", true); err != nil {
		t.Fatal(err)
	}
	if mode := <-e.reload; mode {
		t.Fatal("reloaded into setup mode")
	}
	if reg.base != "https://staging.example.org" || reg.calls != 1 {
		t.Fatalf("registered at %q, %d calls", reg.base, reg.calls)
	}
	var cfg map[string]any
	b, _ := os.ReadFile(e.cfg)
	json.Unmarshal(b, &cfg)
	if cfg["node_id"] != "a-0000000e" || !strings.HasPrefix(cfg["token"].(string), "nt-a-0000000e.") || cfg["token_gateway"] != "wss://staging.example.org/v1/node/connect" {
		t.Fatalf("node.json %s", b)
	}
	if err := e.f.Anonymous("", true); err == nil || reg.calls != 1 {
		t.Fatalf("registered again over its token: %v", err)
	}
	l := e.linker()
	if err := e.f.Link("wss://staging.example.org/v1/node/connect"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(l.token, "nt-a-0000000e.") {
		t.Fatalf("the link did not send the node's token: %q", l.token)
	}
	e.f.LinkCancel()
	// Another gateway than the one that issued it never gets it.
	l = e.linker()
	if err := e.f.Link(""); err != nil {
		t.Fatal(err)
	}
	if l.token != "" {
		t.Fatalf("the token went to another gateway: %q", l.token)
	}
	e.f.LinkCancel()
	// Without its record (a hand-edited node.json), not even the gateway node.json names gets it.
	if err := e.f.writeConfig(nil, "token_gateway"); err != nil {
		t.Fatal(err)
	}
	l = e.linker()
	if err := e.f.Link("wss://staging.example.org/v1/node/connect"); err != nil {
		t.Fatal(err)
	}
	if l.token != "" {
		t.Fatalf("a token without its gateway's record was sent: %q", l.token)
	}
	e.f.LinkCancel()
}

// The setup page writes node.json in its canonical form and under the writers' lock (nodeconf): one with
// keys equal in any case is refused, not rewritten, and a write waits while another writer holds the lock.
func TestWriteConfigCanonicalAndLocked(t *testing.T) {
	e := newEnv(t, "")
	body := `{"gateway_url":"wss://a.example/v1/node/connect","GATEWAY_URL":"wss://b.example/v1/node/connect"}`
	os.WriteFile(e.cfg, []byte(body), 0o600)
	if err := e.f.writeConfig(map[string]any{"node_id": "x"}); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("rewrote case-variant keys: %v", err)
	}
	if b, _ := os.ReadFile(e.cfg); string(b) != body {
		t.Fatalf("node.json changed: %s", b)
	}
	if _, err := readConfig(e.cfg); err == nil {
		t.Fatal("readConfig took case-variant keys")
	}
	os.WriteFile(e.cfg, []byte(`{"Gateway_URL":"wss://a.example/v1/node/connect"}`), 0o600)
	unlock, err := nodeconf.Lock(filepath.Dir(e.cfg))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- e.f.writeConfig(map[string]any{"node_id": "x"}) }()
	select {
	case err := <-done:
		unlock()
		t.Fatalf("wrote while another writer held the lock: %v", err)
	case <-testkit.After(200 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(e.cfg); strings.Contains(string(b), "Gateway_URL") || !strings.Contains(string(b), `"gateway_url"`) {
		t.Fatalf("not canonical: %s", b)
	}
}

// A cancel never races an approval that is being applied: a cancel decided before the approval is taken
// up writes no token, and one after it leaves the link to end as linked. Before, the link's goroutine
// checked for a cancel without the flow's lock: a cancel right after that check let the cancelled
// link's token be written while the page showed no link.
func TestLinkCancelWhileApplying(t *testing.T) {
	e := newEnv(t, card4080)
	e.step(t, e.f.CheckCard)
	e.step(t, e.f.Download)
	e.step(t, e.f.SpeedTest)

	// 1. The approval arrives while a cancel holds the flow's lock: it is not applied.
	l := e.linker()
	if err := e.f.Link(""); err != nil {
		t.Fatal(err)
	}
	e.f.mu.Lock()
	l.release <- protocol.LinkPoll{Status: protocol.LinkApproved, Token: "nt-n-0000000f.cancelled", NodeID: "n-0000000f"}
	waitLinkGoroutine(t, true) // it waits for the lock (to check for a cancel, or to apply the token)
	e.f.linkCancel()           // what LinkCancel does, while the goroutine waits
	e.f.linkCancel, e.f.st.Link = nil, nil
	e.f.mu.Unlock()
	waitLinkGoroutine(t, false)
	if b, _ := os.ReadFile(e.cfg); strings.Contains(string(b), "cancelled") {
		t.Fatalf("a cancelled link's token was written: %s", b)
	}
	if e.f.State().Link != nil {
		t.Fatalf("link state %+v after the cancel", e.f.State().Link)
	}

	// 2. A cancel while the approved token is being applied changes nothing: the link ends linked.
	entered, release := make(chan struct{}), make(chan struct{})
	e.f.d.Reload = func(bool) { close(entered); <-release } // Start's restart, after node.json is written
	l = e.linker()
	if err := e.f.Link(""); err != nil {
		t.Fatal(err)
	}
	l.release <- protocol.LinkPoll{Status: protocol.LinkApproved, Token: "nt-n-00000010.applied", NodeID: "n-00000010"}
	<-entered
	e.f.LinkCancel()
	if err := e.f.Link(""); err == nil || !strings.Contains(err.Error(), "being applied") {
		t.Errorf("a new link while one is applied: %v", err)
	}
	close(release)
	if got := e.waitLink(t, LinkLinked); got.NodeID != "n-00000010" {
		t.Fatalf("linked state %+v", got)
	}
	if b, _ := os.ReadFile(e.cfg); !strings.Contains(string(b), "nt-n-00000010.applied") {
		t.Fatalf("node.json %s", b)
	}
}

// waitLinkGoroutine waits until Link's goroutine is blocked on a lock (blocked) or has ended (!blocked).
func waitLinkGoroutine(t *testing.T, blocked bool) {
	t.Helper()
	buf := make([]byte, 1<<20)
	if !testkit.Within(5*time.Second, time.Millisecond, func() bool {
		found, waiting := false, false
		for _, g := range strings.Split(string(buf[:runtime.Stack(buf, true)]), "\n\n") {
			if strings.Contains(g, "setupflow.(*Flow).Link.func") {
				found = true
				waiting = waiting || strings.Contains(g, "[sync.Mutex.Lock")
			}
		}
		return (blocked && waiting) || (!blocked && !found)
	}) {
		t.Fatalf("Link's goroutine never %s", map[bool]string{true: "waited for the lock", false: "ended"}[blocked])
	}
}
