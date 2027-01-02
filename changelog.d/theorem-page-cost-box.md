---
section: Changed
---

- **A theorem's page leads with what it cost.** The page of a prove2me leaf opens with a box: the
  output tokens as the figure, the prompt tokens after them, the median proof's output tokens to
  set them against and GPU-hours as one small line, then its record (when prove2me accepted it,
  which attempt proved it and in which trial, the leaf's id and its topics). Under it, "Help prove
  the next one" says what this proof took and how many proof tasks are waiting for a free GPU right
  now. The statement is in two sections, "In plain words" and "The statement in Lean", and a page
  without one says so plainly. `theorems.json` gains the median proof's output tokens (`costs.median.output`). (site)
