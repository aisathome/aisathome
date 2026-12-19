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
	"os/exec"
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
	sb := Sandbox{Exec: []string{"/opt/bundle/bin", ""}, Read: []string{"/m.gguf"}, List: []string{"/dev/dri"}, Write: []string{"/slot/tmp"},
		Devices: []string{"/dev"}, OwnThreads: true, Port: 8123}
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
			"/dev/dri":        unix.LANDLOCK_ACCESS_FS_READ_DIR,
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
		if got, want := r.scoped == unix.LANDLOCK_SCOPE_SIGNAL, abi >= 6; got != want {
			t.Errorf("ABI %d: scoped %#x", abi, r.scoped)
		}
		if r.truncateGuard != (abi < 3) {
			t.Errorf("ABI %d: truncate guard %v", abi, r.truncateGuard)
		}
		if !r.ownTask || buildRuleset(abi, Sandbox{}).ownTask {
			t.Errorf("ABI %d: own threads %v", abi, r.ownTask)
		}
	}
	if r := buildRuleset(4, Sandbox{Exec: []string{"/x"}}); r.handledNet != 0 || len(r.bindPorts) != 0 {
		t.Errorf("no port, yet network rules: %+v", r)
	}
}

// llama-server's sandbox: its bundle's bin/ and lib/ and the system's libraries to run, the model
// and key files and what the loader and driver read, its scratch folder to write, the GPU's device
// files and a few harmless ones (never all of /dev, nor /dev/shm), its port.
func TestLlamaSandbox(t *testing.T) {
	sb := LlamaSandbox("/p/engine/b/bin/llama-server", "/p/engine/b/lib", []string{"/p/model.gguf", "/slot/engine.key"}, "/slot/engine-tmp", 41234)
	for _, c := range []struct {
		list []string
		want []string
	}{
		{sb.Exec, []string{"/p/engine/b/bin", "/p/engine/b/lib", "/usr", "/lib", "/lib64"}},
		{sb.Read, []string{"/p/model.gguf", "/slot/engine.key", "/etc/ld.so.cache", "/proc", "/sys"}},
		{sb.Write, []string{"/slot/engine-tmp"}},
		{sb.Devices, []string{"/dev/null", "/dev/urandom"}},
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
	for _, d := range sb.Devices {
		if !strings.HasPrefix(d, "/dev/") || d == "/dev/shm" || strings.HasPrefix(d, "/dev/shm/") {
			t.Errorf("the sandbox opens device path %s", d)
		}
	}
	// A llama-server given by hand runs alone, with a lib/ beside its bin/ if there is one; never its
	// whole folder or the tree above it.
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "bin"), 0o755)
	os.MkdirAll(filepath.Join(home, "build", "bin"), 0o755)
	os.MkdirAll(filepath.Join(home, "build", "lib"), 0o755)
	for exe, want := range map[string][]string{
		filepath.Join(home, "bin", "llama-server"):          {filepath.Join(home, "bin", "llama-server")},
		filepath.Join(home, "llama-server"):                 {filepath.Join(home, "llama-server")},
		filepath.Join(home, "build", "bin", "llama-server"): {filepath.Join(home, "build", "bin", "llama-server"), filepath.Join(home, "build", "lib")},
	} {
		if got := LlamaSandbox(exe, "", nil, "/s", 1).Exec; !slices.Equal(got[:len(want)], want) || got[len(want)] != systemLibraries[0] {
			t.Errorf("%s: runs %q, want %q", exe, got, want)
		}
	}
}

