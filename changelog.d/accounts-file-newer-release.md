---
section: Fixed
---

- **An older release no longer drops what a newer one wrote in the accounts file.** The file is
  written whole at every change, so a gateway or an `accounts` command from an older release, after
  a rollback or with an old binary left on the server, wrote it back without the keys it did not
  know: a consent or a setting was gone without an error. Such a file is now read and not written:
  accounts, keys and node tokens keep working, every change fails with a message saying why, and the
  gateway logs it at start. (gateway)
- **A guard's hold that the accounts file did not take survives a restart.** It was held in memory
  only; it is now also kept in `state_dir/unrecorded-holds.json` until the file takes it. (gateway)
- **The accounts file is read and written less.** A call that changes nothing (a sign-in again)
  writes nothing, the gateway's check for an operator's change parses the file only when its bytes
  changed, and an account is found by its id without a scan. (gateway)
