---
section: Fixed
---

- **Replay checks no longer fail honest nodes on answers that reason and then call a tool.** When
  the first positions filled the comparison window and the answer turned to a tool call after
  that, the check required those positions to spell all the reasoning streamed before the call,
  and filed the answer as "probabilities do not spell the text". Text past the window is now left
  out as it is for an answer without a tool call. A mismatch is logged with its counts (never the
  answer's text). (gateway)
