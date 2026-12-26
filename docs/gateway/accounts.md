# Accounts (sign-in, self-service keys)

Part of [Running a gateway](../gateway.md).

An `accounts` section turns on sign-in with GitHub, Google and/or email, up to `max_keys` API
keys per account and a waitlist beyond the active-account limit. Set `file`, `public_url`,
`session_secret` (32+ characters) and at least one way to sign in; a provider is on when
both its client id and secret are set. `limits` (`rpm`, `concurrent`, `tokens_per_day`, as for a key)
are every account's limits, over its chat and all its keys together. `cookie_domain` (`aisathome.org`)
is the domain the session cookie is set for, so a chat on another host of that domain sees the
session; `chat_url` is where the pages' Chat link and a sign-in started from the chat
(`next=chat`) lead, and without it there is no such link:

| Provider | Fields | Redirect URI to register |
|---|---|---|
| GitHub (OAuth app, no scopes; `user:email` only with the user's opt-in) | `github_client_id`, `github_client_secret` | `<public_url>/account/callback` |
| Google (OpenID Connect, scope `openid`; `email` only with the user's opt-in) | `google_client_id`, `google_client_secret` | `<public_url>/account/callback/google` |

Only the provider's user id is stored: `gh:<numeric id>` or `google:<sub>`. No name or token, and
no email unless the user opts in to notices (below). Google's ID token is checked against Google's published keys (RS256, issuer,
audience, expiry, nonce) and the flow uses state and PKCE. The same person signing in with
GitHub and with Google gets two separate accounts. Manage accounts with
`aisathome-gateway accounts list|limit|close|open|add|activate|waitlist|ban|contacts|contact-clear|notice` (nodes: see
below); `list` with `-config` also shows the limits each account has and its weighted tokens
used today (UTC), the account page's number, from `state_dir/budgets.json`, and its use over all
time from the usage log (`usage_log`): requests (a retry on another node counts again), prompt +
completion tokens and the UTC day of the last request; "-" when there is no log. Run it as the
gateway's own user (in a container: `podman exec aisathome-gateway aisathome-gateway accounts
...`), otherwise the file may become unwritable for the gateway. `waitlist` holds an account
back until you `activate` it. The usage log names accounts by a pseudonym (an HMAC of the id),
never by their GitHub, Google or email id.

**The accounts file and an older release.** The file is written whole at every change. A gateway, or
an `aisathome-gateway accounts` command, from a release older than the one that last wrote the file
therefore reads it and does not write it: when the file has a higher `schema` or a key that release
has no field for, every change (a sign-up, a key, a node, a setting, a hold) fails with "the accounts
file is from a newer release and was not changed", and the gateway logs `ACCOUNTS FILE FROM A NEWER
RELEASE` at start. Accounts, keys and node tokens that exist keep working, and an email account signs
in. So after a rollback the gateway serves, and changes wait until the newer release runs again;
nothing the newer release recorded (a consent, a setting) is dropped from the file. What that costs
while the older release runs:

- A waiting account is not let in, and nobody new can sign up.
- **A guard's hold of a node is kept in memory only** (the log says `HOLD NOT RECORDED`): it holds
  until the gateway restarts, and the restart into the newer release forgets it. Read the log for
  such holds before that restart and set them again by hand afterwards.
- A connector link that was verified stays unfinished on the account page; the newer release
  finishes it when it starts.

This holds for a rollback to a release that has this rule. A release from before it writes the file
when it opens it, also for `accounts list`, and drops the keys it does not know.

### Contact address and notice

- **Opt-in.** Under the sign-in buttons is an unticked box, "Email me about important changes
  and outages". Its state travels with that one sign-in (the OAuth flow cookie, which the
  callback clears, or the pending email sign-in in memory), and only a same-origin form post
  carries it: `GET /account/login` never asks for an address. Ticked, GitHub's flow adds scope
  `user:email` and the gateway keeps the primary address if GitHub marks it verified; Google's
  adds scope `email` and the address is kept only if `email_verified` is true; email sign-in
  keeps the address as typed once the code or link proves it. Without a verified address,
  sign-in still works and the account page says that none was available. An unticked sign-in
  leaves an earlier choice as it is.
- **Stored.** `contact_email`, `contact_consent_at` and `contact_source` (`github`, `google` or
  `email`) in the account's record, nothing else. Never shown publicly (the account page shows
  it masked), never logged, never in the usage log, never sent to nodes. Turning it off on the
  account page deletes it at once; `accounts ban` and `accounts contact-clear <id>` delete it
  too. "Connect email" on the account page runs the provider's flow again with the scope, for
  the signed-in account only; an email account types its sign-in address instead, which must
  match the stored hash.
- **Writing.** `aisathome-gateway accounts contacts [id]` lists the addresses with consent time
  and source, for the operator to write from by hand. Nothing is mailed automatically.
- **Provider setup.** A GitHub OAuth app needs no change (scopes are asked per sign-in). For
  Google, add the `.../auth/userinfo.email` scope (non-sensitive) to the OAuth consent screen's
  data access.
- **Notice.** `accounts notice set "<text>"` (one line of plain text, at most 300 characters),
  `accounts notice clear`, and `accounts notice` to show it. It lives in the accounts file, so
  the running gateway shows it within seconds. The account and email sign-in pages show it as a
  banner with a Dismiss button (a cookie with the notice's id, so a new notice shows again).
  `GET /account/notice/chat` gives it in Open WebUI's banner format (v0.11.4,
  `GET /api/v1/configs/banners`): point that path of the chat at the gateway in the reverse
  proxy, and the chat shows it, dismissible, above the conversation. The text is escaped for
  Markdown and HTML, so it is shown as typed.

### Email sign-in (one-time code and link)

An `email` section inside `accounts` adds "Email me a code" (no passwords). All fields are
required:

```json
"email": {
  "smtp_host": "email-smtp.eu-north-1.amazonaws.com",
  "smtp_port": 587,
  "smtp_user": "<SES SMTP user>",
  "smtp_password": "<SES SMTP password>",
  "from": "AIs@home <noreply@aisathome.org>",
  "email_keys": [{"id": "2026-10", "secret": "<32+ random characters>"}]
}
```

- **What is stored.** Never the address: an email account gets a random id (`em:<hex>`) and
  `email_macs`, the normalised address as HMAC-SHA256 under a key of `email_keys` (still
  personal data). Normalisation: trim, lowercase, and for gmail.com/googlemail.com without
  dots and `+tag`. Version 1 takes ASCII addresses only (no NFC/IDNA needed; a Unicode
  domain can be typed in its `xn--` form). Codes and link tokens live only in memory, as
  SHA-256 hashes; a restart drops pending sign-ins.
- **Key rotation.** Put a new key first in `email_keys` and keep the old ones after it. A
  sign-in found under an old key is rewritten under the current one; drop an old key once
  the accounts that matter have signed in again (accounts still under it can no longer sign
  in by email).
- **The flow.** `POST /account/email` always answers the same and sets a 10-minute `pending`
  cookie; the mail goes out from a queue afterwards (SMTP with STARTTLS required). It holds a
  6-digit code and a link `<public_url>/account/email#t=<token>` (token in the fragment, so
  it never reaches a server log). The code or link works only in the browser that asked
  (the pending cookie), once, for 10 minutes; mail scanners opening the link change nothing.
- **Limits** (in memory). Sends: per address 1/minute, 5/hour, 10/day; per client 10/hour,
  30/day (rightmost `X-Forwarded-For` when the connection comes from loopback or a
  `trusted_proxies` peer; IPv6 per /64); 300/day in all. Wrong codes: 5 end an attempt; 20 per
  address in 24 h pause email sign-in for that address for an hour (a new code does not
  reset the count). Requests over a limit, for throwaway domains, or during a pause get the
  same answer and no mail.
- **Throwaway domains.** `gateway/disposable_domains.txt` is the CC0 list from
  [disposable-email-domains](https://github.com/disposable-email-domains/disposable-email-domains),
  embedded at build time. Refresh it with
  `curl -fsSL https://raw.githubusercontent.com/disposable-email-domains/disposable-email-domains/main/disposable_email_blocklist.conf | grep -E '^[a-z0-9.-]+$'`,
  keeping the header comment (update its commit and date).
- **SES.** Verify the sending domain (DKIM), request production access, and keep
  account-level suppression on (the default): SES then keeps addresses that bounce or
  complain on its suppression list, in clear. The privacy page says so.

## A chat front end (Open WebUI)

A key with `"forward_users": true` lets a trusted front end speak for its users: the gateway
takes the user from Open WebUI's `X-OpenWebUI-User-Email` / `X-OpenWebUI-User-Id` headers and
applies that user's limits (and, for signed-in accounts, the account's budget). Such a key is
accepted **only** on the private listener `frontend_addr` (e.g. `":8081"`), never on the
public one, so a leaked key can neither pose as other users nor be used as an ordinary key.
Point Open WebUI at `http://<gateway>:8081/v1` over a private network and never publish that
port. The front-end key's `only_operator` also binds the accounts it carries. Its `user_limits`
(`rpm`, `concurrent`, `tokens_per_day`, as for a key) are the limits of each user behind it who has no
account; without `user_limits` those users have none of their own. The front-end key's own `rpm` and
`concurrent` still hold for all of them together.

With accounts, Open WebUI logs users in from headers set by the gateway's
`/account/auth` (`X-Auth-Email`, `X-Auth-Role`). That is safe only if the reverse proxy
removes any client-sent copies of these headers and Open WebUI is reachable only through
that proxy; the deployment's Caddyfile does both, and its browser tests check it.
