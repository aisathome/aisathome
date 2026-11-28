---
section: Fixed
---

- **Redoing a request whose node failed: follow-ups.** An error event in the engine's stream is no
  longer passed on to the client: before any output the request is redone on another node (the event
  used to start a 200 stream and rule the redo out), after some text the stream ends with the
  gateway's retryable `node_failed` event alone. The node that failed is remembered before that event
  goes out, and also when the client leaves at once, so an immediate retry already avoids it; the
  retry is recognised by its whole prompt, also with a hidden secret in it, and a session that only
  shares a long system prompt is not taken for it. A node that failed a request does not redo it
  after reconnecting. A broken stream is charged for what reached the client, not for a tool call
  still held back by the safety check. A request whose relay fell behind the node is not redone (it
  ends with 503) and is charged once. The `redone` count is dated at the failure. (gateway)
