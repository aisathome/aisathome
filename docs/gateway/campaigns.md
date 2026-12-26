# Campaigns and external results

Part of [Running a gateway](../gateway.md).

A project's public record of what it ran and what came of it outside the network,
kept in the science database. What they mean for a project stays in its labels and its own code.

- A **campaign** is a named round of work (prove2me's trials): `id` (1-64 letters, digits, `.`, `_`,
  `-`), `title`, `status` (`preparing`, `running`, `finished`), `started_at`, `ended_at`, `labels`
  (as a task's), `text` (at most 4 KiB, line breaks allowed: for instance the project's closing
  words) and `items`, the things it works on (at most 200): `{id, title, url, role, labels}`.
- An **external result** is what an outside service said about a piece of the work (prove2me's
  verdict on a submitted proof): `source` (`prove2me`), `external_id` (the service's own id),
  `campaign`, `item`, `task` (the gateway task that produced it; all three optional), `url`, `state`
  (`pending`, `accepted`, `rejected`, `error`), `verdict` (the service's text, at most 1000 bytes),
  `labels`, `reuse`, `submitted_at` and `verdict_at`.
- A result's **`reuse`** says it was reached by reusing someone else's work, not the project's own
  (prove2me: an accepted submission whose proof is a theorem another user had already proved). It
  is `null` for the project's own work, else `{name, url, author, relation}`: the reused thing's name
  (at most 200 bytes, required), its page (under the project's `public_links`), its author (a public
  username on the outside service, 1-64 letters, digits, `.`, `_`, `-`) and how the result relates to
  it (a lower-case kind such as `same`, `part` or `import`). The writer sends it with the result. A
  later write without it keeps it, so a retry or a verdict from a writer that does not know the field
  never clears it; a `PATCH` sets, changes or clears it (`"reuse": null`).

Writes take the project's own key (401 without one, 403 with another project's):

```
PUT    /v1/projects/{id}/campaigns/{campaign}   create or replace the whole campaign: 201, or 200
                                                 with If-None-Match: * only create: 201, or 412 when it exists
PATCH  /v1/projects/{id}/campaigns/{campaign}   change the fields given; finish: {"status": "finished"}
DELETE /v1/projects/{id}/campaigns/{campaign}   remove it (409 while results refer to it)
POST   /v1/projects/{id}/results                create or update, by (source, external_id): 201, or 200
PATCH  /v1/projects/{id}/results/{result}       change its reuse or labels, by its public id: 200
DELETE /v1/projects/{id}/results/{result}       remove it
```

A result's `PATCH` takes `reuse` (an object, or `null`) and `labels` (the whole set), either or both;
its answer is `{"changed": ..., "result": ...}` without the external id. It corrects a result, or
backfills `reuse` on results recorded before the field, without the service's id, which only the
writer has.

A `PUT` with `If-None-Match: *` creates and never replaces: when the campaign exists it answers
412 Precondition Failed and changes nothing, even when the body is the same. The check and the insert
are one transaction, so of two such creates at once exactly one gets 201. A scheduled job that posts a
campaign under a name it computed uses it, so a second run never overwrites the first one's campaign.
Any other `If-None-Match` value is refused (400); without the header a `PUT` replaces, as before.

The writes are idempotent: the same body again answers 200 with `"created": false` (a result's
`PATCH`: `"changed": false`) and changes nothing (not even `updated_at`). The rules for times: a campaign that becomes `running` gets
`started_at` now unless it has one, one that becomes `finished` gets `ended_at` now unless it has one,
and one that is not finished has no `ended_at` (reopening clears it). A result that is not `pending`
gets `verdict_at` now unless it has one. A result with a verdict never goes back to `pending`: a late
retry of the submission changes nothing. A result's `campaign` must exist first. A project keeps at
most 1000 campaigns and 50,000 results (409 beyond).

**Campaigns that finish by themselves.** For a project with `campaign_auto_finish`, a task belongs
to a campaign when one of the configured labels has the campaign's id as its value (prove2me:
`trial` on its proof tasks, `campaign` on its submission tasks); a task without them, or made before
labels, belongs to none. Every 5 minutes the gateway finishes each `running` campaign of the project
that:

- has no task `queued` or `leased` (a submission is an ordinary task, so one still waiting keeps its
  campaign open),
- has at least one finished task (`done`, `failed` or `cancelled`),
- whose last task ended at least `idle_hours` ago, and
- has itself not changed for `idle_hours` (a campaign the project has just put back to `running`,
  by hand or with a new plan, is not finished under it).