// A Vulkan engine's sandbox: render nodes instead of NVIDIA's files, nothing more to write or run, and
// the sandbox it came from unchanged.
func TestSandboxForVulkan(t *testing.T) {
	sb := LlamaSandbox("/p/engine/b/bin/llama-server", "/p/engine/b/lib", []string{"/p/model.gguf"}, "/slot/engine-tmp", 41234)
	reads := len(sb.Read)
	v := sb.ForVulkan()
	for _, d := range v.Devices {
		if !strings.HasPrefix(d, "/dev/dri/renderD") && !slices.Contains(harmlessDevices, d) {
			t.Errorf("the sandbox opens device path %s", d)
		}
	}
	nodes, _ := filepath.Glob("/dev/dri/renderD*")
	for _, d := range nodes {
		if !slices.Contains(v.Devices, d) {
			t.Errorf("the sandbox leaves out %s", d)
		}
	}
	if slices.Contains(v.Read, "/dev/dri") || !slices.Equal(v.List, []string{"/dev/dri"}) || !slices.Contains(v.Read, "/p/model.gguf") || len(sb.Read) != reads {
		t.Errorf("reads %q, from %q", v.Read, sb.Read)
	}
	if !slices.Equal(v.Write, sb.Write) || !slices.Equal(v.Exec, sb.Exec) || v.Port != sb.Port || !v.OwnThreads {
		t.Errorf("%+v, from %+v", v, sb)
	}
}

// llama-server's rules keep /proc read-only: no rule lets it write, create or remove anything in
// /proc. Its own threads' files (/proc/<pid>/task) are the launcher's one rule (ownTask), and
// Sandbox paths that would open /proc further are refused.
func TestLlamaSandboxProcReadOnly(t *testing.T) {
	sb := LlamaSandbox("/p/engine/b/bin/llama-server", "/p/engine/b/lib", []string{"/p/model.gguf"}, "/slot/engine-tmp", 41234)
	const read = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	for abi := 1; abi <= 6; abi++ {
		r := buildRuleset(abi, *sb)
		found := false
		for _, p := range r.paths {
			if p.path == "/proc" {
				found = true
				if p.access != read {
					t.Errorf("ABI %d: /proc gets %#x, want read only", abi, p.access)
				}
			} else if strings.HasPrefix(p.path, "/proc/") || p.path == "/" {
				t.Errorf("ABI %d: a rule for %s", abi, p.path)
			}
		}
		if !found || !r.ownTask {
			t.Errorf("ABI %d: /proc rule %v, own threads %v", abi, found, r.ownTask)
		}
	}
	if ownTaskRights != unix.LANDLOCK_ACCESS_FS_WRITE_FILE|unix.LANDLOCK_ACCESS_FS_TRUNCATE {
		t.Errorf("own threads get %#x", ownTaskRights)
	}
	if err := checkSandbox(*sb); err != nil {
		t.Error(err)
	}
	for _, bad := range []Sandbox{{Write: []string{"/proc/self"}}, {Devices: []string{"/proc"}}, {Exec: []string{"/proc/1/root"}},
		{Write: []string{"/"}}, {Write: []string{"/proc/../proc/sys"}}, {Exec: []string{"usr"}}} {
		if checkSandbox(bad) == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

// The launcher's status: what applied once it started the engine, else why not.
func TestLaunchStatus(t *testing.T) {
	if a, err := launchStatus([]byte("applied no_new_privs; Landlock ABI 4: files\n"), nil); err != nil || a != "no_new_privs; Landlock ABI 4: files" {
		t.Errorf("%q, %v", a, err)
	}
	for _, c := range []struct {
		out  string
		err  error
		want string
	}{
		{"error landlock rule for /m: permission denied\n", nil, "permission denied"},
		{"applied x\nerror starting llama-server: no such file or directory\n", nil, "no such file"},
		{"", nil, "ended before"},
		{"applied x\n", os.ErrDeadlineExceeded, "did not start"},
	} {
		if _, err := launchStatus([]byte(c.out), c.err); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.out, err, c.want)
		}
	}
}

