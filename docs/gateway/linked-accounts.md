# Linked accounts

Part of [Running a gateway](../gateway.md).

With `accounts` set on a connector, an active account's page offers, per connector:

- **Run on BOINC** (`create_link`): the connector makes a user for the person and the account is
  linked to it. The person gives the **email address** the BOINC user gets (the form says: "Our BOINC
  project will have this email. Use the same email as your other BOINC projects so your credit adds
  up": BOINC's cross-project id comes from the address, so stats sites and Gridcoin join our credit
  to the person's other projects only with the same one), a display name (default
  `aisathome-<6 hex>`: BOINC publishes names) and optionally a password (8+ characters, for BOINC
  Manager and BOINC's site; it changes the attach key, so it is chosen now). **Only an address the
  gateway knows is the account's goes to BOINC at once**, so nobody registers someone else's address
  on our project: the account's contact address (it comes only from a verified source: Google's
  verified address, GitHub's primary verified one, or an email sign-in's address), which the form
  starts with, or the address an email account signs in with (its keyed hash matches). Any other
  address gets a six-digit code mailed to it (when email sign-in is configured, under its send limits:
  per address, shared with sign-in, per account and per day); the form's values wait in memory, and
  the request is made only once the person types the code on the card (10 minutes, 5 tries; "Use
  another address" drops it; a mail the SMTP server refused is said on the card; a code taken when the
  request cannot be stored leaves the form confirmed). The address goes in lower case, as BOINC keeps
  it, so the code reaches the very address BOINC gets. Without email sign-in only a known address is taken, and a GitHub or
  Google account without a contact address is asked to turn it on first. An address at
  `address_domain` is refused. With `terms_url` set, the form has an unticked "I accept the BOINC project's
  terms of use" box linking to them, and the request is made only with it ticked; the request then
  carries `consent` to the connector, which passes it on (the BOINC bridge sends `create_account.php`
  `consent_flag=1` and `source=aisathome.org`, so BOINC records the consent to its terms, as a
  project with `account_creation_rpc_require_consent` asks of every new account). If the address has
  a BOINC user already, the connector says no with the reason `email_taken`; the card then says so and
  opens the claim with the address, to link that user with its password.
- **Claim a BOINC account** (`claim`), two ways. With the account's **email and BOINC password**: the
  gateway sends the address and BOINC's password hash (MD5 of the password and the lower-case
  address), never the password, and the connector looks the user up with them (BOINC:
  `lookup_account.php`); a wrong password and an unknown address get the same answer. The password
  proves the account is the person's, so the address needs no code. Or with the **full account key**
  (BOINC's authenticator, 32 hex digits, at the top of BOINC's "Account keys" page,
  `weak_auth.php`). Not the weak account key: BOINC means that one to be shared with whoever computes
  for the owner, so it proves nothing. The connector finds the user by the account key (BOINC:
  `am_get_info.php`). Either way it answers the user's id and attach (weak) key. Claiming a user
  linked to the same account again refreshes the stored attach key (BOINC changes the weak key with
  the password or the address).
- **Links from before real addresses** (made by "Run on BOINC" until 2026-12 with a **pseudonymous**
  address, `b<20 hex>@<address_domain>`, derived from the account with the session secret and never
  stored) still show, with that login and a hint: "This BOINC account uses a private address, so
  credit won't join your other BOINC projects", and the steps to change it: show the password (or
  use the one chosen then), sign in at the project, change the email in BOINC's account settings,
  then update the key here with the new email and the password (a claim of the same user, which also
  stops the hint). New links never get one. A claimed user's card says the person can log in there
  with their account key (stock BOINC accepts it in place of the password). (Stock BOINC's
  `am_set_info.php` is disabled, so the gateway has no `set_email` form and changes no address
  itself; the request kind stays in the schema, and one left from before is still listed to the
  connector.)
- The linked users with their **attach command** (`attach_command` with the stored key) and a Copy
  button, for a pseudonymous user made here the login, and, in the same card, the account's **pilots** (the newest 20:
  state, host, start, serve time, answers, credit and whether it is final). What pilots serve is the
  account's one setting, "What your nodes serve". "Run on BOINC" and "Already have a BOINC account?
  Claim it" show only while the account has no linked user of that connector; after that the same
  form is "Update the key".
