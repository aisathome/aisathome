// SPDX-License-Identifier: Apache-2.0
package engine

import "path/filepath"

// Sandbox confines the engine process on Linux; other platforms ignore it. The engine starts with
// no_new_privs (no setuid or file capability can raise what it may do) and, where the kernel has
// Landlock, may touch the file system only below the paths listed, each with only the rights
// listed, and, where Landlock has network rules (ABI 4 and later, Linux 6.7), bind no TCP port but
// Port and connect over TCP nowhere (plain TCP sockets: Landlock's TCP rules do not cover MPTCP or
// UDP). A kernel without Landlock, or without its network rules, runs the engine with what it has:
// the supervisor logs once what applied.
//
// A path that does not exist is left out (the system's library folders differ between
// distributions). The rights apply to everything below a folder.
type Sandbox struct {
	// Exec: the engine may read and run files below these: its program and libraries, the
	// system's libraries and the program loader.
	Exec []string
	// Read: read and list only: the model file, its key file, /proc, /sys, the loader's cache.
	Read []string
	// Write: read, create, write and remove files and folders below these: its own scratch folder.
	Write []string
	// Devices: read, write and ioctl device files below these: /dev, for the GPU's (and /dev/null).
	Devices []string
	// Port is the only TCP port the engine may bind (its 127.0.0.1 port); 0: no network rules.
	Port int
}

// LlamaSandbox is the sandbox for llama-server at exe, with its own libraries in libDir ("" =
// none): it may run what is in its own folder (with a bin/ folder, the folder above it, as in the
// node's bundle: bin/ and lib/), libDir and the system's libraries; read the files in read (the
// model, its key file) and what the loader and the GPU's driver read (/proc, /sys, the loader's
// cache); write below scratch (its temporary folder); use the device files in /dev (the GPU's);
// and bind port.
func LlamaSandbox(exe, libDir string, read []string, scratch string, port int) *Sandbox {
	own := filepath.Dir(exe)
	if filepath.Base(own) == "bin" && filepath.Dir(own) != filepath.Dir(filepath.Dir(own)) {
		own = filepath.Dir(own)
	}
	exec := []string{own}
	if libDir != "" {
		exec = append(exec, libDir)
	}
	return &Sandbox{
		Exec:    append(exec, systemLibraries...),
		Read:    append(append([]string(nil), read...), systemFiles...),
		Write:   []string{scratch},
		Devices: []string{"/dev"},
		Port:    port,
	}
}

// systemLibraries hold the program loader, the C and C++ libraries and the GPU driver's libraries
// (libcuda) on the distributions the bundle runs on: /usr/lib*, with /lib* as links into it or as
// folders of their own. systemFiles are what they read: the loader's cache and preload list, and
// /proc and /sys (the driver's and the CPU's information).
var (
	systemLibraries = []string{"/usr", "/lib", "/lib64", "/lib32", "/libx32"}
	systemFiles     = []string{"/etc/ld.so.cache", "/etc/ld.so.preload", "/proc", "/sys"}
)
