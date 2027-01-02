---
title: "Moving to Muse-Glimmer, and enabling 12 GB cards"
number: 8
date: 2027-01-02
summary: "A new bench to pick the model for 12, 16 and 24 GB cards. Muse-Glimmer 1.5 30B won every tier: it closes proof holes with a tenth of the tokens Qwen3.8 27B needs, and on holes Qwen never proved it lands between Claude Haiku and Claude Sonnet."
publish: true
---

Until now every node has run Qwen3.8 27B, which was picked from benchmarks in October. There has been quite a lot of
development since then, and several new models should be evaluated. I got a tip on Muse-Glimmer from Simon in
[GitHub issue #202](https://github.com/aisathome/aisathome/issues/202), thanks! I have tried to develop a more
standardised bench, which can test the workloads we are running, and test different models, quantisations and context
sizes.

The new bench is designed to answer two questions. Is a new model actually better at the work we do? And which model
should run on a card of a given size? The goal is one model per card size, picked by the same rules every time, where
we try to get the most out of each tier.

## Three card sizes

The bench has three tiers: 12, 16 and 24 GB. Some volunteers use the computer for other things while it crunches,
so the model can't take the whole card. Windows, the monitor and the apps you have open need some of it too.

| Card | Limit for the model | Kept free for the desktop |
|---|---|---|
| 24 GB | 20 GB | about 4 GB |
| 16 GB | 14 GB | at least 1.6 GB |
| 12 GB | 10 GB | at least 1.6 GB |

The 1.6 GB comes from a test on a 16 GB card, where we held that much memory back and the model still worked. A model
that doesn't fit inside the limit is out, however good it is.

## What the bench measures

Mostly prove2me work, because that is what the network does today. Our proving agent splits a theorem into an
outline with gaps (holes), and then fills them one by one. To close a hole, the agent has to write Lean that
compiles, with no `sorry` and no tricks.

- **Hole runs.** 20 real holes from our earlier trials, run with the same agent loop as on the nodes, and checked by
  the same Lean checker. Each run gets at most 60k generated tokens and two and a half hours. This is the test closest
  to real work.
- **Lean steps.** 100 single steps taken from earlier agent sessions: given the state, can the model write the next
  piece of Lean that works? It gives up to three tries per step.
- **Agent steps and compaction.** Does the model send valid tool calls, and does it keep the important facts when a
  long session gets summarised to fit the context?
- **Coding.** Small programming exercises with tests, as a second opinion on general quality.
- **Fit and speed.** Peak GPU memory, and tokens per second on the card class of the tier.

A model has to fit, run at 12 tokens per second or faster and not fall apart on agent steps or compaction. After that
the ranking is by Lean steps, and the hole runs must not be worse than what runs today. Nothing was submitted to
prove2me. These are bench numbers, not proofs.

## The candidates

Each model was tested on the tier it fits best, not on every tier. Lean steps is the share of the 100 proof steps
the model solved (more on the tests above).

| Model | Made by | Type | Tier | Lean steps | Results |
|---|---|---|---|---:|---|
| Qwen3.8 27B | Qwen | dense, 27B | 16 and 24 GB | 15% | what the nodes run today |
| Muse-Glimmer 1.5 30B | Meta | dense, 30B | all three | 72% (24 GB), 50% (16 GB), 30% (12 GB) | won every tier |
| Qwen4 35B A3B | Qwen | mixture of experts, 35B total, 3B active | 16 GB | 36% | second best, but its speed was never measured on a real 16 GB card |
| Inkling-2 Mini | Thinking Machines | mixture of experts, 26B total, 3.4B active | 12 GB | 21% | fits, second on 12 GB |
| AREX-2 | BAAI | Qwen3.8 27B fine-tuned for maths | 16 GB | 8% | about half of plain Qwen3.8 with our setup |
| Nemotron 3.5 Bolt | NVIDIA | Mamba/transformer hybrid, 74B total, 9B active, NVIDIA's own 2-bit 24 GB build | 24 GB | 7% | fits, but weak at Lean |
| Mistral Small 4 | Mistral | mixture of experts, 119B total, 6.5B active | 24 GB | | does not fit |
| Qwen3.6 35B A3B | Qwen | mixture of experts, 35B total, 3B active | 12 GB | | does not fit |

All of them are Apache-2.0 except Nemotron (NVIDIA's OpenMDW licence).

## Results

Muse-Glimmer 1.5 30B (add a link to this model) won all three tiers, and not by a little. It is Apache-2.0, so it can be used for anything, commercial use included.

![How many of 100 Lean proof steps each model solves, with Claude as a reference](/images/devlog/8-lean-steps.svg)

The grey bars are Claude, run on the same 100 steps as a reference. More on that further down.

| Card | Model today | Muse setup | Holes closed by Muse | Lean steps (Muse vs today) |
|---|---|---|---|---|
| 24 GB | Qwen3.8 27B IQ4_XS, 196k context | INT4 with its draft model, 196k context | 20 of 20 | 72% vs 15% |
| 16 GB | Qwen3.8 27B Q3_K_XL, 82k context | IQ3_M, 82k context | 20 of 20 | 50% vs 15% |
| 12 GB | nothing | IQ2_XXS, 82k context | 18 of 20 | 30% |

The 12 GB score is low partly because of how I ran it: five steps at once on one RTX 3060, so 57 of the 100 ran out
of time. A node runs one step at a time, and on the steps that finished the 12 GB build solved 76%. I am rerunning
the timed-out steps that way before the 12 GB tier opens.

The 20 holes are ones Qwen has already proved in our trials, but it needed 76k to 229k tokens for each of them
(117k in the middle). So the hole test can't show Muse beating Qwen on hard holes. What it shows is that Muse closes
the same holes with about a tenth of the tokens: around 10k each. I ran Qwen through the same test, and with a 60k
cap it closed only 5 of the 20, which mostly says the cap was too small for it.

Holes Qwen never closed are tested separately, further down.

| Hole runs | Median tokens per hole | Median time per hole |
|---|---|---|
| 24 GB, Muse | 9,900 | 5 min |
| 24 GB, Qwen | 63,000 | 23 min |
| 16 GB, Muse | 10,900 | 19 min |
| 16 GB, Qwen | 65,000 | 68 min |
| 12 GB, Muse | 17,300 | 53 min |

On 16 GB, Qwen had to compact its context 10 times during the hole runs. Muse never did.

On speed alone the two are close. On an RTX 4060 Ti 16 GB, Muse gives 18.4 tokens per second and Qwen 17.2. On
24 GB, Muse with its draft model gave about 52 tokens per second in real Lean work, against 32 without it. Muse gets
its holes done faster because it needs far fewer tokens, not because it generates them faster.

It also leaves more room for the desktop:

| Card | Muse peak GPU memory | Left for the desktop |
|---|---|---|
| 24 GB | 18.1 GB | about 5.8 GB |
| 16 GB | 12.7 GB | about 2.8 to 3.2 GB |
| 12 GB | 8.3 GB | about 3.3 GB |

## Holes Qwen never proved, and how Claude compares

The 20-hole test can't show whether Muse proves things Qwen can't. So I made a harder set: 40 holes from our trials
that Qwen tried and never proved, one per theorem, all checked against prove2me to make sure nobody had proved them
since. I also ran Claude Haiku 5.5 and Claude Sonnet 5.5 on the same tests, with the same prompts, the same token
limits and the same Lean checker, as a reference for what a frontier model does here. Opus was not run.

| Model | Holes closed, of 40 | Lean steps, of 100 |
|---|---|---|
| Claude Sonnet 5.5 | 13 | 88 |
| Muse, 24 GB build | 9 | 72 |
| Claude Haiku 5.5 | 4 | 58 |
| Muse, 16 GB build | 3 of the 27 it ran | 50 |
| Qwen3.8 27B, today | 0 (that is how the set was picked) | 15 |

So Muse does prove holes that Qwen never could, on a used RTX 3090 that rents for about $0.23 an hour. It beats
Haiku and gets about two thirds of the way to Sonnet. Fourteen of the 40 holes were closed by at least one model,
and Muse closed one that neither Claude model did.

The 16 GB build is held back by the budget per step more than by the model: most of its answers on the hard holes
were cut off at 16k tokens. That is the first thing I will test next.

Coding is a different story. On 90 small programming exercises in five languages:

| Model | Passed on the first try | Passed within two tries |
|---|---|---|
| Claude Sonnet 5.5 | 84% | 98% |
| Claude Haiku 5.5 | 56% | 86% |
| Muse, 24 GB build | 33% | at least 59% |
| Qwen3.8 27B, today | 29% | |

Muse is about as good as Qwen at coding, and far behind Claude. The network does proofs today, so this doesn't change
the pick, but it is a clear weak spot for coding work. 

## Credit with Muse

The switch to Muse rolls out over the next two weeks, and credit changes with it. Credit stays per token, with a
factor for each model, but credit per token doubles for every model, and the caps go up. The factors are set so a card earns roughly in line with the work its tier does. The new credit system better reflects the actual value of the tokens the model produces, both because we are moving
to a much stronger model, and because the higher-end cards complete holes quicker (fewer tokens) and have higher
throughput (tokens/s).

| Card | Model | Factor today | Factor after the switch |
|---|---|---|---|
| Any | Qwen3.8 27B | 1.0 | 2.0 |
| 24 GB | Muse, 4-bit | | 1.94 |
| 16 GB | Muse, 3-bit | | 1.94 |
| 12 GB | Muse, 2-bit | | 1.16 |

The 12 GB factor is lower because the 2-bit build does less per token. On top of the higher rate, Muse writes tokens
faster than Qwen, so a card should earn noticeably more per hour. Rough estimates: a 16 GB card goes from about 7,000
credit an hour on Qwen to about 28,000 to 41,000 on Muse, and an RTX 4090 from about 27,000 to about 70,000.

The caps go up too: 600,000 credit per task (now 150,000) and 10 million per account per day (now 1.8 million).
Nodes installed with the installer also get a daily cap, which they didn't have before.

Credit you have already earned doesn't change; the new rates count only from the switch.

You won't need to do anything. On BOINC, Muse comes first as a test app for those who allow test applications, then
for everyone, and the server picks the build from your card's memory. Nodes installed with the installer move by
themselves when the new model fits the card. Every card size gets the same kind of work; a smaller card is just
slower and earns at its own rate.

## Gridcoin

I am looking into the Gridcoin integration right now. The original mission still applies: an open-weight, open
network alternative to the frontier labs, where anyone (with somewhat capable hardware) can take part in the AI-driven
world. Science and research should be done by agents that would otherwise sit idle.

I see three paths forward with Gridcoin.

1. **Gridcoin whitelisting.** We already have a BOINC integration, so the technical part is probably the easy one. I
   haven't looked into the process yet, and I don't know whether Gridcoin would support a project where API and chat
   usage also counts towards credit. Gridcoin pays out coins based on each project's daily credit. For reference: chat
   and API requests your node serves for other people count in the BOINC statistics, but your own chat and API use on
   your own node does not, and the limits on chat and API usage are quite strict right now.

2. a) **API users pay, and node operators are paid one-to-one in GRC.** The most obvious model. A user pays
   for API or chat tokens, and the node that served those tokens gets paid in GRC for them, minus whatever it costs to
   run the gateway. It is easy to explain, easy to check, and it gives node operators a direct reason to turn on API
   and chat work. The downside is that it only pays for paid traffic. A node that spends its time on proofs earns
   nothing from it, and which node gets a paid request becomes a money decision in the gateway, which invites people
   to game the routing or fake traffic.

   b) **API users pay, and node operators are paid by their share of all credit in the system.** Here the gridcoin from
   paying users goes into a shared pot, and the pot is split by how much credit each node has earned, from any kind
   of work: proofs, chat or API. This one interests me more:

   - **It rewards the science too.** Proof work earns credit just like paid traffic, so paying users end up funding
     the research. That is close to what Gridcoin itself is about: rewarding computers that do science.
   - **It works more like a cooperative.** Credit becomes a bit like a share in the network. Everyone who contributes
     owns a part of what the network earns, not only whoever happened to serve the paying requests that day.
   - **It rewards staying.** Long-term contributors keep getting support, and the payouts even out over time, since
     paid demand comes and goes but the pot is split across everyone.
   - **Less to game.** Who gets a paid request stops mattering much, so there is less reason to fight over routing.
     Credit still has to be hard to fake, but that is already what the quorum checks are for.

   It has its own problems. If the split uses all credit ever earned, the pot is shared with everyone who ever
   contributed, also those who stopped long ago. Rewarding them is partly the point, but every coin they get is one the
   active nodes don't, and a new operator would start far behind. A middle way is to let old credit count less and
   less over time, the way BOINC's recent average credit already does. Past contributors then keep a tail, while most
   of the pot goes to nodes that are running now. It is also closer to sharing profits than to paying for a service.

Nothing is decided here, and none of it will come in the next two weeks. The free tier stays whatever we choose. If you
know Gridcoin well, or have thoughts on these options, I would like to hear them.

## Small update on prove2me

prove2me has now accepted 306 proofs from our runs, up from 236 in the last post. The pace
is slower, as expected: most trials are now moderate-hard or hard lemmas.

A few things changed in how the trials run:

- **Trials post themselves.** The gateway now starts a new trial when the queue runs low, so the GPUs don't wait for
  me to pick the next batch.
- **All open theorems get a difficulty rating.** I am working through the prove2me catalogue so that trials can pick
  the lemmas we have a real chance at, instead of the ones I happened to read.
- **Hard lemmas and disproofs.** Two trials were only hard lemmas; the first gave 2 proofs of 30. The first disproof
  trial, which tries to show that a lemma is false, found nothing yet.

All of this still ran on Qwen. Muse should do better on exactly these hard lemmas, and the first trials on Muse will
show whether it does.
