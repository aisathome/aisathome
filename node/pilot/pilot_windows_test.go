// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/aisathome/aisathome/internal/testkit"
	"github.com/aisathome/aisathome/protocol"
)

// The test binary stands in for the pilot as BOINC's wrapper starts it, with PILOT_WIN_HELPER set:
//
//	env <prepare>     with only the wrapper's variables: (after PrepareEnv when prepare is "1")
//	                  open a socket on 127.0.0.1, connect to it and look up localhost; print "ok"
//	                  or the error
//	parent <file>     start "child <file>", then wait to be killed
//	child <file>      watch the parent with defaultParent: write its pid into file, then "gone"
//	                  once it has ended
func init() {
	mode, arg, _ := strings.Cut(os.Getenv("PILOT_WIN_HELPER"), " ")
	switch mode {
	case "":
		return
	case "env":
		if arg == "1" {
			PrepareEnv()
		}
		fmt.Println(socketCheck())
	case "parent":
		exe, _ := os.Executable()
		c := exec.Command(exe, "-test.run=^$")
		c.Env = append(os.Environ(), "PILOT_WIN_HELPER=child "+arg)
		if err := c.Start(); err != nil {
			os.Exit(1)
		}
		c.Wait() // until the test kills this process (the child ends within a minute anyway)
	case "child":
		parent := defaultParent()
		tick := time.NewTicker(20 * time.Millisecond)
		// publish replaces arg's content; the test may be reading arg at that moment, and Windows
		// then refuses the replacement (a sharing violation): try again for a while.
		publish := func(s string) {
			os.WriteFile(arg+".tmp", []byte(s), 0o644)
			for end := time.Now().Add(10 * time.Second); os.Rename(arg+".tmp", arg) != nil && time.Now().Before(end); <-tick.C {
			}
		}
		publish(fmt.Sprint(parent()))
		for end := time.Now().Add(time.Minute); time.Now().Before(end); <-tick.C {
			if parent() == 0 {
				publish("gone")
				break
			}
		}
	}
	os.Exit(0)
}

// socketCheck is what the pilot needs of the network stack: a listener on 127.0.0.1 (its engine's
// port), a connection to it, and a name lookup (the gateway's).
func socketCheck() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "listen: " + err.Error()
	}
	defer l.Close()
	c, err := net.DialTimeout("tcp", l.Addr().String(), 5*time.Second)
	if err != nil {
		return "dial: " + err.Error()
	}
	c.Close()
	if _, err := net.DefaultResolver.LookupHost(context.Background(), "localhost"); err != nil {
		return "lookup: " + err.Error()
	}
	return "ok"
}

