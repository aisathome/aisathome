---
section: Changed
---

- **A request whose node fails before any output is redone on another node, up to twice.** A
  non-streaming request, or a stream before its first chunk, whose node goes away, stalls or fails
  (a BOINC pilot being stopped, a spot instance taken back, a laptop closed) is redone on another
  node with the same routing (the model, the conversation's model, `min_node_ctx`, own nodes only)
  and charged to the daily budget once, for the attempt that answered; the failure counts show the
  failed attempt as `redone` (REDONE in `accounts node-failures`). A stream that already carried
  text ends with a retryable error event (`"type": "server_error"`, `"code": "node_failed"`, "try
  again") instead of stopping without one when its node went away, and for 5 minutes the node that
  failed is tried last for requests that repeat or continue the failed prompt, so a client's retry
  goes elsewhere. (gateway)
