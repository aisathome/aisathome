// SPDX-License-Identifier: Apache-2.0
package setup

// LlamaBuild is an upstream llama.cpp release's files for one platform, pinned by SHA-256 and
// size. CI downloads and checks them (node/packaging/windows/fetch-llama) and the installer
// ships what they hold; the node never downloads code.
type LlamaBuild struct {
	Tag    string  // the release ("b12774")
	Commit string  // the commit the release was built from: the Linux bundle's (drift_test.go)
	Files  []Model // the release assets, all unpacked into one folder
	Driver DriverReq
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
