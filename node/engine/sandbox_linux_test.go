// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The ruleset for each Landlock ABI: every right the ABI knows is handled, each kind of path gets
// its own rights (masked to the ABI's), empty paths are left out, and network rules come with ABI 4
// only: TCP binds on the engine's port, TCP connects nowhere.
func TestBuildRuleset(t *testing.T) {
	sb := Sandbox{Exec: []string{"/opt/bundle/bin", ""}, Read: []string{"/m.gguf"}, Write: []string{"/slot/tmp"},
		Devices: []string{"/dev"}, Port: 8123}
	if r := buildRuleset(0, sb); r.handledFS != 0 || r.handledNet != 0 || len(r.paths) != 0 {
		t.Errorf("no Landlock: %+v", r)
	}
	const (
		read  = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
		write = unix.LANDLOCK_ACCESS_FS_WRITE_FILE
		exec  = unix.LANDLOCK_ACCESS_FS_EXECUTE
		trunc = unix.LANDLOCK_ACCESS_FS_TRUNCATE
		ioctl = unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
		refer = unix.LANDLOCK_ACCESS_FS_REFER
		mkreg = unix.LANDLOCK_ACCESS_FS_MAKE_REG
		mksym = unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	)
	for _, abi := range []int{1, 2, 3, 4, 5, 6} {
		r := buildRuleset(abi, sb)
		if r.abi != abi || r.handledFS&(read|write|exec|mkreg|mksym) != read|write|exec|mkreg|mksym {
			t.Errorf("ABI %d: handled %#x", abi, r.handledFS)
		}
		if got, want := r.handledFS&refer != 0, abi >= 2; got != want {
			t.Errorf("ABI %d: refer handled %v", abi, got)
		}
		if got, want := r.handledFS&trunc != 0, abi >= 3; got != want {
			t.Errorf("ABI %d: truncate handled %v", abi, got)
		}
		if got, want := r.handledFS&ioctl != 0, abi >= 5; got != want {
			t.Errorf("ABI %d: ioctl handled %v", abi, got)
		}
		want := map[string]uint64{
			"/opt/bundle/bin": read | exec,
			"/m.gguf":         read,
			"/slot/tmp":       read | write | trunc | mkreg | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR,
			"/dev":            read | write | trunc | ioctl,
		}
		if len(r.paths) != len(want) {
			t.Errorf("ABI %d: rules %+v", abi, r.paths)
		}
		for _, p := range r.paths {
			if p.access != want[p.path]&r.handledFS || p.access&^r.handledFS != 0 {
				t.Errorf("ABI %d: %s gets %#x, want %#x", abi, p.path, p.access, want[p.path]&r.handledFS)
			}
			if p.access&(mksym|refer|unix.LANDLOCK_ACCESS_FS_MAKE_CHAR|unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK) != 0 {
				t.Errorf("ABI %d: %s may make links or devices", abi, p.path)
			}
		}
		netWant := uint64(0)
		if abi >= 4 {
			netWant = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		}
		if r.handledNet != netWant || (abi >= 4) != slices.Equal(r.bindPorts, []uint64{8123}) {
			t.Errorf("ABI %d: net %#x, ports %v", abi, r.handledNet, r.bindPorts)
		}
	}
	if r := buildRuleset(4, Sandbox{Exec: []string{"/x"}}); r.handledNet != 0 || len(r.bindPorts) != 0 {
		t.Errorf("no port, yet network rules: %+v", r)
	}
}

// llama-server's sandbox: its own folders and the system's libraries to run, the model and key
// files and what the loader and driver read, its scratch folder to write, /dev, its port.
func TestLlamaSandbox(t *testing.T) {
	sb := LlamaSandbox("/p/engine/b/bin/llama-server", "/p/engine/b/lib", []string{"/p/model.gguf", "/slot/engine.key"}, "/slot/engine-tmp", 41234)
	for _, c := range []struct {
		list []string
		want []string
	}{
		{sb.Exec, []string{"/p/engine/b", "/p/engine/b/lib", "/usr", "/lib", "/lib64"}},
		{sb.Read, []string{"/p/model.gguf", "/slot/engine.key", "/etc/ld.so.cache", "/proc", "/sys"}},
		{sb.Write, []string{"/slot/engine-tmp"}},
		{sb.Devices, []string{"/dev"}},
	} {
		for _, w := range c.want {
			if !slices.Contains(c.list, w) {
				t.Errorf("%q has no %s", c.list, w)
			}
		}
	}
	for _, l := range [][]string{sb.Exec, sb.Read, sb.Write} {
		for _, p := range l {
			if p == "/" || p == "/etc" || p == "/home" || p == "/p" || strings.HasPrefix(p, "/slot") && p != "/slot/engine.key" && p != "/slot/engine-tmp" {
				t.Errorf("the sandbox opens %s", p)
			}
		}
	}
	if sb.Port != 41234 {
		t.Errorf("port %d", sb.Port)
	}
	// A program in no bin/ folder, or in /bin, opens only its own folder.
	for exe, want := range map[string]string{"/opt/llama/llama-server": "/opt/llama", "/bin/llama-server": "/bin", "/usr/local/bin/llama-server": "/usr/local"} {
		if got := LlamaSandbox(exe, "", nil, "/s", 1).Exec[0]; got != want {
			t.Errorf("%s: runs from %s, want %s", exe, got, want)
		}
	}
}

func init() { extraModes["probe"] = sandboxProbe }