Its `ended_at` is the last task's end (a done task's result `finished_at`, else when the task
ended), never before its `started_at`; `updated_at` is the time of the sweep. The log says
`campaign finished by itself`. A campaign that is `preparing` is never touched, and one that changes
between the sweep's read and its write is left for the next sweep.

A new task whose labels name a `finished` campaign of the project reopens it: `running`, no
`ended_at`, `started_at` kept (now if it had none); the log says `campaign reopened by a new task`.
A repeated create of an existing task reopens nothing; a create that replaces a cancelled task that
never ran (`repost_cancelled`, above) is a new task and reopens it. The sweep finishes the campaign again once
that work is over, with the new last end. The sweep and the reopen take turns, so a task created
while a sweep runs either keeps its campaign open or reopens it right after. A failed reopen is
logged and the task stands. `PATCH {"status": "finished"}` still finishes a campaign at once, for
instance with an `ended_at` of the project's choosing: an override the sweep never undoes (only a
new task reopens it).

A task whose `role` is one of `keep_finished_roles` never reopens a finished campaign: the campaign
keeps its status, `ended_at` and `updated_at` while that task waits, runs and ends. It is meant for a
step that follows finished work, such as prove2me's late resubmission of a proof the trial already
made (role `submit`); its verdict reaches the campaign as an external result, which never changes a
campaign's status. While a campaign is `running`, such a task belongs to it as any task does: it
keeps the campaign open and its end counts for `ended_at`. A task of any other role, or none,
reopens it as above (a late proof task is new work for the campaign).

Reads take no key for a project with `public_queue` (cached 15 s); another project's need its key:

```
GET /v1/projects/{id}/campaigns                  newest first (started_at, else created_at); limit (1-200, default 50), after
GET /v1/projects/{id}/campaigns/{campaign}       one
GET /v1/projects/{id}/results                    newest submitted first; campaign, item, source, state (comma-separated), limit (1-500, default 100), after
```

A campaign comes with its items in order and `results`, its results per state. The results list
comes with `counts` per state for the same filter without `state`, and `next` for the page after.

Everything they show is public, so everything is checked when written: ids and labels as a task's;
`title`, `text` and `verdict` refuse control characters, key-shaped strings (API keys, node tokens
`nt-…`, cloud and GitHub tokens, private keys) and e-mail addresses;
a `url` must be https, without query or fragment, under one of the project's `public_links`. A
result's `external_id` is in the writer's answer only, never in a read (a service's ids may let
others ask it about the submission, or who made it); its public `id` is `r-` and 16 hex characters
of a hash of `source` and `external_id`. Never in them: prompts, workers, node ids, operators,
accounts or keys.

**The science database.** `state_dir/science.db`, SQLite (WAL), with the schema's version in its
`user_version`; the gateway brings it up to date at start. A database that is damaged, or from a
newer gateway, stops the start with a message saying so, rather than losing records. The version
a commit's gateway writes is published as data in `gateway/science_schema.json`
(`science_schema_version`): a deployment reads that file at the code commit it deploys, to know
before a deploy or a rollback whether an existing database fits the build (the same version or a
lower one does, a higher one does not). A change that adds a migration raises the number in the
same change; a test fails until it does. Backups: the
data volume's snapshots hold it like any file (SQLite recovers its write-ahead log as after a
crash), and once a UTC day the gateway writes a clean copy beside it, `science-YYYY-MM-DD.db`
(`VACUUM INTO`), keeping the two newest, so every snapshot also holds a consistent copy that opens
on its own. To restore one: stop the gateway, replace `science.db` with the copy, delete
`science.db-wal` and `science.db-shm`, restore the accounts file from the same snapshot (a connector
request the copy holds as verified is finished against it at start), start it. The credit ledger
(`credit.json`) is not part of it: a claim made after the copy was taken may already have moved the
unclaimed account's pilot credit and hosts to the claimant there (the move is saved before the
claim's own records, so a crash or a failed write in between leaves it too), and a restore leaves
them with that person even if someone else then claims the restored BOINC user. An unclaimed account
(`cx:…`) that the restored accounts file has, whose pilots in the restored copy are marked
(`ledger_at`) with credit, but that has no entry in `credit.json`, was merged since:
move its credit back by hand while the gateway is stopped, or restore `credit.json` from the same
snapshot too. Credit added since the snapshot is then lost, except that of pilots the restored copy
has (ended, not yet marked), which the next passes add again. Tasks are not in it: they stay one JSON file each. A
failed read or write answers 503 "science records unavailable, try again" and logs `science
database failed` with the operation, the project and the cause (a full disk, a damaged file), never
a record's content.
