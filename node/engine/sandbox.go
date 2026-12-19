// SPDX-License-Identifier: Apache-2.0
package engine

import (
	"os"
	"path/filepath"
)

// Sandbox confines the engine process. On Windows the engine runs at low integrity in a Job object
// of one process, and only Write is used (sandbox_windows.go); other platforms but Linux ignore
// it. On Linux the engine starts with
// no_new_privs (no setuid or file capability can raise what it may do) and, where the kernel has
// Landlock, may touch the file system only below the paths listed, each with only the rights
// listed. On Landlock ABI 1 and 2, which do not control truncation, a seccomp filter refuses
// truncate(2) and read-only opens with O_TRUNC. Where Landlock has network rules (ABI 4 and later,
// Linux 6.7), the engine binds no TCP port but Port and connects over TCP nowhere (plain TCP
// sockets: Landlock's TCP rules do not cover MPTCP or UDP); where it has signal scoping (ABI 6,
// Linux 6.12), it signals no process outside its sandbox. The sandbox fails closed: on a kernel
// with Landlock, an engine whose sandbox cannot be applied in full does not start. A kernel without
// Landlock runs the engine with no_new_privs only; the supervisor logs once what applied.
//
// A path that does not exist is left out (the system's library folders differ between
// distributions). The rights apply to everything below a folder.
type Sandbox struct {
	// Exec: the engine may read and run files below these: its program and libraries, the
	// system's libraries and the program loader.
	Exec []string
	// Read: read and list only: the model file, its key file, /proc, /sys, the loader's cache.
	Read []string
	// List: list the folders below these, without reading the files.
	List []string
	// Write: read, create, write and remove files and folders below these: its own scratch folder.
	Write []string
	// Devices: read, write and ioctl these device files (or below these folders): the GPU's.
	Devices []string
	// OwnThreads: the engine may also write and truncate (never create or remove) the files of its
	// own threads, /proc/self/task in its process (ownThreads); the rest of /proc stays as listed.
	OwnThreads bool
	// Port is the only TCP port the engine may bind (its 127.0.0.1 port); 0: no network rules.
	Port int
	// Hide: files the engine must not read though the agent's account can (Windows, where reads
	// are not otherwise limited: each gets a no-read-up label, sandbox_windows.go). Linux ignores
	// it: Landlock already allows only Read.
	Hide []string
}

// LlamaSandbox is the sandbox for llama-server at exe. With libDir (the node's bundle, as the pilot
// unpacks it: bin/llama-server and lib/), it may run what is in the program's folder and libDir;
// without (a llama-server given by hand), only the program itself and a lib/ folder beside its
// folder, if there is one, never the rest of the tree it is in. It may also run the system's
// libraries; read the files in read (the model, its key file) and what the loader and the GPU's
// driver read (/proc, /sys, the loader's cache); write its own threads' files in /proc (ownThreads);
// write below scratch (its temporary folder); use the GPU's device files and a few harmless ones
// (engineDevices); and bind port.
func LlamaSandbox(exe, libDir string, read []string, scratch string, port int) *Sandbox {
	var exec []string
	if libDir != "" {
		exec = []string{filepath.Dir(exe), libDir}
	} else {
		exec = []string{exe}
		if lib := filepath.Join(filepath.Dir(filepath.Dir(exe)), "lib"); isDir(lib) && filepath.Base(filepath.Dir(exe)) == "bin" {
			exec = append(exec, lib)
		}
	}
	return &Sandbox{
		Exec:       append(exec, systemLibraries...),
		Read:       append(append([]string(nil), read...), systemFiles...),
		Write:      []string{scratch},
		Devices:    engineDevices(),
		OwnThreads: true,
		Port:       port,
	}
}

// ForVulkan is s for a Vulkan engine on an AMD card: the kernel driver's render nodes instead of
// NVIDIA's device files. Mesa lists /dev/dri to find them; the card nodes there (/dev/dri/card*, the
// displays) cannot be opened. It reads the loader's and its own settings in /etc.
func (s *Sandbox) ForVulkan() *Sandbox {
	v := *s
	render, _ := filepath.Glob("/dev/dri/renderD*")
	v.Devices = append(render, harmlessDevices...)
	v.Read = append(append([]string(nil), s.Read...), "/etc/vulkan", "/etc/drirc")
	v.List = []string{"/dev/dri"}
	return &v
}

// harmlessDevices are the device files any program may need.
var harmlessDevices = []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom"}

// engineDevices are the device files the engine may use: the NVIDIA driver's (/dev/nvidia0 and the
// other cards, nvidiactl, nvidia-uvm, nvidia-modeset and the nvidia-caps folder; what CUDA opened in
// a trace of llama-server) and /dev/null, /dev/zero, /dev/full, /dev/random and /dev/urandom. Not
// the rest of /dev: /dev/shm holds other programs' shared memory as plain files.
func engineDevices() []string {
	devs, _ := filepath.Glob("/dev/nvidia*")
	return append(devs, harmlessDevices...)
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// systemLibraries hold the program loader, the C and C++ libraries and the GPU driver's libraries
// (libcuda) on the distributions the bundle runs on: /usr/lib*, with /lib* as links into it or as
// folders of their own. systemFiles are what they read: the loader's cache and preload list, and
// /proc and /sys (the driver's and the CPU's information).
var (
	systemLibraries = []string{"/usr", "/lib", "/lib64", "/lib32", "/libx32"}
	systemFiles     = []string{"/etc/ld.so.cache", "/etc/ld.so.preload", "/proc", "/sys"}
)

// ownThreads: NVIDIA's driver (580; 530 does not) names its helper threads in cuInit by opening
// /proc/self/task/<tid>/comm for writing, with O_TRUNC, and fails when it cannot, with
// CUDA_ERROR_OPERATING_SYSTEM ("OS call failed or operation not supported on this OS"):
// llama-server then finds no GPU and runs on the CPU. Those files are below the engine's own
// /proc/<pid>/task, which does not exist before the engine does, and a Landlock rule names a file
// that exists: the engine starts through a launcher (launcher.go), the agent's own program, which
// adds that rule in the engine's process (the same process after exec; the folder opened as
// /proc/self/task, as procfs resolves it) before it starts llama-server.
// All of /proc writable would let an engine running as root write /proc/sys (core_pattern).