// sandboxProbe runs as the sandboxed engine: it tries what the sandbox allows and denies, and writes
// one line per try into <base>/rw/result ("name ok" or "name <errno>").
func sandboxProbe(base string) {
	var out bytes.Buffer
	try := func(name string, err error) {
		var e unix.Errno
		switch {
		case err == nil:
			fmt.Fprintf(&out, "%s ok\n", name)
		case errors.As(err, &e):
			fmt.Fprintf(&out, "%s %s\n", name, unix.ErrnoName(e))
		default:
			fmt.Fprintf(&out, "%s %v\n", name, err)
		}
	}
	status, err := os.ReadFile("/proc/self/status")
	try("proc", err)
	if bytes.Contains(status, []byte("NoNewPrivs:\t1")) {
		fmt.Fprintln(&out, "nnp 1")
	}
	_, err = os.ReadFile(filepath.Join(base, "allowed"))
	try("read-allowed", err)
	_, err = os.ReadFile(filepath.Join(base, "denied"))
	try("read-denied", err)
	try("write-rw", os.WriteFile(filepath.Join(base, "rw", "x"), []byte("x"), 0o600))
	try("write-ro", os.WriteFile(filepath.Join(base, "ro", "x"), []byte("x"), 0o600))
	_, err = os.ReadDir(base)
	try("list-base", err)
	// Plain TCP, as llama-server listens: Go listens with MPTCP where the kernel has it, and
	// Landlock's TCP rules do not cover MPTCP sockets.
	var lc net.ListenConfig
	lc.SetMultipathTCP(false)
	listen := func(addr string) (net.Listener, error) { return lc.Listen(context.Background(), "tcp", addr) }
	port, _ := strconv.Atoi(os.Getenv("ENGINE_TEST_PORT"))
	if l, err := listen(net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
		l.Close()
		try("bind-own", nil)
	} else {
		try("bind-own", err)
	}
	if l, err := listen(net.JoinHostPort("127.0.0.1", os.Getenv("ENGINE_TEST_OTHER"))); err == nil {
		l.Close()
		try("bind-other", nil)
	} else {
		try("bind-other", err)
	}
	if c, err := net.Dial("tcp", os.Getenv("ENGINE_TEST_DIAL")); err == nil {
		c.Close()
		try("connect", nil)
	} else {
		try("connect", err)
	}
	os.WriteFile(filepath.Join(base, "rw", "result"), out.Bytes(), 0o600)
}

// The engine started with a sandbox has no_new_privs and, where the kernel has Landlock, reaches only
// what the sandbox lists (and, with ABI 4, binds only its port and connects nowhere); the agent's
// own threads keep their access, before and after the start and while the engine runs. On a kernel
// without Landlock the engine still starts, with no_new_privs, and the log says so once.
func TestSandboxedEngine(t *testing.T) {
	base := t.TempDir()
	for _, d := range []string{"rw", "ro"} {
		os.Mkdir(filepath.Join(base, d), 0o755)
	}
	os.WriteFile(filepath.Join(base, "allowed"), []byte("a"), 0o600)
	os.WriteFile(filepath.Join(base, "denied"), []byte("d"), 0o600)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port, other := freePort(t), freePort(t)
	for other == port {
		other = freePort(t)
	}
	cmd := helper("probe", base)
	cmd.Env = append(cmd.Env, "ENGINE_TEST_PORT="+strconv.Itoa(port), "ENGINE_TEST_OTHER="+strconv.Itoa(other),
		"ENGINE_TEST_DIAL="+ln.Addr().String())
	cmd.Sandbox = LlamaSandbox(cmd.Path, "", []string{filepath.Join(base, "allowed")}, filepath.Join(base, "rw"), port)

	var logs lockedBuffer
	s := New(cmd, Options{Log: newTextLogger(&logs), MinBackoff: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	// Meanwhile the agent's goroutines, on any thread, still read what the engine may not.
	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				if _, err := os.ReadFile(filepath.Join(base, "denied")); err != nil {
					t.Errorf("the agent lost access: %v", err)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	result := filepath.Join(base, "rw", "result")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(result); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the probe wrote no result")
		}
		time.Sleep(20 * time.Millisecond)
	}
	wg.Wait()
	cancel()
	<-done
	if _, err := os.ReadFile(filepath.Join(base, "denied")); err != nil {
		t.Errorf("the agent lost access after the engine: %v", err)
	}
	got := map[string]string{}
	b, _ := os.ReadFile(result)
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, _ := strings.Cut(l, " ")
		got[k] = v
	}
	abi := landlockABI()
	want := map[string]string{"proc": "ok", "nnp": "1", "read-allowed": "ok", "write-rw": "ok", "bind-own": "ok",
		"read-denied": "ok", "write-ro": "ok", "list-base": "ok", "bind-other": "ok", "connect": "ok"}
	if abi >= 1 {
		want["read-denied"], want["write-ro"], want["list-base"] = "EACCES", "EACCES", "EACCES"
	}
	if abi >= 4 {
		want["bind-other"], want["connect"] = "EACCES", "EACCES"
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q (Landlock ABI %d)", k, got[k], v, abi)
		}
	}
	l := logs.String()
	if n := strings.Count(l, "engine sandbox"); n != 1 || (abi == 0) != strings.Contains(l, "no Landlock") {
		t.Errorf("sandbox log (ABI %d):\n%s", abi, l)
	}
	t.Logf("Landlock ABI %d: %v", abi, got)
}

func newTextLogger(w io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }

// lockedBuffer is a log the supervisor's goroutine writes while the test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
