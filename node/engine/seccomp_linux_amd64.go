// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

// truncateGuardFilter is a seccomp filter for Landlock ABI 1 and 2, which do not control
// truncation: Landlock refuses opening a file for writing outside the engine's scratch folder, but
// not truncate(2) by path anywhere, nor open(2) with O_TRUNC on a file it may only read (the kernel
// truncates on O_RDONLY|O_TRUNC). So it refuses with EPERM:
//
//   - truncate(2) (ftruncate(2) stays: it needs a descriptor open for writing, which Landlock controls);
//   - open(2) and openat(2) with O_TRUNC and no write access;
//   - openat2(2) (ENOSYS: its flags are behind a pointer a filter cannot read; C libraries then use
//     openat) and io_uring_setup(2) (its operations do not pass through this filter);
//   - every system call of another architecture's ABI (i386, x32), whose numbers differ.
//
// Everything else is allowed: Landlock does the rest.
func truncateGuardFilter() []unix.SockFilter {
	const (
		ld     = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jeq    = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jge    = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
		ja     = unix.BPF_JMP | unix.BPF_JA
		and    = unix.BPF_ALU | unix.BPF_AND | unix.BPF_K
		ret    = unix.BPF_RET | unix.BPF_K
		allow  = unix.SECCOMP_RET_ALLOW
		eperm  = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
		enosys = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)
		// struct seccomp_data: nr at 0, arch at 4, args[i] at 16+8i (the low 32 bits first).
		offNr, offArch, offArg1, offArg2 = 0, 4, 16 + 8*1, 16 + 8*2
		x32Bit                           = 0x40000000
	)
	return []unix.SockFilter{
		/* 0 */ {Code: ld, K: offArch},
		/* 1 */ {Code: jeq, Jt: 1, K: unix.AUDIT_ARCH_X86_64}, // native: 3
		/* 2 */ {Code: ret, K: eperm},
		/* 3 */ {Code: ld, K: offNr},
		/* 4 */ {Code: jge, Jt: 12, K: x32Bit}, // 17
		/* 5 */ {Code: jeq, Jt: 11, K: unix.SYS_TRUNCATE}, // 17
		/* 6 */ {Code: jeq, Jt: 10, K: unix.SYS_IO_URING_SETUP}, // 17
		/* 7 */ {Code: jeq, Jt: 10, K: unix.SYS_OPENAT2}, // 18
		/* 8 */ {Code: jeq, Jt: 4, K: unix.SYS_OPEN}, // 13
		/* 9 */ {Code: jeq, Jt: 1, K: unix.SYS_OPENAT}, // 11
		/* 10 */ {Code: ret, K: allow},
		/* 11 */ {Code: ld, K: offArg2}, // openat's flags
		/* 12 */ {Code: ja, K: 1}, // 14
		/* 13 */ {Code: ld, K: offArg1}, // open's flags
		/* 14 */ {Code: and, K: unix.O_TRUNC | unix.O_ACCMODE},
		/* 15 */ {Code: jeq, Jt: 1, K: unix.O_TRUNC | unix.O_RDONLY}, // 17
		/* 16 */ {Code: ret, K: allow},
		/* 17 */ {Code: ret, K: eperm},
		/* 18 */ {Code: ret, K: enosys},
	}
}

// installTruncateGuard installs truncateGuardFilter on the calling thread (after no_new_privs);
// processes it starts inherit it.
func installTruncateGuard() error {
	f := truncateGuardFilter()
	prog := unix.SockFprog{Len: uint16(len(f)), Filter: &f[0]}
	return unix.Prctl(unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER, uintptr(unsafe.Pointer(&prog)), 0, 0)
}
