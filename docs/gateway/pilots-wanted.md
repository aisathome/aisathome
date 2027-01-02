# Pilots wanted

Part of [Running a gateway](../gateway.md).

`GET …/demand` computes:

```
science sessions = Σ over projects with agent_ok:
                   min(open tasks, runner workers active in the last 5 minutes)
                   (active: claimed, renewed a lease, or waits at its slot gate for a model slot)
sps              = sessions_per_slot, or in measured mode the one measured × target_utilisation
                   ("Sessions per slot, measured")
have             = sps × GPU slots online that those projects may use
                   (held and paused nodes and this connector's own pilots left out)
science pilots   = ceil(max(0, science sessions − have) / sps)
chat pilots      = chat_headroom while pilots_chat_enabled and some account chose chat and API
                   (and accepted the operator terms, under the chat rules), else 0
                   (min(science pilots + chat pilots, max_pilots, spend cap if set) is what may be
                   had: a cut takes the chat pilots first, then science's)
target           = the science pilots left
outstanding      = its pilots not ended (created, bound, connected, disconnected), but unconnected ones
unconnected      = bound 30 minutes ago or more and never connected
pilots_wanted    = min(max(0, target − outstanding), unsent_buffer − unsent, mint_per_hour left,
                       max_pilots − outstanding − unconnected)
cancel_unsent    = min(unsent, max(0, outstanding − target))
```

**An unconnected pilot is not supply.** A machine took it and it has not connected for half an hour
after its bind. The machine may have vanished, be switched off, or be holding the pilot behind
other work. A healthy pilot connects within minutes: about 5 after BOINC sent it on a host that
had to download the model first, seconds when the model is already there. So the connector makes
another pilot. One that was only slow counts again once it connects, and a surplus pilot ends by
itself when it is idle. An unconnected pilot still holds its credential, so it still counts
against `max_pilots`. Its connector ends it in its own time: the BOINC bridge cancels it two hours
after BOINC sent it (`unconnected_minutes`).

A project's `min_node_ctx` narrows `have` to the slots of nodes with that much context.

**Chat pilots.** The chat headroom is not asked for as pilots any machine may take: the BOINC
scheduler would send those to any host whose card fits, a science-only volunteer's too, where they
serve no chat and only take the GPU. Instead `POST …/pilots` with `"chat": true` makes a chat pilot:
the gateway picks a target host and records it as the pilot's `target_user` and `target_host`; the
connector hands the pilot to that host only (the BOINC bridge: `create_work --target_host`, BOINC's
assigned work). A target is a host that ran a pilot (one connected) in the last 30 days, whose
user's account may serve chat now, and that no hold covers: it has passed the pilot's own checks
once, which matters because BOINC's assigned work skips the scheduler's checks of RAM, disk and
deadline. An account that opted in but whose machines never ran a pilot gets science pilots first,
and those serve chat on its machines too. The pick spreads them: the host with the fewest open chat
pilots, then the one whose last chat pilot is oldest (none first), then the one seen last. With no
target, or `pilots_chat_enabled` off, the create is refused (409). The demand counts chat pilots
apart, in `chat`, and leaves them out of `target`, `pilots_wanted`, `cancel_unsent`,
`unsent_buffer` and the tiers:

```
chat.pilots        = chat pilots after the cut above (none without a target host)
chat.outstanding   = open chat pilots whose target may still have one, not unconnected; of those
                     unsent, the oldest beyond chat.pilots go to chat.cancel
chat.cancel        = also those unsent whose target may no longer have one, and those unsent for
                     90 minutes while another target host has none (its host is off or busy: the
                     next goes to the other host)
chat.pilots_wanted = min(max(0, chat.pilots − chat.outstanding), what mint_per_hour and max_pilots
                     leave after pilots_wanted)
chat.tier          = the tier to ask for them in: the smallest ("" without tiers)
```

A chat pilot gets the largest tier one of its target host's pilots connected with, when that is
larger than the one asked for (a pilot connects only after its own check of the card, so the card
runs that tier); the created pilot's `tier` says which, and the connector makes it in that tier.

`chat.cancel` lists pilot ids; `chat.hosts` counts the target hosts. Chat pilots count in `pilots`
and against `max_pilots` and `mint_per_hour` as any pilot does. None of this is a privacy
rule: a pilot serves chat only on a machine whose account opted in, whoever its connector sent it to
(a chat pilot bound to another user serves science only, and the gateway logs a chat pilot bound to
another host than its target).

**With `pilot_tiers`** the same numbers are worked out per tier, so the connector creates pilots
that can serve what is waiting:

- each project's sessions use the slots online first: the projects with the highest
  `min_node_ctx` first, each on the slots with the least context that clears its floor;
- the sessions left need pilots of the smallest tier whose context clears the project's floor (a
  floor no tier clears asks for none); per tier, ceil(sessions left / sps); chat
  pilots are outside these numbers;
- `max_pilots` and the spend cap cut the total target from the smallest tiers first: what only a
  larger tier can do keeps its pilots;
- the pilots a machine took (bound, connected, disconnected) cover their own tier's target, and a
  larger tier's surplus covers a smaller tier's need (the larger needs first, each from the closest
  larger tier; never the reverse);
