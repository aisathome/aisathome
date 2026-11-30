// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The Landlock rights by the ABI version that brought them (Documentation/userspace-api/landlock.rst).
const (
	fsV1 = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	fsV2 = fsV1 | unix.LANDLOCK_ACCESS_FS_REFER
	fsV3 = fsV2 | unix.LANDLOCK_ACCESS_FS_TRUNCATE
	fsV5 = fsV3 | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	// fileRights are the rights a rule on a file (not a folder) may hold.
	fileRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	// landlockRuleNetPort is LANDLOCK_RULE_NET_PORT (ABI 4), which x/sys does not define.
	landlockRuleNetPort = 2
)

// What each kind of Sandbox path may do (before masking by what the ABI handles).
const (
	readRights  = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	execRights  = readRights | unix.LANDLOCK_ACCESS_FS_EXECUTE
	writeRights = readRights | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG
	deviceRights = readRights | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_TRUNCATE |
		unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
)

// pathRule allows access below path.
type pathRule struct {
	path   string
	access uint64
}

// ruleset is a Sandbox as Landlock rules for one ABI version.
type ruleset struct {
	abi        int
	handledFS  uint64
	handledNet uint64
	scoped     uint64 // LANDLOCK_SCOPE_* (ABI 6)
	paths      []pathRule
	bindPorts  []uint64
	// truncateGuard: ABI 1 and 2 do not control truncation (LANDLOCK_ACCESS_FS_TRUNCATE is ABI 3), so
	// a seccomp filter refuses what Landlock cannot see (truncateGuardFilter).
	truncateGuard bool
}

// fsHandled is every file system right the ABI knows: all of them are denied but where a rule
// allows them.
func fsHandled(abi int) uint64 {
	switch {
	case abi >= 5:
		return fsV5
	case abi >= 3:
		return fsV3
	case abi == 2:
		return fsV2
	case abi == 1:
		return fsV1
	}
	return 0
}

// buildRuleset turns s into the rules for Landlock ABI abi (0: none). Network rules come with ABI 4:
// TCP binds only on s.Port, TCP connects nowhere. Signal scoping comes with ABI 6: the engine can
// signal no process outside its sandbox (the BOINC client, the pilot, other tasks).
func buildRuleset(abi int, s Sandbox) ruleset {
	r := ruleset{abi: abi, handledFS: fsHandled(abi)}
	if r.handledFS == 0 {
		return r
	}
	for _, g := range []struct {
		paths  []string
		access uint64
	}{{s.Exec, execRights}, {s.Read, readRights}, {s.Write, writeRights}, {s.Devices, deviceRights}} {
		for _, p := range g.paths {
			if p != "" {
				r.paths = append(r.paths, pathRule{p, g.access & r.handledFS})
			}
		}
	}
	if abi >= 4 && s.Port > 0 {
		r.handledNet = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
		r.bindPorts = []uint64{uint64(s.Port)}
	}
	if abi >= 6 {
		r.scoped = unix.LANDLOCK_SCOPE_SIGNAL
	}
	r.truncateGuard = abi < 3
	return r
}

// landlockABI is the kernel's Landlock ABI version: 0 when it has none (not built in, ENOSYS, or
// not enabled at boot, EOPNOTSUPP). Any other answer is an error: the sandbox fails closed.
func landlockABI() (int, error) {
	v, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	switch e {
	case 0:
		return int(v), nil
	case unix.ENOSYS, unix.EOPNOTSUPP:
		return 0, nil
	}
	return 0, fmt.Errorf("landlock ABI version: %w", e)
}

// restrictThread confines the calling thread, which must be locked to its goroutine and never run
// another: no_new_privs, then r's Landlock rules and, on ABI 1 and 2, the truncate guard. A process
// it starts inherits all of it. It returns what applied, for the log. A path that does not exist is
// left out. Any other failure returns an error, and the thread must then start nothing: the engine
// never runs with less than the kernel supports.
func restrictThread(r ruleset) (string, error) {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return "", fmt.Errorf("no_new_privs: %w", err)
	}
	if r.handledFS == 0 {
		return "no_new_privs; no Landlock in this kernel", nil
	}
	attr := unix.LandlockRulesetAttr{Handled_access_fs: r.handledFS, Handled_access_net: r.handledNet, Scoped: r.scoped}
	size := unsafe.Sizeof(attr.Handled_access_fs)
	if r.handledNet != 0 || r.scoped != 0 {
		size += unsafe.Sizeof(attr.Handled_access_net)
	}
	if r.scoped != 0 {
		size += unsafe.Sizeof(attr.Scoped)
	}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0)
	runtime.KeepAlive(&attr)
	if e != 0 {
		return "", fmt.Errorf("landlock_create_ruleset: %w", e)
	}
	defer unix.Close(int(fd))
	for _, p := range r.paths {
		if err := addPathRule(int(fd), p); err != nil {
			if errors.Is(err, unix.ENOENT) {
				continue
			}
			return "", fmt.Errorf("landlock rule for %s: %w", p.path, err)
		}
	}
	for _, port := range r.bindPorts {
		a := struct{ access, port uint64 }{unix.LANDLOCK_ACCESS_NET_BIND_TCP, port}
		_, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, landlockRuleNetPort, uintptr(unsafe.Pointer(&a)), 0, 0, 0)
		runtime.KeepAlive(&a)
		if e != 0 {
			return "", fmt.Errorf("landlock rule for port %d: %w", port, e)
		}
	}
	if r.truncateGuard {
		if err := installTruncateGuard(); err != nil {
			return "", fmt.Errorf("truncate guard (seccomp): %w", err)
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); e != 0 {
		return "", fmt.Errorf("landlock_restrict_self: %w", e)
	}
	what := fmt.Sprintf("no_new_privs; Landlock ABI %d: files", r.abi)
	if r.truncateGuard {
		what += " (truncation by seccomp before ABI 3)"
	}
	if r.handledNet != 0 {
		what += ", TCP"
	} else {
		what += " (no network rules before ABI 4)"
	}
	if r.scoped != 0 {
		what += ", signals"
	}
	return what, nil
}

// addPathRule adds one path_beneath rule; on a file it keeps only the rights a file can have.
func addPathRule(ruleset int, p pathRule) error {
	fd, err := unix.Open(p.path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	access := p.access
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		access &= fileRights
	}
	if access == 0 {
		return nil
	}
	a := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(fd)}
	_, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(ruleset), unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&a)), 0, 0, 0)
	runtime.KeepAlive(&a)
	if e != 0 {
		return e
	}
	return nil
}
