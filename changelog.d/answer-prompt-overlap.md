---
section: Added
---

- **The usage record says how much of an answer copies its own prompt.** Each answer that can earn
  credit records `signals.copy`: its words, the words inside an 8-word run that also occurs in the
  prompt, and the longest such stretch; numbers only, no text. `accounts node-checks` sums it per
  node and compares each node's output length with other accounts' answers on the same traffic. It
  changes no credit. (gateway)
