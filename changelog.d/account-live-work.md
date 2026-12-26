---
section: Added
---

- **The account page shows what each node is working on and how fast, and keeps it fresh.** "Your
  nodes" has two new columns, for installer nodes and BOINC computers alike: Working on now (a
  science task by project and task label; people's requests only as a count, never their content)
  and Speed (the node's average output tokens per second over its last answers, not a live meter).
  The summary line adds up the working nodes' speeds. While the Contribute tab is in view, the
  table refreshes every 15 seconds from `GET /account/nodes/live`, which answers only for the
  signed-in account's own nodes; that tab loads one script file of the gateway for it, named in
  full in its CSP, and no page that shows a key, token or password once loads it. The Use tab now
  says what "my nodes" means for where your requests run (installer nodes, not BOINC computers)
  and warns an account without one before it picks "Only my nodes". (gateway)
