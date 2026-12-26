# Chat rules: operator terms

Part of [Running a gateway](../gateway.md).

On top of the rules above, a node serves people's requests (chat, agents, API calls)
only once its account has accepted the operator terms
(`gateway/chatrules.go`). Where a node runs makes no difference. Science (a
project's key) carries no personal data and is not affected. The requester's own nodes (not pilots)
are outside the rule.

- **Accepting** (2026-11-20: on by default, with an opt-out). **Creating a node** on the
  account page accepts the operator terms (section "Requests your node answers", approved on
  2026-11-19): the "Add a node" form says "By creating this node and running it you accept the
  operator terms (§6)" with a link, the new token's panel repeats it, and the creation records
  `operator_terms` with `via: "node-created"`. There is no pre-ticked box: the action is the
  acceptance. An account that switched to science only stays so when it adds a node. The account's
  button accepts too (`via: "account"`): accounts whose nodes came before 2026-11-20 get a banner,
  "Accept the operator terms to let your nodes answer chats", and their nodes stay science-only until
  they press it; nothing is accepted on their behalf. For a connector's user, the connector records
  it (`POST /v1/connectors/{id}/users/{user}/operator-terms`, below; BOINC: the ENROLL consent). A config node token counts as
  accepted if it names the version (`"operator_terms": "<version>"`). The version and
  time are recorded in the accounts file (`operator_terms`). Without an acceptance the node serves
  science only.
- **Versions.** The current version is `2026-11-19`. A new version needs a new acceptance. A version
  starting with `draft-` is accepted by nobody: while one is current, no node but the requester's
  own serves people's requests.
- **What your nodes serve** (2026-12-06): one setting per account for its nodes and its pilots
  alike (`serve` in the accounts file), "Science only" or "Science, chat and API". Its machines
  serve people's requests only with "Science, chat and API" **and** the current terms accepted
  (`servesChat`, the one rule every view and routing reads). Choosing chat and API on the account page
  accepts the terms (the form says so; `via: "account"`); "Science only" withdraws them, and chat
  stops within the call. Creating or linking a node chooses chat and API, under the line that says so,
  unless the account chose science only. A connector's record of the terms (BOINC's ENROLL consent)
  is an acceptance, not a choice: it never turns chat on. The withdrawal is recorded with its time; a
  connector's record of an acceptance from before it (or from before the account's own acceptance)
  changes nothing. Approving a node's link records the acceptance only once the link has the node's
  token: a link that expires during the approval leaves the account as it was. Science only holds
  with `chat_rules_off` too: a node of an account that has not chosen chat and API serves only its
  owner's requests, as its pilots do. With the rules off the forms show no terms: choosing chat, or
  creating or linking a node under the line "your machines serve science, chat and API", chooses chat
  and records no acceptance.
- **Migration** (accounts file `schema` 2): every account starts at science only, whatever its nodes,
  pilots or terms did before, and the account page asks it to choose ("We simplified this. Choose what
  your machines serve.", with the setting at the top) until it does (`serve_ask`); its acceptance of the
  terms is kept. An account with an API key whose box "Run requests through nodes operated by other
  people" was unticked gets "only my nodes", and the page says why until it saves that setting
  (`pref_from_keys`).
  A form from a page opened before (the per-key box, the old node preference, the old "Accept the
  operator terms") changes nothing; the old "Science only on my nodes" still chooses science only.
  `chat_on_pilots: false` (or `serve: science`) through the API withdraws the terms as the page does;
  `chat_on_pilots: true`, which once meant the pilots only, is refused (409) unless the account chose
  chat already: send `serve: chat`.

When the rule leaves no node free, a request waits for one as any request does and is never sent
elsewhere; after the queue time it gets a 503 that says why (`operator_terms`, or `science_only`
when only nodes whose operators have not chosen chat and API serve the model). The account page
shows, per connected node, whether it serves chat and why not. The sign-in page states the age
limit (18+) and the rule for people who chat (no personal data in chats); the account page
repeats the rule.

| Field | Meaning |
|---|---|
| `chat_rules_off` | turns the rule off. On by default; off only for a gateway whose nodes are all the operator's own (as `examples/gateway.json`, one local node), and in tests |
| `trusted_proxies` | the reverse proxies whose `X-Forwarded-For` the gateway believes (addresses or prefixes), besides loopback, which it always believes. The client address counts for the per-address node limit, email sign-in's limits and connectors' `allow_from`; from any other peer the header is ignored (once, from a private address, with a warning in the log). Behind Caddy in a container network, list that network (`"10.89.0.0/24"`) |