func init() {
	extraModes["probe"] = sandboxProbe
	// An agent whose sandboxed engine is "serve <pidfile>" (through the launcher), until killed.
	extraModes["sandboxed-agent"] = func(arg string) {
		c := helper("serve", arg)
		c.Sandbox = LlamaSandbox(c.Path, "", nil, filepath.Dir(arg), 0)
		New(c, Options{}).Run(context.Background())
	}
}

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
	try("truncate-denied", unix.Truncate(filepath.Join(base, "denied"), 0))
	fd, err := unix.Open(filepath.Join(base, "allowed"), unix.O_RDONLY|unix.O_TRUNC|unix.O_CLOEXEC, 0)
	if err == nil {
		unix.Close(fd)
	}
	try("trunc-open-allowed", err)
	if f, err := os.OpenFile(filepath.Join(base, "rw", "x"), os.O_RDWR, 0); err == nil {
		try("ftruncate-rw", f.Truncate(0))
		f.Close()
	} else {
		try("ftruncate-rw", err)
	}
	try("name-thread", nameThread())
	fmt.Fprintf(&out, "own-task-fd %s\n", ownTaskFD())
	// Never written: opened for writing and closed at once.
	other, _ := strconv.Atoi(os.Getenv("ENGINE_TEST_SIGNAL_PID"))
	try("write-other-comm", openWrite(fmt.Sprintf("/proc/%d/comm", other)))
	try("write-own-comm", openWrite("/proc/self/comm")) // the process's, not a thread's: not needed
	try("write-proc-sys", openWrite("/proc/sys/kernel/core_pattern"))
	try("signal-parent", unix.Kill(os.Getppid(), 0))
	try("signal-other", unix.Kill(other, 0))
	os.WriteFile(filepath.Join(base, "rw", "result"), out.Bytes(), 0o600)
}

// nameThread names another of the process's threads as the GPU's driver does in cuInit
// (ownThreads): it opens /proc/self/task/<tid>/comm for writing, with O_CREAT and O_TRUNC.
func nameThread() error {
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		return err
	}
	for _, e := range tasks {
		if e.Name() == strconv.Itoa(unix.Gettid()) {
			continue
		}
		f, err := os.OpenFile("/proc/self/task/"+e.Name()+"/comm", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
		if err != nil {
			return err
		}
		_, err = f.WriteString("probe-thread")
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return err
	}
	return errors.New("no other thread")
}

// ownTaskFD says whether the process holds the folder its own-threads rule is on open (the
// launcher's, across exec), and that it is /proc/self/task as procfs resolves it: "ok", "none".
func ownTaskFD() string {
	var want unix.Stat_t
	if err := unix.Stat("/proc/self/task", &want); err != nil {
		return err.Error()
	}
	fds, _ := os.ReadDir("/proc/self/fd")
	for _, e := range fds {
		fd, err := strconv.Atoi(e.Name())
		if err != nil || fd <= 2 {
			continue
		}
		var st unix.Stat_t
		if unix.Fstat(fd, &st) == nil && st.Dev == want.Dev && st.Ino == want.Ino {
			return "ok"
		}
	}
	return "none"
}

// openWrite opens path for writing, without truncating, and closes it again: it writes nothing.
func openWrite(path string) error {
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err == nil {
		unix.Close(fd)
	}
	return err
}

