// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lowRID is the Low integrity level's RID (SECURITY_MANDATORY_LOW_RID, winnt.h).
const lowRID = 0x1000

// sandboxReport is what the "sandboxed" helper finds out about itself, as one JSON line.
type sandboxReport struct {
	Integrity    uint32 // the RID of its token's integrity level (0x1000 is Low)
	WriteOutside string // the error creating a file in the folder it was not given ("" = it could)
	WriteScratch string // the same in its scratch folder
	ReadOutside  string // the error reading a file the test left outside ("" = it could)
	ReadHidden   string // the same for a file in Sandbox.Hide
	Spawn        string // the error starting a program ("" = it could)
	Port         int    // the 127.0.0.1 port it listens on
}

func init() {
	// sandboxed <outside folder>|<scratch folder>: report, listen on 127.0.0.1, answer one
	// connection with "ok", end.
	extraModes["sandboxed"] = func(arg string) {
		outside, scratch, _ := strings.Cut(arg, "|")
		var r sandboxReport
		r.Integrity, _ = ownIntegrity()
		r.WriteOutside = errText(os.WriteFile(filepath.Join(outside, "written"), []byte("x"), 0o644))
		r.WriteScratch = errText(os.WriteFile(filepath.Join(scratch, "written"), []byte("x"), 0o644))
		_, err := os.ReadFile(filepath.Join(outside, "secret"))
		r.ReadOutside = errText(err)
		_, err = os.ReadFile(filepath.Join(outside, "init_data.xml"))
		r.ReadHidden = errText(err)
		exe, _ := os.Executable()
		c := exec.Command(exe, "-test.run=^$")
		c.Env = []string{"ENGINE_TEST_MODE=crash", "ENGINE_TEST_ARG=" + filepath.Join(scratch, "spawned")}
		r.Spawn = errText(c.Run())
		if strings.Contains(r.Spawn, "exit status 3") {
			r.Spawn = "" // it ran
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			r.Port = l.Addr().(*net.TCPAddr).Port
		}
		b, _ := json.Marshal(r)
		fmt.Println(string(b))
		if l == nil {
			return
		}
		l.(*net.TCPListener).SetDeadline(time.Now().Add(30 * time.Second))
		if conn, err := l.Accept(); err == nil {
			conn.Write([]byte("ok\n"))
			conn.Close()
		}
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// ownIntegrity is the RID of the process token's integrity level.
func ownIntegrity() (uint32, error) {
	tok := windows.GetCurrentProcessToken()
	var n uint32
	windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, nil, 0, &n)
	buf := make([]byte, n)
	if err := windows.GetTokenInformation(tok, windows.TokenIntegrityLevel, &buf[0], n, &n); err != nil {
		return 0, err
	}
	tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
	sid := tml.Label.Sid
	return sid.SubAuthority(uint32(sid.SubAuthorityCount()) - 1), nil
}

// A sandboxed engine runs at low integrity: it can write only in its scratch folder, starts no
// program, cannot read the files in Sandbox.Hide, and still listens on 127.0.0.1 for the agent.
// It can read the rest of the folder it was not given (low integrity does not stop reads;
// boinc/docs/windows.md says so).
func TestSandboxWindows(t *testing.T) {
	outside, scratch := t.TempDir(), filepath.Join(t.TempDir(), "engine-tmp")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	hidden := filepath.Join(outside, "init_data.xml")
	for _, f := range []string{filepath.Join(outside, "secret"), hidden} {
		if err := os.WriteFile(f, []byte("s"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := helper("sandboxed", outside+"|"+scratch)
	c.Sandbox = LlamaSandbox(c.Path, "", nil, scratch, 0)
	c.Sandbox.Hide = []string{hidden}
	var stdout, stderr lockedBuffer
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c, &stdout, &stderr) }()

	var r sandboxReport
	deadline := time.Now().Add(30 * time.Second)
	for {
		if line, ok := stdout.firstLine(); ok {
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatalf("report %q: %v", line, err)
			}
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the sandboxed helper ended without a report: %v\n%s", err, stderr.String())
		case <-time.After(20 * time.Millisecond): //nolint:forbidigo // polls the helper; the deadline below is the budget
		}
		if time.Now().After(deadline) {
			t.Fatalf("no report\n%s", stderr.String())
		}
	}
	t.Logf("report: %+v", r)
	if r.Integrity != lowRID {
		t.Errorf("integrity RID %#x, want Low (%#x)", r.Integrity, lowRID)
	}
	if r.WriteOutside == "" {
		t.Error("it wrote a file outside its scratch folder")
	}
	if r.WriteScratch != "" {
		t.Errorf("it could not write in its scratch folder: %s", r.WriteScratch)
	}
	if r.ReadOutside != "" {
		t.Logf("reading outside: %s (the README says low integrity does not stop reads)", r.ReadOutside)
	}
	if r.ReadHidden == "" {
		t.Error("it read a file in Sandbox.Hide")
	}
	if b, err := os.ReadFile(hidden); err != nil || string(b) != "s" {
		t.Errorf("the agent cannot read the hidden file any more: %q %v", b, err)
	}
	if r.Spawn == "" {
		t.Error("it started a program")
	}
	if _, err := os.Stat(filepath.Join(scratch, "spawned")); err == nil {
		t.Error("the program it started ran")
	}
	if r.Port == 0 {
		t.Fatal("it could not listen on 127.0.0.1")
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", r.Port), 10*time.Second)
	if err != nil {
		t.Fatalf("the agent cannot reach the sandboxed engine's port: %v", err)
	}
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	conn.Close()
	if line != "ok\n" {
		t.Errorf("answer %q, want ok", line)
	}
	if err := <-done; err != nil {
		t.Errorf("the helper: %v\n%s", err, stderr.String())
	}
}

// A sandbox whose folder cannot be labelled fails closed: the engine does not start.
func TestSandboxWindowsFailsClosed(t *testing.T) {
	c := helper("crash", filepath.Join(t.TempDir(), "ran"))
	c.Sandbox = LlamaSandbox(c.Path, "", nil, filepath.Join(t.TempDir(), "missing"), 0)
	err := Run(context.Background(), c, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "engine sandbox") {
		t.Fatalf("Run: %v, want an engine sandbox error", err)
	}
	if _, serr := os.Stat(strings.TrimPrefix(c.Env[1], "ENGINE_TEST_ARG=")); serr == nil {
		t.Error("the engine ran")
	}
}

// lockedBuffer is a bytes.Buffer safe for the copying goroutine and the test.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func (b *lockedBuffer) firstLine() (string, bool) {
	line, _, ok := strings.Cut(b.String(), "\n")
	return strings.TrimSpace(line), ok
}
