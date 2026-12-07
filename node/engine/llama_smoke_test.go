// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/node/modelcheck"
	"github.com/aisathome/aisathome/node/setup"
)

// TestLlamaServerSmoke runs a real llama-server under the supervisor with each tier's exact
// command (only the model file and the port differ) and checks it serves: the model name, a
// chat answer, the speed test's /tokenize and /completion, /metrics, and that the reasoning
// budget's message really reaches the model's thinking. It needs AISATHOME_LLAMA_SERVER (the
// program) and AISATHOME_SMOKE_MODEL (a small GGUF with a thinking chat template whose head
// size the q4_0 KV cache can split); CI sets both on Windows with the pinned upstream build and
// runs it on the CPU. Elsewhere it is skipped. It also runs the model check's client against the
// real server: a short reference, then a check against it.
func TestLlamaServerSmoke(t *testing.T) {
	exe, model := os.Getenv("AISATHOME_LLAMA_SERVER"), os.Getenv("AISATHOME_SMOKE_MODEL")
	if exe == "" || model == "" {
		t.Skip("AISATHOME_LLAMA_SERVER and AISATHOME_SMOKE_MODEL not set")
	}
	for _, tier := range setup.Tiers {
		t.Run(tier.Name, func(t *testing.T) {
			e := tier.Engine(exe, model)
			e.Port = freePort(t)
			s := serveEngine(t, e)
			base := e.Upstream()

			var models struct {
				Data []struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			getJSON(t, base+"/v1/models", &models)
			if len(models.Data) != 1 || models.Data[0].ID != tier.Alias {
				t.Errorf("models %+v, want %s", models, tier.Alias)
			}

			ans := chat(t, base, 16)
			if len(ans.Choices) != 1 || ans.Usage.CompletionTokens == 0 {
				t.Errorf("chat answer %+v", ans)
			}

			// The setup's speed test, with a short prompt (a CPU is slow) and no minimum.
			sp, err := setup.SpeedTest(context.Background(), setup.HTTPEngine{BaseURL: base}, 256, 8)
			if err != nil || sp.TPS <= 0 || sp.PromptTokens != 256 {
				t.Errorf("speed test %+v %v", sp, err)
			}
			t.Logf("%s: %.1f tokens/s on the CPU", tier.Name, sp.TPS)

			resp, err := http.Get(base + "/metrics")
			if err == nil {
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != 200 || !strings.Contains(string(b), "llamacpp:") {
					t.Errorf("/metrics: %d %.200s", resp.StatusCode, b)
				}
			} else {
				t.Error(err)
			}
			stopEngine(t, s)
		})
	}

	// The model check against a real llama-server: its logprob answers parse, and a second run on
	// the same engine passes against a reference recorded from the first.
	t.Run("model check", func(t *testing.T) {
		e := setup.Tiers[0].Engine(exe, model)
		e.Port = freePort(t)
		s := serveEngine(t, e)
		c := &modelcheck.Client{BaseURL: e.Upstream()}
		rq := modelcheck.Request{MaxTokens: 8, TopLogprobs: 20}
		prompts := modelcheck.Prompts()[:4]
		mk := func(kind string) *modelcheck.Reference {
			return &modelcheck.Reference{Format: modelcheck.Format, Kind: kind, Name: "smoke", Request: rq,
				Results: c.Run(context.Background(), prompts, rq, nil)}
		}
		ref := mk(modelcheck.KindReference)
		if err := ref.Validate(); err != nil {
			t.Fatalf("reference: %v (%+v)", err, ref.Results)
		}
		for _, r := range ref.Results {
			if r.Error != "" || len(r.Tokens) == 0 || len(r.Tokens[0].Top) < 2 {
				t.Fatalf("prompt %s: %q, %d tokens", r.ID, r.Error, len(r.Tokens))
			}
		}
		rep := modelcheck.Compare(ref, mk(modelcheck.KindRun), modelcheck.DefaultThresholds)
		if rep.Verdict != modelcheck.Pass || rep.Prompts != 4 {
			t.Errorf("check against itself: %s %v", rep.Verdict, rep.Reasons)
		}
		t.Logf("model check on the CPU: %d positions, largest group KL %.6f", rep.Positions, rep.CheckKLMax)
		stopEngine(t, s)
	})

	// On Windows, the pilot's engine as it runs it: in its sandbox (low integrity, a job of one
	// process, sandbox_windows.go), with its API key file and model outside the scratch folder, the
	// only one it may write. It lists the devices there, loads the model, reads the key and serves.
	// On a Windows GPU host (the check before a Windows app version ships, boinc/README.md), with
	// AISATHOME_EXPECT_GPU=1 and CUDA_VISIBLE_DEVICES=0, the listing in the sandbox must show the
	// card: CUDA starts at low integrity on that driver.
	if runtime.GOOS == "windows" {
		t.Run("sandboxed", func(t *testing.T) {
			dir := t.TempDir()
			scratch := filepath.Join(dir, "engine-tmp")
			if err := os.Mkdir(scratch, 0o700); err != nil {
				t.Fatal(err)
			}
			key := "smoke-key"
			e := setup.Tiers[0].Engine(exe, model)
			e.Port = freePort(t)
			e.APIKeyFile = filepath.Join(dir, "engine.key")
			if err := os.WriteFile(e.APIKeyFile, []byte(key+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := e.Validate(); err != nil {
				t.Fatal(err)
			}
			c := Command{Path: e.Exe, Args: e.Args(), Env: append(e.Env(), "TEMP="+scratch, "TMP="+scratch, "CUDA_CACHE_PATH="+scratch),
				Sandbox: LlamaSandbox(e.Exe, "", []string{model, e.APIKeyFile}, scratch, e.Port)}
			var listed lockedWriter
			lctx, lcancel := context.WithTimeout(context.Background(), 2*time.Minute)
			lerr := Run(lctx, Command{Path: c.Path, Args: []string{"--list-devices"}, Env: c.Env, Sandbox: c.Sandbox}, &listed, &listed)
			lcancel()
			devices := listed.String() // Run waited for the listing's output to end
			t.Logf("--list-devices in the sandbox (%v):\n%s", lerr, devices)
			gpu := os.Getenv("AISATHOME_EXPECT_GPU") == "1"
			if gpu && (lerr != nil || !regexp.MustCompile(`(?m)^\s*CUDA0:`).MatchString(devices)) {
				t.Fatal("the engine lists no CUDA device in its sandbox: CUDA does not start at low integrity here")
			}
			s := serveCommand(t, e, c)
			if gpu {
				// The serving process itself put the model on the card, and answers from it.
				if out := s.out.String(); !strings.Contains(out, "CUDA0 model buffer size") {
					t.Fatalf("the sandboxed engine did not load the model onto CUDA0:\n%s", s.output())
				}
				body := `{"messages":[{"role":"user","content":"Name three rivers."}],"max_tokens":16,"temperature":0}`
				req, _ := http.NewRequest("POST", e.Upstream()+"/v1/chat/completions", strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+key)
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if resp.StatusCode != 200 {
					t.Fatalf("a chat answer from the GPU in the sandbox: %d", resp.StatusCode)
				}
			}
			for _, k := range []string{"", key} {
				req, _ := http.NewRequest("GET", e.Upstream()+"/v1/models", nil)
				if k != "" {
					req.Header.Set("Authorization", "Bearer "+k)
				}
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if want := map[bool]int{false: 401, true: 200}[k != ""]; resp.StatusCode != want {
					t.Errorf("models with key %q: %d, want %d", k, resp.StatusCode, want)
				}
			}
			if st := s.sup.Status(); st.State != StateRunning {
				t.Errorf("state %s", st.State)
			}
			stopEngine(t, s)
		})
	}

	// The thinking budget: with a budget of a few tokens, the budget message (passed as one
	// argument with spaces, parentheses and a semicolon) ends the model's thinking.
	t.Run("reasoning budget", func(t *testing.T) {
		e := setup.Tiers[0].Engine(exe, model)
		e.Port = freePort(t)
		e.ReasoningBudget = 8
		s := serveEngine(t, e)
		ans := chat(t, e.Upstream(), 48)
		if len(ans.Choices) != 1 || !strings.Contains(ans.Choices[0].Message.ReasoningContent, setup.ReasoningBudgetMessage) {
			t.Errorf("the budget message is not in the thinking: %+v", ans.Choices)
		}
		stopEngine(t, s)
	})
}

// freePort is a port free now that no listener on port 0 is handed before the test uses it (testkit).
func freePort(t *testing.T) int { return testkit.FreePort(t) }

type running struct {
	sup    *Supervisor
	cancel context.CancelFunc
	done   chan error
	out    *lockedWriter
}

// lockedWriter collects the engine's output while the test reads it.
type lockedWriter struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

// serveEngine runs e under a supervisor and waits for its /health.
func serveEngine(t *testing.T, e setup.EngineSettings) *running {
	t.Helper()
	if err := e.Validate(); err != nil {
		t.Fatal(err)
	}
	return serveCommand(t, e, Command{Path: e.Exe, Args: e.Args(), Env: e.Env()})
}

// serveCommand runs c, e's engine, under a supervisor and waits for its /health.
func serveCommand(t *testing.T, e setup.EngineSettings, c Command) *running {
	t.Helper()
	r := &running{out: &lockedWriter{}, done: make(chan error, 1)}
	r.sup = New(c, Options{Output: r.out})
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.done <- r.sup.Run(ctx) }()
	t.Cleanup(func() { stopEngine(t, r) })
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		if st := r.sup.Status(); st.State == StateRestarting {
			t.Fatalf("llama-server ended: %s\n%s", st.LastExit, r.output())
		}
		resp, err := http.Get(e.Upstream() + "/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return r
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("llama-server not healthy after 3 minutes:\n%s", r.output())
	return nil
}

// stopEngine stops the engine and checks the process is gone.
func stopEngine(t *testing.T, r *running) {
	t.Helper()
	if r.cancel == nil {
		return
	}
	pid := r.sup.Status().PID
	r.cancel()
	r.cancel = nil
	select {
	case <-r.done:
	case <-time.After(time.Minute):
		t.Fatal("the supervisor did not stop")
	}
	if pid != 0 && !processGone(pid, 30*time.Second) {
		t.Errorf("llama-server %d still runs after the stop", pid)
	}
	if t.Failed() {
		t.Logf("llama-server's output:\n%s", r.output())
	}
}

func (r *running) output() string {
	r.out.mu.Lock()
	defer r.out.mu.Unlock()
	s := r.out.b.String()
	if len(s) > 20000 {
		s = "...\n" + s[len(s)-20000:]
	}
	return s
}

type chatAnswer struct {
	Choices []struct {
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// chat asks for a greedy answer of up to maxTokens.
func chat(t *testing.T, base string, maxTokens int) chatAnswer {
	t.Helper()
	body := fmt.Sprintf(`{"messages":[{"role":"user","content":"Name three rivers."}],"max_tokens":%d,"temperature":0}`, maxTokens)
	resp, err := http.Post(base+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var a chatAnswer
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || json.Unmarshal(b, &a) != nil {
		t.Fatalf("chat: %d %.300s", resp.StatusCode, b)
	}
	return a
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("%s: %v", url, err)
	}
}
