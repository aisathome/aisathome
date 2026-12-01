---
section: Security
---

- **A BOINC pilot's engine runs confined on Linux.** llama-server starts with `no_new_privs` and,
  where the kernel has Landlock, may run only its bundle and the system's libraries, read only the
  model, its key file, `/proc` and `/sys`, write in `/proc` only its own threads' files (NVIDIA's
  driver names its threads there; without it CUDA does not start), use only the GPU's and a few
  harmless device files, and create files only in a scratch folder in the task's folder. It starts
  through the node's own program, which confines itself and then becomes the engine. Before Landlock
  ABI 3 a seccomp filter refuses truncation, which Landlock does not yet control; from ABI 4 it
  binds only its own TCP port and connects nowhere; from ABI 6 it can signal no process outside its
  sandbox. The BOINC client's folder, the project folder and the volunteer's files are out of its
  reach. The sandbox fails closed: on a kernel with Landlock an engine whose sandbox cannot be
  applied does not start, and the task ends with the reason; a kernel without Landlock runs it with
  `no_new_privs`, and the log says so. (node)
