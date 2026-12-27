---
section: Added
---

- **Counting and credit per model.** A new `models` block in the gateway config sets, per model
  name, a `credit_factor` (above 0, at most 2; default 1) that multiplies the credit its answers,
  pilots' answers and replays earn, recorded as `credit_factor` in the usage record, and `count`:
  `"node"` meters a model the gateway's tokenizer does not fit from the node's reported counts,
  clamped and bounded by the gateway's own count of the same text, with `counted: "node"`, even
  when a tokenizer is loaded. Cached prompt tokens stay the
  gateway's decision, and only the speed check runs on such a model's answers. Models not named
  are counted and credited as before. (gateway)
