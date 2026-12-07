---
section: Added
---

- **The BOINC pilot runs on Windows.** A `windows_x86_64` app version can be laid out
  (`boinc/app-version.sh --platform windows_x86_64`) from BOINC's pinned Windows wrapper, the
  Windows node, `boinc/job-windows.xml` and a new release asset, the Windows engine bundle
  (`aisathome-node-bundle-windows-amd64.tar.xz`, the pinned upstream llama.cpp CUDA build). On
  Windows the pilot completes the environment the wrapper leaves out, tells the wrapper's end by a
  handle, keeps the engine's key file to its owner, and runs llama-server at low integrity in a
  Job object of one process, with the task's account key and credential hidden from it, reached
  over a Unix socket that only the volunteer's account can use (a loopback port is not exclusive on
  Windows); it has no drain, since the wrapper ends tasks there at once. (node)
