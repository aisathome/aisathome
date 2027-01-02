# Changelog

What changed in each release, for people who run a node or use the API. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions are the git tags. Each
entry says where it applies: **(node)** needs the new release on your machine, **(gateway)**
and **(site)** are live on aisathome.org once deployed.

## [Unreleased]

## [v0.14.0] — 2027-01-02

This release adds a second model family for volunteers: Muse-Glimmer 1.5 30B, in three sizes for cards with 12, 16
and 24 GB of memory (the 24 GB one with a speculative drafter). A node installed with the Linux installer
(`--family muse`) or the Windows app (the setup page's model choice) can serve it, and BOINC volunteers who allow test
applications get it as new beta apps. Qwen stays the default everywhere; nothing changes for a node that does not
choose Muse. The node ships model-check references for the three Muse files, a BOINC task no longer serves from the
CPU when its engine could not use the GPU, automatic updates follow the node's own model family, and installed nodes
get a daily credit cap. The site gets a new home page, a shorter header and one table of which cards work. The Qwen
model files are the same as in v0.13.0, so an update of a Qwen node downloads nothing large.

### Added

- **BOINC apps and 12 GB plan classes for the Muse family.** The project template lists three apps,
  `pilot_muse_big`, `pilot_muse_std` and `pilot_muse_small`, with staging twins, and four plan classes
  for 12 GB cards (`cuda_small`, `cuda_small_bw`, `cuda_small_old`, `amd_small`, from 11,500 MiB). The
  no-tasks notice now counts a plan class only when the host may get one of its app versions: not
  deprecated, and released, or beta for an owner who runs test applications. A 12 GB card whose owner
  does not is still told it needs 16 GB while the 12 GB versions are beta. No Muse app version
  exists yet: it needs a pilot that serves the Muse family. (boinc)
- **BOINC pilots for the Muse tiers.** The bridge can run the Muse tiers, each in its own app like the
  Qwen tiers. A muse-big work unit carries the model and its DFlash drafter as two files kept on the
  volunteer's disk, with a disk need raised to 21 GB. The job files pass the drafter to the pilot,
  which ignores it for tiers without one. Qwen work units are unchanged. A tier with no MD5 for a
  file, or a muse-big tier without its drafter, stops the bridge at start with the reason. (BOINC)
- **The community page previews the message boards.** It lists the threads with the newest posts
  and, for each of the three boards, its number of threads and the date of its last post, with
  links to the BOINC project, where reading and posting still happen. The preview is a copy from
  the site's last build and says when it was read. A new block points to BOINC's team pages. (site)
- **Installed nodes have a daily credit cap.** The nodes of one account that connect to the gateway
  themselves are granted at most `max_node_credit_per_account_day` credit together per UTC day
  (default 1,800,000, the default of the pilots' cap per account and day; `-1`: no cap). Credit above
  it is not granted, and the usage record then keeps `metered_credit` next to `credit`. Credit
  already granted is unchanged. (gateway)
- **The Muse family in the Linux installer and its updater.** `install.sh --family muse` (and the one-line
  install, `sh -s -- --family muse`) installs a node that serves Muse-Glimmer 1.5 30B: the Muse tier for the
  card (muse-small from 12 GB, muse-std from 16 GB, muse-big from 24 GB with its DFlash drafter), from the
  release's `-muse` bundles, whose llama.cpp the installer checks. The generated `node.json` announces the
  tier's own roles, and the family is kept in `/etc/aisathome-node/model-family`, so updates by hand, by the
  one-line install and by the updater keep it; the updater takes the family's bundle and model pins. Muse
  bundles name their family in `BUILD-INFO`. Qwen installs are unchanged. (node)
- **Model-check references for the Muse model family.** The node ships a public reference for each
  Muse tier file (the 12 GB, 16 GB and 24 GB ones) on llama.cpp b13681, recorded on an RTX 4090, so
  `aisathome-node modelcheck` can check a Muse engine as it checks a Qwen one. (node)
- **Engine bundles for the Muse model family.** The release also builds llama.cpp b13681, the
  release Muse needs, as bundles of its own (`-muse` in the file name) for Linux (CUDA, older NVIDIA
  cards, Vulkan) and Windows (CUDA, Vulkan); the Qwen bundles keep their engine. Nothing installs
  them yet. (node)
- **A BOINC task can serve the Muse tiers, and never serves from the CPU.** The pilot takes any
  tier of `tiers.json` by its name or its file, with that tier's model name, role and context; a
  tier with its own drafter takes it from `--drafter`, checked against its pinned SHA-256 like the
  model. A Muse tier on an engine bundle older than the family's llama.cpp release is refused. At
  every start of the engine the pilot reads where it put the model: an engine that runs on the
  processor (CUDA did not start, or too few layers on the card) serves nothing. Before the task
  served it is postponed for an hour, with the reason; while it serves, a restart that lands on
  the processor pauses it at once and ends the task, for the credit of what it served. (node)
- **`/v1/stats` counts slots per role.** `model_slots` gives, for each role the nodes online announce,
  the slots and busy of the nodes that serve it, so a queue worker whose tasks ask for a second model
  can see that model's free node while the default model's slots are full. Counts only; every
  existing field is unchanged. (gateway)
- **Muse in the Windows app.** The setup page can set up the Muse family instead of Qwen (Qwen stays
  the default): the card's Muse tier (12, 16 or 24 GB cards), its model and, for `muse-big`, the
  drafter, each checked by SHA-256 and kept beside Qwen's model under its own name, then the speed
  test on the Muse engine. The installer ships llama.cpp b13681 for Muse in `engine-muse\` beside
  Qwen's engine, so an update keeps a Muse node's engine current. NVIDIA (CUDA) only. (node)

### Changed

- **Replay checks run on a busy network.** A replay took only a free slot that no waiting request
  could use, so with every node busy it almost never went out. Now, when too few reference nodes are
  free, the rest wait up to 5 minutes for the next slot their node frees, ahead of the requests
  waiting for a node, and keep it, as a model-check probe that stays does. One check waits on a node
  at a time. Failures filed by the earlier check that a node's probabilities spell its text, which
  wrongly failed answers that reason and then call a tool, are dropped once from the saved results.
  (gateway)
- **Guard holds are observe-only by default.** A guard still stops a node's answer that, for
  example, reads credential paths or pipes a download into a shell: the flagged call never reaches
  the requester. But a requester's own agent task can ask for the very file search a rule matches, and
  the hold then fell on an honest node: its pilot's credit withheld and its BOINC host held. With
  the new `guard_hold` key at `"observe"` (the default) a stop no longer holds the node, its pilot's
  credit or its host; the guard log records it as `observed`, and the ops page lists it under
  "Stopped answers" with a warning card for the node. `"hold"` restores the holds. (gateway)
- **Shorter header.** The header's links are now six, in this order: Science, Run a node, Network,
  Docs, Chat, Account. Community, Dev log and About moved to the footer of every page (the docs
  sidebar lists them as before). The links show in the header from 1200 px on docs pages (was
  1568 px) and from 1024 px on the home page and the account pages (was 1152 px); narrower windows
  keep the Menu button. (site, gateway)
- **A new home page.** It opens with "Volunteers’ GPUs prove theorems" and says whether a GPU is
  needed right now. Then: the proofs accepted so far and why a checked proof matters, the network in
  three groups (right now with the GPU slots busy, today, and since its first day), the top
  volunteers, "Contribute your GPU" as two cards (the BOINC project or our own installer), the dev
  log, "Use the model" and the community. The long installer text is on the Run a node page, as
  before. (site)
- **The network page is simpler.** The live strip shows nodes online, GPU slots busy, requests and
  tokens today, and the tokens since the day the counting started. "Pressure" is now "How busy is
  it": three charts (slots busy, the wait for a slot, the time to the first token) with one sentence
  in place of "p95", and one period menu in place of six buttons. The other measurements (science
  demand, the runners, Lean checks, the prompt cache, the numbers per hour) are all still there, in
  one block that opens on a click. (site)
- **Automatic updates follow the node's own model family.** A release now carries its tier table
  (`tiers.json`, covered by the signed manifest), and a node's updater compares only the models of the
  family it serves. When a release changes the network's default model, a node that never chose a family
  moves to it on its own if its card and disk fit; otherwise it waits for an update by hand. (node)
- **The operations page says its serve counts are nodes.** The line above the table of nodes now
  reads "Nodes allowed to serve: chats and API requests 4 · agents (tools) 4 ·
  science 10. Allowed, not free: a busy node still counts.", and the Nodes tile on the Now tab
  "Nodes allowed: chat 4 · agents 4 · science 10". They replace "May serve: 4 people's chats and
  API requests, ...", which read as a number of people or requests. The counts, `/v1/stats` and the
  page's `id="serve"` and `data-serve-*` attributes are unchanged. (gateway)
- **A BOINC task that finds no usable GPU says why in its log.** The task's log, which the result
  page shows, had only "the engine lists no GPU": the engine's own messages stay on the machine,
  as they name local folders. It now has one `gpu listing` line with what is safe to show: the
  kinds of devices the engine listed, the backends it loaded, the form of the device the client
  assigned, on Windows whether the engine's and the driver's libraries are in place, and the
  engine's own error when it is one of a fixed list (CUDA could not start, a library did not
  load), with files cut to their names. Nothing else changes: the task ends as before. (node)
- **`now.reach` counts the pilots on their way and a headroom, no longer every pilot the limits
  allow.** A runner pool sized by `reach` grew to `max_pilots` as soon as tasks were open, whoever
  took pilots: runners waited for GPUs that did not come. `now.pilot_slots` of
  `GET /v1/stats/pressure` is now the pilots created, bound and not connected yet, or disconnected,
  plus a connector's new `reach_headroom` (default 7, at least `unsent_buffer`) less the unsent
  ones, within the old limits; `reach` follows, one slot per pilot a machine takes. Every pilot the
  limits still allow is the new `now.pilot_slots_max`. `pilot_slots` is still 0 exactly when no
  pilot can come, and the pilots' demand is unchanged. (gateway)
- **Site polish.** The home page, the model settings and the Windows install page name the same
  16 GB example cards as the node overview (RTX 4080, 5070 Ti class); a sub-heading directly under
  a section heading in the docs gets more room above it; on the docs overview a short block beside
  a longer one ends under its own links instead of being stretched. (site)
- **One table of which cards work.** "What you need" on the node page now says, card by card,
  whether it runs in BOINC on Linux, BOINC on Windows, the Linux installer and the Windows app,
  with "untested" where no such card has run yet. The BOINC page has the same rows for BOINC, and
  now names the CPU (AVX2 with an NVIDIA card) and glibc (2.35 with an NVIDIA card, 2.34 with an
  AMD card) it needs. The home page's "Check my card" is now "Which cards work" and opens that
  table. (site)
- **A theorem's page leads with what it cost.** The page of a prove2me leaf opens with a box: the
  output tokens as the figure, the prompt tokens after them, the median proof's output tokens to
  set them against and GPU-hours as one small line, then its record (when prove2me accepted it,
  which attempt proved it and in which trial, the leaf's id and its topics). Under it, "Help prove
  the next one" says what this proof took and how many proof tasks are waiting for a free GPU right
  now. The statement is in two sections, "In plain words" and "The statement in Lean", and a page
  without one says so plainly. `theorems.json` gains the median proof's output tokens (`costs.median.output`). (site)
- **More proved theorems show their statement.** The stored statements now cover every proved
  theorem the site lists, 84 more than before: the Lean statement for all of them, and the statement
  in plain words and the topics where prove2me gives them. (site)

### Fixed

- **BOINC credit above the bridge's cap is no longer cut.** A pilot whose final credit is above
  `max_granted_credit` used to be granted only the cap, and the rest was lost. Such a result now
  waits ungranted, is logged once and counted as `over_cap_waiting` in the bridge's status line, and
  is granted in full once the cap is raised; a never-reported result is granted the cap on its last
  day in the bridge's window rather than nothing. (BOINC)

### Known issues

- **Muse on the installers is for NVIDIA cards.** The Linux installer and the Windows app support NVIDIA cards only,
  for either family; AMD cards run Muse (and Qwen) in BOINC. (node)
- **The Windows installer is about twice its old size** (about 800 MB): it carries the engines of both families, each
  with its own copy of the CUDA runtime. (node)
- **`aisathome-node diagnose` does not know the Muse engine yet.** On a Muse node its report names the Qwen engine
  folder and version. (node)
- **No card older than the RTX 30 series has run a node yet.** As in v0.13.0: the builds for them are packed, their
  speed is unknown, and on Windows they need NVIDIA driver 551.78 or newer. (node)
- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may warn when you
  download or start it. Check its SHA-256 against `SHA256SUMS`, then choose **More info → Run anyway**. (node)
- **Muse on BOINC is a test application.** Only hosts whose project preferences allow test applications get the Muse
  apps; results and credit count like any other. (node)

### Updating a node

A node installed with v0.13.0 updates itself within about 10 hours of the release; nothing to do. A node that should
serve Muse instead of Qwen:

**Linux:** run the one-line install with the family:

```
curl -fsSL https://aisathome.org/node.sh | sh -s -- --family muse
```

It keeps the node's settings, token and start at boot, and downloads the Muse file for the card (and the drafter on
a 24 GB card), each checked by SHA-256. Updates keep the family; `--family qwen` goes back.

**Windows:** on the node's setup page, choose Muse as the model; it downloads the Muse files beside Qwen's model and
runs the speed test on the Muse engine. To install fresh, download
`AIsAtHome-node-setup-v0.14.0.exe` (or `AIsAtHome-node-setup.exe`, the same file) and `SHA256SUMS`, check the hash
(`Get-FileHash AIsAtHome-node-setup-v0.14.0.exe` in PowerShell), and run it.

**BOINC volunteers** have nothing to install: the project publishes the new app versions and the BOINC client fetches
them. To get Muse tasks, allow test applications in the project preferences.

## [v0.13.0] — 2026-12-27

From this release on, a node installed with the Linux or the Windows installer updates itself: it
installs only a release whose manifest is signed with the project's release key, and rolls back when
the new release fails its speed test or does not connect. A Linux node can also be rolled back by
hand. NVIDIA cards older than the RTX 30 series are now taken by the one-line install and the
Windows installer as well as by BOINC, a BOINC task checks the NVIDIA driver before it loads the
model, and a node built from source can serve a second model family. In the gateway, the account
page and the operations page are split into tabs, the account page shows what each node is working
on, replay checks use a quorum of other volunteers' nodes as their reference, and credit can be set
per model. The site gets a community page, a leaderboard and a grouped FAQ. The default model files
are the same as in v0.12.0, so an update downloads nothing large, and no setting needs to change.

### Added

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
- **Project heartbeats, with an opt-in watchdog mail.** A project's scheduled job posts
  `POST /v1/projects/{id}/heartbeat` each time it runs; the operations page shows the latest of each
  name. A project's `heartbeats` config watches some of them: a health warning, and a mail to its
  `notify` address when it starts, once a day and when it clears, while one is late or reports a low
  lead with no campaign created since. (gateway)
- **Create-only campaign PUT.** `PUT /v1/projects/{id}/campaigns/{campaign}` with
  `If-None-Match: *` answers 412 and changes nothing when the campaign exists. (gateway)
- **The ladder's inputs per host class, observe only.** The operations page's "By host class" card
  and `aisathome-gateway accounts host-classes` show, per row, the largest account's share of the
  answers (never which account), the median duty cycle (the share of hours with an answer), the
  answers to prompts over 80,000 tokens, and whether the cell has the two accounts with answers of
  the ladder's first rung; the command also shows the accounts established 30 days back. Only ids
  in the form the gateway issues count as accounts' nodes and pilots. Nothing enforces a rung.
  (gateway)
- **Counting and credit per model.** A new `models` block in the gateway config sets, per model
  name, a `credit_factor` (above 0, at most 2; default 1) that multiplies the credit its answers,
  pilots' answers and replays earn, recorded as `credit_factor` in the usage record, and `count`:
  `"node"` meters a model the gateway's tokenizer does not fit from the node's reported counts,
  clamped and bounded by the gateway's own count of the same text, with `counted: "node"`, even
  when a tokenizer is loaded. Cached prompt tokens stay the
  gateway's decision, and only the speed check runs on such a model's answers. Models not named
  are counted and credited as before. (gateway)
- **Automatic posts on the operations page.** The Science tab lists a project's ten newest campaigns
  that a scheduled job created by itself (label `posted_by=replenisher`): when, status, items, run,
  and a voided mark for one the job gave up on. (gateway)
- **Roll a Linux node back to the release before.** Each install now keeps its programs in a folder
  of their own under `/opt/aisathome-node/releases/`, and keeps the release that ran before it.
  `sudo aisathome-node-rollback` installs that one again with its own installer, keeping the node's
  token and settings. An existing node moves to this layout at its next update. (node)
- **Nodes update themselves.** A node installed with the Linux or the Windows installer now
  installs new releases on its own: a service of its own checks every few hours, installs only a
  release whose manifest is signed by the project's release key, waits a random time of up to four
  hours, lets the requests in flight finish, and runs the release's own installer. If the new
  release fails its speed test or does not connect within 30 minutes, the node rolls back to the
  release before and does not try that one again. Releases that change the model are left for an
  update by hand. `aisathome-node updater off` turns it off (`status` and `now` too); the local page
  shows what it did. BOINC tasks and containers are not updated this way. (node)
- **A limit on how often one node token may connect.** Each node token, and each pilot's
  credential, gets a token bucket (`node_hellos_per_minute` and `node_hello_burst`, by default 8
  per connection the token may hold); a connection over it is answered 429 with `Retry-After`
  before the upgrade, so a node reconnecting in a tight loop costs the gateway little. The node
  agent's usual backoff handles it; the limit sits well above what honest nodes need. Refusals are
  logged once a minute per token, without the token, and counted on the operations page. (gateway)
- **A node built from source can serve a second model family, Muse-Glimmer-1.5-30B.** node.json's
  `engine.model_family: "muse"` picks one of three Muse tiers (12, 16 and 24 GB cards; the 24 GB
  tier always drafts with its own DFlash file), announces only the role `agent-muse` and needs
  llama.cpp b13681 or newer, which `fetch-llama -build muse-linux-cuda` fetches;
  `aisathome-node fetch-model` downloads and checks a tier's files. Qwen stays the default, and
  installed nodes, the Windows app and BOINC pilots are unchanged. See
  `docs/node-model-families.md`. (node)
- **NVIDIA cards older than the RTX 30 series in every way of running a node.** Cards of compute
  capability 7.0, 7.5 and 8.0 with 16 GB or more (Tesla V100, TITAN RTX, Quadro RTX, A100) were
  taken by the Linux BOINC app versions only. Now the one-line install (`node.sh`) takes the
  bundle for the machine's card, `aisathome-node-bundle-linux-amd64-cuda-old.tar.xz` for these,
  and again at every update; each bundle's installer names the other bundle to a card of the
  other kind. A machine with cards of both kinds is refused before anything is downloaded. On
  Windows the installer and the BOINC app run them with the one Windows engine, from PTX, which
  needs NVIDIA driver 551.78 or newer: the setup says so, and the BOINC app versions get plan
  classes of their own, `cuda_big_old_win` and `cuda_std_old_win`, with that driver minimum
  (`boinc/app-version.sh` refuses `cuda_*_old` for Windows). None of these cards has run a node
  yet; the speed floor of 12 tokens/s applies to them as to every card. (node)
- **The bridge's host report holds a host to its own platform's driver minimum.** A host whose
  card fits plan classes of several platforms was measured against all of them, so its reason
  could be another platform's. (bridge)
- **The BOINC pilot checks the NVIDIA driver before the model loads.** BOINC's scheduler skips a
  plan class's driver minimum for a host whose client reports no driver version, so such a host
  could get a task whose engine then failed with no word of the driver. The pilot now reads the
  driver from `nvidia-smi` and the card's compute capability from the engine's own listing of the
  card it was assigned, and checks them against the engine bundle's `BUILD-INFO` (every CUDA
  bundle, Linux and Windows): below the minimum, for example 551.78 for a card older than the RTX
  30 series on Windows, the task ends with the reason `driver`, a message that names the driver
  found and the one needed and how to update it, and is postponed for 6 hours. A driver it cannot
  read changes nothing. (node)
- **A community page.** [aisathome.org/community/](https://aisathome.org/community/) lists the places to
  ask, talk and report (the BOINC project's message boards, Discord, GitHub, Reddit, email) and
  which one to use for what. It is in the menu and the footer, and the message boards are linked
  from the home page, the FAQ, the about page and "Run in BOINC". The about page and `llms.txt` no
  longer say "no company": the terms name the maintainer's own holding company as the legal
  operator, which does not run AIs@home as a business. (site)
- **A leaderboard page.** [aisathome.org/leaderboard/](https://aisathome.org/leaderboard/) lists the
  volunteers with an aisathome.org username by credit (nodes, credit today, recent average, total),
  says how to appear, and links the BOINC project's own top participants, top computers and teams.
  The network page keeps the credit totals and links to it; its sentence on cross-project ids is
  gone. The home page gets "The network now" with the tokens processed today, the top five
  volunteers, a line above the headline naming the newest dev log post, and a community block.
  (site)
- **A proved theorem's page lists every attempt on its leaf.** Under "Every attempt on this leaf":
  each trial that tried the leaf before it was proved and the one that proved it, oldest first,
  with the trial, its scaffold, how the attempt ended and its output and prompt tokens, and under
  each its tasks in the order they finished with who served them. A comparison or bench run is
  named as such and not counted; a run recorded only as a whole says its split per task is not
  recorded; a leaf closed by reuse says it had no run. (site)

### Changed

- **The account page has three tabs and one table of nodes.** Contribute (the default) lists every
  node of the account in one table, installer nodes and BOINC computers alike, with a summary line
  on top and each node's details (id, work, a computer's recent BOINC tasks) one click away; Use
  (`/account?tab=use`) has today's tokens, the chat, where your requests run and API keys; Account
  (`/account?tab=account`) has the username, email notices, sign-in and linked accounts and sign
  out. Once a linked BOINC account has run a first task, the BOINC card is one line, with the attach
  command behind "Add a computer". `/account` has not moved, forms come back to their own tab, and
  old links such as `/account#keys` show a note that leads to the part's new place. (gateway)
- **The gateway and BOINC app docs are one page per part.** `docs/gateway.md` and
  `boinc/README.md` are now short indexes of the pages in `docs/gateway/` and `boinc/docs/`; the
  text moved unchanged, and old links still land on the index. (docs)
- **The capacity probe's code can no longer be read out with a pattern.** Its prompt now holds five to
  nine labelled codes in sentences drawn from many templates, and the question, also varied, names the
  label of the one wanted; an answer that gives another label's code fails. (gateway)
- **A node that never answers model-check probes fails the check.** A probe the node stalls on,
  leaves or lets run past its deadline now counts against it: with no passed check among its last
  25 attempts and at least `model_check.no_answer_fail` (default 3) such no-answers, its result is
  fail instead of unknown, held like any other fail when `withhold` is on. No-answers the gateway
  caused (a request that wanted the slot) never count. The model-check views show the node's
  no-answers beside the total. (gateway)
- **Replay checks can use other volunteers' nodes as the reference, and pay them for it.** With
  `model_check.replay.source` `quorum`, now the default and no longer refused, a science request a
  node served is sent again, at once, to `quorum_k` (2 to 6, default 2) nodes of other accounts,
  connector users and networks that the request itself could have gone to. Each replay earns its
  node credit exactly as an answer does: the gateway's own count of its prompt and output at the
  usual rates, the answer checks, nothing for a node without an account or of the requesting
  account, into the ledger or, for a pilot, its record with its caps. It is charged to no budget
  and counted in no statistic; its usage record has `replay_of`, and the operations page and
  `accounts replay-check` show the credit replays earned. Two replays agree only when they agree
  both ways. The checked node's credit is unchanged, and replays stay observe-only unless
  `withhold` is on. Replays stay off unless `model_check.replay` is enabled.
  (gateway)
- **The operations page has four tabs and opens with what needs the operator.** Now (the default)
  starts with "Needs you": a card per held node, held connector host, connected node with a failed
  check and health warning, each with its reason, since when and the link or button the page has
  for it, or one line when there is nothing; then a summary that links into the other tabs and the
  attempts running. Nodes and checks (`/account/ops?tab=nodes`) lists held nodes and failed checks
  first, then the nodes online and every check and rule as before; Science (`?tab=science`) has the
  runner, attempts, queues, candidates and heartbeats; Growth (`?tab=growth`) has the funnel. A
  tab's label counts what needs attention on it. `/account/ops` has not moved and is still for
  admins only on every tab, the page reloads itself on the open tab, "Clear hold" comes back to the
  tab it was pressed on, `?rates=` opens the tab with the speed what-if, and an old link such as
  `/account/ops#queue` shows a note that leads to the card's new place. No check or rule changed.
  (gateway)
- **The docs overview and the dev log read more easily.** [aisathome.org/docs/](https://aisathome.org/docs/)
  groups its pages by what you want to do (use it, science, run a node, about) and now also lists
  the science pages, the leaderboard, the network page and the dev log. The
  [dev log](https://aisathome.org/devlog/) shows the newest post as a card above a numbered, dated
  list, and every post ends with links to the posts before and after it and to the message boards,
  Reddit and Discord. (site)
- **The FAQ is grouped and shorter.** Its questions stand under "The project", "Contributing a
  GPU" and "Using the model", each answered in a few sentences with a link to the page that has
  the detail, and the page ends with where to ask. Every question keeps its link. The answers on
  cards follow the node pages: AMD cards run in BOINC only, older NVIDIA cards in BOINC on Linux
  today, and the slowest 16 GB card named is the RTX 5060 Ti. Mission points to the FAQ. (site)
- **A leaf's page reads the same whether it is proved or not.** The page of a leaf without an
  accepted proof now has the proof page's parts in the same order: a status line in plain words
  (being worked on now and in which trial, queued, not proved yet after how many attempts), the
  call to contribute, Statement, The proof with a facts box, and "Every attempt on this leaf" in
  place of "Runs". Each attempt, on both kinds of page, shows its outlines with what became of
  every hole and then its tasks in the order they finished, with who served them; an attempt
  still going on is shown as running. A proof page lists its tasks there only: the separate "The
  tasks" section is gone. (site)
- **"Run a node" opens on the one choice: attach the BOINC project, or install the node.** Then
  "Is my GPU needed right now?" with the science tasks waiting and the nodes online, one table of
  cards for both ways, and what runs on the computer. "Run AIs@home in BOINC" starts with the steps
  and has the same table. (site)
- **Card and task facts brought up to date.** 16 GB cards and AMD cards (in BOINC, on Linux and
  Windows) are named where the proof pages asked for 24 GB NVIDIA cards, a BOINC task serves for
  about 4 hours and then lets requests in flight finish, and the tables name only cards that have
  passed the speed test. (site)
- **The site's built-in copy of the node release is v0.12.0.** Pages without JavaScript, and pages
  shown while the gateway does not answer, now name the current release and its download sizes.
  (site)
- **"Working on now" on the prove2me page shows a trial's other leaves in place.** "+N more leaves
  in trial X" now lists them under the first eight, as the same live lines, and hides them again;
  without JavaScript it still links the trial's row. In a running trial's list, a leaf still going
  shows its output tokens once, against its cap where the trial states one. (site)
- **The prove2me Status block says "in progress" for a task a runner has claimed.** It used to say
  "running", which read as "on a GPU now" beside the GPU slots busy. One line under the counts says
  why more tasks can be in progress than slots are busy. (site)
- **One count of prove2me proofs on every page.** The headline, the charts, the trials, the costs
  and `theorems.json` now count every submission that prove2me's machine check accepted, the few
  that close their leaf with a theorem already proved on prove2me included, and say the proofs
  were done by AIs@home with the model. The cells for submissions and for reuses are gone; one
  sentence under "What the count means" says how many proofs are reuses. A reuse has no run, so
  the median cost of a proof's own tasks still leaves it out, and says so. (site)
- **The prove2me pages count cost in output tokens.** The science page, a leaf's page and a proof's
  page lead with the output tokens the model wrote and show prompt tokens (without cache re-reads)
  beside them; model minutes and GPU-hours leave the tables and tiles. The trials table has a
  "Cap per leaf" column in the unit each trial's record states, "Working on now" sets a leaf's
  output tokens against its cap where the records name it, the status block lists the open trials
  as a compact table, and the "Every leaf" scorecard counts open leaves as the headline does. (site)

### Removed

- **`aisathome-node modelcheck` no longer ships the two references recorded on llama.cpp b11146**
  (`qwen3.8-27b-iq4xs-b11146-rtx4090`, `qwen3.8-27b-q3kxl-b11146-rtx4090`), about 1.6 MB of the
  program. The node has bundled a newer engine since v0.5.0; an engine that old is checked against
  the nearest build's reference, b12342's for the big tier and b12323's for the standard tier. (node)
- **The gateway no longer takes a runner's status report, and the operations page no longer shows
  one.** `POST /v1/projects/<id>/status` is gone (it answers 405), with everything that was read
  from it: on `/account/ops`, the Runner, Attempts running, Queue, Finished and Candidates waiting
  cards, the "Contract ends" column of the nodes online, the runner tile of the summary, and the
  health warnings `no-status`, `status-stale`, `stalled`, `slow`, `budget`, `interruptions`,
  `ci-backoff`, `contract` and `candidate-waiting`. Nothing has posted that report for a long time,
  so those warnings only repeated old numbers under "Needs you". The Science tab keeps the task
  queue and the heartbeats; "Needs you" keeps held nodes and hosts, failed checks, and the warnings
  `no-nodes`, `no-chat-nodes` and `heartbeat`. `GET /v1/projects/<id>/status` still gives a
  project's key its active warnings, now without `received_at` and without `attempt` in a warning.
  A `status-<project>.json` left in `state_dir` is no longer read and can be deleted. (gateway)
- **The replay checks' trusted source is gone.** Their reference answers came from nodes the
  operator listed as trusted (`model_check.replay.trusted_nodes`, `trusted_accounts`), the last use
  of trusted nodes. The one source left is the quorum of other volunteers' nodes. `trusted_nodes`,
  `trusted_accounts` and `"source": "trusted"` (also per model) are accepted, ignored and named once
  in the log. `"source": "trusted"` turns the replay checks off, with a warning, until the source is
  set to `quorum`: replays never move to volunteers' nodes without that choice. (gateway)
- **The prove2me page no longer reads the old trial document.** It asked the website host for
  `/data/prove2me/current.json` every minute, a document the project's tooling no longer writes;
  "Working on now" comes from the gateway's trial campaigns and tasks alone. (site)

### Fixed

- **A BOINC task that failed or was aborted after its pilot served is still paid for what it
  served.** BOINC's validator only looks at tasks that came back successfully, so a task that
  crashed, or that the volunteer aborted, earned nothing in BOINC although the gateway had counted
  its work. The bridge's grant program (`grant_unreported`), which already paid tasks a computer
  never reported, now also takes a result its host reported as failed (a client error, which BOINC
  writes as invalid): once the gateway's credit for the pilot is final, more than 0 and not
  withheld, it is granted once to the BOINC computer and account the pilot ran on. A task that
  served nothing, or whose credit the gateway withheld, still gets nothing. Rebuild
  `pilot_grant_unreported` together with the bridge: the bridge now names the BOINC host it checked
  to the program (`--host_id`, required), and a bridge and program of different versions grant
  nothing until both are updated. (bridge) (boinc)
- **Replay checks no longer fail honest nodes on answers that reason and then call a tool.** When
  the first positions filled the comparison window and the answer turned to a tool call after
  that, the check required those positions to spell all the reasoning streamed before the call,
  and filed the answer as "probabilities do not spell the text". Text past the window is now left
  out as it is for an answer without a tool call. A mismatch is logged with its counts (never the
  answer's text). (gateway)
- **The community page reads properly on a phone.** Each row of "Where to go for what" is a block of
  its own on narrow screens (the last column was cut off), a missing space before "Problems and
  questions" is back, and the docs sidebar's About group lists the page. (site)

### Security

- **Releases carry a signed manifest.** Each release has a `MANIFEST` (its version, the SHA-256 of
  its `SHA256SUMS` and installers, an expiry) signed with the maintainer's offline key in
  `MANIFEST.sig`, an OpenSSH signature that anyone can check with `ssh-keygen -Y verify`.
  `install.sh --node-release` now installs only a release whose manifest is signed by a release key,
  has not expired and names the `SHA256SUMS` it downloaded; it needs `ssh-keygen` (openssh-client).
  (node)

### Known issues

- **A node installed before this release does not update to it on its own.** The updater comes with
  this release: update once by hand, as below, and the node installs later releases itself. (node)
- **No card older than the RTX 30 series has run a node yet.** The bundle and the Windows engine for
  the Tesla V100, TITAN RTX, Quadro RTX and A100 are built and packed, but their speed is unknown;
  the speed floor of 12 tokens/s applies to them as to every card. On Windows they need NVIDIA
  driver 551.78 or newer. (node)
- **AMD cards are in BOINC only.** The Linux installer and the Windows app support NVIDIA cards
  only. (node)
- **The second model family is for nodes built from source.** The installers, the Windows app and
  BOINC tasks serve the default family only. (node)
- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may warn
  when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose **More info →
  Run anyway**. (node)
- **The BOINC pilot's changes need new app versions.** A BOINC project serves them only once it
  publishes new app versions made with `boinc/app-version.sh` from this release's files. (node)

### Updating a node

A node installed with an earlier release has no updater yet, so this update is done by hand, once;
after it the node installs new releases itself (`aisathome-node updater off` turns that off).

**Linux:** run the one-line install again; it finds the installed node and updates it, keeping its
settings, token, model file and start at boot:

```
curl -fsSL https://aisathome.org/node.sh | sh
```

Or by hand:

```
u=https://github.com/aisathome/aisathome/releases/download/v0.13.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

The model files are unchanged, so nothing large is downloaded.

**Windows:** download `AIsAtHome-node-setup-v0.13.0.exe` (or `AIsAtHome-node-setup.exe`, the same
file) and `SHA256SUMS` from the release, check the hash (`Get-FileHash
AIsAtHome-node-setup-v0.13.0.exe` in PowerShell), and run it over the installed node.

**BOINC volunteers** have nothing to install: the project publishes new app versions and the BOINC
client fetches them.

## [v0.12.0] — 2026-12-24

This release adds a second CUDA engine bundle for Linux,
`aisathome-node-bundle-linux-amd64-cuda-old.tar.xz`, for NVIDIA cards older than the RTX 30 series
(Tesla V100, TITAN RTX and Quadro RTX, A100); BOINC app versions for those cards are made from it. A
Windows node can roll back its last update, a node's errors carry a code, and a BOINC task on a card
that ran out of memory is postponed with the reason instead of ending as an error. The rest is in
the gateway: more of the node checks on the operations page, a full-context probe in the model
check, and budgets in tokens for science projects. The engine (llama.cpp) and the model files are
the same as in v0.11.0, and the bundle for RTX 30, 40 and 50 cards is built from the same inputs, so
an update downloads nothing large. Nothing changes for a node that is already installed and serving,
and no setting needs to change.

### Added

- **The usage record says how much of an answer copies its own prompt.** Each answer that can earn
  credit records `signals.copy`: its words, the words inside an 8-word run that also occurs in the
  prompt, and the longest such stretch; numbers only, no text. `accounts node-checks` sums it per
  node and compares each node's output length with other accounts' answers on the same traffic. It
  changes no credit. (gateway)
- **An engine bundle for NVIDIA cards older than the RTX 30 series.** A release now also builds
  `aisathome-node-bundle-linux-amd64-cuda-old.tar.xz`: the same `llama-server`, compiled for compute
  capability 7.0, 7.5 and 8.0 (Tesla V100, TITAN RTX and Quadro RTX, A100), which the first bundle
  has no code for. `boinc/app-version.sh` pairs it with the new plan classes `cuda_big_old` and
  `cuda_std_old`, and the bridge's host report counts such a card once the project has those plan
  classes and an app version for them. The bundle for RTX 30, 40 and 50 cards is built from the
  same inputs as before and stays the same size. No such card has run a task yet: the speed floor of
  12 tokens/s applies to them as to every card. (node)
- **The installer names the cards its bundle was built for.** A card of another generation was told
  "RTX 30, 40 and 50 series" whatever the bundle held; the message now follows the bundle's
  `BUILD-INFO`. (node)
- **The model check can probe a node's full context once.** With `model_check.capacity`, a node's
  first request after it connects (on BOINC: once per host, agent version and model) is a prompt that
  fills its tier's context, with a random code early in it that the answer must give back. It shows
  that the card serves the tier's context, which a smaller model file on a smaller card cannot. The
  result, the prompt's size and the prefill time are on the operations page and in `accounts
  model-check`; it observes only, and `capacity.withhold` (off) would let a fail count towards the
  model check's withholding. (gateway)
- **The node checks by host class.** The operations page has a card "By host class", and
  `aisathome-gateway accounts host-classes` the same over days: answers, failed answer checks by
  rule, model-check verdicts, KL and flips, and output tok/s per model file, backend, OS, card
  memory, card and engine. Every class is reported, never checked, and chooses nothing; the
  command can join an operator's host file for what the gateway is not told (a pilot's OS and card).
  (gateway)
- **The gateway keeps the hardware class of each BOINC pilot's machine.** After a bind, the BOINC
  bridge posts what BOINC knows of the host (plan class, app version, platform, OS and version,
  each card's model, count, memory and driver, and the client's version) to a new connector call,
  `POST /v1/connectors/{id}/pilots/{pid}/reported-host`. The gateway stores it cleaned on the
  pilot's record and shows it as `reported_host`: reported by the connector, not checked, and used
  for display only. The host classes (the operations page's card "By host class" and `accounts
  host-classes`) read a pilot's OS, platform, plan class, app version, card and card memory from it;
  in the host file, a node's line still wins over it, and it over a host's line. Either side works
  with an older other side, and the offline command reads a science database from before it.
  (gateway) (docs)
- **A node's errors carry a code.** An `error` frame now says why the request failed as a fixed
  code (`context_length_exceeded`, `engine_unreachable`, `engine_stalled`, `engine_stream_ended`,
  `engine_status` with the engine's HTTP status, `paused`, `cancelled`, `internal`), and `hello`
  and `welcome` list the optional features each side supports. The gateway goes by the code and
  reads the text only from nodes without one, so both reach the same category; the text is
  unchanged for older gateways. No new protocol version: older nodes and gateways ignore the new
  fields. (node, gateway)
- **Checks and rules on the operations page.** A card lists every answer check (speed,
  reasoning budget, max_tokens) and the model check with its mode, its limits as the gateway
  loaded them, what it would catch, and over the last 7 days the answers checked and flagged with
  their distinct nodes and accounts. For the speed rule it adds a what-if at other rates, the share
  of answers inside the burst and the highest rate an answer needed; for the model check, the nodes
  checked and never checked and the probes never answered. `aisathome-gateway accounts rules
  [days] [-rates 150,200,250]` prints the same. Nothing changes a mode or limit. (gateway)
- **The prove2me pages show a running task's tokens against its budget**, for example "120k of
  360k tokens", in the table of every task and in each leaf's task table: what the task has written
  so far (the gateway's live count) against its label `budget_tokens`, which a scaffold that caps
  its tasks in tokens writes on each task. Nothing changes for a task without the label. (site)
- **A project's status can state a round's budget in generated tokens.** An attempt in the status a
  science project posts may carry `used_tokens` and `budget_tokens` beside its minutes. The
  operations page shows them, estimates the end from whichever of steps, time and tokens runs out
  first, and the budget warning also fires at 80% of the tokens with under half the steps. A status
  without the two fields reads as before. (gateway)
- **A Windows node can roll back its last update.** The installer keeps a copy of itself and of
  the last installer before it that set the service up, in `installers\` in the program folder.
  `aisathome-node rollback`, run as administrator, runs that previous installer silently; it
  keeps the settings, token, password and model, and running it again goes forward. Nodes
  installed before this release have nothing to roll back to until their next update. (node)

### Changed

- **BOINC credit becomes final 6 hours after a pilot ends, not 24.** The project's BOINC connector
  now sets a 6-hour hold; the gateway's default for a connector stays a day. The node pages and the
  credit, gateway and model check documents say so. (site) (docs)
- **The account page states each connector's own credit hold.** The hint under a connector's pilots
  said 24 hours whatever the connector's `credit_hold_minutes`. (gateway)
- **A late resubmission no longer reopens a finished campaign.** A project's `campaign_auto_finish`
  takes `keep_finished_roles`, task roles whose new tasks never reopen a finished campaign
  (prove2me: `["submit"]`). The campaign keeps its status and end date; when the project posts the
  submission's verdict as an external result, the campaign's result counts still go up. A late
  proof task still reopens its campaign. Without the setting nothing changes. (gateway)

### Fixed

- **A host's first BOINC task is no longer cancelled while its model still downloads.** The
  bridge cancels a pilot that BOINC sent but that never connected, and its clock runs from the
  send, so the client's download of the 13-14 GB model counts. A host that never ran a task of
  the pilot's app now gets `first_unconnected_minutes` (6 hours) instead of `unconnected_minutes`
  (2 hours, unchanged for hosts that ran one); at about 15 Mbit/s the download alone takes 2 hours.
  Such a pilot stops counting as supply 30 minutes after its bind as before, but holds one of the
  connector's `max_pilots` for up to 6 hours instead of 2. (bridge)
- **The model check reaches busy BOINC hosts.** A pilot whose slots are always busy, with requests
  waiting for it, used to get at most one probe prompt per connection. A due prompt now takes the
  next slot one of its requests frees after a random count of 0 to 4 finished requests (or after 30
  minutes), and waiting requests wait for it. A pilot's first request is a probe only one time in 5.
  (gateway)
- **The model check reaches BOINC pilots.** A probe no longer waits for requests that the node could
  not serve. A pilot is checked per BOINC host: the host's next pilot continues an unfinished check
  and inherits the host's result, and a probe due when a pilot connects is its first request, which
  waiting requests wait for. A host's pilots share one record (`host:<connector>/<host>` in
  `accounts model-check`, its latest pilot on the operations page); nodes that are no pilot are
  checked as before. (gateway)
- **A card that runs out of memory while the model loads says so.** When other programs held the
  card's memory, the engine failed to load the model three times and the task ended with "the engine
  kept failing before the pilot could serve (last: exit status 1)". The pilot now stops at the first
  such failure (CUDA or Vulkan), says how much of the card's memory other programs hold, and asks
  BOINC to postpone the task for an hour instead of ending it as an error. A slow card's message
  now reads the same way: what happened, what other programs hold, and what became of the task.
  (node)
- **On Windows, a BOINC task on a card below the speed floor is postponed, not failed.** Such a task
  used to end as an error, and BOINC then gave the computer fewer tasks a day. The client now shows
  "Postponed" with the reason and runs the task again when the card is due for its next test, as on
  Linux since v0.11.0. (node)
- **A BOINC project folder that is a link no longer stops the pilot.** When the project folder, or
  a folder above it, was moved to another drive and left as a link or a Windows junction, every
  task ended within seconds with "project folder: The system cannot find the path specified." The
  pilot now opens the folder as BOINC names it, still reads nothing outside it, and when the folder
  cannot be opened says to move it back or reset the project. (node)
- **The rules card counts what each rule can check.** The max-tokens rule's answers are only those
  the gateway counted itself; a live answer with thinking on counts for the reasoning budget even
  when it thought nothing; the speed what-if decides each rate as the check does, so the two agree
  at the exact limit; `accounts rules` skips an overlong usage log line instead of stopping. (gateway)

### Known issues

- **The bundle for older NVIDIA cards is new and untested on such a card.** It has been built and
  packed, but it has not yet run on a Tesla V100, a TITAN RTX, a Quadro RTX or an A100, so their
  speed is unknown; the speed floor of 12 tokens/s applies to them as to every card. It is for BOINC
  on Linux only: the Linux installer and the Windows app are for RTX 30, 40 and 50 cards as before.
  (node)
- **AMD cards are in BOINC only.** The Linux installer and the Windows app support NVIDIA cards
  only. (node)
- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may warn
  when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose **More info →
  Run anyway**. (node)
- **A Windows node installed before this release cannot roll back yet.** It keeps a previous
  installer only from its next update on. (node)
- **The BOINC pilot's changes need new app versions.** A BOINC project serves them only once it
  publishes new app versions made with `boinc/app-version.sh` from this release's files. (node)

### Updating a node

A node that serves today has nothing to do: the update is optional, and it changes neither the engine
nor the model.

**Linux:** run the one-line install again; it finds the installed node and updates it, keeping its
settings, token, model file and start at boot:

```
curl -fsSL https://aisathome.org/node.sh | sh
```

Or by hand:

```
u=https://github.com/aisathome/aisathome/releases/download/v0.12.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

The model files are unchanged, so nothing large is downloaded.

**Windows:** download `AIsAtHome-node-setup-v0.12.0.exe` (or `AIsAtHome-node-setup.exe`, the same
file) and `SHA256SUMS` from the release, check the hash (`Get-FileHash
AIsAtHome-node-setup-v0.12.0.exe` in PowerShell), and run it over the installed node. From this
release on, `aisathome-node rollback` goes back to the installer before the last update.

**BOINC volunteers** have nothing to install: the project publishes new app versions and the BOINC
client fetches them.

## [v0.11.0] — 2026-12-20

The speed floor is now 12 tokens a second after a long prompt, down from 20, and it is the same for the
installed node and the BOINC pilot, so more 16 GB cards can join. On Linux, a BOINC card below the floor
has its task postponed with the reason instead of ending each task as an error. The release adds two
assets, the Vulkan engine bundles that BOINC app versions for AMD cards are made from; AMD cards are new,
in BOINC only, and the installers are still for NVIDIA cards only. The engine (llama.cpp) and the model files
are the same as in v0.10.0, so an update downloads nothing large. Nothing changes for a node that is
already installed and serving, and no setting needs to change.

### Added

- **Engine bundles and BOINC app versions for AMD cards (Vulkan).** The release packs
  `aisathome-node-bundle-linux-amd64-vulkan.tar.xz` and `aisathome-node-bundle-windows-amd64-vulkan.tar.xz`
  from upstream llama.cpp's Vulkan builds of the pinned commit, checked by size and SHA-256. A bundle's
  `BUILD-INFO` names its backend (`backend=cuda` or `backend=vulkan`; none means CUDA), and
  `boinc/app-version.sh` pairs the `amd_big` and `amd_std` plan classes with the Vulkan bundle and
  every other class with the CUDA one. With a Vulkan engine the pilot picks the machine's AMD card,
  never its integrated graphics, and on Linux the engine's sandbox opens the render nodes
  (`/dev/dri/renderD*`) instead of NVIDIA's device files. The Linux bundle and the Windows installer
  do not use it. (node, boinc)
- **A machine with several identical AMD cards runs a BOINC task on each.** The pilot takes the card
  at the number the BOINC client assigned, and each card passes the speed test for itself. AMD cards
  that differ are refused. (node, boinc)
- **A Vulkan engine's speed test says in the task's log why a card is slow.** Around the test the
  pilot logs what the driver offers (`vulkan driver`), where the engine put its buffers (`engine
  memory`), the card's memory and load as the operating system counts them (`gpu use during the speed
  test`) and the speed after a short prompt. `boinc/README.md`, "AMD cards", explains the lines.
  (node, boinc)
- **The science database's schema version as data: `gateway/science_schema.json`.** The file holds
  the version a commit's gateway writes into `science.db`, so a deployment can check before a
  deploy or a rollback whether an existing database fits the build, without reading the Go
  source. A test keeps it equal to the number of migrations. (gateway)

### Changed

- **The speed floor is 12 tokens a second, was 20.** A card must write at least 12 tokens a second
  after a 32,000-token prompt. It is one number for the Linux installer (`install.sh`), the Windows
  app's setup and the BOINC pilot (`--min-tps`). A card that was refused between 12 and 20 passes
  when the install or the setup is run again with this release. A node that already serves passed
  the old floor and keeps its settings. (node, boinc)
- **On Linux, a BOINC card below the speed floor has its task postponed, not failed.** The pilot asks
  the BOINC client to postpone the task until the card is tested again (6 hours after a refusal), as
  BOINC's `boinc_temporary_exit` does. The client shows "Postponed" with the measured speed and the
  time of the next test, records no error, gives the GPU to other projects and fetches no GPU work
  from this project meanwhile. A task that served before the refusal ends at once, for its credit.
  On Windows such a task still ends as an error (see Known issues). (node, boinc)
- **The home page's science section is about prove2me only.** (site)
- **A trial's list shows a running leaf's progress.** On the prove2me page, a leaf that is still
  running or queued now has, under its result in its trial's list, the holes solved and the
  GPU-hours so far, as "Working on now" shows them; a leaf whose open tasks all wait reads
  "Queued", not "Running". (site)
- **The BOINC page and the FAQ say that AMD cards work in BOINC.** AMD cards with 16 GB or more get
  tasks since app version 1.13, without "Run test applications". It is new: one card, a Radeon Pro VII
  on Linux, has passed the speed test so far, and none on Windows yet. The installed node still
  needs an NVIDIA card. (site)

### Fixed

- **A BOINC task whose engine fails while serving says why in its summary.** An engine that gave up
  right after the readiness check ended the pilot with a summary without an error. Local paths are
  cut from the error in the summary and the log, which are public. (node, boinc)
- **Several identical AMD cards, a card behind integrated graphics, and the sandbox.** A card is no
  longer refused where the BOINC client counts integrated graphics too (the client's device number
  wraps around). A sandbox that shows another number of identical cards ends the pilot, since the
  number could then mean another task's card. On Linux the card's load is read from a card, never
  from integrated graphics beside it. (node, boinc)

### Known issues

- **On Windows, a BOINC task on a card below the speed floor still ends as an error.** The Windows
  client reads the stock wrapper's finish file before the postponement. BOINC then gives such a
  computer fewer tasks a day. (node, boinc)
- **AMD cards are new, and in BOINC only.** One card, a Radeon Pro VII on Linux, has passed the
  speed test so far, and none on Windows yet. The Linux installer and the Windows app support
  NVIDIA cards only. (node, boinc)
- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may warn
  when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose **More info →
  Run anyway**. (node)
- **The BOINC pilot's changes need new app versions.** A BOINC project serves them only once it
  publishes new app versions made with `boinc/app-version.sh` from this release's files. (node, boinc)

### Updating a node

A node that serves today has nothing to do: the update is optional, and it changes neither the engine
nor the model. Update if the speed test refused your card between 12 and 20 tokens a second.

**Linux:** run the one-line install again; it finds the installed node and updates it, keeping its
settings, token, model file and start at boot:

```
curl -fsSL https://aisathome.org/node.sh | sh
```

Or by hand:

```
u=https://github.com/aisathome/aisathome/releases/download/v0.11.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

The model files are unchanged, so nothing large is downloaded.

**Windows:** download `AIsAtHome-node-setup-v0.11.0.exe` (or `AIsAtHome-node-setup.exe`, the same
file) and `SHA256SUMS` from the release, check the hash (`Get-FileHash
AIsAtHome-node-setup-v0.11.0.exe` in PowerShell), and run it over the installed node.

**BOINC volunteers** have nothing to install: the project publishes new app versions and the BOINC
client fetches them.

## [v0.10.0] — 2026-12-19

The BOINC pilot now runs on Windows, and a pilot whose engine fails at start writes the engine's last
lines to the task's log, so a failure on a volunteer's machine says why. The node's state files survive a
crash or power loss mid-write, the diagnostics bundle redacts every credential the gateway issues, and
quitting the Windows tray asks whether to stop the engine too. The release adds a new asset, the Windows
engine bundle the BOINC pilot's Windows app versions are made from. The engine (llama.cpp) and the model
files are the same as in v0.9.0, so an update downloads nothing large. The gateway changes in this
release are already live on aisathome.org.

### Added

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
- **BOINC pilot credit counts on the site once it is final.** Within a minute of a pilot's credit
  becoming final (a day after it ends), the gateway adds that number once to its ledger: the
  account's today and total, the network page's totals and, with a username, the leaderboard and
  `/stats/` (`user.gz`, `host.gz`, `tables.xml`; at their next hourly rebuild). A pilot's answers still never count as a node's,
  withheld credit adds nothing, and the 150,000 cap per pilot stands. Each BOINC computer an
  account's pilots ran on is one host of that account in `host.gz`, with the ledger's own number.
  An unclaimed BOINC user's credit counts as anonymous and moves to the person's account when they
  claim it. Pilots whose credit was final before the upgrade are added at the first pass after it,
  as credit of that day. (gateway)
- **A BOINC task your computer never reported still gets its credit.** When the computer goes away
  before the BOINC client reports a pilot (it crashed, was rebooted into another system, or
  detached), BOINC times the task out and granted nothing, although the pilot had served. After the
  deadline, the bridge now grants the gateway's final credit for it through BOINC's own credit code,
  once, to the BOINC host and user the pilot ran for; withheld or zero credit still grants nothing.
  (boinc)
- **"Run on BOINC" asks you to accept the BOINC project's terms of use.** With the connector's
  new `terms_url` set, the form has an unticked box linking to the terms, and the BOINC bridge
  passes the consent to `create_account.php` (`consent_flag` and `source`), so BOINC records it
  and a project that requires consent for new accounts accepts them. (gateway)
- **"Show my BOINC password".** A BOINC account made with "Run on BOINC" without a chosen password
  now has one you can see: the button on the BOINC card asks the bridge, which derives the password
  it chose, checks it with BOINC and answers it. The page shows it once, with your login and where to
  sign in to change the password or the address; it is never stored or logged. At most 3 a day; once
  the password was changed on the BOINC site it is "not available". The bridge's new `password_secret_file` keeps those passwords
  through a new connector key. (gateway, bridge)
- **The BOINC pilot runs on Windows.** A `windows_x86_64` app version can be laid out
  (`boinc/app-version.sh --platform windows_x86_64`) from BOINC's pinned Windows wrapper, the
  Windows node, `boinc/job-windows.xml` and a new release asset, the Windows engine bundle
  (`aisathome-node-bundle-windows-amd64.tar.xz`, the pinned upstream llama.cpp CUDA build). On
  Windows the pilot completes the environment the wrapper leaves out, tells the wrapper's end by a
  handle, keeps the engine's key file to its owner, and runs llama-server at low integrity in a
  Job object of one process, with the task's account key and credential hidden from it, reached
  over a Unix socket that only the volunteer's account can use (a loopback port is not exclusive on
  Windows); it has no drain, since the wrapper ends tasks there at once. (node)
- **The task queue claims by campaign priority, and an operator can reorder it after posting.** A
  campaign (the value of a project's `campaign_labels`, else its `campaign_auto_finish` labels) can
  get a priority from -1000 to 1000, higher claimed first: after requeued tasks and before a task's
  own `order`. A campaign without a record ranks 0, so the claim order stays as before until one is
  set. A record without a number takes its class's default (trial 0, bench -100, probe -200; a
  `bench-` id is a bench), so trials go before benches. `PUT`/`DELETE
  /v1/projects/{id}/campaigns/{campaign}/priority` and `POST .../tasks/{task}/order` change it with
  the project's key and are logged with who and why. The harness's `queuectl` is the command line,
  and its slot gate sorts by the new order. (gateway, harness)
- **`/v1/stats/pressure` says what limits science now.** `now.limit` names the limit that binds
  while science tasks wait: the runner pool, workers that get no task, the slot gate while the
  pilots' demand asks for none, `max_pilots`, the spend cap, the mint rate, pilots no machine takes
  (by tier), a connector that stopped asking, or none. `now.limit_reason` gives one line with the
  numbers. `now` also has the counts behind it: tasks queued and leased, runner workers active,
  waiting at their gate and idle, and the pilots' demand summed over the connectors (needed,
  target, wanted, unsent and stale, bound, open, per tier). Public-queue projects only, as before.
  The network page shows the limit in one line. (gateway) (site)
- **Sessions per slot, measured.** The gateway measures how many science sessions one GPU slot
  serves (leased tasks over busy slots, 30-minute average, at most `sessions_per_slot`, and no
  more than now while workers wait at their slot gate). A connector with `sessions_per_slot_mode`
  `measured` sizes its pilots by it, times `target_utilisation` (0.85), and `reach` counts the same
  number. The default, `configured`, is unchanged; the demand answer, `now.pilots` and the log
  carry both modes' numbers so they can be compared first. (gateway)
- **The BOINC bridge reports its hosts.** With `host_report` on, the bridge counts the hosts that
  contacted the scheduler lately: running a pilot, idle and able to run one, or not by reason (GPU
  memory, compute capability, driver, platform, beta only, no NVIDIA card). Counts only. The
  gateway shows them in `now.pilots.hosts` and names `no_eligible_hosts` when pilots wait unsent
  and no idle host fits. (bridge) (gateway)
- **A page for running AIs@home in BOINC.** `/node/boinc/` gives the project URL to attach in BOINC
  Manager, what a task does and needs (Linux or Windows 10/11; RTX 50 cards on Linux only), how to
  join, and how BOINC differs from the standalone node. The home page, `/node/`, the FAQ, the docs
  and `llms.txt` link to it. The FAQ answers more questions (what AIs@home is, what a GPU needs,
  the science, Petals) and carries them as structured data; `llms.txt` takes its proof and
  pull-request counts from the build's records. (site)
- **A proved theorem's page shows the theorem as prove2me states it.** Each page under
  /science/prove2me/theorems/ now has the Lean statement (comments left out), prove2me's
  plain-language statement where it has one, the source paper's title and arXiv link, and its
  topics, from a snapshot of prove2me's public theorem pages that keeps only statements under its
  Apache-2.0 terms. With the paper known, the title and description name the result and its paper
  ("Lemma 3.3, <paper> – Lean 4 proof"). Each page has breadcrumbs (also as BreadcrumbList
  JSON-LD), links to the next newer and older proof and to the other proofs of the same Lean
  namespace, and its CreativeWork JSON-LD is based on the paper too. (site)
- **A project's own view of a running task lists its model calls.** `live.calls` in `GET
  /v1/projects/{id}/tasks/{task}` gives each counted call's end, time, model and the serving node
  as a pseudonym of the project, so a project can tell which node served which step. Never in a
  task list or a public view, and never a node id. (gateway)

### Changed

- **The account page is simpler: two settings instead of four, in three sections.** "You" (username,
  email), "Use AIs@home" (chat, today's tokens, API keys, where your requests run) and "Contribute"
  (what your machines serve, your nodes, BOINC with its pilots). **What your machines serve**,
  "Science only" or "Science, chat and API", is one setting for nodes and BOINC pilots alike;
  choosing chat and API accepts the operator terms, as before. It replaces the operator terms card
  and the pilots' own switch, which could contradict each other. **Where your requests run**, "Any
  node", "My nodes first" or "Only my nodes", is one account setting that every API key follows,
  requests with tools included; the per-key box "Run requests through nodes operated by other
  people" is gone. Every existing account starts at "Science only" and the page asks it to choose once;
  an account with a key whose box was unticked gets "Only my nodes", and the page says why.
  `PATCH /v1/account/settings` takes `{"serve": "science" | "chat"}` and answers whether the machines
  serve chat now (`serves_chat`); `chat_on_pilots: false` still chooses science only, but
  `chat_on_pilots: true`, which covered the pilots only, is refused unless chat is chosen already. Nodes are deleted with "Delete" (and a confirmation), their ids
  moved to a details line; numbers have thousands separators; "Claim" shows only before a BOINC
  account is linked, "Update the key" after. (gateway)
- **A 24 GB card can get the big tier for work the standard tier can do.** With pilot tiers, the
  demand used to ask for such work only in the standard tier, so a 24 GB BOINC host got the 16 GB
  model with the short context. The pilots it asks for now are shared between that tier and every
  larger one, one pilot per unit of work and never one in each tier, so a 16 GB card still finds
  standard pilots and no pilot is made twice. A chat pilot gets the largest tier its host has run a
  pilot of, and the BOINC bridge makes it in that tier's app. Big pilots left unsent while only
  16 GB cards ask for work no longer make the connector count as bringing no pilots. (gateway)
- **Chat headroom pilots go only to volunteers who opted in to chat.** The pilots a connector keeps
  for people's chats and API calls (`chat_headroom`) are now chat pilots, each made for one host
  that ran a pilot and whose user's account chose science, chat and API, and the BOINC bridge
  assigns each one's work unit to that host (`create_work --target_host`). A volunteer who signed up
  for science only no longer gets them; ordinary science pilots still go to any host. The demand
  counts chat pilots apart, in `chat`. The pilot validator now finds the pilot of a result BOINC
  made for assigned work. (gateway, bridge)
- **BOINC volunteers learn that the first task downloads about 15 GB once.** The credit page's
  "What runs on my machine?" and the attach steps on the account page say that the first task
  downloads the app and the model, can look stuck for 5 to 30 minutes while it does, and that
  later tasks start in about a minute. (site, gateway)
- **"Run on BOINC" makes the account with your real email address, so your credit adds up across
  BOINC projects.** BOINC's cross-project id comes from the address, so statistics sites and
  Gridcoin join our credit to your other projects only when the address is the same. The form asks
  for the address, starting with your verified contact address. An address the gateway already
  knows is yours (that one, or the address an email account signs in with) is used at once; any
  other gets a six-digit code by email first, so nobody can put someone else's address on our
  project. Without email sign-in configured, only a known address is taken. If our BOINC project
  already has an account with that address, the card offers to link it with its BOINC password,
  which goes to BOINC as its hash only. "Claim" takes the email and password as well as the account
  key. Without a chosen password the bridge still makes one, "Show my BOINC password" still shows
  it (type the account's address), and BOINC's own password reset works too. New links never get a
  made-up address; old ones keep it, and their card says their credit stays apart from your other
  BOINC projects, with the steps to change the address. The bridge answers `"reason":
  "email_taken"` for an address that has a user already (science database migration 8). (gateway)
- **A config key the gateway does not know stops it instead of becoming a default.** A misspelt
  setting (`state_dri`, `accounts.emial`) used to be ignored without a word; now the gateway does
  not
  start, a reload keeps the config in use, and the operator commands (`accounts`, `keys`) stop, each
  naming every such key by its path, never an API key or node token. `aisathome-gateway -config
  gateway.json -check` reads the file the same way and exits: run a new release with it against the
  config in use before replacing the running gateway. Removed fields that were accepted before
  (`min_trust`, `trust`, ...) still are. (gateway)
- **Every config key is in the docs.** `docs/gateway.md` now describes `gateway_id`,
  `max_nodes_per_token`, `default_max_tokens`, `max_max_tokens`, `first_chunk_timeout_seconds`,
  `idle_timeout_seconds`, a key's `tokens_per_day` and `user_limits`, and the accounts' `limits`,
  `cookie_domain` and `chat_url`; a test fails when a key is added without being named there. (docs)
- **The credit page answers BOINC crunchers.** It says that accounts on the BOINC project have a
  cross-project id (standalone nodes have none) and that Gridcoin comes later, after a whitelist
  vote; describes the replay checks, with withholding off by default; and adds short answers on
  why a task can show 0 credit, how BOINC credit relates to the site's, what a task runs on the
  machine, credit per hour, and held hosts with withheld credit. (site)
- **The prove2me pages are never built from an old copy of the records.** The site's build reads
  the gateway's public prove2me records and now fails, naming the URL and the cause, when it cannot;
  it no longer falls back on a copy committed to the repository, which was weeks old. A deploy that
  cannot reach the gateway leaves the site as it was. (site)
- **A proved theorem's page has a short title and a plain description.** Each page under
  /science/prove2me/theorems/ is titled with the theorem's name and "– Lean 4 proof" (or "– Lean 4
  theorem" for a reuse) in at most 60 characters, naming the leaf only where two titles would be the
  same. Its description is the theorem's name, then who proved it and when prove2me accepted it, in
  at most 155 characters. (site)
- **Quitting the Windows tray asks whether to stop the engine too.** **Quit tray** in the tray menu
  used to close the icon and leave the node running, so the GPU stayed busy with no icon to stop it.
  Now **Quit...** asks, as BOINC Manager does on exit: Yes (the default) stops the engine, which
  frees the GPU, then closes the icon; No closes the icon and the node keeps running; Cancel keeps
  it. When the engine cannot be stopped the tray says why and stays. The installer's `aisathome-tray
  -quit` still closes the tray without asking. (node)

### Fixed

- **"Only my nodes" and "Science only" hold everywhere.** A request already waiting for a node when
  its account saves "Only my nodes" no longer goes to someone else's node once a slot frees, nor
  waits past its deadline for a slot it stopped science for there.
  "Science only" now holds for nodes on a gateway with `chat_rules_off` too, as it did for pilots
  (creating a node there chooses chat, as the form now says), and choosing chat there no longer
  records an acceptance of operator terms the page did not show. A node
  link that expires while it is approved no longer leaves chat on for the account's other machines,
  and one approved just before a withdrawal no longer undoes it.
  A model served only by science-only nodes or pilots is refused as `science_only`, not
  `operator_terms` or probation. The BOINC card and its Run and Claim forms say what that
  connector's pilots serve, pilots of a connector without a card show in "Your other pilots" (on
  the waitlist too), and each Copy button copies its own attach command. (gateway)
- **An older release no longer drops what a newer one wrote in the accounts file.** The file is
  written whole at every change, so a gateway or an `accounts` command from an older release, after
  a rollback or with an old binary left on the server, wrote it back without the keys it did not
  know: a consent or a setting was gone without an error. Such a file is now read and not written:
  accounts, keys and node tokens keep working, every change fails with a message saying why, and the
  gateway logs it at start. (gateway)
- **A guard's hold that the accounts file did not take survives a restart.** It was held in memory
  only; it is now also kept in `state_dir/unrecorded-holds.json` until the file takes it. (gateway)
- **The accounts file is read and written less.** A call that changes nothing (a sign-in again)
  writes nothing, the gateway's check for an operator's change parses the file only when its bytes
  changed, and an account is found by its id without a scan. (gateway)
- **The BOINC bridge asks about a pilot the gateway does not know once an hour, also for an older
  credit file.** Checking a credit file written by a bridge from before "withheld" retried every
  five minutes for as long as the gateway answered 404; a new file already waited an hour. (bridge)
- **A BOINC pilot's runtime estimate is hours, not 526 days.** The work unit's `rsc_fpops_est`
  goes from 5e17 to 1.4e14, so the client estimates at most the pilot's 4 hours (3.5 hours on a
  host without a CPU benchmark, less on most) instead of months on a 2-day deadline. The pilot no
  longer pushes the client into running it ahead of the volunteer's other projects' GPU work or
  skews their work fetch, and hosts with other GPU work queued can now get a pilot.
  `rsc_fpops_bound` goes from 1e19 to 1e22 so the client's time limit stays far above a pilot's run.
  (bridge)
- **A guard gives the same tool call the same verdict every time.** The strings in a call's arguments
  were collected in Go's map order, which differs from run to run, and joined into one command text,
  where a line continuation joins a string to the next: a call with nested objects could be stopped
  on one run and pass on another. An object's strings are now taken by key. (gateway)
- **An unreadable model-check results file no longer switches withholding off for 3 days.** The
  gateway started afresh, which restarted the days of observing before `model_check.withhold` takes
  effect, so failing nodes were not held. With `withhold` on, it now stops at start and names the
  file; with it off it still starts afresh. (gateway)
- **A node with two models counts its slots once.** Its models share the node's slots, but
  `/v1/stats` added them up, and the node's status on the account page could not say busy until
  that sum was reached. Both now take the largest model's count, as routing already did. (gateway)
- **Long non-streaming answers no longer fail.** A non-streaming answer was cut at 2 MiB as the
  engine streamed it, about 8,500 tokens. The gateway then counted the node as having sent "more
  output than requested", blamed it and redid the request on another node, which failed the same
  way. A non-streaming answer now has the same budget as a stream, set by its `max_tokens`. A node
  that sends more than that is still stopped, blamed and replaced. An answer that does not fit in
  the buffers its node shares is redone elsewhere without blaming the node. (gateway)
- **State files survive a crash or power loss mid-write.** The node's config (`node.json`, which
  holds its token), its status file, the BOINC pilot's progress files, and the gateway's
  model-check and replay-check results and credit corrections were written through a fixed
  `.tmp` name and renamed without being flushed to disk. A crash could leave an empty or partial
  file, and two writers could write into each other's temporary file. Every one now goes through
  one writer that flushes first and gives each write a temporary file of its own. (node, gateway)
- **Whether a node's answer is guarded is decided under the routing lock.** The check that the
  answering node is the requester's own (whose answers are not guarded) read the node's routing
  state without the lock that the periodic sweep writes it under; it could race with a linked node
  being confirmed. (gateway)
- **A BOINC pilot whose engine fails at start says why.** llama-server's output went only to
  `engine.log` in the task's folder, which BOINC deletes when the task ends, so a host whose
  engine ended at every start left nothing but `exit status 1` on the result page. Before the
  pilot connects, each engine exit now adds the engine's last lines to the task's log, with every
  path cut to its file name; after it connects, the engine's output stays out of it. (node)
- **A reload names the settings it does not apply.** SIGHUP applies keys, node tokens, projects and
  connectors and read every other setting without using it, while the log said only "config
  reloaded". A reload that finds another setting changed now logs a warning naming those keys,
  which take effect at the next restart. (gateway)
- **Science capacity can grow past the GPUs online.** `GET /v1/stats/pressure` gains `now.reach`
  and `now.pilot_slots`. `reach` is the science sessions the open tasks could keep busy on the
  slots online plus the pilots the connectors can still bring: what is left under `max_pilots`,
  `mint_per_hour` and the spend cap, and pilots already on their way. A runner pool sized by
  `demand` (min(open tasks, slots online)) never grew beyond the GPUs online. Pilots were asked for
  only for the workers beyond those GPUs, so tasks waited while no pilot was wanted. A runner pool
  sized by `reach` grows until pilots are asked for. A connector brings no pilots in that count
  while it has not asked for its demand for 10 minutes. It also brings none for 3 hours after one
  of its pilots was left unsent for 30 minutes, unless a machine takes a pilot meanwhile. `demand`
  is unchanged. (gateway)
- **The site's build reads every record or fails.** Reading the gateway's prove2me records, it stopped
  at 20 pages of a list (10,000 tasks) or at a cursor seen before, and it left out a row it could not
  parse, then published history and GPU-hour totals with those records missing. It now reads up to
  200 pages and fails, naming the page and why, when a list cannot be read whole, so a deploy keeps
  the site it serves. The browser's live view still shows what it can read. (site)
- **A prove2me record and a leaf's page say "UTC" once.** Their "As of" line added UTC after a time
  that already ends in it. The site's build check now fails on a doubled UTC. (site)
- **The usage log's replay at start reads past a damaged line.** A line longer than 1 MiB stopped
  it without a word, so today's and all-time statistics and the history missed every record after
  it. Such a line, and one that is not a record, is now skipped and counted in the log, and a read
  error or an unreadable file is logged. (gateway)

### Security

- **The gateway and the node are built with Go 1.27.5.** Go 1.27.4 has six standard library
  advisories that reach the gateway's code and that 1.27.5 fixes. Five let a peer make a server
  spend memory or processor time: in `net/http`
  ([GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052),
  [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051),
  [GO-2026-7037](https://pkg.go.dev/vuln/GO-2026-7037)), `mime/multipart`
  ([GO-2026-7039](https://pkg.go.dev/vuln/GO-2026-7039)) and `encoding/json`
  ([GO-2026-7038](https://pkg.go.dev/vuln/GO-2026-7038)). The sixth is about confidentiality:
  with [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049), an `https://` proxy that a `net/http`
  client sends its requests through could read the content of HTTPS requests, after a plain HTTP
  request to the same host went through it. That concerns a gateway or node whose outgoing
  requests are set to go through such a proxy; one without a proxy is not affected by it. The Go
  modules are unchanged. (gateway, node)
- **The diagnostics bundle redacts every credential the gateway issues.** `aisathome-node diagnose`
  used to hide only an account node's token; now a token of a node without an account, a pilot's
  credential, an API key and a config node token are redacted too, by the gateway's own grammar,
  and so is a token kept in `token.env` beside `node.json`, in any form. (node)
- **A private key written on one line is redacted whole.** The placeholder for a private key block
  kept the block's first and last lines as its armour. When the block had no line breaks of its own
  (a JSON key file's escaped `\n`, an `.env` value) or key data on an armour's line, those "lines"
  held the key, and it reached the node. The placeholder is now built from the armour labels alone.
  (gateway)
- **Public task text refuses a node token without an account also when it is glued to a word.**
  The check matched an account node's token (`nt-n-…`) right after a letter or digit, but a token
  of a node without an account (`nt-a-…`) only after a word boundary. (gateway)

### Known issues

- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may warn
  when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose **More info →
  Run anyway**. (node)
- **The BOINC pilot's changes need new app versions.** A BOINC project serves them only once it
  publishes new app versions made with `boinc/app-version.sh` from this release's files. (node, boinc)

### Updating a node

**Linux:** run the one-line install again; it finds the installed node and updates it, keeping its
settings, token, model file and start at boot:

```
curl -fsSL https://aisathome.org/node.sh | sh
```

Or by hand:

```
u=https://github.com/aisathome/aisathome/releases/download/v0.10.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

The model files are unchanged, so nothing large is downloaded.

**Windows:** download `AIsAtHome-node-setup-v0.10.0.exe` (or `AIsAtHome-node-setup.exe`, the same
file) and `SHA256SUMS` from the release, check the hash (`Get-FileHash
AIsAtHome-node-setup-v0.10.0.exe` in PowerShell), and run it over the installed node.

## [v0.9.0] — 2026-12-06

v0.8.0 was tagged but never published, so this release comes after v0.7.0 for every node. A node
that updates from v0.7.0 also gets everything in
[v0.8.0](https://github.com/aisathome/aisathome/blob/main/CHANGELOG.md#v080--2026-11-29): llama.cpp
b12774 (upstream's v1.1.0) on Linux and Windows, a local page that says when a newer release is
out, and an update that keeps the node's engine address, local UI setting and start at boot. New
here: the BOINC pilot is hardened. Its engine runs confined (`no_new_privs` and, where the kernel
has it, Landlock), answers only its own pilot and starts only after its model file's SHA-256
checks, and a work unit can no longer choose the pilot's gateway, engine or model. A Linux node
suspended while it starts runs again after resume. The gateway can replay science answers on
trusted nodes to check them, holds the BOINC host of a held pilot, and no longer drops a node when
a client leaves as its request goes out. The engine and the model files are the same as in v0.8.0.

### Added

- **A BOINC pilot whose engine finds no GPU in its sandbox ends at once.** The pilot lists the card
  again in the engine's sandbox; when CUDA does not start there, the task ends within a minute
  with the reason `no_gpu` in its log and summary (when the listing cannot run there at all,
  `sandbox`), instead of running the engine on the CPU and failing the speed test an hour later.
  (node)
- **Replay checks of science answers.** With `model_check.replay` on, the gateway replays some of the
  science requests that already asked for probabilities as cover, to a trusted node of the same model
  (the operator's own, configured in `trusted_nodes` or `trusted_accounts`). The replay is greedy,
  32 tokens, with `n_probs` 20. The gateway compares the two answers by the model check's rules and
  feeds them into its verdict. The checked node gets no extra request.
  - People's chat and API requests are never replayed.
  - Requests are kept in memory only, bounded per node and in all, and never written.
  - Replays take only free slots and never cross tiers.
  - Each node's rate is weighted by risk.
  - `replay.cover_share` lets science ask for probabilities more often.
  - Results are on the ops page and in `accounts replay-check`, with what the replays cost.
  - The checks have their own KL limit and their own `withhold` switch (off; after 3 days of observing,
    a failing node is held).
  - A quorum of untrusted nodes as the reference is designed and its selection and judgement tested,
    but refused until replays to volunteers' nodes earn credit. (gateway)
- **A held pilot holds its BOINC host, and withheld credit is invalid in BOINC.** When a guard or
  the model check (with withholding on) holds a pilot, the gateway also holds the BOINC host it ran
  on for the connector's `hold_hours` (default 72; 0: until cleared; `hold_users` holds the BOINC
  user too): the host's other pilots end, and a pilot BOINC sends it meanwhile is ended at its bind,
  so it serves nothing and earns nothing. The holds are kept in the accounts file, shown in
  `accounts nodes`, on the ops page and, in plain words, on the volunteer's account page, and lifted
  by `accounts node-clear <pilot>` or `accounts host-clear`. The bridge now writes withheld credit as
  `withheld <reason>`, and the pilot validator marks such a result invalid instead of valid with 0
  credit, so BOINC counts it against the host. (gateway)

### Changed

- **Model-check probes in the shape of the traffic.** A secret reference can now carry a request
  shape (format `aisathome-modelcheck/2`): the tools, system prompt, sampling, `max_tokens` and
  template switches of a real request of the traffic nodes serve. The gateway's probes are then that
  request with the secret prompt, so a node that serves science can no longer tell a probe by its
  missing tools. Such a reference names its project, goes only to the nodes that project's requests
  reach, and comes beside the model's format-1 reference, which every other node keeps getting.
  `aisathome-node modelcheck shape` takes a shape (from a request body, or from the next request an
  agent sends it), and `modelcheck record -shape` records in it: greedy and streamed, probabilities
  asked for with `n_probs`. A probe that samples is judged with a flip rule for sampled answers; the
  cover share follows the probes' kind; the gateway warns once a day when the traffic no longer has
  the shape; a probe's answer that runs long is stopped at a random bound and judged instead of
  dropped; and a probe with tools shows on the operator's page as the node's last science request.
  Format-1 references, including the built-ins, work as before. (gateway, node)
- **The Discord link goes to the project's server.** The Discord icon in the header and the link on the
  home page lead on to the AIs@home Discord server instead of a "coming soon" page. (site)

### Fixed

- **A node suspended while it starts runs again after resume.** The suspend hook only counted
  the node as running when llama-server was fully up, so a suspend while it was still starting
  (for example soon after a previous resume) stopped it and left it down after the next resume.
  Now the node starts again after resume when either of its services was up, starting,
  reloading or restarting; a node you stopped yourself still stays stopped. Updating the node
  installs the new hook. (node)
- **A link cancelled as it was approved is never applied behind the page's back.** The setup page
  checked for a cancel without its lock: a cancel right after the approval arrived could still
  write the cancelled link's token while the page showed no link. A cancel now either stops the
  link or comes after it was applied, and the page shows which. (node)
- **A linked node its owner confirms as it connects is the owner's own node at once**, not after
  the next sweep of the accounts file (up to 2 s). (gateway)
- **A client that leaves as its request goes out no longer drops the node.** The gateway sent a
  request to its node bound to the client's request, and the websocket library closes the whole
  connection when such a write is cut short; a client gone in that moment took the node's
  connection down, and every other request in flight on that node failed with it. The send now
  has its own 15 s bound. (gateway)
- **A request that preempted science waits for the slot it freed.** A chat or agent request that
  stopped a science request now waits for that slot past its own queue timeout, until the node has
  let go of the science request (up to `cancel_ack_timeout_seconds`). Before, a node still in a long
  prompt's prefill freed the slot after the queue timeout, the person got 503 "all nodes serving
  ... are busy", and the slot went back to science. (gateway)
- **The pilot demand counts runner workers that wait for a model slot.** A connector's science
  sessions are min(open tasks, runner workers active now), and a worker counted only when it
  claimed or renewed a lease. A runner's slot gate holds a worker back without a claim while the
  project's leased model tasks fill the GPU slots online, so those workers were invisible and no
  pilot was asked for while any GPU was online (46 open tasks, about 10 workers and 2 busy slots
  asked for none). A claim with `"waiting": true` (the worker only) now leases nothing, answers
  204 and counts the worker as active for 5 minutes; the harness's slot gate sends it at most once
  a minute while it waits for a slot (harness 0.4.2). The demand answer's
  `science.runner_workers_waiting` says how many of `runner_workers` wait. Runner autoscaling's
  `demand` in `/v1/stats/pressure` counts no workers and is unchanged. An older harness never
  sends the flag and gets the demand as before. (gateway)
- **A BOINC pilot declares the memory it uses.** The work unit's `rsc_memory_bound` goes from 4 GB,
  less than any pilot holds, to 6 GiB, and the pilot keeps its prompt cache to 3 GiB (its own
  3 GiB plus the cache stay within the bound), whatever the client's limit or `--cache-ram` says.
  8 GB hosts still get work, and a 16 GB machine can start a pilot while in use; machines with
  24 GB or more keep a 3 GiB cache instead of up to 4.8 GiB. (boinc)
- **A prove2me leaf links its page only when the site has one.** A leaf of a trial that started
  after the site was last built had no page yet, but "Working on now" and the trials' lists linked
  it anyway, to a page that did not exist. Its id is now plain text until the next build makes its
  page. (site)

### Security

- **A work unit can no longer point the pilot at another engine or model.** The wrapper appends
  the work unit's arguments, which come from the project's server, to the signed `job.xml`'s
  command line, and the pilot took the last value of any option. `job.xml` now ends with
  `--work-unit`, and after it the pilot accepts only `--tier` and `--cache-ram`; any other option,
  such as `--gateway` (the gateway is now `job.xml`'s too, below), `--llama-server`,
  `--engine-archive`, `--model` or `--engine-log`, makes it exit 2 before it starts anything. Needs
  a new app version (`job.xml` changed). (node, boinc)
- **A BOINC pilot serves the gateway its signed app version names, never the work unit's.**
  `job.xml` names the production gateway and the new `job-staging.xml` the staging one
  (`boinc/app-version.sh --staging`); the bridge no longer puts `--gateway` on a work unit's
  command line, and the pilot refuses a work unit's `--gateway` unless it repeats the job file's
  own. Staging needs apps of its own. Needs a new app version. (node, boinc)
- **A BOINC pilot reads its credential only from the project folder, and sends only a pilot
  credential.** A soft link or symlink to the credential is followed only to a file inside
  `$PROJECT_DIR` (`job.xml`'s new `--project-dir`), with symlinks resolved; the file must hold
  exactly a credential in the gateway's pilot form (`pc-<12 hex digits>.<43 characters>`) or the
  task ends with `engine` before it dials. A hand-made test work unit needs a pilot credential.
  (node, boinc)
- **A BOINC pilot checks its model file's SHA-256 before anything of the engine runs.** BOINC
  checks the model, a sticky file, only against the MD5 in the work unit, which comes from the
  project's server rather than the signed app; the pilot matched only the file's size to a tier.
  It now checks the file against the tier's SHA-256 in `node/setup/tiers.json`, as the Linux
  installer does, before it runs even `llama-server --list-devices`; a mismatch, or a file that
  changes while it is hashed, ends the task with the reason `engine`. The first task on a machine
  (and the first after the file changes) spends about half a minute hashing the 13-14 GB file, a
  few times that from a hard disk; the log says when it starts and how long it took. A match is
  remembered in `model-checks.json` in the engine folder for that file (its size, modification
  time, inode and inode change time), so later tasks on the same file start without it, and a file
  written in place with its modification time set back is hashed again. (node)
- **A BOINC pilot's engine answers only its own pilot.** The pilot starts llama-server with a new
  random API key for each run (`--api-key-file`, a file in the task's folder only its owner can
  read, removed at the end) and sends it on every request; other programs on the machine now get
  401 from everything but `/health`, including `/slots` and `/metrics`. (node)
- **A BOINC pilot's engine runs confined on Linux.** llama-server starts with `no_new_privs` and,
  where the kernel has Landlock, may run only its bundle and the system's libraries, read only the
  model, its key file, `/proc` and `/sys`, write in `/proc` only its own threads' files (NVIDIA's
  driver names its threads there; without it CUDA does not start), use only the GPU's and a few
  harmless device files, and create files only in a scratch folder in the task's folder. It starts
  through the node's own program, which confines itself and then becomes the engine. Before Landlock
  ABI 3 a seccomp filter refuses truncation, which Landlock does not yet control; from ABI 4 it
  binds only its own TCP port and connects nowhere; from ABI 6 it can signal no process outside its
  sandbox. The BOINC client's folder, the project folder and the volunteer's files are out of its
  reach. The sandbox fails closed: on a kernel with Landlock an engine whose sandbox cannot be
  applied does not start, and the task ends with the reason; a kernel without Landlock runs it with
  `no_new_privs`, and the log says so. (node)

### Known issues

- **`aisathome-node modelcheck` notes that the engine serves `model.gguf`.** The installer saves
  the pinned model under that name, so the check says "expect a failure unless it is the same file
  under another name". It is the same file (the installer checked its SHA-256); the PASS or FAIL
  line is what counts. (node)
- **Tested on an RTX 3090 (driver 575), not on an RTX 40 or RTX 50 card or a 535 driver.** The
  engine and its build are the same as v0.8.0's, which was tested on an RTX 3090 and an RTX 4090;
  the big tier's model check passes on the RTX 3090. (node)
- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may warn
  when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose **More info →
  Run anyway**. (node)
- **The BOINC pilot's changes need a new app version.** `job.xml` changed (the gateway, the
  project folder and `--work-unit`), so a BOINC project serves them only once it publishes a new
  app version with `boinc/app-version.sh`, and a staging project needs apps of its own
  (`--staging`). (node, boinc)

### Updating a node

**Linux:** run the one-line install again; it finds the installed node and updates it, keeping its
settings, token, model file and start at boot:

```
curl -fsSL https://aisathome.org/node.sh | sh
```

Or by hand:

```
u=https://github.com/aisathome/aisathome/releases/download/v0.9.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

The model files are unchanged, so nothing large is downloaded. From v0.7.0, the update also
removes the earlier engine's libraries (about 0.5 GB).

**Windows:** download `AIsAtHome-node-setup-v0.9.0.exe` (or `AIsAtHome-node-setup.exe`, the same
file) and `SHA256SUMS` from the release, check the hash (`Get-FileHash
AIsAtHome-node-setup-v0.9.0.exe` in PowerShell), and run it over the installed node.

## [v0.8.0] — 2026-11-29

The node moves to llama.cpp b12774 (upstream's v1.1.0) on Linux and Windows, with model-check references recorded on it for both tiers. A BOINC pilot now serves 16 GB cards too, serves science only unless its volunteer opts in to chat and API, keeps within the BOINC client's memory limit, and earns its credit when its engine fails after serving. The node's local page says when a newer release is out, and an update keeps the node's engine address, local UI setting and start at boot. The gateway redoes a request on another node when its node fails before any output.

### Added

- **The BOINC bridge serves pilot tiers.** With `tiers` in its configuration, each of the gateway
  connector's tiers gets its own BOINC app and model: the bridge creates each tier's pilots as work
  units of that app, cancels unsent ones per tier, and runs the validator with each work unit's app,
  so a 16 GB card only ever gets work units whose model fits it. A configuration with `app` and
  `model` works as before. (gateway)
- **The BOINC bridge, `aisathome-bridge`.** It runs on a BOINC project's host as the gateway's
  connector: it makes a work unit for each pilot the gateway wants (the credential as an input file,
  never on the command line), cancels unsent ones the gateway no longer wants, tells the gateway who
  runs each and how it ended, writes each pilot's final credit for the project's validator, and
  carries out "Run on BOINC" and claims with BOINC's stock account RPCs. It reads the project's
  database and never writes it. See `boinc/README.md`. (gateway)
- **The pilot app's BOINC validator.** `boinc/validator/` is BOINC's validator framework with a
  `check_set` that reads each pilot's final credit from the file the bridge writes, so BOINC grants
  exactly the credit the gateway metered (`--post_assigned_credit`). The bridge runs it on one work
  unit right after writing that work unit's file (`validator` in the bridge's config), never as a
  daemon: the framework cannot wait a day for a work unit with one result. Built against the
  project's BOINC server release; CI builds it against 1.6.3 and tests it in BOINC's framework
  against MariaDB. See `boinc/README.md`. (gateway)
- **A project's campaigns can finish by themselves.** With `campaign_auto_finish` in a project's
  config (off by default), the gateway finishes a running campaign once none of its tasks has been
  queued or leased for `idle_hours` (default 6) and at least one has finished, with `ended_at` the
  last task's end. A task belongs to a campaign through the labels the config names (`trial`,
  `campaign`), so a waiting submission keeps its campaign open, and a new task for a finished
  campaign reopens it. Finishing a campaign by hand still works. (gateway)
- **A connector's credit hold can be set.** `credit_hold_minutes` (default 1440, a day; at least
  10) is how long after its end a pilot's credit becomes final, so a staging gateway whose bridge
  grants no credit can see a pilot's credit reach BOINC the same hour. (gateway)
- **Failures per node and tier.** The gateway counts, per UTC day, node and model, how each attempt
  ended: answered, cut at `max_tokens` or at the end of the node's context, context exceeded, a tool
  call the engine could not parse, an unusable tool call, other failures by category, and the requests
  refused before any node because no node had the context. Counts only, kept 35 days in the state dir;
  `aisathome-gateway accounts node-failures [days] [node]` prints them per node and per model (the
  16 GB and 24 GB tiers serve different model names). (gateway)
- **The site's download block shows the latest release within minutes of its publication.** The
  gateway reads the node's latest release from GitHub's public API every 10 minutes (no token),
  keeps the last good one when GitHub fails, and serves it at `GET /v1/node/release`: version,
  installer and bundle sizes, whether the version-free installer exists. Turned on with
  `node_release_url`. (gateway)
- **The Windows download on the home page, `/node/` and `/node/windows/` reads that release in the
  browser**, so it no longer shows the previous release until the site is changed and deployed; its
  button then links that release's own file, so the version, size and file always match. The
  release the site was built with stays the copy without JavaScript, for search engines' JSON-LD
  and whenever the gateway does not answer. (site)
- **The node's local page says when a newer release is out.** "v0.8.0 is out (you run v0.7.0)",
  with a link to the release notes and how to update: on Linux the one-line install to copy
  (`curl -fsSL https://aisathome.org/node.sh | sh`) and the update page, on Windows the installer's
  download page; the Windows tray's tooltip says it too. The agent asks its own gateway's
  `/v1/node/release` (no token), at most once an hour and only while the page or the tray is open,
  so the node contacts no other host for it; `AISATHOME_UPDATE_CHECK=off` turns the check off. The
  page installs nothing. (node)
- **A BOINC pilot serves 16 GB cards too.** It picks its tier from the model file its task
  brings (the standard tier's UD-Q3_K_XL answers as `qwen3.8-27b-q3` with 81,920 tokens), checks
  the card the client assigned as the engine sees it (`llama-server --list-devices`: big enough for
  the tier, enough free memory), and runs the installer's speed test before it connects (at least
  20 tokens/s after a 32,000-token prompt; a pass is remembered for 7 days per card, tier and
  engine). A card that fails either check exits 1 without connecting. `boinc/app-version.sh` takes
  `--app`, for the 16 GB tier's app `pilot_std`. (node)
- **Pilots come in tiers, and a project can keep its sessions off small contexts.** A connector's
  `pilot_tiers` names the kinds of pilot it brings by context (16 GB cards at 81,920 tokens, 24 GB
  cards at 196,608); a pilot is created for one tier, and the demand says how many of each are
  wanted. A project's `min_node_ctx` keeps its requests for a role off models with less context
  and asks only for pilots of a tier that large; a request that names a model is not held to it.
  (gateway)
- **The prove2me page has the chart of accepted proofs.** The home page's chart of the proofs
  prove2me accepted, counted up over time with each trial's start, now also sits right under
  the page's headline numbers, with its table of the same proofs; it follows the gateway's
  newer records as the numbers do. One component draws it on both pages. (site)
- **A page of proved theorems.** `/science/prove2me/theorems/` leads with the number of the model's
  proofs prove2me accepted and what it is out of, charts them over time and per trial, asks for GPUs
  (with who can join today), and lists every proof prove2me accepted, with the selection of easier leaves from trial 11
  on, and three costs (the median GPU-hours per proof, and all-in for recent trials and for every
  trial), all computed from the gateway's records at the build and again every minute in the browser.
  Each accepted leaf has a page of its own with a share card, and the list and each leaf are also JSON.
  Reuses come from the gateway's `reuse` record; the site's own correction file is gone. TeX in
  prove2me's titles reads as plain text (`$\Pr[\Sigma_S=\sigma^-_S]\ge\pi^-$` as "Pr[Σ_S = σ⁻_S] ≥ π⁻")
  on these pages, the prove2me page and the share cards. Dev log 5's
  "~24 GPU-hours per proof" now carries a dated note that points to the current numbers. (site)
- **An external result records a reuse.** A project's result can carry `reuse`, what it reused instead
  of the project's own work (prove2me: an accepted submission whose proof is a theorem another user had
  proved): its name, page, author and relation. The writer sends it with the result, a later write
  without it keeps it, and the new `PATCH /v1/projects/{id}/results/{result}` sets, changes or clears it
  by the result's public id, for corrections and backfills. `scripts/prove2me_reuse_backfill.py`
  records the three reuses from before the field. (gateway)
- **A running task shows its model calls in flight.** `live.in_flight` counts the calls that named
  the task and have not ended yet, in the public task views and the project's own task list, and
  `live` now shows while a task's first call is still in flight; a long generation no longer looks
  like a task doing nothing with the model. (gateway)
- **A cancelled task that never ran can be created again under its id.** A `create` with
  `"repost_cancelled": true` of the id of a task that was cancelled before any worker claimed it
  replaces it, with the same content or another: the new task is queued and answers 201 as a new
  one (and reopens its finished campaign under `campaign_auto_finish`). Without the flag, and for
  every other existing task, a create answers as before (200 for the same content, 409 for other),
  so repeated creates never bring withdrawn work back. (gateway)
- **Each proved theorem's page shows its tasks and who served them.** The page of a proved theorem
  lists the leaf's tasks in the trial that proved it (each outline, hole and assembly, with its
  result, steps, model minutes and tokens) and which GPUs did each task's model work. The gateway's
  public task list has a new `served_by`: per task, the nodes that served its model calls, named
  only by their owner's public username, otherwise unnamed, from the usage log, so older tasks
  have it too as far back as the log names them. A public username is one opt-in: it names your
  account on the leaderboard and in the BOINC statistics, and your nodes on the proof pages; the
  account page, the credit page and the privacy page say so. (gateway, site)
