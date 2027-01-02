# The bridge (`aisathome-bridge`)

Part of [BOINC pilot app](../README.md).

The bridge joins the project to a gateway as its connector (`docs/gateway/connectors.md`, "Connectors and
pilots"). It runs on the project's host as the project's user, where BOINC's tools and the project
directory are (for example in a container from the server's own image), and holds the only connector
key. The gateway is the source of truth; the bridge mirrors it into BOINC:

| Every | What |
|---|---|
| 60 s | **Demand**: as many pilots as the gateway wants. For each, it creates the pilot at the gateway, writes the credential into the download directory as a per-work-unit input file with an unguessable name (`bin/dir_hier_path`, mode 0640) and runs `bin/create_work` with the pilot's id as the work unit's name, the model as a remote sticky file and the credential as file 1. Unsent work units the gateway no longer wants (newest first), and those whose pilot has less than `min_runway_hours` left, are cancelled (`bin/cancel_jobs --name`) and reported `cancelled`. If BOINC sent the work unit while it was being cancelled, the pilot is not ended: it is bound and reported when its result is over. If `create_work` fails, the pilot is ended and its credential removed only when the work unit really is not there (a timed-out `create_work` may have made it). The chat headroom comes as chat pilots, each assigned to one host of an opted-in BOINC user (below) |
| 10 s | **Binds and ends**: when BOINC sends a work unit, it tells the gateway the BOINC user, host and team (`result.userid`, `hostid`, `teamid`). Right after the bind it posts what BOINC says about that host (`POST .../pilots/{pid}/reported-host`, `reportedhost.go`): the plan class, app version and platform the result was sent with, the host's `os_name` and `os_version`, its cards (each type's model, count, memory and driver, from `host.misc` or `serialnum`) and the BOINC client's version, never the host's name, addresses or CPID. The gateway keeps it on the pilot's record for display only (reported, not checked). Best effort, at the end of the pass and within 5 seconds for all of its binds (those not reached go without, with a warning): a failed read or post is logged (a read refused for want of the grants above warns once) and never holds up the bind. When the gateway holds that host (or user) after one of its pilots was held (`docs/gateway/connectors.md`, "Held hosts"), the bind answers with the pilot already ended: the bridge logs it and counts it (`held_hosts_binds`), and leaves the work unit alone (the task cannot connect, ends idle, and its result is validated invalid; a cancel would not lower the host's quota in BOINC, since BOINC does not count a task the project aborts against the host); when the result is over, it reports the outcome (success, error, `expired` for no reply by the deadline, `cancelled`). A pilot with no work unit 5 minutes after its creation is reported `error` (the bridge stopped between the two steps). A pilot that BOINC sent but that never connected to the gateway is cancelled (`bin/cancel_jobs --name`) and reported `cancelled` 2 hours after BOINC sent it (`result.sent_time`; `unconnected_minutes`), or 6 hours after when its host never ran a task of the pilot's app (no earlier result of the app on the host with elapsed time; `first_unconnected_minutes`): the clock runs from the send, so such a host's download of the model counts, which takes 2 hours at about 15 Mbit/s. Its host vanished, is off, or holds it behind other work. Without this it would hold one of the connector's pilots until BOINC's deadline, two days later. The gateway already stopped counting it as supply 30 minutes after the bind. The credential is refused from the report on. If the host comes back, the client aborts the task at its next scheduler request when the project's `config.xml` has `<send_result_abort>` (`make_project` sets it). Without it, the task runs, cannot connect, and ends idle. A client that holds the task behind other work asks the scheduler only when it needs work or reports, which may be hours later; `<next_rpc_delay>` in `config.xml` makes every client ask at least that often, so the abort reaches it before the task starts and downloads the model |
| 60 s | **Credit**: for each successful result that waits for validation (every page of them, oldest first, so a backlog still in the gateway's hold never keeps later ones out), it asks the gateway for the pilot's credit and, once final (a day after the pilot's end, or the connector's `credit_hold_minutes`), writes it to `credit_dir/<pilot id>` (one number; written whole) and runs the validator (below) on that one work unit, which grants it. Whether a run granted is read from the database, not from its exit status; one that did not is logged with the validator's output and tried again on a later pass, at most every 10 minutes. A result the validator claimed but did not finish (a run killed between its writes) is never run again, since it could grant twice: it is logged ("stuck" in the status line) for a person to check the totals, as is a result another validator pass left inconclusive (BOINC never asks again for those; setting the work unit's `need_validate` to 1 by hand lets the bridge finish it). Validator runs in one pass start within 2 minutes; the rest wait for the next pass, so binds, reports and requests are not held up. Credit the gateway withheld is written as `withheld <reason>` (the reason in printable ASCII, at most 120 bytes), which the validator marks invalid. A file found on disk as a number (one an older bridge wrote, which wrote withheld credit as 0) is checked with the gateway once per run before the validator runs on it, and rewritten as `withheld` if the gateway withheld it; `zero_credit` writes 0 for every pilot (a bridge for a test gateway) but still passes `withheld` on, so a test bridge sees that path. **Results never reported, or failed**: with `grant_unreported`, a result whose host never reported it (BOINC timed it out at its deadline, outcome no reply, or saw the client detach) or reported it as failed (outcome client error: the task crashed, or was aborted on the host or by the project; BOINC writes such a result as invalid) and whose deadline is at most 14 days old gets its pilot's credit too: once the gateway's credit is final, more than 0 and not withheld, and the gateway's pilot was bound to the result's BOINC host and user (`GET .../pilots/{pid}`), the bridge runs `pilot_grant_unreported` (below) on that result, naming the BOINC host it checked, which grants it once. Withheld, zero or unknown credit, or a pilot of another host or user, grants nothing (asked again every 6 hours, in case the gateway's answer changes); a result such a run claimed but did not finish is never run again ("stuck"), as with the validator; the status line counts grants as `unreported_granted`. **Above the cap**: a final credit above `max_granted_credit` is not granted on either path (the validator or the grant program would grant only the cap and mark the result valid, and BOINC never looks at it again, so the rest would be lost): no credit file is written and neither program runs, one error is logged per result (pilot, credit, cap), the status line counts such results as `over_cap_waiting`, and the gateway is asked again every hour (and at once after a restart), so the result is granted in full once the cap is raised (the same for a credit file already on disk with a number above the cap; a claimed or inconclusive one is still reported as stuck). A never-reported or failed result leaves the bridge's 14-day window, and any grant with it: on its last day it is granted the cap, with an error logged, rather than nothing. Without `validator`, credit files are written as before |
| 10 s | **People's requests**: "Run on BOINC" calls `create_account.php` with the person's own address (the gateway passes on only one it knows is theirs or that they confirmed with a mailed code), the display name and the person's password hash (or, without one, the hash of a password derived from the request with the password secret, or without one the connector key, so a retry after a crash finds the same user) and, when the person accepted the project's terms of use on the form, `consent_flag=1` and `source=aisathome.org` (as a BOINC client sends them; BOINC then records the consent to the ENROLL consent type, and a project with `account_creation_rpc_require_consent` refuses a new account without them; BOINC records consent only while the ENROLL consent type is enabled and the project has its terms file, `TERMSOFUSE_FILE`; it writes the consent after the user, so if that write fails it answers -1, and the retry finds the user without consent, which BOINC's site then asks for at the first web login when `enable_login_mustagree_termsofuse` is on), then `am_get_info.php` for the user id and the weak (attach-only) key. An address that has a user already (BOINC's -137 or -207) is refused with the reason `email_taken`, and the account page offers to link that user with its password. A claim calls `am_get_info.php` with the account key the person gave, or `lookup_account.php` with the address and password hash they gave (a wrong password and an unknown address get the same refusal), then `am_get_info.php`. "Show my BOINC password" derives the password again and checks it with `lookup_account.php` for the address the request names. BOINC's refusals become the request's failure reason; a failed call (network, database, a wrong invitation code) is tried again 2 minutes later |
| 60 s | **Ban emails**: for each BOINC user the gateway lists (an account its operator banned with a rule, while the connector's `ban_notices` is on; `docs/gateway/connectors.md`, "Ban emails"), it reads the user's address (`user.email_addr`) and posts it to the gateway, which emails the rule and the appeal route once, to a real address only, and keeps no address. A user BOINC no longer has posts none. At most 2 a pass (one whose lookup or post failed waits 10 minutes, so it never holds up the rest), only for user ids as BOINC writes them, and only when `gateway` is https or plain http to the same machine. The log names the user id, never the address. A gateway from before ban emails lists none |
| 60 s | A status line in its log (open pilots by state, created, cancelled, bound, reported, requests answered, credit files, ban notices, errors) |

**The credential in the download directory.** A work unit's input files are plain downloads from
the project's download directory, by name, without authentication: that is how BOINC clients fetch
them. A pilot's credential lies there under a name with 128 random bits, so its name is its only
protection. The bridge therefore refuses to start (and `-check` fails) unless the project's web
server answers the download directory and its fan-out directories with something other than a
listing (Apache: `Options -Indexes`), and keeps the credential short-lived: it works only after the
bind, for one connection at a time, until the pilot ends or its deadline passes (60 hours), and an
unsent work unit is cancelled after about 6 hours. What remains: whoever learns the file's name (the
host it was sent to, the web server's access log, anything between the client and the server) can
connect with the credential after the bind; if they connect before the pilot does, they hold its one
connection and receive what the pilot would have (science, and people's chats once chat on pilots
is on and the BOINC user opted in to it on the account page; never personal data), and the pilot's credit goes to the BOINC user it was sent to. A
credential that the first connection redeems for a per-pilot secret only the real pilot keeps would
close that; it needs the node agent and the gateway, and is not built yet.

It reads the project's database (SELECT on `workunit`, `result` and `app`, only its own apps' work units, and on `user`'s `id` and `email_addr` for ban emails, and with `host_report` on `host`'s `id`, `rpc_time`, `os_name`, `serialnum` and `misc`, `app_version` and `platform`; for the reported host on `host`'s `id`, `os_name`, `os_version`, `serialnum` and `misc`, `app_version`'s `id`, `platformid`, `plan_class` and `version_num`, and `platform`'s `id` and `name`; give it a user with no
other rights, or it uses `config.xml`'s) and never writes it: BOINC's own tools make and cancel work
units. Its work units carry `create_work --batch <batch>`, and it looks only at its own batch, so a
test work unit made by hand, or a second bridge for another gateway (a staging one, with
`target_host` and `zero_credit`), share the project safely. Never give two bridges the same batch or
the same connector. It never logs a credential, an account key, a weak key, an address or a password
hash. The account RPCs take their parameters in the query string: the bridge calls them on the
project's own web server, which should keep those pages out of its access log.

A user made here without a chosen password gets one the bridge derives from the creation request
(never stored; "Show my BOINC password" on the account page asks for it). `password_secret_file`
(one line, at least 32 characters, made once and never changed) is what it derives them from, so a new
connector key leaves them as they are; without it the connector key is, and a new key makes them
impossible to show. Users made before the secret was set still show theirs while the connector key
stays the same.

```json
{
  "gateway": "https://api.example.org",
  "connector": "boinc",
  "key_file": "/run/bridge/connector.key",
  "project_dir": "/home/boincadm/project",
  "batch": 1,
  "model": {"url": "https://huggingface.co/<repo>/resolve/<revision>/<file>.gguf", "nbytes": 14252845984, "md5": "<32 hex>"},
  "web_url": "http://apache/project/",
  "invite_code_file": "/run/bridge/invite_code",
  "password_secret_file": "/run/bridge/password_secret",
  "db_dsn_file": "/run/bridge/db.dsn",
  "validator": "bin/pilot_validator",
  "grant_unreported": "bin/pilot_grant_unreported",
  "max_granted_credit": 150000
}
```

Optional: `pilot_gateway` (legacy, `wss://host/v1/node/connect`: repeated on each work unit's
command line for app versions before 1.04, whose `job.xml` names no gateway; remove it once those
are deprecated), `app` (`pilot`), `wu_template` and `result_template` (`templates/pilot_in`,
`templates/pilot_out`), `draft_wu_template` (`templates/pilot_draft_in`: a tier with a drafter, [tiers](bridge-tiers.md)), `target_host`, `deadline_hours` (60: the pilot's deadline at the gateway, after which its credential is refused),
`min_runway_hours` (54: the work unit's 48 h delay bound, a 4 h pilot and 2 h), `unconnected_minutes` (120, at least
10: how long after BOINC sent a pilot to a host that ran a task of its app before it may take to connect before the
bridge cancels it), `first_unconnected_minutes` (360, at least `unconnected_minutes`: the same for a host that never
ran one, whose client downloads the 13-14 GB model first; the download took 2 to 8 minutes in tests, 2 hours at
about 15 Mbit/s), `credit_dir`
(`project_dir/credit`), `zero_credit`, `poll_seconds` (10), `demand_seconds` (60), `grant_unreported`
(the grant program for results never reported or failed, below; without it they earn nothing in BOINC),
and the host report: `host_report` (off), `host_report_minutes` (5), `host_window_minutes` (15),
`plan_class_spec` (`plan_class_spec.xml`, relative to `project_dir`).

The host report (`hosts.go`) says why pilots may wait unsent. Every `host_report_minutes` the bridge
counts the hosts whose last scheduler contact (`rpc_time`) is in the last `host_window_minutes`: those
that run one of its pilots (`busy`), those idle that could (`eligible_idle`), and the others by reason:
`no_nvidia_gpu`, `integrated_gpu` (AMD's, when the plan class file has AMD plan classes), `gpu_memory`, `compute_capability`, `driver`, `platform` (no released app version
for its OS and the plan classes its card fits), `beta_only`. It logs them ("bridge hosts") and posts
them to the gateway (`POST /v1/connectors/{id}/hosts`), which shows
them in `/v1/stats/pressure` and names `no_eligible_hosts` from them. Counts only: no host, user or
address leaves the bridge. The card's memory and driver come from `host.misc` (BOINC 8.2 clients;
`serialnum` before) and the thresholds from `plan_class_spec.xml`. The database has no compute
capability, so it is judged from the card's name: an A100 (8.0), a Turing card (7.5) or a V100 (7.0)
fits only a plan class that sets both `min_nvidia_compcap` and `max_nvidia_compcap` and includes it, other
data-centre and older cards fit none, and a name it does not know passes as an RTX 30 or 40. Of the plan
classes a card fits, a host is held to the driver minimum of those with an app version for its platform. A host that contacted the scheduler and runs no pilot asked for
work and got none, or did not want GPU work: the database cannot tell those apart.
Without `validator` the bridge only writes the credit files; with it or `grant_unreported`,
`max_granted_credit` is needed (the cap on one result; the gateway caps a pilot's credit too: keep this one at least as high, since a result above it waits, ungranted).

```sh
go build -o aisathome-bridge ./boinc/bridge/cmd/aisathome-bridge
aisathome-bridge -config bridge.json -check   # key, database, tools, credit directory, no listing
aisathome-bridge -config bridge.json
```

Tests: `go test -race ./boinc/bridge/` (stand-ins for the gateway and BOINC);
`AISATHOME_BRIDGE_TEST_MYSQL='user:pass@tcp(127.0.0.1:3306)/empty_db'` adds the SQL against a real
MariaDB; `e2e/bridge_test.go` runs it against the real gateway with a real node agent as the pilot.
