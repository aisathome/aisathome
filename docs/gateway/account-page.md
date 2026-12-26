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

"Your nodes" has two columns for what a node does now, for installer nodes and BOINC computers alike:
**Working on now** (a science task by its project and task label, linked to the project's page; people's
requests only as a count, "2 chat or API requests", never what was asked or answered, of which kind, or
by whom; "Nothing" when idle, a dash when not connected) and **Speed** (the node's average output
tokens per second over its last answers, at most 50, as the gateway timed them: an average, not a live
meter; for a BOINC computer, of its running tasks that take requests; a dash for a node that is paused or held). A BOINC
computer whose tasks are all paused, with no request left to end, shows as paused and does not count as working. The
summary line adds up the speeds of the nodes that are working. `GET /account/nodes/live` answers the same for the signed-in account's own nodes,
as JSON: `summary`, `working`, `total`, `speed`, and per row in `nodes` its `key` (the node id, or
`<connector>:<host>`), `status`, `badge`, `note`, `connected`, `science` (`text`, `detail`, `href`),
`people` (the count in words) and `speed`. It takes the session cookie and only a request from the
page itself (401 signed out; 403 from another site, for a closed account, or for a waitlisted one
without a computer; 503 when the account's BOINC computers cannot be read), is never cached and has no CORS header; it takes no parameters, so there is no
way to name another account's node. The Contribute tab with a table of nodes loads one script file of
the gateway (`/account/assets/account-live.<hash>.js`) that asks it every 15 seconds while the tab is
in view (4 requests a minute per open tab, each the reads of a page load without the page; it stops
while hidden, doubles its wait after an error up to 5 minutes, and stops when signed out) and
rewrites those cells as text. That tab's CSP names exactly that file and that request
(`script-src <public_url>/account/assets/account-live.<hash>.js; connect-src
<public_url>/account/nodes/live`); the Use and Account tabs load no script, and a page that shows a
secret once (a new API key or node token, a BOINC password) never loads this one. Without the script
the page is as it was loaded. The Use tab says what "my nodes" means for "Where your requests run":
installer nodes added with a token or confirmed after a link, never BOINC computers, and it warns an
account without such a node before it picks "Only my nodes".
