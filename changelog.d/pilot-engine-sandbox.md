---
section: Security
---

- **A BOINC pilot's engine runs confined on Linux.** llama-server starts with `no_new_privs` and,
  where the kernel has Landlock, may run only its bundle and the system's libraries, read only the
  model, its key file, `/proc` and `/sys`, use `/dev`, and write only a scratch folder in the task's
  folder; with Landlock ABI 4 (Linux 6.7) it binds only its own TCP port and connects nowhere. The
  BOINC client's folder, the project folder and the volunteer's files are out of its reach. A kernel
  without Landlock runs it with what it has, and the log says so. (node)
