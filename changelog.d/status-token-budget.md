---
section: Added
---

- **A project's status can state a round's budget in generated tokens.** An attempt in the status a
  science project posts may carry `used_tokens` and `budget_tokens` beside its minutes. The
  operations page shows them, estimates the end from whichever of steps, time and tokens runs out
  first, and the budget warning also fires at 80% of the tokens with under half the steps. A status
  without the two fields reads as before. (gateway)
