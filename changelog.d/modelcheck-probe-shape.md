---
section: Changed
---

- **Model-check probes in the shape of the traffic.** A secret reference can now carry a request
  shape (format `aisathome-modelcheck/2`): the tools, system prompt, sampling, `max_tokens` and
  template switches of a real request of the traffic nodes serve. The gateway's probes are then that
  request with the secret prompt, so a node that serves science can no longer tell a probe by its
  missing tools. Such a reference names its project, goes only to the nodes that project's requests
  reach, and comes beside the model's format-1 reference, which every other node keeps getting. `aisathome-node modelcheck shape` takes a shape (from a request body, or from the
  next request an agent sends it), and `modelcheck record -shape` records in it: greedy and streamed,
  probabilities asked for with `n_probs`. A probe that samples is judged with a flip rule for sampled
  answers; the cover share follows the probes' kind; the gateway warns once a day when the traffic no
  longer has the shape; a probe's answer that runs long is stopped at a random bound and judged
  instead of dropped; and a probe with tools shows on the operator's page as the node's last science
  request. Format-1 references, including the built-ins, work as before. (gateway, node)