- **The node's tiers as data: `node/setup/tiers.json`.** Each tier's card size, model file (URL,
  SHA-256, size, and the MD5 a BOINC project needs for its remote files), context, KV type and model
  name, in one versioned file. The node embeds it, the Linux installer's tier table is checked
  against it in CI, and a deployment can read it at the code commit it deploys instead of keeping
  its own copy. Nodes serve the same models with the same settings. (node)

### Changed

- **llama.cpp b12774 (upstream's v1.1.0), up from b12342, on Linux and Windows.** It brings
  upstream's prompt-cache restore fixes for hybrid models like ours, the fix to the few-row
  matrix kernels that speculative decoding's check step uses, GGUF and grammar hardening, and
  about 290 MiB less GPU memory with MTP. On an RTX 3090 against b12342: MTP acceptance, tool
  calls, prompt-cache reuse and decode speed the same; prefill the same (upstream's prefill gain
  did not show with the node's q4_0 KV cache). The model files are unchanged. (node)
- **`--speculation dflash2` runs with llama.cpp's own type for it, `draft-dflash2`**, which came
  with b12377; on an older llama-server the node runs without it and says why. (node)
- **An update removes llama.cpp's libraries from the earlier build.** b12774's libraries end in
  `.so.1` instead of `.so.0`, and the old ones (about 0.5 GB) stayed in `/opt/aisathome-node/lib`.
  (node)
- **`aisathome-node modelcheck` ships references recorded on b12774 for both tiers**,
  `qwen3.8-27b-iq4xs-b12774-rtx4090` and `qwen3.8-27b-q3kxl-b12774-rtx4090`, the defaults for
  b12774 and newer engines. The older references stay. An engine without a reference of its own
  build is now checked against the nearest build's, not the newest's, so a b12323 or b12342
  engine keeps the reference it had. The standard tier's was recorded on an RTX 4090; an RTX
  5070 Ti on b12774 passes it. (node)
- **(site)** The node page's search description leads with the one-line Linux install and fits in a search result (under 160 characters).
- **The "Run a node" page leads with the one-line Linux install.** `/node/` opens with the same
  block as the home page (one component, so the two cannot offer different commands): the
  `curl … | sh` one-liner beside the Windows installer, then a short "What you need" with the full
  table folded, a picture of the node's own page with its v0.7.0 controls, "Link it to an account"
  and "How the node runs" for v0.7.0 (the engine's own user, MTP on 24 GB cards, the permanent
  uninstaller). The stop, start and remove table moved to `/node/operate/` (with Linux and Windows
  columns), the tested systems to `/node/binaries/`, and `/node/update/` says that updating a 24 GB
  node to v0.7.0 turns MTP on and how to keep it off. The node software's structured data is on
  `/node/` now, with its version, release notes and GitHub download. (site)
- **The one-line Linux install starts the node at boot.**
  `curl -fsSL https://aisathome.org/node.sh | sh` now runs the installer with `--enable-at-boot`, so
  a node without an account comes back after a reboot, as the Windows node does; it says so before
  it asks to install. `sudo systemctl disable aisathome-llama aisathome-node` turns it off. (site)

- **The one-line Linux install updates a node that is there already.** It used to install every
  machine as a node without an account. Now, finding an installed node, it says "Existing node
  found: updating it, keeping its settings" with the old and new versions and runs the installer
  as an update: a linked node stays linked, one without an account stays so, the node id, gateway,
  model, local password, counters and start at boot are kept, and a node from before v0.6.0 gets
  the installer's link question. (site)

- **An update keeps the node's engine address and local UI setting.** Run without `UI_PORT`, the
  installer keeps the installed port or `off`, and a generated `node.json` keeps the installed
  `upstream`; both used to fall back to the defaults. Start at boot (`--enable-at-boot`) is turned
  on only once the node has its token. A node without an account whose token its gateway deleted
  registers again on an update at the terminal instead of keeping the dead token. (node)
- **A pilot whose engine fails after it served exits 0.** A pilot whose engine keeps failing used to
  exit 1, which BOINC reports as an error and never validates, so answers it had served earned no
  BOINC credit. Now it exits 0 once the task has served an answer, in this run or an earlier run of
  the same task (a file next to the checkpoint records it), and BOINC grants the gateway's credit;
  the close reason and the summary still say "engine". A pilot that never served exits 1 as before.
  (node)
- **A BOINC pilot lets answers in flight finish when BOINC pauses it.** On SIGTERM (the client
  suspends, preempts or quits the task) the pilot still pauses at once, so the gateway sends it
  nothing new, and now lets requests in flight run for 5.5 s of its 8 s stop instead of 3 s,
  inside the stock wrapper's 10 s before it kills the task. `--stop-budget` gives them more with a
  wrapper that waits longer. A pilot whose wrapper is gone stops at once. (node)
- **BOINC pilots serve science only unless their volunteer opts in to chat and API.** A pilot no
  longer takes people's chats, agents or API requests by default, also once the connector's
  `pilots_chat_enabled` is on: its account opts in on the account page ("Also serve chat and API on
  my pilots", which says that prompts from chat and API users are then processed on the
  volunteer's GPU, that the credit per answer is the same, and that it can be turned off), or with
  `PATCH /v1/account/settings` `{"chat_on_pilots": true}`. Connected pilots follow at once, without
  a reconnect. Unclaimed accounts stay science only; `no_chat_users` still keeps a user's pilots on
  science whatever the account chose. The old opt-out (`pilot_chat_off` in the accounts file) is
  ignored, so every account starts science only. The demand keeps `chat_headroom` only while some
  account has opted in (with the operator terms accepted, under the chat rules), and shows how many
  have (`chat.opt_ins`). (gateway)
- **The prove2me pages are simpler, and the proved theorems are easy to find.** The prove2me page
  leads with the proved theorems page's headline number and a link there, and the theorems page
  links back to the work. "Working on now" is one row per leaf (its line, holes solved, GPU-hours
  so far) that opens to its outlines, holes and tasks. The trials are one list, newest first: a
  row per trial with its dates, scaffold, leaves, accepted proofs and GPU-hours per proof, which
  opens to the trial's leaves. "How to read this" keeps four short lines; the full method is
  collapsed under them. The live lines say "Live, updated 10:21 UTC." The /science/ prove2me card
  is built like the Tau Ceti card (status, one line, two numbers, links to the page and the
  proved theorems), and its live numbers keep the card's look. The home page's science block is
  one number, one line on prove2me, links to the proved theorems and the live work, and one short
  line on Tau Ceti. Everything stays live. (site)
- **A request whose node fails before any output is redone on another node, up to twice.** A
  non-streaming request, or a stream before its first chunk, whose node goes away, stalls or fails
  (a BOINC pilot being stopped, a spot instance taken back, a laptop closed) is redone on another
  node with the same routing (the model, the conversation's model, `min_node_ctx`, own nodes only)
  and charged to the daily budget once, for the attempt that answered; the failure counts show the
  failed attempt as `redone` (REDONE in `accounts node-failures`). A stream that already carried
  text ends with a retryable error event (`"type": "server_error"`, `"code": "node_failed"`, "try
  again") instead of stopping without one when its node went away, and for 5 minutes the node that
  failed is tried last for requests that repeat or continue the failed prompt, so a client's retry
  goes elsewhere. (gateway)

### Fixed

- **A BOINC pilot keeps its prompt cache within the BOINC client's memory limit.** It used the
  installer's cache, half the machine's RAM up to 16 GiB, and on a 32 GB machine at the client's
  50 % in-use limit it took the client's whole share, so the client stopped the volunteer's other
  projects' tasks. The pilot now reads the limit from the client's two memory preference files and
  keeps itself and its cache within half of it (about 4.8 GiB of cache on that machine);
  `--cache-ram` sets the cache instead. (node)
- **The model check no longer keeps an idle pilot running.** A pilot leaves after 30 minutes
  without a request, and the gateway's model-check probes count as requests, so after its work
  ended a pilot stayed on the volunteer's GPU for well over an hour (before its first check, until
  the task's 4-hour limit), with no work and no credit. Now a pilot that has had no request but
  probes for `model_check.pilot_idle_seconds` (default 600) gets no probe until a request comes
  again; a pilot serving work, and every other node, is checked as before. (gateway)
- **A request for a model a connector's pilots serve waits for a pilot instead of failing.** The
  gateway answered 404 "not served on this network" at once for any model no node had offered in
  the last 24 hours, so after a restart, or a day with no such node online, the first science
  request could never wait for the pilot its demand would bring. A connector's new `models` lists
  the names and roles its pilots serve; a request for one of them waits up to the queue timeout
  while the connector may create pilots and they may serve that kind of request. Other unknown
  models still get 404 at once. (gateway)
- **A BOINC pilot on a card below the speed floor refuses the next tasks at once.** Each task on
  such a card ran the whole speed test again, minutes of the GPU at a few tokens/s, before it
  refused. The refusal is now remembered for 6 hours for that card, and the next tasks end with
  `slow` before they load the model; a pass forgets it. (node)
- **A pilot whose machine vanished stops counting as supply.** A bound pilot that has not connected
  30 minutes after its bind no longer counts in its connector's demand (`pilots.unconnected`), so
  the connector makes another; it still counts against `max_pilots`. The BOINC bridge cancels such
  a pilot's work unit and reports it 2 hours after BOINC sent it (`unconnected_minutes`), instead
  of holding it until BOINC's deadline two days later. (gateway)
- **The pressure statistics count every node science may use.** Science's slots and demand in
  `/v1/stats/pressure` left out pilots that serve science only and nodes without an account that
  the model check admitted, though science requests run on both; the counts were too low wherever
  such nodes were online. They now judge a project's nodes by the same rules as its requests and
  the connectors' pilot demand. (gateway)
- **The prove2me page says a hole failed, and why.** A hole whose task had ended without a proof
  showed "Waiting"; it now says Failed with the reason from its task's outcome, for example
  "Failed: compile error" or "Failed: not proved (a sorry left)", or Cancelled when its task was
  cancelled while it ran. Waiting is left for a hole whose task has not run. An outline no longer
  says a newer outline was started when that outline was cancelled before it ran. (site)
- **The prove2me page counts a leaf proved by its in-place task.** When the task that fills in
  an outline's holes in place passes the full check itself, the leaf is proved with no assembly
  after it; the page did not count such a leaf as proved by the model, so its count of open
  leaves proved was one short. Its trial row, its leaf line and its task table now say proved
  too. (site)
- **Redoing a request whose node failed: follow-ups.** An error event in the engine's stream is no
  longer passed on to the client: before any output the request is redone on another node (the event
  used to start a 200 stream and rule the redo out), after some text the stream ends with the
  gateway's retryable `node_failed` event alone. The node that failed is remembered before that event
  goes out, and also when the client leaves at once, so an immediate retry already avoids it; the
  retry is recognised by its whole prompt, also with a hidden secret in it, and a session that only
  shares a long system prompt is not taken for it. A node that failed a request does not redo it
  after reconnecting. A broken stream is charged for what reached the client, not for a tool call
  still held back by the safety check. A request whose relay fell behind the node is not redone (it
  ends with 503) and is charged once. The `redone` count is dated at the failure. (gateway)
- **The home page and /science/ count a leaf proved by its in-place task, and refresh every minute.**
  Their live count of open leaves proved left out a leaf whose in-place task passed the full check
  itself (no assembly after it), so they said one fewer than the prove2me page; they now ask the
  gateway for those tasks too. Both read the gateway's records again every minute while the page is
  open, as the live strip and the prove2me page do, instead of once. The chart of accepted proofs
  hides when a live read has no accepted proof instead of keeping the old ones under a zero, and a
  page built before any acceptance fills it once there is one. The prove2me page dates the JSON of
  its recorded history and links the gateway's live records beside it. (site)
- **One count of proofs on the proved theorems page, the prove2me page, the home page and /science/.**
  A proof is a submission by the model that prove2me accepted. The KPIs counted the accepted reuses as
  proofs beside a headline that left them out, and "open leaves proved" counted leaves our own check
  passed, prove2me's acceptance or not. Now the headline, the KPIs, the submissions line (as of 28 November, "64
  submissions: 59 accepted proofs, 3 reuses, 1 rejected, 1 not judged"), the open leaves with an
  accepted proof, the chart (proofs only, everywhere), the per-trial bars, the costs and the home
  page's count all count the same proofs; reuses are always shown apart. Our own check is labelled as
  ours. The median cost says why it counts fewer proofs than the headline (trials 1 to 5 are left
  out). The live redraw of the theorems page draws its chart from the same view as its numbers. A test
  reads every number back from the build's render and from the live redraw and fails when they
  disagree. (site)
- **A Linux update whose engine check fails keeps the node's start at boot.** When the speed test
  after an update failed (most often because another program was using the GPU), the installer
  stopped the node and turned start at boot off, so the node stayed offline, even after a reboot,
  until the installer was run again. Now an update leaves start at boot as it was, and after a slow
  speed test each service goes back to how it was before the update: a node that was running runs
  again, and a start that systemd refuses is said. Out of GPU memory, the node is stopped and, if it
  started at boot, tries again at the next boot. A first install that fails a check still ends
  stopped and disabled, and so does any install where llama-server ran on the CPU (also when it then
  ran out of memory) or the speed test failed instead of finishing slowly. An update that had moved the node's token aside (a gateway change,
  or a token from before v0.6.0) puts the token back and ends the same way. (node)

### Security

- **The gateway and the node are built with Go 1.27.4.** Go 1.27.1 had 15 standard library
  advisories fixed in 1.27.2 to 1.27.4. The one that reached the gateway's code is
  [GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859): a race around `http.MaxBytesReader` could
  crash an HTTP/1 server. Others cover HTTP/2, `crypto/x509`, `crypto/tls` and `html/template`.
  `govulncheck` finds none left. The Go modules are unchanged. (gateway, node)

### Known issues

- **`aisathome-node modelcheck` notes that the engine serves `model.gguf`.** The installer saves the pinned model under that name, so the check says "expect a failure unless it is the same file under another name". It is the same file (the installer checked its SHA-256); the PASS or FAIL line is what counts. (node)
- **Tested on an RTX 3090 and an RTX 4090 (driver 575), not on an RTX 50 card or a 535 driver.** The engine's RTX 50 build is new with b12774; the standard tier's model-check reference passes on an RTX 5070 Ti. (node)
- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may warn when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose **More info → Run anyway**. (node)

### Updating a node

**Linux:** run the one-line install again; it finds the installed node and updates it, keeping its settings, token, model file and start at boot:

```
curl -fsSL https://aisathome.org/node.sh | sh
```

Or by hand:

```
u=https://github.com/aisathome/aisathome/releases/download/v0.8.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

The update removes the earlier engine's libraries (about 0.5 GB). The model files are unchanged, so nothing large is downloaded.

**Windows:** download `AIsAtHome-node-setup-v0.8.0.exe` (or `AIsAtHome-node-setup.exe`, the same file) and `SHA256SUMS` from the release, check the hash (`Get-FileHash AIsAtHome-node-setup-v0.8.0.exe` in PowerShell), and run it over the installed node.

## [v0.7.0] — 2026-11-25

The Linux installer asks one plain question, "Link this node to your account? [Y/n]", turns MTP
speculative decoding on by default on 24 GB cards (about 1.7-1.9x output speed), shows how far its
downloads have come, and leaves its node.json and token checks to the node agent (`aisathome-node
config preflight`). A Linux node can be stopped or uninstalled from its local page and keeps an
uninstaller at `/usr/local/sbin/aisathome-node-uninstall`, and llama-server runs as its own user,
`aisathome-llama`. On the gateway, the tool-call guard stops an answer whose chunks it cannot read,
what a node can make the gateway hold in memory is bounded, and the tokens of nodes without an
account are redacted from requests like other credentials. The home page shows the network's proofs
first and running a node right after.

### Added

- **Stop and uninstall a Linux node from its local page, and an uninstaller that stays.** The
  installer now keeps a copy of the uninstaller at `/usr/local/sbin/aisathome-node-uninstall`
  (`sudo aisathome-node-uninstall`; it removes itself last), so removing the node no longer needs
  the bundle's folder, which the one-line install unpacks into `/tmp`. The end of the install,
  `aisathome-node status` and the local page say so. The local page (behind its password) gets
  **Stop and free the GPU**, which stops the agent and llama-server and says how to start them
  again (`sudo systemctl start aisathome-llama aisathome-node`: the page goes away with the
  agent), and **Uninstall**, with a confirm step and a box to remove the model too. Both go
  through a root-owned systemd path unit, as the engine restart does; without it the page shows
  the commands. (node)
- **A funnel card on the operations page.** `/account/ops` shows, for the last 7 UTC days and today,
  totals from a visit to a connected node: visitors, node page views and install starts from the site
  statistics (`site_stats_file`), and the gateway's own daily counts of nodes registered without an
  account, added to an account, linked, and connected for the first time, with the admins' own nodes
  apart. Numbers only, no node or account. (gateway)
- **The site statistics tell AI assistants fetching for a person from crawlers.** ChatGPT-User,
  Claude-User and Perplexity-User (and OAI-SearchBot, Claude-SearchBot) are named apart from the
  generic OpenAI, Anthropic and Perplexity entries, and the report has an ai-user column. Bot
  requests for `/llms.txt`, `/robots.txt` and the sitemaps are counted per file, and a page view
  without a Referer counts the domain in its `utm_source` tag (for example `chatgpt.com`) as the
  referrer. (site)
- **The site statistics count fetches of the node install script.** `aisathome-sitestats` counts
  fetches of `/node.sh` whatever the program (curl and wget are no longer bots there), by client
  name, with a per-day estimate of distinct clients made the way the visitor estimate is; the
  privacy page says so. (site)

### Changed

- **MTP speculative decoding is on by default on 24 GB cards.** On the big tier the Linux
  installer now runs `--speculation mtp` unless told otherwise (about 1.7-1.9x output speed on our
  24 GB nodes; the model check passes with it); it downloads the 1.4 GB draft model with the model,
  and runs without it, saying why, when the card lacks the free memory or the engine is too old.
  `--speculation off` (or `none`) turns it off and is remembered on updates; an earlier
  `--speculation mtp` or `dflash2` stays. A node that never chose gets the default on its next
  update. Nodes updated from an older installer get MTP on the big tier even if `off` was stored
  before; to keep it off, pass `--speculation none` (remembered). 16 GB cards and the Windows node
  stay off. (node)
- **The Linux installer asks "Link this node to your account? [Y/n]".** y (or Enter) ends the
  install by linking the node in the browser, as before; n runs it without an account (science
  only), as `--anonymous` does, with the terms shown at the question. An installed node with a
  token for the same gateway keeps it without a question. Pasting a node token is no longer part
  of the question: `--token-stdin` reads one (hidden at a terminal, or piped); a script that pipes
  a token without a flag works as before. (node)
- **Downloads show their progress, also in a log.** The Linux installer shows how far the model
  and the draft model have come: at a terminal one line updated in place with the speed, piped or
  logged a plain line at each further 10% (it used to show nothing without a terminal). The
  one-line install (`node.sh`) shows curl's bar for the bundle at a terminal, and plain lines
  otherwise. (node)
- **The Linux installer leaves node.json and token decisions to the node agent.** The checks it
  used to repeat in shell (a canonical node.json, the gateway address rule, a token kept or sent
  only to the gateway that issued it, the moved-aside token, `--anonymous` over a token) are now
  `aisathome-node config preflight`, the agent's own code, which the installer runs before it
  changes anything. A `--node-bin` or `--node-release` older than the installer is refused with a
  message, before anything is installed. (node)
- **The home page shows what the network does before it asks you to join.** "Our GPUs prove
  theorems" comes right after the hero, with a chart of the proofs prove2me accepted over time
  (one point per proof, hollow for a lemma closed by reusing a proof, the start of each trial
  marked) and its numbers in a table; then the live strip and "Run a node". The chart is drawn
  at build time and again in the browser at its real width and with the gateway's newer
  records. (site)
- **The home page puts running a node first.** Right after the hero and the live numbers, a "Run
  a node" block has the one-line start without an account
  (`curl -fsSL https://aisathome.org/node.sh | sh`, science only), what it does, a link to the
  script's source, the Windows download, the GPU a node needs and the node's own page on your
  computer, with a picture of that page; the dev log follows it. The command, version, sizes and driver minimums come from
  one file (`site/src/data/node-release.ts`), shared with `/node/`. The prove2me line reads
  "proved 12 of the 42 open lemmas it tried" instead of "12 of 42 open leaves tried". (site)
- **Home page links say where they go, and the footer is tidier.** "prove2me trials: Qwen's Lean
  proofs", "All science projects", "Every Tau Ceti pull request", "All dev log posts"; the hero
  links the mission page ("Why we do this"); the node block's first step links the latest
  release. The footer's Docs opens the docs index (`/docs/`) and the footer no longer links the
  subreddit, on the site and on the account pages. (site, gateway)
- **`/node/` has every requirement and a "Stop, remove, link later" section.** Driver minimums,
  the 18+ and terms requirement, the node's own page, pause, stop, link and uninstall on Linux
  and Windows, with a checked download of the bundle to uninstall when the one-line start's
  temporary folder is gone. (docs)
- **Clearer titles and facts for search and AI answers.** Descriptive page titles on `/node/`,
  `/use/api/`, `/use/chat/`, `/about/` and the science pages; "aisathome" as the alternate name
  in the home page's structured data and in `llms.txt`; Tau Ceti's stop date in `llms.txt` is 7
  November 2026, as on the pages. (site)

### Fixed

- **The prove2me page shows every hole of an outline as Waiting, Working or Solved.** A hole
  without a task of its own used to read "closed before the hole tasks, or left in place", a
  guess, and holes after the last hole task did not show. Tasks now carry the outline's holes in a
  public label (`hole_states`), so every hole from 1 to n shows in one of three states: Waiting
  (held back, not started, failed, or not known), Working (its own task is queued or running, with
  the try and its steps) or Solved (by any route). Why a hole waits and how it was solved are in its
  tooltip only. (site)

### Security

- **llama-server runs as its own user, and the installer never follows a link in the models
  folder.** On Linux the engine now runs as `aisathome-llama`, not as the agent's `aisathome`
  user: it can read the model but cannot write the agent's state, through which the agent asks
  root to restart, stop or uninstall the node. The models folder belongs to the engine's user; the
  installer downloads, checks and moves files there as that user, and as root only sets owners
  without following links, so a link planted there can no longer make it change a system file.
  An update moves the folder and its files to the new user. (node)
- **The installer's "Link this node to your account? [Y/n]" answer is no longer shown as it is
  typed.** The older installer asked for a node token at this point, so a token pasted there out of
  habit would have stood in full on the screen and in terminal logs. The answer is now read without
  echo: echo is off before the question is printed and stays off through every retry. Anything
  that is not y or n is dropped unseen, and an answer that looks like a token is told that it was
  neither stored nor shown and that `--token-stdin` gives a node a token. (node)
- **The tool-call guard reads every streamed chunk, or stops the answer.** A chunk the gateway
  could not decode (for example one with a number too large for a float64, which other JSON
  decoders accept) used to go to the client unchecked, tool calls included. Every chunk is now
  decoded once, numbers as written; one that does not decode, names a key twice, or carries tool
  calls in another shape or place than a client reads breaks a stream rule (`malformed-chunk`)
  and never goes out as it came. The guard reads the node's own bytes, before the gateway
  re-encodes a chunk. The legacy `function_call` field is held and checked like `tool_calls`, and
  a non-streaming answer now carries it too (it was dropped); a number beside a command in
  tool-call arguments no longer hides it. Non-streaming answers go through the same checks. A
  node frame that does not decode fails the request it came during (it was skipped, so a later
  `done` could end the answer as complete with a piece missing); the node stays. (gateway)
- **A node can no longer make the gateway hold large amounts of memory.** Frames from a node are
  limited by type before anything is queued: 68 KiB for a chunk (the read limit), 16 KiB for an
  error (its text cut to 2 KiB), 32 KiB for the hello and 4 KiB for anything else; a larger frame
  closes the connection. What waits in request queues is budgeted per request (1 MiB), per node
  (4 MiB) and for the gateway (64 MiB). A full budget waits while it drains, so a fast engine's
  burst to a client that keeps up goes through; only when it does not drain for half a second (or
  drains too slowly for 5 s) is the request given up on, and its stream ends with an error event
  that says which budget it was. A streamed answer may total at most 1 KiB per allowed chunk (8 KiB
  with logprobs) plus 1 MiB, and never more than 128 MiB. A node announces at most 8 slots per
  model (the reference node announces 1). (gateway)
- **Anonymous node tokens are redacted from requests.** The redaction of credentials in requests
  covered account node tokens (`nt-n-…`) but not the tokens of nodes without an account
  (`nt-a-…`); it now covers every credential form the gateway issues, also inside JSON object keys
  such as the property names of a tool's schema, and in `tool_choice`, which reaches the node with
  the tools. (gateway)

### Known issues

- **The installer labels the draft model's download "model:".** On a 24 GB card the lines for the
  1.4 GB draft model read `model: downloading 1.4 GB from …/mtp-Qwen3.8-27B-Q4_0.gguf` and `model:
  checking sha256`; the file name shows which file it is. Cosmetic only. (node)
- **`aisathome-node modelcheck` notes that the engine serves `model.gguf`.** The installer saves
  the pinned model under that name, so the check always says "the reference is for
  Qwen3.8-27B-UD-IQ4_XS.gguf, this engine serves model.gguf: expect a failure unless it is the same
  file under another name". It is the same file (the installer checked its SHA-256); the PASS or
  FAIL line is what counts. (node)
- **RTX 50 cards were not tested on a GPU for this release.** It was tested on an RTX 3090 and an
  RTX 4090. The engine (llama.cpp b12342, with the RTX 50 build) is the same as in v0.6.0. (node)
- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may
  warn when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose
  **More info → Run anyway**. (node)
- **The standard tier's (16 GB) model-check reference was recorded on llama.cpp b12323**, not
  b12342, which the node runs; the big tier's is on b12342. (node)

### Updating a node

**Linux:** the installer keeps the gateway, the token (for a node set up with v0.6.0 or later) and
the model file. On the update:

- **MTP turns on on 24 GB cards, also where an older installer stored `off`.** Installers before
  v0.7.0 wrote `off` for every node that did not choose, so that `off` counts as no choice. The
  update downloads the 1.4 GB draft model and runs MTP when the card has 21,000 MiB free (otherwise
  it runs plain and says why). To keep it off, pass `--speculation none` (or `off`): it is
  remembered on later updates. 16 GB cards stay off.
- **llama-server moves to its own user, `aisathome-llama`.** The update creates the user and gives
  it the models folder (`/var/lib/aisathome-node/models`) and its files. The service names stay
  `aisathome-node` and `aisathome-llama`.
- **The uninstaller stays.** The update installs `/usr/local/sbin/aisathome-node-uninstall`
  (`sudo aisathome-node-uninstall`, `--purge` to remove the model too), so you no longer need the
  bundle's folder to remove the node, and the local page gets **Stop and free the GPU** and
  **Uninstall**.
- **A node installed before v0.6.0 is still linked again** (its token has no record of the
  gateway that issued it): answer y at "Link this node to your account? [Y/n]".

```
u=https://github.com/aisathome/aisathome/releases/download/v0.7.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

A script that gives the installer a token passes `--token-stdin` (a piped token without a flag
still works). A new node without an account: `curl -fsSL https://aisathome.org/node.sh | sh`.

**Windows:** this release changes little there: MTP stays off, and the local page's new buttons
are Linux only. To update, download `AIsAtHome-node-setup-v0.7.0.exe` (or
`AIsAtHome-node-setup.exe`, the same file) and `SHA256SUMS` from the release, check the hash
(`Get-FileHash AIsAtHome-node-setup-v0.7.0.exe` in PowerShell), and run it over the installed node:
it keeps the config, password and state.

## [v0.6.0] — 2026-11-24

Link a node to your account without pasting a token: the node shows a link and a code, and you
approve it in your browser. Or run a node without an account, for science only, with one command.
Also a one-click Windows download that always gets the newest installer, a model check for your own
engine (`aisathome-node modelcheck`), speculative decoding on 24 GB cards (off unless you turn it on)
and llama.cpp b12342. A node token now works only with the gateway that issued it, so a node
installed before this release is linked again on its update. On the gateway: every node is untrusted
(personal data goes only to your own node), creating a node accepts the operator terms, and on
account nodes the guard only logs what it would have stopped.

### Added

- **Run a node without an account (science only).** `sudo ./install.sh --anonymous` (and the
  one-liner `curl -fsSL https://aisathome.org/node.sh | sh`, which downloads and checks the bundle,
  runs the installer's checks and asks at the terminal before it installs), the Windows setup page's
  **Start without an account (science only)** button, or `aisathome-node register -accept-terms`
  register the machine with no sign-in. Such a node serves science work only, never people's chats;
  it first answers a few test prompts (the model check, from a separate admission set) and gets work only
  once it passed 3 checks; a failed check before then holds it. A held one says why and what to do
  (reinstall with the latest version) on its local page and in `aisathome-node status`, and is
  deleted 24 hours after the hold. It earns no credit: credit starts once it is linked to an
  account with `aisathome-node link` (which moves it to the account with a new token). Its local page
  shows where it stands. Limits: 3 registrations per address a day (counted in memory only), a pool
  of 25 apart from account nodes, 2 connected per address; one that never connects is deleted after a
  day, one not seen for 90 days after that. (gateway, node, site)

- **Link a node to your account without pasting a token.** The node shows a link and a code
  (`KXQT-4821`); open it on any device (a phone works for a server without a screen), sign in,
  check the code and approve, and the node gets its own token and starts. On Linux the installer
  ends with this step (press Enter at the token question, or `--link`), and `sudo aisathome-node link`
  does it again later; on Windows the setup page's **Link to my account** button opens the approval
  page with the code filled in. Approving creates the node like **Add a node** (the same limits and
  operator terms line). A node linked with a code becomes one of your own nodes, which may get your
  personal data, only once you press **This is my machine** on it on your account page. Pasting a
  token stays, as the advanced way. Codes work 10 minutes, once, and
  are kept only in memory, as hashes. (gateway, node, site)
- **Findable by search engines and AI answer engines.** `/robots.txt` lets every crawler read the
  public site (AI crawlers too; only `/account`, `/v1/`, `/stats/` are left out) and names the
  sitemap, `/sitemap-index.xml`, which `/sitemap.xml` now redirects to. `/llms.txt` sums up the
  project for language models, with the main links. The home page's title names the brand once
  ("AIs@home: open-weight AI on volunteers’ GPUs") and carries structured data (JSON-LD: the project,
  the website, the node software). Every page has a share image (`/og.png`, 1200 x 630) and its own
  description. `npm run check` checks all of it in the build. (site)
- **Download for Windows, in one click.** `/node/` opens with a download block: the requirements
  that make an install fail first (NVIDIA 16 GB+, the driver, the disk, and that slower 16 GB cards
  fail the speed test), a **Download for Windows** button straight to the installer, its version and
  size, and three steps (run it; Windows may warn "unknown publisher" because it is not signed yet:
  More info, Run anyway; follow the node's page and paste your node token). Linux visitors see the one command that downloads, checks
  and installs the prebuilt bundle instead, and each links to the other; without JavaScript the
  Windows button shows. The install page for Windows starts with the button, and the hash check
  moved to a "Check the download" section further down, with its limits. (site)
- **The Windows installer without the version in its name.** Each release also carries
  `AIsAtHome-node-setup.exe` (the same bytes, listed in `SHA256SUMS`), so
  `releases/latest/download/AIsAtHome-node-setup.exe` always gets the newest. (node)

- **What may serve whom, at a glance.** `/v1/stats` has `serve`: of the nodes online, how many may
  serve people's chats and API requests (`chat`), agents (`tools`) and science (`science`) right now,
  counts only. With nodes online and none for chat, the operations page shows a `no-chat-nodes` warning
  with the reasons and the gateway logs a rate-limited `WARN` when such a request is refused: on
  2026-11-20 every chat was refused for 8 hours (no operator had accepted the terms yet) while science
  and every check were green. (gateway)
- **Creating a node accepts the operator terms.** The "Add a node" form says so, with a link to the
  terms (§6), and the creation records the acceptance; there is no separate tick. **Science only on my
  nodes** on the account page withdraws it for all the account's nodes (science goes on), and a new
  node keeps that choice. Accounts whose nodes came before get a banner with one button; their nodes
  stay science-only until they press it. BOINC volunteers are unchanged (the connector records their
  acceptance). (gateway, site)

- **The gateway checks the model of every node and pilot (observe-only).** At random times it
  sends secret probe prompts, as ordinary requests, and compares their token probabilities with a
  reference recorded on the maintainer's own card (the method of `aisathome-node modelcheck`). Each node's
  result (pass, suspect, fail) is on the operations page and in `aisathome-gateway accounts
  model-check`. Probes earn no credit and cost nobody anything. Failing nodes are only recorded for
  now; the switch that holds them (and withholds a pilot's credit) is off and works only after 3 days
  of observing. Some requests without tools now ask the node for logprobs, which never reach the
  client. Config `model_check` (`docs/modelcheck.md`). (gateway)
- **`aisathome-node modelcheck record -prompts FILE`** records a reference of a private prompt set,
  for the gateway's secret check. (node)
- **`aisathome-gateway accounts list` shows each account's use over all time.** Three columns after
  USERNAME: REQUESTS (records in the usage log: a request retried on another node counts again),
  TOKENS (prompt + completion as logged, unweighted) and LAST USED (UTC day of the last request),
  summed from the `usage_log` as far back as it goes, read line by line. The log names accounts by
  a pseudonym, so it needs `-config` with `usage_log` and `accounts.session_secret`; records from
  before a change of the secret, and those of keys, science projects and front-end users without
  an account, are not counted. "-" with a footer line saying why when there is no log. (gateway)

- **Answer checks** (node verification, observe-only by default). Every answer that can earn credit is
  checked against three rules no honest node breaks, from the gateway's own counts and times: faster
  than any GPU writes (output tokens over a burst plus a rate times its duration), reasoning past the
  budget the request asked for (or the nodes' default), output past `max_tokens`. A failed answer's
  usage record lists the rules (`checks`); it is logged and counted per node on the operations page.
  With `verify.mode` `enforce` it earns nothing (`voided` says what it would have), in the ledger and in
  a pilot's record. (gateway)
- **Per-node signals in the usage record**: the task a request named (`task`), output tok/s, reasoning
  tokens, the finish reason, tool calls and malformed ones, degeneracy statistics of the generated text
  (numbers only, never text), and the answers a request discarded (its requester sent the same prompt
  again: `discarded`). `aisathome-gateway accounts node-checks` sums them per node over days; the
  operations page shows them since the start. They change no credit. (gateway)

- **Evidence for guard holds.** Every guard stop, hold and flag keeps what matched: a fragment of
  the node's answer (at most 300 bytes around the match, never the request, secrets redacted),
  where, the host and the request id, with the hold and in a log of the last 200 events
  (`state_dir/guard-log.json`), kept 14 days. Admins see it on `/account/ops` ("Held nodes"), in
  `accounts nodes` and in the new `accounts guard-log`. Log lines stay without it. (gateway)
- **Official installers stop without a hold.** A download piped into a shell from a listed
  installer (rustup, uv, ruff, nvm, Deno, Bun, Homebrew, elan, Poetry; `guard_official_installers`)
  still stops an untrusted node's answer, but no longer holds the node. (gateway)
- **Operator terms for chat on volunteers' nodes.** An untrusted node or pilot serves chat, agents
  and API calls only once its account has accepted the operator terms (version `2026-11-19`; on the
  account page, or through the connector for a BOINC volunteer:
  `POST /v1/connectors/{id}/users/{user}/operator-terms`); until then it serves science only. A
  draft version is accepted by nobody. Science is not affected; trusted nodes and one's own nodes are
  outside the rule. On by default (`chat_rules_off` turns it off). The sign-in page states the age
  limit, 18, and the rule for people who chat. See "Chat rules" in `docs/gateway.md`. (gateway)
- **`trusted_proxies`.** `X-Forwarded-For` counts only from loopback and the listed proxies (before,
  from any private address); behind Caddy in a container network, list that network. (gateway)
- **Connectors and pilots.** A connector (the BOINC project's bridge first) brings machines as
  pilots: bounded serving sessions the gateway mints, routes and meters. Generic endpoints under
  `/v1/connectors/{id}/` with the connector's own key (and an optional `allow_from`): demand
  ("pilots wanted"), create a pilot (id `p-…` and a credential `pc-…`, shown once, stored as a
  hash), list and read pilots, bind one to the connector's user, host and team, report it done,
  read its final credit. A pilot connects over the node WebSocket with its credential, only once
  bound, one connection at a time, until it ends or its deadline passes; a resumed run continues
  the same record. It serves as an untrusted node of the account linked to its user, or of an
  unclaimed account made for it, under the volunteer-node rules (personal data to trusted nodes
  only, share cap, guards, probation; `pilot_probation_ok` per project). It serves science only
  while the connector's `pilots_chat_enabled` is off (the default, until anti-retention and the
  privacy notice are done), for users in `no_chat_users`, and when its account's "chat on pilots"
  switch is off (`accounts chat-on-pilots`, `PATCH /v1/account/settings`). Its credit goes into the
  pilot's record with per-pilot and per-account daily caps, final 24 h after its last disconnect,
  withheld if a guard held it, and stays out of the public ledger and `/stats/`. Public task views
  name the node class `pilot`. See "Connectors and pilots" in `docs/gateway.md` and
  `docs/credit.md`. (gateway)
- **Linked accounts.** A connector with `accounts` set lets people link their account to its users
  from the account page: "Run on BOINC" (the connector makes a user with a pseudonymous address, or
  the person's own, and an optional password; the page then shows the attach command and the
  Manager login), "Claim a BOINC account" (paste BOINC's attach-only account key; the unclaimed
  account the user's pilots made is merged in, with its pilots, daily credit and probation start,
  and the pilots reconnect as the account's), and switching a pseudonymous user to the person's own
  address. Requests wait for the connector at `GET /v1/connectors/{id}/requests` and are answered at
  `POST …/requests/{rid}`; only active or waitlisted accounts get links (a waitlisted one runs pilots
  and uses the switch, still without chat, API or keys), and a user linked to another account is
  never taken. The page also has the "Science only on my pilots" switch and the account's pilots.
  The gateway keeps no connector user's address: an own address and the password hash live only in
  the pending request. See "Linked accounts" in `docs/gateway.md`. (gateway)
- **The node takes its id from a pilot credential** (`pc-<hex>.<secret>` gives `p-<hex>`), as from
  an account's node token. (node)

- **Opt-in email notices and an operator notice.** The sign-in page has an unticked box "Email me
  about important changes and outages". Only when it is ticked does sign-in ask GitHub for
  `user:email` (the primary verified address) or Google for `email` (kept only if verified), or keep
  the address typed for email sign-in. The account page shows the address masked, when consent was
  given, and turns it off (deleting the address at once) or on ("Connect email"). The operator lists
  the addresses with `aisathome-gateway accounts contacts`; nothing is mailed automatically.
  `accounts notice set "<text>"` shows a short plain-text banner on the account pages and, through
  `GET /account/notice/chat`, in the chat. See "Contact address and notice" in `docs/gateway.md`.
  (gateway)
- **Network pressure.** `GET /v1/stats/pressure` gives, per hour (two weeks) and per day (90
  days), how full the network was: GPU slots online and busy, requests waiting for a slot and
  how long they waited (p50/p95 per class), the time to the first token per class, how requests
  ended (ok, failed, blocked, refused, preempted, cancelled), guard holds, and science's demand
  (min(open tasks, the slots science may use)). Aggregates only; kept in
  `state_dir/pressure.json`. The network page shows it in a new "Pressure" section with a line
  on what limits the network now. (gateway, site)
- **Campaigns and external results.** A project keeps its public record in the gateway: campaigns
  (a named round of work with a status, dates, labels, a short text and its items) and external
  results (what an outside service said about a piece of the work: a state, the verdict, times, and
  the campaign, item and task it belongs to). Written with the project's key (`PUT`/`PATCH`
  `/v1/projects/{id}/campaigns/{campaign}`, `POST /v1/projects/{id}/results`, idempotent), read
  without one for a project with `public_queue`. Public fields only; links only under the project's
  new `public_links`; a service's own result ids are never shown. Stored in an embedded SQLite
  database, `state_dir/science.db`, with a clean copy written beside it once a day. See "Campaigns
  and external results" in `docs/gateway.md`. (gateway)
- **Explicit token counts.** `GET /v1/tasks` (and `live` on the public views) adds
  `uncached_prompt_tokens`, `tokens_computed` and `tokens_with_cache`; `/v1/stats` adds
  `cached_tokens` and `uncached_prompt_tokens` per class and project. The old fields keep their
  meaning. (gateway)
- **`aisathome-node pilot`: the node as a BOINC task.** BOINC's wrapper runs it (`boinc/job.xml`);
  it starts llama-server itself, serves the gateway over the node connection with the credential
  the work unit carries, and ends after 4 hours, after 30 minutes without a request, or within 8 s
  of a SIGTERM, closing the connection with its reason. It never reads BOINC's `init_data.xml`.
  `boinc/` has the job file, the work-unit templates and a script that lays out an app version
  for offline signing. Not yet published on a BOINC project. (node)
- **`aisathome-node modelcheck`: check that your engine and model compute correctly.** It sends
  100 built-in prompts to the local llama-server (greedy, top-20 logprobs) and compares the answers
  with a published reference: KL divergence per group of 4 prompts (limit 0.0085) and confident
  flips (at most 2). Exit 0 pass, 1 fail, 2 could not check. Useful after an update or a llama.cpp
  upgrade, or with speculative decoding on; nothing leaves the computer. The references ship inside
  the program: the big tier's on llama.cpp b12342, this release's engine (a node with MTP passes it),
  and an older one on b11146; the standard tier's on b12323 (an RTX 4060 Ti 16 GB). `modelcheck record` makes
  new ones at a release. See "Model check" on the operator page. (node)
- **Architecture overview and contributing guide.** `docs/architecture.md` (the components, how a
  chat request and a science task flow, trust boundaries and what is public) and `CONTRIBUTING.md`
  (dev setup, tests, pull requests, security reports); linked from the README and the site's docs
  page. (docs)
- **Live progress of running science tasks.** `GET /v1/tasks` and a project's public queue show,
  while a task runs, a `live` count of the model calls the gateway relayed for it (requests, prompt,
  cached and written tokens, model seconds), from the calls whose request names the task in
  `X-Aisathome-Task`; the worker's own numbers replace it when the task ends. Counts only; never
  prompts, model text or nodes. (gateway)
- **`GET /v1/tasks`: every public science task in one schema.** Without a key, the tasks of each
  project that publishes its queue: kind, role, state, outcome, try, the relations between tasks
  (`parent`, `needs`, `retry_of`, `replaces`, `closed_by`), the project's public labels, steps,
  minutes, tokens, times and the classes of the nodes that served them; never prompts, model text,
  workers or node owners. Paged, newest first. (gateway)
- **Typed task fields and kinds per project.** A task carries its `kind` (a project's declared
  claim key, one per scaffold generation, such as `p2m-v7`), `role`, relations, `labels` and
  `hole_id`, written when it is made; workers claim only the kinds they run. Older tasks and
  clients keep working. (gateway)
- **Speculative decoding on 24 GB nodes, off unless you turn it on.** `install.sh --speculation mtp`
  loads Qwen3.8's multi-token-prediction head (1.4 GB, pinned and checked like the model) beside the
  model, so llama-server drafts two tokens at a time and the model checks them in one step: the node
  writes faster on the same card, with the model's own output distribution. It needs 21,000 MiB free on
  the card instead of 18,500 and llama.cpp b12323 or newer; without those the node runs plain and the
  installer says why. The setting is kept on updates (`--speculation off` turns it off).
  `--speculation dflash2` (z-lab's DFlash2 drafter, 1.1 GB, 21,400 MiB) needs llama.cpp b12342. 16 GB
  cards: not available. On Windows: `"engine": {"speculation": "mtp"}` in `node.json`; the agent refuses
  to start, and says why, when the node does not qualify (tier, llama.cpp build, draft model file, or free
  memory on the card the engine uses: `engine.cuda_device`, else the first in `CUDA_VISIBLE_DEVICES`, else the
  largest). (node)

- **The account page shows what each of your nodes is doing.** Under each node: its average
  speed (output tokens a second over its last 50 answers, as the gateway measured them) and,
  while it is connected, what it serves right now: a chat or API request (never what was asked
  or by whom), or a science task such as `prove2me · t5-F01-h03` with its theorem and a link to
  it on the site's prove2me page. (gateway)
- **The prove2me page is live.** Its "Working on now" reads the gateway's new public view of the
  project's task queue (`/v1/projects/prove2me/queue`: task ids, states, outcomes, token counts
  and theorem names only) when the page loads and every minute, instead of a list made when the
  site was built. (gateway, site)
- **Install on Windows** (`/node/windows/`): the v0.5.0 installer step by step, from checking
  the download and the unsigned-installer warning to the setup page, the tray icon, diagnostics,
  updating and uninstalling. The FAQ no longer says Windows is not supported. (site)

### Changed

- **A node token is kept only with the gateway that issued it.** Every token written (the installer,
  `aisathome-node link` and `register`, the Windows setup page) now comes with that gateway:
  `AISATHOME_TOKEN_GATEWAY` in `token.env`, or `token_gateway` beside a token in `node.json`. The node
  refuses to start when that record is missing or names another gateway than its `node.json`, and the
  installer moves an installed token without one, or another gateway's, aside (`token.env.unlinked`)
  and never keeps or sends it: link the node again (`sudo aisathome-node link`) or reinstall. Tokens
  written before this release have no record, so **every node installed before v0.6.0 is linked
  again on its update** (see "Updating a node"). With `--anonymous`, the installer asks only the
  token's recorded gateway (`GET /v1/node/self`) whether it was deleted or is a held node without an
  account's, and then moves it aside and registers anew. A token the node receives is taken only in
  the exact form the gateway issues and written to `token.env` through a synced file renamed over it
  (mode 0600). A `node.json` with two keys that are equal in any case (`gateway_url` and
  `Gateway_URL`) is refused everywhere, and writers write lower-case keys only; the installer, `link`,
  `register` and the setup page take one lock (`node.lock` beside `node.json`: flock on Linux,
  LockFileEx on Windows) while they check and change these files. When the gateway changes, the node
  is stopped before the new config goes in; if a step fails, the node stays stopped while the new token
  is removed, then the old `node.json` and only then the old token come back. On a gateway change the
  installer refuses the moved-aside token given again (also with whitespace around it) as the new
  gateway's, and it takes a pasted or piped token only in the exact form the gateway issues.
  (node, gateway)
- **A node token never follows a redirect, and never goes in plain text across a network.** The node
  connection and every request that carries a node token (`/v1/node/self`, linking, registering)
  refuse a redirect as an error. A gateway must be `wss://` (`ws://` only to this machine) in the
  agent's config, `link`, `register`, the setup page and the installer: **an install or a node with a
  `ws://` gateway on another machine now stops early**, with a message. (node)

- **The guard only logs on account nodes (gateway).** On a node with an account, the command,
  credential, install and address rules no longer stop the answer or hold the node: the answer
  goes out, and the event is logged with its evidence as flagged. The guard cannot tell an honest
  model reading a credential file from an attack, and stopping such answers could hold every node
  of the network on one agent's retries. Run agents with command approval, preferably isolated
  (site: API and opencode). Nodes without an account, config tokens' nodes and pilots still stop
  and hold, and so does every node for a project's key or a key marked `"unattended": true` (a
  client that runs tool calls without a person approving them).

- **No more trusted nodes: every node is untrusted.** Personal data in a request (an email address,
  a card number, an IBAN, a Norwegian national identity number) goes only to the requester's own
  node; with none online the request is refused at once (400, `"code": "personal_data"`, "This looks
  like personal data (…). Personal data isn't allowed in chats on AIs@home: answers are computed on
  volunteers' machines. Remove it and try again.") instead of waiting for a trusted node. Guards,
  operator terms and the model check apply to every node but the requester's own; a stopped answer
  is no longer retried elsewhere; agents without a key's consent go only to one's own nodes. The
  config's `trust`, `min_trust`, `trusted_users` and `include_trusted` are accepted and ignored,
  each named once in the log; a key or account with `min_trust: "trusted"` is now served by every
  node. `keys add -min-trust` is gone, and the emergency switch is `accounts routing own-only`
  (an accounts file's `trusted-only` counts as it). (gateway)

- **Connector review fixes, third round.** A reply already on its way can no longer verify a claim
  made with a weak key before the account-key change; the unclaimed account a claim merges is recorded
  from the accounts file under its lock; the science database truncates a WAL left by a stop when it
  opens; restoring `science.db` is documented together with the accounts file. (gateway)

- **Connector review fixes.** A second withdrawal of the operator terms never moves the first one back
  (a replayed acceptance stays withdrawn); a WAL truncation a reader blocks is retried; claims made
  with a weak key before the account-key change fail with a message instead of reaching the connector;
  a verified request accepts only its own answer again; the unclaimed account a claim merges is
  recorded before it is deleted; daily copies keep verified requests so a restore can finish them; a
  reclaim stops showing the made-up BOINC login. (gateway)

- **A BOINC claim needs the full account key.** "Claim a BOINC account" takes the account key at the
  top of BOINC's "Account keys" page; the weak account key, which BOINC means to be shared, no longer
  claims. The connector finds the user by it and answers the user and its attach key; claiming again
  refreshes that key. The own-address form for pseudonymous BOINC users is gone (stock BOINC's
  `am_set_info.php` is disabled): the person changes it on BOINC's site. The optional password at "Run on
  BOINC" now says it is for logging in to the BOINC site later; a claimed user's card says the account key
  logs in there too. A connector's operator-terms record keeps the time it sent (at most a minute
  ahead), a withdrawal comes after any acceptance it withdraws, so a retried record no longer undoes
  it, and an optional `country` is accepted again. Connector error texts are
  stored without addresses or keys, the science database's WAL is truncated after a request is
  blanked, and the daily copies mark open requests failed. (gateway)

- **The prove2me page reads the gateway's records.** Its headline numbers, the submissions, the
  trials table and every trial's own list from trial 6 on come live from the project's public
  campaigns, results and tasks (trials 1 to 5 stay the recorded history), as do the home page's
  prove2me line and the `/science/` card; without the gateway the build's copy stays. Token counts
  lead with the tokens computed (what the GPU worked through: reads without the cache, plus
  writes); the count with the cache re-reads shows beside them or on hover. A trial's list states
  its facts from the records, then the trial's own text, shown as plain text. A task cancelled
  because its outline was abandoned now says so ("cancelled: outline abandoned after hole 1
  failed") instead of "closed by another task". (site)
- **The gateway keeps every science task.** Finished tasks are no longer dropped after an export,
  and creating tasks is no longer refused (429) while 200 finished tasks wait for one; only open
  tasks (500 per project) are capped. A finished task is compacted 30 days after its end (a
  project's `task_compact_days`): its spec, events and lease go, its public fields and result stay,
  and a repeated create of it is still recognised. `exported` stays as an optional mark. (gateway)
- **Tau Ceti is a finished project.** Its science page keeps the record of the pull requests as it
  stands, labelled finished, without a live part; its data is a static file
  (`/science/tauceti.json`, where the old gateway address now points). The gateway's Tau Ceti
  review loop (`review`, `decide`, `continue`, automatic rounds) and its science results endpoint
  are removed. (gateway, site)
- **llama.cpp b12342** (was b12323): the release with PR #31533, faster small-batch kernels for the
  verify step of speculative decoding. The Linux bundle's `llama-server --version` now names the release
  (it said "build 1"). (node)
- **An unknown web address in a tool call no longer stops the answer or holds the node.** Honest
  coding agents write addresses the request never named (package indexes, documentation, git
  clones), and the guard cannot tell them from one a node injected; one agent session's calls
  held every node and stopped all chat for hours. Such a call now reaches the client and is only
  flagged (usage log `guard: unknown-address`, outcome `ok`), as unknown addresses in plain text
  already were. Every other rule still stops the answer and holds the node, and a download piped
  into a shell is stopped whatever its address. (gateway)
- **A package install from an unknown index stops the answer and holds the node again.** With
  unknown addresses only flagged, a node could have an agent install from an index of its choosing
  (`pip install --index-url …`, `npm install --registry …`, a direct `https://` package, `GOPROXY=…`,
  a written `.npmrc` or `requirements.txt`), whose build scripts run on the client. The guard's new
  rule `install-source` stops such a call unless the request names the index, it is a known source
  or one of the registries the tools use by default; other addresses stay flag-only. (gateway)
- **Campaign and result text refuses node tokens** (`nt-…`) as it refuses API keys. (gateway)
- **A failed science database read or write is logged with its cause** (operation, project, the
  error), so a full disk or a damaged file shows; the client still gets the generic 503. (gateway)

### Fixed

- **The guard's interpreter reading follows shell comments and line ends.** A `#` that starts a
  word comments out the rest of the line, so `curl … | python3 # x.py` runs the download (no
  script) and holds; and a pipeline that goes on after `|` and a line end (or a comment) is read
  to its next command, as the shell does. (gateway)
- **More of what still runs a download through an interpreter holds.** An unquoted expansion where
  the program goes (`| python3 $X`, which runs standard input when X is empty), standard input
  spelled another way (`/dev/./stdin`, `../../dev/stdin`, `/dev/fd/00`), a later launcher that
  starts a shell (`| xargs sh -c`, `| busybox sh`, `| socat - EXEC:sh`), and a command or process
  substitution in a stage, which reads its pipe (`"$(sh)"`, `| tee >(sh)`). And
  `python3 -c'…' <(curl …)`, which reads the download as data, no longer holds. (gateway)
- **The Linux install command stops at any failed download** and checks the bundle's own line in
  `SHA256SUMS`, so it never unpacks a bundle that was not checked (also on Install and Update on
  Linux). (site)
- **The privacy summary for search engines and AI engines (`/llms.txt`) and the home page say what
  the gateway keeps**: usage numbers, never the text, and for 14 days the part of a node's answer
  that a safety check stopped or flagged, as the privacy notice says. (site)

- **A download piped into an interpreter's data no longer holds a node.** The guard stopped
  `curl … | python3 -c '…'` and `curl … | python3 parse.py`, where the download is only data on
  standard input, as if it ran the download, and held a node for five hours for an agent
  that cleaned up a web page that way. Piped into python, node, ruby, perl or php, a download now
  counts only when the interpreter gets no program from its arguments (`| python3`, `| python3 -`,
  `/dev/stdin`, an interactive flag, `python -m code`, an inline program that itself runs code such
  as `exec(sys.stdin.read())`, a substitution where the program goes, or a later stage of the
  pipeline that is a shell). Shells count as before (`| sh`, `| bash -s -- …`, `| sudo bash`),
  and `python3 <(curl …)`, `node -e "$(curl …)"` and `sudo -u user` before the interpreter now
  count too. (gateway)

- **Credit counted by mistake is corrected, visibly.** `accounts credit-adjust <node> <credit>
  "<reason>"` adds a signed correction the gateway applies once to the node and its owner; the
  leaderboard (`/v1/stats/credit`, network page) lists each correction with its reason, never
  whose. Used first for the continued-message count bug below: 1,216.875 credit taken back from
  the project's own rented nodes. (gateway, site)
- **An assistant message at the end of a request no longer counts as output.** llama-server
  continues such a message (opencode sends its step-limit notice that way), and llama.cpp b11146
  streams it back at the start of the answer as if generated: the gateway credited the notice's
  165 tokens as output when the engine had sampled one. The output count now leaves out the
  message streamed back, and the end of thinking the prompt already holds; so do the answer
  checks' output and reasoning counts. Budgets were not affected (they use the node's count).
  (gateway)
- **Pilots are never trusted, and a report always drops one.** A connector's `trusted_users` now only
  lets those pilots serve chat before `pilots_chat_enabled`; they no longer receive personal data
  (a credential copied on its way to a host must not). A ban, unlink or chat switch made while a
  pilot connects applies when it registers, not at the next sweep. A reported pilot's connection is
  closed even when its record cannot be written or read back. An account's own pilot gets no
  "own node" preference and counts toward its operator's share; a pilot credential glued to a word
  in a prompt is redacted too. (gateway)
- **A gateway that fails to start leaves nothing running.** It used to start its mail worker and
  task sweeper before steps that can fail (the keys, the state directory); now every such step comes
  first, what they opened is closed on failure, and background work starts last. (gateway)
- **A node is no longer held for repeating a Lean or Mathlib address.** The guard on untrusted
  nodes holds a node whose agent tool call names a web address the request does not contain.
  Agent clients compact long conversations into a summary, so an address the agent read from its
  own workspace (Mathlib's git address in a lakefile) disappears from the request, and a node was
  held for hours, presumably over it. Lean's and Mathlib's sources now count as known
  (`guard_known_addresses`, configurable); everything else is checked as before. (gateway)
- **Phones and tablets have a menu on every page.** Below 50rem the home page had no menu at
  all and the docs' menu held only the docs; between 50 and 72rem the main links were missing.
  (site)
- **Large credit totals fit their tiles** on the network page, on any width. (site)

### Known issues

- **The Windows installer is still not code-signed.** SmartScreen, Defender or the browser may
  warn when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose
  **More info → Run anyway**. (node)
- **The standard tier's (16 GB) model-check reference was recorded on llama.cpp b12323**, not this
  release's b12342; the big tier's is on b12342. (node)

### Updating a node

**A node installed before v0.6.0 is linked again.** Its token has no record of the gateway that
issued it, and v0.6.0 trusts a token only with that record: the installer moves the token aside
(`/etc/aisathome-node/token.env.unlinked`) and the update ends with linking the node to your account
in the browser, which gives it a new node token (press **This is my machine** on it afterwards). On
Windows, the node's page asks you to set it up again after the update: **Link to my account**. Later
updates of a node set up with v0.6.0 keep the token as before (`--keep-token`).

**Linux:** needed for linking, running without an account, speculative decoding and the model check.
The installer keeps the gateway and the speculation setting; the model file is unchanged:

```
u=https://github.com/aisathome/aisathome/releases/download/v0.6.0
curl -fLO $u/aisathome-node-bundle-linux-amd64.tar.xz && curl -fLO $u/SHA256SUMS \
  && grep ' aisathome-node-bundle-linux-amd64.tar.xz$' SHA256SUMS | sha256sum -c - \
  && tar -xJf aisathome-node-bundle-linux-amd64.tar.xz \
  && cd aisathome-node-bundle-linux-amd64 && sudo ./install.sh
```

Press Enter at the token question to link the node (or add `--link`). A new node without an
account: `curl -fsSL https://aisathome.org/node.sh | sh`.

**Windows:** download `AIsAtHome-node-setup-v0.6.0.exe` (or `AIsAtHome-node-setup.exe`, the same
file) and `SHA256SUMS` from the release, check the hash (`Get-FileHash AIsAtHome-node-setup-v0.6.0.exe`
in PowerShell), and run it over the installed node: it keeps the config, password and state; then
link the node on its page (**Link to my account**), or start it with **Start without an account
(science only)**.

## [v0.5.0] — 2026-11-14

A node on Windows: one installer, a setup page, a tray icon. And llama.cpp b12323 with a larger
prompt cache on every node.

### Added

- **The node agent can run its engine itself, for Windows.** With `"engine": {"tier": ...}` in
  `node.json`, the agent starts llama-server as its child with the tier's command (built in Go
  from the same flags as install.sh; a test runs install.sh's `set_engine` and fails when the
  two differ), restarts it with a growing wait (2 s up to 2 min) when it ends, and stops,
  starts or restarts it on request; the local UI's restart works through it. On Windows the
  engine runs in a Job object, so it ends with the agent however the agent ends; its output goes
  to `%ProgramData%\AIsAtHome\logs\engine.log`. The Windows build is upstream llama.cpp's CUDA
  12.4 release of the commit the Linux bundle builds, pinned by SHA-256; CI fetches and checks
  it and runs it on the CPU with our flags. Linux nodes are unchanged: systemd runs their engine.
  (node)
- **A Windows installer** (`AIsAtHome-node-setup-<version>.exe`, Inno Setup, one UAC
  prompt). It installs the agent under Program Files and registers it as the service
  `aisathome-node` with `aisathome-node service install`: its own virtual account
  `NT SERVICE\aisathome-node`, delayed automatic start, restart on failure. The data folder
  `%ProgramData%\AIsAtHome` is readable only by that account and administrators (it no longer
  inherits from `%ProgramData%`); the installer writes a local UI password there that the
  installing user may read too. Installing over it updates in place and keeps the config,
  password and state. Uninstalling removes the service and the program and asks whether to
  delete the data folder (silently: kept, unless `/PURGEDATA`). It ships the engine in
  `engine\` beside the agent: upstream llama.cpp's Windows CUDA 12.4 build (MIT) with NVIDIA's
  CUDA runtime and cuBLAS DLLs, named in `THIRD_PARTY_NOTICES.md`. Not signed yet.
  `aisathome-node service uninstall` and `service stop` exist too. (node)
- **The Windows node sets itself up on its local page.** A fresh install has no `node.json`:
  the agent still runs, keeps its engine stopped and opens `http://127.0.0.1:7381/` on the setup
  page (`/setup`), behind the local password. Four steps: the card, its driver and free memory;
  the model download with progress, resumed after a break and checked by SHA-256; the speed
  test with the tier's own engine; then the node token from the account page. Only then does
  the agent write `node.json` (the tier, and the card when there are several) and start the
  node, in the same process. If the gateway refuses the token, the page and
  `aisathome-node status` show the gateway's reason. "Run the setup again" and "Use another
  node token" work on a running node. (node)
- **Stop engine and Start engine** on the local page of a node whose agent runs its engine
  (Windows): stopping frees the GPU and leaves the gateway at once; the page and
  `aisathome-node status` show the engine as stopped, not unhealthy, with its process. The
  agent no longer starts the engine while another program holds its port. (node)
- **`aisathome-node diagnose`** writes one zip for finding out why a node does not work: the
  version, the service, `node.json` with the token redacted, the local page's status and the
  setup's last state, `nvidia-smi` and the driver, the agent's and the engine's logs, the data
  and engine folders, and whether the gateway answers. The token and the local password are
  removed wherever they appear. On Windows, run it in PowerShell as administrator. (node)
- **A tray icon for the Windows node** (`aisathome-tray.exe`), started at every user's login:
  the node's state as its icon and tooltip (serving, connected, starting, paused, engine
  stopped, not set up, a problem such as a refused token, or the agent not running), and a menu
  to open the node's page, stop and start the engine, collect diagnostics (`diagnose` as
  administrator, the zip on the Desktop) and quit. The tray and the Start-menu entry open the
  page **signed in**, without the local password: the agent hands out one-time sign-in links
  (single use, one minute) over a local pipe, only to administrators and to accounts that may
  read the password file. `service install -ui-user <account>` lets another standard account
  in. The installer adds the tray and its autostart and closes running trays before an update
  or uninstall. (node)

### Changed

- **llama.cpp b12323** (2026-11-12) replaces v0.5.0 (2026-09-23) on Linux and Windows. Every
  flag the node passes is unchanged. (node)
- **A larger prompt cache in RAM:** `--cache-ram` is half the machine's RAM, at most 16384 MiB
  (was 2048). One cached agent conversation is 1-1.5 GiB, and 2048 held only one, so an agent
  that switched between two conversations recomputed most of its prompt: cache hits after a
  switch rose from 29% to 88% in our test. `CACHE_RAM_MIB` still overrides it. (node)
- **CI's engine smoke test** runs ggml-org's Qwen3.5-0.8B (Q4_0, Apache-2.0): b12323 no longer
  serves chat completions with the previous test model. (node)

### Known issues

- **The Windows installer is not code-signed yet.** SmartScreen, Defender or the browser may
  warn when you download or start it. Check its SHA-256 against `SHA256SUMS`, then choose
  **More info → Run anyway**. (node)

### Updating a node

**Linux:** optional, recommended for agent work (the larger prompt cache). The engine may now
keep up to half the RAM (at most 16 GiB) for its cache; to keep less, run for example
`sudo CACHE_RAM_MIB=4096 ./install.sh --keep-token`.

```
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.5.0/aisathome-node-bundle-linux-amd64.tar.xz
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.5.0/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar -xJf aisathome-node-bundle-linux-amd64.tar.xz && cd aisathome-node-bundle-linux-amd64
sudo ./install.sh --keep-token
```

**Windows (new):** download `AIsAtHome-node-setup-v0.5.0.exe` and `SHA256SUMS` from the release,
check the hash (`Get-FileHash AIsAtHome-node-setup-v0.5.0.exe` in PowerShell), run it and accept
the one administrator prompt. At the end it starts the tray icon and offers to open the node's
page (`http://127.0.0.1:7381/`), which walks through the card, the model download, the speed
test and the node token. Installing a later version over it keeps the config, password and
state.

## [v0.4.0] — 2026-11-11

A node no longer hangs on a silent gateway link, and 16 GB cards keep room for a desktop.

### Added

- **`install.sh --download-only <dir> --tier standard|big`** downloads the file of a tier on a
  machine without the card; without `--tier` it takes the tier of this machine's card. (node)
- **The node agent runs as a Windows service.** Started by the Service Control Manager, it
  stops cleanly on Stop and at shutdown, and logs to `%ProgramData%\AIsAtHome\logs\node.log`
  (8 MB, one older file kept). On Windows its config, password and state default to
  `%ProgramData%\AIsAtHome` (`node.json`, `ui-password`, `state.json`). A first step towards
  Windows nodes; there is no Windows installer or engine yet. Linux is unchanged. (node)
- **The node's setup steps in Go, for Windows** (`node/setup`): the tier table, the card choice
  and free-memory check from `nvidia-smi`, the driver check (the minimum driver in the refusal),
  the model download (resumed from a `.part` file over HTTP Range, SHA-256 over the whole file,
  a disk-space check first) and the 32k-token speed test, whose refusal also names locked
  clocks and power limits. Tested without a GPU on Linux and Windows. A test runs install.sh's
  tier functions and fails when they and the Go table disagree, so the two platforms keep the
  same tiers. Not used by the agent yet; Linux installs are unchanged. (node)
- **The node agent speaks protocol version 2.** If a gateway refuses its version, the agent
  shows the gateway's reason in its local UI and in `aisathome-node status`, and tries again
  after 10 minutes instead of every few seconds. It still connects to gateways from before
  protocol versions. (node)
- **A conversation stays on the model file it started on.** The two tiers serve the roles
  `deep` and `agent` from different files under different names (`qwen3.8-27b` on 24 GB cards,
  `qwen3.8-27b-q3` on 16 GB). Once a chat or an agent session has an answer, the gateway sends
  its later requests only to nodes serving the model that answered, for 24 hours after its
  last answer: it waits for one as for any busy node, and if none is online after the queue
  time it answers 503 with "this conversation started on ..." instead of switching files
  midway. Clients send no common session id, so the gateway recognises a conversation as its
  prompt cache does, from hashes of the rendered prompt, keeping no text. Requests that start a
  conversation, or that name a model, are routed as before. A switch to another model by name
  holds also when a tool loop goes on to a new user message (the session went back to the first
  model). (gateway)
- **A science task can carry an `order`.** Within its claim class, after interrupted work, a
  queued task with a lower `order` (an integer, default 0) is claimed first, then oldest first as
  before. A project that runs its tasks in a planned sequence sets it at create, for example
  prove2me's trials: two calibration leaves, then a fixed comparison set, then new leaves. It
  never lifts a task above a lower class, and rounds and reviews the loop makes have 0. (gateway)
- **Interruptions no longer use up a science task's tries.** A task its worker gives back
  (`.../fail` with `"requeue": true`, as the runner does when its spot instance stops) keeps its
  try: the next claim continues it and counts one `interruptions` instead. A lease that expires
  without a give-back also keeps its try when the same worker takes the task back within the
  10-minute hold; otherwise the next claim is a new try. On the last try an expired task waits
  for its worker for those 10 minutes and fails if it does not come back (before, it failed at
  once). A task interrupted 50 times fails at its next give-back or expiry. `POST
  .../tasks/<task>/max_tries` (`{"max_tries": 1-10}`, project key) changes an open task's
  `max_tries`, not below the tries it has started. (gateway)
- **`aisathome-gateway accounts list` shows token limits and today's use.** A footer line states
  the limits from the config's `accounts.limits`, which apply to each account separately
  (tokens/day weighted, requests/min, concurrent; 0 = unlimited; the day resets 00:00 UTC), and a
  USED TODAY column gives each account's weighted tokens since 00:00 UTC, chat and API together:
  the account page's "Today" number, read from the budget state the gateway saves in `state_dir`
  every 5 s. Needs `-config`; with `-file` alone the list is as before. (gateway)
- **The science task queue: affinity, review, decision and export** (the gateway's
  part). A task that comes back to the queue (its lease expired, or the
  worker gave it back) waits 10 minutes for its last worker, which holds its checkpoint; then any
  worker may take it. A claim may name one task (`"task": "<id>"`), so a worker takes back its own
  task after a restart. On a done task, `POST .../tasks/<task>/review` stores the internal
  review's verdict (`green` or `red`, reviewer, round, findings, a one-line summary, a detail
  object up to 16 KB) and `.../decide` the operator's decision (`approved`, `rejected`, or `opened`
  with the PR number); the latest replaces the earlier one. `.../exported` marks a finished task
  as taken into the operator's ledger (with the `updated_at` it read; a task changed since is
  refused, so the next export takes the change). Finished tasks are now dropped only once
  exported, and creating tasks is refused (429) while 200 finished tasks or 64 MB wait for the
  export; `GET .../tasks?exported=false` lists them. `/account/ops` shows the queue (open tasks in
  claim order, the newest finished ones, their review and decision) to admins only. (gateway)
- **A task queue for science projects in the gateway** (the API; the runner
  does not use it yet). A project's tools submit tasks to `POST /v1/projects/<id>/tasks` with the
  project key (idempotent by the client's task id: the same task again is no duplicate, other
  content under the same id is refused); workers claim the next one at `.../tasks/claim` with a
  lease (30 s to 1 h, default 10 min), renew it with `.../heartbeat`, and report `.../complete`
  (outcome, checks, score summary, the diff up to 1 MB, PR body, commit message, steps, tokens,
  minutes, where the raw evidence is) or `.../fail` (back to the queue or failed); `.../cancel`
  stops a queued or leased task. Claim order: a task whose lease ran out or was given back first,
  then fix rounds and follow-ups, then first attempts, then other work, oldest first; a lease not
  renewed in time puts the task back in the queue, and after `max_tries` leases (default 3) it
  fails. `GET .../tasks` lists summaries with counts (filters `state`, `kind`), `GET
  .../tasks/<task>` gives one in full; both also answer an admin's session. Nothing is public:
  specs, diffs and results stay with the project key and the admins. Strict schema (unknown fields
  refused), bounded sizes, at most 500 open and 200 finished tasks kept per project; every task is
  a file in `state_dir/tasks-<project>/`, so the queue and its leases survive a restart. (gateway)
- **Tau Ceti as a whole on the science page.** `/science/tauceti/` links Tau Ceti's own
  statistics, progress board and roadmaps, and shows one line on the library as a whole, with the
  date it was read: pull requests merged into Tau Ceti's main branch in the last 30 days (Bors
  merges included), from how many GitHub accounts, and its roadmaps, active and declared complete
  by its maintainers. The runner reads these once a day from Tau Ceti's public GitHub data
  (read-only) and posts them as an optional `project_progress` in the science results (counts
  only, strict ranges, refused when more than 72 h older than the results). Without it the line is
  left out, never shown with older numbers. (gateway, site)
- **The science page refreshes daily and shows each review round.** A science project's runner
  posts its public results once a day to `POST /v1/projects/<id>/science` with its project key
  (strict schema: public fields only, links only to GitHub pull requests and their comments, no
  reviewer model names, no keys). Anyone can read them at `GET /v1/projects/<id>/science`, with a
  short "working on now" view of the runner's status: the running tasks' title, type, size and
  state, the first ten queued tasks' title, type and size, and how many are queued, nothing else;
  a fix round names the pull request it revises (number, its GitHub link, its title). The runner
  status gains an optional `title` per task, and `pr` and `fix_round` for a fix round (a number
  only; the gateway builds the link into the project's repository). `/science/tauceti/` loads this
  data in the browser and shows it when it is newer than the build's (the build's data stays
  otherwise), with "Updated N h ago", "Working on now" ("Fix round 4 for #19781 — title", linked)
  and the queue, tasks whose attempts failed before a pull request, and per pull request its
  review rounds: the rubrics that asked for changes with Tau Ceti's own one-line reason, verbatim
  and linked. A pull request not reviewed yet shows "First review pending" (`first_review_approved`
  is null) and is left out of the first-review count. Unknown project ids get 404 without being
  remembered, and projects added or removed by a reload are followed. (gateway, site, live since 2026-10-25)
- **Hourly usage in `/v1/stats/history`.** An `hours` list gives requests and tokens per UTC hour,
  in all and per class (chat, agent, science), for the last two weeks; aggregates only, public like
  the daily numbers. (gateway, live since 2026-10-24)
- **Operations page for the maintainers.** A science project's runner posts its status every minute
  to `POST /v1/projects/<id>/status` with its project key (strict schema, status only, never keys;
  a key reports only for its own project). Admin accounts see it at `/account/ops`, linked from
  their account page: the tasks, the nodes online with versions, and health warnings (a stalled or
  slow attempt, a time budget running out, repeated interruptions, a long CI back-off, a node
  contract ending, no node online, a candidate waiting over a day). Everyone else gets 403.
  (gateway, live since 2026-10-24)
- **Protocol versions between node and gateway.** A node says which protocol version it speaks
  when it connects; nodes up to v0.3.0 send none and count as version 1. The gateway accepts
  its own version and the one before it (`node_protocol_min`, `node_protocol_max`), so the
  current and the previous node release keep working, logs each node's version and shows it on
  the account page, and refuses other versions with a message that says what to do.
  (gateway, live since 2026-10-24)

### Changed

- **16 GB cards run `UD-Q3_K_XL` at 81,920 tokens, with room for a desktop.** The standard
  tier downloads its own pinned file (13.1 GB) and answers as `qwen3.8-27b-q3`; it needs
  14,300 MiB free instead of 15,200, so a desktop of about 1.5 GB may stay on the card (measured
  on an RTX 5070 Ti: it ran with 1.5 GB held by other programs and failed at start with 2.0 GB;
  `UD-IQ4_XS` left about 640 MiB). It costs a little quality: HumanEval 92.7% against 96.3%,
  hard needles at 32k 77/80 against 80/80; decode after a 32k prompt is 30 tokens/s on that
  card. 24 GB cards keep `UD-IQ4_XS` at 196,608 as `qwen3.8-27b`. An installed 16 GB node
  downloads the new file on its next update; `--model` refuses the other tier's file and says
  which tier it belongs to. (node)
- **Answers name the model that answered.** A streamed chunk whose `model` is not the
  answering node's model name gets it, as the assembled answer already did, so a request for
  `deep` shows `qwen3.8-27b` or `qwen3.8-27b-q3`. (gateway)
- **Automatic rounds no longer need reviews.** A project's new `auto_rounds` keeps what the gateway
  does with a task's end without `review_loop`: a task that passes its local checks is
  `ready-for-operator` with no review task, one that fails them gets its automatic round up to
  `max_review_rounds`, and a skipped one a fresh base. A project that turns `review_loop` off
  with work under way loses nothing: candidates waiting at `in-review` become
  `ready-for-operator`, the open reviews the gateway made are cancelled, and a verdict still
  owed is recorded and schedules nothing. (gateway)
- People wait at most 1 second, not 8, before a science request gives up its node (`preempt_after_seconds`
  default 1). A science step takes about 70 s, so the longer wait rarely let it finish. (gateway, live since 2026-10-25)

### Fixed

- **A node no longer waits forever on a gateway connection that went silent.** On 2026-11-10
  a node's connection stopped bringing anything from the gateway while its own writes still
  went through, and the agent waited 16 hours for the next request without noticing. The agent
  now pings the gateway every 15 s and reconnects when no pong comes within 30 s, and
  connecting, up to the gateway's welcome, gives up after 30 s. As a last resort a watchdog
  ends the agent with an error when it has had no working link to the gateway for 5 minutes,
  so that systemd, the Windows service or a start script restarts it. Time paused, while the
  engine is unhealthy, or after the gateway refused the agent's version does not count.
  `AISATHOME_WATCHDOG` changes the limit (`10m`, at least `1m`) or turns it off (`off`). (node)
- **Fewer false guard holds.** The netcat rule reads only shell commands and shell scripts, so
  Lean or Python text such as `have nc : a < b` no longer holds a node; as a command, netcat fed
  from a file, a here-document or a pipe is caught in any word order. A hold records its rule and
  a reason in fixed words, never content, and an admin can clear it on `/account/ops` after
  seeing both. (gateway)
- **Held nodes no longer count as online.** `/v1/stats` has a new `nodes.held`; `online`, `slots`,
  `busy`, `paused` and `models` leave held nodes out, as do the leaderboard's count and the daily
  history from now on. A hold raises a `node-held` warning with its rule and time, and
  `/account/ops` lists holds. A runner that sizes its work by `slots` no longer counts a node that
  gets no requests. (gateway)
- **A message with personal data fails at once when no trusted node is online.** It used to wait
  out the whole queue time, 30 s by default, for the same 503. The reason is unchanged, and such a
  message still never goes to an untrusted node. In the two minutes after a gateway start it
  waits as before, while nodes reconnect. (gateway)
- **The gateway no longer refuses prompts a node can hold.** It estimated a prompt as a third of
  its JSON, which ran 1.06-1.47 x real tokens on steps and up to 3.2 x on compaction summaries,
  whose reasoning the model never sees. It now counts the rendered prompt with its tokenizer,
  plus 1% and 16 tokens, so a 65k prompt fits a node of 81,920 and a summary is not refused.
  Without a tokenizer it is a third of the rendered bytes. At most four prompts are counted at
  once, and a word over 64 KiB is merged in parts, which bounds what a request of one huge word
  costs (8 MiB: from 945 to 272 MiB at peak). (gateway)
- **A candidate no longer drops out of the review loop when its review's id is taken.** If
  `<candidate>.review` is already a person's task, or not a review, the candidate goes to
  `needs-operator` with the reason, instead of ending with no review and no stage. A chain in an
  answer is now its own copy of `rounds`, and task lists leave out the recipe of a waiting
  `loop_pending`, as they do a task's spec. (gateway)
- **A diff of a new file is no longer taken for personal data.** Git's null hash (`index
  00000000000..`) passed the check for a Norwegian ID number, or for a card number at 13 to 19 digits, so
  the request waited for a trusted node. All-zero numbers no longer count. (gateway)
- **The science task queue no longer says ok for what a restart would lose.** When a write fails
  (a full disk, a read-only directory) the call answers 503 with `Retry-After` and changes nothing.
  A failed save of a chain stops scheduling, so the limit on automatic rounds holds, and `claim`
  answers 503 until the loop's step is done; it is tried again every 30 s, without a restart. A queue
  that cannot be read answers 503, not an empty list. A person's fix round now shows in its chain's
  `rounds`, kind `operator`, with an empty `from`. See "The task queue when the disk fails" in
  `docs/gateway.md`. (gateway)
- **A chat no longer fails while the network does science.** A chat or agent request that has
  waited 8 seconds for a node now stops the most recent science request on a node it can use and
  takes its place; before, a chat could fail with "all nodes serving deep are busy" while the
  only node ran a long science step. People's requests are never stopped. A preempted science
  request without output yet is sent again by the gateway; otherwise its stream ends with a
  retryable error (`code` 503, `reason` "preempted"). `/v1/stats` counts `preempted` per class
  and project. Setting `preempt_after_seconds` (default 8, `-1` off). (gateway, live since
  2026-10-24)
- **`logprobs` in non-streaming answers.** A request with `"logprobs": true` now gets them in
  `choices[0].logprobs.content`, as OpenAI returns them; the gateway used to drop them
  (streamed answers already carried them). Answers to requests that did not ask for logprobs
  no longer carry any a node sent anyway. (gateway, live since 2026-10-24)
- The gateway's own token count of an answer (for credit) no longer stops early when the
  answer carries logprobs. (gateway, live since 2026-10-24)

### Updating a node

Every node should update: the fix for a silent gateway link is in the agent. Nodes on v0.3.0
keep working meanwhile (the gateway accepts both protocol versions). On a 24 GB card the model
stays as it is; on a 16 GB card the update downloads `UD-Q3_K_XL` (13.1 GB) while the node
keeps serving (about 16 GB free in `/var/lib` needed), then restarts.

```
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.4.0/aisathome-node-bundle-linux-amd64.tar.xz
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.4.0/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar -xJf aisathome-node-bundle-linux-amd64.tar.xz && cd aisathome-node-bundle-linux-amd64
sudo ./install.sh --keep-token
```

The agent now exits when it has had no working link to the gateway for 5 minutes, and systemd
starts it again. A node in a container without systemd needs a start script that restarts the
agent whenever it exits. Step by step: [Update your node](https://aisathome.org/node/update/).

## [v0.3.0] — 2026-10-24

One model for every node, 16 GB cards can join, and the network starts doing science.

### Added

- **16 GB cards can join.** Nodes now run Qwen3.8 27B `UD-IQ4_XS` (14.3 GB) instead of
  `UD-Q4_K_M` (16.5 GB), with no measurable loss in our tests. The context follows the card:
  **80k on 16 GB cards** (RTX 4080, 5070 Ti, 5080 class), which must be **headless** (no screen
  on that card, or under about 650 MB of desktop), and **192k on 24 GB and more** (was 128k).
  (node)
- **Science on the network:** [aisathome.org/science/tauceti/](https://aisathome.org/science/tauceti/)
  lists every pull request Qwen3.8 27B has made to [Tau Ceti](https://taucetiproject.org/), an
  open library of formal mathematics, grouped by type, with Tau Ceti's review as the judge,
  tokens and GPU time per PR, failures included, and the data as JSON. The home page shows the
  merged count. (site)
- **Workload classes:** every request is `chat`, `agent` (your API key) or `science` (an
  operator-run project). When the network is busy, waiting chat requests go first, then agents,
  then science; science never takes a node a waiting person could use, and running requests
  are never stopped. **Under load, API requests now wait behind chat requests.** (gateway)
- **Science projects:** operator-configured projects with their own keys, their own daily
  quota instead of an account's, a cap on their share of nodes, and their own counts in
  `/v1/stats`. (gateway)
- **Daily history** at `/v1/stats/history` (requests, tokens, per class, nodes online), shown
  as charts on [the network page](https://aisathome.org/network/). (gateway, site)
- **Speed test at install:** after a 32,000-token prompt the card must write at least 20
  tokens/s, or the installer stops the node and says why. Slow 16 GB cards (RTX 4060 Ti,
  5060 Ti) don't pass. (node)
- **Per-request thinking limits:** an API request can set `thinking_budget_tokens` (or
  `reasoning_budget_tokens`, 0 to 32,768) and `reasoning_budget_message`. Invalid values get
  `400`. (gateway)
- **Community:** [r/aisathome](https://www.reddit.com/r/aisathome/), linked from the footer,
  the About page and every dev log post. (site)
- **Dev log** at [aisathome.org/devlog/](https://aisathome.org/devlog/), with an RSS feed, and
  visitor statistics without cookies (counted from the web server's log; no IP addresses or
  browser names kept). (site)

### Changed

- **The installer checks free GPU memory for the tier** and stops with a clear message if a
  screen or programs use too much; it never shrinks the context. `--model` accepts only the
  network's pinned file. (node)
- **Easier updates:** `install.sh --keep-token` (or Enter at the token prompt) keeps the token,
  node id and gateway. The update to this release downloads the new 14.3 GB model while the
  node keeps serving (about 16 GB free in `/var/lib` needed), then restarts. (node)
- **More nodes per volunteer:** up to 10 per account (was 3), 10 connected from one address
  (was 3), 25 in the network (was 10). (gateway)
- **Account page:** a new key or node token gets its own page with Copy and Done; at a limit
  the page says so instead of hiding the form. Your nodes show their version. (gateway)

### Fixed

- **The installer's checks for "ran on the CPU" and "out of GPU memory"** could pass silently
  when the service log was long. (node)
- **Updates on machines with two GPUs** could pick the wrong card and refuse the update. (node)
- **The gateway warns** when two clients keep replacing each other on one node token. (gateway)

### Updating a node

**Every node must update:** the network does not mix model files, and nodes on the old model
fail the model check.

```
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.3.0/aisathome-node-bundle-linux-amd64.tar.xz
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.3.0/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar -xJf aisathome-node-bundle-linux-amd64.tar.xz && cd aisathome-node-bundle-linux-amd64
sudo ./install.sh --keep-token
```

The update keeps your token and node id, downloads the new model while the node keeps serving,
and then restarts. Step by step: [Update your node](https://aisathome.org/node/update/).

## [v0.2.0] — 2026-10-20

A release for running nodes reliably and for long agent sessions.

### Added

- **Cache-aware routing:** a conversation goes back to the node that already holds its
  context, so long agent sessions don't re-read 50–100k tokens when they switch node.
  (gateway, live on aisathome.org)
- **The node reports the release version**, shown on the local status page and to the
  gateway. (node)
- **Docs:** running BOINC on the same GPU (`exclusive_gpu_app`), uninstalling, tested
  systems. (node)

### Changed

- **Never left running on the CPU:** if the GPU isn't usable, the node stops instead of
  serving slowly on the CPU. (node)
- **Credit only for what reached you:** a node is credited only for output that was actually
  delivered. (gateway, live on aisathome.org)
- **Safety:** a node flagged by the gateway's checks is held *before* it can take another
  request, and the hold can't be lifted by accident. (gateway, live on aisathome.org)

### Fixed

- **Newer NVIDIA drivers (545 and later) work:** the installer allows the GPU under both its
  old and new device names. Tested on driver 575 (RTX 3090) and 530 (RTX 4090). (node)
- **Installed libraries are readable** whatever the file modes in the bundle (fixes a crash
  loop after installing with a restrictive umask). (node)
- **Reliability:** no lost answers when a node disconnects right after finishing; a cancelled
  request keeps its slot until the node's engine has stopped; clearer errors when an agent
  request has nowhere to go. (gateway, live on aisathome.org)

### Updating a node

```
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.2.0/aisathome-node-bundle-linux-amd64.tar.xz
curl -LO https://github.com/aisathome/aisathome/releases/download/v0.2.0/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar -xJf aisathome-node-bundle-linux-amd64.tar.xz && cd aisathome-node-bundle-linux-amd64
sudo sed -n 's/^AISATHOME_NODE_TOKEN=//p' /etc/aisathome-node/token.env | sudo ./install.sh
```

The last line reuses your existing node token; the model already on disk is reused.

## [v0.1.0] — 2026-10-13

The first release: a volunteer node you can install on a Linux PC with an NVIDIA GPU, and
the gateway that runs aisathome.org.

#### Node
- **Prebuilt bundle:** the node agent and `llama-server` (llama.cpp v0.5.0, CUDA 12.8,
  RTX 30, 40 and 50 series with 24 GB) with the CUDA libraries it needs. Only the NVIDIA
  driver is required (525.60.13 or newer; 570.26 for an RTX 50). Or build llama.cpp
  yourself and install from a release.
- **Installer** (`install.sh`): checks the driver, GPU and disk first (`--dry-run` installs
  nothing), downloads the pinned model (Qwen3.8 27B `UD-Q4_K_M`, 16.5 GB, one exact file,
  checked against its SHA-256, resumes if interrupted) and installs two systemd services
  under their own unprivileged, sandboxed user. `uninstall.sh` removes it (`--purge` the
  model too).
- **One setting for the whole network:** one request at a time with a 128k context
  (KV cache `q4_0`).
- **Outbound only:** the node dials the gateway; nothing listens on a public port.
- **Local status page** at http://127.0.0.1:7381/ and `aisathome-node status`: connection,
  model, GPU memory and temperature, requests and tokens served. Never prompts or answers.
  **Pause** stops new requests while the model stays loaded.
- **Looks after itself:** a watchdog restarts a hung engine, the node stops before suspend
  and starts again after resume. The installer stops with a message if the engine started
  on the CPU instead of the GPU.
- **Privacy hardening:** no core dumps, no swap, a smaller prompt cache in RAM, no prompt
  logging.

#### Gateway (live on aisathome.org)
- **Chat and API:** the chat at chat.aisathome.org and an OpenAI-compatible API at
  `https://api.aisathome.org/v1` (models `deep` and `agent`), with streaming, tool calls,
  a queue when all nodes are busy and failover between nodes.
- **Accounts:** sign in with GitHub, Google or an email code; up to three API keys per
  account; daily limits per account; a waitlist when the network is full.
- **Volunteer nodes:** get a node token on your account page and the node registers itself.
- **Credit and statistics:** credit for the GPU time a node gives, counted by the gateway
  with the model's own tokenizer (BOINC's unit, not money, no token); an opt-in
  leaderboard; statistics files in BOINC's format at `/stats/`.
- **Privacy:** no prompts or answers stored; identities stripped before a node sees a
  request; well-known secret formats replaced by placeholders; requests that look like
  personal data stay on trusted nodes or your own.
- **Safety:** requests with tools reach volunteer nodes only with the key's consent, and
  their answers are checked for crude attacks (download-and-execute, credential paths,
  unknown addresses); a node that trips a check is held.

#### Installing a node
```
base=https://github.com/aisathome/aisathome/releases/download/v0.1.0
curl -LO $base/aisathome-node-bundle-linux-amd64.tar.xz -LO $base/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS
tar -xJf aisathome-node-bundle-linux-amd64.tar.xz && cd aisathome-node-bundle-linux-amd64
./install.sh --dry-run && sudo ./install.sh
```
Paste the node token from your account page when asked. Step by step:
https://aisathome.org/node/

**Full changelog:** https://github.com/aisathome/aisathome/commits/v0.1.0

[Unreleased]: https://github.com/aisathome/aisathome/compare/v0.14.0...main
[v0.14.0]: https://github.com/aisathome/aisathome/compare/v0.13.0...v0.14.0
[v0.13.0]: https://github.com/aisathome/aisathome/compare/v0.12.0...v0.13.0
[v0.12.0]: https://github.com/aisathome/aisathome/compare/v0.11.0...v0.12.0
[v0.11.0]: https://github.com/aisathome/aisathome/compare/v0.10.0...v0.11.0
[v0.10.0]: https://github.com/aisathome/aisathome/compare/v0.9.0...v0.10.0
[v0.9.0]: https://github.com/aisathome/aisathome/compare/v0.8.0...v0.9.0
[v0.8.0]: https://github.com/aisathome/aisathome/compare/v0.7.0...v0.8.0
[v0.7.0]: https://github.com/aisathome/aisathome/compare/v0.6.0...v0.7.0
[v0.6.0]: https://github.com/aisathome/aisathome/compare/v0.5.0...v0.6.0
[v0.5.0]: https://github.com/aisathome/aisathome/compare/v0.4.0...v0.5.0
[v0.4.0]: https://github.com/aisathome/aisathome/compare/v0.3.0...v0.4.0
[v0.3.0]: https://github.com/aisathome/aisathome/compare/v0.2.0...v0.3.0
[v0.2.0]: https://github.com/aisathome/aisathome/compare/v0.1.0...v0.2.0
[v0.1.0]: https://github.com/aisathome/aisathome/commits/v0.1.0
