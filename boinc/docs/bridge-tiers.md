# Tiers and chat pilots (the bridge)

Part of [BOINC pilot app](../README.md).

**Tiers.** When the gateway's connector has `pilot_tiers` (a 16 GB tier beside the 24 GB one), the
bridge's `tiers` replaces `app` and `model`: one entry per tier, with its name at the gateway, its own
BOINC app and its model:

```json
"tiers": [
  {"name": "big", "app": "pilot", "model": {"url": "https://huggingface.co/<repo>/resolve/<revision>/<24 GB file>.gguf", "nbytes": 14252845984, "md5": "<32 hex>"}},
  {"name": "standard", "app": "pilot_std", "model": {"url": "https://huggingface.co/<repo>/resolve/<revision>/<16 GB file>.gguf", "nbytes": 13146393504, "md5": "<32 hex>"}}
]
```

Take each tier's model and context from `node/setup/tiers.json` at the code commit you deploy, the
node's own tier table: `model.url`, `model.size` (the bridge's `nbytes`) and `model.md5` for the
bridge's tier, `name` and `ctx` for the connector's `pilot_tiers`. The file's `schema` changes only
when a field is renamed or removed; a deployment should refuse a schema it does not know, and a tier the
file does not define.

Each work unit's command line from a bridge with tiers names the node's tier (`--tier standard`, `--tier big`,
`--tier muse-std` ...; a tier's `node_tier`, default its name), so the pilot runs the model with that tier's context
and model name whatever the app version's `job.xml` says.

The Muse tiers (`muse-small`, `muse-std`, `muse-big`) are tiers like the others, each in its own app
(`pilot_muse_small`, `pilot_muse_std`, `pilot_muse_big`). A node tier with its own drafter (`muse-big`, DFlash)
needs the bridge tier's `draft`, the drafter from `tiers.json`'s `draft` (`url`, `size` as `nbytes`, `md5`).
`model.md5` is optional in `tiers.json` for a tier no BOINC deployment serves, so a Muse tier's `model.md5` and
`draft.md5` must be in the file before a bridge serves it; until then the bridge refuses the tier at start:

```json
{"name": "muse-big", "app": "pilot_muse_big", "model": {"url": "...", "nbytes": 15686273440, "md5": "<32 hex>"},
 "draft": {"url": "...", "nbytes": 1883980192, "md5": "<32 hex>"}}
```

Its work units take `draft_wu_template` (`templates/pilot_draft_in`): the drafter is a second remote sticky file after
the model (open name `drafter.gguf`), and the disk bound covers both. `job.xml` hands every pilot
`--drafter boinc_resolve(drafter.gguf)`; where the work unit has no such file the wrapper passes the name unchanged
(BOINC's `boinc_resolve_filename` returns a name it cannot open as is), and a tier without a drafter ignores it. The
bridge refuses at start a tier whose file has no MD5, a `draft` on a tier without a drafter, a drafted tier
without its `draft`, and a `draft` whose URL or size is not the embedded `tiers.json`'s.

The gateway's demand then says how many pilots each tier needs, and the bridge creates each tier's pilots
(with the tier's name) as work units of that tier's app, with that tier's model. The apps' plan classes
decide which cards may get them, so a work unit's model always fits the host BOINC sends it to: a 16 GB
card never gets a work unit of the 24 GB tier (or downloads its model). Unsent work units are cancelled per
tier, a work unit's tier read from its app; the validator runs with each work unit's app. The connector's
tiers and the bridge's must be the same (`-check` compares them); with tiers in the bridge and none at the
gateway, the bridge creates nothing.

**Chat pilots.** The gateway keeps `chat_headroom` pilots for people's chats and API calls, and a
pilot serves those only on a host whose BOINC user's AIs@home account chose science, chat and API
(with the operator terms accepted). An ordinary work unit goes to any host whose card fits, so the
headroom would also land on volunteers who signed up for science only, where it serves nothing but
takes their GPU. So the demand asks for these apart (`chat.pilots_wanted`, `docs/gateway/pilots-wanted.md`, "Chat
pilots"): the bridge creates each with `"chat": true`, the gateway picks the BOINC host it is for
(`target_host`: a host of an opted-in user that ran a pilot in the last 30 days) and its tier (the
largest one of that host's pilots connected with), and the bridge makes its work unit in that tier's
app with `create_work --target_host <host id>`. That is
BOINC's assigned work: `create_work` makes the work unit without a result (the transitioner makes
none for it), and the scheduler makes one only when that host asks for work
(`sched/sched_assign.cpp`, with `<enable_assignment>` in the project's `config.xml`, which `-check`
then requires; without it the work unit is never sent). The scheduler skips its checks of RAM, disk
and deadline for assigned work, which is why the target is a host that has run a pilot. The gateway
names in `chat.cancel` the unsent chat pilots to cancel (their user opted out, nobody took them for
90 minutes while another target host has none, or more than the headroom); the bridge cancels
those and only those. A chat pilot whose target is not a BOINC host id gets no work unit and is
ended, and one whose `create_work` failed after making the work unit is cancelled (its assignment
may be missing). With `target_host` in the config (a test bridge) that host wins. Ordinary pilots
stay for any host, and a science-only volunteer's host serves science only on them. The validator
takes the pilot from the work unit's name: the scheduler names an assigned result
`<work unit>_<pid>_<time>_<seq>`, not `<work unit>_<n>`.