// The engine started with a sandbox has no_new_privs and, where the kernel has Landlock, reaches only
// what the sandbox lists (and, with ABI 4, binds only its port and connects nowhere); the agent's
// own threads keep their access, before and after the start and while the engine runs. It may name
// its own threads in /proc, as the GPU's driver does, and write nothing else there. On a kernel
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
	// A process outside the sandbox, standing in for the BOINC client: from ABI 6 the engine may not
	// signal it, nor the agent (its parent).
	client := exec.Command(os.Args[0], "-test.run=^$")
	client.Env = append(os.Environ(), "ENGINE_TEST_MODE=serve", "ENGINE_TEST_ARG="+filepath.Join(base, "client.pid"))
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { client.Process.Kill(); client.Wait() }()
	cmd := helper("probe", base)
	cmd.Env = append(cmd.Env, "ENGINE_TEST_PORT="+strconv.Itoa(port), "ENGINE_TEST_OTHER="+strconv.Itoa(other),
		"ENGINE_TEST_DIAL="+ln.Addr().String(), "ENGINE_TEST_SIGNAL_PID="+strconv.Itoa(client.Process.Pid))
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
	abi, _ := landlockABI()
	want := map[string]string{"proc": "ok", "nnp": "1", "own-task-fd": "none", "read-allowed": "ok", "write-rw": "ok", "bind-own": "ok",
		"read-denied": "ok", "write-ro": "ok", "list-base": "ok", "bind-other": "ok", "connect": "ok",
		"truncate-denied": "ok", "trunc-open-allowed": "ok", "ftruncate-rw": "ok", "name-thread": "ok", "signal-parent": "ok", "signal-other": "ok"}
	if abi >= 1 {
		want["own-task-fd"] = "ok" // the rule's folder, kept open, is the engine's own
		want["read-denied"], want["write-ro"], want["list-base"] = "EACCES", "EACCES", "EACCES"
		// In /proc only its own threads' files: not another process's (the agent's user may write
		// it), nor its process's own, nor /proc/sys (root may write it, outside a container; where
		// /proc/sys is mounted read-only, as in a container, the mount refuses first: EROFS).
		want["write-other-comm"], want["write-own-comm"], want["write-proc-sys"] = "EACCES", "EACCES", "EACCES"
		if got["write-proc-sys"] == "EROFS" {
			want["write-proc-sys"] = "EROFS"
		}
		// Truncation: Landlock from ABI 3, the seccomp guard before.
		want["truncate-denied"], want["trunc-open-allowed"] = "EACCES", "EACCES"
		if abi < 3 {
			want["truncate-denied"], want["trunc-open-allowed"] = "EPERM", "EPERM"
		}
		for _, f := range []string{"allowed", "denied"} {
			if b, _ := os.ReadFile(filepath.Join(base, f)); len(b) == 0 {
				t.Errorf("the engine truncated %s", f)
			}
		}
	}
	if abi >= 4 {
		want["bind-other"], want["connect"] = "EACCES", "EACCES"
	}
	if abi >= 6 {
		want["signal-parent"], want["signal-other"] = "EPERM", "EPERM"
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

// A sandboxed engine, started through the launcher, dies with its agent: the launcher executes it
// from its main thread, which holds the parent-death signal (a thread Go makes has none).
func TestSandboxedEngineDiesWithAgent(t *testing.T) {
	for range 5 {
		dir := t.TempDir()
		pidf := filepath.Join(dir, "pid")
		c := helper("sandboxed-agent", pidf)
		agent := exec.Command(c.Path, c.Args...)
		agent.Env = append(os.Environ(), c.Env...)
		if err := agent.Start(); err != nil {
			t.Fatal(err)
		}
		enginePID := readPID(t, pidf)
		if status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", enginePID)); err != nil || !strings.Contains(string(status), "NoNewPrivs:\t1") {
			t.Errorf("the engine runs outside its sandbox: %v", err)
		}
		if err := agent.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		agent.Wait()
		if !processGone(enginePID, 10*time.Second) {
			killPID(enginePID)
			t.Fatal("the sandboxed engine outlived its agent")
		}
	}
}

// The sandbox fails closed: on a kernel with Landlock, a ruleset that cannot be applied (here a
// path the engine may read that the agent cannot open) means no engine, and the start says why.
func TestSandboxFailsClosed(t *testing.T) {
	if abi, _ := landlockABI(); abi == 0 {
		t.Skip("no Landlock in this kernel: the engine runs with no_new_privs only")
	}
	if os.Geteuid() == 0 {
		t.Skip("root opens anything")
	}
	base := t.TempDir()
	locked := filepath.Join(base, "locked")
	os.Mkdir(locked, 0o755)
	os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o600)
	os.Chmod(locked, 0)
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	pidFile := filepath.Join(base, "pid")
	cmd := helper("serve", pidFile)
	cmd.Sandbox = LlamaSandbox(cmd.Path, "", []string{filepath.Join(locked, "f")}, base, freePort(t))
	p, err := start(cmd, io.Discard)
	if err == nil {
		p.stop(time.Second)
		t.Fatal("the engine started without its sandbox")
	}
	if !strings.Contains(err.Error(), "engine sandbox") || !strings.Contains(err.Error(), "EACCES") && !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("error %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(pidFile); err == nil {
		t.Error("the engine ran")
	}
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
