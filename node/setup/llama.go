// SPDX-License-Identifier: Apache-2.0
package setup

// LlamaBuild is an upstream llama.cpp release's files for one platform, pinned by SHA-256 and
// size. CI downloads and checks them (node/packaging/windows/fetch-llama) and the installer
// ships what they hold; the node never downloads code.
type LlamaBuild struct {
	Name   string    // what it is, for BUILD-INFO ("Windows x64, CUDA")
	GPU    Backend   // the backend it runs on
	Exe    string    // its program's file name
	Tag    string    // the release ("b12774")
	Commit string    // the commit the release was built from: the Linux bundle's (drift_test.go)
	Files  []Model   // the release assets, all unpacked into one folder
	Driver DriverReq // CUDA builds only
}

// llamaRelease is where the upstream release's assets are.
const llamaRelease = "https://github.com/ggml-org/llama.cpp/releases/download/"

// WindowsLlama is upstream's Windows x64 CUDA 12.4 build of the commit the Linux bundle builds
// (scripts/build-llama.sh), and the CUDA runtime DLLs it needs (cudart, cuBLAS). Checked
// 2026-11-11: the release's target commit, and the sizes and SHA-256 digests GitHub lists for its
// assets. The zips are flat: llama-server.exe beside its DLLs (ggml-cuda.dll, the CPU variants).
// b12323 (checked 2026-11-12 the same way) replaced b11146, b12342 (checked 2026-11-14: target
// commit 0fb8f15, the assets' digests) replaced b12323, and b12774 (upstream's v1.1.0; checked
// 2026-11-28: target commit 1715275, the assets' digests) replaced b12342; the CUDA runtime zip is
// byte-identical in all of them.
var WindowsLlama = LlamaBuild{
	Name:   "Windows x64, CUDA",
	GPU:    CUDA,
	Exe:    "llama-server.exe",
	Tag:    "b12774",
	Commit: "171527522610996f5f0acf12334e185156ca8f44",
	Files: []Model{
		{
			URL:    llamaRelease + "b12774/llama-b12774-bin-win-cuda-12.4-x64.zip",
			SHA256: "7c2f8e99f7ffe244e5cba92e6c2b65f1d04fbabe8d4eb304d3fa200778ccf8f3",
			Size:   357985904,
		},
		{
			URL:    llamaRelease + "b12774/cudart-llama-bin-win-cuda-12.4-x64.zip",
			SHA256: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
			Size:   391443627,
		},
	},
	Driver: WindowsCUDA124,
}

// LinuxVulkanLlama and WindowsVulkanLlama are upstream's Vulkan builds of the same commit, for AMD
// cards. Checked 2026-12-19: the release's target commit, the assets' sizes and digests; the Linux
// build needs glibc 2.34 and the system's Vulkan loader (libvulkan.so.1), and passed the model check
// on an RTX 4090 with both tiers' files. On an AMD card, the Linux build has since passed the speed
// test in a BOINC task (a Radeon Pro VII); the Windows build has not passed it on one yet.
var (
	LinuxVulkanLlama = LlamaBuild{
		Name: "Linux x64, Vulkan", GPU: Vulkan, Exe: "llama-server", Tag: WindowsLlama.Tag, Commit: WindowsLlama.Commit,
		Files: []Model{{
			URL:    llamaRelease + "b12774/llama-b12774-bin-ubuntu-vulkan-x64.tar.gz",
			SHA256: "75b7044df1232bd5bc78ffc753f14a5a44d9f3b5c67228b6103705c57084d02d",
			Size:   37166104,
		}},
	}
	WindowsVulkanLlama = LlamaBuild{
		Name: "Windows x64, Vulkan", GPU: Vulkan, Exe: "llama-server.exe", Tag: WindowsLlama.Tag, Commit: WindowsLlama.Commit,
		Files: []Model{{
			URL:    llamaRelease + "b12774/llama-b12774-bin-win-vulkan-x64.zip",
			SHA256: "d29a16265d26ef7598209caaf1a544cbfa6abe2858c24b0ce4ae6bff87a76f22",
			Size:   39160850,
		}},
	}
)
