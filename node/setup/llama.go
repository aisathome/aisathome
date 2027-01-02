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

// The Muse family's engine: upstream's release b13681, the first with all of the DFlash fixes and
// Muse's tool-call parser (FamilyReq.MinLlamaBuild). The Windows installer ships its CUDA build beside
// the default family's engine (WindowsFamilyLlama); elsewhere a developer fetches one with fetch-llama
// (-build muse-linux-cuda and the others below) and names its llama-server in node.json
// (engine.llama_server). Checked 2026-12-27: the release's target commit
// and the sizes and SHA-256 digests GitHub lists for its assets.
const (
	museLlamaTag    = "b13681"
	museLlamaCommit = "1d113fe07aaf9ab8cd2348b386df10c6df711374"
)

// LinuxCUDA128 is what upstream's Linux CUDA 12.8 build needs of the driver: CUDA 12.8 GA's Linux
// driver, 570.26, on every card (its compute capabilities are not checked here, so no
// minor-version compatibility is claimed).
var LinuxCUDA128 = DriverReq{
	CUDA:      "12.8",
	MinDriver: "570.26",
	Hint:      "Update the driver (Ubuntu: sudo ubuntu-drivers install), then reboot.",
}

// The Muse family's builds: Linux CUDA 12.8 with its CUDA runtime (cuBLAS), Windows CUDA 12.4 with
// its runtime, and the two Vulkan builds. Each archive holds one folder of files (Linux) or is flat
// (Windows), as fetch-llama unpacks them.
var (
	MuseLinuxLlama = LlamaBuild{
		Name: "Linux x64, CUDA (Muse)", GPU: CUDA, Exe: "llama-server", Tag: museLlamaTag, Commit: museLlamaCommit,
		Files: []Model{
			{
				URL:    llamaRelease + "b13681/llama-b13681-bin-ubuntu-cuda-12.8-x64.tar.gz",
				SHA256: "1ba2852245ae961174b8ba04551446062ed22659da6a158b509431746ff86c0c",
				Size:   244420247,
			},
			{
				URL:    llamaRelease + "b13681/cudart-llama-b13681-bin-ubuntu-cuda-12.8-x64.tar.gz",
				SHA256: "2a06ccf7f64d8fd337fe950ca08296bf93de1cea2d5a4e15f3026a88dc94544a",
				Size:   594379398,
			},
		},
		Driver: LinuxCUDA128,
	}
	MuseWindowsLlama = LlamaBuild{
		Name: "Windows x64, CUDA (Muse)", GPU: CUDA, Exe: "llama-server.exe", Tag: museLlamaTag, Commit: museLlamaCommit,
		Files: []Model{
			{
				URL:    llamaRelease + "b13681/llama-b13681-bin-win-cuda-12.4-x64.zip",
				SHA256: "98072f27f30641342051c3da4216ef17243325549d8e0b2d89ba6d4ae634d013",
				Size:   392397297,
			},
			{
				URL:    llamaRelease + "b13681/cudart-llama-bin-win-cuda-12.4-x64.zip",
				SHA256: "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6",
				Size:   391443627,
			},
		},
		Driver: WindowsCUDA124,
	}
	MuseLinuxVulkanLlama = LlamaBuild{
		Name: "Linux x64, Vulkan (Muse)", GPU: Vulkan, Exe: "llama-server", Tag: museLlamaTag, Commit: museLlamaCommit,
		Files: []Model{{
			URL:    llamaRelease + "b13681/llama-b13681-bin-ubuntu-vulkan-x64.tar.gz",
			SHA256: "f09b0a991430c0335274bb9ebc33608119658c9f53f51f506c9b78522a7c7e93",
			Size:   29505467,
		}},
	}
	MuseWindowsVulkanLlama = LlamaBuild{
		Name: "Windows x64, Vulkan (Muse)", GPU: Vulkan, Exe: "llama-server.exe", Tag: museLlamaTag, Commit: museLlamaCommit,
		Files: []Model{{
			URL:    llamaRelease + "b13681/llama-b13681-bin-win-vulkan-x64.zip",
			SHA256: "72d6a5738ddfbd59f6682d13efef675646c78dc7bbb926c0a061e8a4b92b5351",
			Size:   31161222,
		}},
	}
)

// WindowsFamilyLlama is the CUDA build the Windows installer ships for model family f: each family's
// engine in a folder of its own (node.Layout.EngineProgramFor).
func WindowsFamilyLlama(f Family) LlamaBuild {
	if f == FamilyMuse {
		return MuseWindowsLlama
	}
	return WindowsLlama
}