// helperOut runs the test binary in a helper mode with exactly env, as the wrapper would, and
// returns its first line of output. It uses os.StartProcess: os/exec would add SYSTEMROOT.
func helperOut(t *testing.T, mode string, env []string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p, err := os.StartProcess(exe, []string{exe, "-test.run=^$"}, &os.ProcAttr{
		Env: append(env, "PILOT_WIN_HELPER="+mode), Files: []*os.File{nil, w, w}})
	w.Close()
	if err != nil {
		r.Close()
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(r).ReadString('\n')
	r.Close()
	p.Wait()
	return strings.TrimSpace(line)
}

// The wrapper starts the pilot with job.xml's <setenv> entries alone, so no SystemRoot. After
// PrepareEnv the pilot can listen, connect and look names up. (Without it, sockets may fail with
// WSAEPROVIDERFAILEDINIT; the log says what this Windows does.)
func TestPrepareEnvWrapperEnvironment(t *testing.T) {
	wrapperEnv := []string{"CUDA_VISIBLE_DEVICES=0"}
	t.Logf("without PrepareEnv: %s", helperOut(t, "env 0", wrapperEnv))
	if got := helperOut(t, "env 1", wrapperEnv); got != "ok" {
		t.Errorf("with PrepareEnv: %s", got)
	}
	// It sets only what is missing.
	t.Setenv("SystemRoot", `C:\Elsewhere`)
	if set := PrepareEnv(); strings.Contains(strings.Join(set, " "), "SystemRoot") || os.Getenv("SystemRoot") != `C:\Elsewhere` {
		t.Errorf("PrepareEnv replaced SystemRoot: %v", set)
	}
}

// Windows does not give an orphan a new parent; defaultParent tells the wrapper's end by a handle.
func TestDefaultParentWindows(t *testing.T) {
	file := filepath.Join(t.TempDir(), "child")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := exec.Command(exe, "-test.run=^$")
	p.Env = append(os.Environ(), "PILOT_WIN_HELPER=parent "+file)
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer p.Process.Kill()
	read := func(want func(string) bool) string {
		var got string
		ok := testkit.Within(30*time.Second, 20*time.Millisecond, func() bool {
			b, err := os.ReadFile(file)
			got = string(b)
			return err == nil && want(got)
		})
		if !ok {
			t.Fatalf("child wrote %q", got)
		}
		return got
	}
	if got := read(func(s string) bool { return s != "" }); got != fmt.Sprint(p.Process.Pid) {
		t.Fatalf("parent pid %s, want %d", got, p.Process.Pid)
	}
	p.Process.Kill()
	p.Wait()
	read(func(s string) bool { return s == "gone" })
}

// On Windows the engine's key file has one entry in its DACL, protected from inheritance: its
// owner's.
func TestEngineKeyOwnerOnly(t *testing.T) {
	p, err := writeEngineKey(t.TempDir(), "k")
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// The SDDL may name the user by an alias (LA for the built-in Administrator): compare SIDs.
	sddl := sd.String()
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if !strings.HasPrefix(sddl, "D:P") || acl.AceCount != 1 || windows.GetAce(acl, 0, &ace) != nil ||
		!(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(u.User.Sid) {
		t.Errorf("key file DACL %s, want only %s, protected", sddl, u.User.Sid)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "k\n" {
		t.Errorf("key file %q %v", b, err)
	}
}

// The Windows engine bundle: bin/llama-server.exe with its DLLs beside it, no lib/ folder. A
// Linux bundle is refused here.
func TestUnpackWindowsBundle(t *testing.T) {
	const dir = "aisathome-node-bundle-windows-amd64"
	src, dest := t.TempDir(), t.TempDir()
	archive := filepath.Join(src, dir+"_abc123.tar.xz")
	writeArchive(t, archive, []entry{
		{name: dir + "/bin/llama-server.exe", body: "MZ", mode: 0o755},
		{name: dir + "/bin/ggml-cuda.dll", body: "MZ", mode: 0o644},
		{name: dir + "/BUILD-INFO", body: "llama_cpp_tag=b0\n", mode: 0o644},
	})
	exe, lib, err := Unpack(context.Background(), archive, dest)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dest, dir+"_abc123", dir, "bin", "llama-server.exe"); exe != want || lib != "" {
		t.Errorf("exe %s lib %q, want %s and no lib folder", exe, lib, want)
	}
	linux := filepath.Join(src, "linux.tar.xz")
	writeArchive(t, linux, bundleEntries()[:2])
	if _, _, err := Unpack(context.Background(), linux, dest); err == nil || !strings.Contains(err.Error(), "llama-server.exe") {
		t.Errorf("a Linux bundle on Windows: %v", err)
	}
}

// On Windows the pilot gives its engine a Unix socket in the scratch folder, reaches it only
// there, and serves through it; a slot whose socket path would be too long ends the pilot
// before the engine starts, without a port to fall back on.
func TestEngineSocketWindows(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	ch := r.run(ctx)
	connected(t, r.gw)
	if want := filepath.Join(r.slot, engineScratchDir, engineSocket); r.eng.socket != want {
		t.Errorf("engine socket %q, want %q", r.eng.socket, want)
	}
	r.gw.request(t, "one")
	r.gw.until(t, "the answer over the socket", func() bool { return r.gw.done["one"] == protocol.TypeDone })
	cancel()
	wait(t, ch, 15*time.Second)

	long := newRig(t)
	deep := filepath.Join(long.slot, strings.Repeat("d", 100))
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	long.d.WorkDir = deep
	res := wait(t, long.run(context.Background()), 15*time.Second)
	if res.Reason != ReasonEngine || !strings.Contains(long.logs(), "engine socket") {
		t.Errorf("result %+v; log:\n%s", res, long.logs())
	}
	if long.eng.socket != "" {
		t.Error("the engine started")
	}
}
