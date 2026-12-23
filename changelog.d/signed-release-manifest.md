---
section: Security
---

- **Releases carry a signed manifest.** Each release has a `MANIFEST` (its version, the SHA-256 of
  its `SHA256SUMS` and installers, an expiry) signed with the maintainer's offline key in
  `MANIFEST.sig`, an OpenSSH signature that anyone can check with `ssh-keygen -Y verify`.
  `install.sh --node-release` now installs only a release whose manifest is signed by a release key,
  has not expired and names the `SHA256SUMS` it downloaded; it needs `ssh-keygen` (openssh-client).
  (node)
