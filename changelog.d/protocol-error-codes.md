---
section: Added
---

- **A node's errors carry a code.** An `error` frame now says why the request failed as a fixed
  code (`context_length_exceeded`, `engine_unreachable`, `engine_stalled`, `engine_stream_ended`,
  `engine_status` with the engine's HTTP status, `paused`, `cancelled`, `internal`), and `hello`
  and `welcome` list the optional features each side supports. The gateway goes by the code and
  reads the text only from nodes without one, so both reach the same category; the text is
  unchanged for older gateways. No new protocol version: older nodes and gateways ignore the new
  fields. (node, gateway)