- **Show my BOINC password**, for a user made here without a chosen password (the link records the
  `create_link` request and whether a password was chosen): a `show_password` request with the user's
  address, which the person types for a user with their own address (the form starts with the
  contact address; the gateway keeps none) and the gateway derives for a pseudonymous one; the
  connector derives the password it chose from that request's id, checks it with BOINC
  (`lookup_account.php` with the address and the password's hash, and that the key it returns is the
  user's) and answers it, or "not available" if the person changed it (or typed another address).
  With a real address BOINC's own password reset works too, and the card says so.
  The gateway keeps the answer in memory only, for at most 15 minutes or until a refusal or a new
  request for that connector, and the account page shows it once, with the login (the address the request named) and where to sign in to change the password or the address. Never written to
  the database or a log. At most 3 a day per account. Only the account page's own GET takes it (a
  HEAD, a form's answer or a new key's page do not). The bridge derives the password from its
  `password_secret_file` (boinc/docs/bridge.md), or without one from the connector key, and the address
  depends on `session_secret`: after rotating whichever the password came from, or `session_secret`,
  passwords of users made before can no longer be shown ("not available"). Links from before this have no `create_request` and no button.

A request waits for the connector (`GET …/requests`), which carries it out and answers (`POST
…/requests/{rid}`). What the connector sees per kind: `create_link` the `email`, `user_name`,
`own_email`, `passwd_hash` (MD5 hex of the password followed by the lower-case address, BOINC's
form; none: pick a password) and `consent` (true: the person accepted `terms_url`); `claim` the `account_key` to check, or the `email` and `passwd_hash`; `show_password` the `user`, the
`email` and the `create_request`; `set_email` (no longer made) the `user` and `email`. Never which account asked. A no is
`{"ok": false, "error": "<text the person sees>"}`, with `"reason": "email_taken"` for a `create_link` whose
address has a user already (kept with the failed request, `reason`, migration 8; other reasons are
ignored). Migration 8 also fails pending `create_link` requests with the person's own address (and
`set_email` ones) from before the address check, so no unchecked address reaches the connector after
the upgrade; the person asks again. Upgrade the gateway first, then the bridge: an older gateway
refuses the `reason` field, an older bridge a claim by password. An account has one open request per connector and
at most 10 a day; a connector at most 200 pending. Unanswered requests fail after 24 hours;
finished ones are deleted after 30 days. The page says while a request waits and why one failed
(the connector's text).

When the connector says yes, the user is linked (`create_link` and `claim` alike):

- only to an **active or waitlisted** account (a banned one gets no link, also if it was banned while
  the request waited). A waitlisted account may claim, run on BOINC, see its
  pilots and choose science only, and its pilots serve under it as any account's do; the waitlist
  still keeps it from the chat, the API and keys until it is let in;
- a user linked to the same account keeps its link with the new key;
- a user held by an **unclaimed** account is **merged**: all its links move, the account's probation
  starts at the earlier first-node time, what its machines serve stays the claiming account's (an
  unclaimed account cannot opt in), its operator
  terms carry over (the newer acceptance and the later withdrawal, an acceptance older than a
  withdrawal dropped), the pilot
  records and their daily credit move to it, and the unclaimed account is deleted. That user's
  connected pilots are dropped and reconnect within seconds as the account's nodes (the same
  records continue). A bind that came before the answer (the user's first pilot) is merged the
  same way;
- a user linked to **any other account** is not taken: the request fails ("linked to another
  AIs@home account"); the operator unlinks first if that is wrong.

Linking spans the accounts file and the science database; a crash between the two finishes on
the next sweep (a minute). **Privacy:** the gateway never stores a connector user's address. A
person's own address, the password hash and the display name live only in the pending request (or, while a code to
confirm the address is out, in memory for at most 10 minutes) and are blanked once
the connector answers (or the request fails); the account key of a claim is replaced by the
answer's attach key then, which leaves the request when it is done or failed, and the link keeps
the attach key (it can attach machines to that user and do nothing else). After each such write the
WAL is checkpointed and truncated, so it keeps no older copy. The records are in `science.db` (`connector_requests`, migration 3), backed up with it; the
database overwrites blanked values (`secure_delete`), and its daily copies blank the values of
pending requests and mark them failed (a restored one could not be carried out); verified ones keep
their answer's attach key, so a restored copy still finishes them. A WAL truncation that a reader
blocks is retried at the next sweep. Hardened, not airtight: the data volume's snapshots can still hold a request
that was open at that moment. The pseudonymous login shown on the page is derived from the session
secret: rotating it changes what the page shows, not the login the connector holds.
