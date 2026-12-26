# The account page

Part of [Running a gateway](../gateway.md).

The account page shows each node as online, busy, offline, probation, paused (by the
volunteer in the local node UI) or held (by a guard), with a generic reason only.

The page has three tabs, each a page of its own that works without a script: **Contribute**
(`/account`, the default and what an unknown `tab` shows: a summary line, "Your nodes", "What your
nodes serve" and the BOINC card), **Use** (`/account?tab=use`: today's tokens, the chat, "Where your
requests run", API keys) and **Account** (`/account?tab=account`: username, email notices, sign-in
and linked accounts, sign out). Only the open tab is rendered, and a form's answer lands on its own
tab. "Your nodes" is one table for installer nodes and for the computers attached through a
connector such as BOINC, one row per node, with what else the page knows about it (node id, work and
speed; a computer's recent BOINC tasks) under its Details. Once a linked connector account has run a
first task, its card is one line ("BOINC is set up") with the attach command, password and key
behind a disclosure. A link to a part that moved to another tab (`/account#keys`, `#routing`,
`#use`, `#username-card`, `#contact`) shows a note on the default tab that leads to it.
