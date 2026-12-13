---
section: Security
---

- **A private key written on one line is redacted whole.** The placeholder for a private key block
  kept the block's first and last lines as its armour. When the block had no line breaks of its own
  (a JSON key file's escaped `\n`, an `.env` value) or key data on an armour's line, those "lines"
  held the key, and it reached the node. The placeholder is now built from the armour labels alone.
  (gateway)
