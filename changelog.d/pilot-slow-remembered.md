---
section: Fixed
---

- **A BOINC pilot on a card below the speed floor refuses the next tasks at once.** Each task on
  such a card ran the whole speed test again, minutes of the GPU at a few tokens/s, before it
  refused. The refusal is now remembered for 6 hours for that card, and the next tasks end with
  `slow` before they load the model; a pass forgets it. (node)