- the need left is offered as unsent pilots, one per unit of need, in the need's tier or a larger
  one: a larger tier's pilot serves it too, but only a machine whose card has that tier can take it.
  The unsent pilots cover it first (a need from its own tier's, then the closest larger tier's, the
  larger needs first) and are kept whichever tier they are in. A tier with an unsent pilot left over
  from its own need that has waited 30 minutes (no card of that tier asks for work) covers no
  smaller need: its pilots left are cancelled and the smaller need is offered again. A tier's
  `cancel_unsent` is its unsent pilots that cover nothing;
- what is still needed is `pilots_wanted`, within the shared limits (`unsent_buffer − unsent`,
  `mint_per_hour` left, and `max_pilots − outstanding`), the largest tier's need first: each new
  pilot in the tier, of the need's own and the larger ones, with the fewest offers for that need (the
  smallest on a tie). A standard need of two is offered as one standard and one big pilot, and as
  machines take them the next keep the two even: a 24 GB card finds big pilots for work the
  standard tier can do, and a 16 GB card still finds standard ones. A unit of need is never offered
  in two tiers at once, where two machines could take both and one would sit idle.

The top-level `target`, `pilots_wanted` and `cancel_unsent` are the tiers' sums, and `tiers` has
each: `{"standard": {"ctx", "target", "pilots_wanted", "cancel_unsent", "outstanding", "unsent", "unconnected"},
"big": {…}}`. A pilot created without a tier, or with a tier the config no longer has, counts as
the largest. So a connector that names no tier gets the largest kind for the whole `pilots_wanted`
(they serve every tier's need), and its `cancel_unsent` is only surplus of that kind. A node's
slots count for a project with a floor only as far as its models with that much context have them.

**With model families** (a tier names a second `family` in `pilot_tiers`, such as a second model
offered to test hosts only) a task's label `model` (a role, `agent-muse`) says which family's pilots
can run it: the family whose tiers list that role in `roles`, else the first family (the first
tier's). A task without the label may run on either. With one family nothing below applies.

- A project's sessions are split by class in proportion to its open tasks of each: each family's
  labelled ones, and the unlabelled ones.
- In each project's turn (the highest floor first), its labelled classes take the slots online first,
  each only on models that announce a role of its family (a role no family lists, or none, counts
  as the first family's); its unlabelled class takes the slots left of the families
  that run unlabelled work: the first, and one with a positive `unlabelled_weight` on some tier
  (runners run a task without the label on their default model unless set up to run it on either).
- A labelled class's need goes to its family's smallest tier whose context clears the floor.
- The unlabelled need goes to the first family's smallest tier whose context clears the floor, split
  with the other families' tiers of that same context by `unlabelled_weight` (largest remainder, in
  thousandths of a session). The default weights keep all of it with the first family; with
  `"unlabelled_weight": 1` on a second family's 81,920 tier and the first family's default, half of
  the unlabelled standard need goes to each.
- Covers and offers stay within a family: one family's pilot never covers another's need, and a
  need is offered in its own family's tiers of its context or larger (a family's big tier still gets
  its share for 24 GB cards). Tiers of one family with the same context (cards of different sizes)
  keep the config's order: the first takes the need, the next get its offers in turn.
- The caps (`max_pilots`, the spend cap, `unsent_buffer`, `mint_per_hour`) are shared across
  families as across tiers. Chat pilots, and pilots created without a tier, are the first family's:
  a chat pilot asked for in another family's tier is refused (400), and a host that ran only other
  families' tiers gets none.

Open tasks are queued or leased; a runner worker counts once it claims (a task or none), renews a
lease or says it waits at its slot gate, and the distinct workers holding leases count after a restart.

**A worker waiting for a model slot counts.** A runner's slot gate (the harness's `slotgate.py`) holds
a worker back while the project's leased model tasks fill `per_slot` × the GPU slots online, so that
worker claims nothing. Counted only by its claims, it would be invisible: the slots online would cap
the sessions that count at those they already serve (`have`), and no pilot could be asked for while
any GPU is online (seen on 2026-11-29: 46 open tasks, about 10 workers, 2 busy slots, no pilot
wanted). So the gate says it waits, at most once a minute, with a claim of `{"worker", "waiting":
true}`: it leases nothing (204) and counts the worker as active for 5 minutes, like a claim. It takes
the worker only (anything else with it: 400). `science.runner_workers_waiting` is how many of
`runner_workers` last said they wait and hold no lease. An older gateway refuses the field (400,
nothing claimed) and an older harness never sends it; either way the demand is as before. A waiting
worker asks for GPUs, never for runners: runner autoscaling sizes the pool by `/v1/stats/pressure`
(`reach`, "Science reach"), which counts no workers. The sessions need no
cap of their own by the tasks not yet leased: a leased task beyond the slots online waits for a slot
too, and the sessions the slots serve are taken off as `have`.

The answer shows each part
(`science` with `runner_workers_waiting`, `chat` with the chat pilots' numbers and `opt_ins`, the accounts with a user of the connector that chose science, chat and API and, under the chat rules, accepted the operator terms, `pilots` by state with `unconnected` apart from `bound`, `capped_by`). The spend cap is a hook for the monthly cap on
feeding pilots with science; none is set yet. The science part counts the same open
tasks and slots as runner autoscaling's `reach`, seen from the other side: here pilots are bounded
by runners, there runners by the GPU slots online, the pilots on their way and a headroom ("Science
reach"), so more open tasks bring more runners, whose waiting workers bring pilots.
