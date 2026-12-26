// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/aisathome/aisathome/node/setup"
)

// unixProbe is what the "unixprobe" helper finds: whether it could connect to the engine's socket,
// bind that path, or make a socket of its own beside it ("" = it could; else the error).
type unixProbe struct {
	User, Dial, BindSame, BindBeside string
}

func init() {
	// unixprobe <socket>|<result file>: try the engine's socket as whoever runs this, and write
	// what happened into the result file.
	extraModes["unixprobe"] = func(arg string) {
		sock, out, _ := strings.Cut(arg, "|")
		var r unixProbe
		if u, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil {
			r.User = u.User.Sid.String()
		}
		if c, err := net.DialTimeout("unix", sock, 5*time.Second); err == nil {
			c.Close()
		} else {
			r.Dial = err.Error()
		}
		r.BindSame = listenUnix(sock)
		r.BindBeside = listenUnix(filepath.Join(filepath.Dir(sock), "other.sock"))
		b, _ := json.Marshal(r)
		os.WriteFile(out, b, 0o644)
	}
}

func listenUnix(path string) string {
	l, err := net.Listen("unix", path)
	if err != nil {
		return err.Error()
	}
	l.Close()
	return ""
}

// sandboxedSmoke is the pilot's engine as it runs it on Windows: in its sandbox (low integrity, a
// job of one process, sandbox_windows.go), listening on a Unix socket in its scratch folder (the
// only folder it may write, kept to its owner), with its API key file and model outside it. It
// lists the devices there, loads the model, reads the key and serves over the socket; no TCP port
// is open in it. With AISATHOME_OTHER_USER and AISATHOME_OTHER_PASSWORD (CI makes such an account),
// a process of that account can neither connect to the socket nor bind its path nor make a socket
// beside it, while one of this account can connect.
//
// On a Windows GPU host (the check before a Windows app version ships, boinc/docs/windows.md), with
// AISATHOME_EXPECT_GPU=1 and CUDA_VISIBLE_DEVICES=0, the engine must list the card in the sandbox,
// load the model onto it and answer: CUDA starts at low integrity on that driver.
func sandboxedSmoke(t *testing.T, exe, model string) {
	dir := shareableDir(t)
	scratch := filepath.Join(dir, "engine-tmp")
	if err := os.Mkdir(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	key := "smoke-key"
	e := setup.Tiers[0].Engine(exe, model)
	e.Port = 1 // llama-server wants one; with a socket it opens none
	e.Socket = filepath.Join(scratch, "engine.sock")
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
	client := e.Client()
	for _, k := range []string{"", key} {
		req, _ := http.NewRequest("GET", e.Upstream()+"/v1/models", nil)
		if k != "" {
			req.Header.Set("Authorization", "Bearer "+k)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if want := map[bool]int{false: 401, true: 200}[k != ""]; resp.StatusCode != want {
			t.Errorf("models over the socket with key %q: %d, want %d", k, resp.StatusCode, want)
		}
	}
	// A chat answer over the socket, with the key.
	body := `{"messages":[{"role":"user","content":"Name three rivers."}],"max_tokens":8,"temperature":0}`
	req, _ := http.NewRequest("POST", e.Upstream()+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"choices"`) {
		t.Errorf("a chat answer over the socket: %d %.300s", resp.StatusCode, b)
	}
	if gpu && !strings.Contains(s.out.String(), "CUDA0 model buffer size") {
		t.Fatalf("the sandboxed engine did not load the model onto CUDA0:\n%s", s.output())
	}
	st := s.sup.Status()
	if st.State != StateRunning || st.PID == 0 {
		t.Fatalf("state %s, pid %d", st.State, st.PID)
	}
	// No TCP port is open in the engine.
	if ports := tcpListeners(t, st.PID); len(ports) > 0 {
		t.Errorf("the engine listens on TCP %v; it must listen only on its socket", ports)
	}
	// The scratch folder (and so the socket) is kept to this account.
	if sd, err := windows.GetNamedSecurityInfo(scratch, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION); err != nil {
		t.Error(err)
	} else if sddl := sd.String(); !strings.HasPrefix(sddl, "D:P") || strings.Count(sddl, "(") != 1 {
		t.Errorf("scratch folder DACL %s: want one entry, protected", sddl)
	}
	// This account (at Medium, as the pilot) can connect; another account cannot, nor take the path.
	mine := runProbe(t, dir, e.Socket, "", "")
	if mine.Dial != "" {
		t.Fatalf("this account cannot connect to the engine's socket: %s", mine.Dial)
	}
	if user, pass := os.Getenv("AISATHOME_OTHER_USER"), os.Getenv("AISATHOME_OTHER_PASSWORD"); user != "" && pass != "" {
		other := runProbe(t, dir, e.Socket, user, pass)
		t.Logf("another account (%s): %+v", user, other)
		if other.User == "" || other.User == mine.User {
			t.Fatalf("the probe did not run as another account: %+v", other)
		}
		if other.Dial == "" {
			t.Error("another account connected to the engine's socket")
		}
		if other.BindSame == "" {
			t.Error("another account bound the engine's socket path")
		}
		if other.BindBeside == "" {
			t.Error("another account made a socket in the engine's scratch folder")
		}
	} else {
		t.Log("AISATHOME_OTHER_USER not set: the other-account check did not run")
	}
	// The socket still serves after the probes.
	if r, err := client.Get(e.Upstream() + "/health"); err != nil || r.StatusCode != 200 {
		t.Errorf("health after the probes: %v", err)
	} else {
		r.Body.Close()
	}
	stopEngine(t, s)
}

// shareableDir is a new folder that every account may use (Everyone: full access): what keeps
// another account out of the scratch folder below it is then the sandbox's own DACL, not where
// the test happens to run. It is under %ProgramData%, removed at the end.
func shareableDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.Getenv("ProgramData"), "aisathome-engine-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, _ := sd.DACL()
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
	return dir
}

// runProbe runs the unixprobe helper against sock, as this account (user "") or as user, from a
// copy of the test binary in dir (which every account may read), and returns what it found.
func runProbe(t *testing.T, dir, sock, user, pass string) unixProbe {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	probeExe := filepath.Join(dir, "probe.exe")
	if _, err := os.Stat(probeExe); err != nil {
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(probeExe, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(dir, "probe-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".json")
	env := []string{"ENGINE_TEST_MODE=unixprobe", "ENGINE_TEST_ARG=" + sock + "|" + out,
		"SystemRoot=" + os.Getenv("SystemRoot")}
	if user == "" {
		c := exec.Command(probeExe, "-test.run=^$")
		c.Env = env
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("probe: %v\n%s", err, b)
		}
	} else if err := runAs(user, pass, probeExe, dir, env); err != nil {
		t.Fatalf("probe as %s: %v", user, err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("probe wrote nothing: %v", err)
	}
	var r unixProbe
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

var procCreateProcessWithLogonW = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateProcessWithLogonW")

// runAs runs exe -test.run=^$ as user (a local account) with env, through CreateProcessWithLogonW
// (the Secondary Logon service; no privilege needed), and waits for it.
func runAs(user, pass, exe, dir string, env []string) error {
	u, _ := windows.UTF16PtrFromString(user)
	dom, _ := windows.UTF16PtrFromString(".")
	p, _ := windows.UTF16PtrFromString(pass)
	cmd, _ := windows.UTF16PtrFromString(syscall.EscapeArg(exe) + " -test.run=^$")
	cwd, _ := windows.UTF16PtrFromString(dir)
	var block []uint16
	for _, kv := range env {
		w, _ := windows.UTF16FromString(kv)
		block = append(block, w...)
	}
	block = append(block, 0)
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	const logonWithProfile, createUnicodeEnvironment, createNoWindow = 1, 0x400, 0x08000000
	r, _, err := procCreateProcessWithLogonW.Call(uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(dom)), uintptr(unsafe.Pointer(p)),
		logonWithProfile, 0, uintptr(unsafe.Pointer(cmd)), createUnicodeEnvironment|createNoWindow,
		uintptr(unsafe.Pointer(&block[0])), uintptr(unsafe.Pointer(cwd)), uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if r == 0 {
		return fmt.Errorf("CreateProcessWithLogonW: %w", err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	if ev, err := windows.WaitForSingleObject(pi.Process, 60_000); err != nil || ev != windows.WAIT_OBJECT_0 {
		windows.TerminateProcess(pi.Process, 1)
		return fmt.Errorf("the probe did not end within a minute (%v)", err)
	}
	var code uint32
	windows.GetExitCodeProcess(pi.Process, &code)
	if code != 0 {
		return fmt.Errorf("the probe exited with %d", code)
	}
	return nil
}

// tcpListeners is the TCP ports (IPv4 and IPv6) the process pid listens on, from netstat.
func tcpListeners(t *testing.T, pid int) []string {
	t.Helper()
	out, err := exec.Command("netstat", "-ano").Output()
	if err != nil {
		t.Fatalf("netstat: %v", err)
	}
	var ports []string
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 5 && f[0] == "TCP" && f[3] == "LISTENING" && f[4] == strconv.Itoa(pid) {
			ports = append(ports, f[1])
		}
	}
	return ports
}
