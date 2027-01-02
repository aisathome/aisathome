---
section: Changed
---

- **A smaller Windows installer.** Qwen's and Muse's engines use the same CUDA runtime (cudart,
  cuBLAS); the installer now carries it once and installs it beside each engine, instead of
  twice. The build fails if the two engines ever pin different runtimes. (node)
