---
section: Fixed
---

- **Long non-streaming answers no longer fail.** A non-streaming answer was cut at 2 MiB as the
  engine streamed it, about 8,500 tokens. The gateway then counted the node as having sent "more
  output than requested", blamed it and redid the request on another node, which failed the same
  way. A non-streaming answer now has the same budget as a stream, set by its `max_tokens`. A node
  that sends more than that is still stopped, blamed and replaced. An answer that does not fit in
  the buffers its node shares is redone elsewhere without blaming the node. (gateway)
