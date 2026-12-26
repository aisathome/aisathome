//go:build !windows

// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/protocol"
)

// The pilot as BOINC's wrapper runs it, from boinc/job.xml and the work unit's command line in
// boinc/docs/files.md: in a slot folder whose files are BOINC soft links into the project folder,
// with only job.xml's environment, and with the engine unpacked from the bundle (a llama-server
// script that runs this test binary as a fake). The slot also holds init_data.xml with the
// volunteer's account key. The pilot connects, serves a request that never ends, and on SIGTERM
// leaves with "pilot: sigterm" and exits 0 within the wrapper's 10 s, taking the engine with it.
// The account key appears nowhere it could leave the machine: the gateway's frames and headers,
// the wrapper's and the pilot's log (stderr, which BOINC uploads and shows on the result page) or
// the output file; the credential appears only in the Authorization header, and its physical
// file name (its download URL) nowhere.
func TestPilotProcessSigterm(t *testing.T) {
	const key = "fedcba9876543210fedcba9876543210"
	const cred = "pc-00000000cafe.pilotsecretvalue012345678901234567890123456"
	const credPhys = "pc-p-test-20261117-0123456789abcdef0123456789abcdef"
	base, fake := t.TempDir(), t.TempDir()
	slot := filepath.Join(base, "slots", "0")
	projectDir := filepath.Join(base, "projects", "example.org_aisathome")
	os.MkdirAll(slot, 0o755)
	os.MkdirAll(projectDir, 0o755)
	bundle := "aisathome-node-bundle-linux-amd64_0123456789ab.tar.xz"
	// The fake engine is this test binary, inside the bundle: the engine's sandbox lets it run only
	// what is there (and the system's programs). Serving, it may write only in its scratch folder
	// (TMPDIR), so it keeps its records there; the card's listing runs outside the sandbox.
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	writeBundle(t, filepath.Join(projectDir, bundle), "#!/bin/sh\nd=\"$TMPDIR\"; [ \"$1\" = --list-devices ] && d='"+fake+"'\n"+
		"FAKE_LLAMA_SERVER=\"$d\" exec \"${0%/*}/../lib/fake-llama-server\" \"$@\"\n", map[string][]byte{"fake-llama-server": self})
	scratch := filepath.Join(slot, "engine-tmp")
	for logical, phys := range map[string]string{"model.gguf": "js_0123456789abcdef", "credential": credPhys,
		"engine.tar.xz": bundle, "summary.json": "p-test-20261117_0_r0_0"} {
		os.WriteFile(filepath.Join(slot, logical), []byte("<soft_link>../../projects/example.org_aisathome/"+phys+"</soft_link>\n"), 0o644)
	}
	for name, content := range map[string]string{
		filepath.Join(slot, "init_data.xml"):             "<app_init_data>\n<authenticator>" + key + "</authenticator>\n</app_init_data>\n",
		filepath.Join(projectDir, credPhys):              cred + "\n",
		filepath.Join(projectDir, "js_0123456789abcdef"): "GGUF",
	} {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	var wire bytes.Buffer
	reason := ""
	streaming := make(chan struct{})
	var once sync.Once
	closed := make(chan struct{})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		for k, v := range r.Header {
			wire.WriteString(k + ": " + strings.Join(v, ",") + "\n")
		}
		mu.Unlock()
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		ctx := r.Context()
		if _, b, err := c.Read(ctx); err != nil {
			return
		} else {
			mu.Lock()
			wire.Write(b)
			mu.Unlock()
		}
		send := func(m protocol.Msg) { b, _ := json.Marshal(m); c.Write(ctx, websocket.MessageText, b) }
		send(protocol.Msg{Type: protocol.TypeWelcome, GatewayID: "gw", ProtocolVersion: protocol.Version})
		go func() {
			time.Sleep(500 * time.Millisecond) // the node waits for a healthy engine first
			send(protocol.Msg{Type: protocol.TypeRequest, ReqID: "r1",
				Body: json.RawMessage(`{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)})
		}()
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				var ce websocket.CloseError
				mu.Lock()
				if errors.As(err, &ce) {
					reason = ce.Reason
				}
				mu.Unlock()
				close(closed)
				return
			}
			mu.Lock()
			wire.Write(b)
			mu.Unlock()
			if bytes.Contains(b, []byte(`"type":"chunk"`)) {
				once.Do(func() { close(streaming) })
			}
		}
	}))
	defer gw.Close()

	gateway := "ws" + strings.TrimPrefix(gw.URL, "http") + "/v1/node/connect"
	wuArgs := strings.Fields(wuCommandLine(t, ""))
	child, err := wrapperChildArgs(wuArgs)
	if err != nil {
		t.Fatalf("the wrapper refuses the documented work-unit command line %q: %v", wuArgs, err)
	}
	logged, args, env := taskCommand(t, child, gateway, projectDir, func(name string) string { return boincResolve(slot, name) })
	if !strings.Contains(logged, "--gateway "+gateway+" ") {
		t.Fatalf("the test's gateway is not in the task's command line: %s", logged)
	}
	if strings.Contains(logged, credPhys) {
		t.Errorf("the wrapper's log line names the credential's physical file: %s", logged)
	}
	var stderr syncBuffer // read on a timeout while the pilot still writes to it
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = slot
	cmd.Env = append(env, "AISATHOME_TEST_PILOT=1", "FAKE_LLAMA_SLOT="+slot)
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	select {
	case <-streaming:
	case <-testkit.After(30 * time.Second):
		t.Fatalf("no streamed answer reached the gateway; pilot log:\n%s", stderr.String())
	}
	enginePID, _ := strconv.Atoi(readFile(t, filepath.Join(scratch, "pid")))
	// BOINC's paths are relative to the task folder, and the engine runs in its own folder: it
	// must get the model as an absolute path.
	if _, err := os.Stat(filepath.Join(projectDir, "engine", strings.TrimSuffix(bundle, ".tar.xz"),
		"aisathome-node-bundle-linux-amd64", "bin", "llama-server")); err != nil {
		t.Errorf("the engine was not unpacked into the project folder: %v", err)
	}
	// The card was read as the engine sees it: the GPU the client assigned (job.xml), the bundle's libraries.
	if env := readFile(t, filepath.Join(fake, "list-devices-env")); !strings.Contains(env, "CUDA_VISIBLE_DEVICES=0\n") ||
		!strings.Contains(env, "LD_LIBRARY_PATH="+filepath.Join(projectDir, "engine")) {
		t.Errorf("--list-devices ran with %q", env)
	}
	if _, err := os.Stat(filepath.Join(projectDir, "engine", "speed-checks.json")); err != nil {
		t.Errorf("the passed speed test was not remembered in the project folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, "engine", "model-checks.json")); err != nil {
		t.Errorf("the model file's check was not remembered in the project folder: %v", err)
	}
	model := filepath.Join(projectDir, "js_0123456789abcdef")
	engineArgs := strings.Split(readFile(t, filepath.Join(scratch, "args")), "\n")
	if i := slices.Index(engineArgs, "-m"); i < 0 || i+1 >= len(engineArgs) || engineArgs[i+1] != model {
		t.Errorf("engine arguments %q: want -m %s", engineArgs, model)
	}
	// The engine's API key: a file of the pilot's own in the task's folder, readable by its owner
	// only; every request to the engine but /health carried it (the fake refuses others).
	keyFile := filepath.Join(slot, "engine.key")
	if i := slices.Index(engineArgs, "--api-key-file"); i < 0 || i+1 >= len(engineArgs) || engineArgs[i+1] != keyFile {
		t.Errorf("engine arguments %q: want --api-key-file %s", engineArgs, keyFile)
	}
	if m := readFile(t, filepath.Join(scratch, "key-mode")); m != "-rw-------" {
		t.Errorf("key file mode %s", m)
	}
	engineKey := strings.TrimSpace(readFile(t, keyFile))
	if b, err := os.ReadFile(filepath.Join(scratch, "refused")); err == nil {
		t.Errorf("requests to the engine without its key: %s", b)
	}
	// The engine runs in its sandbox: no_new_privs, and with Landlock it cannot read the task's
	// folder (the fake tried init_data.xml, which holds the volunteer's account key).
	if status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", enginePID)); err != nil || !strings.Contains(string(status), "NoNewPrivs:\t1") {
		t.Errorf("the engine runs without no_new_privs: %v", err)
	}
	if landlocked() && readFile(t, filepath.Join(scratch, "read-slot")) != "EACCES" {
		t.Errorf("the engine read the task's folder: %s", readFile(t, filepath.Join(scratch, "read-slot")))
	}

	start := time.Now()
	cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("exit: %v (want 0); log:\n%s", err, stderr.String())
		}
	case <-testkit.After(10 * time.Second):
		t.Fatalf("still running 10 s after SIGTERM (the wrapper would kill it); log:\n%s", stderr.String())
	}
	t.Logf("stop took %s", time.Since(start))
	if log := stderr.String(); !strings.Contains(log, "chosen_by=card") || !strings.Contains(log, "tps=40") ||
		!strings.Contains(log, `msg="model file checked"`) {
		t.Errorf("no tier or speed test in the log:\n%s", log)
	}
	if took := time.Since(start); took > 9*time.Second {
		t.Errorf("stop took %s", took)
	}
	select {
	case <-closed:
	case <-testkit.After(5 * time.Second):
		t.Fatal("the gateway connection did not end")
	}
	mu.Lock()
	gotReason, gotWire := reason, wire.String()
	mu.Unlock()
	if gotReason != "pilot: sigterm" {
		t.Errorf("close reason %q, want %q", gotReason, "pilot: sigterm")
	}
	if enginePID > 0 {
		if err := syscall.Kill(enginePID, 0); err == nil {
			t.Errorf("the engine (pid %d) outlived the pilot", enginePID)
			syscall.Kill(enginePID, syscall.SIGKILL)
		}
	}

	if strings.Contains(readFile(t, filepath.Join(slot, "engine.log")), "fake llama-server: refused") {
		t.Errorf("requests to the engine without its key:\n%s", readFile(t, filepath.Join(slot, "engine.log")))
	}
	if _, err := os.Stat(keyFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the engine's key file outlived the pilot: %v", err)
	}
	summary := readFile(t, filepath.Join(projectDir, "p-test-20261117_0_r0_0"))
	if !strings.Contains(summary, `"reason":"sigterm"`) {
		t.Errorf("summary %s", summary)
	}
	for what, s := range map[string]string{"gateway": gotWire, "log": logged + "\n" + stderr.String(), "summary": summary} {
		if strings.Contains(s, key) {
			t.Errorf("the account key appears in the %s", what)
		}
		if what != "gateway" && (strings.Contains(s, "pilotsecretvalue") || strings.Contains(s, credPhys)) {
			t.Errorf("the credential or its file name appears in the %s", what)
		}
		if len(engineKey) != 64 || strings.Contains(s, engineKey) {
			t.Errorf("the engine's key %q appears in the %s", engineKey, what)
		}
	}
	if !strings.Contains(gotWire, "Authorization: Bearer "+cred) {
		t.Error("the pilot did not authenticate with its credential")
	}
	if !strings.Contains(readFile(t, filepath.Join(slot, "engine.log")), "fake llama-server") {
		t.Error("the engine's output did not go to engine.log")
	}
}

// Wrong use stops before anything starts.
func TestPilotUsage(t *testing.T) {
	var out bytes.Buffer
	if code := runPilot([]string{"--nope"}, &out); code != 2 {
		t.Errorf("unknown flag: %d", code)
	}
	if code := runPilot([]string{"--gateway", "wss://x/v1/node/connect", "extra"}, &out); code != 2 {
		t.Errorf("extra argument: %d", code)
	}
	dir := t.TempDir()
	if code := runPilot([]string{"--gateway", "wss://x/v1/node/connect", "--credential-file", filepath.Join(dir, "none"),
		"--engine-log", ""}, &out); code != 1 {
		t.Errorf("missing credential: %d", code)
	}
	if code := runPilot([]string{"--gateway", "wss://x/v1/node/connect", "--min-tps", "-1"}, &out); code != 2 {
		t.Errorf("negative speed floor: %d", code)
	}
	if code := runPilot([]string{"--gateway", "wss://x/v1/node/connect", "--cache-ram", "-2"}, &out); code != 2 {
		t.Errorf("negative prompt cache: %d", code)
	}
	// BOINC's client kills a task 60 s after asking it to quit: a stop budget past that is refused.
	for _, b := range []string{"1s", "55s"} {
		if code := runPilot([]string{"--gateway", "wss://x/v1/node/connect", "--stop-budget", b}, &out); code != 2 {
			t.Errorf("--stop-budget %s: %d", b, code)
		}
	}
	// --project-dir-of-model takes the folder from --model (job-windows.xml): it needs one, and
	// not a --project-dir as well.
	for _, a := range [][]string{{"--project-dir-of-model"}, {"--project-dir-of-model", "--model", "m", "--project-dir", dir}} {
		out.Reset()
		if code := runPilot(append([]string{"--gateway", "wss://x/v1/node/connect"}, a...), &out); code != 2 ||
			!strings.Contains(out.String(), "--project-dir-of-model needs") {
			t.Errorf("%q: %d %s", a, code, out.String())
		}
	}
}

// A work unit's arguments (after job.xml's --work-unit) may set only the tier and the prompt
// cache. Anything that would point the pilot at another gateway, or the engine, the model, the
// bundle or another file elsewhere, or any other option, is refused before anything starts (exit 2,
// nothing written). A --gateway that repeats job.xml's own changes nothing and passes (work units
// made before the bridge stopped sending it).
func TestPilotWorkUnitArguments(t *testing.T) {
	dir := t.TempDir()
	const gw = "wss://x/v1/node/connect"
	job := []string{"--gateway", gw, "--project-dir", dir, "--model", filepath.Join(dir, "model.gguf"),
		"--credential-file", filepath.Join(dir, "none"), "--summary", filepath.Join(dir, "summary.json"),
		"--engine-archive", filepath.Join(dir, "engine.tar.xz"), "--engine-dir", filepath.Join(dir, "engine"),
		"--engine-log", "", "--tier", "auto", "--work-unit"}
	for _, wu := range [][]string{
		{"--gateway", "wss://evil.example/v1/node/connect"},
		{"--gateway=ws://127.0.0.1:1/v1/node/connect"},
		{"--gateway", gw, "--gateway", "wss://evil.example/v1/node/connect"},
		{"--gateway", ""},
		{"--llama-server", "/bin/sh"},
		{"-llama-server=/bin/sh"},
		{"--engine-archive", "/tmp/other.tar.xz"},
		{"--engine-dir", "/tmp/elsewhere"},
		{"--model", "/tmp/other.gguf"},
		{"--model=/tmp/other.gguf"},
		{"--credential-file", "/etc/passwd"},
		{"--project-dir", "/"},
		{"--summary", "/tmp/out.json"},
		{"--engine-log", "/home/someone/.bashrc"},
		{"--checkpoint", "/tmp/c"},
		{"--fraction-done", "/tmp/f"},
		{"--boinc-dir", "/tmp"},
		{"--min-tps", "0"},
		{"--max-serve", "100h"},
		{"--stop-budget", "40s"},
		{"--work-unit", "--model", "/tmp/other.gguf"},
		{"extra"},
		{"--help"},
	} {
		var out bytes.Buffer
		args := append(append([]string{}, job...), wu...)
		if code := runPilot(args, &out); code != 2 {
			t.Errorf("work unit %q: exit %d, want 2 (refused)", wu, code)
		}
		if !strings.Contains(out.String(), "the work unit's command line may set only --tier, --cache-ram") {
			t.Errorf("work unit %q: %s", wu, out.String())
		}
		if _, err := os.Stat(filepath.Join(dir, "summary.json")); err == nil {
			t.Fatalf("work unit %q: the pilot started", wu)
		}
	}
	// What a work unit may set gets past the parsing: the pilot then stops at the missing
	// credential (exit 1). The same flags before the mark are job.xml's own.
	for _, wu := range [][]string{
		nil,
		{"--tier", "standard"},
		{"-tier=big", "--cache-ram", "4096"},
		{"--gateway", gw, "--tier", "big"},
		{"--gateway=" + gw},
	} {
		var out bytes.Buffer
		if code := runPilot(append(append([]string{}, job...), wu...), &out); code != 1 {
			t.Errorf("work unit %q: exit %d, want 1 (no credential); %s", wu, code, out.String())
		}
	}
	var out bytes.Buffer
	if code := runPilot([]string{"--gateway", gw, "--project-dir", dir, "--work-unit", "--cache-ram", "-2"}, &out); code != 2 {
		t.Errorf("a work unit's --cache-ram is checked as job.xml's: exit %d", code)
	}
	// Under BOINC (the mark) job.xml must name the project folder, the only place a credential's
	// link may lead.
	out.Reset()
	if code := runPilot([]string{"--gateway", gw, "--work-unit"}, &out); code != 2 || !strings.Contains(out.String(), "--project-dir") {
		t.Errorf("no --project-dir before the mark: exit %d; %s", code, out.String())
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return string(b)
}
