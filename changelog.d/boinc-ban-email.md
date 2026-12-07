---
section: Added
---

- **A banned BOINC volunteer with a real address gets one email: the rule and how to appeal.**
  `aisathome-gateway accounts ban <id> "<rule>"` records the rule; each BOINC user linked to the
  account gets one plain-text line saying it was banned on that day for breaking that rule, that a
  person decided it, and that an appeal goes to contact@aisathome.org within 30 days (by the date),
  as the BOINC project's terms of use (§6) say. Holds never send it, a ban sends it at most once, and
  pseudonymous `nomail` addresses get nothing. The gateway keeps no address: the bridge reads it from
  BOINC's user table and posts it (`GET`/`POST /v1/connectors/{id}/ban-notices`), and the gateway
  sends it through its sign-in mail's SMTP server and logs only the BOINC user id. Off unless the
  connector's `ban_notices` is on; an account linked to a BOINC user can only be banned with the
  rule. (gateway)
